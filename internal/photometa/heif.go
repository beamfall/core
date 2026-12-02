package photometa

import (
	"bytes"
	"encoding/binary"
	"io"
	"math"
)

var heifBrands = map[string]bool{
	"heic": true, "heix": true, "heim": true, "heis": true, "hevc": true, "hevx": true,
	"mif1": true, "mif2": true, "msf1": true, "avif": true, "avis": true,
}

// isHEIF matches an ISO BMFF file whose major brand is a HEIF/AVIF image
// brand. CR3 ("crx ") and video brands are not matched.
func isHEIF(head []byte) bool {
	return len(head) >= 12 && string(head[4:8]) == "ftyp" && heifBrands[string(head[8:12])]
}

type box struct {
	typ        string
	start, end int64 // absolute box span
	body       int64 // absolute offset of the payload
}

// boxes lists the boxes in [off,end).
func boxes(src io.ReaderAt, off, end int64) ([]box, error) {
	var out []box
	for off < end {
		if end-off < 8 {
			return nil, malformed("heif box header")
		}
		h, err := readAt(src, off, 8, "heif box")
		if err != nil {
			return nil, err
		}
		n := int64(binary.BigEndian.Uint32(h[0:4]))
		hdr := int64(8)
		switch n {
		case 0:
			n = end - off
		case 1:
			l, err := readAt(src, off+8, 8, "heif largesize")
			if err != nil {
				return nil, err
			}
			large := binary.BigEndian.Uint64(l)
			if large > math.MaxInt64 {
				return nil, malformed("heif box size")
			}
			n = int64(large)
			hdr = 16
		}
		if n < hdr || n > end-off {
			return nil, malformed("heif box size")
		}
		out = append(out, box{typ: string(h[4:8]), start: off, end: off + n, body: off + hdr})
		off += n
		if len(out) > 1<<16 {
			return nil, malformed("heif too many boxes")
		}
	}
	return out, nil
}

// beReader reads big-endian fields from an in-memory box payload.
type beReader struct {
	b   []byte
	err bool
}

func (r *beReader) uint(n int) uint64 {
	if n == 0 {
		return 0
	}
	if r.err || len(r.b) < n {
		r.err = true
		return 0
	}
	var v uint64
	for _, c := range r.b[:n] {
		v = v<<8 | uint64(c)
	}
	r.b = r.b[n:]
	return v
}

// int63 reads an n-byte unsigned field that must fit an int64 file offset or
// length; a larger value marks the reader failed and returns 0.
func (r *beReader) int63(n int) int64 {
	v := r.uint(n)
	if v > math.MaxInt64 {
		r.err = true
		return 0
	}
	return int64(v)
}

// id reads an item ID field of at most 4 bytes.
func (r *beReader) id(n int) uint32 {
	v := r.uint(n)
	if v > math.MaxUint32 {
		r.err = true
		return 0
	}
	return uint32(v)
}

func (r *beReader) cstring() string {
	i := bytes.IndexByte(r.b, 0)
	if i < 0 {
		s := string(r.b)
		r.b = nil
		return s
	}
	s := string(r.b[:i])
	r.b = r.b[i+1:]
	return s
}

// metadataItems returns the IDs of Exif and XMP items in an iinf payload.
func metadataItems(src io.ReaderAt, iinf box) (map[uint32]bool, error) {
	raw, err := readAt(src, iinf.body, iinf.end-iinf.body, "heif iinf")
	if err != nil {
		return nil, err
	}
	r := &beReader{b: raw}
	countSize := 2
	if r.uint(1) != 0 {
		countSize = 4
	}
	r.uint(3)
	r.uint(countSize)
	if r.err {
		return nil, malformed("heif iinf header")
	}
	children, err := boxes(src, iinf.end-int64(len(r.b)), iinf.end)
	if err != nil {
		return nil, err
	}
	ids := map[uint32]bool{}
	for _, infe := range children {
		if infe.typ != "infe" {
			continue
		}
		raw, err := readAt(src, infe.body, infe.end-infe.body, "heif infe")
		if err != nil {
			return nil, err
		}
		e := &beReader{b: raw}
		version := e.uint(1)
		e.uint(3)
		var id uint32
		itemType := ""
		switch {
		case version >= 2:
			idSize := 2
			if version >= 3 {
				idSize = 4
			}
			id = e.id(idSize)
			e.uint(2)
			itemType = string(e.b[:min(4, len(e.b))])
			e.uint(4)
			e.cstring()
			if itemType == "mime" && bytes.Contains([]byte(e.cstring()), []byte("rdf+xml")) {
				itemType = "XMP"
			}
		default:
			id = e.id(2)
			e.uint(2)
			e.cstring()
			if bytes.Contains([]byte(e.cstring()), []byte("rdf+xml")) {
				itemType = "XMP"
			}
		}
		if e.err {
			return nil, malformed("heif infe")
		}
		if itemType == "Exif" || itemType == "XMP" {
			ids[id] = true
		}
	}
	return ids, nil
}

// stripHEIF zeroes the payload extents of Exif and XMP items in place.
func stripHEIF(src io.ReaderAt, size int64) (*plan, error) {
	top, err := boxes(src, 0, size)
	if err != nil {
		return nil, err
	}
	var meta *box
	for i := range top {
		if top[i].typ == "meta" {
			meta = &top[i]
			break
		}
	}
	if meta == nil {
		return zeroRanges(size, nil), nil
	}
	children, err := boxes(src, meta.body+4, meta.end)
	if err != nil {
		return nil, err
	}
	var iinf, iloc, idat *box
	for i := range children {
		switch children[i].typ {
		case "iinf":
			iinf = &children[i]
		case "iloc":
			iloc = &children[i]
		case "idat":
			idat = &children[i]
		}
	}
	if iinf == nil || iloc == nil {
		return zeroRanges(size, nil), nil
	}
	ids, err := metadataItems(src, *iinf)
	if err != nil {
		return nil, err
	}
	raw, err := readAt(src, iloc.body, iloc.end-iloc.body, "heif iloc")
	if err != nil {
		return nil, err
	}
	r := &beReader{b: raw}
	version := r.uint(1)
	r.uint(3)
	sizes := r.uint(2)
	offSize, lenSize := int(sizes>>12&0xF), int(sizes>>8&0xF)
	baseSize, idxSize := int(sizes>>4&0xF), int(sizes&0xF)
	if version == 0 {
		idxSize = 0
	}
	countSize, idSize := 2, 2
	if version >= 2 {
		countSize, idSize = 4, 4
	}
	count := r.uint(countSize)
	var zero [][2]int64
	for i := uint64(0); i < count && !r.err; i++ {
		id := r.id(idSize)
		method := uint64(0)
		if version >= 1 {
			method = r.uint(2) & 0xF
		}
		dataRef := r.uint(2)
		base := r.int63(baseSize)
		extents := r.uint(2)
		for j := uint64(0); j < extents && !r.err; j++ {
			r.uint(idxSize)
			off := base + r.int63(offSize)
			n := r.int63(lenSize)
			if !ids[id] || dataRef != 0 {
				continue
			}
			switch method {
			case 0:
			case 1:
				if idat == nil {
					return nil, malformed("heif idat missing")
				}
				off += idat.body
			default:
				return nil, malformed("heif metadata item by reference")
			}
			if n == 0 {
				n = size - off
			}
			if off < 0 || n < 0 || n > size-off {
				return nil, malformed("heif extent out of bounds")
			}
			zero = append(zero, [2]int64{off, off + n})
		}
	}
	if r.err {
		return nil, malformed("heif iloc")
	}
	return zeroRanges(size, zero), nil
}
