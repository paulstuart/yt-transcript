package channels

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func newTestRepo(t *testing.T) *SQLiteRepo {
	t.Helper()
	repo, err := NewSQLiteRepo(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { repo.Close() })
	return repo
}

func ids(videos []Video) []string {
	out := make([]string, len(videos))
	for i, v := range videos {
		out[i] = v.ID
	}
	return out
}

func TestListVideosMissingTranscripts_FailureBackoff(t *testing.T) {
	ctx := context.Background()
	repo := newTestRepo(t)
	if err := repo.UpsertChannel(ctx, Channel{ID: "UC1", Name: "one"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpsertVideos(ctx, []Video{{ID: "a", ChannelID: "UC1"}, {ID: "b", ChannelID: "UC1"}}); err != nil {
		t.Fatal(err)
	}
	pending := func() []string {
		t.Helper()
		vs, err := repo.ListVideosMissingTranscripts(ctx, "UC1", 0)
		if err != nil {
			t.Fatal(err)
		}
		got := ids(vs)
		slices.Sort(got)
		return got
	}

	if got := pending(); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("before any failure: got %v", got)
	}
	if err := repo.RecordTranscriptFailure(ctx, "a", "no caption tracks"); err != nil {
		t.Fatal(err)
	}
	if got := pending(); !slices.Equal(got, []string{"b"}) {
		t.Errorf("right after a failure: got %v, want only b", got)
	}

	// Once the backoff has passed, the video comes back.
	old := FailureRetryAfter
	FailureRetryAfter = 0
	defer func() { FailureRetryAfter = old }()
	if got := pending(); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("after the backoff: got %v, want a and b", got)
	}

	// After MaxTranscriptAttempts failures it is gone for good.
	for range MaxTranscriptAttempts - 1 {
		if err := repo.RecordTranscriptFailure(ctx, "a", "no caption tracks"); err != nil {
			t.Fatal(err)
		}
	}
	if got := pending(); !slices.Equal(got, []string{"b"}) {
		t.Errorf("after %d failures: got %v, want only b", MaxTranscriptAttempts, got)
	}
}

