package yttranscript

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestParsePlayerResponse(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		wantLen  int
		wantName string
		wantErr  string // substring; empty means no error
	}{
		{
			name:    "bot check",
			body:    `{"playabilityStatus":{"status":"LOGIN_REQUIRED","reason":"Sign in to confirm you’re not a bot"}}`,
			wantErr: "LOGIN_REQUIRED: Sign in to confirm you’re not a bot",
		},
		{
			name:    "unplayable without reason",
			body:    `{"playabilityStatus":{"status":"UNPLAYABLE"}}`,
			wantErr: "no caption tracks: UNPLAYABLE",
		},
		{
			name:    "playable but no captions",
			body:    `{"playabilityStatus":{"status":"OK"}}`,
			wantErr: "no caption tracks",
		},
		{
			name:    "tracks needing a po_token",
			body:    `{"captions":{"playerCaptionsTracklistRenderer":{"captionTracks":[{"baseUrl":"https://www.youtube.com/api/timedtext?v=x&exp=xpo,xwmhp,xpe&lang=en","languageCode":"en"}]}}}`,
			wantErr: "po_token",
		},
		{
			name:     "usable tracks, name as runs",
			body:     `{"captions":{"playerCaptionsTracklistRenderer":{"captionTracks":[{"baseUrl":"https://www.youtube.com/api/timedtext?v=x&xospf=1&lang=en","languageCode":"en","kind":"asr","name":{"runs":[{"text":"English (auto-generated)"}]}}]}}}`,
			wantLen:  1,
			wantName: "English (auto-generated)",
		},
		{
			name:    "usable tracks",
			body:    `{"playabilityStatus":{"status":"OK"},"captions":{"playerCaptionsTracklistRenderer":{"captionTracks":[{"baseUrl":"https://www.youtube.com/api/timedtext?v=x&xospf=1&lang=en","languageCode":"en","kind":"asr","name":{"simpleText":"English (auto-generated)"}}]}}}`,
			wantLen: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tracks, err := parsePlayerResponse([]byte(tt.body))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(tracks) != tt.wantLen {
				t.Fatalf("got %d tracks, want %d", len(tracks), tt.wantLen)
			}
			if tt.wantName != "" && tracks[0].Name != tt.wantName {
				t.Errorf("Name = %q, want %q", tracks[0].Name, tt.wantName)
			}
			if !tracks[0].IsGenerated {
				t.Errorf("IsGenerated = false, want true for kind=asr")
			}
		})
	}
}

func TestNeedsPOToken(t *testing.T) {
	tests := map[string]bool{
		"https://www.youtube.com/api/timedtext?v=x&exp=xpo,xwmhp,xpe": true,
		"https://www.youtube.com/api/timedtext?v=x&exp=xpe":           true,
		"https://www.youtube.com/api/timedtext?v=x&exp=xpo,xpex":      false,
		"https://www.youtube.com/api/timedtext?v=x&xospf=1":           false,
	}
	for u, want := range tests {
		if got := needsPOToken(u); got != want {
			t.Errorf("needsPOToken(%q) = %v, want %v", u, got, want)
		}
	}
}

// fetchPageInfo must stop reading once it has the key and visitorData, not
// wait for the rest of a 1.5 MB page on a slow line.
func TestFetchPageInfo_StopsEarly(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, strings.Repeat("x", 40<<10))
		fmt.Fprint(w, `"INNERTUBE_API_KEY":"AIzaTEST","visitorData":"CgtVISITOR"`)
		w.(http.Flusher).Flush()
		<-release // the rest of the page never arrives
	}))
	defer srv.Close()
	defer close(release)

	old := videoBaseURL
	videoBaseURL = srv.URL + "/watch?v=%s"
	defer func() { videoBaseURL = old }()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	key, vd, err := fetchPageInfo(ctx, "msh1mcQhMTQ")
	if err != nil {
		t.Fatal(err)
	}
	if key != "AIzaTEST" || vd != "CgtVISITOR" {
		t.Errorf("got key %q, visitorData %q", key, vd)
	}
}

func TestParsePlayerResponse_Blocked(t *testing.T) {
	tests := map[string]struct {
		body    string
		blocked bool
	}{
		"bot check": {
			body:    `{"playabilityStatus":{"status":"LOGIN_REQUIRED","reason":"Sign in to confirm you’re not a bot"}}`,
			blocked: true,
		},
		"age check": {
			body:    `{"playabilityStatus":{"status":"LOGIN_REQUIRED","reason":"Sign in to confirm your age"}}`,
			blocked: false,
		},
		"unplayable": {
			body:    `{"playabilityStatus":{"status":"UNPLAYABLE","reason":"Video unavailable"}}`,
			blocked: false,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := parsePlayerResponse([]byte(tt.body))
			if err == nil {
				t.Fatal("want an error")
			}
			if got := errors.Is(err, ErrBlocked); got != tt.blocked {
				t.Errorf("errors.Is(%v, ErrBlocked) = %v, want %v", err, got, tt.blocked)
			}
		})
	}
}

