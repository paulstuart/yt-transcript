package channels

import (
	"context"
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
