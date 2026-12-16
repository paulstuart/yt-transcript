package yttranscript

import (
	"slices"
	"strings"
	"testing"
)

// fixtures are segment lists rebuilt from real fetches. See docs/PLAN_smoosh.md.
var fixtures = []string{
	"test_transcript.json",       // auto-generated, punctuated, overlapping cues
	"more_advanced_testing.json", // manual, unpunctuated, "\n" and NBSP inside cues
}

func TestProcessTranscript_Fixtures(t *testing.T) {
	for _, name := range fixtures {
		t.Run(name, func(t *testing.T) {
			transcript := loadFixture(t, name)
			result, err := ProcessTranscript(transcript)
			if err != nil {
				t.Fatalf("ProcessTranscript() error = %v", err)
			}
			checkWhitespace(t, result.Text)
			checkWordsPreserved(t, transcript, result.Text)
			checkParagraphs(t, result.Text)
			checkIndex(t, transcript, result)
		})
	}
}

// checkWhitespace: the only whitespace allowed is single spaces between words
// and "\n\n" between paragraphs.
func checkWhitespace(t *testing.T, text string) {
	t.Helper()
	if text != strings.TrimSpace(text) {
		t.Errorf("text has leading or trailing whitespace")
	}
	if n := strings.Count(text, " "); n > 0 {
		t.Errorf("text contains %d non-breaking spaces", n)
	}
	if n := strings.Count(text, "  "); n > 0 {
		t.Errorf("text contains %d double spaces", n)
	}
	if n := strings.Count(text, "\n\n\n"); n > 0 {
		t.Errorf("text contains %d runs of three or more newlines", n)
	}
	if n := strings.Count(strings.ReplaceAll(text, "\n\n", ""), "\n"); n > 0 {
		t.Errorf("text contains %d newlines that are not paragraph breaks", n)
	}
	for _, sep := range []string{" \n", "\n "} {
		if strings.Contains(text, sep) {
			t.Errorf("text contains %q", sep)
		}
	}
	for _, r := range []string{"\t", "\r", " ", "　"} {
		if strings.Contains(text, r) {
			t.Errorf("text contains %q", r)
		}
	}
}

// checkWordsPreserved: the output holds exactly the input's words, in order.
func checkWordsPreserved(t *testing.T, transcript *TranscriptRaw, text string) {
	t.Helper()
	var want []string
	for _, line := range transcript.Lines {
		want = append(want, strings.Fields(line.Text)...)
	}
	got := strings.Fields(text)
	if !slices.Equal(got, want) {
		t.Errorf("output words differ from input words: got %d words, want %d", len(got), len(want))
	}
}

// checkParagraphs: long transcripts are split, and no paragraph is too long.
func checkParagraphs(t *testing.T, text string) {
	t.Helper()
	paras := strings.Split(text, "\n\n")
	if len(text) > ParagraphMax && len(paras) < 2 {
		t.Fatalf("%d bytes of text but no paragraph breaks", len(text))
	}
	minLen, maxLen := len(text), 0
	for i, p := range paras {
		if p == "" {
			t.Errorf("paragraph %d is empty", i)
		}
		if len(p) > ParagraphMax && strings.Contains(p, " ") {
			t.Errorf("paragraph %d is %d bytes, over the %d maximum", i, len(p), ParagraphMax)
		}
		minLen, maxLen = min(minLen, len(p)), max(maxLen, len(p))
	}
	t.Logf("%d bytes, %d paragraphs, sizes %d..%d", len(text), len(paras), minLen, maxLen)
}

// checkIndex: there is one index entry per non-empty segment, offsets
// increase, and each offset is the start of its segment's first word.
func checkIndex(t *testing.T, transcript *TranscriptRaw, result *Smooshed) {
	t.Helper()
	var segs []TranscriptLine
	for _, line := range transcript.Lines {
		if len(strings.Fields(line.Text)) > 0 {
			segs = append(segs, line)
		}
	}
	if len(result.Indexes) != len(segs) {
		t.Fatalf("got %d index entries, want %d", len(result.Indexes), len(segs))
	}
	text := result.Text
	prev := -1
	for i, idx := range result.Indexes {
		seg := segs[i]
		if idx.Timestamp != seg.Start {
			t.Errorf("index %d: timestamp %.3f, want %.3f", i, idx.Timestamp, seg.Start)
		}
		if idx.Offset <= prev || idx.Offset >= len(text) {
			t.Errorf("index %d: offset %d out of order or out of range (prev %d, len %d)",
				i, idx.Offset, prev, len(text))
			continue
		}
		prev = idx.Offset
		if idx.Offset > 0 && text[idx.Offset-1] != ' ' && text[idx.Offset-1] != '\n' {
			t.Errorf("index %d: offset %d is mid-word", i, idx.Offset)
		}
		words := strings.Fields(seg.Text)
		rest := text[idx.Offset:]
		got := strings.Fields(rest[:min(len(rest), len(seg.Text)+len(words)+2)])
		if len(got) < len(words) || !slices.Equal(got[:len(words)], words) {
			t.Errorf("index %d (%.3f) at offset %d: want words %q, got %q",
				i, seg.Start, idx.Offset, words, got[:min(len(got), len(words))])
		}
	}
}

