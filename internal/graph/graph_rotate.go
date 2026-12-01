package graph

import (
	"context"
	"errors"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

// ImageRotator records a non-destructive rotation for an image Media and
// regenerates its derivatives (CORE-2991). *artwork.Service implements it;
// rotateMedia discovers it on the wired ArtworkLocator, so a build without
// an artwork service reports rotate unavailable instead of guessing.
type ImageRotator interface {
	RotateImage(ctx context.Context, id store.MediaID, filter store.LibraryFilter, degrees int) error
}

// RotateMediaResult is rotateMedia's answer: the rotation now recorded and
// the poster's new artwork version and URL, so a client can refresh the
// image without refetching the Media. ArtworkVersion and PosterURL are empty
// when no poster could be derived.
type RotateMediaResult struct {
	MediaID        string `json:"mediaID"`
	Rotation       int    `json:"rotation"`
	ArtworkVersion string `json:"artworkVersion"`
	PosterURL      string `json:"posterURL"`
}

// rotateMedia resolves rotateMedia(mediaID, degrees): an absolute clockwise
// rotation of 0 (reset), 90, 180 or 270 applied to a still image without
// touching the original file. The viewer's LibraryFilter binds the write: a
// Media it hides answers exactly like an unknown ID.
func (h *Handler) rotateMedia(ctx context.Context, scope auth.Scope, req request) (RotateMediaResult, error) {
	mediaID := store.MediaID(trimmedVariable(req, "mediaID"))
	if mediaID == "" {
		return RotateMediaResult{}, clientError("mediaID is required")
	}
	raw, ok := wholeNumber(req.Variables["degrees"])
	if !ok || raw < 0 || raw > 270 || !store.ValidMediaRotation(int(raw)) {
		return RotateMediaResult{}, clientError("degrees must be 0, 90, 180 or 270")
	}
	degrees := int(raw)
	rotator, ok := h.artwork.(ImageRotator)
	if !ok {
		return RotateMediaResult{}, clientError("rotate unavailable")
	}
	filter := scope.LibraryFilter()
	media, err := h.store.Media(ctx, mediaID, filter)
	if err != nil {
		return RotateMediaResult{}, clientError("unknown media")
	}
	if media.Class != store.MediaClassImage {
		return RotateMediaResult{}, clientError("only image media can be rotated")
	}
	if err := rotator.RotateImage(ctx, mediaID, filter, degrees); err != nil {
		if errors.Is(err, store.ErrMediaNotRotatable) {
			return RotateMediaResult{}, clientError("only image media can be rotated")
		}
		return RotateMediaResult{}, err
	}
	result := RotateMediaResult{MediaID: string(mediaID), Rotation: degrees}
	if version, ok := h.artwork.ArtworkVersion(mediaID, artwork.SlotPoster); ok {
		result.ArtworkVersion = version
		result.PosterURL = "/api/media/artwork/" + string(mediaID) + "/" + artwork.SlotPoster + "?v=" + version
	}
	return result, nil
}

// *artwork.Service is the production ImageRotator.
var _ ImageRotator = (*artwork.Service)(nil)
