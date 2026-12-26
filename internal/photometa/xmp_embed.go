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
	"slices"
)

const (
	jpegXMPPrefix = "http://ns.adobe.com/xap/1.0/\x00"
	pngXMPKeyword = "XML:com.adobe.xmp"
	maxJPEGXMP    = 65533 - len(jpegXMPPrefix)
	// maxInflatedXMP bounds a packet that a PNG or a WebP holds.
	maxInflatedXMP = 16 << 20
	// maxImageParts bounds the segments or chunks of an image. A large PNG has
	// a chunk for every few KiB.
	maxImageParts = 1 << 20
)

// ErrUnsupportedFormat is returned when EmbedXMP or ExtractXMP is called on a
// byte stream that is not JPEG, PNG, or WebP.
var ErrUnsupportedFormat = errors.New("photometa: unsupported format for XMP embedding")

// ErrXMPTooLarge is returned when an XMP packet exceeds the container's single-segment limit.
var ErrXMPTooLarge = errors.New("photometa: XMP packet too large")

// ErrXMPRefused is returned for an image that cannot take an XMP packet without
// losing other metadata.
var ErrXMPRefused = errors.New("photometa: the image cannot take XMP safely")

// EmbedXMP embeds or replaces an XMP metadata packet in a JPEG, PNG, or WebP
// image while preserving all pixel data and other metadata segments/chunks
// (such as EXIF and ICC profiles) untouched. An empty packet removes the one
// that the image has.
func EmbedXMP(src io.ReaderAt, size int64, xmpPacket []byte) ([]byte, error) {
	if size < 0 {
		return nil, malformed("negative size")
	}
	data := make([]byte, size)
	if n, err := src.ReadAt(data, 0); err != nil && (!errors.Is(err, io.EOF) || int64(n) < size) {
		return nil, err
	}
	return EmbedXMPBytes(data, xmpPacket)
}

// EmbedXMPBytes is EmbedXMP for in-memory buffers.
func EmbedXMPBytes(data, xmpPacket []byte) ([]byte, error) {
	var part []byte
	if len(xmpPacket) > 0 {
		var err error
		if part, err = buildXMPPart(data, xmpPacket); err != nil {
			return nil, err
		}
	}
	return ReplaceXMPPart(data, part)
}

// XMPPart returns the segment or chunk that holds the XMP packet of an image, or
// nil for an image without one.
func XMPPart(data []byte) ([]byte, error) {
	parts, err := splitImage(data)
	if err != nil {
		return nil, err
	}
	if i := slices.IndexFunc(parts, imagePart.isXMP); i >= 0 {
		return slices.Clone(parts[i].raw), nil
	}
	return nil, nil
}

// ReplaceXMPPart puts chunk, which XMPPart returned for the same image, in the
// place of the XMP packet that the image has now.
func ReplaceXMPPart(data, chunk []byte) ([]byte, error) {
	parts, err := splitImage(data)
	if err != nil {
		return nil, err
	}
	old := slices.IndexFunc(parts, imagePart.isXMP)
	if old >= 0 && slices.ContainsFunc(parts[old+1:], imagePart.isXMP) {
		return nil, fmt.Errorf("%w: it has more than one XMP packet", ErrXMPRefused)
	}
	others := slices.DeleteFunc(slices.Clone(parts), imagePart.isXMP)
	if isWebP(data) {
		if others, err = setWebPXMPFlag(others, len(chunk) > 0); err != nil {
			return nil, err
		}
	}
	at := old
	if old < 0 {
		at = xmpInsertAt(others)
	} else if extra := len(others) - (len(parts) - 1); extra != 0 {
		at += extra // a VP8X chunk came or went in front of it
	}
	at = min(at, len(others))
	var out []byte
	for _, part := range others[:at] {
		out = append(out, part.raw...)
	}
	if isWebP(data) && len(chunk) > 0 && len(out)&1 == 1 {
		return nil, fmt.Errorf("%w: its last chunk lacks a padding byte", ErrXMPRefused)
	}
	out = append(out, chunk...)
	for _, part := range others[at:] {
		out = append(out, part.raw...)
	}
	if isWebP(data) {
		size := len(out) - 8
		if last := others[len(others)-1]; last.kind == partRest {
			size -= len(last.raw)
		}
		if uint64(size) > math.MaxUint32 { //nolint:gosec // G115: a length is not negative.
			return nil, malformed("webp too large")
		}
		binary.LittleEndian.PutUint32(out[4:8], uint32(size)) //nolint:gosec // G115: checked above.
	}
	if err := moveJPEGImages(data, out); err != nil {
		return nil, err
	}
	if err := verifyOnlyXMPChanged(data, others, out, chunk); err != nil {
		return nil, err
	}
	return out, nil
}

