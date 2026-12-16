package yttranscript

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	neturl "net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

const userAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"

// ErrBlocked is wrapped by fetch errors that mean YouTube is refusing this
// network: HTTP 429, Google's "Sorry..." page, or every player client told
// "Sign in to confirm you're not a bot". More requests tend to make such a
// block last longer, so a caller fetching many videos should stop.
var ErrBlocked = errors.New("blocked by YouTube")

var (
	// vars so tests can point them elsewhere
	videoBaseURL = "https://www.youtube.com/watch?v=%s"
	innertubeURL = "https://www.youtube.com/youtubei/v1/player"

	apiKeyRegex      = regexp.MustCompile(`"INNERTUBE_API_KEY":\s*"([a-zA-Z0-9_-]+)"`)
	visitorDataRegex = regexp.MustCompile(`"visitorData":"([^"]+)"`)
	// No Client.Timeout: each fetch is bounded by its context instead, so a
	// slow line can be given more time with Client's timeout.
	httpClient = &http.Client{
		Transport: &http.Transport{
			MaxIdleConns:        10,
			MaxIdleConnsPerHost: 5,
			IdleConnTimeout:     90 * time.Second,
		},
	}
)

// DebugWriter is the destination for HTTP debug logging when YTT_DEBUG=1.
// It defaults to os.Stderr and may be reassigned in main() before any requests are made.
var DebugWriter io.Writer = os.Stderr

func init() {
	if os.Getenv("YTT_DEBUG") == "1" {
		httpClient.Transport = &logTransport{Transport: httpClient.Transport}
	}
}

// logTransport wraps an http.RoundTripper to log requests and responses.
type logTransport struct {
	Transport http.RoundTripper
}

func (l *logTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	dumpReq, _ := httputil.DumpRequestOut(req, true)
	fmt.Fprintf(DebugWriter, "--- Request ---\n%s\n", dumpReq)

	resp, err := l.Transport.RoundTrip(req)
	if err != nil {
		return nil, err
	}

	// Dumping an HTML body would read all of the ~1.5 MB watch page, which
	// fetchPageInfo stops reading early. Log its headers, then the body
	// as the caller reads it.
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
		dumpResp, _ := httputil.DumpResponse(resp, false)
		fmt.Fprintf(DebugWriter, "--- Response ---\n%s", dumpResp)
		resp.Body = struct {
			io.Reader
			io.Closer
		}{io.TeeReader(resp.Body, DebugWriter), resp.Body}
		return resp, nil
	}

	dumpResp, _ := httputil.DumpResponse(resp, true)
	fmt.Fprintf(DebugWriter, "--- Response ---\n%s\n", dumpResp)
	return resp, nil
}

// captionTrack represents a single caption track from the Innertube response.
type captionTrack struct {
	BaseURL        string
	LanguageCode   string
	Name           string
	IsGenerated    bool
	IsTranslatable bool
}

// fetchPageInfo reads the Innertube API key and visitorData from the video's
// watch page. Both sit in the first 64 KB or so of a page of about 1.5 MB, so
// it stops reading once it has them, which matters on a slow line. A missing
// value is returned empty, not as an error.
func fetchPageInfo(ctx context.Context, videoID string) (apiKey, visitorData string, err error) {
	url := fmt.Sprintf(videoBaseURL, videoID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", "", fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")

	resp, err := httpClient.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("fetch page: %w", err)
	}
	defer resp.Body.Close()

	if err := checkBlocked(resp); err != nil {
		return "", "", fmt.Errorf("fetch page: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("fetch page: HTTP %d", resp.StatusCode)
	}

	var page []byte
	buf := make([]byte, 32<<10)
	for {
		n, rerr := resp.Body.Read(buf)
		page = append(page, buf[:n]...)
		apiKey, _ = extractInnertubeKey(string(page))
		visitorData = extractVisitorData(string(page))
		if apiKey != "" && visitorData != "" {
			return apiKey, visitorData, nil
		}
		if rerr == io.EOF {
			return apiKey, visitorData, nil
		}
		if rerr != nil {
			return apiKey, visitorData, fmt.Errorf("read page body: %w", rerr)
		}
	}
}

