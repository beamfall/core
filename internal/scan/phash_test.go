package scan

import (
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"math/bits"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// gradientImage brightens left to right: every dHash difference bit fires.
func gradientImage() image.Image {
	img := image.NewGray(image.Rect(0, 0, 90, 80))
	for y := 0; y < 80; y++ {
		for x := 0; x < 90; x++ {
			img.SetGray(x, y, color.Gray{Y: uint8(x * 255 / 89)})
		}
	}
	return img
}

func TestDHash64Gradient(t *testing.T) {
	if got := dHash64(gradientImage()); got != ^uint64(0) {
		t.Fatalf("dHash64(gradient) = %016x, want ffffffffffffffff", got)
	}
}

func TestDHash64Flat(t *testing.T) {
	if got := dHash64(image.NewGray(image.Rect(0, 0, 90, 80))); got != 0 {
		t.Fatalf("dHash64(flat) = %016x, want 0", got)
	}
}

// jpegGrabber stands in for FFmpeg: it encodes a fixed image to dst.
type jpegGrabber struct {
	img       image.Image
	atSeconds float64
	err       error
}

func (g *jpegGrabber) FrameGrab(_ context.Context, _ string, atSeconds float64, _ int, dst string) error {
	if g.err != nil {
		return g.err
	}
	g.atSeconds = atSeconds
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer f.Close()
	return jpeg.Encode(f, g.img, nil)
}

func TestPHashSamplesMidFile(t *testing.T) {
	grabber := &jpegGrabber{img: gradientImage()}
	got, err := PHash(context.Background(), grabber, "/media/clip.mkv", 120)
	if err != nil {
		t.Fatalf("PHash returned error: %v", err)
	}
	if got != "ffffffffffffffff" {
		t.Fatalf("PHash = %q, want ffffffffffffffff", got)
	}
	if grabber.atSeconds != 60 {
		t.Fatalf("grab timestamp = %v, want mid-file 60", grabber.atSeconds)
	}
}

func TestPHashGrabFailure(t *testing.T) {
	grabber := &jpegGrabber{err: errors.New("ffmpeg is not available")}
	if _, err := PHash(context.Background(), grabber, "/media/clip.mkv", 120); err == nil {
		t.Fatal("PHash with failing grabber returned nil error")
	}
}

// photoImage draws a smooth synthetic photograph: overlapping soft blobs
// whose layout depends on seed, so two seeds are two different pictures.
func photoImage(width, height int, seed float64) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			u, v := float64(x)/float64(width), float64(y)/float64(height)
			lum := 0.5 + 0.25*math.Sin(6.1*u*seed+2.3*v) + 0.25*math.Cos(4.7*v*seed-3.1*u*u)
			r := uint8(math.Max(0, math.Min(255, 255*lum)))
			g := uint8(math.Max(0, math.Min(255, 255*(1-lum*0.6))))
			img.SetRGBA(x, y, color.RGBA{R: r, G: g, B: uint8(255 * u), A: 255})
		}
	}
	return img
}

// boxDownscale shrinks src by an integer factor, averaging each block.
func boxDownscale(src *image.RGBA, factor int) *image.RGBA {
	b := src.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx()/factor, b.Dy()/factor))
	for y := 0; y < dst.Bounds().Dy(); y++ {
		for x := 0; x < dst.Bounds().Dx(); x++ {
			var r, g, bl uint32
			for dy := 0; dy < factor; dy++ {
				for dx := 0; dx < factor; dx++ {
					c := src.RGBAAt(x*factor+dx, y*factor+dy)
					r, g, bl = r+uint32(c.R), g+uint32(c.G), bl+uint32(c.B)
				}
			}
			n := uint32(factor * factor)                                                              // #nosec G115 -- small positive test factor.
			dst.SetRGBA(x, y, color.RGBA{R: uint8(r / n), G: uint8(g / n), B: uint8(bl / n), A: 255}) // #nosec G115 -- a mean of uint8 values fits uint8.
		}
	}
	return dst
}

func writeImageFile(t *testing.T, path string, img image.Image, quality int) {
	t.Helper()
	f, err := os.Create(path) // #nosec G304 -- path is under this test's t.TempDir().
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if quality == 0 {
		err = png.Encode(f, img)
	} else {
		err = jpeg.Encode(f, img, &jpeg.Options{Quality: quality})
	}
	if err != nil {
		t.Fatal(err)
	}
}

func mustImagePHash(t *testing.T, path string) uint64 {
	t.Helper()
	hex, err := ImagePHash(context.Background(), path)
	if err != nil {
		t.Fatalf("ImagePHash(%s): %v", path, err)
	}
	value, err := strconv.ParseUint(hex, 16, 64)
	if err != nil || len(hex) != 16 {
		t.Fatalf("ImagePHash(%s) = %q, want 16 hex digits", path, hex)
	}
	return value
}

