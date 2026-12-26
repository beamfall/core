package photometa

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
)

// section reads [off,hi) of src, and counts the bytes it was asked to fetch.
type section struct {
	src     io.ReaderAt
	off, hi int64
	fetched int64
}

func (s *section) Read(p []byte) (int, error) {
	if s.off >= s.hi {
		return 0, io.EOF
	}
	p = p[:min(int64(len(p)), s.hi-s.off)]
	s.fetched += int64(len(p))
	n, err := s.src.ReadAt(p, s.off)
	s.off += int64(n)
	if n == len(p) {
		err = nil
	}
	return n, err
}

// cursor is a sequential byte reader that tracks its offset from where it
// started. It can be reset and used again without allocating.
type cursor struct {
	r    *bufio.Reader
	from section
	pos  int64
	buf  []byte
}

func newCursor(src io.ReaderAt, lo, hi int64, buffer int) *cursor {
	c := &cursor{buf: make([]byte, 512)}
	c.r = bufio.NewReaderSize(&c.from, buffer)
	c.reset(src, lo, hi)
	return c
}

func (c *cursor) reset(src io.ReaderAt, lo, hi int64) {
	c.from, c.pos = section{src: src, off: lo, hi: hi}, 0
	c.r.Reset(&c.from)
}

func (c *cursor) byte() (byte, error) {
	b, err := c.r.ReadByte()
	if err == nil {
		c.pos++
	}
	return b, err
}

// read returns the next n bytes, which stay valid until the next read.
func (c *cursor) read(n int) ([]byte, error) {
	if n > cap(c.buf) {
		c.buf = make([]byte, n)
	}
	b := c.buf[:n]
	got, err := io.ReadFull(c.r, b)
	c.pos += int64(got)
	return b, err
}

func (c *cursor) skip(n int) error {
	got, err := c.r.Discard(n)
	c.pos += int64(got)
	return err
}

// skipPast consumes everything up to and including the next b.
func (c *cursor) skipPast(b byte) error {
	for {
		got, err := c.r.ReadSlice(b)
		c.pos += int64(len(got))
		if !errors.Is(err, bufio.ErrBufferFull) {
			return err
		}
	}
}

// markerCode reads the code after a marker's first 0xFF, past any fill bytes.
func (c *cursor) markerCode() (byte, error) {
	m, err := c.byte()
	for err == nil && m == 0xFF {
		m, err = c.byte()
	}
	return m, err
}

// scanMarker skips entropy-coded data up to the marker that ends it.
func (c *cursor) scanMarker() (byte, error) {
	for {
		err := c.skipPast(0xFF)
		if err == nil {
			var m byte
			if m, err = c.markerCode(); err == nil {
				if m == 0x00 || (m >= 0xD0 && m <= 0xD7) {
					continue
				}
				return m, nil
			}
		}
		if errors.Is(err, io.EOF) {
			return 0, errNoEOI
		}
		return 0, err
	}
}

// nextField reports whether another JPEG follows, and skips the padding up to it.
func (c *cursor) nextField() (bool, error) {
	for {
		next, err := c.r.Peek(2)
		switch {
		case len(next) == 2 && next[0] == 0xFF && next[1] == 0xD8:
			return true, nil
		case len(next) > 0 && (next[0] == 0 || next[0] == 0xFF):
			_, _ = c.byte()
		case err == nil || errors.Is(err, io.EOF):
			return false, nil
		default:
			return false, err
		}
	}
}

// errNoEOI reports entropy-coded data that runs to the end of the input.
var errNoEOI = malformed("jpeg: missing EOI")

var errNoSOI = malformed("jpeg: no SOI")

// jpegPart is one run of a JPEG after its SOI, at offsets counted from the SOI:
// a marker with its payload, or entropy-coded data (marker 0). body holds what
// jpegBodyBytes asks for of the payload, and is only valid during the call.
type jpegPart struct {
	marker byte
	span
	body []byte
}

// payload is the length of the segment after its marker and length.
func (p jpegPart) payload() int { return int(p.hi-p.lo) - 4 }

// isJPEGMetadata reports whether a segment is one that decoding does not need:
// APPn, COM and the reserved markers no decoder knows.
func isJPEGMetadata(marker byte) bool {
	switch {
	case marker >= 0xC0 && marker <= 0xDF, marker == 0xF7, marker == 0xF8:
		return marker == 0xC8
	}
	return true
}

const (
	iccChunkHeader = 14 // the name, and the number and count of the chunk
	iccHeader      = 128
)

