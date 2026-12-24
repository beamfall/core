package tagwrite

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"slices"
	"strings"
)

// onlyUndoes reports whether a write puts back what an earlier one replaced. A
// file that an earlier version should have refused can still be undone.
func onlyUndoes(updates map[string][]string, opts WriteOptions) bool {
	for key, vals := range updates {
		if len(vals) > 0 && !holdsTag(opts.Restore, key) && !holdsTag(opts.Restore, rawXMPPartKey) {
			return false
		}
	}
	return true
}

// checkContent refuses a file whose content is not what its extension says, or
// that holds more than the update can stand for.
func checkContent(data []byte, format string, updates map[string][]string) error {
	switch format {
	case "mp3":
		tag, err := extractID3TagBytes(data, ".mp3")
		if err != nil {
			return err
		}
		if !startsMPEGAudio(bytes.TrimLeft(data[len(tag):], "\x00")) {
			return fmt.Errorf("%w: the file does not hold MPEG audio", ErrMutationRefused)
		}
	case "jpg", "jpeg", "png", "webp":
		ok := false
		switch format {
		case "png":
			ok = bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n"))
		case "webp":
			ok = len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP"
		default:
			ok = bytes.HasPrefix(data, []byte{0xFF, 0xD8, 0xFF})
		}
		if !ok {
			return fmt.Errorf("%w: the file is not a %s picture", ErrMutationRefused, format)
		}
	case "lrc":
		if bytes.IndexByte(data, 0) >= 0 {
			return fmt.Errorf("%w: the file does not hold plain text", ErrMutationRefused)
		}
	case "mp4", "m4a", "m4b", "m4v", "mov":
		return checkMP4(data, updates)
	}
	return nil
}

// startsMPEGAudio reports whether the data starts with an MPEG audio frame that
// another one or the end of the data follows. Nobody names a file of layer I
// this way.
func startsMPEGAudio(data []byte) bool {
	size := mpegFrameSize(data)
	if size == 0 || data[1]&0x06 == 0x06 {
		return false
	}
	if size >= len(data) {
		return true
	}
	next := data[size:]
	if len(next) < 4 || bytes.HasPrefix(next, []byte("TAG")) || bytes.HasPrefix(next, []byte("APETAGEX")) {
		return true
	}
	// The version, the layer and the sample rate stay the same.
	return mpegFrameSize(next) > 0 && data[1]&0xFE == next[1]&0xFE && data[2]&0x0C == next[2]&0x0C
}

// mpegFrameSize returns the size of the MPEG audio frame that data starts with,
// 0 when it starts with something else.
func mpegFrameSize(data []byte) int {
	if len(data) < 4 || data[0] != 0xFF || data[1]&0xE0 != 0xE0 {
		return 0
	}
	version, layer := data[1]>>3&3, 4-int(data[1]>>1&3) // version 3 is MPEG-1, 2 is MPEG-2, 0 is MPEG-2.5
	rate, sample := int(data[2]>>4), int(data[2]>>2&3)
	if version == 1 || layer == 4 || rate == 0 || rate == 15 || sample == 3 {
		return 0
	}
	table := layer - 1
	if version != 3 {
		table = min(layer+2, 4)
	}
	kbits := [5][15]int{
		{0, 32, 64, 96, 128, 160, 192, 224, 256, 288, 320, 352, 384, 416, 448},
		{0, 32, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 384},
		{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320},
		{0, 32, 48, 56, 64, 80, 96, 112, 128, 144, 160, 176, 192, 224, 256},
		{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160},
	}[table][rate]
	hertz := []int{44100, 48000, 32000}[sample]
	switch version {
	case 2:
		hertz /= 2
	case 0:
		hertz /= 4
	}
	padding := int(data[2] >> 1 & 1)
	switch {
	case layer == 1:
		return (12*kbits*1000/hertz + padding) * 4
	case layer == 3 && version != 3:
		return 72*kbits*1000/hertz + padding
	default:
		return 144*kbits*1000/hertz + padding
	}
}

