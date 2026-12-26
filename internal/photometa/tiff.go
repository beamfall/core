package photometa

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"errors"
	"io"
	"slices"
)

const (
	tagCompression     = 0x0103
	tagStripOffsets    = 0x0111
	tagOrientation     = 0x0112
	tagStripByteCounts = 0x0117
	tagTileOffsets     = 0x0144
	tagTileByteCounts  = 0x0145
	tagModel           = 0x0110
	tagSubIFDs         = 0x014A
	tagJPEGTables      = 0x015B
	tagJPEGOffset      = 0x0201
	tagJPEGLength      = 0x0202
	tagXMP             = 0x02BC
	tagIPTC            = 0x83BB
	tagExifIFD         = 0x8769
	tagGPSIFD          = 0x8825
	tagMakerNote       = 0x927C
	tagUserComment     = 0x9286
	tagInteropIFD      = 0xA005
	tagDNGVersion      = 0xC612
	tagDNGPrivateData  = 0xC634
	tagSonyMRWInfo     = 0x7250
	tagLeafData        = 0x8606
	magicRW2           = 0x0055
	tagNewSubfileType  = 0x00FE
	maxIFDEntries      = 4096
	maxIFDs            = 64
	maxIFDDepth        = 8
	maxTIFFTiles       = 1 << 18
	maxTIFFValues      = 1 << 19
	maxTIFFPeeks       = 4096
)

// modelA100 is the value of Model in the files of that camera.
const modelA100 = "DSLR-A100\x00"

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
	// magic is the number after the byte order, which tells RAW formats apart.
	magic uint16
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
	t.magic, t.ifd0 = t.bo.Uint16(h[2:4]), t.bo.Uint32(h[4:8])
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

// tiffWalk cleans a TIFF or RAW file table by table.
type tiffWalk struct {
	*tiffFile
	seen  map[uint32]bool
	edits []edit
	jpegs *jpegCleaner
	dng   bool
	a100  bool
	// peeks counts the values and private blocks looked into, and values the
	// numbers read from the lists of strips and tiles, over all tables.
	peeks, values int
}

// stripTIFF walks IFD0, chained IFDs, SubIFDs, ExifIFD, InteropIFD and GPSIFD
// with cycle and depth guards, emptying GPS IFDs, zeroing every tag that is not
// kept and cleaning embedded JPEGs in place.
func stripTIFF(src io.ReaderAt, size int64) (*plan, error) {
	t, err := openTIFF(src, 0, size)
	if err != nil {
		return nil, err
	}
	w := &tiffWalk{tiffFile: t, seen: map[uint32]bool{}, jpegs: newJPEGCleaner(src, size)}
	entries, _, _, err := t.ifd(t.ifd0)
	if err != nil {
		return nil, err
	}
	w.dng = slices.ContainsFunc(entries, func(e tiffEntry) bool { return e.tag == tagDNGVersion })
	if w.a100, err = w.isA100(entries); err != nil {
		return nil, err
	}
	if err := w.walkIFD(t.ifd0, 0, 0); err != nil {
		return nil, err
	}
	return applyEdits(size, append(w.edits, w.jpegs.edits...)), nil
}

func (w *tiffWalk) zero(r [2]int64) {
	if r[0] >= r[1] {
		return
	}
	w.edits = append(w.edits, edit{span: span{r[0], r[1]}})
}

// uints reads the SHORT, LONG or IFD values of e. An entry that claims to have
// none is read as if it had one, because a reader may use it.
func (t *tiffFile) uints(e tiffEntry, limit uint32) ([]uint32, error) {
	width := 4
	switch e.typ {
	case 3:
		width = 2
	case 4, 13:
	default:
		return nil, malformed("tiff tag %#x has type %d", e.tag, e.typ)
	}
	e.count = max(e.count, 1)
	if e.count > limit {
		return nil, malformed("tiff tag %#x has too many values", e.tag)
	}
	r, err := t.valueRange(e)
	if err != nil {
		return nil, err
	}
	raw, err := readAt(t.src, r[0], int64(e.count)*int64(width), "tiff values")
	if err != nil {
		return nil, err
	}
	out := make([]uint32, e.count)
	for i := range out {
		if width == 2 {
			out[i] = uint32(t.bo.Uint16(raw[2*i:]))
		} else {
			out[i] = t.bo.Uint32(raw[4*i:])
		}
	}
	return out, nil
}

