package yttranscript

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
)

func TestParseTranscript_PlainXML(t *testing.T) {
	// YouTube double-escapes entities in the plain format.
	data := "\xef\xbb\xbf" + `<?xml version="1.0" encoding="utf-8" ?>
<transcript>
<text start="0.08" dur="2.96">it&amp;#39;s a test</text>
<text start="1.44" dur="3.6">  </text>
<text start="3.04" dur="4.32">Tom &amp;amp; Jerry</text>
</transcript>
`
	got, err := ParseTranscript([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	want := []TranscriptLine{
		{Text: "it's a test", Start: 0.08, Duration: 2.96},
		{Text: "Tom & Jerry", Start: 3.04, Duration: 4.32},
	}
	if !slices.Equal(got.Lines, want) {
		t.Errorf("got %+v, want %+v", got.Lines, want)
	}
}

func TestParseTranscript_RawJSONRoundTrip(t *testing.T) {
	in := &TranscriptRaw{
		VideoID:      "MqC3tudPH6w",
		LanguageCode: "en",
		IsGenerated:  true,
		Lines: []TranscriptLine{
			{Text: "hello", Start: 1, Duration: 2},
			{Text: "world", Start: 2, Duration: 2},
		},
	}
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseTranscript(data)
	if err != nil {
		t.Fatal(err)
	}
	if got.VideoID != in.VideoID || got.IsGenerated != in.IsGenerated || !slices.Equal(got.Lines, in.Lines) {
		t.Errorf("got %+v, want %+v", got, in)
	}
}

func TestParseTranscript_Unsupported(t *testing.T) {
	for name, data := range map[string]string{
		"srv3":       `<?xml version="1.0" encoding="utf-8" ?><timedtext format="3"><body><p t="80" d="2960">hi</p></body></timedtext>`,
		"json3":      `{"wireMagic":"pb3","events":[{"tStartMs":80,"segs":[{"utf8":"hi"}]}]}`,
		"other xml":  `<tt><body/></tt>`,
		"other json": `{"text":"hi"}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ParseTranscript([]byte(data))
			if !errors.Is(err, ErrUnsupportedFormat) {
				t.Errorf("got error %v, want ErrUnsupportedFormat", err)
			}
		})
	}
}

func TestParseTranscript_Invalid(t *testing.T) {
	for name, data := range map[string]string{
		"empty":     " \n",
		"plain":     "WEBVTT\n\n00:00.000 --> 00:01.000\nhi\n",
		"bad json":  `{"Lines": [`,
		"bad xml":   `<transcript><text start="x">hi</text></transcript>`,
		"json list": `[1, 2]`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseTranscript([]byte(data)); err == nil {
				t.Error("want an error")
			}
		})
	}
}
