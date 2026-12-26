package tagwrite

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
)

type mp4Box struct {
	typ     string
	off     int
	hdrSize int
	size    int
	payload []byte
}

func parseMP4Boxes(data []byte) ([]mp4Box, error) {
	var boxes []mp4Box
	for pos := 0; pos < len(data); {
		if pos+8 > len(data) {
			return nil, fmt.Errorf("%w: truncated MP4 box header at %d", ErrInvalidContainer, pos)
		}
		sz32 := binary.BigEndian.Uint32(data[pos : pos+4])
		typ := string(data[pos+4 : pos+8])
		hdrSize := 8
		var size int
		switch sz32 {
		case 0:
			size = len(data) - pos
		case 1:
			if pos+16 > len(data) {
				return nil, fmt.Errorf("%w: truncated MP4 64-bit box header %q", ErrInvalidContainer, typ)
			}
			sz64 := binary.BigEndian.Uint64(data[pos+8 : pos+16])
			if sz64 < 16 || sz64 > uint64(len(data)-pos) {
				return nil, fmt.Errorf("%w: invalid MP4 64-bit box size %q", ErrInvalidContainer, typ)
			}
			hdrSize = 16
			size = int(sz64) //nolint:gosec // G115: sz64 <= len(data)-pos verified above.
		default:
			if int(sz32) < 8 || pos+int(sz32) > len(data) {
				return nil, fmt.Errorf("%w: invalid MP4 box %q size %d", ErrInvalidContainer, typ, sz32)
			}
			size = int(sz32)
		}
		if len(boxes) == maxMP4Boxes {
			return nil, fmt.Errorf("%w: more than %d MP4 boxes", ErrMutationRefused, maxMP4Boxes)
		}
		boxes = append(boxes, mp4Box{
			typ:     typ,
			off:     pos,
			hdrSize: hdrSize,
			size:    size,
			payload: data[pos+hdrSize : pos+size],
		})
		pos += size
	}
	return boxes, nil
}

// parseMP4Items returns the items of an ilst.
func parseMP4Items(ilst []byte) ([]mp4Box, error) {
	items, err := parseMP4Boxes(ilst)
	if err != nil {
		return nil, err
	}
	text := 0
	for _, it := range items {
		if it.typ != "covr" {
			text += it.size
		}
	}
	if len(items) > maxTagItems || text > maxTagText {
		return nil, fmt.Errorf("%w: too many MP4 tags", ErrMutationRefused)
	}
	return items, nil
}

// mp4Children returns the boxes in b and how many bytes precede them: a meta box
// starts with a version and flags.
func mp4Children(b mp4Box) (boxes []mp4Box, skip int, err error) {
	if b.typ == "meta" {
		skip = min(4, len(b.payload))
	}
	boxes, err = parseMP4Boxes(b.payload[skip : len(b.payload)-len(mp4BoxEnd(b))])
	return boxes, skip, err
}

// mp4BoxEnd returns the zero that may end the user data of a QuickTime file in
// place of another box.
func mp4BoxEnd(b mp4Box) []byte {
	if b.typ != "udta" {
		return nil
	}
	pos := 0
	for left := len(b.payload); left >= 8; left = len(b.payload) - pos {
		size := int64(binary.BigEndian.Uint32(b.payload[pos:]))
		if size < 8 || size > int64(left) {
			return nil // A large or a damaged box ends the list.
		}
		pos += int(size)
	}
	if end := b.payload[pos:]; len(end) == 4 && binary.BigEndian.Uint32(end) == 0 {
		return end
	}
	return nil
}

func buildMP4Box(typ string, payload []byte) []byte {
	total := uint64(8) + uint64(len(payload))
	if total <= math.MaxUint32 {
		out := make([]byte, 8+len(payload))
		binary.BigEndian.PutUint32(out[0:4], uint32(total)) //nolint:gosec // G115: checked <= MaxUint32.
		copy(out[4:8], typ)
		copy(out[8:], payload)
		return out
	}
	out := make([]byte, 16+len(payload))
	binary.BigEndian.PutUint32(out[0:4], 1)
	copy(out[4:8], typ)
	binary.BigEndian.PutUint64(out[8:16], total+8)
	copy(out[16:], payload)
	return out
}

