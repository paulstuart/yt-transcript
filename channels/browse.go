package channels

import (
	"context"
	"strings"
	"time"
)

// Read-only queries for browsing what has been collected.

// ChannelSummary is a channel with counts of its videos by transcript state.
type ChannelSummary struct {
	Channel
	Videos      int
	Transcripts int
	Failing     int // failed, to be retried
	GaveUp      int // failed MaxTranscriptAttempts times
	LastFetched time.Time
}

// Pending is the number of videos still waiting for a first try or a retry.
func (s ChannelSummary) Pending() int { return s.Videos - s.Transcripts - s.GaveUp }

// ChannelSummaries returns every channel with its counts, by name.
func (r *SQLiteRepo) ChannelSummaries(ctx context.Context) ([]ChannelSummary, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT c.id, c.handle, c.name,
		       COUNT(v.id),
		       COUNT(t.video_id),
		       COUNT(CASE WHEN t.video_id IS NULL AND f.attempts < ? THEN 1 END),
		       COUNT(CASE WHEN t.video_id IS NULL AND f.attempts >= ? THEN 1 END),
		       COALESCE(MAX(t.fetched_at), '')
		FROM channels c
		LEFT JOIN videos v ON v.channel_id = c.id
		LEFT JOIN transcripts t ON t.video_id = v.id
		LEFT JOIN transcript_failures f ON f.video_id = v.id
		GROUP BY c.id
		ORDER BY c.name, c.id`, MaxTranscriptAttempts, MaxTranscriptAttempts)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChannelSummary
	for rows.Next() {
		var s ChannelSummary
		var last string
		if err := rows.Scan(&s.ID, &s.Handle, &s.Name, &s.Videos, &s.Transcripts,
			&s.Failing, &s.GaveUp, &last); err != nil {
			return nil, err
		}
		s.LastFetched = parseDBTime(last)
		out = append(out, s)
	}
	return out, rows.Err()
}

// VideoStatus is a video with the state of its transcript.
type VideoStatus struct {
	Video
	HasTranscript bool
	Lang          string
	IsGenerated   bool
	Attempts      int // failed fetches
	LastError     string
	LastAttempt   time.Time
}

// GaveUp reports whether fetching this video's transcript has been abandoned.
func (v VideoStatus) GaveUp() bool { return !v.HasTranscript && v.Attempts >= MaxTranscriptAttempts }

// ListVideoStatuses returns a channel's videos, newest first, with the state
// of each one's transcript.
func (r *SQLiteRepo) ListVideoStatuses(ctx context.Context, channelID string) ([]VideoStatus, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT v.id, v.channel_id, v.title, v.url,
		       COALESCE(v.published_at, ''), v.published_text, v.duration, v.view_count,
		       t.video_id IS NOT NULL, COALESCE(t.lang, ''), COALESCE(t.is_generated, 0),
		       COALESCE(f.attempts, 0), COALESCE(f.last_error, ''), COALESCE(f.last_attempt_at, 0)
		FROM videos v
		LEFT JOIN transcripts t ON t.video_id = v.id
		LEFT JOIN transcript_failures f ON f.video_id = v.id
		WHERE v.channel_id = ?
		ORDER BY COALESCE(v.published_at, '0000-01-01') DESC, v.rowid ASC`, channelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []VideoStatus
	for rows.Next() {
		var v VideoStatus
		var published string
		var lastAttempt int64
		if err := rows.Scan(&v.ID, &v.ChannelID, &v.Title, &v.URL,
			&published, &v.PublishedText, &v.Duration, &v.ViewCount,
			&v.HasTranscript, &v.Lang, &v.IsGenerated,
			&v.Attempts, &v.LastError, &lastAttempt); err != nil {
			return nil, err
		}
		v.PublishedAt = parseDBTime(published)
		if lastAttempt > 0 {
			v.LastAttempt = time.Unix(lastAttempt, 0)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// SearchHit is a transcript containing a search phrase.
type SearchHit struct {
	Video       Video
	ChannelName string
	Text        string // the whole smooshed transcript
}

// SearchTranscripts returns up to limit transcripts whose text contains
// phrase, ignoring ASCII case, newest videos first.
func (r *SQLiteRepo) SearchTranscripts(ctx context.Context, phrase string, limit int) ([]SearchHit, error) {
	esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(phrase)
	rows, err := r.db.QueryContext(ctx, `
		SELECT v.id, v.channel_id, v.title, v.url, COALESCE(v.published_at, ''),
		       v.published_text, v.duration, COALESCE(c.name, ''), t.text
		FROM transcripts t
		JOIN videos v ON v.id = t.video_id
		LEFT JOIN channels c ON c.id = v.channel_id
		WHERE t.text LIKE ? ESCAPE '\'
		ORDER BY COALESCE(v.published_at, '0000-01-01') DESC, v.rowid ASC
		LIMIT ?`, "%"+esc+"%", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SearchHit
	for rows.Next() {
		var h SearchHit
		var published string
		if err := rows.Scan(&h.Video.ID, &h.Video.ChannelID, &h.Video.Title, &h.Video.URL,
			&published, &h.Video.PublishedText, &h.Video.Duration, &h.ChannelName, &h.Text); err != nil {
			return nil, err
		}
		h.Video.PublishedAt = parseDBTime(published)
		out = append(out, h)
	}
	return out, rows.Err()
}
