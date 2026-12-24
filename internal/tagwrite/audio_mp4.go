package tagwrite

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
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
	for _, b := range top {
		if b.typ != "moov" {
			continue
		}
		moovChildren, err := parseMP4Boxes(b.payload)
		if err != nil {
			return nil, err
		}
		for _, mc := range moovChildren {
			if mc.typ != "udta" {
				continue
			}
			udtaChildren, err := parseMP4Boxes(mc.payload)
			if err != nil {
				return nil, err
			}
			for _, uc := range udtaChildren {
				if uc.typ != "meta" || len(uc.payload) < 4 {
					continue
				}
				metaChildren, err := parseMP4Boxes(uc.payload[4:])
				if err != nil {
					return nil, err
				}
				for _, it := range metaChildren {
					if it.typ == "ilst" {
						return it.payload, nil
					}
				}
			}
		}
	}
	return nil, nil
}

// WriteMP4 updates moov/udta/meta/ilst in an MP4/M4A/M4B buffer, preserving
// QuickTime/Nero chpl chapters and all other atoms untouched, and shifting
// stco/co64 chunk offsets safely whenever moov changes size.
func WriteMP4(data []byte, updates map[string][]string, cover *CoverArt, opts WriteOptions) ([]byte, error) {
	top, err := parseMP4Boxes(data)
	if err != nil {
		return nil, err
	}
	moovIdx := -1
	for i, b := range top {
		if b.typ == "moov" {
			moovIdx = i
			break
		}
	}
	if moovIdx < 0 {
		return nil, fmt.Errorf("%w: MP4 missing moov atom", ErrInvalidContainer)
	}

	oldMoov := top[moovIdx]
	oldMoovEnd := oldMoov.off + oldMoov.size

	newMoovPayload, err := rewriteMP4MoovPayload(oldMoov.payload, updates, cover, opts)
	if err != nil {
		return nil, err
	}
	newMoovBox := buildMP4Box("moov", newMoovPayload)
	delta := int64(len(newMoovBox)) - int64(oldMoov.size)

	// If moov grew or shrank, shift every absolute offset pointing at/after oldMoovEnd.
	if delta != 0 {
		patchedPayload, err := shiftMP4ChunkOffsets(newMoovPayload, int64(oldMoovEnd), delta)
		if err != nil {
			return nil, err
		}
		newMoovBox = buildMP4Box("moov", patchedPayload)
	}

	var out bytes.Buffer
	for i, b := range top {
		if i == moovIdx {
			out.Write(newMoovBox)
			continue
		}
		start := out.Len()
		out.Write(data[b.off : b.off+b.size])
		if delta != 0 {
			box := out.Bytes()[start:]
			if err := shiftMP4FragmentOffsets(b, box[b.hdrSize:], int64(oldMoovEnd), delta); err != nil {
				return nil, err
			}
		}
	}
	return out.Bytes(), nil
}

