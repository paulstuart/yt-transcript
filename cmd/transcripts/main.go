package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"os/signal"
	"syscall"
	"time"

	yttranscript "github.com/paulstuart/yt-transcript"
	"github.com/paulstuart/yt-transcript/channels"
)

func main() {
	var (
		dbPath    string
		logLevel  string
		logFile   string
		batchSize int
		delay     time.Duration
		jitter    time.Duration
		lang      string
		timeout   int
		cooldown  time.Duration
	)

	flag.StringVar(&dbPath, "db", "channels.db", "path to SQLite database")
	flag.StringVar(&logLevel, "log", "info", "log level: debug, info, warn, error")
	flag.StringVar(&logFile, "logfile", "", "append the log to this file (default: stderr)")
	flag.IntVar(&batchSize, "batch", 10, "number of transcripts to fetch per run")
	flag.DurationVar(&delay, "delay", 20*time.Second, "base delay between fetches")
	flag.DurationVar(&jitter, "jitter", 10*time.Second, "maximum random jitter added to delay")
	flag.StringVar(&lang, "lang", "en", "preferred transcript language")
	flag.IntVar(&timeout, "timeout", 90, "per-video timeout in seconds; the watch page gets half")
	flag.DurationVar(&cooldown, "cooldown", 24*time.Hour, "after a block, how long all runs make no requests")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: transcripts [flags] [channel]\n\n")
		fmt.Fprintf(os.Stderr, "Fetches transcripts for videos that don't have one yet, newest first.\n")
		fmt.Fprintf(os.Stderr, "With no channel, takes them round-robin from every channel.\n\n")
		fmt.Fprintf(os.Stderr, "  channel  channel ID (UCxxx), handle (@name), channel name, or URL\n\n")
		fmt.Fprintf(os.Stderr, "A video whose fetch fails is retried after 2, 4, then 6 days, then\n")
		fmt.Fprintf(os.Stderr, "skipped for good.\n\n")
		fmt.Fprintf(os.Stderr, "Flags:\n")
		flag.PrintDefaults()
		fmt.Fprintf(os.Stderr, "\nExits 1 if any fetch failed, 2 if YouTube blocked this network (HTTP 429\n"+
			"or a bot check) or a cooldown from an earlier block is still running.\n")
	}
	flag.Parse()

	if flag.NArg() > 1 {
		flag.Usage()
		os.Exit(1)
	}

	// --- logging ---
	var level slog.Level
	if err := level.UnmarshalText([]byte(logLevel)); err != nil {
		fmt.Fprintf(os.Stderr, "invalid log level %q: %v\n", logLevel, err)
		os.Exit(1)
	}
	logW := os.Stderr
	if logFile != "" {
		f, err := os.OpenFile(logFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			fmt.Fprintf(os.Stderr, "open log file: %v\n", err)
			os.Exit(1)
		}
		defer f.Close()
		logW = f
	}
	logger := slog.New(slog.NewTextHandler(logW, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(logger)

	// --- repo ---
	repo, err := channels.NewSQLiteRepo(dbPath)
	if err != nil {
		slog.Error("open database", "db", dbPath, "err", err)
		os.Exit(1)
	}
	defer repo.Close()
	slog.Debug("database opened", "db", dbPath)

	// --- interrupt ---
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	// --- cooldown ---
	if until, err := channels.BlockedUntil(ctx, repo); err != nil {
		slog.Error("read cooldown", "err", err)
		os.Exit(1)
	} else if time.Now().Before(until) {
		slog.Warn("cooling down after a block; making no requests", "until", until.Local())
		os.Exit(2)
	}

	// --- channels to work on ---
	var chans []channels.Channel
	if flag.NArg() == 1 {
		ch, err := channels.ResolveChannel(ctx, repo, flag.Arg(0))
		if err != nil {
			slog.Error("resolve channel", "ref", flag.Arg(0), "err", err,
				"hint", "run 'channels' first to add it")
			os.Exit(1)
		}
		chans = []channels.Channel{ch}
	} else {
		chans, err = repo.ListChannels(ctx)
		if err != nil {
			slog.Error("list channels", "err", err)
			os.Exit(1)
		}
	}

	// --- find pending videos ---
	lists := make([][]channels.Video, 0, len(chans))
	names := make(map[string]string, len(chans)) // channel ID to name, for logs
	for _, ch := range chans {
		names[ch.ID] = ch.Name
		l, err := repo.ListVideosMissingTranscripts(ctx, ch.ID, batchSize)
		if err != nil {
			slog.Error("list pending videos", "channel", ch.ID, "err", err)
			os.Exit(1)
		}
		lists = append(lists, l)
	}
	pending := channels.Interleave(lists, batchSize)
	if len(pending) == 0 {
		slog.Info("no pending transcripts", "channels", len(chans))
		return
	}
	slog.Info("starting batch", "pending", len(pending), "channels", len(chans),
		"delay", delay, "jitter", jitter)

	// --- fetch loop ---
	client := yttranscript.NewClient(timeout)
	config := &yttranscript.TranscriptConfig{Lang: lang}

	succeeded, failed := 0, 0
	for i, video := range pending {
		if ctx.Err() != nil {
			slog.Info("interrupted", "fetched", succeeded, "failed", failed)
			break
		}

		slog.Info("fetching transcript", "video", video.ID, "channel", names[video.ChannelID],
			"title", video.Title, "progress", fmt.Sprintf("%d/%d", i+1, len(pending)))

		err := fetchAndSave(ctx, repo, client, config, video)
		if errors.Is(err, yttranscript.ErrBlocked) {
			// More requests would only make the block last longer.
			until, cerr := channels.StartCooldown(ctx, repo, cooldown)
			if cerr != nil {
				slog.Error("save cooldown", "err", cerr)
			}
			slog.Error("YouTube is blocking this network; stopping",
				"video", video.ID, "err", err, "cooldown until", until.Local(),
				"not tried", len(pending)-i-1)
			slog.Info("done", "succeeded", succeeded, "failed", failed)
			os.Exit(2)
		}
		if err != nil {
			failed++
			slog.Warn("transcript failed", "video", video.ID, "title", video.Title, "err", err)
			if ctx.Err() == nil { // an interrupt isn't the video's fault
				if rerr := repo.RecordTranscriptFailure(ctx, video.ID, err.Error()); rerr != nil {
					slog.Error("record failure", "video", video.ID, "err", rerr)
				}
			}
		} else {
			succeeded++
		}

		// Delay between fetches, except after the last one.
		if i < len(pending)-1 {
			wait := delay
			if jitter > 0 {
				wait += time.Duration(rand.Int64N(int64(jitter)))
			}
			slog.Debug("waiting", "duration", wait.Round(time.Millisecond))
			select {
			case <-time.After(wait):
			case <-ctx.Done():
			}
		}
	}

	slog.Info("done", "succeeded", succeeded, "failed", failed)
	if failed > 0 {
		os.Exit(1)
	}
}

// fetchAndSave fetches, smooshes and stores one video's transcript.
func fetchAndSave(ctx context.Context, repo channels.Repository, client *yttranscript.Client,
	config *yttranscript.TranscriptConfig, video channels.Video) error {
	raw, err := client.FetchRawTranscript(video.ID, config)
	if err != nil {
		return err
	}
	smooshed, err := yttranscript.ProcessTranscript(raw)
	if err != nil {
		return fmt.Errorf("process: %w", err)
	}
	t := channels.TranscriptFromRaw(raw, smooshed.Text)
	if err := repo.UpsertTranscript(ctx, t); err != nil {
		return fmt.Errorf("save: %w", err)
	}
	slog.Debug("transcript saved", "video", video.ID,
		"lang", t.Lang, "generated", t.IsGenerated,
		"lines", len(t.Lines), "chars", len(t.Text))
	return nil
}