// verifyOnlyXMPChanged reads a written image again and refuses every difference
// but the XMP part, the file size in the header, the WebP header chunk that
// setWebPXMPFlag made for others, and the place of further images in an MPF index.
func verifyOnlyXMPChanged(data []byte, others []imagePart, out, chunk []byte) error {
	if err := verifyJPEGImages(data, out); err != nil {
		return err
	}
	parts, err := splitImage(out)
	if err == nil {
		var written []byte
		if i := slices.IndexFunc(parts, imagePart.isXMP); i >= 0 {
			written = parts[i].raw
		}
		if bytes.Equal(written, chunk) && slices.EqualFunc(others, slices.DeleteFunc(parts, imagePart.isXMP), func(a, b imagePart) bool {
			// The header holds the file size.
			switch {
			case a.kind != b.kind || len(a.raw) != len(b.raw):
				return false
			case a.kind == partHeader:
				return !isWebP(out) || bytes.Equal(a.raw[:4], b.raw[:4]) && bytes.Equal(a.raw[8:], b.raw[8:])
			case a.id == mpfID:
				return bytes.Equal(withoutMPFPlaces(a.raw), withoutMPFPlaces(b.raw))
			}
			return bytes.Equal(a.raw, b.raw)
		}) {
			return nil
		}
	}
	return fmt.Errorf("%w: the write would change more than XMP", ErrXMPRefused)
}

// imagePart is one segment or chunk of an image, or what precedes the first or
// follows the last. The parts of an image join to its bytes.
type imagePart struct {
	kind partKind
	id   string
	raw  []byte
}

type partKind int

const (
	partHeader partKind = iota
	partSegment
	partPNGChunk
	partWebPChunk
	partXMP
	partRest // the image data of a JPEG, and data after the image
)

func (p imagePart) isXMP() bool { return p.kind == partXMP }

func isWebP(data []byte) bool {
	return len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP"
}

func splitImage(data []byte) ([]imagePart, error) {
	switch {
	case bytes.HasPrefix(data, []byte{0xFF, 0xD8, 0xFF}):
		return splitJPEG(data)
	case bytes.HasPrefix(data, pngSignature):
		return splitPNG(data)
	case isWebP(data):
		return splitWebP(data)
	default:
		return nil, ErrUnsupportedFormat
	}
}

func splitJPEG(data []byte) ([]imagePart, error) {
	parts := []imagePart{{kind: partHeader, raw: data[:2]}}
	for off := 2; ; {
		start := off
		for off < len(data) && data[off] == 0xFF {
			off++
		}
		if off == start {
			return nil, malformed("jpeg: expected marker")
		}
		if off == len(data) {
			return nil, malformed("jpeg: truncated marker")
		}
		m := data[off]
		off++
		switch {
		case m == 0xD8:
			return nil, malformed("jpeg: nested SOI")
		case m == 0xD9 || m == 0xDA: // The image data is not split.
			return append(parts, imagePart{kind: partRest, raw: data[start:]}), nil
		case m == 0x01 || (m >= 0xD0 && m <= 0xD7):
			if len(parts) == maxImageParts {
				return nil, malformed("jpeg: too many markers")
			}
			parts = append(parts, imagePart{kind: partSegment, raw: data[start:off]})
			continue
		}
		if len(data)-off < 2 {
			return nil, malformed("jpeg: truncated length")
		}
		length := int(binary.BigEndian.Uint16(data[off:]))
		if length < 2 {
			return nil, malformed("jpeg: bad segment length")
		}
		if length > len(data)-off {
			return nil, malformed("jpeg: truncated segment")
		}
		part := imagePart{kind: partSegment, raw: data[start : off+length]}
		switch body := data[off+2 : off+length]; {
		case m == 0xE0:
			part.id = "APP0"
		case m == 0xE1 && bytes.HasPrefix(body, []byte(jpegXMPPrefix)):
			part.kind = partXMP
		case m == 0xE1 && bytes.HasPrefix(body, []byte("Exif\x00\x00")):
			part.id = "Exif"
		case m == 0xE2 && bytes.HasPrefix(body, []byte(mpfID)):
			part.id = mpfID
		}
		if len(parts) == maxImageParts {
			return nil, malformed("jpeg: too many segments")
		}
		parts = append(parts, part)
		off += length
	}
}

func splitPNG(data []byte) ([]imagePart, error) {
	off := len(pngSignature)
	parts := []imagePart{{kind: partHeader, raw: data[:off]}}
	for {
		if len(data)-off < 12 {
			return nil, malformed("png chunk truncated")
		}
		n := int64(binary.BigEndian.Uint32(data[off:]))
		if n > int64(len(data)-off-12) {
			return nil, malformed("png chunk out of bounds")
		}
		end := off + 12 + int(n)
		part := imagePart{kind: partPNGChunk, id: string(data[off+4 : off+8]), raw: data[off:end]}
		if part.id == "iTXt" && isPNGXMPChunk(data[off+8:end-4]) {
			part.kind = partXMP
		}
		if len(parts) == maxImageParts {
			return nil, malformed("png: too many chunks")
		}
		parts = append(parts, part)
		if off = end; part.id == "IEND" {
			return append(parts, imagePart{kind: partRest, raw: data[off:]}), nil
		}
	}
}