// IsNetworkError reports whether err came from failing to reach YouTube at
// all (no connection, a timeout), rather than from YouTube's answer. Such a
// failure says nothing about the video, so it is worth trying again soon.
func IsNetworkError(err error) bool {
	var netErr net.Error // *url.Error, timeouts, context.DeadlineExceeded
	return errors.As(err, &netErr)
}

// checkBlocked returns an error wrapping ErrBlocked if resp is HTTP 429 or
// ended on Google's "Sorry..." page (www.google.com/sorry/...), which a
// redirect can lead to.
func checkBlocked(resp *http.Response) error {
	if resp.StatusCode == http.StatusTooManyRequests {
		return fmt.Errorf("HTTP 429: %w", ErrBlocked)
	}
	if resp.Request != nil && strings.HasPrefix(resp.Request.URL.Path, "/sorry/") {
		return fmt.Errorf("Google \"Sorry...\" page (HTTP %d): %w", resp.StatusCode, ErrBlocked)
	}
	return nil
}

// extractInnertubeKey extracts the INNERTUBE_API_KEY from page HTML.
func extractInnertubeKey(pageHTML string) (string, error) {
	m := apiKeyRegex.FindStringSubmatch(pageHTML)
	if len(m) < 2 {
		return "", fmt.Errorf("INNERTUBE_API_KEY not found in page")
	}
	return m[1], nil
}

// extractVisitorData extracts the visitorData session identifier from page HTML.
// Returns empty string if not found; this value is optional.
func extractVisitorData(pageHTML string) string {
	m := visitorDataRegex.FindStringSubmatch(pageHTML)
	if len(m) < 2 {
		return ""
	}
	return m[1]
}

// innertubeClient identifies a YouTube app to the Innertube player API.
// YouTube treats clients differently: some get "Sign in to confirm you're not
// a bot", and some get caption URLs carrying the exp=xpe experiment flag,
// which makes the timedtext server return an empty 200 unless the request has
// a po_token. Settings come from yt-dlp (yt_dlp/extractor/youtube/_base.py).
type innertubeClient struct {
	name      string         // clientName in the request context
	version   string         // clientVersion
	nameID    string         // X-YouTube-Client-Name header
	userAgent string         // User-Agent header
	extra     map[string]any // other context.client fields
}

// innertubeClients are tried in order until one returns usable caption tracks.
var innertubeClients = []innertubeClient{
	{
		// As of 2026-12-15 yt-dlp got pot-free caption tracks with this
		// client from an IP where ANDROID_VR was refused as a bot.
		name:      "VISIONOS",
		version:   "1.02",
		nameID:    "101",
		userAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 15_7_3) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.0 Safari/605.1.15",
		extra: map[string]any{
			"deviceMake":  "Apple",
			"deviceModel": "RealityDevice17,1",
			"osName":      "visionOS",
			"osVersion":   "26.5.23O471",
		},
	},
	{
		name:      "ANDROID_VR",
		version:   "1.57.29",
		nameID:    "56",
		userAgent: "com.google.android.apps.youtube.vr.oculus/1.57.29 (Linux; U; Android 12L; eureka-user Build/SP2A.210812.015) gzip",
		extra: map[string]any{
			"deviceMake":        "Oculus",
			"deviceModel":       "Quest 3",
			"androidSdkVersion": 32,
			"osName":            "Android",
			"osVersion":         "12L",
		},
	},
}