func TestCooldownAndListingState(t *testing.T) {
	ctx := context.Background()
	repo := newTestRepo(t)

	until, err := BlockedUntil(ctx, repo)
	if err != nil || !until.IsZero() {
		t.Fatalf("fresh database: got %v, %v; want zero time", until, err)
	}
	set, err := StartCooldown(ctx, repo, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	until, err = BlockedUntil(ctx, repo)
	if err != nil || !until.Equal(set) {
		t.Fatalf("got %v, %v; want %v", until, err, set)
	}
	if d := time.Until(until); d < 23*time.Hour || d > 25*time.Hour {
		t.Errorf("cooldown ends in %v, want about 24h", d)
	}

	done, err := ListingComplete(ctx, repo, "UC1")
	if err != nil || done {
		t.Fatalf("fresh database: got %v, %v", done, err)
	}
	if err := MarkListingComplete(ctx, repo, "UC1"); err != nil {
		t.Fatal(err)
	}
	if done, _ := ListingComplete(ctx, repo, "UC1"); !done {
		t.Error("listing not marked complete")
	}
	if done, _ := ListingComplete(ctx, repo, "UC2"); done {
		t.Error("another channel marked complete too")
	}
}

func TestResolveChannel(t *testing.T) {
	ctx := context.Background()
	repo := newTestRepo(t)
	ch := Channel{ID: "UCj3p_1jOCJXB_L_we-DjLbA", Handle: "@physionic", Name: "Physionic"}
	if err := repo.UpsertChannel(ctx, ch); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{
		ch.ID, "@physionic", "physionic", "Physionic",
		"https://www.youtube.com/channel/" + ch.ID + "/videos",
		"https://www.youtube.com/@physionic",
	} {
		got, err := ResolveChannel(ctx, repo, ref)
		if err != nil || got.ID != ch.ID {
			t.Errorf("%q: got %v, %v", ref, got.ID, err)
		}
	}
	if _, err := ResolveChannel(ctx, repo, "@nobody"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown channel: got %v, want ErrNotFound", err)
	}
}

func TestInterleave(t *testing.T) {
	v := func(names ...string) []Video {
		out := make([]Video, len(names))
		for i, n := range names {
			out[i] = Video{ID: n}
		}
		return out
	}
	lists := [][]Video{v("a1", "a2", "a3"), v(), v("b1"), v("c1", "c2")}
	tests := []struct {
		limit int
		want  []string
	}{
		{0, []string{"a1", "b1", "c1", "a2", "c2", "a3"}},
		{4, []string{"a1", "b1", "c1", "a2"}},
		{1, []string{"a1"}},
	}
	for _, tt := range tests {
		if got := ids(Interleave(lists, tt.limit)); !slices.Equal(got, tt.want) {
			t.Errorf("limit %d: got %v, want %v", tt.limit, got, tt.want)
		}
	}
	if got := Interleave(nil, 5); len(got) != 0 {
		t.Errorf("no lists: got %v", got)
	}
}

func TestPaginate(t *testing.T) {
	// Three more pages after the first: p1 → p2 → p3.
	pages := map[string]struct {
		videos []Video
		next   string
	}{
		"p1": {[]Video{{ID: "v3"}, {ID: "v4"}}, "p2"},
		"p2": {[]Video{{ID: "v5"}, {ID: "v6"}}, "p3"},
		"p3": {[]Video{{ID: "v7"}}, ""},
	}
	first := []Video{{ID: "v1"}, {ID: "v2"}}

	run := func(known func(string) bool) (got []string, fetched, pauses int) {
		t.Helper()
		videos, err := paginate(context.Background(), slices.Clone(first), "p1", known,
			func(context.Context) error { pauses++; return nil },
			func(token string) ([]Video, string, error) {
				fetched++
				p := pages[token]
				return p.videos, p.next, nil
			})
		if err != nil {
			t.Fatal(err)
		}
		return ids(videos), fetched, pauses
	}

	got, fetched, pauses := run(nil)
	if !slices.Equal(got, []string{"v1", "v2", "v3", "v4", "v5", "v6", "v7"}) || fetched != 3 {
		t.Errorf("full walk: got %v after %d pages", got, fetched)
	}
	if pauses != fetched {
		t.Errorf("full walk: %d pauses for %d pages, want one before each", pauses, fetched)
	}

	known := func(id string) bool { return id == "v4" || id == "v7" }
	got, fetched, _ = run(known)
	if !slices.Equal(got, []string{"v1", "v2", "v3", "v4"}) || fetched != 1 {
		t.Errorf("refresh: got %v after %d pages, want to stop after the page with v4", got, fetched)
	}

	got, fetched, _ = run(func(id string) bool { return id == "v1" })
	if !slices.Equal(got, []string{"v1", "v2"}) || fetched != 0 {
		t.Errorf("nothing new: got %v after %d pages, want the first page only", got, fetched)
	}

	// A failed page keeps what was read before it.
	videos, err := paginate(context.Background(), slices.Clone(first), "p1", nil,
		func(context.Context) error { return nil },
		func(string) ([]Video, string, error) { return nil, "", errors.New("HTTP 500") })
	if err == nil || !slices.Equal(ids(videos), []string{"v1", "v2"}) {
		t.Errorf("failed page: got %v, %v", ids(videos), err)
	}
}

func TestParseRichItems_LockupViewModel(t *testing.T) {
	// Shaped like the paths yt-dlp reads (_extract_lockup_view_model), with
	// one old-style videoRenderer, a playlist lockup, and the continuation.
	const page = `[
	  {"richItemRenderer": {"content": {"lockupViewModel": {
	    "contentId": "abcdefghijk",
	    "contentType": "LOCKUP_CONTENT_TYPE_VIDEO",
	    "contentImage": {"thumbnailViewModel": {"overlays": [
	      {"thumbnailBottomOverlayViewModel": {"badges": [{"thumbnailBadgeViewModel": {"text": "12:34"}}]}}
	    ]}},
	    "metadata": {"lockupMetadataViewModel": {
	      "title": {"content": "A new-style video"},
	      "metadata": {"contentMetadataViewModel": {"metadataRows": [
	        {"metadataParts": [{"text": {"content": "Some Channel"}}]},
	        {"metadataParts": [
	          {"text": {"content": "1.2K views"}},
	          {"text": {"content": "2 years ago"}, "accessibilityLabel": "2 years ago"}
	        ]}
	      ]}}
	    }}
	  }}}},
	  {"richItemRenderer": {"content": {"videoRenderer": {
	    "videoId": "old_style_1",
	    "title": {"runs": [{"text": "An old-style video"}]},
	    "publishedTimeText": {"simpleText": "3 days ago"}
	  }}}},
	  {"richItemRenderer": {"content": {"lockupViewModel": {
	    "contentId": "PLxyz", "contentType": "LOCKUP_CONTENT_TYPE_PLAYLIST"
	  }}}},
	  {"continuationItemRenderer": {"continuationEndpoint": {"continuationCommand": {"token": "next-page"}}}}
	]`
	var items []richItem
	if err := json.Unmarshal([]byte(page), &items); err != nil {
		t.Fatal(err)
	}
	videos, token := parseRichItems(items)
	if token != "next-page" {
		t.Errorf("token = %q", token)
	}
	want := []Video{
		{ID: "abcdefghijk", Title: "A new-style video", PublishedText: "2 years ago", Duration: "12:34", ViewCount: "1.2K views"},
		{ID: "old_style_1", Title: "An old-style video", PublishedText: "3 days ago"},
	}
	if !slices.Equal(videos, want) {
		t.Errorf("got  %+v\nwant %+v", videos, want)
	}
}

// A page that leads on but has no readable videos stops the listing, so a
// format change can't send it through every page.
func TestPaginate_StopsOnPageWithoutVideos(t *testing.T) {
	noPause := func(context.Context) error { return nil }
	fetched := 0
	next := func(string) ([]Video, string, error) {
		fetched++
		return nil, "more", nil
	}

	_, err := paginate(context.Background(), nil, "p1", nil, noPause, next)
	if !errors.Is(err, errNoVideos) || fetched != 0 {
		t.Errorf("empty first page: got %v after %d pages", err, fetched)
	}

	_, err = paginate(context.Background(), []Video{{ID: "v1"}}, "p1", nil, noPause, next)
	if !errors.Is(err, errNoVideos) || fetched != 1 {
		t.Errorf("empty later page: got %v after %d pages", err, fetched)
	}
}

func TestDailyCountAndLastRefresh(t *testing.T) {
	ctx := context.Background()
	repo := newTestRepo(t)
	day1 := time.Date(2026, 12, 15, 23, 59, 0, 0, time.Local)
	day2 := day1.Add(2 * time.Minute)

	for range 3 {
		if err := AddDailyCount(ctx, repo, day1); err != nil {
			t.Fatal(err)
		}
	}
	if err := AddDailyCount(ctx, repo, day2); err != nil {
		t.Fatal(err)
	}
	if n, err := DailyCount(ctx, repo, day1); n != 3 || err != nil {
		t.Errorf("day 1: got %d, %v; want 3", n, err)
	}
	if n, err := DailyCount(ctx, repo, day2); n != 1 || err != nil {
		t.Errorf("day 2: got %d, %v; want 1", n, err)
	}

	last, err := LastRefresh(ctx, repo)
	if err != nil || !last.IsZero() {
		t.Fatalf("fresh database: got %v, %v", last, err)
	}
	if err := SetLastRefresh(ctx, repo, day1); err != nil {
		t.Fatal(err)
	}
	if last, _ := LastRefresh(ctx, repo); !last.Equal(day1) {
		t.Errorf("got %v, want %v", last, day1)
	}
}

func TestNextMidnight(t *testing.T) {
	loc, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Skip(err)
	}
	tests := map[string]struct{ in, want time.Time }{
		"evening":        {time.Date(2026, 12, 15, 16, 30, 0, 0, loc), time.Date(2026, 12, 16, 0, 0, 0, 0, loc)},
		"year end":       {time.Date(2026, 12, 31, 23, 0, 0, 0, loc), time.Date(2027, 1, 1, 0, 0, 0, 0, loc)},
		"spring forward": {time.Date(2027, 3, 13, 12, 0, 0, 0, loc), time.Date(2027, 3, 14, 0, 0, 0, 0, loc)},
	}
	for name, tt := range tests {
		if got := NextMidnight(tt.in); !got.Equal(tt.want) {
			t.Errorf("%s: got %v, want %v", name, got, tt.want)
		}
	}
}