// fakeYouTube serves a watch page and a player API whose reply depends on the
// client, keyed by X-YouTube-Client-Name. A reply of "429" sends HTTP 429; a
// "page" reply of "500" makes the watch page fail.
func fakeYouTube(t *testing.T, replies map[string]string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/watch":
			if replies["page"] == "500" {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `"INNERTUBE_API_KEY":"AIzaTEST","visitorData":"CgtVISITOR"`)
		case "/player":
			reply := replies[r.Header.Get("X-YouTube-Client-Name")]
			if reply == "429" {
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			fmt.Fprint(w, reply)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	oldPage, oldPlayer := videoBaseURL, innertubeURL
	videoBaseURL, innertubeURL = srv.URL+"/watch?v=%s", srv.URL+"/player"
	t.Cleanup(func() { videoBaseURL, innertubeURL = oldPage, oldPlayer })
}

func TestFetchCaptionTracks_Blocked(t *testing.T) {
	const (
		bot      = `{"playabilityStatus":{"status":"LOGIN_REQUIRED","reason":"Sign in to confirm you’re not a bot"}}`
		noTracks = `{"playabilityStatus":{"status":"OK"}}`
		visionOS = "101"
		vr       = "56"
	)
	tests := map[string]struct {
		replies map[string]string
		blocked bool
	}{
		"every client gets the bot check": {map[string]string{visionOS: bot, vr: bot}, true},
		"every client gets 429":           {map[string]string{visionOS: "429", vr: "429"}, true},
		"bot check and 429":               {map[string]string{visionOS: bot, vr: "429"}, true},
		// ANDROID_VR gets the bot check on its own; the video just has no captions.
		"no captions, then bot check": {map[string]string{visionOS: noTracks, vr: bot}, false},
		// Without the page there's no visitorData, and the bot check follows.
		"watch page failed, then bot checks": {map[string]string{"page": "500", visionOS: bot, vr: bot}, false},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			fakeYouTube(t, tt.replies)
			_, err := fetchCaptionTracks(context.Background(), "msh1mcQhMTQ", 5*time.Second)
			if err == nil {
				t.Fatal("want an error")
			}
			if got := errors.Is(err, ErrBlocked); got != tt.blocked {
				t.Errorf("errors.Is(%v, ErrBlocked) = %v, want %v", err, got, tt.blocked)
			}
		})
	}
}

func TestFetchTranscriptData_Blocked(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/timedtext":
			w.WriteHeader(http.StatusTooManyRequests)
		case "/redirect":
			http.Redirect(w, r, "/sorry/index?continue=x", http.StatusFound)
		case "/sorry/index":
			fmt.Fprint(w, "<html>Our systems have detected unusual traffic</html>")
		}
	}))
	defer srv.Close()
	for _, path := range []string{"/api/timedtext?v=x", "/redirect"} {
		_, err := fetchTranscriptData(context.Background(), "x", srv.URL+path)
		if !errors.Is(err, ErrBlocked) {
			t.Errorf("%s: got %v, want ErrBlocked", path, err)
		}
	}
}

// Failing to reach YouTube is a network error, not a block, even when the
// clients then get the bot check for lack of visitorData.
func TestFetchCaptionTracks_NetworkError(t *testing.T) {
	const bot = `{"playabilityStatus":{"status":"LOGIN_REQUIRED","reason":"Sign in to confirm you’re not a bot"}}`

	t.Run("watch page times out", func(t *testing.T) {
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/watch" {
				w.Header().Set("Content-Type", "text/html")
				w.(http.Flusher).Flush()
				<-release // nothing useful ever arrives
				return
			}
			fmt.Fprint(w, bot)
		}))
		defer srv.Close()
		defer close(release) // before srv.Close, which waits for the handler
		oldPage, oldPlayer := videoBaseURL, innertubeURL
		videoBaseURL, innertubeURL = srv.URL+"/watch?v=%s", srv.URL+"/player"
		defer func() { videoBaseURL, innertubeURL = oldPage, oldPlayer }()

		_, err := fetchCaptionTracks(context.Background(), "x", 50*time.Millisecond)
		if !IsNetworkError(err) || errors.Is(err, ErrBlocked) {
			t.Errorf("got %v; want a network error, not a block", err)
		}
	})

	t.Run("nothing listening", func(t *testing.T) {
		srv := httptest.NewServer(http.NotFoundHandler())
		url := srv.URL
		srv.Close()
		oldPage, oldPlayer := videoBaseURL, innertubeURL
		videoBaseURL, innertubeURL = url+"/watch?v=%s", url+"/player"
		defer func() { videoBaseURL, innertubeURL = oldPage, oldPlayer }()

		_, err := fetchCaptionTracks(context.Background(), "x", time.Second)
		if !IsNetworkError(err) || errors.Is(err, ErrBlocked) {
			t.Errorf("got %v; want a network error, not a block", err)
		}
	})

	t.Run("a refusal is not a network error", func(t *testing.T) {
		fakeYouTube(t, map[string]string{"101": bot, "56": bot})
		_, err := fetchCaptionTracks(context.Background(), "x", time.Second)
		if IsNetworkError(err) {
			t.Errorf("got %v; a bot check is not a network error", err)
		}
	})
}
