// Command chug works through the transcript backlog of every channel in the
// database, slowly and without stopping: it refreshes the channels' video
// lists once a day, fetches up to a daily cap of transcripts at a gentle
// pace, round-robin across channels, and sleeps through any cooldown after a
// block. All progress is kept in the database, so it can be stopped and
// started at any time.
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

// Pauses after failing to reach YouTube at all, such as when the Mac wakes
// before its network is up.
const (
	networkPause        = 5 * time.Minute
	refreshNetworkPause = 15 * time.Minute
)

type config struct {
	daily        int
	delay        time.Duration
	jitter       time.Duration
	refreshEvery time.Duration
	channelDelay time.Duration
	cooldown     time.Duration
}

func main() {
	var (
		cfg       config
		dbPath    string
		logLevel  string
		logFile   string
		lang      string
		timeout   int
		pageDelay time.Duration
	)
	flag.StringVar(&dbPath, "db", "channels.db", "path to SQLite database")
	flag.StringVar(&logLevel, "log", "info", "log level: debug, info, warn, error")
	flag.StringVar(&logFile, "logfile", "", "append the log to this file (default: stderr)")
	flag.IntVar(&cfg.daily, "daily", 200, "most transcript fetches per day (local time)")
	flag.DurationVar(&cfg.delay, "delay", 20*time.Second, "base delay between transcript fetches")
	flag.DurationVar(&cfg.jitter, "jitter", 10*time.Second, "maximum random jitter added to delay")
	flag.DurationVar(&cfg.refreshEvery, "refresh-every", 24*time.Hour, "how often to refresh every channel's video list")
	flag.DurationVar(&cfg.channelDelay, "channel-delay", 10*time.Second, "pause between channels when refreshing")
	flag.DurationVar(&pageDelay, "page-delay", 5*time.Second, "pause between pages of a channel's video list, plus up to 3s")
	flag.DurationVar(&cfg.cooldown, "cooldown", 24*time.Hour, "after a block, how long to make no requests")
	flag.StringVar(&lang, "lang", "en", "preferred transcript language")
	flag.IntVar(&timeout, "timeout", 90, "per-video timeout in seconds; the watch page gets half")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: chug [flags]\n\n")
		fmt.Fprintf(os.Stderr, "Runs until interrupted, working through every channel in the database:\n")
		fmt.Fprintf(os.Stderr, "refreshes their video lists every -refresh-every, fetches up to -daily\n")
		fmt.Fprintf(os.Stderr, "transcripts a day round-robin across channels, and after a block sleeps\n")
		fmt.Fprintf(os.Stderr, "through the -cooldown before carrying on. Add channels with 'channels'.\n\n")
		fmt.Fprintf(os.Stderr, "Flags:\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(1)
	}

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
	slog.SetDefault(slog.New(slog.NewTextHandler(logW, &slog.HandlerOptions{Level: level})))

	repo, err := channels.NewSQLiteRepo(dbPath)
	if err != nil {
		slog.Error("open database", "db", dbPath, "err", err)
		os.Exit(1)
	}
	defer repo.Close()

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	fetcher := channels.NewFetcher()
	fetcher.PageDelay = pageDelay
	c := &chugger{
		cfg:     cfg,
		repo:    repo,
		fetcher: fetcher,
		client:  yttranscript.NewClient(timeout),
		tconf:   &yttranscript.TranscriptConfig{Lang: lang},
	}
	slog.Info("chug started", "daily", cfg.daily, "delay", cfg.delay, "jitter", cfg.jitter,
		"refresh every", cfg.refreshEvery, "db", dbPath)
	if err := c.run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("chug stopped", "err", err)
		os.Exit(1)
	}
	slog.Info("chug stopped")
}

type chugger struct {
	cfg     config
	repo    *channels.SQLiteRepo
	fetcher *channels.Fetcher
	client  *yttranscript.Client
	tconf   *yttranscript.TranscriptConfig
}

// run loops until ctx is done. Each pass handles whichever comes first: a
// running cooldown, a due refresh, the day's cap, or the next round of
// transcripts.
func (c *chugger) run(ctx context.Context) error {
	for ctx.Err() == nil {
		now := time.Now()

		until, err := channels.BlockedUntil(ctx, c.repo)
		if err != nil {
			return err
		}
		if now.Before(until) {
			slog.Warn("cooling down after a block; making no requests", "until", until.Local())
			channels.SleepUntil(ctx, until)
			continue
		}

		last, err := channels.LastRefresh(ctx, c.repo)
		if err != nil {
			return err
		}
		nextRefresh := last.Add(c.cfg.refreshEvery)
		if !now.Before(nextRefresh) {
			if err := c.refreshAll(ctx); err != nil {
				return err
			}
			continue
		}

		done, err := channels.DailyCount(ctx, c.repo, now)
		if err != nil {
			return err
		}
		if done >= c.cfg.daily {
			// Start tomorrow a little after midnight, at a varying time.
			wake := channels.NextMidnight(now).Add(time.Duration(rand.Int64N(int64(30 * time.Minute))))
			wake = earliest(wake, nextRefresh)
			slog.Info("daily cap reached; sleeping", "fetched today", done, "until", wake.Local())
			channels.SleepUntil(ctx, wake)
			continue
		}

		if err := c.fetchRound(ctx, c.cfg.daily-done, nextRefresh); err != nil {
			return err
		}
	}
	return ctx.Err()
}

