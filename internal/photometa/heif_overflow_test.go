package photometa

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"testing"
)

// heifWithExtent builds ftyp + meta(iinf, iloc) where the Exif item (id 2) has
// a single iloc extent with 8-byte offset and length fields.
func heifWithExtent(off, n uint64) []byte {
	ftyp := isoBox("ftyp", []byte("heic\x00\x00\x00\x00mif1heic"))
	iinf := isoBox("iinf", []byte{0, 0, 0, 0, 0, 1}, infe(2, "Exif", ""))
	b := []byte{1, 0, 0, 0, 0x88, 0x00, 0, 1}
	b = binary.BigEndian.AppendUint16(b, 2) // item id
	b = binary.BigEndian.AppendUint16(b, 0) // construction method: file offset
	b = append(b, 0, 0, 0, 1)               // data reference, one extent
	b = binary.BigEndian.AppendUint64(b, off)
	b = binary.BigEndian.AppendUint64(b, n)
	meta := isoBox("meta", []byte{0, 0, 0, 0}, iinf, isoBox("iloc", b))
	return append(append(ftyp, meta...), isoBox("mdat", bytes.Repeat([]byte("GPS"), 8))...)
}

// TestStripHEIFExtentSumOverflow pins that an iloc extent whose offset plus
// length wraps past MaxInt64 is refused. Before the check was rewritten as a
// subtraction the wrapped sum compared as in-bounds, the extent was then
// dropped as empty, and the Exif item (location included) was served intact.
func TestStripHEIFExtentSumOverflow(t *testing.T) {
	in := heifWithExtent(math.MaxInt64-4, 100)
	if _, err := Strip(bytes.NewReader(in), int64(len(in))); !errors.Is(err, ErrMalformed) {
		t.Fatalf("err = %v, want ErrMalformed", err)
	}
}
