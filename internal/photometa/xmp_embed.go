package photometa

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
)

const (
	jpegXMPPrefix = "http://ns.adobe.com/xap/1.0/\x00"
	pngXMPKeyword = "XML:com.adobe.xmp"
	maxJPEGXMP    = 65533 - len(jpegXMPPrefix)
	// maxInflatedXMP bounds a compressed PNG packet.
	maxInflatedXMP = 16 << 20
)

// ErrUnsupportedFormat is returned when EmbedXMP or ExtractXMP is called on a
// byte stream that is not JPEG, PNG, or WebP.
var ErrUnsupportedFormat = errors.New("photometa: unsupported format for XMP embedding")

// ErrXMPTooLarge is returned when an XMP packet exceeds the container's single-segment limit.
var ErrXMPTooLarge = errors.New("photometa: XMP packet too large")

// EmbedXMP embeds or replaces an XMP metadata packet in a JPEG, PNG, or WebP
// image while preserving all pixel data and other metadata segments/chunks
// (such as EXIF and ICC profiles) untouched.
func EmbedXMP(src io.ReaderAt, size int64, xmpPacket []byte) ([]byte, error) {
	if size < 0 {
		return nil, malformed("negative size")
	}
	if len(xmpPacket) == 0 {
		return nil, errors.New("photometa: empty XMP packet")
	}
	head := make([]byte, 16)
	n, err := src.ReadAt(head, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	head = head[:n]
	switch {
	case bytes.HasPrefix(head, []byte{0xFF, 0xD8, 0xFF}):
		return embedXMPJPEG(src, size, xmpPacket)
	case bytes.HasPrefix(head, pngSignature):
		return embedXMPPNG(src, size, xmpPacket)
	case len(head) >= 12 && string(head[0:4]) == "RIFF" && string(head[8:12]) == "WEBP":
		return embedXMPWebP(src, size, xmpPacket)
	default:
		return nil, ErrUnsupportedFormat
	}
}

// EmbedXMPBytes is a convenience wrapper around EmbedXMP for in-memory buffers.
func EmbedXMPBytes(data, xmpPacket []byte) ([]byte, error) {
	return EmbedXMP(bytes.NewReader(data), int64(len(data)), xmpPacket)
}

// ExtractXMP reads an embedded XMP packet from a JPEG, PNG, or WebP image.
// It returns (nil, nil) if the image is valid and contains no XMP packet.
func ExtractXMP(src io.ReaderAt, size int64) ([]byte, error) {
	if size < 0 {
		return nil, malformed("negative size")
	}
	head := make([]byte, 16)
	n, err := src.ReadAt(head, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	head = head[:n]
	switch {
	case bytes.HasPrefix(head, []byte{0xFF, 0xD8, 0xFF}):
		return extractXMPJPEG(src, size)
	case bytes.HasPrefix(head, pngSignature):
		return extractXMPPNG(src, size)
	case len(head) >= 12 && string(head[0:4]) == "RIFF" && string(head[8:12]) == "WEBP":
		return extractXMPWebP(src, size)
	default:
		return nil, ErrUnsupportedFormat
	}
}

// ExtractXMPBytes is a convenience wrapper around ExtractXMP for in-memory buffers.
func ExtractXMPBytes(data []byte) ([]byte, error) {
	return ExtractXMP(bytes.NewReader(data), int64(len(data)))
}

func renderPlan(src io.ReaderAt, p *plan) ([]byte, error) {
	v := &View{src: src, pieces: p.pieces, size: p.size}
	out := make([]byte, p.size)
	if _, err := io.ReadFull(v, out); err != nil {
		return nil, err
	}
	return out, nil
}

func embedXMPJPEG(src io.ReaderAt, size int64, xmpPacket []byte) ([]byte, error) {
	if len(xmpPacket) > maxJPEGXMP {
		return nil, fmt.Errorf("%w: %d > %d", ErrXMPTooLarge, len(xmpPacket), maxJPEGXMP)
	}
	segLen := 2 + len(jpegXMPPrefix) + len(xmpPacket)
	xmpSeg := make([]byte, 0, 2+segLen)
	xmpSeg = append(xmpSeg, 0xFF, 0xE1)
	xmpSeg = binary.BigEndian.AppendUint16(xmpSeg, uint16(segLen)) //nolint:gosec // G115: segLen <= 65535 verified via maxJPEGXMP.
	xmpSeg = append(xmpSeg, jpegXMPPrefix...)
	xmpSeg = append(xmpSeg, xmpPacket...)

	c := &cursor{r: bufio.NewReaderSize(io.NewSectionReader(src, 0, size), 64<<10)}
	if _, err := c.read(2); err != nil {
		return nil, malformed("jpeg: no SOI")
	}
	out := []piece{{off: 0, size: 2}}
	insertAt := -1
	inserted := false
	for {
		b, err := c.byte()
		if err != nil || b != 0xFF {
			return nil, malformed("jpeg: expected marker")
		}
		m, err := c.byte()
		for err == nil && m == 0xFF {
			m, err = c.byte()
		}
		if err != nil {
			return nil, malformed("jpeg: truncated marker")
		}
		segStart := c.pos - 2

		if insertAt < 0 && m != 0xE0 {
			insertAt = len(out)
		}

		switch {
		case m == 0xD9:
			out = append(out, piece{off: segStart, size: 2})
			if segStart+2 < size {
				out = append(out, piece{off: segStart + 2, size: size - (segStart + 2)})
			}
			return finishJPEGXMP(src, out, insertAt, inserted, xmpSeg)
		case m == 0xD8:
			return nil, malformed("jpeg: nested SOI")
		case m == 0x01 || (m >= 0xD0 && m <= 0xD7):
			out = append(out, piece{off: segStart, size: 2})
			continue
		case m == 0xDA:
			// Start of Scan: keep SOS and the remainder of the file intact.
			out = append(out, piece{off: segStart, size: size - segStart})
			return finishJPEGXMP(src, out, insertAt, inserted, xmpSeg)
		}

		lb, err := c.read(2)
		if err != nil {
			return nil, malformed("jpeg: truncated length")
		}
		length := int(lb[0])<<8 | int(lb[1])
		if length < 2 {
			return nil, malformed("jpeg: bad segment length")
		}
		if m == 0xE1 {
			body, err := c.read(length - 2)
			if err != nil {
				return nil, malformed("jpeg: truncated APP1 segment")
			}
			if bytes.HasPrefix(body, []byte(jpegXMPPrefix)) {
				if !inserted {
					out = append(out, piece{lit: xmpSeg, size: int64(len(xmpSeg))})
					inserted = true
				}
				continue
			}
			out = append(out, piece{off: segStart, size: int64(2 + length)})
			// Prefer inserting XMP right after Exif APP1 if no XMP existed yet.
			if bytes.HasPrefix(body, []byte("Exif\x00\x00")) {
				insertAt = len(out)
			}
			continue
		}
		if err := c.skip(length - 2); err != nil {
			return nil, malformed("jpeg: truncated segment")
		}
		out = append(out, piece{off: segStart, size: int64(2 + length)})
	}
}

func finishJPEGXMP(src io.ReaderAt, out []piece, insertAt int, inserted bool, xmpSeg []byte) ([]byte, error) {
	if !inserted {
		if insertAt < 0 || insertAt > len(out) {
			insertAt = len(out)
		}
		out = append(out[:insertAt], append([]piece{{lit: xmpSeg, size: int64(len(xmpSeg))}}, out[insertAt:]...)...)
	}
	p := &plan{}
	for _, pc := range out {
		if pc.lit != nil {
			p.literal(pc.lit)
		} else {
			p.copyRange(pc.off, pc.size)
		}
	}
	return renderPlan(src, p)
}

func extractXMPJPEG(src io.ReaderAt, size int64) ([]byte, error) {
	c := &cursor{r: bufio.NewReaderSize(io.NewSectionReader(src, 0, size), 64<<10)}
	if _, err := c.read(2); err != nil {
		return nil, malformed("jpeg: no SOI")
	}
	for {
		b, err := c.byte()
		if err != nil || b != 0xFF {
			return nil, malformed("jpeg: expected marker")
		}
		m, err := c.byte()
		for err == nil && m == 0xFF {
			m, err = c.byte()
		}
		if err != nil {
			return nil, malformed("jpeg: truncated marker")
		}
		switch {
		case m == 0xD9 || m == 0xDA:
			return nil, nil
		case m == 0xD8:
			return nil, malformed("jpeg: nested SOI")
		case m == 0x01 || (m >= 0xD0 && m <= 0xD7):
			continue
		}
		lb, err := c.read(2)
		if err != nil {
			return nil, malformed("jpeg: truncated length")
		}
		length := int(lb[0])<<8 | int(lb[1])
		if length < 2 {
			return nil, malformed("jpeg: bad segment length")
		}
		if m == 0xE1 {
			body, err := c.read(length - 2)
			if err != nil {
				return nil, malformed("jpeg: truncated APP1 segment")
			}
			if bytes.HasPrefix(body, []byte(jpegXMPPrefix)) {
				return append([]byte(nil), body[len(jpegXMPPrefix):]...), nil
			}
			continue
		}
		if err := c.skip(length - 2); err != nil {
			return nil, malformed("jpeg: truncated segment")
		}
	}
}

func buildPNGXMPChunk(xmpPacket []byte) ([]byte, error) {
	// iTXt format: Keyword\0 + CompressionFlag(0) + CompressionMethod(0) + LanguageTag\0 + TranslatedKeyword\0 + Text
	payload := make([]byte, 0, len(pngXMPKeyword)+5+len(xmpPacket))
	payload = append(payload, pngXMPKeyword...)
	payload = append(payload, 0, 0, 0, 0, 0)
	payload = append(payload, xmpPacket...)
	if len(payload) > math.MaxInt32 {
		return nil, ErrXMPTooLarge
	}
	return pngChunk("iTXt", payload), nil
}

func isPNGXMPChunk(data []byte) bool {
	return bytes.HasPrefix(data, []byte(pngXMPKeyword+"\x00"))
}

// pngXMPPacket returns the packet of an XMP iTXt chunk, inflating a compressed
// one. A packet it cannot read is an error, never an empty packet: a caller
// that rewrites the image would drop every field in it.
func pngXMPPacket(data []byte) ([]byte, error) {
	rest := data[len(pngXMPKeyword)+1:]
	if len(rest) < 2 {
		return nil, malformed("png XMP chunk too short")
	}
	// compression flag (1) + compression method (1) + lang\0 + translated\0
	compressed, method := rest[0], rest[1]
	fields := bytes.SplitN(rest[2:], []byte{0}, 3)
	if len(fields) != 3 {
		return nil, malformed("png XMP chunk header")
	}
	text := fields[2]
	if compressed == 0 {
		return bytes.Clone(text), nil
	}
	if compressed != 1 || method != 0 {
		return nil, malformed("png XMP compression %d method %d", compressed, method)
	}
	zr, err := zlib.NewReader(bytes.NewReader(text))
	if err != nil {
		return nil, malformed("png XMP compressed text: %v", err)
	}
	packet, err := io.ReadAll(io.LimitReader(zr, maxInflatedXMP+1))
	if err != nil {
		return nil, malformed("png XMP compressed text: %v", err)
	}
	if len(packet) > maxInflatedXMP {
		return nil, ErrXMPTooLarge
	}
	return packet, nil
}

func embedXMPPNG(src io.ReaderAt, size int64, xmpPacket []byte) ([]byte, error) {
	xmpChunk, err := buildPNGXMPChunk(xmpPacket)
	if err != nil {
		return nil, err
	}
	p := &plan{}
	p.copyRange(0, int64(len(pngSignature)))
	off := int64(len(pngSignature))
	inserted := false
	for {
		h, err := readAt(src, off, 8, "png chunk")
		if err != nil {
			return nil, err
		}
		n := int64(binary.BigEndian.Uint32(h[0:4]))
		typ := string(h[4:8])
		end := off + 12 + n
		if n > 1<<31-1 || end > size {
			return nil, malformed("png chunk out of bounds")
		}
		switch typ {
		case "IHDR":
			p.copyRange(off, end-off)
			if !inserted {
				p.literal(xmpChunk)
				inserted = true
			}
		case "iTXt":
			data, err := readAt(src, off+8, n, "png iTXt")
			if err != nil {
				return nil, err
			}
			if isPNGXMPChunk(data) {
				if !inserted {
					p.literal(xmpChunk)
					inserted = true
				}
			} else {
				p.copyRange(off, end-off)
			}
		case "IEND":
			if !inserted {
				p.literal(xmpChunk)
				inserted = true
			}
			p.copyRange(off, end-off)
			return renderPlan(src, p)
		default:
			p.copyRange(off, end-off)
		}
		off = end
	}
}

func extractXMPPNG(src io.ReaderAt, size int64) ([]byte, error) {
	off := int64(len(pngSignature))
	for {
		h, err := readAt(src, off, 8, "png chunk")
		if err != nil {
			return nil, err
		}
		n := int64(binary.BigEndian.Uint32(h[0:4]))
		typ := string(h[4:8])
		end := off + 12 + n
		if n > 1<<31-1 || end > size {
			return nil, malformed("png chunk out of bounds")
		}
		if typ == "iTXt" {
			data, err := readAt(src, off+8, n, "png iTXt")
			if err != nil {
				return nil, err
			}
			if isPNGXMPChunk(data) {
				return pngXMPPacket(data)
			}
		}
		if typ == "IEND" {
			return nil, nil
		}
		off = end
	}
}

func buildWebPXMPChunk(xmpPacket []byte) ([]byte, error) {
	if uint64(len(xmpPacket)) > math.MaxUint32 {
		return nil, ErrXMPTooLarge
	}
	b := make([]byte, 0, 8+len(xmpPacket)+1)
	b = append(b, "XMP "...)
	b = binary.LittleEndian.AppendUint32(b, uint32(len(xmpPacket))) //nolint:gosec // G115: bounds-checked above.
	b = append(b, xmpPacket...)
	if len(xmpPacket)&1 == 1 {
		b = append(b, 0)
	}
	return b, nil
}

// webpSimpleHeader extracts (width, height, alpha) from a simple VP8 or VP8L bitstream chunk
// so a simple WebP can be safely promoted to VP8X when embedding XMP.
func webpSimpleHeader(fourcc string, payload []byte) (int, int, bool, error) {
	switch fourcc {
	case "VP8 ":
		// Keyframe header: 3-byte frame tag + 3-byte start code 9d 01 2a + 2-byte width + 2-byte height.
		if len(payload) < 10 || payload[3] != 0x9D || payload[4] != 0x01 || payload[5] != 0x2A {
			return 0, 0, false, malformed("webp VP8 keyframe header")
		}
		w := int(binary.LittleEndian.Uint16(payload[6:8])) & 0x3FFF
		h := int(binary.LittleEndian.Uint16(payload[8:10])) & 0x3FFF
		if w == 0 || h == 0 {
			return 0, 0, false, malformed("webp VP8 zero dimension")
		}
		return w, h, false, nil
	case "VP8L":
		// Signature byte 0x2F, then 14-bit (width-1), 14-bit (height-1) and the alpha_is_used bit.
		if len(payload) < 5 || payload[0] != 0x2F {
			return 0, 0, false, malformed("webp VP8L header")
		}
		bits := binary.LittleEndian.Uint32(payload[1:5])
		w := int(bits&0x3FFF) + 1
		h := int((bits>>14)&0x3FFF) + 1
		return w, h, bits>>28&1 == 1, nil
	default:
		return 0, 0, false, malformed("webp unexpected first chunk %q", fourcc)
	}
}

func embedXMPWebP(src io.ReaderAt, size int64, xmpPacket []byte) ([]byte, error) {
	xmpChunk, err := buildWebPXMPChunk(xmpPacket)
	if err != nil {
		return nil, err
	}
	h, err := readAt(src, 0, 12, "webp header")
	if err != nil {
		return nil, err
	}
	end := 8 + int64(binary.LittleEndian.Uint32(h[4:8]))
	if end > size {
		return nil, malformed("webp riff size")
	}
	body := &plan{}
	var vp8x []byte
	replaced := false
	for off := int64(12); off < end; {
		ch, err := readAt(src, off, 8, "webp chunk")
		if err != nil {
			return nil, err
		}
		fourcc := string(ch[0:4])
		n := int64(binary.LittleEndian.Uint32(ch[4:8]))
		next := off + 8 + n + n&1
		if off+8+n > end {
			return nil, malformed("webp chunk out of bounds")
		}
		next = min(next, end)
		switch {
		case off == 12 && fourcc != "VP8X":
			// Promote simple VP8/VP8L to VP8X so XMP chunk is valid per WebP spec.
			probeLen := min(n, int64(16))
			payload, err := readAt(src, off+8, probeLen, "webp bitstream header")
			if err != nil {
				return nil, err
			}
			w, ht, alpha, err := webpSimpleHeader(fourcc, payload)
			if err != nil {
				return nil, err
			}
			vp8x = make([]byte, 18)
			copy(vp8x[0:4], "VP8X")
			binary.LittleEndian.PutUint32(vp8x[4:8], 10)
			vp8x[8] = webpFlagXMP
			if alpha {
				vp8x[8] |= webpFlagAlpha
			}
			wm1 := uint32(w - 1)  //nolint:gosec // G115: w >= 1 verified in webpSimpleHeader.
			hm1 := uint32(ht - 1) //nolint:gosec // G115: ht >= 1 verified in webpSimpleHeader.
			var dim [4]byte
			binary.LittleEndian.PutUint32(dim[:], wm1)
			copy(vp8x[12:15], dim[:3])
			binary.LittleEndian.PutUint32(dim[:], hm1)
			copy(vp8x[15:18], dim[:3])
			body.copyRange(off, next-off)
		case off == 12:
			if n < 10 {
				return nil, malformed("webp VP8X too short")
			}
			vp8x, err = readAt(src, off, next-off, "webp VP8X")
			if err != nil {
				return nil, err
			}
		case fourcc == "XMP ":
			if !replaced {
				body.literal(xmpChunk)
				replaced = true
			}
		default:
			body.copyRange(off, next-off)
		}
		off = next
	}
	if vp8x == nil {
		return nil, malformed("webp without chunks")
	}
	if !replaced {
		body.literal(xmpChunk)
	}
	vp8x[8] |= webpFlagXMP
	riffSize := 4 + int64(len(vp8x)) + body.size
	if riffSize > math.MaxUint32 {
		return nil, malformed("webp too large")
	}
	riff := append([]byte("RIFF"), binary.LittleEndian.AppendUint32(nil, uint32(riffSize))...) //nolint:gosec // G115: checked above.
	p := &plan{}
	p.literal(append(append(riff, "WEBP"...), vp8x...))
	p.pieces = append(p.pieces, body.pieces...)
	p.size += body.size
	return renderPlan(src, p)
}

func extractXMPWebP(src io.ReaderAt, size int64) ([]byte, error) {
	h, err := readAt(src, 0, 12, "webp header")
	if err != nil {
		return nil, err
	}
	end := 8 + int64(binary.LittleEndian.Uint32(h[4:8]))
	if end > size {
		return nil, malformed("webp riff size")
	}
	for off := int64(12); off < end; {
		ch, err := readAt(src, off, 8, "webp chunk")
		if err != nil {
			return nil, err
		}
		fourcc := string(ch[0:4])
		n := int64(binary.LittleEndian.Uint32(ch[4:8]))
		next := off + 8 + n + n&1
		if off+8+n > end {
			return nil, malformed("webp chunk out of bounds")
		}
		next = min(next, end)
		if fourcc == "XMP " {
			return readAt(src, off+8, n, "webp XMP")
		}
		off = next
	}
	return nil, nil
}
