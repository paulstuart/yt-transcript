package yttranscript

import (
	"context"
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
