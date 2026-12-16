package channels

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// ResolveChannel finds a channel in the database from any reference: a
// channel ID (UCxxx), a handle (@name), a channel name, or a channel URL.
// The error wraps ErrNotFound if it isn't there.
func ResolveChannel(ctx context.Context, repo Repository, ref string) (Channel, error) {
	// Strip URL down to the meaningful part.
	ref = strings.TrimSpace(ref)
	for _, prefix := range []string{
		"https://www.youtube.com/channel/",
		"http://www.youtube.com/channel/",
		"https://www.youtube.com/",
		"http://www.youtube.com/",
	} {
		if after, ok := strings.CutPrefix(ref, prefix); ok {
			ref = strings.SplitN(after, "/", 2)[0]
			break
		}
	}

	var (
		ch  Channel
		err error
	)
	if strings.HasPrefix(ref, "UC") && len(ref) >= 20 {
		ch, err = repo.GetChannel(ctx, ref)
	} else {
		ch, err = repo.FindChannelByHandle(ctx, ref)
	}
	if errors.Is(err, ErrNotFound) {
		return Channel{}, fmt.Errorf("channel %q not in the database: %w", ref, ErrNotFound)
	}
	return ch, err
}