// resizeMP4Box writes the size of a box into its header, in the form it has.
func resizeMP4Box(header []byte, size int) error {
	switch binary.BigEndian.Uint32(header) {
	case 0: // reaches the end of the file
	case 1:
		binary.BigEndian.PutUint64(header[8:16], uint64(size)) //nolint:gosec // G115: a length is not negative.
	default:
		if uint64(size) > math.MaxUint32 { //nolint:gosec // G115: a length is not negative.
			return fmt.Errorf("%w: MP4 box size overflow", ErrInvalidContainer)
		}
		binary.BigEndian.PutUint32(header, uint32(size)) //nolint:gosec // G115: checked above.
	}
	return nil
}

// ReadMP4 reads moov/udta/meta/ilst tags and cover art from an MP4/M4A/M4B buffer.
func ReadMP4(data []byte) (map[string][]string, *CoverArt, error) {
	ilst, err := findMP4Ilst(data)
	if err != nil {
		return nil, nil, err
	}
	return parseMP4Ilst(ilst)
}

// findMP4Ilst returns the payload of the first moov/udta/meta/ilst, nil for none.
func findMP4Ilst(data []byte) ([]byte, error) {
	top, err := parseMP4Boxes(data)
	if err != nil {
		return nil, err
	}
	path, err := findMP4TagPath(top)
	if err != nil || len(path) < len(mp4TagPath) {
		return nil, err
	}
	return path[len(path)-1].payload, nil
}

var mp4TagPath = []string{"moov", "udta", "meta", "ilst"}

// findMP4TagPath returns the boxes that lead to the first ilst, as far as the
// file has them. Their off is the place in the file.
func findMP4TagPath(top []mp4Box) ([]mp4Box, error) {
	var find func(boxes []mp4Box, base, depth int) ([]mp4Box, error)
	find = func(boxes []mp4Box, base, depth int) ([]mp4Box, error) {
		var best []mp4Box
		for _, box := range boxes {
			if box.typ != mp4TagPath[depth] || box.typ == "meta" && len(box.payload) < 4 {
				continue
			}
			box.off += base
			path := []mp4Box{box}
			if depth+1 < len(mp4TagPath) {
				children, skip, err := mp4Children(box)
				if err != nil {
					return nil, err
				}
				rest, err := find(children, box.off+box.hdrSize+skip, depth+1)
				if err != nil {
					return nil, err
				}
				path = append(path, rest...)
			}
			if len(path) > len(best) {
				best = path
			}
			if len(best) == len(mp4TagPath)-depth {
				break
			}
		}
		return best, nil
	}
	return find(top, 0, 0)
}

