package yttranscript

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// ErrUnsupportedFormat is returned by ParseTranscript for caption formats it
// recognizes but cannot read yet.
var ErrUnsupportedFormat = errors.New("unsupported caption format")

// ParseTranscript reads a transcript saved earlier, working out its format
// from the content. It reads:
//
//   - YouTube's json3 format ({"events": […]}), what this package's fetcher
//     downloads;
//   - YouTube's srv3 XML (<timedtext><body><p t d>…</p>);
//   - YouTube's plain timedtext XML (<transcript><text start dur>…</text>);
//   - the JSON that `yttranscript -raw` writes (a TranscriptRaw).
//
// json3 and srv3 carry per-word start times for auto-generated tracks; they
// end up in each line's Words.
func ParseTranscript(data []byte) (*TranscriptRaw, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")) // UTF-8 BOM
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, errors.New("empty transcript input")
	}
	switch trimmed[0] {
	case '<':
		return parseXMLTranscript(trimmed)
	case '{':
		return parseJSONTranscript(trimmed)
	default:
		return nil, errors.New("transcript input is neither XML nor JSON")
	}
}

func parseXMLTranscript(data []byte) (*TranscriptRaw, error) {
	root, err := xmlRoot(data)
	if err != nil {
		return nil, fmt.Errorf("read transcript XML: %w", err)
	}
	switch root {
	case "transcript":
		lines, err := parseTranscriptXML(string(data))
		if err != nil {
			return nil, err
		}
		return &TranscriptRaw{Lines: lines}, nil
	case "timedtext":
		lines, err := parseSrv3(data)
		if err != nil {
			return nil, err
		}
		return &TranscriptRaw{Lines: lines}, nil
	default:
		return nil, fmt.Errorf("XML with root element <%s>: %w", root, ErrUnsupportedFormat)
	}
}

// xmlRoot returns the name of the document's root element.
func xmlRoot(data []byte) (string, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := dec.Token()
		if err != nil {
			return "", err
		}
		if el, ok := tok.(xml.StartElement); ok {
			return el.Name.Local, nil
		}
	}
}

func parseJSONTranscript(data []byte) (*TranscriptRaw, error) {
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		return nil, fmt.Errorf("read transcript JSON: %w", err)
	}
	if _, ok := keys["events"]; ok {
		lines, err := parseJSON3(data)
		if err != nil {
			return nil, err
		}
		return &TranscriptRaw{Lines: lines}, nil
	}
	if _, ok := keys["Lines"]; !ok {
		return nil, fmt.Errorf("JSON without a Lines field: %w", ErrUnsupportedFormat)
	}
	var raw TranscriptRaw
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("read transcript JSON: %w", err)
	}
	return &raw, nil
}

// captionWord is a word as the timed caption formats give it: its text, with
// any leading space, and its offset from the start of its cue.
type captionWord struct {
	text     string
	offsetMs int64
}

// captionLine builds a TranscriptLine from a cue's start and duration in
// milliseconds and its words. Whitespace in the text is left for the
// smoosher to normalize. Words is set only if at least one word after the
// first has its own offset, so a manual track's one-piece cues get none.
// Cues with no text, such as the line-break cues json3 and srv3 put
// between auto-generated lines, give ok == false.
func captionLine(startMs, durMs int64, words []captionWord) (line TranscriptLine, ok bool) {
	var b strings.Builder
	timed := false
	for i, w := range words {
		b.WriteString(w.text)
		if i > 0 && w.offsetMs != 0 {
			timed = true
		}
	}
	text := strings.TrimSpace(b.String())
	if text == "" {
		return TranscriptLine{}, false
	}
	line = TranscriptLine{
		Text:     text,
		Start:    float64(startMs) / 1000,
		Duration: float64(durMs) / 1000,
	}
	if timed {
		for _, w := range words {
			if t := strings.TrimSpace(w.text); t != "" {
				line.Words = append(line.Words, Word{
					Text:  t,
					Start: float64(startMs+w.offsetMs) / 1000,
				})
			}
		}
	}
	return line, true
}

// parseJSON3 reads YouTube's json3 caption format. Each event with segs is a
// cue; each seg is a word, or the whole text on a manual track.
func parseJSON3(data []byte) ([]TranscriptLine, error) {
	var doc struct {
		Events []struct {
			TStartMs    int64 `json:"tStartMs"`
			DDurationMs int64 `json:"dDurationMs"`
			Segs        []struct {
				UTF8      string `json:"utf8"`
				TOffsetMs int64  `json:"tOffsetMs"`
			} `json:"segs"`
		} `json:"events"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("read json3: %w", err)
	}
	var lines []TranscriptLine
	for _, ev := range doc.Events {
		words := make([]captionWord, len(ev.Segs))
		for i, sg := range ev.Segs {
			words[i] = captionWord{text: sg.UTF8, offsetMs: sg.TOffsetMs}
		}
		if line, ok := captionLine(ev.TStartMs, ev.DDurationMs, words); ok {
			lines = append(lines, line)
		}
	}
	return lines, nil
}

// parseSrv3 reads YouTube's srv3 caption XML. Each <p t d> is a cue. On
// auto-generated tracks its text is split into <s t> words, with t the
// offset from the cue's start; on manual tracks the text sits in the <p>.
func parseSrv3(data []byte) ([]TranscriptLine, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var lines []TranscriptLine
	var (
		inP            bool
		startMs, durMs int64
		words          []captionWord
	)
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read srv3 XML: %w", err)
		}
		switch tok := tok.(type) {
		case xml.StartElement:
			switch tok.Name.Local {
			case "p":
				inP, words = true, nil
				if startMs, err = msAttr(tok, "t"); err == nil {
					durMs, err = msAttr(tok, "d")
				}
			case "s":
				if inP {
					var off int64
					off, err = msAttr(tok, "t")
					words = append(words, captionWord{offsetMs: off})
				}
			case "br":
				if inP {
					words = append(words, captionWord{text: " "})
				}
			}
			if err != nil {
				return nil, fmt.Errorf("read srv3 XML: %w", err)
			}
		case xml.CharData:
			if !inP {
				continue
			}
			if len(words) == 0 {
				words = append(words, captionWord{})
			}
			words[len(words)-1].text += string(tok)
		case xml.EndElement:
			if tok.Name.Local == "p" && inP {
				inP = false
				if line, ok := captionLine(startMs, durMs, words); ok {
					lines = append(lines, line)
				}
			}
		}
	}
	return lines, nil
}

// msAttr returns the integer attribute name of el, or 0 if it is absent.
func msAttr(el xml.StartElement, name string) (int64, error) {
	for _, a := range el.Attr {
		if a.Name.Local == name {
			v, err := strconv.ParseInt(a.Value, 10, 64)
			if err != nil {
				return 0, fmt.Errorf("<%s %s=%q>: %w", el.Name.Local, name, a.Value, err)
			}
			return v, nil
		}
	}
	return 0, nil
}