// visit counts a table, and refuses one that was already read.
func (w *tiffWalk) visit(off uint32) error {
	if len(w.seen) >= maxIFDs || w.seen[off] {
		return malformed("ifd chain loops")
	}
	w.seen[off] = true
	return nil
}

func (w *tiffWalk) stripGPSIFD(off uint32, depth int) error {
	if depth > maxIFDDepth {
		return malformed("ifd nesting too deep")
	}
	for off != 0 {
		if err := w.visit(off); err != nil {
			return err
		}
		entries, next, table, err := w.ifd(off)
		if err != nil {
			return err
		}
		w.zero(table)
		for _, g := range entries {
			r, err := w.valueRange(g)
			if err != nil {
				return err
			}
			w.zero(r)
		}
		off = next
	}
	return nil
}

// walkIFD cleans the table at off and those chained to it. parent is the tag
// that led there, or 0 for the first one.
func (w *tiffWalk) walkIFD(off uint32, depth int, parent uint16) error {
	if depth > maxIFDDepth {
		return malformed("ifd nesting too deep")
	}
	var link [2]int64 // where the chain points to off
	for off != 0 {
		err := w.visit(off)
		var entries []tiffEntry
		var next uint32
		var table [2]int64
		if err == nil {
			entries, next, table, err = w.ifd(off)
		}
		if err != nil && parent == tagDNGPrivateData && link[1] > 0 {
			// Decoders read only the first of Sony's private tables, so what
			// follows it need not be a pointer.
			w.zero(link)
			return nil
		}
		if err != nil {
			return err
		}
		link = [2]int64{table[1] - 4, table[1]}
		for _, e := range entries {
			if err := w.entry(e, depth, parent); err != nil {
				return err
			}
		}
		if err := w.images(entries, off == w.ifd0, parent); err != nil {
			return err
		}
		off = next
	}
	return nil
}

// keeps reports whether the value of e stays, and how many bytes of it at most, or
// 0 for all.
func (w *tiffWalk) keeps(e tiffEntry, parent uint16) (bool, int64) {
	tags, longest := keptTags, longestValues
	switch {
	case parent == tagInteropIFD:
		tags, longest = interopTags, longestInterop
	case parent == 0 && w.magic == magicRW2 && panasonicTags[e.tag] != 0:
		tags, longest = panasonicTags, longestPanasonic
	}
	return tags[e.tag]&typesOf(e.typ) != 0, longest[e.tag]
}

// value cleans the value of a tag that points to nothing: it stays, is cut to its
// longest form, or goes.
func (w *tiffWalk) value(e tiffEntry, parent uint16) error {
	kept, longest := w.keeps(e, parent)
	if !kept {
		return w.blank(e)
	}
	r, err := w.valueRange(e)
	if err != nil {
		if e.tag == tagJPEGTables {
			return err
		}
		return nil // Nothing in the file for a reader to find.
	}
	if longest > 0 && r[1]-r[0] > longest {
		w.zero([2]int64{r[0] + longest, r[1]})
		return nil
	}
	if iccTags[e.tag] {
		return w.profile(r)
	}
	if typesOf(e.typ) == opaque && e.count > 4 {
		return w.jpegValue(e, r)
	}
	return nil
}

