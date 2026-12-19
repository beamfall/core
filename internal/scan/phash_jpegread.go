package scan

import (
	"bufio"
	"errors"
	"io"
)

// errJPEGPayloadTooLarge reports that a JPEG's bytes through its end marker
// exceed the buffer limit, so the caller streams the file instead.
var errJPEGPayloadTooLarge = errors.New("scan: JPEG payload exceeds buffer limit")

// readJPEGPayload reads a JPEG from r through its end-of-image marker, so a
// trailer the decoder never reads (a motion photo's video) is neither read
// nor kept. It walks marker segments by length, which skips an EXIF
// thumbnail's own end marker, and scans entropy-coded data for the next
// marker. Anything it does not recognise, and a file without an end marker,
// is read through EOF, so the buffer always holds every byte image/jpeg would
// read. More than limit bytes returns errJPEGPayloadTooLarge.
// sizeHint, the file's size, keeps the starting buffer no larger than the
// file.
func readJPEGPayload(r io.Reader, limit, sizeHint int64) ([]byte, error) {
	return readJPEGPayloadFrom(r, limit, min(max(sizeHint, 1), jpegPayloadInitialCap))
}

// readJPEGPayloadFrom is readJPEGPayload with a chosen starting capacity, so
// tests exercise buffer growth on small inputs.
func readJPEGPayloadFrom(r io.Reader, limit, initialCap int64) ([]byte, error) {
	p := &jpegPayload{r: bufio.NewReaderSize(r, 64<<10), limit: limit, buf: make([]byte, 0, min(limit, initialCap))}
	done, err := p.markers()
	if err != nil && !errors.Is(err, errJPEGRest) {
		if errors.Is(err, io.EOF) {
			return p.buf, nil
		}
		return nil, err
	}
	if !done {
		if err := p.rest(); err != nil {
			return nil, err
		}
	}
	return p.buf, nil
}

// errJPEGRest marks a layout readJPEGPayload leaves to a read through EOF.
var errJPEGRest = errors.New("scan: read JPEG through EOF")

// jpegPayloadInitialCap is the buffer's starting capacity; it doubles from
// there, clamped to the limit.
const jpegPayloadInitialCap = 4 << 20

// jpegPayload accumulates the bytes read. Its capacity never exceeds limit:
// growth doubles but is clamped, so the live buffer stays within the budget
// jpegPayloadLimit states.
type jpegPayload struct {
	r     *bufio.Reader
	buf   []byte
	limit int64
}

// grow makes room for at least one more byte, or reports the limit reached.
func (p *jpegPayload) grow() error {
	if len(p.buf) < cap(p.buf) {
		return nil
	}
	if int64(len(p.buf)) >= p.limit {
		return errJPEGPayloadTooLarge
	}
	next := make([]byte, len(p.buf), min(p.limit, max(2*int64(cap(p.buf)), 1)))
	copy(next, p.buf)
	p.buf = next
	return nil
}

func (p *jpegPayload) byte() (byte, error) {
	b, err := p.r.ReadByte()
	if err != nil {
		return 0, err
	}
	if err := p.grow(); err != nil {
		return 0, err
	}
	p.buf = append(p.buf, b)
	return b, nil
}

// rest copies the remainder of r, within the limit.
func (p *jpegPayload) rest() error {
	for {
		if err := p.grow(); err != nil {
			// Full at the limit: only EOF keeps the payload within it.
			if _, err := p.r.ReadByte(); errors.Is(err, io.EOF) {
				return nil
			}
			return errJPEGPayloadTooLarge
		}
		n, err := p.r.Read(p.buf[len(p.buf):cap(p.buf)])
		p.buf = p.buf[:len(p.buf)+n]
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// markers walks the marker structure; done reports that the end marker was
// copied. errJPEGRest asks the caller to copy the rest of the file.
func (p *jpegPayload) markers() (done bool, err error) {
	if a, err := p.byte(); err != nil || a != 0xFF {
		return false, orRest(err)
	}
	if b, err := p.byte(); err != nil || b != 0xD8 {
		return false, orRest(err)
	}
	for {
		b, err := p.byte()
		if err != nil {
			return false, err
		}
		if b != 0xFF {
			return false, errJPEGRest
		}
		marker, err := p.markerAfterFF()
		if err != nil {
			return false, err
		}
		if done, err := p.segment(marker); done || err != nil {
			return done, err
		}
	}
}

// markerAfterFF skips fill bytes after an 0xFF and returns the marker code.
func (p *jpegPayload) markerAfterFF() (byte, error) {
	for {
		m, err := p.byte()
		if err != nil || m != 0xFF {
			return m, err
		}
	}
}

// segment copies one marker segment; for a start of scan it also copies the
// entropy-coded data and then the marker that ends it.
func (p *jpegPayload) segment(marker byte) (done bool, err error) {
	for {
		switch {
		case marker == 0xD9: // end of image
			return true, nil
		case marker == 0x00, marker == 0x01, marker == 0xD8, marker >= 0xD0 && marker <= 0xD7:
			// Not a segment marker here: leave the layout to a read through EOF.
			return false, errJPEGRest
		}
		hi, err := p.byte()
		if err != nil {
			return false, err
		}
		lo, err := p.byte()
		if err != nil {
			return false, err
		}
		n := int(hi)<<8 | int(lo)
		if n < 2 {
			return false, errJPEGRest
		}
		for range n - 2 {
			if _, err := p.byte(); err != nil {
				return false, err
			}
		}
		if marker != 0xDA { // not a start of scan
			return false, nil
		}
		if marker, err = p.entropy(); err != nil {
			return false, err
		}
	}
}

// entropy copies entropy-coded data, where 0xFF is followed by a stuffed
// zero or a restart marker, and returns the marker that ends it.
func (p *jpegPayload) entropy() (byte, error) {
	for {
		b, err := p.byte()
		if err != nil {
			return 0, err
		}
		if b != 0xFF {
			continue
		}
		m, err := p.markerAfterFF()
		if err != nil {
			return 0, err
		}
		if m == 0x00 || (m >= 0xD0 && m <= 0xD7) {
			continue
		}
		return m, nil
	}
}

func orRest(err error) error {
	if err != nil {
		return err
	}
	return errJPEGRest
}