// checkValues refuses an update that names fewer values for a key than the file
// holds separately: the others would be lost.
func checkValues(stored, updates map[string][]string) error {
	for key, vals := range updates {
		if len(vals) == 0 {
			continue
		}
		var old []string
		for _, val := range stored[strings.ToLower(key)] {
			if val != "" && !slices.Contains(old, val) {
				if old = append(old, val); len(old) > maxSeparateValues {
					break
				}
			}
		}
		joined := strings.Join(vals, ";")
		lost := func(val string) bool { return !strings.Contains(joined, val) }
		if len(old) > 1 && (len(old) > maxSeparateValues || strings.Count(joined, ";")+1 < len(old) && slices.ContainsFunc(old, lost)) {
			return fmt.Errorf("%w: the file holds several values of %q, and the update has fewer", ErrMutationRefused, key)
		}
	}
	return nil
}

// maxSeparateValues bounds how many values of one key are compared.
const maxSeparateValues = 256

// foldedValues returns the values of each key in lower case.
func foldedValues(tags map[string][]string) map[string][]string {
	out := make(map[string][]string, len(tags))
	for key, vals := range tags {
		key = strings.ToLower(key)
		out[key] = append(out[key], vals...)
	}
	return out
}

// embeddedValues returns every value that the embedded tags of a file hold, by key
// in lower case. The ratings of other people are not among them, for a write
// leaves those.
func embeddedValues(tags []RawTag, format string) map[string][]string {
	out := map[string][]string{}
	for _, tag := range tags {
		var vals []string
		switch format {
		case "mp3", "wav", "aiff", "aif":
			if fr, err := tag.id3Frame(); err == nil && fr.id != "POPM" {
				vals = decodeSingleID3Frame(tag.Version, fr)
			}
		case "flac":
			vals = []string{vorbisComment(tag.Data).value()}
		default:
			if items, err := parseMP4Boxes(tag.Data); err == nil && len(items) == 1 {
				_, vals = decodeMP4IlstItem(items[0])
			}
		}
		key := strings.ToLower(tag.Key)
		out[key] = append(out[key], vals...)
	}
	return out
}

// normalizeKeys returns the updates under the keys that the format stores.
func normalizeKeys(updates map[string][]string, format string) map[string][]string {
	out := make(map[string][]string, len(updates))
	for key, vals := range updates {
		switch format {
		case "mp3", "wav", "aiff", "aif":
			key = normalizeID3Key(key)
		case "mp4", "m4a", "m4b", "m4v", "mov":
			key = normalizeMP4Key(key)
		default:
			key = strings.TrimSpace(key)
		}
		out[key] = vals
	}
	return out
}

// checkMP4 refuses a file whose media is in other files, and one that has a
// field also where a write leaves it: readers would then join both values.
func checkMP4(data []byte, updates map[string][]string) error {
	top, err := parseMP4Boxes(data)
	if err != nil {
		return err
	}
	fields := map[string][]string{}
	for key, vals := range normalizeKeys(updates, "mp4") {
		if len(vals) > 0 {
			field := mp4Field(key)
			fields[field] = append(fields[field], strings.Join(vals, "; "))
		}
	}
	path, err := findMP4TagPath(top)
	if err != nil {
		return err
	}
	written := -1 // where the ilst is that the write changes
	if len(path) == len(mp4TagPath) {
		written = path[len(path)-1].off
		if handler := mp4Handler(path[2]); handler != "" && handler != "mdir" {
			return fmt.Errorf("%w: MP4 tags of type %q", ErrMutationRefused, handler)
		}
	}
	for _, box := range top {
		if box.typ == "moov" {
			if err := checkMP4Box(box, 0, 0, written, fields); err != nil {
				return err
			}
		}
	}
	return nil
}

// mp4Handler returns the type that the hdlr atom of a meta atom gives.
func mp4Handler(meta mp4Box) string {
	children, _, err := mp4Children(meta)
	if err != nil {
		return ""
	}
	for _, box := range children {
		if box.typ == "hdlr" && len(box.payload) >= 12 {
			return string(box.payload[8:12])
		}
	}
	return ""
}