// jpegBodyBytes is how much of the payload of a segment has to be read.
func jpegBodyBytes(marker byte, payload int) int {
	switch marker {
	case 0xE1:
		return payload
	case 0xE0, 0xE2, 0xEE:
		return min(payload, iccChunkHeader+iccHeader)
	case 0xC4, 0xDB:
		return min(payload, 4<<10)
	}
	return min(payload, 6)
}

// jpegKeeper decides what stays of the segments of one image.
type jpegKeeper struct{ icc, iccCount byte }

// keep returns how much of the payload of a segment survives, or -1 when the
// segment is dropped. JFIF and Adobe hold only their own fields, and a segment
// that decoding needs only those that its standard gives it.
func (k *jpegKeeper) keep(part jpegPart) int {
	body, n := part.body, part.payload()
	switch part.marker {
	case 0xE0:
		if len(body) >= 14 && bytes.HasPrefix(body, []byte("JFIF\x00")) {
			return min(n, 14+3*int(body[12])*int(body[13]))
		}
	case 0xEE:
		if len(body) >= 12 && bytes.HasPrefix(body, []byte("Adobe")) {
			return 12
		}
	case 0xE2:
		if k.keepICC(body) {
			return n
		}
	case 0xDC, 0xDD: // number of lines, restart interval
		return min(n, 2)
	case 0xDF: // expansion of a reference
		return min(n, 1)
	case 0xF8: // JPEG-LS thresholds, or a table of unknown size
		if n > 0 && body[0] == 1 {
			return min(n, 11)
		}
		return n
	case 0xDA:
		if n > 0 {
			return min(n, 4+2*int(body[0]))
		}
	case 0xDB:
		return quantisationBytes(body, n)
	case 0xC4:
		return huffmanBytes(body, n)
	case 0xCC: // arithmetic conditioning
		return min(n, 2*2*16)
	default:
		if isJPEGMetadata(part.marker) {
			return -1
		}
		if n >= 6 { // a frame header
			return min(n, 6+3*int(body[5]))
		}
	}
	if isJPEGMetadata(part.marker) {
		return -1
	}
	return n
}

// isICC reports whether a colour profile opens with its header.
func isICC(b []byte) bool { return len(b) >= iccHeader && string(b[36:40]) == "acsp" }

// keepICC accepts the chunks of a colour profile in order, if the first of them
// opens like a profile.
func (k *jpegKeeper) keepICC(body []byte) bool {
	if len(body) < iccChunkHeader || !bytes.HasPrefix(body, []byte("ICC_PROFILE\x00")) {
		return false
	}
	number, count := body[12], body[13]
	if number == 0 || number > count || number != k.icc+1 || number > 1 && count != k.iccCount {
		return false
	}
	if number == 1 && !isICC(body[iccChunkHeader:]) {
		return false
	}
	k.icc, k.iccCount = number, count
	return true
}

// quantisationBytes is how many of the n bytes of a DQT segment are whole
// tables. One that does not parse is left to the decoder.
func quantisationBytes(body []byte, n int) int {
	at := 0
	for at < len(body) && body[at]&0xF <= 3 && body[at]>>4 <= 1 {
		size := 1 + 64*(1+int(body[at]>>4))
		if at+size > n {
			break
		}
		at += size
	}
	return trimmed(at, n)
}

// huffmanBytes is the same for a DHT segment.
func huffmanBytes(body []byte, n int) int {
	at := 0
	for at+17 <= len(body) && body[at]&0xF <= 3 && body[at]>>4 <= 1 {
		size := 17
		for _, codes := range body[at+1 : at+17] {
			size += int(codes)
		}
		if at+size > n {
			break
		}
		at += size
	}
	return trimmed(at, n)
}

func trimmed(at, n int) int {
	if at == 0 {
		return n
	}
	return at
}

