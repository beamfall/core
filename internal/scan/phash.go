package scan

import (
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif"  // still images the standard library decodes (CORE-0308)
	_ "image/jpeg" // FrameGrab emits JPEG frames
	_ "image/png"
	"os"
	"path/filepath"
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
	dir, err := os.MkdirTemp("", "beamfall-phash-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	frame := filepath.Join(dir, "frame.jpg")
	if err := grabber.FrameGrab(ctx, path, float64(durationSeconds)/2, phashFrameWidth, frame); err != nil {
		return "", err
	}
	f, err := os.Open(frame)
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
// panorama cannot take a worker's memory (a decoded 64 MP JPEG is ~96 MB).
const imagePHashMaxPixels = 64 << 20

// imagePHashSlot bounds how many still images decode at once across scan
// workers, which keeps a scan's decode memory flat whatever the pool size.
var imagePHashSlot = make(chan struct{}, 2)

// errImageTooLarge reports a still image over imagePHashMaxPixels.
var errImageTooLarge = errors.New("scan: image too large to hash")

// ImagePHash computes the same 64-bit dHash PHash stores for video, over a
// still image's own pixels, as a lowercase 16-hex string (CORE-0308). It is
// pure Go and deterministic: the standard library decodes JPEG, PNG and GIF;
// any other container (HEIF, RAW, WebP) returns an error and the caller leaves
// phash empty. Because the 9×8 grid averages whole cells, a resized or
// re-encoded copy hashes within a few bits of its original.
func ImagePHash(ctx context.Context, path string) (string, error) {
	select {
	case imagePHashSlot <- struct{}{}:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	defer func() { <-imagePHashSlot }()
	f, err := os.Open(path) // #nosec G304 -- path is a file the scan walk found under the Library root.
	if err != nil {
		return "", err
	}
	defer f.Close()
	config, _, err := image.DecodeConfig(f)
	if err != nil {
		return "", err
	}
	if config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > imagePHashMaxPixels {
		return "", errImageTooLarge
	}
	if _, err := f.Seek(0, 0); err != nil {
		return "", err
	}
	img, _, err := image.Decode(f)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%016x", dHash64(img)), nil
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