// fetchCaptionTracks asks each of innertubeClients in turn for the video's
// caption tracks and returns the first usable set. It first reads the API key
// and visitorData from the watch page, taking at most pageTimeout; without
// visitorData, VISIONOS was refused as a bot on 2026-12-15. If every client
// fails, the error lists why each one did.
func fetchCaptionTracks(ctx context.Context, videoID string, pageTimeout time.Duration) ([]captionTrack, error) {
	var errs []string
	pageCtx, cancel := context.WithTimeout(ctx, pageTimeout)
	apiKey, visitorData, err := fetchPageInfo(pageCtx, videoID)
	cancel()
	if err != nil {
		errs = append(errs, fmt.Sprintf("watch page: %v", err))
	}
	// Blocked only if every client was: ANDROID_VR gets the bot check on
	// its own, so it alone says nothing about the network. And not if the
	// watch page failed: without visitorData VISIONOS gets the bot check
	// too, which is a slow line's fault, not a block.
	allBlocked := err == nil
	// A connection failure means nothing is known about the video; keep it
	// in the error chain so callers can tell (see IsNetworkError).
	var netErr net.Error
	errors.As(err, &netErr)
	for _, c := range innertubeClients {
		tracks, err := fetchCaptionTracksWith(ctx, c, videoID, apiKey, visitorData)
		if err == nil {
			return tracks, nil
		}
		errs = append(errs, fmt.Sprintf("%s: %v", c.name, err))
		allBlocked = allBlocked && errors.Is(err, ErrBlocked)
		if netErr == nil {
			errors.As(err, &netErr)
		}
	}
	err = fmt.Errorf("no usable caption tracks for video %s (%s)", videoID, strings.Join(errs, "; "))
	switch {
	case allBlocked:
		err = fmt.Errorf("%w: %w", ErrBlocked, err)
	case netErr != nil:
		err = fmt.Errorf("%w (network: %w)", err, netErr)
	}
	return nil, err
}

