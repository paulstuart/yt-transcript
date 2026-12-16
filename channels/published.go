package channels

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// relativeAge matches YouTube's relative publish times, long and short:
// "8 months ago", "2mo ago", "9d ago", "14h ago", "Streamed 3 years ago".
var relativeAge = regexp.MustCompile(`(?i)(\d+)\s*([a-z]+)\s+ago`)

// EstimatePublished turns YouTube's relative publish time, as seen at seen,
// into an approximate date. ok is false if text isn't one it recognizes.
// Months count as 30 days and years as 365.
func EstimatePublished(text string, seen time.Time) (t time.Time, ok bool) {
	m := relativeAge.FindStringSubmatch(text)
	if m == nil {
		return time.Time{}, false
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return time.Time{}, false
	}
	var unit time.Duration
	switch u := strings.ToLower(m[2]); {
	case u == "s" || strings.HasPrefix(u, "sec"):
		unit = time.Second
	case u == "m" || strings.HasPrefix(u, "min"):
		unit = time.Minute
	case u == "h" || strings.HasPrefix(u, "hour") || u == "hr" || u == "hrs":
		unit = time.Hour
	case u == "d" || strings.HasPrefix(u, "day"):
		unit = 24 * time.Hour
	case u == "w" || strings.HasPrefix(u, "week") || u == "wk" || u == "wks":
		unit = 7 * 24 * time.Hour
	case u == "mo" || u == "mos" || strings.HasPrefix(u, "month"):
		unit = 30 * 24 * time.Hour
	case u == "y" || u == "yr" || u == "yrs" || strings.HasPrefix(u, "year"):
		unit = 365 * 24 * time.Hour
	default:
		return time.Time{}, false
	}
	return seen.Add(-time.Duration(n) * unit).UTC(), true
}

// backfillPublished estimates published_at for videos recorded without one,
// from their relative publish text and when they were recorded.
func (r *SQLiteRepo) backfillPublished(ctx context.Context) error {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, published_text, created_at FROM videos
		WHERE published_at IS NULL AND published_text != ''`)
	if err != nil {
		return err
	}
	type fix struct {
		id string
		at time.Time
	}
	var fixes []fix
	for rows.Next() {
		var id, text, created string
		if err := rows.Scan(&id, &text, &created); err != nil {
			rows.Close()
			return err
		}
		seen := parseDBTime(created)
		if seen.IsZero() {
			continue
		}
		if at, ok := EstimatePublished(text, seen); ok {
			fixes = append(fixes, fix{id, at})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(fixes) == 0 {
		return nil
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, f := range fixes {
		if _, err := tx.ExecContext(ctx, `UPDATE videos SET published_at = ? WHERE id = ?`, f.at, f.id); err != nil {
			return fmt.Errorf("backfill published_at for %s: %w", f.id, err)
		}
	}
	return tx.Commit()
}
