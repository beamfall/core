package photometa

import (
	"bytes"
	"encoding/binary"
	"io"
)

const (
	tagImageDescription    = 0x010E
	tagOrientation         = 0x0112
	tagDateTime            = 0x0132
	tagArtist              = 0x013B
	tagHostComputer        = 0x013C
	tagSubIFDs             = 0x014A
	tagXMP                 = 0x02BC
	tagCopyright           = 0x8298
	tagIPTC                = 0x83BB
	tagExifIFD             = 0x8769
	tagGPSIFD              = 0x8825
	tagDateTimeOriginal    = 0x9003
	tagDateTimeDigitized   = 0x9004
	tagOffsetTime          = 0x9010
	tagOffsetTimeOriginal  = 0x9011
	tagOffsetTimeDigitized = 0x9012
	tagMakerNote           = 0x927C
	tagUserComment         = 0x9286
	tagInteropIFD          = 0xA005
	tagCameraOwnerName     = 0xA430
	tagBodySerialNumber    = 0xA431
	tagLensSerialNumber    = 0xA435
	tagCameraSerialNumber  = 0xC62F
	tagDNGPrivateData      = 0xC634
	maxIFDEntries          = 4096
	maxIFDs                = 64
)

// isTIFF matches classic TIFF and the TIFF-based RAW headers that reuse its
// IFD layout under another magic (Olympus ORF, Panasonic RW2).
func isTIFF(head []byte) bool {
	if len(head) < 8 {
		return false
	}
	var bo binary.ByteOrder
	switch string(head[0:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return false
	}
	switch bo.Uint16(head[2:4]) {
	case 42, 0x4F52, 0x5352, 0x0055:
		return true
	}
	return false
}

// tiffFile reads IFDs of a TIFF structure that starts at base in src.
type tiffFile struct {
	src  io.ReaderAt
	base int64
	size int64 // bytes available from base
	bo   binary.ByteOrder
	ifd0 uint32
}

type tiffEntry struct {
	tag, typ uint16
	count    uint32
	value    [4]byte
	at       int64 // absolute offset of the 12-byte entry
}

func openTIFF(src io.ReaderAt, base, size int64) (*tiffFile, error) {
	h, err := readAt(src, base, 8, "tiff header")
	if err != nil {
		return nil, err
	}
	if !isTIFF(h) {
		return nil, malformed("tiff header")
	}
	t := &tiffFile{src: src, base: base, size: size, bo: binary.LittleEndian}
	if h[0] == 'M' {
		t.bo = binary.BigEndian
	}
	t.ifd0 = t.bo.Uint32(h[4:8])
	return t, nil
}

var tiffTypeSize = [...]int64{0, 1, 1, 2, 4, 8, 1, 1, 2, 4, 8, 4, 8, 4, 0, 0, 8, 8, 8}

// valueRange is the absolute [lo,hi) span of an entry's value.
func (t *tiffFile) valueRange(e tiffEntry) ([2]int64, error) {
	unit := int64(1)
	if int(e.typ) < len(tiffTypeSize) && tiffTypeSize[e.typ] > 0 {
		unit = tiffTypeSize[e.typ]
	}
	n := unit * int64(e.count)
	if n <= 4 {
		return [2]int64{e.at + 8, e.at + 12}, nil
	}
	off := int64(t.bo.Uint32(e.value[:]))
	if off+n > t.size {
		return [2]int64{}, malformed("tiff value out of bounds")
	}
	return [2]int64{t.base + off, t.base + off + n}, nil
}

// ifd reads the entries at off and the next IFD offset, plus the absolute
// span of the IFD table itself.
func (t *tiffFile) ifd(off uint32) ([]tiffEntry, uint32, [2]int64, error) {
	if int64(off)+2 > t.size || off < 8 {
		return nil, 0, [2]int64{}, malformed("ifd offset out of bounds")
	}
	abs := t.base + int64(off)
	c, err := readAt(t.src, abs, 2, "ifd count")
	if err != nil {
		return nil, 0, [2]int64{}, err
	}
	count := int64(t.bo.Uint16(c))
	if count > maxIFDEntries || int64(off)+2+12*count+4 > t.size {
		return nil, 0, [2]int64{}, malformed("ifd too large")
	}
	raw, err := readAt(t.src, abs+2, 12*count+4, "ifd entries")
	if err != nil {
		return nil, 0, [2]int64{}, err
	}
	entries := make([]tiffEntry, count)
	for i := range entries {
		b := raw[12*i:]
		entries[i] = tiffEntry{
			tag:   t.bo.Uint16(b[0:2]),
			typ:   t.bo.Uint16(b[2:4]),
			count: t.bo.Uint32(b[4:8]),
			at:    abs + 2 + 12*int64(i),
		}
		copy(entries[i].value[:], b[8:12])
	}
	next := t.bo.Uint32(raw[12*count:])
	return entries, next, [2]int64{abs, abs + 2 + 12*count + 4}, nil
}

// exifOrientation returns the IFD0 Orientation of a TIFF-structured EXIF
// blob, or 1 when it has none or does not parse.
func exifOrientation(blob []byte) int {
	blob = bytes.TrimPrefix(blob, []byte("Exif\x00\x00"))
	t, err := openTIFF(bytes.NewReader(blob), 0, int64(len(blob)))
	if err != nil {
		return 1
	}
	entries, _, _, err := t.ifd(t.ifd0)
	if err != nil {
		return 1
	}
	for _, e := range entries {
		if e.tag == tagOrientation && e.typ == 3 && e.count >= 1 {
			if o := int(t.bo.Uint16(e.value[0:2])); o >= 1 && o <= 8 {
				return o
			}
		}
	}
	return 1
}

// orientationTIFF is a big-endian TIFF structure whose IFD0 holds only the
// Orientation tag.
func orientationTIFF(o int) []byte {
	return []byte{
		'M', 'M', 0, 42, 0, 0, 0, 8,
		0, 1,
		0x01, 0x12, 0, 3, 0, 0, 0, 1, 0, byte(o), 0, 0, //nolint:gosec // G115: callers pass an EXIF orientation 2..8.
		0, 0, 0, 0,
	}
}

// ifdOffsets returns the non-zero IFD offsets referenced by an IFD pointer tag.
func (t *tiffFile) ifdOffsets(e tiffEntry) ([]uint32, error) {
	if e.count == 0 {
		return nil, nil
	}
	if e.typ != 4 && e.typ != 13 {
		return nil, malformed("ifd pointer type %d", e.typ)
	}
	if e.count == 1 {
		off := t.bo.Uint32(e.value[:])
		if off == 0 {
			return nil, nil
		}
		return []uint32{off}, nil
	}
	if e.count > maxIFDs {
		return nil, malformed("too many subifds")
	}
	r, err := t.valueRange(e)
	if err != nil {
		return nil, err
	}
	raw, err := readAt(t.src, r[0], 4*int64(e.count), "subifd offsets")
	if err != nil {
		return nil, err
	}
	offs := make([]uint32, 0, e.count)
	for i := uint32(0); i < e.count; i++ {
		if off := t.bo.Uint32(raw[4*i:]); off != 0 {
			offs = append(offs, off)
		}
	}
	return offs, nil
}

// stripTIFF empties the GPS IFD and zeroes XMP, IPTC, and sensitive EXIF/TIFF
// tag values in place across IFD0/IFD1 chains, SubIFDs, ExifIFD, and InteropIFD.
func stripTIFF(src io.ReaderAt, size int64) (*plan, error) {
	t, err := openTIFF(src, 0, size)
	if err != nil {
		return nil, err
	}
	var zero [][2]int64
	seen := map[uint32]bool{}
	var walk func(off uint32) error
	walk = func(off uint32) error {
		for off != 0 {
			if len(seen) >= maxIFDs || seen[off] {
				return malformed("ifd chain loops")
			}
			seen[off] = true
			entries, next, _, err := t.ifd(off)
			if err != nil {
				return err
			}
			for _, e := range entries {
				switch e.tag {
				case tagSubIFDs, tagExifIFD, tagInteropIFD:
					subs, err := t.ifdOffsets(e)
					if err != nil {
						return err
					}
					for _, sub := range subs {
						if err := walk(sub); err != nil {
							return err
						}
					}
				case tagXMP, tagIPTC,
					tagImageDescription, tagDateTime, tagArtist, tagHostComputer,
					tagCopyright, tagDateTimeOriginal, tagDateTimeDigitized,
					tagOffsetTime, tagOffsetTimeOriginal, tagOffsetTimeDigitized,
					tagMakerNote, tagUserComment,
					tagCameraOwnerName, tagBodySerialNumber, tagLensSerialNumber,
					tagCameraSerialNumber, tagDNGPrivateData:
					r, err := t.valueRange(e)
					if err != nil {
						return err
					}
					zero = append(zero, r)
				case tagGPSIFD:
					gps := t.bo.Uint32(e.value[:])
					gpsEntries, _, table, err := t.ifd(gps)
					if err != nil {
						return err
					}
					zero = append(zero, table)
					for _, g := range gpsEntries {
						r, err := t.valueRange(g)
						if err != nil {
							return err
						}
						zero = append(zero, r)
					}
				}
			}
			off = next
		}
		return nil
	}
	if err := walk(t.ifd0); err != nil {
		return nil, err
	}
	return zeroRanges(size, zero), nil
}