// profile blanks a colour profile without the header of one.
func (w *tiffWalk) profile(r [2]int64) error {
	if err := w.peek(); err != nil {
		return err
	}
	if r[1]-r[0] >= iccHeader {
		head, err := readAt(w.src, r[0], iccHeader, "tiff colour profile")
		if err != nil || isICC(head) {
			return err
		}
	}
	w.zero(r)
	return nil
}

// isA100 recognises the RAW files of Sony's DSLR-A100, where SubIFDs is the place
// of the picture. Other files that name the camera are told apart by a table there.
func (w *tiffWalk) isA100(ifd0 []tiffEntry) (bool, error) {
	for _, e := range ifd0 {
		if e.tag != tagModel || e.typ != 2 || w.dng {
			continue
		}
		r, err := w.valueRange(e)
		if err != nil || r[1]-r[0] < int64(len(modelA100)) {
			return false, nil
		}
		model, err := readAt(w.src, r[0], int64(len(modelA100)), "tiff model")
		return string(model) == modelA100, err
	}
	return false, nil
}

// isTable reports whether a table of tags could start at off.
func (w *tiffWalk) isTable(off uint32) bool {
	entries, _, _, err := w.ifd(off)
	return err == nil && len(entries) > 0 && !slices.ContainsFunc(entries, func(e tiffEntry) bool { return typesOf(e.typ) == 0 })
}

// blank zeroes the value of e. The pointer to it goes too when the type does not
// say how much there is.
func (w *tiffWalk) blank(e tiffEntry) error {
	r, err := w.valueRange(e)
	if err != nil && int64(w.bo.Uint32(e.value[:])) < w.size {
		return err
	}
	if err != nil || typesOf(e.typ) == 0 {
		w.zero([2]int64{e.at + 8, e.at + 12}) // Outside the file, there is nothing else.
	}
	w.zero(r)
	return nil
}

// peek counts a look at something that a table points to, because many entries
// can point to the same bytes.
func (w *tiffWalk) peek() error {
	if w.peeks++; w.peeks > maxTIFFPeeks {
		return unsupported("tiff has too many values")
	}
	return nil
}

// entry follows a value that points to another table, cleans one that is a JPEG,
// and blanks every other one that is not kept.
func (w *tiffWalk) entry(e tiffEntry, depth int, parent uint16) error {
	isPointer := e.typ == 4 || e.typ == 13
	switch {
	case e.tag == tagLeafData:
		// It mixes the back's serial number and the shot's notes with the
		// values that decoders need, in a format of its own.
		return unsupported("tiff Leaf private data")
	case e.tag == tagDNGPrivateData && !w.dng && (e.typ == 1 && e.count == 4 || isPointer && e.count <= 1):
		return w.sonyPrivate(w.bo.Uint32(e.value[:]), depth)
	case e.tag == tagGPSIFD:
		// The table is emptied even when the pointer claims no values, and
		// a pointer that names no table is refused.
		gps := w.bo.Uint32(e.value[:])
		if e.count > 1 || !isPointer || gps == 0 {
			return malformed("tiff GPS IFD pointer")
		}
		return w.stripGPSIFD(gps, depth+1)
	case e.tag == tagExifIFD || e.tag == tagInteropIFD:
		if e.count > 1 || !isPointer {
			return malformed("tiff sub-IFD pointer")
		}
		return w.walkIFD(w.bo.Uint32(e.value[:]), depth+1, e.tag)
	case e.tag == tagSubIFDs && w.a100 && parent == 0 && e.typ == 4 && e.count == 1 && !w.isTable(w.bo.Uint32(e.value[:])):
		return w.tiles([]uint32{w.bo.Uint32(e.value[:])}, nil, 0, false)
	case e.tag == tagSubIFDs || e.typ == 13 || privateIFDs[e.tag] && isPointer && e.count <= 1:
		if !isPointer {
			return malformed("tiff SubIFDs unexpected type %d", e.typ)
		}
		subs, err := w.uints(e, maxIFDs)
		if err != nil {
			return err
		}
		for _, sub := range subs {
			if err := w.walkIFD(sub, depth+1, e.tag); err != nil {
				return err
			}
		}
	case e.tag == tagSonyMRWInfo && parent == tagDNGPrivateData:
		r, err := w.valueRange(e)
		if err != nil {
			return err
		}
		return w.minoltaBlock(r[0])
	default:
		return w.value(e, parent)
	}
	return nil
}

