package scan

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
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

// damagedJPEGs corrupts a restart-interval JPEG deterministically: flipped
// bits in the scan, and restart markers deleted, renumbered, preceded by fill
// bytes or by junk. Each copy must hash, or fail, as image/jpeg does.
func damagedJPEGs(t *testing.T, name string, data []byte) map[string][]byte {
	t.Helper()
	sos := bytes.Index(data, []byte{0xFF, 0xDA})
	var rst []int
	for i := max(sos, 0); i+1 < len(data); i++ {
		if data[i] == 0xFF && data[i+1] >= 0xD0 && data[i+1] <= 0xD7 {
			rst = append(rst, i)
		}
	}
	if sos < 0 || len(rst) < 3 {
		t.Fatalf("%s: want a scan with restart markers", name)
	}
	out := map[string][]byte{}
	rng := rand.New(rand.NewSource(11)) //nolint:gosec // deterministic test corruption
	for k := range 6 {
		b := bytes.Clone(data)
		b[sos+20+rng.Intn(len(data)-sos-22)] ^= 1 << rng.Intn(8)
		out[fmt.Sprintf("%s/bitflip-%d", name, k)] = b
	}
	for k, at := range []int{rst[0], rst[len(rst)/2], rst[len(rst)-1]} {
		out[fmt.Sprintf("%s/rst-deleted-%d", name, k)] = append(bytes.Clone(data[:at]), data[at+2:]...)
		b := bytes.Clone(data)
		b[at+1] = 0xD0 + (b[at+1]-0xD0+3)%8
		out[fmt.Sprintf("%s/rst-renumbered-%d", name, k)] = b
		out[fmt.Sprintf("%s/rst-fill-%d", name, k)] = append(append(bytes.Clone(data[:at]), 0xFF, 0xFF, 0xFF), data[at:]...)
		out[fmt.Sprintf("%s/rst-junk-%d", name, k)] = append(append(bytes.Clone(data[:at]), 0x12, 0x34), data[at:]...)
	}
	return out
}

