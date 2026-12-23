// Beamfall additions to the modified image/jpeg decoder in this package.
// Parts are derived from the Go standard library's image/jpeg; that code's
// copyright and BSD-style license are in LICENSE in this directory.

package jpeglattice

import (
	"errors"
	"fmt"
	"image"
	"runtime"
)

// SampleFunc reports, for an image of the given stored size, every stored
// pixel the caller will read, by calling visit once or more per pixel.
type SampleFunc func(width, height int, visit func(x, y int))

// errNotHandled marks an input this package leaves to image/jpeg.
var errNotHandled = errors.New("jpeglattice: input not handled")

// maxWorkers caps the goroutines one decode uses for restart intervals,
// matching the four filter threads an FFmpeg artwork render may use.
const maxWorkers = 4

// DecodeSampled decodes data, reconstructing only the pixels sample declares.
// Those pixels match image/jpeg exactly; all others are unspecified (rows and
// columns are tracked separately, so some undeclared pixels are reconstructed
// and the rest are zero). Any error,
// including inputs the package does not handle (CMYK, RGB, non-standard
// subsampling), means the caller must decode with image/jpeg instead.
func DecodeSampled(data []byte, sample SampleFunc) (image.Image, error) {
	return decodeWith(data, sample, min(maxWorkers, runtime.GOMAXPROCS(0)))
}

// decodeWith decodes with a chosen worker count; a nil sample reconstructs
// every pixel (used by tests to compare whole images with image/jpeg).
func decodeWith(data []byte, sample SampleFunc, workers int) (img image.Image, err error) {
	defer func() {
		if r := recover(); r != nil {
			img, err = nil, fmt.Errorf("jpeglattice: %v", r)
		}
	}()
	d := &decoder{sample: sample, workers: workers}
	return d.decode(data, false)
}

// lattice holds, per component, which columns and rows of its plane are read.
// colMask[bx] has bit i set when column 8*bx+i is read; rowMask likewise.
type lattice struct {
	colMask [maxComponents][]uint8
	rowMask [maxComponents][]uint8
}

// sampledLayout reports whether a sampled decode handles this frame: gray or
// standard-subsampled YCbCr. It runs before the destination is allocated, so a
// refused layout (CMYK, RGB, 2 components, flex subsampling) costs no pixels.
func (d *decoder) sampledLayout() bool {
	switch d.nComp {
	case 1:
		return true
	case 3:
		_, flex := d.subsampling()
		return !d.isRGB() && !flex
	}
	return false
}

// buildLattice runs once the destination image exists. It records every
// sampled pixel's position in each component plane, using the image's own
// offset arithmetic so the mapping is exactly the one reconstructBlock writes.
func (d *decoder) buildLattice() error {
	if d.flex || !d.sampledLayout() {
		return errNotHandled
	}
	l := &lattice{}
	alloc := func(c, stride, rows int) {
		l.colMask[c] = make([]uint8, (stride+7)/8)
		l.rowMask[c] = make([]uint8, (rows+7)/8)
	}
	mark := func(c, off, stride int) {
		x, y := off%stride, off/stride
		l.colMask[c][x/8] |= 1 << (x % 8)
		l.rowMask[c][y/8] |= 1 << (y % 8)
	}
	var visit func(x, y int)
	if d.nComp == 1 {
		m := d.img1
		alloc(0, m.Stride, len(m.Pix)/m.Stride)
		visit = func(x, y int) {
			if !(image.Point{x, y}.In(m.Rect)) {
				panic("sample outside image")
			}
			mark(0, m.PixOffset(x, y), m.Stride)
		}
	} else {
		m := d.img3
		alloc(0, m.YStride, len(m.Y)/m.YStride)
		alloc(1, m.CStride, len(m.Cb)/m.CStride)
		alloc(2, m.CStride, len(m.Cr)/m.CStride)
		visit = func(x, y int) {
			if !(image.Point{x, y}.In(m.Rect)) {
				panic("sample outside image")
			}
			mark(0, m.YOffset(x, y), m.YStride)
			co := m.COffset(x, y)
			mark(1, co, m.CStride)
			mark(2, co, m.CStride)
		}
	}
	d.sample(d.width, d.height, visit)
	d.lattice = l
	return nil
}

// reconstructSampled is reconstructBlock for lattice decodes: it skips a
// block no sample reads, and otherwise runs the same dequantisation and row
// IDCT, then the column IDCT and the clamped store only for read pixels. Each
// column of idctCols is independent, so the read pixels are bit-identical.
func (d *decoder) reconstructSampled(b *block, bx, by, compIndex int) error {
	cm, rm := d.lattice.colMask[compIndex][bx], d.lattice.rowMask[compIndex][by]
	if cm == 0 || rm == 0 {
		return nil
	}
	qt := &d.quant[d.comp[compIndex].tq]
	for zig := 0; zig < blockSize; zig++ {
		b[unzig[zig]] *= qt[zig]
	}
	idctRows(b)
	idctColsMasked(b, cm)

	dst, stride := []byte(nil), 0
	if d.nComp == 1 {
		dst, stride = d.img1.Pix[8*(by*d.img1.Stride+bx):], d.img1.Stride
	} else {
		switch compIndex {
		case 0:
			dst, stride = d.img3.Y[8*(by*d.img3.YStride+bx):], d.img3.YStride
		case 1:
			dst, stride = d.img3.Cb[8*(by*d.img3.CStride+bx):], d.img3.CStride
		case 2:
			dst, stride = d.img3.Cr[8*(by*d.img3.CStride+bx):], d.img3.CStride
		default:
			return UnsupportedError("too many components")
		}
	}
	for y := 0; y < 8; y++ {
		if rm&(1<<y) == 0 {
			continue
		}
		y8 := y * 8
		yStride := y * stride
		for x := 0; x < 8; x++ {
			if cm&(1<<x) == 0 {
				continue
			}
			dst[yStride+x] = uint8(max(0, min(255, b[y8+x]+128)))
		}
	}
	return nil
}
