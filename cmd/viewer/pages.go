package main

import (
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"sort"
	"strings"
	"time"

	yttranscript "github.com/paulstuart/yt-transcript"
	"github.com/paulstuart/yt-transcript/channels"
)

var funcs = template.FuncMap{
	"clock":  clock,
	"ytlink": ytLink,
	"ago":    ago,
	"pct": func(part, whole int) int {
		if whole == 0 {
			return 0
		}
		return part * 100 / whole
	},
}

// status is fetch_state, as the index page shows it.
type status struct {
	BlockedUntil time.Time
	FetchedToday int
	LastRefresh  time.Time
}

func (s *server) handleIndex(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sums, err := s.repo.ChannelSummaries(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	var st status
	if st.BlockedUntil, err = channels.BlockedUntil(ctx, s.repo); err != nil {
		s.fail(w, err)
		return
	}
	if !time.Now().Before(st.BlockedUntil) {
		st.BlockedUntil = time.Time{}
	}
	st.FetchedToday, _ = channels.DailyCount(ctx, s.repo, time.Now())
	st.LastRefresh, _ = channels.LastRefresh(ctx, s.repo)

	var total channels.ChannelSummary
	for _, c := range sums {
		total.Videos += c.Videos
		total.Transcripts += c.Transcripts
		total.Failing += c.Failing
		total.GaveUp += c.GaveUp
	}
	s.render(w, "index", map[string]any{
		"Channels": sums, "Total": total, "Status": st,
	})
}

func (s *server) handleChannel(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ch, err := s.repo.GetChannel(ctx, r.PathValue("id"))
	if errors.Is(err, channels.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	all, err := s.repo.ListVideoStatuses(ctx, ch.ID)
	if err != nil {
		s.fail(w, err)
		return
	}

	show := r.URL.Query().Get("show")
	counts := map[string]int{"all": len(all)}
	var videos []channels.VideoStatus
	for _, v := range all {
		state := videoState(v)
		counts[state]++
		if show == "" || show == "all" || show == state {
			videos = append(videos, v)
		}
	}
	if show == "" {
		show = "all"
	}
	s.render(w, "channel", map[string]any{
		"Channel": ch, "Videos": videos, "Show": show, "Counts": counts,
		"Tabs": []string{"all", "fetched", "pending", "failing", "gave up"},
	})
}

// videoState is the transcript state the channel page filters on.
func videoState(v channels.VideoStatus) string {
	switch {
	case v.HasTranscript:
		return "fetched"
	case v.GaveUp():
		return "gave up"
	case v.Attempts > 0:
		return "failing"
	default:
		return "pending"
	}
}

// paragraph is one paragraph of a transcript with the time it starts.
type paragraph struct {
	Start float64 // seconds
	HTML  template.HTML
}

func (s *server) handleVideo(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := r.PathValue("id")
	video, err := s.repo.GetVideo(ctx, id)
	if errors.Is(err, channels.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	ch, _ := s.repo.GetChannel(ctx, video.ChannelID)

	t, err := s.repo.GetTranscript(ctx, id)
	if errors.Is(err, channels.ErrNotFound) {
		s.render(w, "video", map[string]any{"Video": video, "Channel": ch})
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}

	q := strings.TrimSpace(r.URL.Query().Get("q"))
	paras, err := paragraphs(t.Lines, q)
	if err != nil {
		s.fail(w, fmt.Errorf("process transcript %s: %w", id, err))
		return
	}
	words := 0
	for _, l := range t.Lines {
		words += len(l.Words)
	}
	s.render(w, "video", map[string]any{
		"Video": video, "Channel": ch, "Transcript": t, "Paragraphs": paras,
		"Q": q, "TimedWords": words,
	})
}

// paragraphs smooshes a transcript's lines and splits the text into
// paragraphs, each with the start time of the caption it begins in. Matches
// of q, if any, are marked.
func paragraphs(lines []yttranscript.TranscriptLine, q string) ([]paragraph, error) {
	sm, err := yttranscript.ProcessTranscript(&yttranscript.TranscriptRaw{Lines: lines})
	if err != nil {
		return nil, err
	}
	var out []paragraph
	offset := 0
	for _, p := range strings.Split(sm.Text, "\n\n") {
		out = append(out, paragraph{Start: timeAt(sm.Indexes, offset), HTML: highlight(p, q)})
		offset += len(p) + 2
	}
	return out, nil
}

// timeAt returns the start time of the caption holding byte offset off.
func timeAt(idx []yttranscript.IndexEntry, off int) float64 {
	i := sort.Search(len(idx), func(i int) bool { return idx[i].Offset > off })
	if i == 0 {
		if len(idx) > 0 {
			return idx[0].Timestamp
		}
		return 0
	}
	return idx[i-1].Timestamp
}

// highlight escapes text and wraps each case-insensitive match of q in
// <mark>.
func highlight(text, q string) template.HTML {
	if q == "" {
		return template.HTML(template.HTMLEscapeString(text))
	}
	var b strings.Builder
	lower, lq := strings.ToLower(text), strings.ToLower(q)
	for {
		i := strings.Index(lower, lq)
		// ToLower can change byte lengths outside ASCII; fall back to
		// plain text rather than cut a character in half.
		if i < 0 || len(lower) != len(text) {
			b.WriteString(template.HTMLEscapeString(text))
			return template.HTML(b.String())
		}
		b.WriteString(template.HTMLEscapeString(text[:i]))
		b.WriteString("<mark>")
		b.WriteString(template.HTMLEscapeString(text[i : i+len(lq)]))
		b.WriteString("</mark>")
		text, lower = text[i+len(lq):], lower[i+len(lq):]
	}
}

// snippet is a passage around one search match.
type snippet struct {
	Start float64
	HTML  template.HTML
}

const (
	searchLimit     = 50  // transcripts per search
	snippetsPerHit  = 3   // passages shown per transcript
	snippetRadius   = 160 // bytes of context each side of a match
	minSearchLength = 2
)

func (s *server) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	data := map[string]any{"Q": q}
	if len(q) < minSearchLength {
		s.render(w, "search", data)
		return
	}
	hits, err := s.repo.SearchTranscripts(r.Context(), q, searchLimit)
	if err != nil {
		s.fail(w, err)
		return
	}
	type result struct {
		Hit      channels.SearchHit
		Snippets []snippet
		More     int
	}
	var results []result
	for _, h := range hits {
		t, err := s.repo.GetTranscript(r.Context(), h.Video.ID)
		if err != nil {
			continue
		}
		snips, more := snippets(t.Lines, q)
		results = append(results, result{Hit: h, Snippets: snips, More: more})
	}
	data["Results"] = results
	data["Capped"] = len(hits) == searchLimit
	s.render(w, "search", data)
}

// snippets returns passages around the first matches of q in the smooshed
// transcript, and how many more matches there are.
func snippets(lines []yttranscript.TranscriptLine, q string) ([]snippet, int) {
	sm, err := yttranscript.ProcessTranscript(&yttranscript.TranscriptRaw{Lines: lines})
	if err != nil {
		return nil, 0
	}
	text := sm.Text
	lower, lq := strings.ToLower(text), strings.ToLower(q)
	if len(lower) != len(text) { // see highlight
		lower, lq = text, q
	}
	var out []snippet
	more := 0
	for from := 0; ; {
		i := strings.Index(lower[from:], lq)
		if i < 0 {
			break
		}
		i += from
		from = i + len(lq)
		if len(out) == snippetsPerHit {
			more++
			continue
		}
		lo, hi := wordBoundary(text, i-snippetRadius, -1), wordBoundary(text, i+len(lq)+snippetRadius, 1)
		passage := strings.ReplaceAll(text[lo:hi], "\n\n", " ")
		if lo > 0 {
			passage = "… " + passage
		}
		if hi < len(text) {
			passage += " …"
		}
		out = append(out, snippet{Start: timeAt(sm.Indexes, i), HTML: highlight(passage, q)})
	}
	return out, more
}

// wordBoundary moves off, clamped to text, to the nearest space in
// direction dir (-1 back, 1 forward), so a snippet doesn't start or end
// mid-word.
func wordBoundary(text string, off, dir int) int {
	if off <= 0 {
		return 0
	}
	if off >= len(text) {
		return len(text)
	}
	for off > 0 && off < len(text) && text[off] != ' ' {
		off += dir
	}
	return off
}

// clock formats seconds as m:ss or h:mm:ss.
func clock(sec float64) string {
	t := int(sec)
	if t >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", t/3600, t%3600/60, t%60)
	}
	return fmt.Sprintf("%d:%02d", t/60, t%60)
}

// ytLink is a YouTube link to a video at a time in seconds.
func ytLink(videoID string, sec float64) string {
	return fmt.Sprintf("https://www.youtube.com/watch?v=%s&t=%ds", videoID, int(sec))
}

// ago describes how long ago t was, roughly.
func ago(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%d days ago", int(d.Hours()/24))
	}
}
