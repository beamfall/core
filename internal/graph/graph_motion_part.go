package graph

import (
	"context"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

// MotionPartInfo is the short clip paired with a still image (CORE-2987): a
// Live Photo's motion half. MediaID names the clip's own Media, which a client
// plays through the same direct-stream route as any clip; the clip never
// appears in listings on its own while its still is untrashed.
type MotionPartInfo struct {
	MediaID    string `json:"mediaID"`
	DurationMs int    `json:"durationMs"`
}

// mediaMotionPart returns an image Media's paired motion clip, or nil when it
// has none. Both reads run under the viewer's LibraryFilter: Store.MediaParts
// drops a clip the filter hides, and the clip's own Media read must pass the
// same filter, so a hidden clip never surfaces.
func (h *Handler) mediaMotionPart(ctx context.Context, scope auth.Scope, media store.Media) *MotionPartInfo {
	if media.Class != store.MediaClassImage {
		return nil
	}
	filter := scope.LibraryFilter()
	parts, err := h.store.MediaParts(ctx, media.ID, filter)
	if err != nil {
		return nil
	}
	for _, part := range parts {
		if part.Role != store.MediaPartRoleMotion {
			continue
		}
		clip, err := h.store.Media(ctx, part.File.MediaID, filter)
		if err != nil || clip.Class != store.MediaClassVideo {
			return nil
		}
		return &MotionPartInfo{MediaID: string(clip.ID), DurationMs: clip.DurationSeconds * 1000}
	}
	return nil
}
