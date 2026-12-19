package scan

import (
	"bufio"
	"errors"
	"io"
)

// errJPEGPayloadTooLarge reports that a JPEG's bytes through its end marker
// exceed the buffer limit, so the caller streams the file instead.
var errJPEGPayloadTooLarge = errors.New("scan: JPEG payload exceeds buffer limit")

// errJPEGNoEnd reports that the marker walk reached EOF before the
// end-of-image marker. image/jpeg fails on such a file, so the caller streams
// it to get that error instead of buffering it and decoding it twice.
var errJPEGNoEnd = errors.New("scan: JPEG has no end-of-image marker")

// readJPEGPayload reads a JPEG from r through its end-of-image marker, so a
// trailer the decoder never reads (a motion photo's video) is neither read
// into memory nor kept. It walks marker segments by length, which skips an
// EXIF thumbnail's own end marker, and scans entropy-coded data for the next
// marker. Anything it does not recognise is read through EOF, so the result
// always holds every byte image/jpeg would read. More than limit bytes
// returns errJPEGPayloadTooLarge, and a walk that reaches EOF before the end
// marker returns errJPEGNoEnd.
//
// The first pass only measures the payload; the second allocates it once at
// its exact size and reads it. The buffer never grows, so the peak memory is
// the payload itself, never more than limit.
func readJPEGPayload(r io.ReadSeeker, limit int64) ([]byte, error) {
	start, err := r.Seek(0, io.SeekCurrent)
	if err != nil {
		return nil, err
	}
	n, err := jpegPayloadLength(r, limit)
	if err != nil {
		return nil, err
	}
	if _, err := r.Seek(start, io.SeekStart); err != nil {
		return nil, err
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		// The file shrank between the passes.
		return nil, err
	}
	return buf, nil
}

// jpegPayloadLength is the number of bytes readJPEGPayload keeps from r.
func jpegPayloadLength(r io.Reader, limit int64) (int64, error) {
	p := &jpegPayload{r: bufio.NewReaderSize(r, 64<<10), limit: limit}
	done, err := p.markers()
	if err != nil && !errors.Is(err, errJPEGRest) {
		if errors.Is(err, io.EOF) {
			return 0, errJPEGNoEnd
		}
		return 0, err
	}
	if !done {
		if err := p.rest(); err != nil {
			return 0, err
		}
	}
	return p.n, nil
}

// errJPEGRest marks a layout readJPEGPayload leaves to a read through EOF.
var errJPEGRest = errors.New("scan: read JPEG through EOF")

// jpegPayload counts the bytes the marker walk consumes, within limit.
type jpegPayload struct {
	r     *bufio.Reader
	n     int64
	limit int64
}

func (p *jpegPayload) byte() (byte, error) {
	b, err := p.r.ReadByte()
	if err != nil {
		return 0, err
	}
	if p.n >= p.limit {
		return 0, errJPEGPayloadTooLarge
	}
	p.n++
	return b, nil
}

// rest counts the remainder of r, within the limit.
func (p *jpegPayload) rest() error {
	n, err := io.Copy(io.Discard, io.LimitReader(p.r, p.limit-p.n+1))
	p.n += n
	if err != nil {
		return err
	}
	if p.n > p.limit {
		return errJPEGPayloadTooLarge
	}
	return nil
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
