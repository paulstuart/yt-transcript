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
		timeout  int
	)

	flag.StringVar(&filename, "filename", "", "filename to save to (or stdout)")
	flag.StringVar(&videoID, "video", "", "YouTube video ID or URL (required)")
	flag.StringVar(&lang, "lang", "en", "Language code for transcript (default: en)")
	flag.BoolVar(&raw, "raw", false, "Do not process transcript into smooshed text")
	flag.BoolVar(&indent, "indent", false, "indent and format JSON output")
	flag.IntVar(&timeout, "timeout", 10, "Timeout in seconds for fetching transcript")
	flag.Parse()

	if videoID == "" {
		fmt.Fprintln(os.Stderr, "Error: -video flag is required")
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

	// Create client and fetch transcript
	client := yttranscript.NewClient(timeout)
	config := &yttranscript.TranscriptConfig{
		Lang: lang,
	}

	if raw {
		result, err := client.FetchRawTranscript(videoID, config)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error fetching transcript: %v\n", err)
			os.Exit(1)
		}

		if err := enc.Encode(result); err != nil {
			fmt.Fprintf(os.Stderr, "Error encoding JSON: %v\n", err)
			os.Exit(1)
		}
		return
	}

	// Process into smooshed format
	smooshed, err := client.FetchTranscript(videoID, config)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error processing transcript: %v\n", err)
		os.Exit(1)
	}

	// Output smooshed result
	if err := enc.Encode(smooshed); err != nil {
		fmt.Fprintf(os.Stderr, "Error encoding JSON: %v\n", err)
		os.Exit(1)
	}
}