// WriteMP4 updates moov/udta/meta/ilst in an MP4/M4A/M4B buffer, preserving
// QuickTime/Nero chpl chapters and all other atoms untouched, and shifting
// the file offsets of the media whenever moov changes size.
func WriteMP4(data []byte, updates map[string][]string, cover *CoverArt, opts WriteOptions) ([]byte, error) {
	top, err := parseMP4Boxes(data)
	if err != nil {
		return nil, err
	}
	path, err := findMP4TagPath(top)
	if err != nil {
		return nil, err
	}
	if len(path) == 0 {
		return nil, fmt.Errorf("%w: MP4 missing moov atom", ErrInvalidContainer)
	}
	edit := newMP4TagEdit(updates, cover, opts)

	// from and to are the part of the file that box replaces.
	last := path[len(path)-1]
	from := last.off + last.size - len(mp4BoxEnd(last))
	to := from
	var existing, box []byte
	parents := path
	if last.typ == "ilst" {
		from, existing, parents = last.off, last.payload, path[:len(path)-1]
	}
	items, err := edit.apply(existing)
	if err != nil {
		return nil, err
	}
	switch {
	case len(items) == 0 && last.typ != "ilst":
	case len(items) == 0:
		// An undo leaves no trace of the boxes that a write added.
		meta, udta := path[2], path[1]
		if bytes.Equal(meta.payload, slices.Concat(make([]byte, 4), defaultMP4Hdlr(), data[last.off:last.off+last.size])) {
			from, parents = meta.off, path[:2]
			if len(udta.payload) == meta.size {
				from, parents = udta.off, path[:1]
			}
		} else {
			box = slices.Clone(data[last.off : last.off+last.hdrSize])
			if err := resizeMP4Box(box, last.hdrSize); err != nil {
				return nil, err
			}
		}
	default:
		box = buildMP4Box("ilst", items)
		if last.typ == "ilst" {
			box = append(slices.Clone(data[last.off:last.off+last.hdrSize]), items...)
			if err := resizeMP4Box(box, len(box)); err != nil {
				return nil, err
			}
		}
		if last.typ == "moov" || last.typ == "udta" {
			box = buildMP4Box("meta", slices.Concat(make([]byte, 4), defaultMP4Hdlr(), box))
		}
		if last.typ == "moov" {
			box = buildMP4Box("udta", box)
		}
	}

	out := slices.Concat(data[:from], box, data[to:])
	delta := len(box) - (to - from)
	for _, parent := range parents {
		if err := resizeMP4Box(out[parent.off:], parent.size+delta); err != nil {
			return nil, err
		}
	}
	if moov := path[0]; delta != 0 {
		if err := shiftMP4Offsets(out, moov.off+moov.size, delta); err != nil {
			return nil, err
		}
	}
	if err := verifyMP4(data, out, edit.restored, edit.replaces); err != nil {
		return nil, err
	}
	return out, nil
}

// mp4Offset is a field that says where in the file data is. The place is base
// plus the value of the field.
type mp4Offset struct {
	at, width int
	signed    bool
	base      int64
}

func (o mp4Offset) value(data []byte) int64 {
	field := data[o.at : o.at+o.width]
	switch {
	case o.width == 8:
		return o.base + int64(binary.BigEndian.Uint64(field)) //nolint:gosec // G115: callers refuse a negative place.
	case o.signed:
		return o.base + int64(int32(binary.BigEndian.Uint32(field))) //nolint:gosec // G115: the field is signed.
	default:
		return o.base + int64(binary.BigEndian.Uint32(field))
	}
}

func (o mp4Offset) set(data []byte, place int64) error {
	field, value := data[o.at:o.at+o.width], place-o.base
	low, high := int64(0), int64(math.MaxUint32)
	if o.signed {
		low, high = math.MinInt32, math.MaxInt32
	}
	switch {
	case o.width == 8 && value >= 0:
		binary.BigEndian.PutUint64(field, uint64(value)) //nolint:gosec // G115: checked above.
	case o.width == 4 && value >= low && value <= high:
		binary.BigEndian.PutUint32(field, uint32(value)) //nolint:gosec // G115: checked above.
	default:
		return fmt.Errorf("%w: MP4 offset overflow after moov resize", ErrInvalidContainer)
	}
	return nil
}