// TestImagePHashNearDuplicatesAndDistinct: a JPEG, its 80 % re-encode, a
// half-size copy and a lossless PNG of the same picture hash within a few
// bits of each other; a different picture does not; hashing is repeatable.
func TestImagePHashNearDuplicatesAndDistinct(t *testing.T) {
	dir := t.TempDir()
	original := photoImage(1600, 1200, 1.0)
	paths := map[string]string{
		"original": filepath.Join(dir, "original.jpg"),
		"reencode": filepath.Join(dir, "reencode-80.jpg"),
		"resized":  filepath.Join(dir, "resized.jpg"),
		"png":      filepath.Join(dir, "lossless.png"),
		"distinct": filepath.Join(dir, "distinct.jpg"),
	}
	writeImageFile(t, paths["original"], original, 95)
	writeImageFile(t, paths["reencode"], original, 80)
	writeImageFile(t, paths["resized"], boxDownscale(original, 4), 85)
	writeImageFile(t, paths["png"], original, 0)
	writeImageFile(t, paths["distinct"], photoImage(1600, 1200, 2.7), 95)

	base := mustImagePHash(t, paths["original"])
	if again := mustImagePHash(t, paths["original"]); again != base {
		t.Fatalf("ImagePHash not deterministic: %016x then %016x", base, again)
	}
	for _, name := range []string{"reencode", "resized", "png"} {
		if d := bits.OnesCount64(base ^ mustImagePHash(t, paths[name])); d > 4 {
			t.Errorf("%s is %d bits from the original, want <= 4", name, d)
		}
	}
	if d := bits.OnesCount64(base ^ mustImagePHash(t, paths["distinct"])); d <= 10 {
		t.Errorf("a different picture is only %d bits away, want > 10", d)
	}
}

// TestImagePHashRejectsUndecodable: bytes the standard library cannot decode
// return an error so the scan leaves phash empty.
func TestImagePHashRejectsUndecodable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fake.jpg")
	if err := os.WriteFile(path, []byte("\xff\xd8\xff\xe0 not really a jpeg"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := ImagePHash(context.Background(), path); err == nil {
		t.Fatalf("ImagePHash(fake) = %q, want an error", got)
	}
}

// TestDHash64LargeFrameSampled: a frame far past the per-cell sample cap
// still hashes a horizontal gradient to all ones.
func TestDHash64LargeFrameSampled(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 4032, 3024))
	for y := 0; y < 3024; y++ {
		for x := 0; x < 4032; x++ {
			img.SetGray(x, y, color.Gray{Y: uint8(x * 255 / 4031)})
		}
	}
	if got := dHash64(img); got != ^uint64(0) {
		t.Fatalf("dHash64(large gradient) = %016x, want ffffffffffffffff", got)
	}
}

// withEXIFOrientation inserts an APP1 Exif segment holding only an
// orientation tag right after the JPEG's SOI marker.
func withEXIFOrientation(t *testing.T, path string, orientation byte) {
	t.Helper()
	data, err := os.ReadFile(path) // #nosec G304 -- path is under this test's t.TempDir().
	if err != nil {
		t.Fatal(err)
	}
	tiff := []byte{'I', 'I', 42, 0, 8, 0, 0, 0, // little-endian header, IFD0 at 8
		1, 0, // one entry
		0x12, 0x01, 3, 0, 1, 0, 0, 0, orientation, 0, 0, 0, // Orientation, SHORT, 1
		0, 0, 0, 0} // no next IFD
	payload := append([]byte("Exif\x00\x00"), tiff...)
	length := len(payload) + 2
	segment := append([]byte{0xFF, 0xE1, byte(length >> 8), byte(length)}, payload...) // #nosec G115 -- a short test segment fits two bytes.
	out := append(append(append([]byte{}, data[:2]...), segment...), data[2:]...)
	if err := os.WriteFile(path, out, 0o600); err != nil { // #nosec G703 -- path is under this test's t.TempDir().
		t.Fatal(err)
	}
}

// TestImagePHashAppliesEXIFOrientation: a photo stored sideways with
// orientation 6 (display rotated 90° clockwise) hashes like the upright
// photo, and the same sideways pixels without the tag do not (CORE-0308).
func TestImagePHashAppliesEXIFOrientation(t *testing.T) {
	dir := t.TempDir()
	upright := photoImage(1200, 900, 1.0)
	b := upright.Bounds()
	// Store the picture rotated 90° counter-clockwise; orientation 6 turns it back.
	sideways := image.NewRGBA(image.Rect(0, 0, b.Dy(), b.Dx()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			sideways.SetRGBA(y, b.Dx()-1-x, upright.RGBAAt(x, y))
		}
	}
	uprightPath := filepath.Join(dir, "upright.jpg")
	taggedPath := filepath.Join(dir, "tagged.jpg")
	untaggedPath := filepath.Join(dir, "untagged.jpg")
	writeImageFile(t, uprightPath, upright, 95)
	writeImageFile(t, taggedPath, sideways, 95)
	writeImageFile(t, untaggedPath, sideways, 95)
	withEXIFOrientation(t, taggedPath, 6)

	base := mustImagePHash(t, uprightPath)
	if d := bits.OnesCount64(base ^ mustImagePHash(t, taggedPath)); d > 4 {
		t.Errorf("the orientation-6 copy is %d bits from the upright photo, want <= 4", d)
	}
	if d := bits.OnesCount64(base ^ mustImagePHash(t, untaggedPath)); d <= 10 {
		t.Errorf("the untagged sideways copy is only %d bits away, want > 10", d)
	}
}

type blockingGrabber struct{}

func (blockingGrabber) FrameGrab(ctx context.Context, _ string, _ float64, _ int, _ string) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestPHashHonorsProbeTimeout(t *testing.T) {
	prev := probeTimeout
	probeTimeout = 20 * time.Millisecond
	t.Cleanup(func() { probeTimeout = prev })

	_, err := PHash(context.Background(), blockingGrabber{}, "movie.mkv", 120)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("PHash err = %v, want context.DeadlineExceeded", err)
	}
}
