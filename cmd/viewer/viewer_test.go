package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	yttranscript "github.com/paulstuart/yt-transcript"
	"github.com/paulstuart/yt-transcript/channels"
)

// newTestServer serves a database holding one channel with a fetched video
// (the real msh1mcQhMTQ transcript), a failing one and a pending one.
func newTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	ctx := context.Background()
	repo, err := channels.NewSQLiteRepo(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { repo.Close() })

	data, err := os.ReadFile("../../testdata/msh1mcQhMTQ.auto.json3")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := yttranscript.ParseTranscript(data)
	if err != nil {
		t.Fatal(err)
	}
	raw.VideoID, raw.LanguageCode, raw.IsGenerated = "msh1mcQhMTQ", "en", true
	sm, err := yttranscript.ProcessTranscript(raw)
	if err != nil {
		t.Fatal(err)
	}

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(repo.UpsertChannel(ctx, channels.Channel{ID: "UC1", Handle: "@doc", Name: "Doc & Friends"}))
	must(repo.UpsertVideos(ctx, []channels.Video{
		{ID: "msh1mcQhMTQ", ChannelID: "UC1", Title: "Low LDL <and> heart disease", PublishedText: "2 days ago"},
		{ID: "failingvid1", ChannelID: "UC1", Title: "No captions here", PublishedText: "1 year ago"},
		{ID: "pendingvid1", ChannelID: "UC1", Title: "Not tried yet", PublishedText: "2 years ago"},
	}))
	must(repo.UpsertTranscript(ctx, channels.TranscriptFromRaw(raw, sm.Text)))
	must(repo.RecordTranscriptFailure(ctx, "failingvid1", "no caption tracks"))

	h, err := newServer(repo)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

func get(t *testing.T, srv *httptest.Server, path string) (int, string) {
	t.Helper()
	resp, err := http.Get(srv.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(body)
}

func TestPages(t *testing.T) {
	srv := newTestServer(t)
	tests := []struct {
		path    string
		status  int
		want    []string
		notWant []string
	}{
		{"/", 200, []string{
			`href="/channel/UC1"`, "Doc &amp; Friends", "1 / 3", "Cooldown", "none",
		}, nil},
		{"/channel/UC1", 200, []string{
			`href="/video/msh1mcQhMTQ"`, "Low LDL &lt;and&gt; heart disease", "s-failing",
			"no caption tracks", "s-pending", "fetched 1", "pending 1", "failing 1",
		}, []string{"<and>"}},
		{"/channel/UC1?show=failing", 200, []string{"No captions here"},
			[]string{"Not tried yet", "Low LDL"}},
		{"/video/msh1mcQhMTQ", 200, []string{
			"Can you have super low LDL cholesterol",
			`href="https://www.youtube.com/watch?v=msh1mcQhMTQ&amp;t=0s"`, "0:00",
			"168 timed words", "auto-generated",
		}, []string{"<mark>"}},
		{"/video/msh1mcQhMTQ?q=ldl", 200, []string{"<mark>LDL</mark>", "Highlighting"}, nil},
		{"/video/pendingvid1", 200, []string{"No transcript yet"}, nil},
		{"/video/nosuchvideo", 404, nil, nil},
		{"/channel/UCnope", 404, nil, nil},
		// "ldl" is in the transcript 4 times: 3 passages and "1 more".
		{"/search?q=ldl", 200, []string{
			"1 transcript contain", `href="/video/msh1mcQhMTQ?q=ldl"`,
			"<mark>LDL</mark>", "Doc &amp; Friends", "and 1 more in this video",
		}, nil},
		{"/search?q=nothing+like+this", 200, []string{"No transcripts contain"}, nil},
		{"/search?q=%3Cscript%3E", 200, []string{"&lt;script&gt;"}, []string{"<script>"}},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			status, body := get(t, srv, tt.path)
			if status != tt.status {
				t.Fatalf("status %d, want %d", status, tt.status)
			}
			for _, w := range tt.want {
				if !strings.Contains(body, w) {
					t.Errorf("missing %q", w)
				}
			}
			for _, w := range tt.notWant {
				if strings.Contains(body, w) {
					t.Errorf("unexpected %q", w)
				}
			}
		})
	}
}

func TestHighlight(t *testing.T) {
	tests := []struct{ text, q, want string }{
		{"LDL and ldl", "ldl", "<mark>LDL</mark> and <mark>ldl</mark>"},
		{"a <b> & c", "b", "a &lt;<mark>b</mark>&gt; &amp; c"},
		{"no match", "zzz", "no match"},
		{"plain", "", "plain"},
	}
	for _, tt := range tests {
		if got := string(highlight(tt.text, tt.q)); got != tt.want {
			t.Errorf("highlight(%q, %q) = %q, want %q", tt.text, tt.q, got, tt.want)
		}
	}
}

func TestTimeAt(t *testing.T) {
	idx := []yttranscript.IndexEntry{{Timestamp: 1, Offset: 0}, {Timestamp: 5, Offset: 10}, {Timestamp: 9, Offset: 20}}
	for off, want := range map[int]float64{0: 1, 9: 1, 10: 5, 15: 5, 20: 9, 99: 9} {
		if got := timeAt(idx, off); got != want {
			t.Errorf("timeAt(%d) = %v, want %v", off, got, want)
		}
	}
	if got := timeAt(nil, 5); got != 0 {
		t.Errorf("empty index: got %v", got)
	}
}

func TestClock(t *testing.T) {
	for sec, want := range map[float64]string{0: "0:00", 59.9: "0:59", 61: "1:01", 3600: "1:00:00", 3725: "1:02:05"} {
		if got := clock(sec); got != want {
			t.Errorf("clock(%v) = %q, want %q", sec, got, want)
		}
	}
}