// shiftMP4Offsets moves each file offset at or after threshold by delta. data
// is the file after the change, so its boxes parse.
func shiftMP4Offsets(data []byte, threshold, delta int) error {
	top, err := parseMP4Boxes(data)
	if err != nil {
		return err
	}
	for _, box := range top {
		if box.off < threshold+delta && (box.typ == "sidx" || box.typ == "moof") {
			return fmt.Errorf("%w: MP4 fragments come before the moov atom", ErrMutationRefused)
		}
		offsets, err := mp4Offsets(box, int64(threshold))
		if err != nil {
			return err
		}
		for _, offset := range offsets {
			place := offset.value(data)
			if place < 0 {
				return fmt.Errorf("%w: MP4 offset out of range", ErrInvalidContainer)
			}
			if place >= int64(threshold) {
				if err := offset.set(data, place+int64(delta)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// mp4Offsets returns the fields of a box that hold a place in the file. Data of
// a fragment is relative to a base, which stays when it is before threshold.
func mp4Offsets(top mp4Box, threshold int64) ([]mp4Offset, error) {
	var out []mp4Offset
	truncated := func(typ string) error {
		return fmt.Errorf("%w: truncated %s atom", ErrInvalidContainer, typ)
	}
	// table reads the count at p[head:] and adds one field of each entry.
	table := func(b mp4Box, start, head, entry, field int, offset mp4Offset) error {
		p := b.payload
		if len(p) < head+4 {
			return truncated(b.typ)
		}
		count := int64(binary.BigEndian.Uint32(p[head:]))
		if count > int64((len(p)-head-4)/entry) {
			return fmt.Errorf("%w: %s entry count exceeds atom size", ErrInvalidContainer, b.typ)
		}
		if int64(len(out))+count > maxMP4Offsets {
			return fmt.Errorf("%w: more than %d MP4 media offsets", ErrMutationRefused, maxMP4Offsets)
		}
		for i := range int(count) {
			offset.at = start + head + 4 + i*entry + field
			out = append(out, offset)
		}
		return nil
	}
	saio := func(b mp4Box, start int, base int64) error {
		if len(b.payload) < 4 {
			return truncated("saio")
		}
		head, width := 4, 4
		if b.payload[3]&1 != 0 {
			head = 12
		}
		if b.payload[0] == 1 {
			width = 8
		}
		return table(b, start, head, width, 0, mp4Offset{width: width, base: base})
	}

	var walk func(boxes []mp4Box, base, depth int) error
	walk = func(boxes []mp4Box, base, depth int) error {
		if depth == maxMP4Depth {
			return fmt.Errorf("%w: MP4 boxes nested too deeply", ErrMutationRefused)
		}
		dataBase, relative := int64(0), true
		sized := false
		for _, b := range boxes {
			start := base + b.off + b.hdrSize
			var err error
			switch b.typ {
			case "moov", "trak", "mdia", "minf", "stbl", "moof", "traf", "mfra", "meta":
				skip := 0
				if b.typ == "meta" {
					if skip = 4; len(b.payload) < 4 || string(b.payload[4:min(8, len(b.payload))]) == "hdlr" {
						skip = 0 // QuickTime has no version there.
					}
				}
				var children []mp4Box
				if children, err = parseMP4Boxes(b.payload[skip:]); err == nil {
					err = walk(children, start+skip, depth+1)
				}
			case "stco":
				err = table(b, start, 4, 4, 0, mp4Offset{width: 4})
			case "co64":
				err = table(b, start, 4, 8, 0, mp4Offset{width: 8})
			case "saio":
				if top.typ != "moof" || !relative {
					err = saio(b, start, dataBase)
				}
			case "iloc", "cmov":
				err = fmt.Errorf("%w: MP4 file with a %s atom", ErrMutationRefused, b.typ)
			case "tfhd":
				// Flag 1 says a base data offset follows the track ID.
				if len(b.payload) < 4 || b.payload[3]&1 == 0 {
					continue
				}
				if len(b.payload) < 16 {
					return truncated("tfhd")
				}
				field := mp4Offset{at: 8, width: 8}
				dataBase = field.value(b.payload)
				field.at += start
				out = append(out, field)
				relative = dataBase >= threshold
			case "trun":
				if relative {
					continue
				}
				// Flag 1 says a data offset follows the sample count. Data of
				// a later run without one follows the run before.
				if len(b.payload) >= 12 && b.payload[3]&1 != 0 {
					out = append(out, mp4Offset{at: start + 8, width: 4, signed: true, base: dataBase})
					sized = true
				} else if !sized {
					err = fmt.Errorf("%w: MP4 fragment without a data offset", ErrMutationRefused)
				}
			case "tfra":
				p := b.payload
				if len(p) < 16 {
					return truncated("tfra")
				}
				width := 4
				if p[0] == 1 {
					width = 8
				}
				// Each entry is a time, the moof offset and three numbers of 1 to 4 bytes.
				sizes := p[11]
				entry := 2*width + int(sizes>>4&3) + int(sizes>>2&3) + int(sizes&3) + 3
				err = table(b, start, 12, entry, width, mp4Offset{width: width})
			}
			if err != nil {
				return err
			}
		}
		return nil
	}
	if top.typ == "mdat" {
		return nil, nil
	}
	err := walk([]mp4Box{top}, 0, 0)
	return out, err
}

func defaultMP4Hdlr() []byte {
	// Fullbox version/flags(4) + pre_defined(4) + handler_type("mdir") + manufacturer("appl") + reserved(8) + name("\0")
	p := make([]byte, 25)
	copy(p[8:12], "mdir")
	copy(p[12:16], "appl")
	return buildMP4Box("hdlr", p)
}

func parseMP4Ilst(payload []byte) (map[string][]string, *CoverArt, error) {
	items, err := parseMP4Items(payload)
	if err != nil {
		return nil, nil, err
	}
	tags := make(map[string][]string)
	var cover *CoverArt
	for _, it := range items {
		if it.typ == "covr" {
			dataBoxes, err := parseMP4Boxes(it.payload)
			if err != nil {
				continue
			}
			for _, db := range dataBoxes {
				if db.typ == "data" && len(db.payload) >= 8 {
					dt := binary.BigEndian.Uint32(db.payload[0:4])
					mime := "image/jpeg"
					if dt == 14 {
						mime = "image/png"
					}
					cover = &CoverArt{
						MIMEType:    mime,
						PictureType: 3,
						Data:        append([]byte(nil), db.payload[8:]...),
					}
					break
				}
			}
			continue
		}
		key, vals := decodeMP4IlstItem(it)
		if key != "" && len(vals) > 0 {
			tags[key] = append(tags[key], vals...)
		}
	}
	return tags, cover, nil
}

func decodeMP4IlstItem(it mp4Box) (string, []string) {
	sub, err := parseMP4Boxes(it.payload)
	if err != nil {
		return "", nil
	}
	if it.typ == "----" {
		var mean, name string
		var vals []string
		for _, s := range sub {
			switch s.typ {
			case "mean":
				if len(s.payload) > 4 {
					mean = legacyText(string(s.payload[4:]))
				}
			case "name":
				if len(s.payload) > 4 {
					name = legacyText(string(s.payload[4:]))
				}
			case "data":
				if len(s.payload) >= 8 {
					vals = append(vals, mp4Text(binary.BigEndian.Uint32(s.payload[0:4]), s.payload[8:]))
				}
			}
		}
		if name == "" {
			return "", nil
		}
		return "----:" + mean + ":" + name, vals
	}

	var vals []string
	for _, s := range sub {
		if s.typ != "data" || len(s.payload) < 8 {
			continue
		}
		dt := binary.BigEndian.Uint32(s.payload[0:4])
		raw := s.payload[8:]
		switch {
		case it.typ == "trkn" || it.typ == "disk":
			if len(raw) >= 6 {
				num := binary.BigEndian.Uint16(raw[2:4])
				tot := binary.BigEndian.Uint16(raw[4:6])
				if tot > 0 {
					vals = append(vals, fmt.Sprintf("%d/%d", num, tot))
				} else {
					vals = append(vals, strconv.Itoa(int(num)))
				}
			}
		case dt == 1: // UTF-8
			vals = append(vals, string(raw))
		case dt == 21 || dt == 22: // signed/unsigned integer
			switch len(raw) {
			case 1:
				vals = append(vals, strconv.Itoa(int(raw[0])))
			case 2:
				vals = append(vals, strconv.Itoa(int(binary.BigEndian.Uint16(raw))))
			case 4:
				vals = append(vals, strconv.FormatUint(uint64(binary.BigEndian.Uint32(raw)), 10))
			}
		default:
			if len(raw) > 0 {
				vals = append(vals, mp4Text(dt, raw))
			}
		}
	}
	return normalizeMP4Key(it.typ), vals
}

// mp4Text decodes the text of a data atom of the given type.
func mp4Text(dataType uint32, raw []byte) string {
	if dataType != 2 && dataType != 5 { // UTF-16 and its sort form
		return string(raw)
	}
	if bytes.HasPrefix(raw, []byte{0xFF, 0xFE}) {
		return decodeUTF16(raw[2:], true)
	}
	return decodeUTF16(bytes.TrimPrefix(raw, []byte{0xFE, 0xFF}), false)
}

// mp4TagEdit is a change of the items of an ilst.
type mp4TagEdit struct {
	updates map[string][]string
	cover   *CoverArt
	restore []RawTag
	// restoredKeys and restored are the keys and the bytes of restore.
	restoredKeys map[string]bool
	restored     map[string]int
}

func newMP4TagEdit(updates map[string][]string, cover *CoverArt, opts WriteOptions) mp4TagEdit {
	edit := mp4TagEdit{updates: make(map[string][]string, len(updates)), cover: cover, restore: opts.Restore}
	edit.restoredKeys, edit.restored = restoredTags(opts.Restore, strings.ToLower)
	for k, vals := range updates {
		if len(vals) == 0 && !opts.AllowClear {
			continue
		}
		edit.updates[normalizeMP4Key(k)] = vals
	}
	return edit
}

// replaces reports whether the edit replaces or removes the item.
func (e mp4TagEdit) replaces(it mp4Box) bool {
	if it.typ == "covr" {
		return e.cover != nil
	}
	key, _ := decodeMP4IlstItem(it)
	if key == "" {
		return false
	}
	// An undo finds tags whatever their case, so a write does too.
	replaced := false
	for update := range e.updates {
		replaced = replaced || strings.EqualFold(update, key)
	}
	return replaced || e.restoredKeys[strings.ToLower(key)]
}

// apply returns the items of an ilst after the edit.
func (e mp4TagEdit) apply(existing []byte) ([]byte, error) {
	boxes, err := parseMP4Items(existing)
	if err != nil {
		return nil, err
	}
	var items [][]byte
	for _, it := range boxes {
		if !e.replaces(it) {
			items = append(items, existing[it.off:it.off+it.size])
		}
	}

	sortedKeys := make([]string, 0, len(e.updates))
	for k := range e.updates {
		sortedKeys = append(sortedKeys, k)
	}
	sort.Strings(sortedKeys)
	for _, k := range sortedKeys {
		vals := e.updates[k]
		if len(vals) == 0 || holdsTag(e.restore, k) {
			continue
		}
		if err := checkText(k, vals); err != nil {
			return nil, err
		}
		// The replaced item is already gone, so skipping one here would lose it.
		itemBytes := encodeMP4IlstItem(k, vals)
		if len(itemBytes) == 0 {
			return nil, fmt.Errorf("%w: cannot encode MP4 tag %q", ErrMutationRefused, k)
		}
		items = append(items, itemBytes)
	}
	restored := make([][]byte, len(e.restore))
	for i, tag := range e.restore {
		restored[i] = tag.Data
	}
	items = placeRestored(items, restored, e.restore)

	if e.cover != nil && len(e.cover.Data) > 0 {
		dt := uint32(13) // JPEG
		if strings.Contains(strings.ToLower(e.cover.MIMEType), "png") {
			dt = 14
		}
		items = append(items, buildMP4Box("covr", buildMP4DataBox(dt, e.cover.Data)))
	}
	return slices.Concat(items...), nil
}

func normalizeMP4Key(k string) string {
	if strings.HasPrefix(k, "TXXX:") {
		return "----:com.apple.iTunes:" + k[5:]
	}
	// Tag maps spell the atom's 0xA9 lead byte as "©" so keys stay valid UTF-8.
	if len(k) == 4 && k[0] == 0xA9 {
		return "©" + k[1:]
	}
	return k
}

func buildMP4DataBox(dataType uint32, raw []byte) []byte {
	p := make([]byte, 8+len(raw))
	binary.BigEndian.PutUint32(p[0:4], dataType)
	copy(p[8:], raw)
	return buildMP4Box("data", p)
}

func encodeMP4IlstItem(key string, vals []string) []byte {
	if strings.HasPrefix(key, "----:") {
		rest := key[5:]
		mean := "com.apple.iTunes"
		name := rest
		if idx := strings.IndexByte(rest, ':'); idx >= 0 {
			mean = rest[:idx]
			name = rest[idx+1:]
		}
		var body bytes.Buffer
		meanPayload := append([]byte{0, 0, 0, 0}, mean...)
		namePayload := append([]byte{0, 0, 0, 0}, name...)
		body.Write(buildMP4Box("mean", meanPayload))
		body.Write(buildMP4Box("name", namePayload))
		for _, v := range vals {
			body.Write(buildMP4DataBox(1, []byte(v)))
		}
		return buildMP4Box("----", body.Bytes())
	}

	typ := key
	if rest, ok := strings.CutPrefix(key, "©"); ok {
		typ = "\xa9" + rest
	}
	if len(typ) != 4 {
		return nil
	}

	var body bytes.Buffer
	switch key {
	case "tvsn", "tves":
		n, err := strconv.ParseUint(strings.TrimSpace(vals[0]), 10, 32)
		if err != nil {
			return nil
		}
		body.Write(buildMP4DataBox(21, binary.BigEndian.AppendUint32(nil, uint32(n))))
	case "trkn", "disk":
		num, tot := parseMP4Pair(vals[0])
		sz := 6
		if key == "trkn" {
			sz = 8
		}
		raw := make([]byte, sz)
		binary.BigEndian.PutUint16(raw[2:4], num)
		binary.BigEndian.PutUint16(raw[4:6], tot)
		body.Write(buildMP4DataBox(0, raw))
	case "tmpo":
		n, _ := strconv.Atoi(strings.TrimSpace(vals[0]))
		if n < 0 {
			n = 0
		}
		if n > math.MaxUint16 {
			n = math.MaxUint16
		}
		var raw [2]byte
		binary.BigEndian.PutUint16(raw[:], uint16(n)) //nolint:gosec // G115: bounded above.
		body.Write(buildMP4DataBox(21, raw[:]))
	case "cpil", "pcst", "rtng", "stik":
		v := strings.ToLower(strings.TrimSpace(vals[0]))
		var b byte
		if v == "true" || v == "1" {
			b = 1
		} else if n, err := strconv.Atoi(v); err == nil && n >= 0 && n <= 255 {
			b = byte(n)
		}
		body.Write(buildMP4DataBox(21, []byte{b}))
	default:
		for _, v := range vals {
			body.Write(buildMP4DataBox(1, []byte(v)))
		}
	}
	return buildMP4Box(typ, body.Bytes())
}

func parseMP4Pair(s string) (uint16, uint16) {
	parts := strings.SplitN(strings.TrimSpace(s), "/", 2)
	n1, _ := strconv.Atoi(strings.TrimSpace(parts[0]))
	n2 := 0
	if len(parts) == 2 {
		n2, _ = strconv.Atoi(strings.TrimSpace(parts[1]))
	}
	if n1 < 0 {
		n1 = 0
	}
	if n1 > math.MaxUint16 {
		n1 = math.MaxUint16
	}
	if n2 < 0 {
		n2 = 0
	}
	if n2 > math.MaxUint16 {
		n2 = math.MaxUint16
	}
	return uint16(n1), uint16(n2) //nolint:gosec // G115: bounded above.
}
