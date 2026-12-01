package graph

import (
	"context"
	"log/slog"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

// imageDeriver re-renders a still Media item's preview and thumbnails from its
// source file. The production artwork service implements it; the rotation
// mutation uses it to serve the new orientation at once (CORE-2991).
type imageDeriver interface {
	DeriveImage(ctx context.Context, id store.MediaID, path, fingerprint string) error
}

// setMediaRotation stores a photo's non-destructive orientation override
// (CORE-2991): a clockwise quarter turn (0, 90, 180 or 270) applied on top of
// the file's EXIF orientation when the preview and thumbnails are derived.
// The original file is never rewritten, and the override survives a rescan.
// It is a curation edit like editMediaMetadata, so it is Manager-or-adult
// gated and reveal-and-Library filtered; a hidden item reads "unknown media".
func (h *Handler) setMediaRotation(ctx context.Context, scope auth.Scope, req request) (MediaInfo, error) {
	if h.store == nil {
		return MediaInfo{}, clientError("store unavailable")
	}
	mediaID := store.MediaID(trimmedVariable(req, "mediaID"))
	if mediaID == "" {
		return MediaInfo{}, clientError("mediaID is required")
	}
	if _, ok := req.Variables["rotation"]; !ok {
		return MediaInfo{}, clientError("rotation is required")
	}
	degrees := intVar(req, "rotation")
	if !store.ValidMediaRotation(degrees) {
		return MediaInfo{}, clientError("rotation must be 0, 90, 180 or 270")
	}
	media, err := h.store.Media(ctx, mediaID, scope.LibraryFilter())
	if err != nil {
		return MediaInfo{}, clientError("unknown media")
	}
	if media.Class != store.MediaClassImage {
		return MediaInfo{}, clientError("only photos can be rotated")
	}
	writeFilter := scope.LibraryWriteFilter(store.LibraryWriteManager | store.LibraryWriteAdult)
	if err := h.store.SetMediaRotation(ctx, mediaID, degrees, writeFilter); err != nil {
		return MediaInfo{}, clientError("unknown media")
	}
	h.rederiveImage(store.WithArtworkOwner(ctx, media.LibraryID), media, scope)
	info, err := h.mediaInfo(ctx, scope, media)
	if err != nil {
		return MediaInfo{}, err
	}
	info.MediaClass = string(media.Class)
	info.Rotation = degrees
	info.ArtworkSlots = h.mediaArtworkSlots(media.ID)
	return info, nil
}

// rederiveImage re-renders the item's derivatives with the stored override so
// the next poster or thumbnail request serves the turned image. A failure is
// logged, not returned: the override is stored and the next scan derives it.
func (h *Handler) rederiveImage(ctx context.Context, media store.Media, scope auth.Scope) {
	deriver, ok := h.artwork.(imageDeriver)
	if !ok {
		return
	}
	file, err := h.store.PrimaryMediaFile(ctx, media.ID, scope.LibraryFilter())
	if err != nil {
		slog.Warn("rotation: no primary file to re-derive", "media", media.ID, "error", err)
		return
	}
	if err := deriver.DeriveImage(ctx, media.ID, file.Path, file.ContentFingerprint); err != nil {
		slog.Warn("rotation: re-derive failed", "media", media.ID, "error", err)
	}
}
