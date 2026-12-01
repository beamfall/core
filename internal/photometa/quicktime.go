package photometa

import (
	"bytes"
	"encoding/binary"
	"io"
	"math"
	"slices"
	"strings"
)

// QuickTime and MP4 (ISO BMFF) video: Live Photo motion parts and phone
// videos. Every change is made in place at the same size, so no box moves,
// no chunk offset (stco/co64) or fragment offset needs rewriting, and a file
// of any size is served by streaming the original ranges around a handful of
// rewritten bytes:
//
//   - user-data atoms that name a place or device (©xyz, loci, ©mak, ©mod,
//     ©swr) and XMP (udta XMP_, the XMP uuid box) are retyped to free and
//     their payload zeroed;
//   - in a QuickTime metadata box (hdlr mdta) the values of keys naming a
//     location or device (com.apple.quicktime.location.ISO6709 and
//     friends, make, model, software) are zeroed; in an iTunes-style ilst
//     (hdlr mdir) the ©xyz, ©mak, ©mod and ©swr items are retyped to free;
//   - in a timed metadata track (sample entry mebx) the values of samples'
//     location and device keys are zeroed where they sit in mdat.
//
// A container that does not parse, a compressed moov box (cmov) and a
// fragmented file whose timed metadata carries location are refused.

// maxSamples bounds the sample and chunk tables read for one timed metadata
// track (about 19 hours at one sample per 60 fps frame).
const maxSamples = 1 << 22

// xmpUUID is the uuid box type XMP is stored under in ISO BMFF files.
var xmpUUID = []byte{0xBE, 0x7A, 0xCF, 0xCB, 0x97, 0xA9, 0x42, 0xE8, 0x9C, 0x71, 0x99, 0x94, 0x91, 0xE3, 0xAF, 0xAC}

// sensitiveAtoms are user-data and ilst item types that are removed whole.
var sensitiveAtoms = map[string]bool{
	"\xa9xyz": true, "loci": true, "XMP_": true,
	"\xa9mak": true, "\xa9mod": true, "\xa9swr": true,
}

// isQuickTime matches an ISO BMFF file that is not a HEIF image or a CR3 RAW,
// or a classic QuickTime file that starts without ftyp.
func isQuickTime(head []byte) bool {
	if len(head) < 12 {
		return false
	}
	switch string(head[4:8]) {
	case "ftyp":
		brand := string(head[8:12])
		return !heifBrands[brand] && brand != "crx "
	case "moov", "mdat", "wide", "free", "skip", "pnot":
		return true
	}
	return false
}

// sensitiveKey reports whether a QuickTime metadata key names a location or
// the capturing device.
func sensitiveKey(name string) bool {
	n := strings.ToLower(name)
	for _, s := range []string{"location", "gps", "iso6709", "coordinates", "lens", "camera.identifier", "serial"} {
		if strings.Contains(n, s) {
			return true
		}
	}
	for _, s := range []string{".make", ".model", ".software"} {
		if strings.HasSuffix(n, s) {
			return true
		}
	}
	return false
}

// edit replaces [lo,hi) of the source with lit, or with zeros when lit is nil.
type edit struct {
	lo, hi int64
	lit    []byte
}

// editPlan copies [0,size) with the edits applied. Edits may arrive in any
// order; where they overlap the earlier-starting one wins.
func editPlan(size int64, edits []edit) *plan {
	slices.SortStableFunc(edits, func(a, b edit) int {
		switch {
		case a.lo < b.lo:
			return -1
		case a.lo > b.lo:
			return 1
		}
		return 0
	})
	p := &plan{}
	pos := int64(0)
	for _, e := range edits {
		lo, hi := max(e.lo, pos), min(e.hi, size)
		if hi <= lo {
			continue
		}
		p.copyRange(pos, lo-pos)
		if e.lit != nil {
			p.literal(e.lit[lo-e.lo : hi-e.lo])
		} else {
			p.zeros(hi - lo)
		}
		pos = hi
	}
	p.copyRange(pos, size-pos)
	return p
}

