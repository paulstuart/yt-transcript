package channels

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	yttranscript "github.com/paulstuart/yt-transcript"
)

// Refresh fetches a channel's new videos and saves them, along with any read
// before a failure. Once a channel's whole list has been read, it stops at
// the first video already recorded; until then it reads every page and, on
// success, marks the listing complete. An error from a block wraps
// yttranscript.ErrBlocked.
func Refresh(ctx context.Context, repo Repository, fetcher *Fetcher, ref string) error {
	var known func(string) bool
	fetchRef := ref
	if ch, err := ResolveChannel(ctx, repo, ref); err == nil {
		fetchRef = ch.ID // ref may be a name, which YouTube can't look up
		complete, err := ListingComplete(ctx, repo, ch.ID)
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
	ch, videos, fetchErr := fetcher.FetchNewVideos(ctx, fetchRef, known)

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
		if err := MarkListingComplete(ctx, repo, ch.ID); err != nil {
			return fmt.Errorf("save listing state: %w", err)
		}
	}
	return nil
}

// FetchTranscript fetches, smooshes and stores one video's transcript. A
// failure is recorded, putting the video into backoff, unless it was a
// block, an interrupt or a network error (yttranscript.IsNetworkError),
// none of which is the video's fault. An error from a block wraps
// yttranscript.ErrBlocked.
func FetchTranscript(ctx context.Context, repo Repository, client *yttranscript.Client,
	config *yttranscript.TranscriptConfig, video Video) error {
	err := fetchTranscript(ctx, repo, client, config, video)
	if err != nil && !errors.Is(err, yttranscript.ErrBlocked) && !yttranscript.IsNetworkError(err) && ctx.Err() == nil {
		if rerr := repo.RecordTranscriptFailure(ctx, video.ID, err.Error()); rerr != nil {
			slog.Error("record failure", "video", video.ID, "err", rerr)
		}
	}
	return err
}

func fetchTranscript(ctx context.Context, repo Repository, client *yttranscript.Client,
	config *yttranscript.TranscriptConfig, video Video) error {
	raw, err := client.FetchRawTranscript(video.ID, config)
	if err != nil {
		return err
	}
	smooshed, err := yttranscript.ProcessTranscript(raw)
	if err != nil {
		return fmt.Errorf("process: %w", err)
	}
	t := TranscriptFromRaw(raw, smooshed.Text)
	if err := repo.UpsertTranscript(ctx, t); err != nil {
		return fmt.Errorf("save: %w", err)
	}
	slog.Debug("transcript saved", "video", video.ID,
		"lang", t.Lang, "generated", t.IsGenerated,
		"lines", len(t.Lines), "chars", len(t.Text))
	return nil
}

// PendingVideos returns up to limit videos without transcripts, taken
// round-robin from each channel's backlog, newest first.
func PendingVideos(ctx context.Context, repo Repository, chans []Channel, limit int) ([]Video, error) {
	lists := make([][]Video, 0, len(chans))
	for _, ch := range chans {
		l, err := repo.ListVideosMissingTranscripts(ctx, ch.ID, limit)
		if err != nil {
			return nil, fmt.Errorf("list pending videos for %s: %w", ch.ID, err)
		}
		lists = append(lists, l)
	}
	return Interleave(lists, limit), nil
}