func TestSleepUntil(t *testing.T) {
	start := time.Now()
	if !sleepUntil(context.Background(), start.Add(30*time.Millisecond), 10*time.Millisecond) {
		t.Fatal("returned false without a cancel")
	}
	if took := time.Since(start); took < 30*time.Millisecond {
		t.Errorf("woke after %v, want at least 30ms", took)
	}
	if !SleepUntil(context.Background(), start.Add(-time.Hour)) {
		t.Error("a time in the past should return at once, true")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if sleepUntil(ctx, time.Now().Add(time.Hour), time.Minute) {
		t.Error("returned true after a cancel")
	}
}

// The viewer reads while chug writes; WAL mode and a busy timeout keep
// either from failing with "database is locked".
func TestNewSQLiteRepo_Concurrency(t *testing.T) {
	repo := newTestRepo(t)
	var mode string
	var timeout int
	if err := repo.db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if err := repo.db.QueryRow(`PRAGMA busy_timeout`).Scan(&timeout); err != nil {
		t.Fatal(err)
	}
	if mode != "wal" || timeout != 10000 {
		t.Errorf("journal_mode %q, busy_timeout %d; want wal, 10000", mode, timeout)
	}
}

func TestEstimatePublished(t *testing.T) {
	seen := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	tests := map[string]time.Duration{
		"14h ago":              14 * time.Hour,
		"9d ago":               9 * day,
		"8 days ago":           8 * day,
		"2w ago":               14 * day,
		"3 weeks ago":          21 * day,
		"2mo ago":              60 * day,
		"1 month ago":          30 * day,
		"8 months ago":         240 * day,
		"1 year ago":           365 * day,
		"13 years ago":         13 * 365 * day,
		"Streamed 3 years ago": 3 * 365 * day,
		"5 minutes ago":        5 * time.Minute,
	}
	for text, age := range tests {
		got, ok := EstimatePublished(text, seen)
		if !ok || !got.Equal(seen.Add(-age)) {
			t.Errorf("%q: got %v, %v; want %v", text, got, ok, seen.Add(-age))
		}
	}
	for _, text := range []string{"", "Premieres tomorrow", "Scheduled for 1/2/27", "3 fortnights ago"} {
		if _, ok := EstimatePublished(text, seen); ok {
			t.Errorf("%q: want not ok", text)
		}
	}
}

func TestVideoOrderAndPublishedEstimates(t *testing.T) {
	ctx := context.Background()
	repo := newTestRepo(t)
	now := time.Now().UTC()
	est := func(text string) time.Time {
		at, _ := EstimatePublished(text, now)
		return at
	}
	// As a listing arrives: newest first. "1 year ago" twice, so the tie
	// is settled by listing order.
	vs := []Video{
		{ID: "new", ChannelID: "UC1", PublishedText: "2 days ago", PublishedAt: est("2 days ago")},
		{ID: "mid1", ChannelID: "UC1", PublishedText: "1 year ago", PublishedAt: est("1 year ago")},
		{ID: "mid2", ChannelID: "UC1", PublishedText: "1 year ago", PublishedAt: est("1 year ago")},
		{ID: "old", ChannelID: "UC1", PublishedText: "5 years ago", PublishedAt: est("5 years ago")},
	}
	if err := repo.UpsertVideos(ctx, vs); err != nil {
		t.Fatal(err)
	}
	want := []string{"new", "mid1", "mid2", "old"}
	got, err := repo.ListVideosMissingTranscripts(ctx, "UC1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ids(got), want) {
		t.Errorf("pending order: got %v, want %v", ids(got), want)
	}
	all, err := repo.ListVideos(ctx, "UC1")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ids(all), want) {
		t.Errorf("list order: got %v, want %v", ids(all), want)
	}
	if d := all[0].PublishedAt.Sub(est("2 days ago")); d < -time.Second || d > time.Second {
		t.Errorf("published_at read back as %v, want about %v", all[0].PublishedAt, est("2 days ago"))
	}

	// A later listing's coarser estimate doesn't replace the first one.
	later := vs[0]
	later.PublishedText, later.PublishedAt = "1 year ago", est("1 year ago")
	if err := repo.UpsertVideos(ctx, []Video{later}); err != nil {
		t.Fatal(err)
	}
	v, err := repo.GetVideo(ctx, "new")
	if err != nil {
		t.Fatal(err)
	}
	if d := v.PublishedAt.Sub(est("2 days ago")); d < -time.Second || d > time.Second {
		t.Errorf("first estimate replaced: got %v", v.PublishedAt)
	}
}

func TestBackfillPublished(t *testing.T) {
	ctx := context.Background()
	repo := newTestRepo(t)
	if err := repo.UpsertVideos(ctx, []Video{
		{ID: "a", ChannelID: "UC1", PublishedText: "2 years ago"},
		{ID: "b", ChannelID: "UC1", PublishedText: "Premieres soon"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.db.Exec(`UPDATE videos SET created_at = '2026-03-15 06:13:10'`); err != nil {
		t.Fatal(err)
	}
	if err := repo.backfillPublished(ctx); err != nil {
		t.Fatal(err)
	}
	a, _ := repo.GetVideo(ctx, "a")
	want := time.Date(2024, 3, 15, 6, 13, 10, 0, time.UTC) // 730 days before
	if !a.PublishedAt.Equal(want) {
		t.Errorf("a: got %v, want %v", a.PublishedAt, want)
	}
	if b, _ := repo.GetVideo(ctx, "b"); !b.PublishedAt.IsZero() {
		t.Errorf("b: got %v, want no estimate", b.PublishedAt)
	}
}