type qtStripper struct {
	src        io.ReaderAt
	size       int64
	edits      []edit
	fragmented bool
	nboxes     int
}

func stripQuickTime(src io.ReaderAt, size int64) (*plan, error) {
	s := &qtStripper{src: src, size: size}
	top, err := s.atoms(0, size, true)
	if err != nil {
		return nil, err
	}
	for _, b := range top {
		if b.typ == "moof" {
			s.fragmented = true
		}
	}
	if err := s.visit(top, 0); err != nil {
		return nil, err
	}
	return editPlan(size, s.edits), nil
}

// atoms lists the boxes in [off,end). Inside the moov box a run of fewer
// than eight zero bytes may close a list (the QuickTime user-data
// terminator); at the top level a box of size zero runs to the end.
func (s *qtStripper) atoms(off, end int64, top bool) ([]box, error) {
	var out []box
	for off < end {
		if end-off < 8 {
			tail, err := readAt(s.src, off, end-off, "quicktime atom")
			if err != nil {
				return nil, err
			}
			if top || bytes.Count(tail, []byte{0}) != len(tail) {
				return nil, malformed("quicktime atom header")
			}
			break
		}
		h, err := readAt(s.src, off, 8, "quicktime atom")
		if err != nil {
			return nil, err
		}
		n := int64(binary.BigEndian.Uint32(h[0:4]))
		hdr := int64(8)
		switch n {
		case 0:
			if !top {
				if string(h[4:8]) == "\x00\x00\x00\x00" {
					// A zero terminator followed by padding.
					return out, nil
				}
				return nil, malformed("quicktime atom size")
			}
			n = end - off
		case 1:
			l, err := readAt(s.src, off+8, 8, "quicktime largesize")
			if err != nil {
				return nil, err
			}
			large := binary.BigEndian.Uint64(l)
			if large > math.MaxInt64 {
				return nil, malformed("quicktime atom size")
			}
			n = int64(large) // #nosec G115 -- at most MaxInt64, checked above
			hdr = 16
		}
		if n < hdr || n > end-off {
			return nil, malformed("quicktime atom size")
		}
		out = append(out, box{typ: string(h[4:8]), start: off, end: off + n, body: off + hdr})
		off += n
		if s.nboxes++; s.nboxes > 1<<20 {
			return nil, malformed("quicktime too many atoms")
		}
	}
	return out, nil
}

// find returns the first child of type typ in [off,end).
func (s *qtStripper) find(off, end int64, typ string) (box, bool, error) {
	kids, err := s.atoms(off, end, false)
	if err != nil {
		return box{}, false, err
	}
	for _, k := range kids {
		if k.typ == typ {
			return k, true, nil
		}
	}
	return box{}, false, nil
}