// refreshAll refreshes every channel's video list. A block starts the
// cooldown. If any channel couldn't be reached, it waits a while and leaves
// the refresh due, so it is tried again soon instead of tomorrow.
func (c *chugger) refreshAll(ctx context.Context) error {
	chans, err := c.repo.ListChannels(ctx)
	if err != nil {
		return err
	}
	slog.Info("refreshing channels", "channels", len(chans))
	for i, ch := range chans {
		if i > 0 && !channels.SleepUntil(ctx, time.Now().Add(c.cfg.channelDelay)) {
			return ctx.Err()
		}
		err := channels.Refresh(ctx, c.repo, c.fetcher, ch.ID)
		if errors.Is(err, yttranscript.ErrBlocked) {
			return c.blocked(ctx, "refresh "+ch.Name, err)
		}
		if err != nil && yttranscript.IsNetworkError(err) && ctx.Err() == nil {
			slog.Warn("can't reach YouTube; retrying the refresh later",
				"channel", ch.Name, "err", err, "in", refreshNetworkPause)
			channels.SleepUntil(ctx, time.Now().Add(refreshNetworkPause))
			return nil
		}
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			slog.Warn("channel failed; trying again at the next refresh", "channel", ch.Name, "err", err)
		}
	}
	return channels.SetLastRefresh(ctx, c.repo, time.Now())
}

// fetchRound fetches up to limit transcripts, round-robin across channels,
// stopping early for a block or when the next refresh is due. With nothing
// to fetch, it sleeps until the next refresh.
func (c *chugger) fetchRound(ctx context.Context, limit int, nextRefresh time.Time) error {
	chans, err := c.repo.ListChannels(ctx)
	if err != nil {
		return err
	}
	pending, err := channels.PendingVideos(ctx, c.repo, chans, limit)
	if err != nil {
		return err
	}
	if len(pending) == 0 {
		slog.Info("no transcripts to fetch; waiting for the next refresh", "until", nextRefresh.Local())
		channels.SleepUntil(ctx, nextRefresh)
		return nil
	}
	names := make(map[string]string, len(chans))
	for _, ch := range chans {
		names[ch.ID] = ch.Name
	}

	slog.Info("starting round", "videos", len(pending), "channels", len(chans))
	for i, video := range pending {
		if i > 0 {
			wait := c.cfg.delay
			if c.cfg.jitter > 0 {
				wait += time.Duration(rand.Int64N(int64(c.cfg.jitter)))
			}
			if !channels.SleepUntil(ctx, time.Now().Add(wait)) {
				return ctx.Err()
			}
		}
		if !time.Now().Before(nextRefresh) {
			return nil // refresh first; the next round picks up new videos
		}

		err := channels.FetchTranscript(ctx, c.repo, c.client, c.tconf, video)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil && yttranscript.IsNetworkError(err) && !errors.Is(err, yttranscript.ErrBlocked) {
			// Not the video's fault and not a fetch YouTube saw through;
			// don't count it, and give the network time.
			slog.Warn("can't reach YouTube; pausing", "video", video.ID, "err", err, "for", networkPause)
			channels.SleepUntil(ctx, time.Now().Add(networkPause))
			return nil
		}
		if cerr := channels.AddDailyCount(ctx, c.repo, time.Now()); cerr != nil {
			return cerr
		}
		done, _ := channels.DailyCount(ctx, c.repo, time.Now())
		switch {
		case errors.Is(err, yttranscript.ErrBlocked):
			return c.blocked(ctx, "transcript "+video.ID, err)
		case err != nil:
			slog.Warn("transcript failed; will retry later", "video", video.ID,
				"channel", names[video.ChannelID], "today", done, "err", err)
		default:
			slog.Info("transcript saved", "video", video.ID, "channel", names[video.ChannelID],
				"title", video.Title, "today", done)
		}
		if done >= c.cfg.daily {
			return nil
		}
	}
	return nil
}

// blocked starts the cooldown after a block. The main loop then sleeps
// through it.
func (c *chugger) blocked(ctx context.Context, what string, err error) error {
	until, cerr := channels.StartCooldown(ctx, c.repo, c.cfg.cooldown)
	if cerr != nil {
		return cerr
	}
	slog.Error("YouTube is blocking this network; cooling down", "during", what,
		"err", err, "until", until.Local())
	return nil
}

func earliest(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}
