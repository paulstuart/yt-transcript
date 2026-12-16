package yttranscript

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// ParagraphGap is the estimated silence, in seconds, that counts as a pause
// worth breaking a paragraph at when the text has no sentence ends to use.
//
// YouTube cue durations overlap, so silence can't be read from them. When
// both cues have word start times (auto-generated json3 and srv3 tracks), it
// is the gap from the previous cue's last word to the next cue's first, less
// the time that last word takes to say. Otherwise it is the start-to-start
// gap of the cues, less the time the previous cue's text takes to say. Both
// use the transcript's median speaking rate.
var ParagraphGap = 2.0

// Paragraph sizing, in bytes of smooshed text.
var (
	ParagraphTarget = 600  // preferred paragraph length
	ParagraphMax    = 1200 // no paragraph is longer than this unless one word is
)

// sentenceEnd matches the end of a sentence and the space after it: '.', '?'
// or '!', optionally followed by closing quotes or brackets. The space is the
// last byte of the match.
var sentenceEnd = regexp.MustCompile(`[.?!]['"’”)\]]* `)

// segment is one non-empty caption cue placed in the joined text.
type segment struct {
	start  float64 // seconds
	offset int     // byte offset of its first word in the joined text
	pause  float64 // estimated silence before it, in seconds
	words  []Word  // word start times, if the caption format has them
}

// ProcessTranscript converts YouTube's caption cues into one smooshed text,
// split into paragraphs, with an index from each cue's start time to the byte
// offset of its first word.
//
// Cue boundaries say nothing about sentences, so the cues are first joined
// into a single line of text and paragraphs are found in that text:
//
//   - at the sentence end nearest ParagraphTarget bytes on;
//   - with no sentence end in reach, at the cue boundary after the longest
//     pause, if it is at least ParagraphGap;
//   - otherwise at the cue boundary nearest ParagraphTarget, or failing that
//     the nearest word boundary.
//
// No paragraph is longer than ParagraphMax unless a single word is.
func ProcessTranscript(transcript *TranscriptRaw) (*Smooshed, error) {
	text, segs := joinSegments(transcript.Lines)
	if len(segs) == 0 {
		return nil, fmt.Errorf("no captions available for this video")
	}
	estimatePauses(text, segs)

	breaks := findBreaks(text, segs)

	// Each break turns one space into "\n\n", moving everything after it on
	// by one byte.
	var b strings.Builder
	b.Grow(len(text) + len(breaks))
	last := 0
	for _, p := range breaks {
		b.WriteString(text[last:p])
		b.WriteString("\n\n")
		last = p + 1
	}
	b.WriteString(text[last:])

	index := make([]IndexEntry, len(segs))
	shift := 0
	for i, s := range segs {
		for shift < len(breaks) && breaks[shift] < s.offset {
			shift++
		}
		index[i] = IndexEntry{Timestamp: s.start, Offset: s.offset + shift}
	}

	return &Smooshed{Text: b.String(), Indexes: index}, nil
}

