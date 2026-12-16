package channels

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	yttranscript "github.com/paulstuart/yt-transcript"
)

const (
	browseURL     = "https://www.youtube.com/youtubei/v1/browse"
	webClientName = "WEB"
	webClientVer  = "2.20240726.00.00"
)

var (
	apiKeyRe    = regexp.MustCompile(`"INNERTUBE_API_KEY":\s*"([a-zA-Z0-9_-]+)"`)
	channelIDRe = regexp.MustCompile(`"channelId"\s*:\s*"(UC[^"]+)"`)

	defaultHTTPClient = &http.Client{
		Timeout: 90 * time.Second, // channel pages are large, and slow lines need it
		Transport: &http.Transport{
			MaxIdleConns:        10,
			MaxIdleConnsPerHost: 5,
			IdleConnTimeout:     90 * time.Second,
		},
	}
)

// Fetcher retrieves video listings for YouTube channels.
type Fetcher struct {
	httpClient *http.Client

	// PageDelay, plus up to PageJitter more, is the pause between pages of
	// a channel's video list, so a long backlog isn't read in a burst.
	PageDelay  time.Duration
	PageJitter time.Duration
}

// NewFetcher creates a Fetcher with the default HTTP client.
func NewFetcher() *Fetcher {
	return NewFetcherWithClient(defaultHTTPClient)
}

// NewFetcherWithClient creates a Fetcher using a custom HTTP client.
func NewFetcherWithClient(c *http.Client) *Fetcher {
	return &Fetcher{httpClient: c, PageDelay: 5 * time.Second, PageJitter: 3 * time.Second}
}

// FetchChannel fetches the Channel metadata and all video listings for the
// given channel reference. channelRef may be:
//   - a full YouTube URL (https://www.youtube.com/@handle or /channel/UCxxx)
//   - a channel ID starting with "UC"
//   - a handle starting with "@"
//
// Note: YouTube's channel browse response only provides relative publish times
// ("2 years ago"). PublishedAt will be zero; PublishedText has the raw string.
func (f *Fetcher) FetchChannel(ctx context.Context, channelRef string) (Channel, []Video, error) {
	return f.FetchNewVideos(ctx, channelRef, nil)
}

// FetchNewVideos is FetchChannel for a refresh: the list comes newest first,
// so it stops after the first page holding a video for which known returns
// true. A nil known reads every page. If a page fails, it returns the videos
// read so far along with the error; an error from a block wraps
// yttranscript.ErrBlocked.
func (f *Fetcher) FetchNewVideos(ctx context.Context, channelRef string, known func(videoID string) bool) (Channel, []Video, error) {
	pageURL := normalizeChannelURL(channelRef)

	pageHTML, err := f.fetchPage(ctx, pageURL)
	if err != nil {
		return Channel{}, nil, fmt.Errorf("fetch channel page: %w", err)
	}

	apiKey, _ := extractAPIKey(pageHTML) // optional; browse works without it

	initialData, err := extractYTInitialData(pageHTML)
	if err != nil {
		return Channel{}, nil, fmt.Errorf("extract ytInitialData: %w", err)
	}

	ch, videos, token, err := parseChannelPage(initialData)
	if err != nil {
		return Channel{}, nil, fmt.Errorf("parse channel page: %w", err)
	}

	// Fill in channel ID from page HTML if not found in initialData
	if ch.ID == "" {
		ch.ID = extractChannelIDFromHTML(pageHTML)
	}

	videos, err = paginate(ctx, videos, token, known, f.pause,
		func(token string) ([]Video, string, error) {
			return f.fetchContinuation(ctx, apiKey, token)
		})

	// Backfill channel ID on all videos, and estimate publish dates from
	// the relative times YouTube gives ("2 years ago").
	now := time.Now()
	for i := range videos {
		videos[i].ChannelID = ch.ID
		videos[i].URL = "https://www.youtube.com/watch?v=" + videos[i].ID
		if videos[i].PublishedAt.IsZero() {
			videos[i].PublishedAt, _ = EstimatePublished(videos[i].PublishedText, now)
		}
	}

	return ch, videos, err
}

// errNoVideos stops a listing at a page that leads to more pages but holds no
// videos this package can read: YouTube has likely changed its format, and
// carrying on would read every page for nothing.
var errNoVideos = errors.New("page of the video list has no recognizable videos; YouTube's format may have changed")

