package yttranscript

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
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
	if !reflect.DeepEqual(got.Lines, want) {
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
			{Text: "world", Start: 2, Duration: 2, Words: []Word{{Text: "world", Start: 2.1}}},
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
	if got.VideoID != in.VideoID || got.IsGenerated != in.IsGenerated || !reflect.DeepEqual(got.Lines, in.Lines) {
		t.Errorf("got %+v, want %+v", got, in)
	}
}

func TestParseTranscript_Unsupported(t *testing.T) {
	for name, data := range map[string]string{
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

// The real files for msh1mcQhMTQ are the same auto-generated track in two
// formats, fetched on 2026-12-15.
func TestParseTranscript_AutoJSON3AndSrv3(t *testing.T) {
	parse := func(name string) []TranscriptLine {
		t.Helper()
		data, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		got, err := ParseTranscript(data)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return got.Lines
	}
	j3 := parse("msh1mcQhMTQ.auto.json3")
	s3 := parse("msh1mcQhMTQ.auto.srv3")

	if !reflect.DeepEqual(j3, s3) {
		t.Errorf("json3 and srv3 parse differently:\njson3 %+v\nsrv3  %+v", j3, s3)
	}
	if len(j3) != 27 {
		t.Errorf("got %d lines, want 27", len(j3))
	}
	first := TranscriptLine{
		Text: "Can you have super low LDL cholesterol", Start: 0.32, Duration: 4.64,
		Words: []Word{
			{"Can", 0.32}, {"you", 0.56}, {"have", 0.719}, {"super", 0.96},
			{"low", 1.439}, {"LDL", 1.92}, {"cholesterol", 2.48},
		},
	}
	if !reflect.DeepEqual(j3[0], first) {
		t.Errorf("first line:\ngot  %+v\nwant %+v", j3[0], first)
	}
	for i, line := range j3 {
		if got := wordsText(line.Words); got != line.Text {
			t.Errorf("line %d: words %q don't match text %q", i, got, line.Text)
		}
		for j := 1; j < len(line.Words); j++ {
			if line.Words[j].Start < line.Words[j-1].Start {
				t.Errorf("line %d: word %d starts before the one before it", i, j)
			}
		}
	}
	if strings.Contains(j3[len(j3)-1].Text, "&#39;") {
		t.Error("entity left unescaped")
	}
}

func wordsText(words []Word) string {
	parts := make([]string, len(words))
	for i, w := range words {
		parts[i] = w.Text
	}
	return strings.Join(parts, " ")
}

// The real manual-caption files for MqC3tudPH6w, fetched on 2026-12-15: the
// same video as testdata/more_advanced_testing.json.
func TestParseTranscript_ManualJSON3AndSrv3Files(t *testing.T) {
	var parsed [2][]TranscriptLine
	for i, name := range []string{"MqC3tudPH6w.manual.json3", "MqC3tudPH6w.manual.srv3"} {
		data, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		got, err := ParseTranscript(data)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		parsed[i] = got.Lines
	}
	j3, s3 := parsed[0], parsed[1]
	if !reflect.DeepEqual(j3, s3) {
		t.Fatal("json3 and srv3 parse differently")
	}
	if len(j3) != 464 {
		t.Errorf("got %d lines, want 464", len(j3))
	}
	for i, line := range j3 {
		if len(line.Words) > 0 {
			t.Fatalf("line %d has word times; a manual track has none", i)
		}
	}
	want := TranscriptLine{
		// YouTube's text has a non-breaking space before each line break.
		Text:     "hello everyone thanks for coming in i'll I'll\u00a0\ntry to make it positive I guess i think it's",
		Start:    6.32,
		Duration: 4.64,
	}
	if !reflect.DeepEqual(j3[1], want) {
		t.Errorf("line 1:\ngot  %+v\nwant %+v", j3[1], want)
	}
}

// Manual tracks put a cue's whole text in one seg or <p>, with no word times.
func TestParseTranscript_ManualJSON3AndSrv3(t *testing.T) {
	want := []TranscriptLine{
		{Text: "it's a test", Start: 0.08, Duration: 2.96},
		{Text: "Tom & Jerry\nare here", Start: 3.04, Duration: 4.32},
	}
	for name, data := range map[string]string{
		"json3": `{"wireMagic":"pb3","events":[
			{"tStartMs":0,"dDurationMs":60000,"id":1},
			{"tStartMs":80,"dDurationMs":2960,"segs":[{"utf8":"it's a test"}]},
			{"tStartMs":3040,"dDurationMs":4320,"segs":[{"utf8":"Tom & Jerry\nare here"}]}]}`,
		"srv3": `<?xml version="1.0" encoding="utf-8" ?><timedtext format="3"><body>
			<p t="80" d="2960">it&#39;s a test</p>
			<p t="3040" d="4320">Tom &amp; Jerry
are here</p></body></timedtext>`,
	} {
		t.Run(name, func(t *testing.T) {
			got, err := ParseTranscript([]byte(data))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got.Lines, want) {
				t.Errorf("got  %+v\nwant %+v", got.Lines, want)
			}
		})
	}
}