// checkMP4Box checks one box of the moov atom, whose own offset is relative to base.
func checkMP4Box(box mp4Box, base, depth, written int, fields map[string][]string) error {
	if depth == maxMP4Depth {
		return fmt.Errorf("%w: MP4 boxes nested too deeply", ErrMutationRefused)
	}
	skip := 0
	switch box.typ {
	case "dref":
		if len(box.payload) < 8 {
			return fmt.Errorf("%w: truncated dref atom", ErrInvalidContainer)
		}
		entries, err := parseMP4Boxes(box.payload[8:])
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if len(entry.payload) < 4 || entry.payload[3]&1 == 0 {
				return fmt.Errorf("%w: the media of the MP4 file is in another file", ErrMutationRefused)
			}
		}
		return nil
	case "meta":
		if len(box.payload) >= 8 && string(box.payload[4:8]) != "hdlr" {
			skip = 4 // QuickTime has no version there.
		}
	case "moov", "udta", "trak", "mdia", "minf", "dinf":
	default:
		return nil
	}
	body := box.payload[skip : len(box.payload)-len(mp4BoxEnd(box))]
	children, err := parseMP4Boxes(body)
	if err != nil {
		if box.typ == "meta" || box.typ == "udta" {
			return nil // The writer checks those that it changes.
		}
		return err
	}
	start := base + box.off + box.hdrSize + skip
	var keys []string
	for _, child := range children {
		if child.typ == "keys" && box.typ == "meta" && len(child.payload) >= 8 {
			names, err := parseMP4Boxes(child.payload[8:])
			if err != nil {
				return err
			}
			for _, name := range names {
				keys = append(keys, string(name.payload))
			}
		}
	}
	for _, child := range children {
		// The tags of a track are about that track.
		if box.typ == "trak" && (child.typ == "udta" || child.typ == "meta") {
			continue
		}
		switch {
		case child.typ == "ilst" && box.typ == "meta" && start+child.off != written:
			items, err := parseMP4Items(child.payload)
			if err != nil {
				return err
			}
			for _, item := range items {
				key, vals := decodeMP4IlstItem(item)
				if i := int(binary.BigEndian.Uint32([]byte(item.typ))); i > 0 && i <= len(keys) {
					key = keys[i-1]
				}
				if err := checkMP4Field(fields, key, vals...); err != nil {
					return err
				}
			}
		case box.typ == "udta" && mp4Field(normalizeMP4Key(child.typ)) != child.typ:
			// QuickTime text has a length and a language in front, 3GPP text a
			// version and a language.
			text := child.payload[min(4, len(child.payload)):]
			if child.typ[0] == 0xA9 {
				text = text[:min(len(text), int(binary.BigEndian.Uint16(append(slices.Clone(child.payload), 0, 0))))]
			} else {
				text = bytes.TrimRight(text[min(2, len(text)):], "\x00")
			}
			if err := checkMP4Field(fields, normalizeMP4Key(child.typ), string(text)); err != nil {
				return err
			}
		}
		if err := checkMP4Box(child, start, depth+1, written, fields); err != nil {
			return err
		}
	}
	return nil
}

// checkMP4Field refuses an update of a field that has other values elsewhere.
func checkMP4Field(fields map[string][]string, key string, vals ...string) error {
	updated, ok := fields[mp4Field(key)]
	if ok && !slices.Contains(updated, strings.Join(vals, "; ")) {
		return fmt.Errorf("%w: the MP4 file has another %q that would differ", ErrMutationRefused, key)
	}
	return nil
}

// mp4Field returns the name of the field that an atom, a metadata key or a tag of
// an ilst holds, or key itself.
func mp4Field(key string) string {
	switch name := strings.TrimPrefix(strings.ToLower(key), "com.apple.quicktime."); name {
	case "©nam", "title", "titl", "displayname":
		return "title"
	case "©art", "artist", "perf", "auth":
		return "artist"
	case "aart", "album_artist", "albumartist":
		return "album artist"
	case "©alb", "album", "albm":
		return "album"
	case "©gen", "genre", "gnre":
		return "genre"
	case "©cmt", "comment":
		return "comment"
	case "©wrt", "©com", "composer":
		return "composer"
	case "©day", "date", "year", "yrrc":
		return "date"
	case "cprt", "©cpy", "copyright":
		return "copyright"
	case "desc", "©des", "dscp", "description":
		return "description"
	case "©lyr", "lyrics":
		return "lyrics"
	default:
		return name
	}
}
