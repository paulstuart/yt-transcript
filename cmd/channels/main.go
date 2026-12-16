package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	yttranscript "github.com/paulstuart/yt-transcript"
	"github.com/paulstuart/yt-transcript/channels"
)

func main() {
	var (
		dbPath       string
		logLevel     string
		logFile      string
		pageDelay    time.Duration
		channelDelay time.Duration
		cooldown     time.Duration
	)

	flag.StringVar(&dbPath, "db", "channels.db", "path to SQLite database")
	flag.StringVar(&logLevel, "log", "info", "log level: debug, info, warn, error")
	flag.StringVar(&logFile, "logfile", "", "append the log to this file (default: stderr)")
	flag.DurationVar(&pageDelay, "page-delay", 5*time.Second, "pause between pages of a channel's video list, plus up to 3s")
	flag.DurationVar(&channelDelay, "channel-delay", 10*time.Second, "pause between channels")
	flag.DurationVar(&cooldown, "cooldown", 24*time.Hour, "after a block, how long all runs make no requests")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: channels [flags] [channel...]\n\n")
		fmt.Fprintf(os.Stderr, "Records each channel's videos. With no channels, refreshes every channel\n")
		fmt.Fprintf(os.Stderr, "already in the database.\n\n")
		fmt.Fprintf(os.Stderr, "  channel  channel ID (UCxxx), handle (@name), or URL; a name works for\n")
		fmt.Fprintf(os.Stderr, "           channels already in the database\n\n")
		fmt.Fprintf(os.Stderr, "A channel's first listing reads every page; later ones stop at the first\n")
		fmt.Fprintf(os.Stderr, "video already recorded, usually after one page.\n\n")
		fmt.Fprintf(os.Stderr, "Flags:\n")
		flag.PrintDefaults()
		fmt.Fprintf(os.Stderr, "\nExits 1 if a channel failed, 2 if YouTube blocked this network or a\n"+
			"cooldown from an earlier block is still running.\n")
	}
	flag.Parse()

	// --- logging setup ---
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

	// --- repository ---
	repo, err := channels.NewSQLiteRepo(dbPath)
	if err != nil {
		slog.Error("open database", "db", dbPath, "err", err)
		os.Exit(1)
	}
	defer repo.Close()
	slog.Debug("database opened", "db", dbPath)

	// --- context with interrupt support ---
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

	refs := flag.Args()
	if len(refs) == 0 {
		chans, err := repo.ListChannels(ctx)
		if err != nil {
			slog.Error("list channels", "err", err)
			os.Exit(1)
		}
		for _, ch := range chans {
			refs = append(refs, ch.ID)
		}
		if len(refs) == 0 {
			slog.Info("no channels in the database; name one to add it")
			return
		}
	}

	fetcher := channels.NewFetcher()
	fetcher.PageDelay = pageDelay

	failed := 0
	for i, ref := range refs {
		if i > 0 {
			select {
			case <-time.After(channelDelay):
			case <-ctx.Done():
			}
		}
		if ctx.Err() != nil {
			slog.Info("interrupted")
			break
		}

		err := refresh(ctx, repo, fetcher, ref)
		if errors.Is(err, yttranscript.ErrBlocked) {
			until, cerr := channels.StartCooldown(ctx, repo, cooldown)
			if cerr != nil {
				slog.Error("save cooldown", "err", cerr)
			}
			slog.Error("YouTube is blocking this network; stopping",
				"ref", ref, "err", err, "cooldown until", until.Local(),
				"channels not tried", len(refs)-i-1)
			os.Exit(2)
		}
		if err != nil {
			slog.Warn("channel failed", "ref", ref, "err", err)
			failed++
		}
	}
	if failed > 0 {
		os.Exit(1)
	}
}

// refresh fetches a channel's new videos and saves them, along with any it
// read before a failure.
func refresh(ctx context.Context, repo *channels.SQLiteRepo, fetcher *channels.Fetcher, ref string) error {
	// Once a channel's whole list has been read, stop at the first video
	// already recorded.
	var known func(string) bool
	if ch, err := channels.ResolveChannel(ctx, repo, ref); err == nil {
		complete, err := channels.ListingComplete(ctx, repo, ch.ID)
		if err != nil {
			return fmt.Errorf("read listing state: %w", err)
		}
		if complete {
			known = func(videoID string) bool {
				_, err := repo.GetVideo(ctx, videoID)
				return err == nil
			}
		}
	}

	slog.Info("fetching channel", "ref", ref, "full listing", known == nil)
	ch, videos, fetchErr := fetcher.FetchNewVideos(ctx, ref, known)

	if ch.ID == "" {
		if fetchErr != nil {
			return fetchErr
		}
		return errors.New("could not determine channel ID")
	}
	if err := repo.UpsertChannel(ctx, ch); err != nil {
		return fmt.Errorf("save channel: %w", err)
	}
	if err := repo.UpsertVideos(ctx, videos); err != nil {
		return fmt.Errorf("save videos: %w", err)
	}
	slog.Info("videos saved", "channel", ch.Name, "id", ch.ID, "videos", len(videos))

	if fetchErr != nil {
		return fetchErr
	}
	if known == nil {
		if err := channels.MarkListingComplete(ctx, repo, ch.ID); err != nil {
			return fmt.Errorf("save listing state: %w", err)
		}
	}
	return nil
}
