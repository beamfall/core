// Package photometa serves still images without their location and device
// metadata (CORE-3805). It never writes the source: Strip returns a seekable
// view composed of ranges of the original bytes and small rewritten pieces, so
// the served length is exact and Range requests work unchanged.
//
// What each format loses:
//
//   - JPEG: every APPn and COM segment except APP0 (JFIF), APP2 ICC_PROFILE
//     and APP14 (Adobe). A non-default EXIF Orientation is re-emitted as a
//     minimal Exif segment holding only that tag. Bytes after the primary
//     image's EOI (MPF secondary images, gain maps) are dropped.
//   - PNG: eXIf, tEXt, zTXt, iTXt and tIME chunks. A non-default orientation
//     is re-emitted as a minimal eXIf chunk.
//   - WebP: XMP and EXIF chunks (EXIF replaced by an orientation-only payload
//     when the orientation is not the default); VP8X flags and the RIFF size
//     are fixed up. ICCP is kept.
//   - HEIF/HEIC/AVIF: the payloads of Exif items and XMP items are zeroed in
//     place, so no box offset moves. Orientation (irot/imir) and colour (colr)
//     are properties and stay.
//   - TIFF and TIFF-based RAW: IFD0 and its chained IFDs, SubIFDs, ExifIFD and
//     InteropIFD are walked with cycle and depth guards; GPS IFDs are emptied
//     and XMP, IPTC, MakerNote, serials, owner/artist/copyright/software/host/
//     description/comment and timestamp tags are zeroed in place. Make, Model,
//     geometry, orientation and colour tags stay: RAW decoders need them.
//   - QuickTime/MP4 movies (via StripMovie): clips opening with ftyp, styp,
//     uuid, moof or a classic QuickTime top-level atom have moov/udta,
//     moov/meta, moov/uuid, trak/udta, trak/meta, trak/uuid, moof/udta,
//     moof/meta, moof/uuid, traf/udta, traf/meta, traf/uuid, top-level
//     udta/meta and the top-level XMP uuid box renamed "free" and zeroed in
//     place so no byte offset moves (CORE-4303, CORE-5045). Tracks whose
//     handler or sample entry is outside the audio/video allowlist (including
//     gpmd, camm, rtmd, priv, meta, mdta, mebx) and fragments (moof) without
//     verified moov track definitions fail closed with ErrUnsupported.
//
// Anything not handled returns (nil, nil) from Strip/StripMovie. Callers with
// metadata stripping enabled must fail closed on both errors and nil views so
// unstrippable formats (CR3, RAF, GIF, MKV/WebM/AVI, non-VP8X WebP trailing
// chunks, EOI-less JPEG, unknown formats) are never passed through raw.
package photometa

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"sync"
)

// ErrMalformed reports a recognised image container that does not parse, so
// its metadata cannot be located. Callers refuse to serve it while stripping
// is on rather than serve it with its metadata.
var ErrMalformed = errors.New("photometa: malformed image")

// ErrUnsupported reports a format or track whose metadata cannot be safely
// neutralised in place (for example non-AV timed metadata tracks or non-VP8X
// WebP trailing chunks). Callers refuse to serve or export it while stripping
// is on.
var ErrUnsupported = errors.New("photometa: unsupported format")

func malformed(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrMalformed, fmt.Sprintf(format, args...))
}

func unsupported(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrUnsupported, fmt.Sprintf(format, args...))
}

// piece is one run of the output: size bytes of the source starting at off,
// a literal, or (zero) size zero bytes.
type piece struct {
	off  int64
	size int64
	lit  []byte
	zero bool
}

// View is a stripped image: an io.ReadSeeker over the rewritten bytes.
type View struct {
	src    io.ReaderAt
	pieces []piece
	size   int64
	pos    int64
}

// Size is the exact length of the stripped image.
func (v *View) Size() int64 { return v.size }

// Read implements io.Reader.
func (v *View) Read(p []byte) (int, error) {
	if v.pos >= v.size {
		return 0, io.EOF
	}
	n := 0
	start := int64(0)
	for _, pc := range v.pieces {
		end := start + pc.size
		if v.pos >= end {
			start = end
			continue
		}
		if n == len(p) {
			break
		}
		within := v.pos - start
		want := min(int64(len(p)-n), pc.size-within)
		dst := p[n : n+int(want)]
		switch {
		case pc.lit != nil:
			copy(dst, pc.lit[within:])
		case pc.zero:
			clear(dst)
		default:
			got, err := v.src.ReadAt(dst, pc.off+within)
			if int64(got) < want {
				if err == nil || err == io.EOF {
					err = io.ErrUnexpectedEOF
				}
				v.pos += int64(got)
				return n + got, err
			}
		}
		n += int(want)
		v.pos += want
		start = end
	}
	return n, nil
}