// TestJPEGDHashDamagedMatchesFullDecode: damaged copies of restart-interval
// fixtures, including the photo-sized one that takes the parallel sampled
// decode, hash or fail exactly as a full image/jpeg decode does under every
// EXIF orientation.
func TestJPEGDHashDamagedMatchesFullDecode(t *testing.T) {
	fixtures := jpegFixtures(t)
	for _, name := range []string{"420-large-rst7.jpg", "420-rst1.jpg", "411-rst3b.jpg"} {
		for label, in := range damagedJPEGs(t, name, fixtures[name]) {
			// One full decode serves every orientation's expected hash.
			full, wantErr := jpeg.Decode(bytes.NewReader(in))
			for orientation := 0; orientation <= 8; orientation++ {
				var want uint64
				if wantErr == nil {
					want = dHash64(orientedImage(full, orientation))
				}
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
	if err := jpeg.Encode(&buf, photoImage(1600, 1200, 1.0), &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	if !sampleJPEG(image.Config{ColorModel: color.YCbCrModel, Width: 1600, Height: 1200}) {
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

	// A file that ends before its end marker fails with image/jpeg's error.
	truncated := tagged[:len(tagged)*2/3]
	_, wantErr := jpeg.Decode(bytes.NewReader(truncated))
	if wantErr == nil {
		t.Fatal("image/jpeg decoded the truncated file")
	}
	truncPath := filepath.Join(t.TempDir(), "truncated.jpg")
	if err := os.WriteFile(truncPath, truncated, 0o600); err != nil { //nolint:gosec // path is under this test's t.TempDir()
		t.Fatal(err)
	}
	if _, err := ImagePHash(context.Background(), truncPath); err == nil || !strings.Contains(err.Error(), wantErr.Error()) {
		t.Errorf("truncated ImagePHash error = %v, want image/jpeg's %v", err, wantErr)
	}
}

// TestImagePHashLargeRestartFixture drives the production path for a photo
// encoded with restart intervals: ImagePHash buffers it, the lattice skips
// most blocks and the scan splits across workers, and the hash still equals
// the full decode's under each EXIF orientation.
func TestImagePHashLargeRestartFixture(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("jpeglattice", "testdata", "420-large-rst7.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	config, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if !sampleJPEG(config) {
		t.Fatalf("%dx%d fixture would not take the sampled decode", config.Width, config.Height)
	}
	for _, orientation := range []byte{1, 3, 6, 8} {
		path := filepath.Join(t.TempDir(), "large.jpg")
		if err := os.WriteFile(path, data, 0o600); err != nil { //nolint:gosec // path is under this test's t.TempDir()
			t.Fatal(err)
		}
		withEXIFOrientation(t, path, orientation)
		tagged, err := os.ReadFile(path) // #nosec G304 -- path is under this test's t.TempDir().
		if err != nil {
			t.Fatal(err)
		}
		want, err := fullDecodeDHash(tagged, int(orientation))
		if err != nil {
			t.Fatal(err)
		}
		got, err := ImagePHash(context.Background(), path)
		if err != nil {
			t.Fatal(err)
		}
		if got != fmt.Sprintf("%016x", want) {
			t.Errorf("orientation %d: ImagePHash = %s, want %016x", orientation, got, want)
		}
	}
}

// TestSampleJPEGRouting: small images, where dHash64 reads most pixels, and
// color models the sampled decoder refuses take the streaming decode;
// ordinary photos take the sampled decode.
func TestSampleJPEGRouting(t *testing.T) {
	for _, tc := range []struct {
		name          string
		model         color.Model
		width, height int
		want          bool
	}{
		{"thumbnail", color.YCbCrModel, 160, 120, false},
		{"narrow panorama", color.YCbCrModel, 8000, 500, false},
		{"small photo", color.YCbCrModel, 1024, 768, false},
		{"photo", color.YCbCrModel, 4032, 3024, true},
		{"gray photo", color.GrayModel, 4032, 3024, true},
		{"RGB photo", color.RGBAModel, 4032, 3024, false},
		{"CMYK photo", color.CMYKModel, 4032, 3024, false},
	} {
		if got := sampleJPEG(image.Config{ColorModel: tc.model, Width: tc.width, Height: tc.height}); got != tc.want {
			t.Errorf("%s: sampleJPEG = %v, want %v", tc.name, got, tc.want)
		}
	}
	if got := jpegPayloadLimit(8192, 8192); got != 193<<20 {
		t.Errorf("jpegPayloadLimit at the pixel bound = %d, want 193 MiB", got)
	}
}

// TestReadJPEGPayloadUnknownLayoutReadsToEOF: a layout the marker walk does
// not recognise is kept whole up to the limit, and refused past it.
func TestReadJPEGPayloadUnknownLayoutReadsToEOF(t *testing.T) {
	data := append([]byte{0xFF, 0xD8, 0x12}, bytes.Repeat([]byte{0xAB}, 5000)...)
	for _, limit := range []int64{int64(len(data)), int64(len(data)) + 1} {
		if got, err := readJPEGPayload(bytes.NewReader(data), limit); err != nil || !bytes.Equal(got, data) || cap(got) != len(data) {
			t.Errorf("limit %d: read %d bytes (%v), want all %d", limit, len(got), err, len(data))
		}
	}
	if _, err := readJPEGPayload(bytes.NewReader(data), int64(len(data))-1); !errors.Is(err, errJPEGPayloadTooLarge) {
		t.Errorf("under-sized limit returned %v, want errJPEGPayloadTooLarge", err)
	}
}

// TestReadJPEGPayloadStopsAtEndMarker: the buffered read keeps every byte
// image/jpeg reads and drops an appended trailer, including after an EXIF
// thumbnail whose own end marker must not end the read.
func TestReadJPEGPayloadStopsAtEndMarker(t *testing.T) {
	trailer := bytes.Repeat([]byte("ftypmp42 video "), 4096)
	var thumb bytes.Buffer
	if err := jpeg.Encode(&thumb, photoImage(32, 24, 1.0), nil); err != nil {
		t.Fatal(err)
	}
	app1 := append([]byte("Exif\x00\x00"), thumb.Bytes()...)
	exif := append([]byte{0xFF, 0xE1, byte((len(app1) + 2) >> 8), byte(len(app1) + 2)}, app1...) // #nosec G115 -- a short test segment fits two bytes.
	for name, data := range jpegFixtures(t) {
		withThumb := append(append(append([]byte{}, data[:2]...), exif...), data[2:]...)
		for label, payload := range map[string][]byte{name: data, name + "/thumbnail": withThumb} {
			got, err := readJPEGPayload(bytes.NewReader(append(append([]byte{}, payload...), trailer...)), 1<<30)
			if err != nil {
				t.Fatalf("%s: %v", label, err)
			}
			if !bytes.Equal(got, payload) {
				t.Errorf("%s: read %d bytes, want the %d-byte JPEG", label, len(got), len(payload))
			}
		}
		truncated := data[:len(data)*2/3]
		// A file that ends before its end marker streams, so image/jpeg
		// reports its error without the file being buffered first.
		if _, err := readJPEGPayload(bytes.NewReader(truncated), 1<<30); !errors.Is(err, errJPEGNoEnd) {
			t.Errorf("%s/truncated: returned %v, want errJPEGNoEnd", name, err)
		}
		if _, err := readJPEGPayload(bytes.NewReader(data), int64(len(data)-1)); !errors.Is(err, errJPEGPayloadTooLarge) {
			t.Errorf("%s: under-sized limit returned %v, want errJPEGPayloadTooLarge", name, err)
		}
		// The buffer is allocated once at the payload's size, so its capacity,
		// not just its length, stays within the limit, even with a trailer.
		for _, limit := range []int64{int64(len(data)), int64(len(data)) + 1, 3 * int64(len(data)) / 2} {
			got, err := readJPEGPayload(bytes.NewReader(append(append([]byte{}, data...), trailer...)), limit)
			if err != nil || !bytes.Equal(got, data) || cap(got) != len(data) {
				t.Errorf("%s limit %d: read %d bytes, cap %d (%v), want the JPEG within the limit", name, limit, len(got), cap(got), err)
			}
		}
	}
}

func TestImagePHashRejectsSymlink(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "outside.jpg")
	if err := os.WriteFile(outside, []byte("not-even-read"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link.jpg")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if _, err := ImagePHash(context.Background(), link); err == nil {
		t.Fatal("ImagePHash on a symlink returned nil error, want rejection")
	}
}