// walkJPEG calls fn for every part of the image at c, up to and including its
// EOI. Entropy-coded data that never ends is reported as errNoEOI.
func walkJPEG(c *cursor, fn func(jpegPart) error) error {
	if soi, err := c.read(2); err != nil || soi[0] != 0xFF || soi[1] != 0xD8 {
		return errNoSOI
	}
	inScan := false
	for {
		var marker byte
		if inScan {
			start := c.pos
			m, err := c.scanMarker()
			if err != nil {
				return err
			}
			if err := fn(jpegPart{span: span{start, c.pos - 2}}); err != nil {
				return err
			}
			marker, inScan = m, false
		} else {
			b, err := c.byte()
			if err != nil || b != 0xFF {
				return malformed("jpeg: expected marker")
			}
			if marker, err = c.markerCode(); err != nil {
				return malformed("jpeg: truncated marker")
			}
		}
		part := jpegPart{marker: marker, span: span{c.pos - 2, c.pos}}
		switch {
		case marker == 0xD9:
			return fn(part)
		case marker == 0xD8:
			return malformed("jpeg: nested SOI")
		case marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7):
			if err := fn(part); err != nil {
				return err
			}
			continue
		}
		lb, err := c.read(2)
		if err != nil {
			return malformed("jpeg: truncated length")
		}
		length := int(lb[0])<<8 | int(lb[1])
		if length < 2 {
			return malformed("jpeg: bad segment length")
		}
		wanted := jpegBodyBytes(marker, length-2)
		if part.body, err = c.read(wanted); err == nil {
			err = c.skip(length - 2 - wanted)
		}
		if err != nil {
			return malformed("jpeg: truncated segment")
		}
		part.hi = c.pos
		if err := fn(part); err != nil {
			return err
		}
		inScan = marker == 0xDA
	}
}

// maxJPEGPieces bounds the parts a JPEG may be cut into. A progressive image has
// a few hundred segments.
const maxJPEGPieces = 1 << 16