// fetchCaptionTracksWith calls the Innertube player API as client c. Tracks
// whose URLs need a po_token (exp=xpe) count as a failure, since the
// timedtext server would return nothing for them.
func fetchCaptionTracksWith(ctx context.Context, c innertubeClient, videoID, apiKey, visitorData string) ([]captionTrack, error) {
	client := map[string]any{
		"clientName":    c.name,
		"clientVersion": c.version,
		"hl":            "en",
		"gl":            "US",
	}
	for k, v := range c.extra {
		client[k] = v
	}
	if visitorData != "" {
		client["visitorData"] = visitorData
	}
	payload := map[string]any{
		"context": map[string]any{
			"client": client,
		},
		"videoId": videoID,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal payload: %w", err)
	}

	url := innertubeURL
	if apiKey != "" {
		url += "?key=" + apiKey
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("X-YouTube-Client-Name", c.nameID)
	req.Header.Set("X-YouTube-Client-Version", c.version)
	if visitorData != "" {
		req.Header.Set("X-Goog-Visitor-Id", visitorData)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("innertube request: %w", err)
	}
	defer resp.Body.Close()

	if err := checkBlocked(resp); err != nil {
		return nil, fmt.Errorf("innertube request: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("innertube request: HTTP %d", resp.StatusCode)
	}

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read innertube response: %w", err)
	}

	return parsePlayerResponse(respBody)
}

// parsePlayerResponse extracts caption tracks from an Innertube player
// response. When there are none, the error carries the playabilityStatus
// (for example "LOGIN_REQUIRED: Sign in to confirm you're not a bot").
func parsePlayerResponse(respBody []byte) ([]captionTrack, error) {
	var data struct {
		PlayabilityStatus struct {
			Status string `json:"status"`
			Reason string `json:"reason"`
		} `json:"playabilityStatus"`
		Captions struct {
			PlayerCaptionsTracklistRenderer struct {
				CaptionTracks []struct {
					BaseURL      string `json:"baseUrl"`
					LanguageCode string `json:"languageCode"`
					Name         struct {
						SimpleText string `json:"simpleText"`
						Runs       []struct {
							Text string `json:"text"`
						} `json:"runs"`
					} `json:"name"`
					Kind           string `json:"kind"`
					IsTranslatable bool   `json:"isTranslatable"`
				} `json:"captionTracks"`
			} `json:"playerCaptionsTracklistRenderer"`
		} `json:"captions"`
	}

	if err := json.Unmarshal(respBody, &data); err != nil {
		return nil, fmt.Errorf("parse innertube response: %w", err)
	}

	raw := data.Captions.PlayerCaptionsTracklistRenderer.CaptionTracks
	if len(raw) == 0 {
		ps := data.PlayabilityStatus
		switch {
		case ps.Status == "LOGIN_REQUIRED" && strings.Contains(ps.Reason, "not a bot"):
			return nil, fmt.Errorf("no caption tracks: %s: %s: %w", ps.Status, ps.Reason, ErrBlocked)
		case ps.Status != "" && ps.Status != "OK" && ps.Reason != "":
			return nil, fmt.Errorf("no caption tracks: %s: %s", ps.Status, ps.Reason)
		case ps.Status != "" && ps.Status != "OK":
			return nil, fmt.Errorf("no caption tracks: %s", ps.Status)
		}
		return nil, fmt.Errorf("no caption tracks")
	}

	tracks := make([]captionTrack, len(raw))
	for i, t := range raw {
		if needsPOToken(t.BaseURL) {
			return nil, fmt.Errorf("caption tracks need a po_token (exp=xpe)")
		}
		// WEB sends the name as simpleText; VISIONOS sends it as runs.
		name := t.Name.SimpleText
		for _, r := range t.Name.Runs {
			name += r.Text
		}
		tracks[i] = captionTrack{
			BaseURL:        t.BaseURL,
			LanguageCode:   t.LanguageCode,
			Name:           name,
			IsGenerated:    t.Kind == "asr",
			IsTranslatable: t.IsTranslatable,
		}
	}
	return tracks, nil
}

// needsPOToken reports whether a timedtext URL's exp parameter includes the
// xpe flag, which turns on po_token enforcement.
func needsPOToken(trackURL string) bool {
	u, err := neturl.Parse(trackURL)
	if err != nil {
		return false
	}
	for _, f := range strings.Split(u.Query().Get("exp"), ",") {
		if f == "xpe" {
			return true
		}
	}
	return false
}

// fetchTranscriptData downloads a caption track in YouTube's json3 format,
// which ParseTranscript reads. json3 has per-word start times for
// auto-generated tracks; the plain format the URL gives without fmt does not.
func fetchTranscriptData(ctx context.Context, videoID, trackURL string) ([]byte, error) {
	u, err := neturl.Parse(trackURL)
	if err != nil {
		return nil, fmt.Errorf("parse track URL: %w", err)
	}
	q := u.Query()
	q.Set("fmt", "json3")
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("Referer", fmt.Sprintf(videoBaseURL, videoID))
	req.Header.Set("Origin", "https://www.youtube.com")

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch transcript: %w", err)
	}
	defer resp.Body.Close()

	if err := checkBlocked(resp); err != nil {
		return nil, fmt.Errorf("fetch transcript: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch transcript: HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read transcript: %w", err)
	}
	if len(bytes.TrimSpace(body)) == 0 {
		// What the timedtext server sends when the URL needed a po_token.
		return nil, fmt.Errorf("fetch transcript: empty response")
	}
	return body, nil
}

// xmlText is used for XML parsing of <text start="..." dur="...">...</text> elements.
type xmlText struct {
	XMLName  xml.Name `xml:"text"`
	Start    float64  `xml:"start,attr"`
	Duration float64  `xml:"dur,attr"`
	Text     string   `xml:",chardata"`
}

// parseTranscriptXML parses YouTube's transcript XML into TranscriptLine entries.
func parseTranscriptXML(xmlStr string) ([]TranscriptLine, error) {
	type transcript struct {
		Texts []xmlText `xml:"text"`
	}

	var t transcript
	if err := xml.Unmarshal([]byte(xmlStr), &t); err != nil {
		return nil, fmt.Errorf("parse transcript XML: %w", err)
	}

	lines := make([]TranscriptLine, 0, len(t.Texts))
	for _, x := range t.Texts {
		text := strings.TrimSpace(html.UnescapeString(x.Text))
		if text == "" {
			continue
		}
		lines = append(lines, TranscriptLine{
			Text:     text,
			Start:    x.Start,
			Duration: x.Duration,
		})
	}
	return lines, nil
}
