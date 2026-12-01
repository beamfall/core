package artwork

import (
	"context"
	"errors"
	"fmt"

	"github.com/beamfall/core/internal/store"
)

// RotatingImageScaler is the optional FFmpeg seam for a user's non-destructive
// rotate (CORE-2991): ScaleArtwork plus a clockwise orientation override
// applied after the source's own EXIF orientation. The real *ffmpeg.Runner
// implements it; NewService discovers it on the grabber.
type RotatingImageScaler interface {
	ScaleArtworkRotated(ctx context.Context, src string, width int, png bool, rotation int) ([]byte, error)
}

// scaleImage scales a still source with the Media's rotation applied. Rotation
// 0 is the plain ScaleArtwork; a rotation the scaler cannot apply is an error
// rather than a silently unrotated preview.
func (s *Service) scaleImage(ctx context.Context, src string, width int, png bool, rotation int) ([]byte, error) {
	if rotation == 0 {
		return s.scaler.ScaleArtwork(ctx, src, width, png)
	}
	rotating, ok := s.scaler.(RotatingImageScaler)
	if !ok {
		return nil, errors.New("image scaler cannot apply a rotation")
	}
	return rotating.ScaleArtworkRotated(ctx, src, width, png, rotation)
}

// rotationStamp is the derivative marker's rotation suffix: empty for an
// unrotated Media, so existing markers stay current, and ":r<degrees>"
// otherwise, so changing the rotation regenerates the derivative set.
func rotationStamp(rotation int) string {
	if rotation == 0 {
		return ""
	}
	return fmt.Sprintf(":r%d", rotation)
}

// RotateImage records a clockwise rotation (0, 90, 180 or 270 degrees) for a
// visible image Media and regenerates its poster and buckets with it applied.
// The original file is only read. The filter is the caller's: a Media it hides
// reads as not found, so a Profile cannot rotate, or learn of, another
// account's private image. Derivatives stay keyed by the Media ID, and the
// rewrite drops the cached artwork version, so served URLs change.
func (s *Service) RotateImage(ctx context.Context, id store.MediaID, filter store.LibraryFilter, degrees int) error {
	if err := s.store.SetMediaOrientationOverride(ctx, id, filter, degrees); err != nil {
		return err
	}
	file, err := s.store.PrimaryMediaFile(ctx, id, filter)
	if err != nil {
		return fmt.Errorf("loading primary file for %s: %w", id, err)
	}
	return s.DeriveImage(ctx, id, file.Path, file.ContentFingerprint)
}
