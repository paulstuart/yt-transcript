package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	yttranscript "github.com/paulstuart/yt-transcript"
)

func main() {
	var (
		videoID  string
		lang     string
		raw      bool
		indent   bool
		filename string
		input    string
		timeout  int
	)

	flag.StringVar(&filename, "filename", "", "filename to save to (or stdout)")
	flag.StringVar(&videoID, "video", "", "YouTube video ID or URL to fetch")
	flag.StringVar(&input, "input", "", "read a saved transcript from this file instead of fetching (- for stdin)")
	flag.StringVar(&lang, "lang", "en", "Language code for transcript (default: en)")
	flag.BoolVar(&raw, "raw", false, "Do not process transcript into smooshed text")
	flag.BoolVar(&indent, "indent", false, "indent and format JSON output")
	flag.IntVar(&timeout, "timeout", 10, "Timeout in seconds for fetching transcript")
	flag.Parse()

	if (videoID == "") == (input == "") {
		fmt.Fprintln(os.Stderr, "Error: give exactly one of -video or -input")
		flag.Usage()
		os.Exit(1)
	}

	var w io.Writer = os.Stdout
	if filename != "" {
		f, err := os.Create(filename)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error creating file %s: %v\n", filename, err)
			os.Exit(1)
		}
		//nolint:errcheck // close of input is irrelevant here
		defer f.Close()
		w = f
	}

	enc := json.NewEncoder(w)
	if indent {
		enc.SetIndent("", "  ")
	}

	var (
		transcript *yttranscript.TranscriptRaw
		err        error
	)
	if input != "" {
		transcript, err = readTranscript(input)
	} else {
		client := yttranscript.NewClient(timeout)
		transcript, err = client.FetchRawTranscript(videoID, &yttranscript.TranscriptConfig{Lang: lang})
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	var out any = transcript
	if !raw {
		smooshed, err := yttranscript.ProcessTranscript(transcript)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error processing transcript: %v\n", err)
			os.Exit(1)
		}
		out = &yttranscript.TranscriptResult{
			Info:     yttranscript.GetInfo(transcript),
			Smooshed: smooshed,
		}
	}

	if err := enc.Encode(out); err != nil {
		fmt.Fprintf(os.Stderr, "Error encoding JSON: %v\n", err)
		os.Exit(1)
	}
}

// readTranscript reads and parses a saved transcript; "-" means stdin.
func readTranscript(path string) (*yttranscript.TranscriptRaw, error) {
	var (
		data []byte
		err  error
	)
	if path == "-" {
		data, err = io.ReadAll(os.Stdin)
	} else {
		data, err = os.ReadFile(path)
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	t, err := yttranscript.ParseTranscript(data)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return t, nil
}