// Seek implements io.Seeker.
func (v *View) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		offset += v.pos
	case io.SeekEnd:
		offset += v.size
	default:
		return 0, errors.New("photometa: invalid whence")
	}
	if offset < 0 {
		return 0, errors.New("photometa: negative position")
	}
	v.pos = offset
	return offset, nil
}

// plan accumulates pieces, merging adjacent source ranges.
type plan struct {
	pieces []piece
	size   int64
}

func (p *plan) copyRange(off, n int64) {
	if n <= 0 {
		return
	}
	if last := len(p.pieces) - 1; last >= 0 {
		l := &p.pieces[last]
		if l.lit == nil && !l.zero && l.off+l.size == off {
			l.size += n
			p.size += n
			return
		}
	}
	p.pieces = append(p.pieces, piece{off: off, size: n})
	p.size += n
}

func (p *plan) literal(b []byte) {
	if len(b) == 0 {
		return
	}
	p.pieces = append(p.pieces, piece{lit: b, size: int64(len(b))})
	p.size += int64(len(b))
}

func (p *plan) zeros(n int64) {
	if n > 0 {
		p.pieces = append(p.pieces, piece{zero: true, size: n})
		p.size += n
	}
}

// zeroRanges builds a plan copying [0,size) with the given [lo,hi) ranges
// zeroed. Ranges may overlap and arrive in any order.
func zeroRanges(size int64, ranges [][2]int64) *plan {
	for i := 1; i < len(ranges); i++ {
		for j := i; j > 0 && ranges[j][0] < ranges[j-1][0]; j-- {
			ranges[j], ranges[j-1] = ranges[j-1], ranges[j]
		}
	}
	p := &plan{}
	pos := int64(0)
	for _, r := range ranges {
		lo, hi := max(r[0], pos), min(r[1], size)
		if hi <= lo {
			continue
		}
		p.copyRange(pos, lo-pos)
		p.zeros(hi - lo)
		pos = hi
	}
	p.copyRange(pos, size-pos)
	return p
}

// Strip inspects the image in src (size bytes) and returns a View with its
// location and device metadata removed. It returns (nil, nil) when the bytes
// are not a format it rewrites — callers with stripping enabled must refuse a
// nil View rather than serve or export raw bytes. It returns an error wrapping
// ErrMalformed when a recognised container does not parse, or ErrUnsupported
// when its metadata cannot be safely neutralised in place.
func Strip(src io.ReaderAt, size int64) (*View, error) {
	head := make([]byte, 16)
	n, err := src.ReadAt(head, 0)
	if err != nil && err != io.EOF {
		return nil, err
	}
	head = head[:n]
	var p *plan
	switch {
	case bytes.HasPrefix(head, []byte{0xFF, 0xD8, 0xFF}):
		p, err = stripJPEG(src, size)
	case bytes.HasPrefix(head, pngSignature):
		p, err = stripPNG(src, size)
	case len(head) >= 12 && string(head[0:4]) == "RIFF" && string(head[8:12]) == "WEBP":
		p, err = stripWebP(src, size)
	case isHEIF(head):
		p, err = stripHEIF(src, size)
	case isTIFF(head):
		p, err = stripTIFF(src, size)
	default:
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &View{src: src, pieces: p.pieces, size: p.size}, nil
}

// SeekerReaderAt adapts an io.ReadSeeker (a decrypting stream) to io.ReaderAt
// by seeking under a lock.
type SeekerReaderAt struct {
	mu sync.Mutex
	rs io.ReadSeeker
}

// NewSeekerReaderAt wraps rs and returns it with its size.
func NewSeekerReaderAt(rs io.ReadSeeker) (*SeekerReaderAt, int64, error) {
	size, err := rs.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, 0, err
	}
	return &SeekerReaderAt{rs: rs}, size, nil
}

// ReadAt implements io.ReaderAt.
func (s *SeekerReaderAt) ReadAt(p []byte, off int64) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.rs.Seek(off, io.SeekStart); err != nil {
		return 0, err
	}
	n, err := io.ReadFull(s.rs, p)
	if err == io.ErrUnexpectedEOF {
		err = io.EOF
	}
	return n, err
}

// readAt reads exactly n bytes at off, reporting a short read as malformed.
func readAt(src io.ReaderAt, off, n int64, what string) ([]byte, error) {
	if off < 0 || n < 0 || n > 1<<26 {
		return nil, malformed("%s: bad extent", what)
	}
	b := make([]byte, n)
	got, err := src.ReadAt(b, off)
	if int64(got) < n {
		if err == nil || err == io.EOF || err == io.ErrUnexpectedEOF {
			return nil, malformed("%s: truncated", what)
		}
		return nil, err
	}
	return b, nil
}