// jpegValue cleans a value that is itself a JPEG, such as Panasonic's
// JpgFromRaw or the tables shared by JPEG tiles. One that does not parse is
// zeroed, unless the picture depends on it.
func (w *tiffWalk) jpegValue(e tiffEntry, r [2]int64) error {
	if err := w.peek(); err != nil {
		return err
	}
	found, err := w.jpegs.starts(r[0])
	if err != nil || !found {
		return err
	}
	return w.cleanJPEG(span{r[0], r[1]}, e.tag != tagJPEGTables)
}

// cleanJPEG cleans the JPEG in at, or zeroes it when it does not parse and the
// main picture can do without it.
func (w *tiffWalk) cleanJPEG(at span, expendable bool) error {
	err := w.jpegs.clean(at, true)
	if errors.Is(err, ErrMalformed) && expendable {
		w.zero([2]int64{at.lo, at.hi})
		return nil
	}
	return err
}

// images cleans the JPEGs that a table points to: a preview, or strips and tiles
// that are JPEG files of their own. Tables that do not describe an image may use
// the same tag numbers for something else, so there only what is found is cleaned.
func (w *tiffWalk) images(entries []tiffEntry, first bool, parent uint16) error {
	describesImage := parent == 0 || parent == tagSubIFDs
	values := map[uint16][]uint32{}
	for _, e := range entries {
		switch e.tag {
		case tagNewSubfileType, tagCompression, tagJPEGOffset, tagJPEGLength,
			tagStripOffsets, tagStripByteCounts, tagTileOffsets, tagTileByteCounts:
			_, twice := values[e.tag]
			if twice && describesImage {
				return malformed("tiff tag %#x appears twice", e.tag)
			}
			v, err := w.uints(e, maxTIFFTiles)
			if errors.Is(err, ErrMalformed) && !describesImage {
				continue
			}
			if err != nil {
				return err
			}
			if w.values += len(v); w.values > maxTIFFValues {
				return unsupported("tiff has too many strips or tiles")
			}
			values[e.tag] = v
		}
	}
	one := func(tag uint16) uint32 {
		if v := values[tag]; len(v) > 0 {
			return v[0]
		}
		return 0
	}
	expendable := !first || one(tagNewSubfileType)&1 != 0
	if off := int64(one(tagJPEGOffset)); off != 0 {
		found, err := w.jpegs.starts(w.base + off)
		if err == nil && (found || describesImage) {
			err = w.preview(off, int64(one(tagJPEGLength)), found, expendable)
		}
		if err != nil {
			return err
		}
	}
	expendable = one(tagNewSubfileType)&1 != 0
	for _, tags := range [][2]uint16{{tagStripOffsets, tagStripByteCounts}, {tagTileOffsets, tagTileByteCounts}} {
		if err := w.tiles(values[tags[0]], values[tags[1]], one(tagCompression), expendable); err != nil {
			return err
		}
	}
	return nil
}

// preview cleans the JPEG that JPEGInterchangeFormat points to, where found says
// that one starts.
func (w *tiffWalk) preview(off, n int64, found, expendable bool) error {
	lo, end := w.base+off, w.base+w.size
	switch {
	case n == 0 && found:
		// Without a length, the image runs to wherever it ends.
		return w.jpegs.clean(span{lo, end}, false)
	case n == 0 || off >= w.size:
		return nil
	case !found && !expendable:
		return malformed("tiff JPEG image does not start with one")
	case !found:
		w.zero([2]int64{lo, min(lo+n, end)})
		return nil
	}
	return w.cleanJPEG(span{lo, min(lo+n, end)}, expendable)
}

