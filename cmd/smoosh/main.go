package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"

	yttranscript "github.com/paulstuart/yt-transcript"
	"github.com/paulstuart/yt-transcript/channels"
)

func main() {
	var (
		dbPath  string
		outFile string
		gap     float64
		target  int
		maxLen  int
		raw     bool
	)

	flag.StringVar(&dbPath, "db", "channels.db", "path to SQLite database")
	flag.StringVar(&outFile, "o", "", "output file (default: stdout)")
	flag.Float64Var(&gap, "gap", yttranscript.ParagraphGap,
		"estimated silence (seconds) that counts as a pause, for text with no sentence ends")
	flag.IntVar(&target, "target", yttranscript.ParagraphTarget,
		"preferred paragraph length, in bytes")
	flag.IntVar(&maxLen, "max", yttranscript.ParagraphMax,
		"longest paragraph, in bytes, unless a single word is longer")
	flag.BoolVar(&raw, "raw", false, "dump raw transcript lines (start, duration, text) instead of smooshing")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: smoosh [flags] <video-id>\n\n")
		fmt.Fprintf(os.Stderr, "  Re-smoosh stored transcript lines and write the result.\n\n")
		fmt.Fprintf(os.Stderr, "Flags:\n")
		flag.PrintDefaults()
	}
	flag.Parse()

	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(1)
	}
	videoID := flag.Arg(0)

	repo, err := channels.NewSQLiteRepo(dbPath)
	if err != nil {
		slog.Error("open database", "db", dbPath, "err", err)
		os.Exit(1)
	}
	defer repo.Close()

	t, err := repo.GetTranscript(context.TODO(), videoID)
	if err != nil {
		slog.Error("get transcript", "video", videoID, "err", err)
		os.Exit(1)
	}

	var w io.Writer = os.Stdout
	if outFile != "" {
		f, err := os.Create(outFile)
		if err != nil {
			slog.Error("create output file", "path", outFile, "err", err)
			os.Exit(1)
		}
		defer f.Close()
		w = f
	}

	if raw {
		var prior float64
		for _, line := range t.Lines {
			fmt.Fprintf(w, "[%7.2f | %5.2f  +%5.2f] %s\n", line.Start, prior, line.Duration, line.Text)
			prior = line.Start + line.Duration
		}
		return
	}

	yttranscript.ParagraphGap = gap
	yttranscript.ParagraphTarget = target
	yttranscript.ParagraphMax = maxLen

	tr := &yttranscript.TranscriptRaw{
		VideoID: videoID,
		Lines:   t.Lines,
	}
	smooshed, err := yttranscript.ProcessTranscript(tr)
	if err != nil {
		slog.Error("process transcript", "video", videoID, "err", err)
		os.Exit(1)
	}

	if _, err := fmt.Fprintln(w, smooshed.Text); err != nil {
		slog.Error("write output", "err", err)
		os.Exit(1)
	}
}
