package photometa

import (
	"bytes"
	"encoding/binary"
	"io"
)

const (
	tagImageDescription    = 0x010E
	tagOrientation         = 0x0112
	tagSoftware            = 0x0131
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
	tagSubSecTime          = 0x9290
	tagSubSecTimeOriginal  = 0x9291
	tagSubSecTimeDigitized = 0x9292
	tagInteropIFD          = 0xA005
	tagCameraOwnerName     = 0xA430
	tagBodySerialNumber    = 0xA431
	tagLensSerialNumber    = 0xA435
	tagCameraSerialNumber  = 0xC62F
	tagDNGPrivateData      = 0xC634
	maxIFDEntries          = 4096
	maxIFDs                = 64
	maxIFDDepth            = 8
)

func shouldZeroTIFFTag(tag uint16) bool {
	switch tag {
	case tagImageDescription,
		tagSoftware,
		tagDateTime,
		tagArtist,
		tagHostComputer,
		tagXMP,
		tagCopyright,
		tagIPTC,
		tagDateTimeOriginal,
		tagDateTimeDigitized,
		tagOffsetTime,
		tagOffsetTimeOriginal,
		tagOffsetTimeDigitized,
		tagMakerNote,
		tagUserComment,
		tagSubSecTime,
		tagSubSecTimeOriginal,
		tagSubSecTimeDigitized,
		tagCameraOwnerName,
		tagBodySerialNumber,
		tagLensSerialNumber,
		tagCameraSerialNumber,
		tagDNGPrivateData:
		return true
	}
	return false
}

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
	if off < 0 || off > t.size || n > t.size-off {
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

// stripTIFF walks IFD0, chained IFDs, SubIFDs, ExifIFD, InteropIFD and GPSIFD
// with cycle and depth guards, emptying GPS IFDs and zeroing sensitive tags in
// place while keeping Make, Model, geometry, orientation and colour tags.
func stripTIFF(src io.ReaderAt, size int64) (*plan, error) {
	t, err := openTIFF(src, 0, size)
	if err != nil {
		return nil, err
	}
	var zero [][2]int64
	seen := map[uint32]bool{}
	visited := 0
	if err := t.walkIFD(t.ifd0, 0, seen, &visited, &zero); err != nil {
		return nil, err
	}
	return zeroRanges(size, zero), nil
}

func (t *tiffFile) readSubIFDOffsets(e tiffEntry) ([]uint32, error) {
	if e.count == 0 {
		return nil, nil
	}
	if e.typ != 4 && e.typ != 13 {
		return nil, malformed("tiff SubIFDs unexpected type %d", e.typ)
	}
	if e.count > maxIFDs {
		return nil, malformed("tiff too many SubIFDs")
	}
	if e.count == 1 {
		return []uint32{t.bo.Uint32(e.value[:])}, nil
	}
	r, err := t.valueRange(e)
	if err != nil {
		return nil, err
	}
	raw, err := readAt(t.src, r[0], r[1]-r[0], "tiff SubIFDs")
	if err != nil {
		return nil, err
	}
	out := make([]uint32, e.count)
	for i := range out {
		out[i] = t.bo.Uint32(raw[4*i:])
	}
	return out, nil
}

func (t *tiffFile) stripGPSIFD(off uint32, depth int, seen map[uint32]bool, visited *int, zero *[][2]int64) error {
	if depth > maxIFDDepth {
		return malformed("ifd nesting too deep")
	}
	for off != 0 {
		if *visited >= maxIFDs || seen[off] {
			return malformed("ifd chain loops")
		}
		seen[off] = true
		*visited++
		gpsEntries, next, table, err := t.ifd(off)
		if err != nil {
			return err
		}
		*zero = append(*zero, table)
		for _, g := range gpsEntries {
			r, err := t.valueRange(g)
			if err != nil {
				return err
			}
			*zero = append(*zero, r)
		}
		off = next
	}
	return nil
}

func (t *tiffFile) walkIFD(off uint32, depth int, seen map[uint32]bool, visited *int, zero *[][2]int64) error {
	if depth > maxIFDDepth {
		return malformed("ifd nesting too deep")
	}
	for off != 0 {
		if *visited >= maxIFDs || seen[off] {
			return malformed("ifd chain loops")
		}
		seen[off] = true
		*visited++
		entries, next, _, err := t.ifd(off)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if shouldZeroTIFFTag(e.tag) {
				r, err := t.valueRange(e)
				if err != nil {
					return err
				}
				*zero = append(*zero, r)
				continue
			}
			switch e.tag {
			case tagGPSIFD:
				// The table is emptied even when the pointer claims no values, and
				// a pointer that names no table is refused.
				gps := t.bo.Uint32(e.value[:])
				if e.count > 1 || (e.typ != 4 && e.typ != 13) || gps == 0 {
					return malformed("tiff GPS IFD pointer")
				}
				if err := t.stripGPSIFD(gps, depth+1, seen, visited, zero); err != nil {
					return err
				}
			case tagExifIFD, tagInteropIFD:
				if e.count == 0 {
					continue
				}
				if e.count != 1 || (e.typ != 4 && e.typ != 13) {
					return malformed("tiff sub-IFD pointer")
				}
				if err := t.walkIFD(t.bo.Uint32(e.value[:]), depth+1, seen, visited, zero); err != nil {
					return err
				}
			case tagSubIFDs:
				subs, err := t.readSubIFDOffsets(e)
				if err != nil {
					return err
				}
				for _, sub := range subs {
					if err := t.walkIFD(sub, depth+1, seen, visited, zero); err != nil {
						return err
					}
				}
			}
		}
		off = next
	}
	return nil
}
