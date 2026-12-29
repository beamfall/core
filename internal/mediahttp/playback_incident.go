package mediahttp

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"path"
	"strings"

	"github.com/beamfall/core/internal/playback"
)

// recordHLSPlaybackIncident reports server-side delivery failures for the
// diagnostics log ring. Never attach the incoming route or the raw error.
// A player moving to another segment can cancel an outstanding request.
func recordHLSPlaybackIncident(r *http.Request, err error) {
	if r.Context().Err() != nil || errors.Is(err, context.Canceled) {
		return
	}
	var category string
	switch {
	case errors.Is(err, playback.ErrSessionEvicted), errors.Is(err, playback.ErrNotFound):
		return
	case errors.Is(err, playback.ErrTranscodeCapacity):
		category = "capacity"
	case errors.Is(err, playback.ErrEncryptedLiveUnavailable):
		category = "source-unavailable"
	case errors.Is(err, playback.ErrTranscodeFailed):
		category = "encoder-failed"
	case errors.Is(err, context.DeadlineExceeded):
		category = "deadline"
	default:
		category = "delivery-failed"
	}

	stage := "artifact"
	name := path.Base(r.URL.Path)
	switch {
	case name == "init.mp4":
		stage = "initialization"
	case strings.HasSuffix(name, ".m3u8"):
		stage = "playlist"
	case strings.HasSuffix(name, ".m4s"):
		stage = "segment"
	}
	slog.WarnContext(r.Context(), "playback incident", "transport", "hls", "artifact_stage", stage, "failure_category", category)
}