func splitWebP(data []byte) ([]imagePart, error) {
	end := 8 + int64(binary.LittleEndian.Uint32(data[4:8]))
	if end > int64(len(data)) {
		return nil, malformed("webp riff size")
	}
	parts := []imagePart{{kind: partHeader, raw: data[:12]}}
	for off := int64(12); off < end; {
		if end-off < 8 {
			return nil, malformed("webp chunk truncated")
		}
		n := int64(binary.LittleEndian.Uint32(data[off+4:]))
		if off+8+n > end {
			return nil, malformed("webp chunk out of bounds")
		}
		next := min(off+8+n+n&1, end)
		part := imagePart{kind: partWebPChunk, id: string(data[off : off+4]), raw: data[off:next]}
		if part.id == "XMP " {
			part.kind = partXMP
		}
		if len(parts) == maxImageParts {
			return nil, malformed("webp: too many chunks")
		}
		parts = append(parts, part)
		off = next
	}
	if len(parts) == 1 {
		return nil, malformed("webp without chunks")
	}
	return append(parts, imagePart{kind: partRest, raw: data[end:]}), nil
}

// xmpInsertAt returns where a new packet goes: after the Exif segment or the
// APP0 segments of a JPEG, after the header chunk of a PNG, and at the end of a
// WebP.
func xmpInsertAt(parts []imagePart) int {
	switch parts[1].kind {
	case partPNGChunk:
		return 2
	case partWebPChunk:
		return len(parts) - 1
	}
	if exif := slices.IndexFunc(parts, func(p imagePart) bool { return p.id == "Exif" }); exif >= 0 {
		return exif + 1
	}
	at := 1
	for parts[at].id == "APP0" {
		at++
	}
	return at
}

func buildXMPPart(data, xmpPacket []byte) ([]byte, error) {
	switch {
	case isWebP(data):
		return buildWebPXMPChunk(xmpPacket)
	case bytes.HasPrefix(data, pngSignature):
		return buildPNGXMPChunk(xmpPacket)
	}
	if len(xmpPacket) > maxJPEGXMP {
		return nil, fmt.Errorf("%w: %d > %d", ErrXMPTooLarge, len(xmpPacket), maxJPEGXMP)
	}
	segment := binary.BigEndian.AppendUint16([]byte{0xFF, 0xE1}, uint16(2+len(jpegXMPPrefix)+len(xmpPacket))) //nolint:gosec // G115: checked via maxJPEGXMP.
	return append(append(segment, jpegXMPPrefix...), xmpPacket...), nil
}

// setWebPXMPFlag sets the flag that says that a WebP has XMP. Only an extended
// WebP has flags, so a simple one becomes extended, and simple again without.
func setWebPXMPFlag(parts []imagePart, xmp bool) ([]imagePart, error) {
	first := parts[1]
	if first.kind != partWebPChunk {
		return nil, malformed("webp without an image")
	}
	if first.id != "VP8X" {
		vp8x, err := webpExtendedHeader(first.raw)
		if err != nil {
			return nil, err
		}
		if !xmp {
			return parts, nil
		}
		vp8x[8] |= webpFlagXMP
		return slices.Insert(parts, 1, imagePart{kind: partWebPChunk, id: "VP8X", raw: vp8x}), nil
	}
	if len(first.raw) < 18 {
		return nil, malformed("webp VP8X too short")
	}
	raw := slices.Clone(first.raw)
	if raw[8] |= webpFlagXMP; !xmp {
		raw[8] &^= webpFlagXMP
		if len(parts) == 4 { // header, VP8X, one chunk, rest
			if vp8x, err := webpExtendedHeader(parts[2].raw); err == nil && bytes.Equal(vp8x, raw) {
				return slices.Delete(parts, 1, 2), nil
			}
		}
	}
	parts[1].raw = raw
	return parts, nil
}

// webpExtendedHeader returns the VP8X chunk that describes a simple WebP.
func webpExtendedHeader(image []byte) ([]byte, error) {
	w, h, alpha, err := webpSimpleHeader(string(image[:4]), image[8:])
	if err != nil {
		return nil, err
	}
	vp8x := make([]byte, 18)
	copy(vp8x, "VP8X\x0a")
	if alpha {
		vp8x[8] = webpFlagAlpha
	}
	binary.LittleEndian.PutUint16(vp8x[12:], uint16(w-1)) //nolint:gosec // G115: at most 14 bits.
	binary.LittleEndian.PutUint16(vp8x[15:], uint16(h-1)) //nolint:gosec // G115: at most 14 bits.
	return vp8x, nil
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
	if len(text) > maxInflatedXMP {
		return nil, ErrXMPTooLarge
	}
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
			if n > maxInflatedXMP {
				return nil, ErrXMPTooLarge
			}
			return readAt(src, off+8, n, "webp XMP")
		}
		off = next
	}
	return nil, nil
}
