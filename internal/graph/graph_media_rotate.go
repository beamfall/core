package graph

import (
	"context"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

// MediaRotator turns a photo's derivatives by whole quarter turns without
// touching the original file (CORE-2991); *artwork.Service satisfies it. The
// handler finds it behind the ArtworkLocator it already holds, so builds
// without derivative storage simply cannot rotate.
type MediaRotator interface {
	RotateImage(ctx context.Context, id store.MediaID, quarterTurns int) (int, error)
}

// rotateMedia is the manager-gated per-Media orientation override. quarterTurns
// is a signed number of clockwise quarter turns added to the stored override
// (1 turns right, -1 left); the override survives rescans and the original
// file is never rewritten. Only photos can be rotated.
func (h *Handler) rotateMedia(ctx context.Context, scope auth.Scope, req request) (MediaInfo, error) {
	mediaID := store.MediaID(trimmedVariable(req, "mediaID"))
	if mediaID == "" {
		return MediaInfo{}, clientError("mediaID is required")
	}
	turns := intVar(req, "quarterTurns")
	if turns < -3 || turns > 3 || turns == 0 {
		return MediaInfo{}, clientError("quarterTurns must be between -3 and 3 and not zero")
	}
	media, err := h.store.Media(ctx, mediaID, scope.LibraryFilter())
	if err != nil {
		return MediaInfo{}, clientError("unknown media")
	}
	rotator, ok := h.artwork.(MediaRotator)
	if !ok {
		return MediaInfo{}, clientError("photo rotation is unavailable on this server")
	}
	if _, err := rotator.RotateImage(ctx, mediaID, turns); err != nil {
		return MediaInfo{}, err
	}
	return h.mediaInfo(ctx, scope, media)
}
