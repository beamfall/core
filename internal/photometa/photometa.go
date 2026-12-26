// Package photometa serves still images without their location and device
// metadata (CORE-3805). It never writes the source: Strip returns a seekable
// view composed of ranges of the original bytes and small rewritten pieces, so
// the served length is exact and Range requests work unchanged.
//
// What each format loses:
//
//   - JPEG: every APPn, COM and reserved segment except the fixed fields of
//     APP0 (JFIF) and APP14 (Adobe) and a colour profile in APP2, and what
//     follows the fields of a segment that decoding needs. A non-default EXIF
//     Orientation is re-emitted as a minimal Exif segment holding only that
//     tag. Bytes after the primary image's EOI (MPF secondary images, gain
//     maps, motion clips) are dropped.
//   - PNG: every ancillary chunk that does not affect rendering, so text, eXIf,
//     tIME and private ones. A non-default orientation is re-emitted as a minimal
//     eXIf chunk. An unknown critical chunk is refused.
//   - WebP: every chunk, also inside animation frames, that is not picture data,
//     animation or ICCP (EXIF is replaced by an orientation-only payload when the
//     orientation is not the default); VP8X flags and the RIFF size are fixed up.
//   - HEIF/HEIC/AVIF: the payloads of items that are not pictures (Exif, XMP and
//     unknown ones) are zeroed in place, and pictures stored as JPEG are cleaned
//     like the previews below. The rest of the file, including the tracks of an
//     image sequence, is treated like a clip. Orientation (irot/imir) and colour
//     (colr) are properties and stay.
//   - TIFF and TIFF-based RAW: IFD0 and its chained IFDs, SubIFDs, ExifIFD,
//     InteropIFD and Sony's SR2Private are walked with cycle and depth guards;
//     GPS IFDs are emptied, and every value outside keptTags is zeroed in place.
//     Embedded JPEGs (previews, strips, tiles) are cleaned in
//     place, or zeroed when they do not parse and are not the main picture. So are
//     JPEG XL tiles; a tile that is any other image file is refused.
//     Make, Model, geometry, orientation and colour tags stay: RAW decoders need
//     them. Bytes that no table refers to are not looked at.
//   - QuickTime/MP4 movies (via StripMovie): every box outside isoKept is renamed
//     "free" and zeroed in place, so no byte offset moves (CORE-4303,
//     CORE-5045). So are tracks that are not picture or sound (timed metadata,
//     telemetry, timecode, text), together with their samples and any media data
//     that no remaining track uses. A clip is refused with ErrUnsupported when
//     those samples cannot be located or overlap the picture, when it is
//     fragmented and has such tracks, when a fragment (moof) lacks a track
//     definition in the top-level moov, and when a picture or sound track has a
//     sample entry outside the allowlists.
//
// Known limits: H.264 and HEVC user data (SEI) inside the picture samples, the
// segment boxes sidx, ssix and styp, codec configuration payloads and the comments
// of a bare JPEG 2000 codestream are not looked into.
//
// Anything else (GIF, BMP, CR3, RAF, MKV/WebM/AVI, unknown bytes) is refused
// with ErrUnsupported when stripping is requested; no input yields a nil View
// without an error.
package photometa

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
)

// ErrMalformed reports a recognised image container that does not parse, so
// its metadata cannot be located. Callers refuse to serve it while stripping
// is on rather than serve it with its metadata.
var ErrMalformed = errors.New("photometa: malformed image")

// ErrUnsupported reports a container, format or track whose metadata cannot be
// reliably neutralised (for example CR3, RAF, GIF, MKV/WebM/AVI, non-VP8X WebP
// with trailing chunks, or a fragmented clip with timed telemetry tracks). Callers refuse
// to serve or export it while stripping is on rather than leak its metadata.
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
	starts []int64 // where each piece starts in the output
	size   int64
	pos    int64
}

func newView(src io.ReaderAt, p *plan) *View {
	v := &View{src: src, pieces: p.pieces, starts: make([]int64, len(p.pieces)), size: p.size}
	at := int64(0)
	for i, pc := range p.pieces {
		v.starts[i] = at
		at += pc.size
	}
	return v
}

// Size is the exact length of the stripped image.
func (v *View) Size() int64 { return v.size }

// Read implements io.Reader.
func (v *View) Read(p []byte) (int, error) {
	if v.pos >= v.size {
		return 0, io.EOF
	}
	n := 0
	first, found := slices.BinarySearch(v.starts, v.pos)
	if !found {
		first--
	}
	for i := first; i < len(v.pieces) && n < len(p); i++ {
		pc := v.pieces[i]
		within := v.pos - v.starts[i]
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
	if n <= 0 {
		return
	}
	p.size += n
	if last := len(p.pieces) - 1; last >= 0 && p.pieces[last].zero {
		p.pieces[last].size += n
		return
	}
	p.pieces = append(p.pieces, piece{zero: true, size: n})
}

// Strip inspects the image in source (size bytes) and returns a View with its
// location and device metadata removed. It returns ErrUnsupported when the
// bytes are not a format it can reliably strip, and ErrMalformed when a
// recognised container does not parse.
func Strip(source io.ReaderAt, size int64) (*View, error) {
	src := newBlockCache(source, size)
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
		return nil, unsupported("unrecognised image format")
	}
	if err != nil {
		return nil, err
	}
	return src.view(p), nil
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