// stripJPEG copies the primary image without its metadata segments and
// everything after its EOI.
func stripJPEG(src io.ReaderAt, size int64) (*plan, error) {
	head, tail := &plan{}, &plan{} // around the place for the orientation
	head.copyRange(0, 2)
	out := head
	orientation := 1
	exifSeen := false
	var keeper jpegKeeper
	c := newCursor(src, 0, size, 64<<10)
	err := walkJPEG(c, func(part jpegPart) error {
		if part.marker != 0xE0 {
			out = tail
		}
		if len(out.pieces) > maxJPEGPieces {
			return unsupported("jpeg has too many segments")
		}
		if part.body == nil {
			out.copyRange(part.lo, part.hi-part.lo)
			return nil
		}
		if part.marker == 0xE1 && !exifSeen && bytes.HasPrefix(part.body, []byte("Exif\x00\x00")) {
			exifSeen = true
			orientation = exifOrientation(part.body)
		}
		if kept := int64(keeper.keep(part)); kept >= 0 {
			out.copyRange(part.lo, 4+kept)
			out.zeros(part.hi - part.lo - 4 - kept)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if orientation != 1 {
		tiff := orientationTIFF(orientation)
		seg := append([]byte{0xFF, 0xE1, 0, byte(2 + 6 + len(tiff))}, "Exif\x00\x00"...) //nolint:gosec // G115: orientationTIFF is a fixed 26-byte block, so the length fits a byte.
		head.literal(append(seg, tiff...))
	}
	for _, pc := range tail.pieces {
		if pc.zero {
			head.zeros(pc.size)
		} else {
			head.copyRange(pc.off, pc.size)
		}
	}
	return head, nil
}

const (
	// jpegCallCost and jpegEditCost are what a JPEG and each edit in it take
	// from the budget of a jpegCleaner, on top of the bytes read.
	jpegCallCost = 512
	jpegEditCost = 256
)

// jpegCleaner cleans JPEGs held inside another container in place: a RAW file's
// previews and lossless tiles, a HEIF item, a Motion JPEG frame.
type jpegCleaner struct {
	src   io.ReaderAt
	size  int64
	edits []edit
	// budget bounds the work and the edits, because hostile lists can name the
	// same bytes many times, or millions of tiny images. It allows for every
	// byte of the file four times over, whatever comes of reading it.
	budget int64
	c      *cursor
	head   [12]byte
}

func newJPEGCleaner(src io.ReaderAt, size int64) *jpegCleaner {
	return &jpegCleaner{src: src, size: size, budget: 4*size + 1<<20}
}

// opening returns the first bytes at off, fewer at the end of the file. They stay
// valid until the next call.
func (j *jpegCleaner) opening(off int64) ([]byte, error) {
	if off < 0 || off >= j.size {
		return nil, nil
	}
	head := j.head[:min(int64(len(j.head)), j.size-off)]
	if n, err := j.src.ReadAt(head, off); n < len(head) {
		if err == nil || err == io.EOF {
			err = malformed("embedded image: truncated")
		}
		return nil, err
	}
	return head, nil
}

func isJPEGFile(head []byte) bool { return bytes.HasPrefix(head, []byte{0xFF, 0xD8, 0xFF}) }

// starts reports whether a JPEG opens at off.
func (j *jpegCleaner) starts(off int64) (bool, error) {
	head, err := j.opening(off)
	return isJPEGFile(head), err
}

// charge takes the cost of one more image and of n bytes from the budget.
func (j *jpegCleaner) charge(n int64) error {
	if j.budget -= jpegCallCost + n; j.budget < 0 {
		return unsupported("too much embedded image data")
	}
	return nil
}

// clean empties the metadata segments of the JPEG in at, keeping an orientation
// where there is room for it, and zeroes what follows its EOI when exact says
// that at.hi is its real end. Entropy-coded data without an EOI is accepted: by
// then every segment before it is clean. On an error it leaves no edits.
func (j *jpegCleaner) clean(at span, exact bool) error { return j.run(at, exact, false) }

// cleanFrame cleans a sample of a Motion JPEG track. An interlaced one holds two
// JPEGs, with padding after each.
func (j *jpegCleaner) cleanFrame(at span) error { return j.run(at, true, true) }

func (j *jpegCleaner) run(at span, exact, frame bool) error {
	if err := j.charge(0); err != nil {
		return err
	}
	if at.hi-at.lo < 4 {
		return errNoSOI
	}
	if j.c == nil {
		j.c = newCursor(j.src, at.lo, at.hi, 16<<10)
	} else {
		j.c.reset(j.src, at.lo, at.hi)
	}
	before := len(j.edits)
	err := j.cleanParts(at, frame)
	for more := frame; more && err == nil; {
		if more, err = j.c.nextField(); more {
			err = j.cleanField(at)
		}
	}
	j.budget -= j.c.from.fetched + jpegEditCost*int64(len(j.edits)-before)
	if errors.Is(err, errNoEOI) {
		return nil
	}
	if err != nil && !errors.Is(err, errNoField) {
		j.edits = j.edits[:before]
		return err
	}
	if exact {
		j.add(edit{span: span{at.lo + j.c.pos, at.hi}})
	}
	return nil
}

func (j *jpegCleaner) add(e edit) {
	if e.lo < e.hi {
		j.edits = append(j.edits, e)
	}
}

// cleanField cleans a JPEG that follows another, or zeroes it and the rest of the
// sample when it does not parse.
func (j *jpegCleaner) cleanField(at span) error {
	if err := j.charge(0); err != nil {
		return err
	}
	before, start := len(j.edits), j.c.pos
	err := j.cleanParts(at, true)
	if errors.Is(err, ErrMalformed) && !errors.Is(err, errNoEOI) {
		j.edits = j.edits[:before]
		j.c.pos = start // run zeroes what follows.
		return errNoField
	}
	return err
}

// errNoField ends a sample whose next field does not parse.
var errNoField = malformed("jpeg: field does not parse")

// fieldBytes is how much of the segments that describe a field survives: AVI1 with
// the field's place in the frame, and mjpg, which holds the sizes of the field and
// where its tables, scan and successor start.
func fieldBytes(part jpegPart, sample int64) int {
	body := part.body
	switch {
	case part.marker == 0xE0 && len(body) >= 5 && string(body[:4]) == "AVI1" && body[4] <= 2:
		return 5
	case part.marker == 0xE1 && len(body) >= mjpgHeader && string(body[:8]) == "\x00\x00\x00\x00mjpg":
		for at := 8; at < mjpgHeader; at += 4 {
			if int64(binary.BigEndian.Uint32(body[at:])) > sample {
				return 0
			}
		}
		return mjpgHeader
	}
	return 0
}

const mjpgHeader = 40

func (j *jpegCleaner) cleanParts(at span, frame bool) error {
	exifSeen := false
	var keeper jpegKeeper
	before := len(j.edits)
	return walkJPEG(j.c, func(part jpegPart) error {
		if part.body == nil {
			return nil
		}
		if int64(len(j.edits)-before)*jpegEditCost > j.budget {
			return unsupported("too much embedded JPEG data")
		}
		body := span{at.lo + part.lo + 4, at.lo + part.hi}
		kept := max(keeper.keep(part), 0)
		if frame {
			kept = max(kept, fieldBytes(part, at.hi-at.lo))
		}
		if part.marker == 0xE1 && !exifSeen && bytes.HasPrefix(part.body, []byte("Exif\x00\x00")) {
			exifSeen = true
			lit := append([]byte("Exif\x00\x00"), orientationTIFF(exifOrientation(part.body))...)
			if len(part.body) >= len(lit) {
				kept = len(lit)
				j.add(edit{span{body.lo, body.lo + int64(kept)}, lit})
			}
		}
		j.add(edit{span: span{body.lo + int64(kept), body.hi}})
		return nil
	})
}
