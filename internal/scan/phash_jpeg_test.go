package scan

import (
	"bytes"
	"context"
	"fmt"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
)

// fullDecodeDHash is the hash before sampled decoding: image/jpeg decodes
// every pixel, then dHash64 reads the oriented image.
func fullDecodeDHash(data []byte, orientation int) (uint64, error) {
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return 0, err
	}
	return dHash64(orientedImage(img, orientation)), nil
}

func jpegFixtures(t *testing.T) map[string][]byte {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join("jpeglattice", "testdata", "*.jpg"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no JPEG fixtures: %v", err)
	}
	out := map[string][]byte{}
	for _, p := range paths {
		data, err := os.ReadFile(p) // #nosec G304 -- committed test fixture.
		if err != nil {
			t.Fatal(err)
		}
		out[filepath.Base(p)] = data
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, photoImage(1200, 900, 1.0), &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	out["stdlib-1200x900"] = buf.Bytes()
	return out
}

// TestJPEGDHashMatchesFullDecode: under every EXIF orientation, the sampled
// decode hashes exactly as a full image/jpeg decode does, including the
// layouts it leaves to image/jpeg and a truncated file's error.
func TestJPEGDHashMatchesFullDecode(t *testing.T) {
	for name, data := range jpegFixtures(t) {
		inputs := map[string][]byte{name: data, name + "/truncated": data[:len(data)*2/3]}
		for label, in := range inputs {
			for orientation := 0; orientation <= 8; orientation++ {
				want, wantErr := fullDecodeDHash(in, orientation)
				got, err := jpegDHash(in, orientation)
				if fmt.Sprint(err) != fmt.Sprint(wantErr) || got != want {
					t.Errorf("%s orientation %d: got %016x (%v), want %016x (%v)", label, orientation, got, err, want, wantErr)
				}
			}
		}
	}
}

// TestImagePHashSampledJPEGMatchesFullDecode drives the file path: a tagged
// restart-interval JPEG hashes as its full decode under that orientation.
func TestImagePHashSampledJPEGMatchesFullDecode(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("jpeglattice", "testdata", "420-rst1.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "tagged.jpg")
	if err := os.WriteFile(path, data, 0o600); err != nil { //nolint:gosec // path is under this test's t.TempDir()
		t.Fatal(err)
	}
	withEXIFOrientation(t, path, 6)
	tagged, err := os.ReadFile(path) // #nosec G304 -- path is under this test's t.TempDir().
	if err != nil {
		t.Fatal(err)
	}
	want, err := fullDecodeDHash(tagged, 6)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ImagePHash(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if got != fmt.Sprintf("%016x", want) {
		t.Errorf("ImagePHash = %s, want %016x", got, want)
	}
}
