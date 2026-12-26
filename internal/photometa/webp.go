package photometa

import (
	"bytes"
	"encoding/binary"
	"io"
	"math"
)

const (
	webpFlagXMP   = 0x04
	webpFlagEXIF  = 0x08
	webpFlagAlpha = 0x10
)

// webpKept lists the chunks that rendering needs, colour and animation
// included, and webpFrameKept those inside an animation frame. Any other chunk
// may carry metadata.
var (
	webpKept      = map[string]bool{"ICCP": true, "ANIM": true, "ALPH": true, "VP8 ": true, "VP8L": true}
	webpFrameKept = map[string]bool{"ALPH": true, "VP8 ": true, "VP8L": true}
)

// webpFrameHeader is the size of the fixed fields that open an ANMF chunk.
const webpFrameHeader = 16

// stripWebPFrame adds the ANMF chunk whose data is [lo,hi) to p, without the
// chunks inside it that rendering does not need.
func stripWebPFrame(src io.ReaderAt, lo, hi int64, p *plan, chunks *int) error {
	if hi-lo < webpFrameHeader {
		return malformed("webp ANMF too short")
	}
	frame := &plan{}
	frame.copyRange(lo, webpFrameHeader)
	for off := lo + webpFrameHeader; off < hi; {
		if *chunks++; *chunks > maxChunks {
			return malformed("webp has too many chunks")
		}
		ch, err := readAt(src, off, 8, "webp frame chunk")
		if err != nil {
			return err
		}
		n := int64(binary.LittleEndian.Uint32(ch[4:8]))
		if n > hi-off-8 {
			return malformed("webp frame chunk out of bounds")
		}
		next := min(off+8+n+n&1, hi)
		if webpFrameKept[string(ch[0:4])] {
			frame.copyRange(off, next-off)
		}
		off = next
	}
	p.literal(binary.LittleEndian.AppendUint32([]byte("ANMF"), uint32(frame.size))) //nolint:gosec // G115: no larger than the chunk it came from.
	for _, pc := range frame.pieces {
		p.copyRange(pc.off, pc.size)
	}
	p.zeros(frame.size & 1)
	return nil
}

// stripWebP keeps only the chunks of an extended (VP8X) WebP that rendering
// needs, and a non-default orientation. Simple
// VP8/VP8L files with no trailing chunks or trailing bytes cannot carry
// metadata and are copied unchanged; non-VP8X files with trailing chunks or
// trailing bytes fail closed with ErrUnsupported.
func stripWebP(src io.ReaderAt, size int64) (*plan, error) {
	h, err := readAt(src, 0, 12, "webp header")
	if err != nil {
		return nil, err
	}
	end := 8 + int64(binary.LittleEndian.Uint32(h[4:8]))
	if end < 12 || end > size {
		return nil, malformed("webp riff size")
	}
	body := &plan{}
	var vp8x []byte
	orientation := 1
	exifSeen := false
	chunks := 0
	for off := int64(12); off < end; {
		if chunks++; chunks > maxChunks {
			return nil, malformed("webp has too many chunks")
		}
		ch, err := readAt(src, off, 8, "webp chunk")
		if err != nil {
			return nil, err
		}
		fourcc := string(ch[0:4])
		n := int64(binary.LittleEndian.Uint32(ch[4:8]))
		if n > end-off-8 {
			return nil, malformed("webp chunk out of bounds")
		}
		next := min(off+8+n+n&1, end)
		switch {
		case off == 12 && fourcc != "VP8X":
			if fourcc != "VP8 " && fourcc != "VP8L" {
				return nil, malformed("webp unexpected first chunk %q", fourcc)
			}
			if next < end || end < size {
				return nil, unsupported("webp non-VP8X has trailing data")
			}
			p := &plan{}
			p.copyRange(0, size)
			return p, nil
		case off == 12:
			if n < 10 {
				return nil, malformed("webp VP8X too short")
			}
			fields, err := readAt(src, off+8, 10, "webp VP8X")
			if err != nil {
				return nil, err
			}
			vp8x = append([]byte{'V', 'P', '8', 'X', 10, 0, 0, 0}, fields...)
		case fourcc == "EXIF":
			data, err := readAt(src, off+8, n, "webp EXIF")
			if err != nil {
				return nil, err
			}
			if !exifSeen {
				exifSeen = true
				if o := exifOrientation(bytes.TrimPrefix(data, []byte("Exif\x00\x00"))); o != 1 {
					orientation = o
					tiff := orientationTIFF(o)
					lit := append([]byte("EXIF"), binary.LittleEndian.AppendUint32(nil, uint32(len(tiff)))...) //nolint:gosec // G115: orientationTIFF is a fixed 26-byte block.
					body.literal(append(lit, tiff...))
				}
			}
		case fourcc == "ANMF":
			if err := stripWebPFrame(src, off+8, off+8+n, body, &chunks); err != nil {
				return nil, err
			}
		case webpKept[fourcc]:
			body.copyRange(off, next-off)
		}
		off = next
	}
	if vp8x == nil {
		return nil, malformed("webp without chunks")
	}
	vp8x[8] &^= webpFlagXMP | webpFlagEXIF
	if orientation != 1 {
		vp8x[8] |= webpFlagEXIF
	}
	riffSize := 4 + int64(len(vp8x)) + body.size
	if riffSize > math.MaxUint32 {
		return nil, malformed("webp too large")
	}
	riff := append([]byte("RIFF"), binary.LittleEndian.AppendUint32(nil, uint32(riffSize))...) //nolint:gosec // G115: riffSize is checked against MaxUint32 above.
	p := &plan{}
	p.literal(append(append(riff, "WEBP"...), vp8x...))
	p.pieces = append(p.pieces, body.pieces...)
	p.size += body.size
	return p, nil
}
