package yttranscript

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
)

// ErrUnsupportedFormat is returned by ParseTranscript for caption formats it
// recognizes but cannot read yet.
var ErrUnsupportedFormat = errors.New("unsupported caption format")

// ParseTranscript reads a transcript saved earlier, working out its format
// from the content. It reads:
//
//   - YouTube's plain timedtext XML (<transcript><text start dur>…</text>),
//     what this package's fetcher downloads;
//   - the JSON that `yttranscript -raw` writes (a TranscriptRaw).
//
// YouTube's srv3 XML and json3 formats are recognized and rejected with
// ErrUnsupportedFormat.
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
		return nil, fmt.Errorf("srv3 XML: %w", ErrUnsupportedFormat)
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
		return nil, fmt.Errorf("json3: %w", ErrUnsupportedFormat)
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
