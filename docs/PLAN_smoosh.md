# Plan: make the smoosher robust

`ProcessTranscript` (`processor.go`) joins YouTube caption segments into
"smooshed" text with paragraph breaks and a byte-offset index. On real
transcripts the paragraphs come out badly. This document records what is
wrong, the evidence, and the planned fix.

## Why YouTube's segments are awkward

Caption segments are on-screen display cues, not units of speech.

- **Auto-generated captions:** each segment is one display line, about six
  words, shown in a rolling two-line window. Its `duration` is how long the
  line stays on screen, so it overlaps the next segment. In
  `testdata/test_transcript.json`, 375 of 376 segments overlap the next one.
- **Manual captions:** segments are whatever cues the uploader's file had,
  often two lines joined by `\n`, sometimes padded with non-breaking spaces.

In both cases, sentences cross segment boundaries freely.

## Problems found

Measured by rebuilding segments from saved outputs (each index offset marks
where a segment starts) and running them through the current
`ProcessTranscript`:

| Problem | Evidence |
| --- | --- |
| Sentence ends are only seen when they fall at the end of a segment | `geekom_ai_max.json` (auto, punctuated): 303 of 370 sentence ends are mid-segment. Paragraphs range from 9 to 1,730 bytes |
| Unpunctuated transcripts get no breaks, even at long pauses, because the gap check only runs after a sentence end | `more_advanced_testing.json`: one 45 KB paragraph. `rick.json`: one paragraph |
| Line breaks and non-breaking spaces inside segments pass straight through, because `TrimSpace` only trims the ends | `more_advanced_testing.json`: 462 `\n` and 462 NBSP mid-sentence |
| The pause test measures start-to-start time, which includes the time spent speaking the line, not silence | Overlapping durations mean `start + duration` can't measure silence either |

The tests don't catch any of these. A transcript with no paragraph breaks only
produces a `t.Log` warning.

## Planned approach

1. **Normalize whitespace in each segment.** Collapse every run of whitespace,
   including `\n` and NBSP, to a single space (`strings.Fields` and join).
2. **Join first, split later.** Build the full text with the index of segment
   start offsets, then work on the joined text rather than segment by segment.
3. **Find sentence ends in the joined text.** Match `.`, `?` or `!`, optionally
   followed by a closing quote or bracket, then whitespace. Don't rely on
   segment ends.
4. **Break paragraphs by size, then by pauses.** Break at the sentence end
   nearest a target length. For unpunctuated text, fall back to the largest
   start-to-start gaps, and if there are none, to word count. Break only at
   segment boundaries in the fallback, so the index stays exact.
5. **Keep the index valid.** Inserting `\n\n` shifts later offsets, so recompute
   them, and add a test that every index offset lands on the start of its
   segment's text.

## Tests to add

- A regression fixture built from `more_advanced_testing.json`, now
  `testdata/more_advanced_testing.json`. Fixtures from `rick.json` and
  `geekom_ai_max.json` were dropped: `test_transcript.json` and synthetic tests
  cover the same cases, and `rick.json` is full song lyrics.
- No output contains `\n` other than paragraph breaks, and none contains NBSP
  or double spaces.
- Unpunctuated input still gets paragraphs, and no paragraph exceeds a set
  maximum.
- Every index offset points at the first word of its segment.

## To investigate

- YouTube also serves the `srv3` and `json3` caption formats. For
  auto-generated captions they appear to carry per-word timing. If so, the
  fetcher could request one of them and the smoosher could detect real pauses
  and time sentences precisely. Check before building step 4 on start-to-start
  gaps.
- Offsets are bytes. Decide whether to also offer character offsets for Python
  and JavaScript consumers.

## Later

Pulling the audio and running a local speech-to-text model such as Whisper
would give an independent, word-timed transcript to compare against
YouTube's. That would be a separate pipeline tool, not part of the smoosher.
