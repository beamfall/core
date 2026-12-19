package jpeglattice

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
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

// The fixtures in testdata are 157×101 libjpeg-turbo encodes of a synthetic
// pattern (testdata/generate.py): every standard subsampling with restart
// intervals per MCU row and every 3 MCUs, plus no restarts, progressive
// (with restarts too, which image/jpeg rejects), gray, and the layouts whose
// sampling is left to image/jpeg (flexible subsampling, RGB, CMYK).

// handledFixtures are the fixtures the package must decode itself.
var handledFixtures = []string{
	"410-rst1.jpg", "410-rst3b.jpg", "411-rst1.jpg", "411-rst3b.jpg", "420-large-rst7.jpg", "420-norst.jpg",
	"420-progressive.jpg", "420-rst1.jpg", "420-rst3b.jpg", "422-rst1.jpg", "422-rst3b.jpg",
	"440-rst1.jpg", "440-rst3b.jpg", "444-progressive-rst1.jpg", "444-rst1.jpg", "444-rst3b.jpg",
	"gray-progressive-rst1.jpg", "gray-rst1.jpg",
}

// parallelFixtures are the handled fixtures whose scan is sequential,
// interleaved and has restart intervals, so a multi-worker decode splits it.
var parallelFixtures = []string{
	"410-rst1.jpg", "410-rst3b.jpg", "411-rst1.jpg", "411-rst3b.jpg", "420-large-rst7.jpg", "420-rst1.jpg",
	"420-rst3b.jpg", "422-rst1.jpg", "422-rst3b.jpg", "440-rst1.jpg", "440-rst3b.jpg",
	"444-rst1.jpg", "444-rst3b.jpg",
}

// fullOnlyFixtures decode in full but leave sampling to image/jpeg.
var fullOnlyFixtures = []string{"flex-rst1.jpg"}

// refusedFixtures leave every decode to image/jpeg.
var refusedFixtures = []string{"cmyk.jpg", "rgb-rst1.jpg"}

// rejectedFixtures are invalid to image/jpeg, so the package must fail too.
var rejectedFixtures = []string{"420-progressive-rst1.jpg"}

type input struct {
	name string
	data []byte
}

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name)) //nolint:gosec // committed fixture names
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestFixturesMatchManifest checks the committed JPEG fixtures against
// testdata/SHA256SUMS, so a missing, extra or regenerated fixture is caught.
// Run generate.py and rewrite the manifest (shasum -a 256 *.jpg) together.
func TestFixturesMatchManifest(t *testing.T) {
	manifest := string(readFixture(t, "SHA256SUMS"))
	listed := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(manifest), "\n") {
		sum, name, ok := strings.Cut(line, "  ")
		if !ok {
			t.Fatalf("SHA256SUMS: malformed line %q", line)
		}
		listed[name] = true
		got := sha256.Sum256(readFixture(t, name))
		if hex.EncodeToString(got[:]) != sum {
			t.Errorf("%s: sha256 %x, manifest says %s", name, got, sum)
		}
	}
	paths, err := filepath.Glob(filepath.Join("testdata", "*.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range paths {
		if !listed[filepath.Base(p)] {
			t.Errorf("%s is not in SHA256SUMS", filepath.Base(p))
		}
	}
	if len(listed) != len(paths) {
		t.Errorf("SHA256SUMS lists %d fixtures, testdata has %d", len(listed), len(paths))
	}
}

func fixtures(t *testing.T) []input {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join("testdata", "*.jpg"))
	want := len(handledFixtures) + len(fullOnlyFixtures) + len(refusedFixtures) + len(rejectedFixtures)
	if err != nil || len(paths) != want {
		t.Fatalf("testdata has %d JPEGs (%v), want %d", len(paths), err, want)
	}
	var out []input
	for _, p := range paths {
		out = append(out, input{filepath.Base(p), readFixture(t, filepath.Base(p))})
	}
	return out
}

// encoded returns image/jpeg encodes (4:2:0 colour and gray, no restart
// intervals) at sizes around MCU boundaries.
func encoded(t *testing.T) []input {
	t.Helper()
	var out []input
	for _, size := range []image.Point{{1, 1}, {7, 9}, {16, 16}, {17, 33}, {64, 8}, {157, 101}} {
		rgba := image.NewRGBA(image.Rect(0, 0, size.X, size.Y))
		gray := image.NewGray(rgba.Rect)
		for y := 0; y < size.Y; y++ {
			for x := 0; x < size.X; x++ {
				c := color.RGBA{uint8(x * 37), uint8(y * 23), uint8((x ^ y) * 11), 255} //nolint:gosec // the pattern wraps on purpose
				rgba.SetRGBA(x, y, c)
				gray.SetGray(x, y, color.Gray{c.G ^ c.R})
			}
		}
		for kind, img := range map[string]image.Image{"rgb": rgba, "gray": gray} {
			var buf bytes.Buffer
			if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
				t.Fatal(err)
			}
			out = append(out, input{fmt.Sprintf("stdlib-%s-%dx%d", kind, size.X, size.Y), buf.Bytes()})
		}
	}
	return out
}