// joinSegments collapses all whitespace in each cue, including newlines and
// non-breaking spaces, to single spaces, and joins the non-empty cues with one
// space each.
func joinSegments(lines []TranscriptLine) (string, []segment) {
	var b strings.Builder
	segs := make([]segment, 0, len(lines))
	for _, line := range lines {
		words := strings.Fields(line.Text)
		if len(words) == 0 {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		segs = append(segs, segment{start: line.Start, offset: b.Len(), words: line.Words})
		b.WriteString(strings.Join(words, " "))
	}
	return b.String(), segs
}

// estimatePauses sets each segment's pause. Where it and the previous
// segment both have word times, the pause is the gap after the previous
// segment's last word, less the time that word takes to say. Otherwise it is
// the start-to-start gap from the previous segment, less the time the
// previous segment's text takes to say. Speaking time comes from the median
// rate in seconds per byte, measured between words where there are word
// times and between segments otherwise.
func estimatePauses(text string, segs []segment) {
	if len(segs) < 2 {
		return
	}
	if rate, ok := wordRate(segs); ok {
		for i := 1; i < len(segs); i++ {
			prev, cur := segs[i-1].words, segs[i].words
			if len(prev) == 0 || len(cur) == 0 {
				continue
			}
			last := prev[len(prev)-1]
			segs[i].pause = cur[0].Start - last.Start - rate*float64(len(last.Text)+1)
		}
	}
	size := func(i int) int { // bytes of segment i, with its trailing space
		if i+1 < len(segs) {
			return segs[i+1].offset - segs[i].offset
		}
		return len(text) - segs[i].offset + 1
	}
	rates := make([]float64, 0, len(segs)-1)
	for i := 1; i < len(segs); i++ {
		if gap := segs[i].start - segs[i-1].start; gap > 0 {
			rates = append(rates, gap/float64(size(i-1)))
		}
	}
	if len(rates) == 0 {
		return
	}
	slices.Sort(rates)
	rate := rates[len(rates)/2]
	for i := 1; i < len(segs); i++ {
		if len(segs[i-1].words) > 0 && len(segs[i].words) > 0 {
			continue // set from word times above
		}
		segs[i].pause = segs[i].start - segs[i-1].start - rate*float64(size(i-1))
	}
}

// wordRate returns the median speaking rate, in seconds per byte, between
// consecutive words within segments, counting each word's trailing space.
// ok is false if no segment has two timed words.
func wordRate(segs []segment) (rate float64, ok bool) {
	var rates []float64
	for _, s := range segs {
		for j := 1; j < len(s.words); j++ {
			w := s.words[j-1]
			if gap := s.words[j].Start - w.Start; gap > 0 {
				rates = append(rates, gap/float64(len(w.Text)+1))
			}
		}
	}
	if len(rates) == 0 {
		return 0, false
	}
	slices.Sort(rates)
	return rates[len(rates)/2], true
}

// findBreaks returns, in order, the offsets of the spaces in text that become
// paragraph breaks.
func findBreaks(text string, segs []segment) []int {
	var sentences []int // offsets of spaces after sentence ends
	for _, m := range sentenceEnd.FindAllStringIndex(text, -1) {
		sentences = append(sentences, m[1]-1)
	}
	// Spaces between segments, and the pause after each.
	bounds := make([]int, 0, len(segs))
	pauses := make([]float64, 0, len(segs))
	for _, s := range segs[1:] {
		bounds = append(bounds, s.offset-1)
		pauses = append(pauses, s.pause)
	}

	target, maxLen := ParagraphTarget, ParagraphMax
	if maxLen < 1 {
		maxLen = 1
	}
	target = min(max(target, 1), maxLen)
	minLen := target / 3

	var breaks []int
	for start := 0; len(text)-start > maxLen; {
		lo, hi := start+minLen, start+maxLen // a break at p gives a paragraph text[start:p]
		want := start + target

		p := nearest(sentences, lo, hi, want)
		if p < 0 {
			p = longestPause(bounds, pauses, lo, hi)
		}
		if p < 0 {
			p = nearest(bounds, lo, hi, want)
		}
		if p < 0 {
			p = nearestSpace(text, start+1, hi, want)
		}
		if p < 0 { // one word longer than maxLen
			next := strings.IndexByte(text[hi:], ' ')
			if next < 0 {
				break
			}
			p = hi + next
		}
		breaks = append(breaks, p)
		start = p + 1
	}
	return breaks
}

// nearest returns the value in sorted offs within [lo, hi] closest to want,
// or -1 if there is none.
func nearest(offs []int, lo, hi, want int) int {
	best := -1
	i, _ := slices.BinarySearch(offs, lo)
	for ; i < len(offs) && offs[i] <= hi; i++ {
		if best < 0 || abs(offs[i]-want) < abs(best-want) {
			best = offs[i]
		}
	}
	return best
}

// longestPause returns the boundary in [lo, hi] with the longest pause of at
// least ParagraphGap, or -1 if there is none.
func longestPause(bounds []int, pauses []float64, lo, hi int) int {
	best, bestPause := -1, ParagraphGap
	i, _ := slices.BinarySearch(bounds, lo)
	for ; i < len(bounds) && bounds[i] <= hi; i++ {
		if pauses[i] >= bestPause {
			best, bestPause = bounds[i], pauses[i]
		}
	}
	return best
}

// nearestSpace returns the space in text[lo:hi+1] closest to want, or -1.
func nearestSpace(text string, lo, hi, want int) int {
	hi = min(hi, len(text)-1)
	before := strings.LastIndexByte(text[lo:min(want, hi)+1], ' ')
	if before >= 0 {
		before += lo
	}
	after := -1
	if want < hi {
		if j := strings.IndexByte(text[want:hi+1], ' '); j >= 0 {
			after = want + j
		}
	}
	switch {
	case before < 0:
		return after
	case after < 0 || want-before <= after-want:
		return before
	default:
		return after
	}
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
