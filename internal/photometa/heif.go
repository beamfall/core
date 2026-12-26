package photometa

import (
	"encoding/binary"
	"io"
	"math"
	"slices"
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

// heifImages lists the item types that hold a picture or say how to build one.
// Items of any other type are metadata.
var heifImages = boxSet("hvc1", "hev1", "lhv1", "hvt1", "av01", "avc1", "vvc1", "vvc2", "j2k1", "unci",
	"jpeg", "grid", "iovl", "iden", "tmap")

const (
	maxItemTable   = 1 << 24
	maxItemExtents = 1 << 18
)

// items returns the types of the items in an iinf box, "" when one has none,
// and blanks their names and content types.
func (s *isoScan) items(iinf box) (map[uint32]string, error) {
	head, err := readAt(s.src, iinf.body, min(iinf.end-iinf.body, 8), "heif iinf")
	if err != nil {
		return nil, err
	}
	first := int64(6)
	if len(head) > 0 && head[0] != 0 {
		first = 8
	}
	if int64(len(head)) < first {
		return nil, malformed("heif iinf header")
	}
	children, err := s.list(iinf.body+first, iinf.end)
	if err != nil {
		return nil, err
	}
	types := map[uint32]string{}
	for _, infe := range children {
		if infe.typ != "infe" {
			s.blank(infe)
			continue
		}
		raw, err := readAt(s.src, infe.body, min(infe.end-infe.body, 14), "heif infe")
		if err != nil {
			return nil, err
		}
		e := &beReader{b: raw}
		version := e.uint(1)
		e.uint(3)
		idSize := 2
		if version >= 3 {
			idSize = 4
		}
		id := e.id(idSize)
		e.uint(2)
		itemType := ""
		if version >= 2 {
			itemType = string(e.b[:min(4, len(e.b))])
			e.uint(4)
		}
		if e.err {
			return nil, malformed("heif infe")
		}
		if known, ok := types[id]; ok && known != itemType {
			return nil, malformed("heif item %d has two types", id)
		}
		types[id] = itemType
		s.zero(infe.body+int64(len(raw)-len(e.b)), infe.end)
	}
	return types, nil
}

// stillMeta cleans the meta box that describes the items of a still image: it
// blanks every item that is not a picture, and the boxes that rendering does not
// need. A meta box without items is blanked when the file has tracks instead.
func (s *isoScan) stillMeta(meta box, hasMoov bool) error {
	if meta.end-meta.body < 4 {
		return malformed("heif meta box too short")
	}
	children, err := s.list(meta.body+4, meta.end)
	if err != nil {
		return err
	}
	found := map[string]box{}
	for _, b := range children {
		if !isoKept["meta"][b.typ] {
			continue
		}
		if _, ok := found[b.typ]; ok {
			return malformed("heif meta has two %s boxes", b.typ)
		}
		found[b.typ] = b
	}
	iinf, hasInfo := found["iinf"]
	iloc, hasPlaces := found["iloc"]
	if !hasInfo || !hasPlaces {
		if !hasMoov {
			return malformed("heif without items")
		}
		s.blank(meta)
		return nil
	}
	for _, b := range children {
		if b.typ == "iinf" || b.typ == "iloc" {
			continue
		}
		if err := s.visit(b, "meta", newISOTrack()); err != nil {
			return err
		}
	}
	types, err := s.items(iinf)
	if err != nil {
		return err
	}
	if pitm, ok := found["pitm"]; ok {
		if err := s.checkPrimary(pitm, types); err != nil {
			return err
		}
	}
	idat := span{-1, -1}
	if b, ok := found["idat"]; ok {
		idat = span{b.body, b.end}
	}
	return s.itemData(iloc, idat, types)
}

// checkPrimary refuses a file whose main picture would be blanked.
func (s *isoScan) checkPrimary(pitm box, types map[uint32]string) error {
	raw, err := readAt(s.src, pitm.body, min(pitm.end-pitm.body, 8), "heif pitm")
	if err != nil {
		return err
	}
	r := &beReader{b: raw}
	idSize := 2
	if r.uint(1) != 0 {
		idSize = 4
	}
	r.uint(3)
	id := r.id(idSize)
	if r.err {
		return malformed("heif pitm")
	}
	if typ, ok := types[id]; ok && !heifImages[typ] {
		return unsupported("heif primary item type %q", typ)
	}
	return nil
}

// itemData blanks the data of the items that are not pictures, cleans JPEG
// items, and notes where the others are.
func (s *isoScan) itemData(iloc box, idat span, types map[uint32]string) error {
	if iloc.end-iloc.body > maxItemTable {
		return malformed("heif iloc too large")
	}
	raw, err := readAt(s.src, iloc.body, iloc.end-iloc.body, "heif iloc")
	if err != nil {
		return err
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
	total := uint64(0)
	for count := r.uint(countSize); count > 0 && !r.err; count-- {
		id := r.id(idSize)
		method := uint64(0)
		if version >= 1 {
			method = r.uint(2) & 0xF
		}
		dataRef := r.uint(2)
		base := r.int63(baseSize)
		extents := r.uint(2)
		if total += extents; total > maxItemExtents {
			return malformed("heif has too many extents")
		}
		picture := heifImages[types[id]]
		for range extents {
			r.uint(idxSize)
			off, n := r.int63(offSize), r.int63(lenSize)
			if r.err {
				break
			}
			at, err := s.extent(base+off, n, method, dataRef, idat)
			switch {
			case picture && types[id] == "jpeg":
				if err == nil && extents > 1 {
					err = unsupported("heif JPEG item in parts")
				}
				if err == nil {
					err = s.jpegs.clean(at, true)
				}
				if err != nil {
					return err
				}
				s.kept = append(s.kept, at)
			case picture && err != nil:
				s.unresolved = true
			case picture:
				s.kept = append(s.kept, at)
			case err != nil:
				return err
			default:
				s.metadata = append(s.metadata, metadataExtent{at, n == 0})
			}
		}
	}
	if r.err {
		return malformed("heif iloc")
	}
	return nil
}

// metadataExtent is a part of an item that is not a picture. open says that it has
// no length of its own, and so runs to the end of the data it lies in.
type metadataExtent struct {
	span
	open bool
}

// blankMetadata zeroes the data of the items that are not pictures. It refuses a
// file where they lie outside the media data or share bytes with what stays,
// because one of the two would come out wrong.
func (s *isoScan) blankMetadata() error {
	for _, m := range s.metadata {
		in := firstReaching(s.data, m.lo)
		if in == len(s.data) || m.lo < s.data[in].lo {
			return unsupported("heif metadata lies outside its media data")
		}
		if m.open {
			m.hi = min(m.hi, s.data[in].hi)
		}
		if m.hi > s.data[in].hi {
			return unsupported("heif metadata lies outside its media data")
		}
		if k := firstReaching(s.kept, m.lo); k < len(s.kept) && s.kept[k].lo < m.hi {
			return unsupported("heif metadata overlaps the picture")
		}
		s.zero(m.lo, m.hi)
	}
	return nil
}

// extent returns where one extent of an item is in the file.
func (s *isoScan) extent(off, n int64, method, dataRef uint64, idat span) (span, error) {
	within := span{0, s.size}
	switch {
	case dataRef != 0:
		return span{}, unsupported("heif item in another file")
	case method == 1 && idat.lo < 0:
		return span{}, malformed("heif idat missing")
	case method == 1:
		within = idat
	case method != 0:
		return span{}, malformed("heif metadata item by reference")
	}
	length := within.hi - within.lo
	if off < 0 || off > length || n > length-off {
		return span{}, malformed("heif extent out of bounds")
	}
	if n == 0 {
		n = length - off
	}
	return span{within.lo + off, within.lo + off + n}, nil
}

// stripHEIF blanks everything but the pictures of a HEIF or AVIF file, and the
// tracks of an image sequence, in place.
func stripHEIF(src io.ReaderAt, size int64) (*plan, error) {
	s := newISOScan(src, size)
	top, err := s.list(0, size)
	if err != nil {
		return nil, err
	}
	hasMoov := slices.ContainsFunc(top, func(b box) bool { return b.typ == "moov" })
	hasMeta := false
	for _, b := range top {
		if b.typ == "meta" && !hasMeta {
			hasMeta = true
			err = s.stillMeta(b, hasMoov)
		} else {
			err = s.visit(b, "", newISOTrack())
		}
		if err != nil {
			return nil, err
		}
	}
	if !hasMeta && !hasMoov {
		return nil, malformed("heif without items")
	}
	if err := s.finish(); err != nil {
		return nil, err
	}
	return applyEdits(size, s.edits), nil
}
