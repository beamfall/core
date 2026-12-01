package ffmpeg

import (
	"bytes"
	"context"
	"crypto/sha256"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
)

// TestScaleArtworkRotatedTurnsDerivativeNotSource is CORE-2991's derivation
// acceptance: a Media's orientation override turns the derivative clockwise on
// top of the source's EXIF orientation, and the source's bytes are unchanged.
func TestScaleArtworkRotatedTurnsDerivativeNotSource(t *testing.T) {
	requireFFmpeg(t)
	const w, h = 64, 32
	base := encodeJPEG(t, quadrantImage(w, h))
	for _, orientation := range []int{1, 6} {
		data := withSegments(base, exifSegment(orientation))
		src := filepath.Join(t.TempDir(), "photo.jpg")
		if err := os.WriteFile(src, data, 0o600); err != nil { // #nosec G703 -- src is under this test's t.TempDir()
			t.Fatal(err)
		}
		before := sha256.Sum256(data)
		// The upright image the source displays as.
		uw, uh := w, h
		if orientation >= 5 {
			uw, uh = h, w
		}
		for _, degrees := range []int{0, 90, 180, 270} {
			out, err := New().ScaleArtworkRotated(context.Background(), src, 320, false, degrees)
			if err != nil {
				t.Fatalf("orientation %d, rotation %d: %v", orientation, degrees, err)
			}
			img, err := jpeg.Decode(bytes.NewReader(out))
			if err != nil {
				t.Fatalf("orientation %d, rotation %d: derivative is not a JPEG: %v", orientation, degrees, err)
			}
			dw, dh := uw, uh
			if degrees == 90 || degrees == 270 {
				dw, dh = uh, uw
			}
			if b := img.Bounds(); b.Dx() != dw || b.Dy() != dh {
				t.Fatalf("orientation %d, rotation %d: derivative = %dx%d, want %dx%d", orientation, degrees, b.Dx(), b.Dy(), dw, dh)
			}
			for _, p := range [][2]int{{dw / 4, dh / 4}, {3 * dw / 4, dh / 4}, {dw / 4, 3 * dh / 4}, {3 * dw / 4, 3 * dh / 4}} {
				// Map the derivative pixel back to the upright image, then to the source.
				x, y := p[0], p[1]
				switch degrees {
				case 90:
					x, y = y, uh-1-x
				case 180:
					x, y = uw-1-x, uh-1-y
				case 270:
					x, y = uw-1-y, x
				}
				want := displayedQuadrant(orientation, x, y, w, h)
				if c := img.At(p[0], p[1]); !near(c, want, 40) {
					t.Fatalf("orientation %d, rotation %d: pixel %v = %v, want %v", orientation, degrees, p, rgbOf(c), want)
				}
			}
		}
		after, err := os.ReadFile(src) // #nosec G304 -- src is under this test's t.TempDir()
		if err != nil {
			t.Fatal(err)
		}
		if sha256.Sum256(after) != before {
			t.Fatalf("orientation %d: rotated derivation changed the source bytes", orientation)
		}
	}
}

func TestRotationFilterOnlyQuarterTurns(t *testing.T) {
	for degrees, want := range map[int]string{0: "", 45: "", 90: "transpose=clock", 180: "hflip,vflip", 270: "transpose=cclock", 360: ""} {
		if got := rotationFilter(degrees); got != want {
			t.Fatalf("rotationFilter(%d) = %q, want %q", degrees, got, want)
		}
	}
}
