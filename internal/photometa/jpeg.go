package photometa

import (
	"bufio"
	"bytes"
	"errors"
	"io"
)

// cursor is a sequential byte reader that tracks its absolute offset.
type cursor struct {
	r   *bufio.Reader
	pos int64
}

func (c *cursor) byte() (byte, error) {
	b, err := c.r.ReadByte()
	if err == nil {
		c.pos++
	}
	return b, err
}

func (c *cursor) read(n int) ([]byte, error) {
	b := make([]byte, n)
	got, err := io.ReadFull(c.r, b)
	c.pos += int64(got)
	return b, err
}

func (c *cursor) skip(n int) error {
	got, err := c.r.Discard(n)
	c.pos += int64(got)
	return err
}

// keepJPEGSegment reports whether an APPn/COM segment survives.
func keepJPEGSegment(marker byte, body []byte) bool {
	switch {
	case marker == 0xE0, marker == 0xEE:
		return true
	case marker == 0xE2:
		return bytes.HasPrefix(body, []byte("ICC_PROFILE\x00"))
	case marker >= 0xE1 && marker <= 0xEF, marker == 0xFE:
		return false
	}
	return true
}

// stripJPEG walks the primary image's markers, dropping metadata segments and
// everything after its EOI.
func stripJPEG(src io.ReaderAt, size int64) (*plan, error) {
	c := &cursor{r: bufio.NewReaderSize(io.NewSectionReader(src, 0, size), 64<<10)}
	if _, err := c.read(2); err != nil {
		return nil, malformed("jpeg: no SOI")
	}
	out := []piece{{off: 0, size: 2}}
	insertAt := -1
	orientation := 1
	exifSeen := false
	inScan := false
	scanStart := int64(0)
	for {
		var marker byte
		var segStart int64
		if inScan {
			b, err := c.byte()
			if errors.Is(err, io.EOF) {
				// A file that ends inside its scan keeps what it has.
				out = append(out, piece{off: scanStart, size: c.pos - scanStart})
				break
			}
			if err != nil {
				return nil, err
			}
			if b != 0xFF {
				continue
			}
			m, err := c.byte()
			for err == nil && m == 0xFF {
				m, err = c.byte()
			}
			if err != nil {
				out = append(out, piece{off: scanStart, size: c.pos - scanStart})
				break
			}
			if m == 0x00 || (m >= 0xD0 && m <= 0xD7) {
				continue
			}
			segStart = c.pos - 2
			out = append(out, piece{off: scanStart, size: segStart - scanStart})
			inScan = false
			marker = m
		} else {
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
			segStart = c.pos - 2
			marker = m
		}
		if insertAt < 0 && marker != 0xE0 {
			insertAt = len(out)
		}
		switch {
		case marker == 0xD9:
			out = append(out, piece{off: segStart, size: 2})
			return finishJPEG(out, insertAt, orientation), nil
		case marker == 0xD8:
			return nil, malformed("jpeg: nested SOI")
		case marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7):
			out = append(out, piece{off: segStart, size: 2})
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
		isMeta := (marker >= 0xE0 && marker <= 0xEF) || marker == 0xFE
		var body []byte
		if isMeta {
			body, err = c.read(length - 2)
		} else {
			err = c.skip(length - 2)
		}
		if err != nil {
			return nil, malformed("jpeg: truncated segment")
		}
		if marker == 0xE1 && !exifSeen && bytes.HasPrefix(body, []byte("Exif\x00\x00")) {
			exifSeen = true
			orientation = exifOrientation(body)
		}
		if !isMeta || keepJPEGSegment(marker, body) {
			out = append(out, piece{off: segStart, size: int64(2 + length)})
		}
		if marker == 0xDA {
			inScan = true
			scanStart = c.pos
		}
	}
	return finishJPEG(out, insertAt, orientation), nil
}

func finishJPEG(out []piece, insertAt, orientation int) *plan {
	if orientation != 1 {
		tiff := orientationTIFF(orientation)
		seg := append([]byte{0xFF, 0xE1, 0, byte(2 + 6 + len(tiff))}, "Exif\x00\x00"...) //nolint:gosec // G115: orientationTIFF is a fixed 26-byte block, so the length fits a byte.
		seg = append(seg, tiff...)
		if insertAt < 0 {
			insertAt = len(out)
		}
		out = append(out[:insertAt], append([]piece{{lit: seg, size: int64(len(seg))}}, out[insertAt:]...)...)
	}
	p := &plan{}
	for _, pc := range out {
		if pc.lit != nil {
			p.literal(pc.lit)
		} else {
			p.copyRange(pc.off, pc.size)
		}
	}
	return p
}
