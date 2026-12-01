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

// CORE-2991: a user's clockwise rotation composes with the EXIF orientation,
// and the source file's bytes are never rewritten.
func TestScaleArtworkRotatedComposesWithEXIFAndKeepsSource(t *testing.T) {
	requireFFmpeg(t)
	const w, h = 64, 32
	base := encodeJPEG(t, quadrantImage(w, h))
	cases := []struct {
		exif, rotation, displayed int
	}{
		{1, 90, 6}, {1, 180, 3}, {1, 270, 8}, {6, 90, 3}, {6, 270, 1}, {3, 0, 3},
	}
	for _, tc := range cases {
		src := filepath.Join(t.TempDir(), "photo.jpg")
		data := withSegments(base, exifSegment(tc.exif))
		if err := os.WriteFile(src, data, 0o600); err != nil { // #nosec G703 -- under t.TempDir()
			t.Fatal(err)
		}
		before := sha256.Sum256(data)
		out, err := New().ScaleArtworkRotated(context.Background(), src, 320, false, tc.rotation)
		if err != nil {
			t.Fatalf("exif %d rotation %d: %v", tc.exif, tc.rotation, err)
		}
		img, err := jpeg.Decode(bytes.NewReader(out))
		if err != nil {
			t.Fatalf("exif %d rotation %d: not a JPEG: %v", tc.exif, tc.rotation, err)
		}
		dw, dh := w, h
		if tc.displayed >= 5 {
			dw, dh = h, w
		}
		if b := img.Bounds(); b.Dx() != dw || b.Dy() != dh {
			t.Fatalf("exif %d rotation %d: %dx%d, want %dx%d", tc.exif, tc.rotation, b.Dx(), b.Dy(), dw, dh)
		}
		for _, p := range [][2]int{{dw / 4, dh / 4}, {3 * dw / 4, dh / 4}, {dw / 4, 3 * dh / 4}, {3 * dw / 4, 3 * dh / 4}} {
			want := displayedQuadrant(tc.displayed, p[0], p[1], w, h)
			if c := img.At(p[0], p[1]); !near(c, want, 40) {
				t.Fatalf("exif %d rotation %d: pixel %v = %v, want %v", tc.exif, tc.rotation, p, rgbOf(c), want)
			}
		}
		after, err := os.ReadFile(src) // #nosec G304 -- under t.TempDir()
		if err != nil || sha256.Sum256(after) != before {
			t.Fatalf("exif %d rotation %d: source bytes changed (%v)", tc.exif, tc.rotation, err)
		}
	}
}

func TestScaleArtworkRotatedRejectsAnInvalidAngle(t *testing.T) {
	src := filepath.Join(t.TempDir(), "photo.jpg")
	if _, err := New().ScaleArtworkRotated(context.Background(), src, 320, false, 45); err == nil {
		t.Fatal("45 degree rotation accepted")
	}
}