// damaged returns deterministic corruptions of the restart-interval fixtures:
// truncations, bit flips, and RST markers deleted, renumbered, padded with
// fill bytes or preceded by junk, at the first, middle and last marker.
func damaged(t *testing.T) []input {
	t.Helper()
	rng := rand.New(rand.NewSource(7)) //nolint:gosec // deterministic test corruption
	var out []input
	for _, name := range parallelFixtures {
		data := readFixture(t, name)
		sos := bytes.Index(data, []byte{0xff, 0xda})
		if sos < 0 {
			t.Fatalf("%s: want a start-of-scan marker", name)
		}
		var rst []int
		for i := sos; i+1 < len(data); i++ {
			if data[i] == 0xff && data[i+1] >= 0xd0 && data[i+1] <= 0xd7 {
				rst = append(rst, i)
			}
		}
		if len(rst) < 3 {
			t.Fatalf("%s: want a scan with restart markers", name)
		}
		add := func(kind string, b []byte) {
			out = append(out, input{fmt.Sprintf("%s/%s-%d", name, kind, len(out)), b})
		}
		for k := 0; k < 4; k++ {
			add("truncated", bytes.Clone(data[:sos+20+rng.Intn(len(data)-sos-20)]))
			b := bytes.Clone(data)
			b[sos+20+rng.Intn(len(data)-sos-22)] ^= 1 << rng.Intn(8)
			add("bitflip", b)
		}
		for _, at := range []int{rst[0], rst[len(rst)/2], rst[len(rst)-1]} {
			add("rst-deleted", append(bytes.Clone(data[:at]), data[at+2:]...))
			b := bytes.Clone(data)
			b[at+1] = 0xd0 + (b[at+1]-0xd0+3)%8
			add("rst-renumbered", b)
			add("rst-fill", append(append(bytes.Clone(data[:at]), 0xff, 0xff, 0xff), data[at:]...))
			add("rst-junk", append(append(bytes.Clone(data[:at]), 0x12, 0x34), data[at:]...))
		}
	}
	return out
}

func allInputs(t *testing.T) []input {
	return append(append(fixtures(t), encoded(t)...), damaged(t)...)
}

// TestDecodeMatchesStdlib decodes every pixel serially and with four workers.
// A decode the package accepts must equal image/jpeg's exactly, and it must
// never accept what image/jpeg rejects; when it declines, image/jpeg decides.
func TestDecodeMatchesStdlib(t *testing.T) {
	for _, in := range allInputs(t) {
		want, wantErr := jpeg.Decode(bytes.NewReader(in.data))
		for _, workers := range []int{1, 4} {
			got, err := decodeWith(in.data, nil, workers)
			switch {
			case err != nil && wantErr == nil && !errors.Is(err, errNotHandled):
				t.Errorf("%s workers=%d: failed where image/jpeg decodes: %v", in.name, workers, err)
			case err == nil && wantErr != nil:
				t.Errorf("%s workers=%d: decoded where image/jpeg fails: %v", in.name, workers, wantErr)
			case err == nil && !sameImage(want, got):
				t.Errorf("%s workers=%d: pixels differ from image/jpeg", in.name, workers)
			}
		}
	}
}

// TestFixtureCoverage pins which fixtures the package decodes itself, which
// it leaves to image/jpeg, and which take the parallel restart-interval path,
// so a regression cannot quietly turn the fast path off.
func TestFixtureCoverage(t *testing.T) {
	corner := func(_, _ int, visit func(x, y int)) { visit(0, 0) }
	for _, name := range handledFixtures {
		for _, sample := range []SampleFunc{nil, corner} {
			if _, err := decodeWith(readFixture(t, name), sample, 4); err != nil {
				t.Errorf("%s (sampled %v): want handled, got %v", name, sample != nil, err)
			}
		}
	}
	for _, name := range fullOnlyFixtures {
		if _, err := decodeWith(readFixture(t, name), nil, 4); err != nil {
			t.Errorf("%s: want a full decode, got %v", name, err)
		}
	}
	for _, name := range append(append([]string{}, fullOnlyFixtures...), refusedFixtures...) {
		if _, err := decodeWith(readFixture(t, name), corner, 4); !errors.Is(err, errNotHandled) {
			t.Errorf("%s: want errNotHandled when sampled, got %v", name, err)
		}
	}
	for _, name := range rejectedFixtures {
		if _, err := decodeWith(readFixture(t, name), nil, 4); err == nil {
			t.Errorf("%s: decoded a file image/jpeg rejects", name)
		}
	}
	for _, name := range handledFixtures {
		want := false
		for _, p := range parallelFixtures {
			want = want || p == name
		}
		if got := decodedInParallel(readFixture(t, name)); got != want {
			t.Errorf("%s: parallel decode = %v, want %v", name, got, want)
		}
	}
}