func TestProcessTranscript_SentenceEndsMidSegment(t *testing.T) {
	// Sentence ends fall inside cues, never at a cue end.
	var lines []TranscriptLine
	sentence := "this is a sentence that keeps on going for a while. And then"
	for i := range 60 {
		lines = append(lines, TranscriptLine{Text: sentence, Start: float64(i) * 3, Duration: 4})
	}
	result, err := ProcessTranscript(&TranscriptRaw{Lines: lines})
	if err != nil {
		t.Fatal(err)
	}
	paras := strings.Split(result.Text, "\n\n")
	if len(paras) < 2 {
		t.Fatalf("no paragraph breaks in %d bytes", len(result.Text))
	}
	for i, p := range paras[:len(paras)-1] {
		if !strings.HasSuffix(p, ".") {
			t.Errorf("paragraph %d does not end at a sentence end: ...%q", i, p[max(0, len(p)-30):])
		}
	}
	checkIndex(t, &TranscriptRaw{Lines: lines}, result)
}

func TestProcessTranscript_ClosingQuoteAfterSentenceEnd(t *testing.T) {
	var lines []TranscriptLine
	for i := range 60 {
		lines = append(lines, TranscriptLine{
			Text:  `and he said "stop right there." then we all went home again`,
			Start: float64(i) * 3, Duration: 4,
		})
	}
	result, err := ProcessTranscript(&TranscriptRaw{Lines: lines})
	if err != nil {
		t.Fatal(err)
	}
	paras := strings.Split(result.Text, "\n\n")
	if len(paras) < 2 {
		t.Fatalf("no paragraph breaks in %d bytes", len(result.Text))
	}
	for i, p := range paras[:len(paras)-1] {
		if !strings.HasSuffix(p, `there."`) {
			t.Errorf("paragraph %d should end after the closing quote: ...%q", i, p[max(0, len(p)-30):])
		}
	}
}

func TestProcessTranscript_UnpunctuatedBreaksAtPause(t *testing.T) {
	// Even pacing, except one long silence before segment 20.
	var lines []TranscriptLine
	start := 0.0
	for i := range 40 {
		if i == 20 {
			start += 10
		}
		lines = append(lines, TranscriptLine{Text: "some words without any punctuation at all", Start: start, Duration: 3})
		start += 2.5
	}
	result, err := ProcessTranscript(&TranscriptRaw{Lines: lines})
	if err != nil {
		t.Fatal(err)
	}
	off := result.Indexes[20].Offset
	if !strings.HasSuffix(result.Text[:off], "\n\n") {
		t.Errorf("no paragraph break at the long pause before segment 20: %q", result.Text[max(0, off-20):off+10])
	}
	checkIndex(t, &TranscriptRaw{Lines: lines}, result)
}

func TestProcessTranscript_UnpunctuatedBreaksAtWordTimedPause(t *testing.T) {
	// Cues start evenly, so their start times show no pause. The word times
	// show one: segment 19's words are all said in its first 0.7s, leaving
	// a silence before segment 20.
	var lines []TranscriptLine
	for i := range 40 {
		start := 3.0 * float64(i)
		step := 0.45 // seconds per word
		if i == 19 {
			step = 0.1
		}
		line := TranscriptLine{Text: "some words without any punctuation at all", Start: start, Duration: 3}
		for j, w := range strings.Fields(line.Text) {
			line.Words = append(line.Words, Word{Text: w, Start: start + step*float64(j)})
		}
		lines = append(lines, line)
	}
	breakAt20 := func(lines []TranscriptLine) bool {
		result, err := ProcessTranscript(&TranscriptRaw{Lines: lines})
		if err != nil {
			t.Fatal(err)
		}
		checkIndex(t, &TranscriptRaw{Lines: lines}, result)
		return strings.HasSuffix(result.Text[:result.Indexes[20].Offset], "\n\n")
	}
	if !breakAt20(lines) {
		t.Error("no paragraph break at the word-timed pause before segment 20")
	}

	// Without word times, the same cues give no reason to break there.
	for i := range lines {
		lines[i].Words = nil
	}
	if breakAt20(lines) {
		t.Error("broke before segment 20 without word times; the test shows nothing")
	}
}

func TestProcessTranscript_ShortTextHasNoBreaks(t *testing.T) {
	lines := []TranscriptLine{
		{Text: "One sentence.", Start: 0, Duration: 1},
		{Text: "Two sentences.", Start: 1, Duration: 1},
		{Text: "Three sentences.", Start: 2, Duration: 1},
	}
	result, err := ProcessTranscript(&TranscriptRaw{Lines: lines})
	if err != nil {
		t.Fatal(err)
	}
	if want := "One sentence. Two sentences. Three sentences."; result.Text != want {
		t.Errorf("got %q, want %q", result.Text, want)
	}
}

func TestProcessTranscript_AllEmpty(t *testing.T) {
	_, err := ProcessTranscript(&TranscriptRaw{Lines: []TranscriptLine{{Text: "  \n", Start: 0}}})
	if err == nil {
		t.Error("want an error for a transcript with no words")
	}
}
