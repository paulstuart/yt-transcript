package yttranscript

import (
	"strings"
	"testing"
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
