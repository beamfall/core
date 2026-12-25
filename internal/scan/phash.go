package scan

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"  // still images the standard library decodes (CORE-0308)
	_ "image/jpeg" // FrameGrab emits JPEG frames
	_ "image/png"
	"os"
	"path/filepath"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/scan/jpeglattice"
)

// FrameGrabber is scan's slice of the FFmpeg seam for perceptual hashing
// (interface at the consumer, ADR-0016); *ffmpeg.Runner satisfies it — the
// same machinery artwork's poster generation reuses.
type FrameGrabber interface {
	FrameGrab(ctx context.Context, src string, atSeconds float64, width int, dst string) error
}

// phashFrameWidth is the extraction width for the sampled frame — plenty for
// the 9×8 difference grid while keeping the grab cheap.
const phashFrameWidth = 160

// PHash computes a 64-bit perceptual difference hash (dHash) over one frame
// sampled from the middle of the file, as a lowercase 16-hex string
// (ADR-0027 D2 §7 v1: coarse single-frame dHash). Identical content hashes
// identically; the grid is too coarse for sub-second jitter to matter.
func PHash(ctx context.Context, grabber FrameGrabber, path string, durationSeconds int) (string, error) {
	return pHashInRoot(ctx, "", nil, grabber, path, durationSeconds)
}