// TestDecodeSampledMatchesStdlib checks a sparse sample: every declared pixel
// equals image/jpeg's, serially and in parallel.
func TestDecodeSampledMatchesStdlib(t *testing.T) {
	for _, in := range allInputs(t) {
		want, wantErr := jpeg.Decode(bytes.NewReader(in.data))
		if wantErr != nil {
			continue
		}
		var points []image.Point
		sample := func(width, height int, visit func(x, y int)) {
			rng := rand.New(rand.NewSource(int64(width*131 + height))) //nolint:gosec // deterministic sample points
			points = append(points[:0], image.Pt(0, 0), image.Pt(width-1, height-1), image.Pt(width-1, 0), image.Pt(0, height-1))
			for i := 0; i < 64; i++ {
				points = append(points, image.Pt(rng.Intn(width), rng.Intn(height)))
			}
			for _, p := range points {
				visit(p.X, p.Y)
			}
		}
		for _, workers := range []int{1, 4} {
			got, err := decodeWith(in.data, sample, workers)
			if err != nil {
				if !errors.Is(err, errNotHandled) {
					t.Errorf("%s workers=%d: failed where image/jpeg decodes: %v", in.name, workers, err)
				}
				continue
			}
			for _, p := range points {
				if w, g := want.At(p.X, p.Y), got.At(p.X, p.Y); w != g {
					t.Errorf("%s workers=%d: pixel %v = %v, want %v", in.name, workers, p, g, w)
					break
				}
			}
		}
	}
}

// TestDecodeSampledRejectsNonJPEG keeps garbage on the error path.
func TestDecodeSampledRejectsNonJPEG(t *testing.T) {
	for _, data := range [][]byte{nil, []byte("not a jpeg"), {0xff, 0xd8}, []byte(strings.Repeat("\xff", 64))} {
		if _, err := DecodeSampled(data, func(int, int, func(int, int)) {}); err == nil {
			t.Errorf("DecodeSampled(%q) succeeded", data)
		}
	}
}

// decodedInParallel reports whether a four-worker decode split a scan.
func decodedInParallel(data []byte) bool {
	d := &decoder{workers: 4}
	used := false
	d.parallelHook = func() { used = true }
	_, _ = d.decode(data, false)
	return used
}

func sameImage(a, b image.Image) bool {
	switch x := a.(type) {
	case *image.YCbCr:
		y, ok := b.(*image.YCbCr)
		return ok && x.Rect == y.Rect && x.SubsampleRatio == y.SubsampleRatio &&
			x.YStride == y.YStride && x.CStride == y.CStride &&
			bytes.Equal(x.Y, y.Y) && bytes.Equal(x.Cb, y.Cb) && bytes.Equal(x.Cr, y.Cr)
	case *image.Gray:
		y, ok := b.(*image.Gray)
		return ok && x.Rect == y.Rect && x.Stride == y.Stride && bytes.Equal(x.Pix, y.Pix)
	}
	return false
}

// TestRefusedLayoutsAllocateNoImage: a sampled decode refuses CMYK, RGB and
// flex layouts before allocating the destination, so the image/jpeg fallback
// is the only full-frame allocation.
func TestRefusedLayoutsAllocateNoImage(t *testing.T) {
	corner := func(_, _ int, visit func(x, y int)) { visit(0, 0) }
	for _, name := range append(append([]string{}, fullOnlyFixtures...), refusedFixtures...) {
		d := &decoder{sample: corner, workers: 1}
		if _, err := d.decode(readFixture(t, name), false); !errors.Is(err, errNotHandled) {
			t.Fatalf("%s: want errNotHandled, got %v", name, err)
		}
		if d.img1 != nil || d.img3 != nil || d.blackPix != nil {
			t.Errorf("%s: allocated a destination before refusing", name)
		}
	}
}
