package server

import "testing"

func TestPlaybackIncidentRequestAcceptsOnlyBoundedClassifications(t *testing.T) {
	for _, tt := range []struct {
		name string
		req  playbackIncidentRequest
		want bool
	}{
		{"url", playbackIncidentRequest{"media", "url", -1000}, true},
		{"media", playbackIncidentRequest{"media", "core-media", -12881}, true},
		{"other", playbackIncidentRequest{"media", "other", 0}, true},
		{"other-code", playbackIncidentRequest{"media", "other", 7}, false},
		{"unknown-domain", playbackIncidentRequest{"media", "private-error-name", 0}, false},
		{"out-of-range", playbackIncidentRequest{"media", "url", -100001}, false},
		{"missing-media", playbackIncidentRequest{"", "url", -1000}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.req.valid(); got != tt.want {
				t.Fatalf("valid() = %v, want %v", got, tt.want)
			}
		})
	}
}
