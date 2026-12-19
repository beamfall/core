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
// JPEG large enough for the sampled decode hashes as its full decode under
// that orientation.
func TestImagePHashSampledJPEGMatchesFullDecode(t *testing.T) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, photoImage(1200, 900, 1.0), &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	if !sampleJPEG(1200, 900, int64(len(data))+64) {
		t.Fatal("test image would not take the sampled decode")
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

// TestSampleJPEGRouting: small images, where dHash64 reads most pixels, and
// files far larger than their pixels (appended video) take the streaming
// decode; ordinary photos take the sampled decode.
func TestSampleJPEGRouting(t *testing.T) {
	for _, tc := range []struct {
		name          string
		width, height int
		size          int64
		want          bool
	}{
		{"thumbnail", 160, 120, 10 << 10, false},
		{"narrow panorama", 8000, 500, 4 << 20, false},
		{"photo", 4032, 3024, 4 << 20, true},
		{"motion photo", 4032, 3024, 60 << 20, false},
		{"over the buffer cap", 8192, 8192, 300 << 20, false},
	} {
		if got := sampleJPEG(tc.width, tc.height, tc.size); got != tc.want {
			t.Errorf("%s: sampleJPEG = %v, want %v", tc.name, got, tc.want)
		}
	}
}