func (s *qtStripper) visit(kids []box, depth int) error {
	if depth > 16 {
		return malformed("quicktime nesting")
	}
	for _, k := range kids {
		var err error
		switch {
		case k.typ == "cmov":
			return malformed("quicktime compressed moov box")
		case k.typ == "trak":
			err = s.trak(k, depth)
		case k.typ == "moov" || k.typ == "mdia" || k.typ == "minf" || k.typ == "udta":
			err = s.walk(k, depth)
		case k.typ == "meta":
			err = s.meta(k)
		case k.typ == "uuid":
			err = s.uuid(k)
		case sensitiveAtoms[k.typ] && depth > 0:
			s.blank(k)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *qtStripper) walk(b box, depth int) error {
	kids, err := s.atoms(b.body, b.end, false)
	if err != nil {
		return err
	}
	return s.visit(kids, depth+1)
}

// blank retypes b to free and zeroes its payload.
func (s *qtStripper) blank(b box) {
	s.edits = append(s.edits, edit{lo: b.start + 4, hi: b.start + 8, lit: []byte("free")}, edit{lo: b.body, hi: b.end})
}

func (s *qtStripper) uuid(b box) error {
	if b.end-b.body < 16 {
		return malformed("quicktime uuid")
	}
	id, err := readAt(s.src, b.body, 16, "quicktime uuid")
	if err != nil {
		return err
	}
	if bytes.Equal(id, xmpUUID) {
		s.blank(b)
	}
	return nil
}

// metaChildren lists a meta box's children. QuickTime's meta has none of
// the ISO full-box header: its first child (hdlr) starts at once.
func (s *qtStripper) metaChildren(b box) ([]box, error) {
	off := b.body
	if b.end-b.body >= 8 {
		peek, err := readAt(s.src, b.body, 8, "quicktime meta")
		if err != nil {
			return nil, err
		}
		if string(peek[4:8]) != "hdlr" {
			off += 4
		}
	}
	return s.atoms(off, b.end, false)
}

// handlerType reads the handler_type of a hdlr box.
func (s *qtStripper) handlerType(b box) (string, error) {
	if b.end-b.body < 12 {
		return "", malformed("quicktime hdlr")
	}
	h, err := readAt(s.src, b.body+8, 4, "quicktime hdlr")
	if err != nil {
		return "", err
	}
	return string(h), nil
}

// mdtaKeys reads the key names of a meta keys box, in order (index 1 first).
func (s *qtStripper) mdtaKeys(b box) ([]string, error) {
	raw, err := readAt(s.src, b.body, b.end-b.body, "quicktime keys")
	if err != nil {
		return nil, err
	}
	if len(raw) < 8 {
		return nil, malformed("quicktime keys header")
	}
	count := binary.BigEndian.Uint32(raw[4:8])
	raw = raw[8:]
	keys := make([]string, 0, min(int(count), 1<<12))
	for i := uint32(0); i < count; i++ {
		if len(raw) < 8 {
			return nil, malformed("quicktime keys entry")
		}
		n := binary.BigEndian.Uint32(raw[0:4])
		if n < 8 || uint64(n) > uint64(len(raw)) {
			return nil, malformed("quicktime keys entry size")
		}
		keys = append(keys, string(raw[8:n]))
		raw = raw[n:]
	}
	return keys, nil
}

func (s *qtStripper) meta(b box) error {
	kids, err := s.metaChildren(b)
	if err != nil {
		return err
	}
	var handler string
	var keys []string
	for _, k := range kids {
		switch k.typ {
		case "hdlr":
			if handler, err = s.handlerType(k); err != nil {
				return err
			}
		case "keys":
			if keys, err = s.mdtaKeys(k); err != nil {
				return err
			}
		}
	}
	for _, k := range kids {
		switch k.typ {
		case "ilst":
			if err := s.ilst(k, handler, keys); err != nil {
				return err
			}
		case "uuid":
			if err := s.uuid(k); err != nil {
				return err
			}
		case "XMP_":
			s.blank(k)
		}
	}
	return nil
}

func (s *qtStripper) ilst(b box, handler string, keys []string) error {
	items, err := s.atoms(b.body, b.end, false)
	if err != nil {
		return err
	}
	for _, it := range items {
		if handler != "mdta" {
			if sensitiveAtoms[it.typ] {
				s.blank(it)
			}
			continue
		}
		idx := binary.BigEndian.Uint32([]byte(it.typ))
		if idx == 0 || int64(idx) > int64(len(keys)) || !sensitiveKey(keys[idx-1]) {
			continue
		}
		values, err := s.atoms(it.body, it.end, false)
		if err != nil {
			return err
		}
		for _, v := range values {
			if v.typ != "data" {
				continue
			}
			// Keep the type indicator and locale; zero the value.
			if v.end-v.body < 8 {
				return malformed("quicktime data atom")
			}
			s.edits = append(s.edits, edit{lo: v.body + 8, hi: v.end})
		}
	}
	return nil
}

// trak strips a track's own user data and metadata, then the location and
// device values of its timed metadata samples.
func (s *qtStripper) trak(b box, depth int) error {
	if err := s.walk(b, depth); err != nil {
		return err
	}
	mdia, ok, err := s.find(b.body, b.end, "mdia")
	if err != nil || !ok {
		return err
	}
	hdlr, ok, err := s.find(mdia.body, mdia.end, "hdlr")
	if err != nil || !ok {
		return err
	}
	if h, err := s.handlerType(hdlr); err != nil || h != "meta" {
		return err
	}
	minf, ok, err := s.find(mdia.body, mdia.end, "minf")
	if err != nil || !ok {
		return err
	}
	stbl, ok, err := s.find(minf.body, minf.end, "stbl")
	if err != nil || !ok {
		return err
	}
	return s.timedMetadata(stbl)
}

// mebxSensitiveIDs returns, per 1-based sample description index, the local
// key IDs of a mebx sample entry whose keys are sensitive.
func (s *qtStripper) mebxSensitiveIDs(stsd box) (map[uint32]map[uint32]bool, error) {
	if stsd.end-stsd.body < 8 {
		return nil, malformed("quicktime stsd")
	}
	entries, err := s.atoms(stsd.body+8, stsd.end, false)
	if err != nil {
		return nil, err
	}
	out := map[uint32]map[uint32]bool{}
	for i, e := range entries {
		if e.typ != "mebx" {
			continue
		}
		if e.end-e.body < 8 {
			return nil, malformed("quicktime mebx entry")
		}
		keys, ok, err := s.find(e.body+8, e.end, "keys")
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		decls, err := s.atoms(keys.body, keys.end, false)
		if err != nil {
			return nil, err
		}
		for _, d := range decls {
			keyd, ok, err := s.find(d.body, d.end, "keyd")
			if err != nil {
				return nil, err
			}
			if !ok || keyd.end-keyd.body < 4 {
				continue
			}
			name, err := readAt(s.src, keyd.body+4, keyd.end-keyd.body-4, "quicktime keyd")
			if err != nil {
				return nil, err
			}
			if sensitiveKey(string(name)) {
				idx := uint32(i + 1)
				if out[idx] == nil {
					out[idx] = map[uint32]bool{}
				}
				out[idx][binary.BigEndian.Uint32([]byte(d.typ))] = true
			}
		}
	}
	return out, nil
}

// tableBody reads a full box's payload after its version and flags.
func (s *qtStripper) tableBody(b box) ([]byte, error) {
	raw, err := readAt(s.src, b.body, b.end-b.body, "quicktime "+b.typ)
	if err != nil {
		return nil, err
	}
	if len(raw) < 8 {
		return nil, malformed("quicktime %s header", b.typ)
	}
	return raw[4:], nil
}

func (s *qtStripper) timedMetadata(stbl box) error {
	kids, err := s.atoms(stbl.body, stbl.end, false)
	if err != nil {
		return err
	}
	tables := map[string]box{}
	for _, k := range kids {
		if _, seen := tables[k.typ]; !seen {
			tables[k.typ] = k
		}
	}
	stsd, ok := tables["stsd"]
	if !ok {
		return nil
	}
	sensitive, err := s.mebxSensitiveIDs(stsd)
	if err != nil || len(sensitive) == 0 {
		return err
	}
	if s.fragmented {
		return malformed("quicktime fragmented timed metadata with location")
	}
	sizes, err := s.sampleSizes(tables)
	if err != nil {
		return err
	}
	chunks, err := s.chunkOffsets(tables)
	if err != nil {
		return err
	}
	stscBox, ok := tables["stsc"]
	if !ok {
		return malformed("quicktime stsc missing")
	}
	stsc, err := s.tableBody(stscBox)
	if err != nil {
		return err
	}
	runs := int(binary.BigEndian.Uint32(stsc[0:4]))
	stsc = stsc[4:]
	if runs < 0 || len(stsc) < runs*12 {
		return malformed("quicktime stsc entries")
	}
	sample := 0
	run := 0
	for ci, off := range chunks {
		chunkNo := uint32(ci + 1)
		for run+1 < runs && binary.BigEndian.Uint32(stsc[(run+1)*12:]) <= chunkNo {
			run++
		}
		if runs == 0 || binary.BigEndian.Uint32(stsc[run*12:]) > chunkNo {
			return malformed("quicktime stsc order")
		}
		per := int(binary.BigEndian.Uint32(stsc[run*12+4:]))
		desc := binary.BigEndian.Uint32(stsc[run*12+8:])
		if per < 0 || per > len(sizes)-sample {
			return malformed("quicktime stsc sample count")
		}
		total := int64(0)
		for _, n := range sizes[sample : sample+per] {
			total += n
		}
		ids := sensitive[desc]
		sampleSizes := sizes[sample : sample+per]
		sample += per
		if len(ids) == 0 || total == 0 {
			continue
		}
		if off < 0 || total > s.size-off {
			return malformed("quicktime chunk extent")
		}
		data, err := readAt(s.src, off, total, "quicktime chunk")
		if err != nil {
			return err
		}
		pos := int64(0)
		for _, n := range sampleSizes {
			if err := s.zeroSampleItems(data[pos:pos+n], off+pos, ids); err != nil {
				return err
			}
			pos += n
		}
	}
	if sample != len(sizes) {
		return malformed("quicktime sample count")
	}
	return nil
}

// zeroSampleItems zeroes the values of sensitive keys in one mebx sample: a
// run of (size, local key ID, value) boxes.
func (s *qtStripper) zeroSampleItems(sample []byte, at int64, ids map[uint32]bool) error {
	pos := 0
	for pos < len(sample) {
		if len(sample)-pos < 8 {
			return malformed("quicktime metadata sample item")
		}
		n := int(binary.BigEndian.Uint32(sample[pos:]))
		if n < 8 || n > len(sample)-pos {
			return malformed("quicktime metadata sample item size")
		}
		if ids[binary.BigEndian.Uint32(sample[pos+4:])] {
			s.edits = append(s.edits, edit{lo: at + int64(pos) + 8, hi: at + int64(pos+n)})
		}
		pos += n
	}
	return nil
}

func (s *qtStripper) sampleSizes(tables map[string]box) ([]int64, error) {
	b, ok := tables["stsz"]
	if !ok {
		return nil, malformed("quicktime stsz missing")
	}
	raw, err := s.tableBody(b)
	if err != nil {
		return nil, err
	}
	if len(raw) < 8 {
		return nil, malformed("quicktime stsz header")
	}
	fixed := int64(binary.BigEndian.Uint32(raw[0:4]))
	count := int(binary.BigEndian.Uint32(raw[4:8]))
	if count < 0 || count > maxSamples {
		return nil, malformed("quicktime stsz count")
	}
	raw = raw[8:]
	if fixed == 0 && len(raw) < count*4 {
		return nil, malformed("quicktime stsz entries")
	}
	sizes := make([]int64, count)
	for i := range sizes {
		if fixed != 0 {
			sizes[i] = fixed
		} else {
			sizes[i] = int64(binary.BigEndian.Uint32(raw[i*4:]))
		}
	}
	return sizes, nil
}

func (s *qtStripper) chunkOffsets(tables map[string]box) ([]int64, error) {
	width := 4
	b, ok := tables["stco"]
	if !ok {
		if b, ok = tables["co64"]; !ok {
			return nil, malformed("quicktime chunk offsets missing")
		}
		width = 8
	}
	raw, err := s.tableBody(b)
	if err != nil {
		return nil, err
	}
	count := int(binary.BigEndian.Uint32(raw[0:4]))
	raw = raw[4:]
	if count < 0 || count > maxSamples || len(raw) < count*width {
		return nil, malformed("quicktime %s entries", b.typ)
	}
	out := make([]int64, count)
	for i := range out {
		if width == 4 {
			out[i] = int64(binary.BigEndian.Uint32(raw[i*4:]))
		} else {
			v := binary.BigEndian.Uint64(raw[i*8:])
			if v > 1<<62 {
				return nil, malformed("quicktime co64 offset")
			}
			out[i] = int64(v)
		}
	}
	return out, nil
}