// paginate follows continuation tokens from the first page's videos and
// token, pausing before each page, until there are no more pages or a page
// holds a known video.
func paginate(ctx context.Context, videos []Video, token string, known func(string) bool,
	pause func(context.Context) error, next func(token string) ([]Video, string, error)) ([]Video, error) {
	hasKnown := func(vs []Video) bool {
		if known == nil {
			return false
		}
		for _, v := range vs {
			if known(v.ID) {
				return true
			}
		}
		return false
	}
	if hasKnown(videos) {
		return videos, nil
	}
	if len(videos) == 0 && token != "" {
		return videos, errNoVideos
	}
	for token != "" {
		if err := pause(ctx); err != nil {
			return videos, err
		}
		more, nextToken, err := next(token)
		if err != nil {
			return videos, fmt.Errorf("fetch continuation: %w", err)
		}
		videos = append(videos, more...)
		if hasKnown(more) {
			break
		}
		if len(more) == 0 && nextToken != "" {
			return videos, errNoVideos
		}
		token = nextToken
	}
	return videos, nil
}

// pause waits PageDelay plus up to PageJitter, or until ctx is done.
func (f *Fetcher) pause(ctx context.Context) error {
	d := f.PageDelay
	if f.PageJitter > 0 {
		d += time.Duration(rand.Int64N(int64(f.PageJitter)))
	}
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// checkBlocked returns an error wrapping yttranscript.ErrBlocked if resp is
// HTTP 429 or ended on Google's "Sorry..." page.
func checkBlocked(resp *http.Response) error {
	if resp.StatusCode == http.StatusTooManyRequests {
		return fmt.Errorf("HTTP 429: %w", yttranscript.ErrBlocked)
	}
	if resp.Request != nil && strings.HasPrefix(resp.Request.URL.Path, "/sorry/") {
		return fmt.Errorf("Google \"Sorry...\" page (HTTP %d): %w", resp.StatusCode, yttranscript.ErrBlocked)
	}
	return nil
}

// fetchPage performs a GET request and returns the response body as a string.
func (f *Fetcher) fetchPage(ctx context.Context, pageURL string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")

	resp, err := f.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if err := checkBlocked(resp); err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	return string(body), err
}

// fetchContinuation calls the Innertube browse API with a continuation token.
func (f *Fetcher) fetchContinuation(ctx context.Context, apiKey, token string) ([]Video, string, error) {
	payload := map[string]any{
		"context": map[string]any{
			"client": map[string]any{
				"clientName":    webClientName,
				"clientVersion": webClientVer,
				"hl":            "en",
				"gl":            "US",
			},
		},
		"continuation": token,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, "", err
	}

	u := browseURL
	if apiKey != "" {
		u += "?key=" + apiKey
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36")

	resp, err := f.httpClient.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()

	if err := checkBlocked(resp); err != nil {
		return nil, "", fmt.Errorf("browse continuation: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("browse continuation HTTP %d", resp.StatusCode)
	}

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, "", err
	}

	var data browseResponse
	if err := json.Unmarshal(respBody, &data); err != nil {
		return nil, "", fmt.Errorf("parse browse continuation: %w", err)
	}

	for _, action := range data.OnResponseReceivedActions {
		items := action.AppendContinuationItemsAction.ContinuationItems
		videos, next := parseRichItems(items)
		return videos, next, nil
	}
	return nil, "", nil
}

// normalizeChannelURL converts any channel reference to a /videos page URL.
func normalizeChannelURL(ref string) string {
	ref = strings.TrimSpace(ref)

	if strings.HasPrefix(ref, "http://") || strings.HasPrefix(ref, "https://") {
		u, err := url.Parse(ref)
		if err == nil {
			u.Path = strings.TrimSuffix(u.Path, "/") + "/videos"
			u.RawQuery = ""
			return u.String()
		}
	}

	// Channel ID (UCxxxxxxxxxxxxxxxxxxxxxxxx — 24 chars starting with UC)
	if strings.HasPrefix(ref, "UC") {
		return "https://www.youtube.com/channel/" + ref + "/videos"
	}

	// Handle (@name)
	if strings.HasPrefix(ref, "@") {
		return "https://www.youtube.com/" + ref + "/videos"
	}

	// Fall back: treat as channel ID
	return "https://www.youtube.com/channel/" + ref + "/videos"
}

// extractAPIKey extracts the Innertube API key from page HTML.
func extractAPIKey(html string) (string, error) {
	m := apiKeyRe.FindStringSubmatch(html)
	if len(m) < 2 {
		return "", errors.New("INNERTUBE_API_KEY not found")
	}
	return m[1], nil
}

// extractChannelIDFromHTML looks for a channelId in page HTML.
func extractChannelIDFromHTML(html string) string {
	m := channelIDRe.FindStringSubmatch(html)
	if len(m) < 2 {
		return ""
	}
	return m[1]
}

// extractYTInitialData extracts the ytInitialData JSON object from page HTML.
func extractYTInitialData(pageHTML string) (map[string]json.RawMessage, error) {
	// The regex above is too greedy for nested braces; use index-based extraction.
	const marker1 = "var ytInitialData = "
	const marker2 = `window["ytInitialData"] = `

	start := strings.Index(pageHTML, marker1)
	if start == -1 {
		start = strings.Index(pageHTML, marker2)
		if start == -1 {
			return nil, errors.New("ytInitialData not found in page")
		}
		start += len(marker2)
	} else {
		start += len(marker1)
	}

	// Find the matching closing brace
	jsonStr, err := extractJSON(pageHTML[start:])
	if err != nil {
		return nil, fmt.Errorf("extract ytInitialData JSON: %w", err)
	}

	var result map[string]json.RawMessage
	if err := json.Unmarshal([]byte(jsonStr), &result); err != nil {
		return nil, fmt.Errorf("parse ytInitialData: %w", err)
	}
	return result, nil
}

// extractJSON extracts a complete JSON object from a string starting with '{'.
func extractJSON(s string) (string, error) {
	if len(s) == 0 || s[0] != '{' {
		return "", errors.New("expected JSON object")
	}
	depth := 0
	inStr := false
	escaped := false
	for i, ch := range s {
		if escaped {
			escaped = false
			continue
		}
		if ch == '\\' && inStr {
			escaped = true
			continue
		}
		if ch == '"' {
			inStr = !inStr
			continue
		}
		if inStr {
			continue
		}
		switch ch {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return s[:i+1], nil
			}
		}
	}
	return "", errors.New("unterminated JSON object")
}

// --- JSON types for ytInitialData and browse API response ---

type browseResponse struct {
	OnResponseReceivedActions []struct {
		AppendContinuationItemsAction struct {
			ContinuationItems []richItem `json:"continuationItems"`
		} `json:"appendContinuationItemsAction"`
	} `json:"onResponseReceivedActions"`
}

type richItem struct {
	RichItemRenderer         *richItemRenderer         `json:"richItemRenderer"`
	ContinuationItemRenderer *continuationItemRenderer `json:"continuationItemRenderer"`
}

type richItemRenderer struct {
	Content struct {
		VideoRenderer   *videoRenderer   `json:"videoRenderer"`
		LockupViewModel *lockupViewModel `json:"lockupViewModel"`
	} `json:"content"`
}

// lockupViewModel is the newer form of a video in a channel's grid, in place
// of videoRenderer. Field paths follow yt-dlp's _extract_lockup_view_model.
type lockupViewModel struct {
	ContentID    string `json:"contentId"`
	ContentType  string `json:"contentType"`
	ContentImage struct {
		ThumbnailViewModel struct {
			Overlays []struct {
				ThumbnailBottomOverlayViewModel struct {
					Badges []thumbnailBadge `json:"badges"`
				} `json:"thumbnailBottomOverlayViewModel"`
				ThumbnailOverlayBadgeViewModel struct {
					ThumbnailBadges []thumbnailBadge `json:"thumbnailBadges"`
				} `json:"thumbnailOverlayBadgeViewModel"`
			} `json:"overlays"`
		} `json:"thumbnailViewModel"`
	} `json:"contentImage"`
	Metadata struct {
		LockupMetadataViewModel struct {
			Title struct {
				Content string `json:"content"`
			} `json:"title"`
			Metadata struct {
				ContentMetadataViewModel struct {
					MetadataRows []struct {
						MetadataParts []struct {
							Text struct {
								Content string `json:"content"`
							} `json:"text"`
							AccessibilityLabel string `json:"accessibilityLabel"`
						} `json:"metadataParts"`
					} `json:"metadataRows"`
				} `json:"contentMetadataViewModel"`
			} `json:"metadata"`
		} `json:"lockupMetadataViewModel"`
	} `json:"metadata"`
}

type thumbnailBadge struct {
	ThumbnailBadgeViewModel struct {
		Text string `json:"text"`
	} `json:"thumbnailBadgeViewModel"`
}

// video converts a lockup to a Video. Anything but a video gives a zero ID.
func (l *lockupViewModel) video() Video {
	if l.ContentType != "LOCKUP_CONTENT_TYPE_VIDEO" {
		return Video{}
	}
	md := l.Metadata.LockupMetadataViewModel
	v := Video{ID: l.ContentID, Title: md.Title.Content}

	// The views-and-age row is the one whose last part has an
	// accessibility label: ["1.2K views", "2 years ago"].
	for _, row := range md.Metadata.ContentMetadataViewModel.MetadataRows {
		parts := row.MetadataParts
		if len(parts) == 0 || parts[len(parts)-1].AccessibilityLabel == "" {
			continue
		}
		v.PublishedText = parts[len(parts)-1].Text.Content
		if len(parts) == 2 {
			v.ViewCount = parts[0].Text.Content
		}
		break
	}

	for _, o := range l.ContentImage.ThumbnailViewModel.Overlays {
		for _, b := range append(o.ThumbnailBottomOverlayViewModel.Badges, o.ThumbnailOverlayBadgeViewModel.ThumbnailBadges...) {
			if t := b.ThumbnailBadgeViewModel.Text; t != "" && v.Duration == "" {
				v.Duration = t
			}
		}
	}
	return v
}

type continuationItemRenderer struct {
	ContinuationEndpoint struct {
		ContinuationCommand struct {
			Token string `json:"token"`
		} `json:"continuationCommand"`
	} `json:"continuationEndpoint"`
}

type videoRenderer struct {
	VideoID string `json:"videoId"`
	Title   struct {
		Runs []struct {
			Text string `json:"text"`
		} `json:"runs"`
		AccessibilityData struct {
			AccessibilityData struct {
				Label string `json:"label"`
			} `json:"accessibilityData"`
		} `json:"accessibility"`
	} `json:"title"`
	PublishedTimeText struct {
		SimpleText string `json:"simpleText"`
	} `json:"publishedTimeText"`
	ViewCountText struct {
		SimpleText string `json:"simpleText"`
		Runs       []struct {
			Text string `json:"text"`
		} `json:"runs"`
	} `json:"viewCountText"`
	LengthText struct {
		SimpleText string `json:"simpleText"`
	} `json:"lengthText"`
}

func (v *videoRenderer) title() string {
	if len(v.Title.Runs) > 0 {
		return v.Title.Runs[0].Text
	}
	return v.Title.AccessibilityData.AccessibilityData.Label
}

func (v *videoRenderer) viewCount() string {
	if v.ViewCountText.SimpleText != "" {
		return v.ViewCountText.SimpleText
	}
	var parts []string
	for _, r := range v.ViewCountText.Runs {
		parts = append(parts, r.Text)
	}
	return strings.Join(parts, "")
}

// parseChannelPage extracts channel info, initial videos, and a continuation token
// from the parsed ytInitialData map.
func parseChannelPage(data map[string]json.RawMessage) (Channel, []Video, string, error) {
	var ch Channel

	// metadata.channelMetadataRenderer is the most reliable source.
	// externalId is the UCxxx channel ID; vanityUrl is the @handle.
	if raw, ok := data["metadata"]; ok {
		var meta struct {
			ChannelMetadataRenderer struct {
				ExternalID string `json:"externalId"`
				Title      string `json:"title"`
				VanityURL  string `json:"vanityUrl"`
			} `json:"channelMetadataRenderer"`
		}
		if json.Unmarshal(raw, &meta) == nil {
			ch.ID = meta.ChannelMetadataRenderer.ExternalID
			ch.Name = meta.ChannelMetadataRenderer.Title
			ch.Handle = meta.ChannelMetadataRenderer.VanityURL
		}
	}

	// Fall back to header renderers for any fields still missing.
	if raw, ok := data["header"]; ok {
		var header struct {
			// Classic layout
			C4TabbedHeaderRenderer struct {
				ChannelID         string `json:"channelId"`
				Title             string `json:"title"`
				ChannelHandleText struct {
					Runs []struct {
						Text string `json:"text"`
					} `json:"runs"`
					SimpleText string `json:"simpleText"`
				} `json:"channelHandleText"`
			} `json:"c4TabbedHeaderRenderer"`
			// Newer layout
			PageHeaderRenderer struct {
				PageTitle string `json:"pageTitle"`
			} `json:"pageHeaderRenderer"`
		}
		if json.Unmarshal(raw, &header) == nil {
			c4 := header.C4TabbedHeaderRenderer
			if ch.ID == "" {
				ch.ID = c4.ChannelID
			}
			if ch.Name == "" {
				ch.Name = c4.Title
				if ch.Name == "" {
					ch.Name = header.PageHeaderRenderer.PageTitle
				}
			}
			if ch.Handle == "" {
				if c4.ChannelHandleText.SimpleText != "" {
					ch.Handle = c4.ChannelHandleText.SimpleText
				} else if len(c4.ChannelHandleText.Runs) > 0 {
					ch.Handle = c4.ChannelHandleText.Runs[0].Text
				}
			}
		}
	}

	// Drill into contents → twoColumnBrowseResultsRenderer → tabs → selected tab
	var contents struct {
		TwoColumnBrowseResultsRenderer struct {
			Tabs []struct {
				TabRenderer struct {
					Title    string `json:"title"`
					Selected bool   `json:"selected"`
					Content  struct {
						RichGridRenderer struct {
							Contents []richItem `json:"contents"`
						} `json:"richGridRenderer"`
						SectionListRenderer struct {
							Contents []struct {
								ItemSectionRenderer struct {
									Contents []struct {
										GridRenderer struct {
											Items []struct {
												GridVideoRenderer *videoRenderer `json:"gridVideoRenderer"`
											} `json:"items"`
										} `json:"gridRenderer"`
									} `json:"contents"`
								} `json:"itemSectionRenderer"`
							} `json:"contents"`
						} `json:"sectionListRenderer"`
					} `json:"content"`
				} `json:"tabRenderer"`
			} `json:"tabs"`
		} `json:"twoColumnBrowseResultsRenderer"`
	}
	if raw, ok := data["contents"]; ok {
		if err := json.Unmarshal(raw, &contents); err != nil {
			return ch, nil, "", fmt.Errorf("parse contents: %w", err)
		}
	}

	var videos []Video
	var token string

	for _, tab := range contents.TwoColumnBrowseResultsRenderer.Tabs {
		tr := tab.TabRenderer
		if !tr.Selected {
			continue
		}
		// richGridRenderer path (most common)
		items := tr.Content.RichGridRenderer.Contents
		if len(items) > 0 {
			videos, token = parseRichItems(items)
			break
		}
		// sectionListRenderer / gridRenderer path (some channels)
		for _, section := range tr.Content.SectionListRenderer.Contents {
			for _, inner := range section.ItemSectionRenderer.Contents {
				for _, gi := range inner.GridRenderer.Items {
					if gi.GridVideoRenderer != nil {
						v := gridVideoRendererToVideo(gi.GridVideoRenderer)
						if v.ID != "" {
							videos = append(videos, v)
						}
					}
				}
			}
		}
		break
	}

	return ch, videos, token, nil
}

// parseRichItems converts a slice of richItems into Videos and returns the
// next continuation token (if any).
func parseRichItems(items []richItem) ([]Video, string) {
	var videos []Video
	var token string
	for _, item := range items {
		if item.ContinuationItemRenderer != nil {
			token = item.ContinuationItemRenderer.ContinuationEndpoint.ContinuationCommand.Token
		}
		if item.RichItemRenderer != nil {
			var v Video
			switch c := item.RichItemRenderer.Content; {
			case c.VideoRenderer != nil:
				v = richVideoRendererToVideo(c.VideoRenderer)
			case c.LockupViewModel != nil:
				v = c.LockupViewModel.video()
			}
			if v.ID != "" {
				videos = append(videos, v)
			}
		}
	}
	return videos, token
}

func richVideoRendererToVideo(vr *videoRenderer) Video {
	return Video{
		ID:            vr.VideoID,
		Title:         vr.title(),
		PublishedText: vr.PublishedTimeText.SimpleText,
		Duration:      vr.LengthText.SimpleText,
		ViewCount:     vr.viewCount(),
	}
}

func gridVideoRendererToVideo(vr *videoRenderer) Video {
	return richVideoRendererToVideo(vr)
}