// tiles cleans the strips or tiles that open like a JPEG or another image file.
// Without a JPEG compression the first is likely chance, so they are left alone if
// they do not parse.
func (w *tiffWalk) tiles(offsets, lengths []uint32, compression uint32, expendable bool) error {
	isJPEG := compression == 6 || compression == 7 || compression == 99 || compression == 34892
	order := make([]int, len(offsets))
	for i := range order {
		order[i] = i
	}
	// In the order of the file, so that each part of it is read once.
	slices.SortFunc(order, func(a, b int) int { return cmp.Compare(offsets[a], offsets[b]) })
	for _, i := range order {
		lo, hi := w.base+int64(offsets[i]), w.base+w.size
		head, err := w.jpegs.opening(lo)
		if err != nil {
			return err
		}
		isJXL := bytes.HasPrefix(head, []byte(jxlSignature))
		if !isJPEGFile(head) && !isJXL && !isImageFile(head) {
			continue
		}
		// A reader may go on past a strip that claims to be empty.
		exact := i < len(lengths) && lengths[i] > 0
		if exact {
			hi = min(hi, lo+int64(lengths[i]))
		}
		switch {
		case !isJPEGFile(head):
			err = w.imageFileTile(span{lo, hi}, exact, head)
		case !isJPEG || !exact:
			err = w.jpegs.clean(span{lo, hi}, exact)
			if !isJPEG && errors.Is(err, ErrMalformed) {
				err = nil
			}
		default:
			err = w.cleanJPEG(span{lo, hi}, expendable)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// sonyPrivate cleans what the DNGPrivateData tag points to in a RAW file that is
// not a DNG. Sony's ARW and SR2 files keep there the offset of a table
// (SR2Private) or of a Minolta block, which decoders need for the white balance
// and black level, so its entries are cleaned like those of any other table.
func (w *tiffWalk) sonyPrivate(off uint32, depth int) error {
	if off == 0 {
		return nil
	}
	if int64(off) > w.size-4 {
		return malformed("tiff private data out of bounds")
	}
	head, err := readAt(w.src, w.base+int64(off), 4, "tiff private data")
	if err != nil {
		return err
	}
	if string(head[:3]) == "\x00MR" {
		return w.minoltaBlock(w.base + int64(off))
	}
	return w.walkIFD(off, depth+1, tagDNGPrivateData)
}

// minoltaBlock zeroes the parts of the Minolta RAW header at off that are not
// the sensor layout (PRD), white balance (WBG) or processing settings (RIF).
// Among them is TTW, which holds a whole Exif structure.
func (w *tiffWalk) minoltaBlock(off int64) error {
	if err := w.peek(); err != nil {
		return err
	}
	end := w.base + w.size
	head, err := readAt(w.src, off, 8, "minolta header")
	if err != nil {
		return err
	}
	var bo binary.ByteOrder = binary.BigEndian
	switch string(head[:4]) {
	case "\x00MRM":
	case "\x00MRI":
		bo = binary.LittleEndian
	default:
		return malformed("minolta header")
	}
	if n := int64(bo.Uint32(head[4:])); n <= end-off-8 {
		end = off + 8 + n
	} else {
		return malformed("minolta header out of bounds")
	}
	off += 8
	for range maxIFDs {
		if off+8 > end {
			w.zero([2]int64{off, end})
			return nil
		}
		if head, err = readAt(w.src, off, 8, "minolta block"); err != nil {
			return err
		}
		n := int64(bo.Uint32(head[4:]))
		if n > end-off-8 {
			return malformed("minolta block out of bounds")
		}
		switch string(head[:4]) {
		case "\x00PRD", "\x00WBG", "\x00RIF":
		default:
			w.zero([2]int64{off + 8, off + 8 + n})
		}
		off += 8 + n
	}
	return malformed("minolta header has too many blocks")
}
