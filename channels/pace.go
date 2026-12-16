package channels

import (
	"context"
	"fmt"
	"time"
)

// fetch_state keys.
const (
	blockedUntilKey   = "blocked_until"
	listingDonePrefix = "listing_complete:"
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