// shiftMP4FragmentOffsets shifts the absolute offsets of a fragmented file in
// place: the base data offset of a track fragment and the fragment positions
// of the random access index. payload is the payload of the top-level box b.
func shiftMP4FragmentOffsets(b mp4Box, payload []byte, threshold, delta int64) error {
	switch b.typ {
	case "sidx":
		if int64(b.off) < threshold {
			return fmt.Errorf("%w: the MP4 segment index is before the moov atom", ErrMutationRefused)
		}
	case "moof":
		trafs, err := parseMP4Boxes(payload)
		if err != nil {
			return err
		}
		for _, traf := range trafs {
			if traf.typ != "traf" {
				continue
			}
			boxes, err := parseMP4Boxes(traf.payload)
			if err != nil {
				return err
			}
			for _, tfhd := range boxes {
				// Flag 1 says a base data offset follows the track ID.
				if tfhd.typ != "tfhd" || len(tfhd.payload) < 4 || tfhd.payload[3]&1 == 0 {
					continue
				}
				if len(tfhd.payload) < 16 {
					return fmt.Errorf("%w: truncated tfhd atom", ErrInvalidContainer)
				}
				if err := shiftMP4Offset(tfhd.payload[8:16], threshold, delta); err != nil {
					return err
				}
			}
		}
	case "mfra":
		boxes, err := parseMP4Boxes(payload)
		if err != nil {
			return err
		}
		for _, tfra := range boxes {
			if tfra.typ != "tfra" {
				continue
			}
			p := tfra.payload
			if len(p) < 16 {
				return fmt.Errorf("%w: truncated tfra atom", ErrInvalidContainer)
			}
			width := 4
			if p[0] == 1 {
				width = 8
			}
			// Each entry is a time, the moof offset and three numbers of 1 to 4 bytes.
			sizes := p[11]
			entry := 2*width + int(sizes>>4&3) + int(sizes>>2&3) + int(sizes&3) + 3
			count := int(binary.BigEndian.Uint32(p[12:16]))
			if count > (len(p)-16)/entry {
				return fmt.Errorf("%w: tfra entry count exceeds atom size", ErrInvalidContainer)
			}
			for i := range count {
				at := 16 + i*entry + width
				if err := shiftMP4Offset(p[at:at+width], threshold, delta); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// shiftMP4Offset moves the 32-bit or 64-bit file offset in field by delta when
// it is at or after threshold.
func shiftMP4Offset(field []byte, threshold, delta int64) error {
	limit := uint64(math.MaxInt64)
	var cur uint64
	if len(field) == 4 {
		limit = math.MaxUint32
		cur = uint64(binary.BigEndian.Uint32(field))
	} else {
		cur = binary.BigEndian.Uint64(field)
	}
	if cur > math.MaxInt64 {
		return fmt.Errorf("%w: MP4 fragment offset out of range", ErrInvalidContainer)
	}
	if int64(cur) < threshold {
		return nil
	}
	next := int64(cur) + delta
	if next < 0 || uint64(next) > limit {
		return fmt.Errorf("%w: MP4 fragment offset overflow after moov resize", ErrInvalidContainer)
	}
	if len(field) == 4 {
		binary.BigEndian.PutUint32(field, uint32(next)) //nolint:gosec // G115: bounds-checked above.
	} else {
		binary.BigEndian.PutUint64(field, uint64(next)) //nolint:gosec // G115: bounds-checked above.
	}
	return nil
}

func rewriteMP4MoovPayload(moovPayload []byte, updates map[string][]string, cover *CoverArt, opts WriteOptions) ([]byte, error) {
	children, err := parseMP4Boxes(moovPayload)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	foundUDTA := false
	for _, c := range children {
		if c.typ == "udta" && !foundUDTA {
			newUDTA, err := rewriteMP4UDTAPayload(c.payload, updates, cover, opts)
			if err != nil {
				return nil, err
			}
			out.Write(buildMP4Box("udta", newUDTA))
			foundUDTA = true
		} else {
			out.Write(moovPayload[c.off : c.off+c.size])
		}
	}
	if !foundUDTA {
		newUDTA, err := rewriteMP4UDTAPayload(nil, updates, cover, opts)
		if err != nil {
			return nil, err
		}
		out.Write(buildMP4Box("udta", newUDTA))
	}
	return out.Bytes(), nil
}

func rewriteMP4UDTAPayload(udtaPayload []byte, updates map[string][]string, cover *CoverArt, opts WriteOptions) ([]byte, error) {
	var children []mp4Box
	if len(udtaPayload) > 0 {
		var err error
		children, err = parseMP4Boxes(udtaPayload)
		if err != nil {
			return nil, err
		}
	}
	var out bytes.Buffer
	foundMeta := false
	for _, c := range children {
		if c.typ == "meta" && !foundMeta {
			newMeta, err := rewriteMP4MetaPayload(c.payload, updates, cover, opts)
			if err != nil {
				return nil, err
			}
			out.Write(buildMP4Box("meta", newMeta))
			foundMeta = true
		} else {
			// Preserves chpl (Nero chapters) and any other udta children verbatim.
			out.Write(udtaPayload[c.off : c.off+c.size])
		}
	}
	if !foundMeta {
		newMeta, err := rewriteMP4MetaPayload(nil, updates, cover, opts)
		if err != nil {
			return nil, err
		}
		out.Write(buildMP4Box("meta", newMeta))
	}
	return out.Bytes(), nil
}

func defaultMP4Hdlr() []byte {
	// Fullbox version/flags(4) + pre_defined(4) + handler_type("mdir") + manufacturer("appl") + reserved(8) + name("\0")
	p := make([]byte, 25)
	copy(p[8:12], "mdir")
	copy(p[12:16], "appl")
	return buildMP4Box("hdlr", p)
}

func rewriteMP4MetaPayload(metaPayload []byte, updates map[string][]string, cover *CoverArt, opts WriteOptions) ([]byte, error) {
	var children []mp4Box
	versionFlags := []byte{0, 0, 0, 0}
	if len(metaPayload) >= 4 {
		versionFlags = append([]byte(nil), metaPayload[:4]...)
		var err error
		children, err = parseMP4Boxes(metaPayload[4:])
		if err != nil {
			return nil, err
		}
	}

	var existingIlst []byte
	var otherBefore bytes.Buffer
	hasHdlr := false
	for _, c := range children {
		switch c.typ {
		case "ilst":
			existingIlst = c.payload
		case "hdlr":
			hasHdlr = true
			otherBefore.Write(metaPayload[4+c.off : 4+c.off+c.size])
		default:
			otherBefore.Write(metaPayload[4+c.off : 4+c.off+c.size])
		}
	}

	newIlst, err := updateMP4Ilst(existingIlst, updates, cover, opts)
	if err != nil {
		return nil, err
	}

	var out bytes.Buffer
	out.Write(versionFlags)
	if !hasHdlr {
		out.Write(defaultMP4Hdlr())
	}
	out.Write(otherBefore.Bytes())
	out.Write(buildMP4Box("ilst", newIlst))
	return out.Bytes(), nil
}

func parseMP4Ilst(payload []byte) (map[string][]string, *CoverArt, error) {
	items, err := parseMP4Boxes(payload)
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

func updateMP4Ilst(existing []byte, updates map[string][]string, cover *CoverArt, opts WriteOptions) ([]byte, error) {
	var existingItems []mp4Box
	if len(existing) > 0 {
		var err error
		existingItems, err = parseMP4Boxes(existing)
		if err != nil {
			return nil, err
		}
	}

	normUpdates := make(map[string][]string, len(updates))
	for k, vals := range updates {
		if len(vals) == 0 && !opts.AllowClear {
			continue
		}
		nk := normalizeMP4Key(k)
		normUpdates[nk] = vals
	}

	var out bytes.Buffer
	for _, it := range existingItems {
		if it.typ == "covr" && cover != nil {
			continue
		}
		key, _ := decodeMP4IlstItem(it)
		if key != "" {
			if _, replaced := normUpdates[key]; replaced || replacesFreeform(normUpdates, key) || holdsTag(opts.Restore, key) {
				continue
			}
		}
		out.Write(existing[it.off : it.off+it.size])
	}

	sortedKeys := make([]string, 0, len(normUpdates))
	for k := range normUpdates {
		sortedKeys = append(sortedKeys, k)
	}
	sort.Strings(sortedKeys)
	for _, k := range sortedKeys {
		vals := normUpdates[k]
		if len(vals) == 0 || holdsTag(opts.Restore, k) {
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
		out.Write(itemBytes)
	}
	for _, tag := range opts.Restore {
		out.Write(tag.Data)
	}

	if cover != nil && len(cover.Data) > 0 {
		dt := uint32(13) // JPEG
		if strings.Contains(strings.ToLower(cover.MIMEType), "png") {
			dt = 14
		}
		out.Write(buildMP4Box("covr", buildMP4DataBox(dt, cover.Data)))
	}
	return out.Bytes(), nil
}

// replacesFreeform matches freeform atom names ignoring case, as readers do.
func replacesFreeform(updates map[string][]string, key string) bool {
	if !strings.HasPrefix(key, "----:") {
		return false
	}
	for update := range updates {
		if strings.EqualFold(update, key) {
			return true
		}
	}
	return false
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

// shiftMP4ChunkOffsets recursively walks moov container atoms (trak/mdia/minf/stbl)
// and shifts every stco/co64 chunk offset >= threshold by delta.
func shiftMP4ChunkOffsets(containerPayload []byte, threshold, delta int64) ([]byte, error) {
	boxes, err := parseMP4Boxes(containerPayload)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	for _, b := range boxes {
		switch b.typ {
		case "trak", "mdia", "minf", "stbl":
			patched, err := shiftMP4ChunkOffsets(b.payload, threshold, delta)
			if err != nil {
				return nil, err
			}
			out.Write(buildMP4Box(b.typ, patched))
		case "stco":
			if len(b.payload) < 8 {
				return nil, fmt.Errorf("%w: truncated stco atom", ErrInvalidContainer)
			}
			count := int(binary.BigEndian.Uint32(b.payload[4:8]))
			if 8+count*4 > len(b.payload) {
				return nil, fmt.Errorf("%w: stco entry count exceeds atom size", ErrInvalidContainer)
			}
			p := append([]byte(nil), b.payload...)
			for i := range count {
				off := 8 + i*4
				cur := int64(binary.BigEndian.Uint32(p[off : off+4]))
				if cur >= threshold {
					next := cur + delta
					if next < 0 || next > math.MaxUint32 {
						return nil, fmt.Errorf("%w: stco offset overflow after moov resize", ErrInvalidContainer)
					}
					binary.BigEndian.PutUint32(p[off:off+4], uint32(next)) //nolint:gosec // G115: bounds-checked above.
				}
			}
			out.Write(buildMP4Box("stco", p))
		case "co64":
			if len(b.payload) < 8 {
				return nil, fmt.Errorf("%w: truncated co64 atom", ErrInvalidContainer)
			}
			count := int(binary.BigEndian.Uint32(b.payload[4:8]))
			if 8+count*8 > len(b.payload) {
				return nil, fmt.Errorf("%w: co64 entry count exceeds atom size", ErrInvalidContainer)
			}
			p := append([]byte(nil), b.payload...)
			for i := range count {
				off := 8 + i*8
				cur := binary.BigEndian.Uint64(p[off : off+8])
				if cur >= uint64(threshold) { //nolint:gosec // G115: threshold >= 0.
					var next uint64
					if delta >= 0 {
						next = cur + uint64(delta) //nolint:gosec // G115: delta >= 0.
					} else {
						sub := uint64(-delta) //nolint:gosec // G115: -delta > 0.
						if sub > cur {
							return nil, fmt.Errorf("%w: co64 offset underflow", ErrInvalidContainer)
						}
						next = cur - sub
					}
					binary.BigEndian.PutUint64(p[off:off+8], next)
				}
			}
			out.Write(buildMP4Box("co64", p))
		default:
			out.Write(containerPayload[b.off : b.off+b.size])
		}
	}
	return out.Bytes(), nil
}
