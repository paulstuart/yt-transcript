package channels

import (
	"context"
	"fmt"
	"strconv"
	"time"
)

// fetch_state keys.
const (
	blockedUntilKey   = "blocked_until"
	listingDonePrefix = "listing_complete:"
	lastRefreshKey    = "last_refresh"
	dailyCountPrefix  = "fetches:" // + local date, YYYY-MM-DD
)

// BlockedUntil returns when the cooldown after a block ends, or the zero
// time if there is none.
func BlockedUntil(ctx context.Context, repo Repository) (time.Time, error) {
	v, err := repo.GetState(ctx, blockedUntilKey)
	if err != nil || v == "" {
		return time.Time{}, err
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse %s %q: %w", blockedUntilKey, v, err)
	}
	return t, nil
}

// StartCooldown records that YouTube blocked this network, so runs until
// now+d stop before making any requests. It returns the end of the cooldown.
func StartCooldown(ctx context.Context, repo Repository, d time.Duration) (time.Time, error) {
	until := time.Now().Add(d).UTC().Truncate(time.Second)
	return until, repo.SetState(ctx, blockedUntilKey, until.Format(time.RFC3339))
}

// ListingComplete reports whether a channel's whole video list has been read
// once, so a refresh can stop at the first video it already knows.
func ListingComplete(ctx context.Context, repo Repository, channelID string) (bool, error) {
	v, err := repo.GetState(ctx, listingDonePrefix+channelID)
	return v != "", err
}

// MarkListingComplete records that a channel's whole video list was read.
func MarkListingComplete(ctx context.Context, repo Repository, channelID string) error {
	return repo.SetState(ctx, listingDonePrefix+channelID, time.Now().UTC().Format(time.RFC3339))
}

// Interleave takes videos round-robin from each list, first from every list,
// then second, and so on, up to limit in all (limit <= 0 for no limit). It
// lets one run make progress on every channel's backlog.
func Interleave(lists [][]Video, limit int) []Video {
	var out []Video
	for i := 0; ; i++ {
		added := false
		for _, l := range lists {
			if i >= len(l) {
				continue
			}
			if limit > 0 && len(out) >= limit {
				return out
			}
			out = append(out, l[i])
			added = true
		}
		if !added {
			return out
		}
	}
}

// LastRefresh returns when every channel's video list was last refreshed,
// or the zero time if never.
func LastRefresh(ctx context.Context, repo Repository) (time.Time, error) {
	v, err := repo.GetState(ctx, lastRefreshKey)
	if err != nil || v == "" {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339, v)
}

// SetLastRefresh records that every channel's video list was refreshed at t.
func SetLastRefresh(ctx context.Context, repo Repository, t time.Time) error {
	return repo.SetState(ctx, lastRefreshKey, t.UTC().Format(time.RFC3339))
}

// DailyCount returns how many transcript fetches were attempted on the local
// date of t.
func DailyCount(ctx context.Context, repo Repository, t time.Time) (int, error) {
	v, err := repo.GetState(ctx, dailyCountPrefix+t.Format(time.DateOnly))
	if err != nil || v == "" {
		return 0, err
	}
	return strconv.Atoi(v)
}

// AddDailyCount counts one more transcript fetch on the local date of t.
func AddDailyCount(ctx context.Context, repo Repository, t time.Time) error {
	n, err := DailyCount(ctx, repo, t)
	if err != nil {
		return err
	}
	return repo.SetState(ctx, dailyCountPrefix+t.Format(time.DateOnly), strconv.Itoa(n+1))
}

// NextMidnight returns the start of the local day after t.
func NextMidnight(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d+1, 0, 0, 0, 0, t.Location())
}

// SleepUntil waits until the wall clock reaches t or ctx is done, and
// reports whether it got to t. It checks the clock at least once a minute:
// on macOS Go's timers stop while the machine sleeps, so one long timer
// could fire hours late.
func SleepUntil(ctx context.Context, t time.Time) bool {
	return sleepUntil(ctx, t, time.Minute)
}

func sleepUntil(ctx context.Context, t time.Time, step time.Duration) bool {
	t = t.Round(0) // compare wall clock, not the monotonic reading
	for {
		left := t.Sub(time.Now().Round(0))
		if left <= 0 {
			return true
		}
		select {
		case <-time.After(min(left, step)):
		case <-ctx.Done():
			return false
		}
	}
}