func pHashInRoot(ctx context.Context, rootDir string, approved *approvedScanDirs, grabber FrameGrabber, path string, durationSeconds int) (string, error) {
	if rootDir != "" {
		// Re-verify root confinement immediately before ffmpeg execve; a small
		// check-to-execve residual window remains because cross-platform ffmpeg
		// accepts a filesystem path rather than a Go file descriptor.
		f, err := openRegularScanFileInRoot(rootDir, approved, path)
		if err != nil {
			return "", err
		}
		_ = f.Close()
	}
	dir, err := os.MkdirTemp("", "beamfall-phash-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	frame := filepath.Join(dir, "frame.jpg")
	grabCtx, grabCancel := context.WithTimeout(ctx, probeTimeout)
	err = grabber.FrameGrab(grabCtx, path, float64(durationSeconds)/2, phashFrameWidth, frame)
	grabCancel()
	if err != nil {
		return "", err
	}
	f, err := openRegularScanFile(frame)
	if err != nil {
		return "", err
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%016x", dHash64(img)), nil
}

// imagePHashMaxPixels bounds the still images ImagePHash decodes, so one
// panorama cannot take a worker's memory. A decoded 64 MP JPEG is ~96 MB at
// 4:2:0 and ~192 MB at 4:4:4. A buffered JPEG (jpegDHash) also holds its
// payload, under 193 MiB, and one the sampled decoder rejects after
// allocating its frame decodes again in full, so a damaged file can briefly
// hold two frames until the first is collected. imagePHashSlot multiplies
// this per-slot peak.
const imagePHashMaxPixels = 64 << 20

// imagePHashSlot bounds how many still images decode at once across scan
// workers, which keeps a scan's decode memory flat whatever the pool size.
var imagePHashSlot = make(chan struct{}, 2)

// errImageTooLarge reports a still image over imagePHashMaxPixels.
var errImageTooLarge = errors.New("scan: image too large to hash")

// ImagePHash computes the same 64-bit dHash PHash stores for video, over a
// still image's own pixels, as a lowercase 16-hex string (CORE-0308). It is
// pure Go and deterministic: JPEG, PNG and GIF decode in Go; any other
// container (HEIF, RAW, WebP) returns an error and the caller leaves phash
// empty. Because the 9×8 grid averages whole cells, a resized or re-encoded
// copy hashes within a few bits of its original. JPEGs at least
// sampleJPEGMinSide pixels on each side decode only the pixels the hash reads
// (jpegDHash), with the same result as the standard library's full decode.
func ImagePHash(ctx context.Context, path string) (string, error) {
	return imagePHashInRoot(ctx, "", nil, path)
}

func imagePHashInRoot(ctx context.Context, rootDir string, approved *approvedScanDirs, path string) (string, error) {
	select {
	case imagePHashSlot <- struct{}{}:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	defer func() { <-imagePHashSlot }()
	f, err := openRegularScanFileInRoot(rootDir, approved, path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	config, format, err := image.DecodeConfig(f)
	if err != nil {
		return "", err
	}
	if config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > imagePHashMaxPixels {
		return "", errImageTooLarge
	}
	if _, err := f.Seek(0, 0); err != nil {
		return "", err
	}
	if format != "jpeg" {
		return imagePHashStream(f)
	}
	if !sampleJPEG(config) {
		return imagePHashStream(f)
	}
	data, err := readJPEGPayload(f, jpegPayloadLimit(config.Width, config.Height))
	if errors.Is(err, errJPEGPayloadTooLarge) || errors.Is(err, errJPEGNoEnd) {
		if _, err := f.Seek(0, 0); err != nil {
			return "", err
		}
		return imagePHashStream(f)
	}
	if err != nil {
		return "", err
	}
	hash, err := jpegDHash(data, ffmpeg.JPEGOrientation(bytes.NewReader(data), int64(len(data))))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%016x", hash), nil
}

// jpegDHash hashes an in-memory JPEG as it displays under an EXIF orientation.
// The sampled decoder reconstructs only the pixels dHash64 reads, bit-identical
// to image/jpeg's, so the hash equals a full decode's.
func jpegDHash(data []byte, orientation int) (uint64, error) {
	img, err := jpeglattice.DecodeSampled(data, dHashSamples(orientation))
	if err != nil {
		// Inputs the sampled decoder does not handle exactly (CMYK, RGB,
		// non-standard subsampling, damaged restart intervals) decode in full.
		img, err = jpegDecodeFull(data)
		if err != nil {
			return 0, err
		}
	}
	return dHash64(orientedImage(img, orientation)), nil
}

// sampleJPEGMinSide is the shorter side below which the sampled decode does
// not beat the streaming decode: dHash64's cells are under four strides wide,
// so the lattice still covers nearly every 8×8 block. Measured on arm64 with
// quality-90 4:3 JPEGs, the two tie at a 1024 px short side and the sampled
// decode is faster from 1280 px.
const sampleJPEGMinSide = 4 * 9 * dHashCellSamples

// sampleJPEGMaxBytesPerPixel, plus sampleJPEGMetadataBytes, bounds a buffered
// JPEG's payload by its pixel count, so the buffer stays proportionate to the
// image it decodes; an unusually dense JPEG streams instead.
const (
	sampleJPEGMaxBytesPerPixel = 3
	sampleJPEGMetadataBytes    = 1 << 20
)

// sampleJPEG reports whether a JPEG takes the buffered, sampled decode rather
// than the streaming decode. Both produce the same hash; this only picks the
// cheaper one. The sampled decoder handles only gray and YCbCr frames, so an
// RGB or CMYK JPEG, which it would always refuse, streams without being
// buffered first.
func sampleJPEG(config image.Config) bool {
	if config.ColorModel != color.GrayModel && config.ColorModel != color.YCbCrModel {
		return false
	}
	return min(config.Width, config.Height) >= sampleJPEGMinSide
}

// jpegPayloadLimit is the most bytes ImagePHash buffers for a JPEG of the
// given stored size; under imagePHashMaxPixels it stays below 193 MiB.
func jpegPayloadLimit(width, height int) int64 {
	return sampleJPEGMaxBytesPerPixel*int64(width)*int64(height) + sampleJPEGMetadataBytes
}

// imagePHashStream is the standard library's streaming decode, for PNG, GIF
// and JPEGs too large to buffer.
func imagePHashStream(f *os.File) (string, error) {
	img, format, err := image.Decode(f)
	if err != nil {
		return "", err
	}
	orientation := 0
	if format == "jpeg" {
		if info, err := f.Stat(); err == nil {
			orientation = ffmpeg.JPEGOrientation(f, info.Size())
		}
	}
	return fmt.Sprintf("%016x", dHash64(orientedImage(img, orientation))), nil
}

// jpegDecodeFull decodes a whole JPEG with the standard library.
func jpegDecodeFull(data []byte) (image.Image, error) {
	img, _, err := image.Decode(bytes.NewReader(data))
	return img, err
}

// dHashSamples declares the stored pixels dHash64 reads under an EXIF
// orientation, by running dHash64 itself over an image that records reads, so
// the sampled decode reconstructs exactly those pixels.
func dHashSamples(orientation int) jpeglattice.SampleFunc {
	return func(width, height int, visit func(x, y int)) {
		dHash64(orientedImage(sampleRecorder{width: width, height: height, visit: visit}, orientation))
	}
}

// sampleRecorder is an image whose At reports the position read.
type sampleRecorder struct {
	width, height int
	visit         func(x, y int)
}

func (r sampleRecorder) ColorModel() color.Model { return color.GrayModel }
func (r sampleRecorder) Bounds() image.Rectangle { return image.Rect(0, 0, r.width, r.height) }
func (r sampleRecorder) At(x, y int) color.Color {
	r.visit(x, y)
	return color.Gray{}
}

// orientedImage presents img as it displays under an EXIF orientation (1 to
// 8), so a photo stored sideways with an orientation tag hashes like the same
// photo stored upright. Any other value leaves img as it is.
func orientedImage(img image.Image, orientation int) image.Image {
	if orientation < 2 || orientation > 8 {
		return img
	}
	return exifOriented{src: img, orientation: orientation}
}

// exifOriented maps each display pixel back to its stored pixel; only Bounds
// and At are read by dHash64.
type exifOriented struct {
	src         image.Image
	orientation int
}

func (o exifOriented) ColorModel() color.Model { return o.src.ColorModel() }

func (o exifOriented) Bounds() image.Rectangle {
	b := o.src.Bounds()
	if o.orientation >= 5 {
		return image.Rect(0, 0, b.Dy(), b.Dx())
	}
	return image.Rect(0, 0, b.Dx(), b.Dy())
}

func (o exifOriented) At(x, y int) color.Color {
	b := o.src.Bounds()
	w, h := b.Dx(), b.Dy()
	var sx, sy int
	switch o.orientation {
	case 2: // mirrored horizontally
		sx, sy = w-1-x, y
	case 3: // rotated 180°
		sx, sy = w-1-x, h-1-y
	case 4: // mirrored vertically
		sx, sy = x, h-1-y
	case 5: // transposed
		sx, sy = y, x
	case 6: // displays rotated 90° clockwise
		sx, sy = y, h-1-x
	case 7: // transversed
		sx, sy = w-1-y, h-1-x
	default: // 8: displays rotated 90° counter-clockwise
		sx, sy = w-1-y, x
	}
	return o.src.At(b.Min.X+sx, b.Min.Y+sy)
}

// dHashCellSamples caps the samples per cell axis. Frames grabbed for video
// are 160 px wide, so their cells are sampled pixel by pixel exactly as
// before; a full-size photo is sampled on an even 32×32 lattice per cell,
// which bounds the cost while still averaging the whole cell.
const dHashCellSamples = 32

// dHash64 is the classic difference hash: average the luminance over a 9×8
// grid of cells, then emit one bit per horizontally adjacent pair (1 when the
// left cell is darker), row-major from the most significant bit.
func dHash64(img image.Image) uint64 {
	const cols, rows = 9, 8
	var cells [rows][cols]float64
	bounds := img.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	for row := 0; row < rows; row++ {
		for col := 0; col < cols; col++ {
			x0 := bounds.Min.X + col*width/cols
			x1 := bounds.Min.X + (col+1)*width/cols
			y0 := bounds.Min.Y + row*height/rows
			y1 := bounds.Min.Y + (row+1)*height/rows
			stepX := max(1, (x1-x0)/dHashCellSamples)
			stepY := max(1, (y1-y0)/dHashCellSamples)
			var total, count float64
			for y := y0; y < y1; y += stepY {
				for x := x0; x < x1; x += stepX {
					r, g, b, _ := img.At(x, y).RGBA()
					// Rec. 601 luma over the 16-bit channel values.
					total += 0.299*float64(r) + 0.587*float64(g) + 0.114*float64(b)
					count++
				}
			}
			if count > 0 {
				cells[row][col] = total / count
			}
		}
	}
	var hash uint64
	for row := 0; row < rows; row++ {
		for col := 0; col < cols-1; col++ {
			hash <<= 1
			if cells[row][col] < cells[row][col+1] {
				hash |= 1
			}
		}
	}
	return hash
}
