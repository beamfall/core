package mediahttp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/playback"
)

func TestPlaybackIncidentReportsDeliveryStageWithoutPrivateData(t *testing.T) {
	log := captureDefaultLogger(t)
	request := httptest.NewRequest(http.MethodGet, "/api/media/hls/private-grant/rung/init.mp4", nil)
	rec := httptest.NewRecorder()
	writeLiveHLSError(rec, request, fmt.Errorf("/private/movie.mkv: %w", playback.ErrTranscodeFailed))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d", rec.Code)
	}
	got := log.String()
	for _, field := range []string{"level=WARN", "playback incident", "transport=hls", "artifact_stage=initialization", "failure_category=encoder-failed"} {
		if !strings.Contains(got, field) {
			t.Fatalf("missing %q in %q", field, got)
		}
	}
	for _, secret := range []string{"private-grant", "movie.mkv"} {
		if strings.Contains(got, secret) {
			t.Fatalf("incident contains %q", secret)
		}
	}
}

func TestPlaybackIncidentIgnoresCanceledOrMissingArtifact(t *testing.T) {
	log := captureDefaultLogger(t)
	req := httptest.NewRequest(http.MethodGet, "/api/media/hls/grant/rung/seg00000.m4s", nil)
	recordHLSPlaybackIncident(req, playback.ErrNotFound)
	ctx, cancel := context.WithCancel(req.Context())
	cancel()
	recordHLSPlaybackIncident(req.WithContext(ctx), errors.New("process ended"))
	if got := log.String(); got != "" {
		t.Fatalf("unexpected incident: %q", got)
	}
}
