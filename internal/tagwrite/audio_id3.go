package tagwrite

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
)

// ErrInvalidContainer is returned when an audio/media container cannot be parsed safely.
var ErrInvalidContainer = errors.New("tagwrite: invalid container format")

// id3Frame is a frame as the tag stores it: the flags say how to read data.
type id3Frame struct {
	id    string
	flags [2]byte
	data  []byte
	// tagUnsync is set for a frame of an ID3v2.4 tag whose header says that
	// every frame is unsynchronised.
	tagUnsync bool
}

// id3Tag is a parsed ID3v2 tag. problem says why it cannot be written again
// without losing part of it; its frames are what could be read.
type id3Tag struct {
	ver, flags byte
	extended   []byte // extended header
	frames     []id3Frame
	padding    int
	problem    error
}

func decodeSynchsafe(b []byte) uint32 {
	return (uint32(b[0]&0x7F) << 21) |
		(uint32(b[1]&0x7F) << 14) |
		(uint32(b[2]&0x7F) << 7) |
		uint32(b[3]&0x7F)
}

func encodeSynchsafe(n uint32) [4]byte {
	return [4]byte{
		byte((n >> 21) & 0x7F),
		byte((n >> 14) & 0x7F),
		byte((n >> 7) & 0x7F),
		byte(n & 0x7F),
	}
}

// ReadID3 reads ID3v2.3 or ID3v2.4 frames from an .mp3, .wav, or .aiff/.aif buffer.
// Returns tags map, optional front cover art, ID3v2 major version (3 or 4, or 0 if no tag), and error.
func ReadID3(data []byte, ext string) (map[string][]string, *CoverArt, byte, error) {
	tagBytes, err := extractID3TagBytes(data, strings.ToLower(ext))
	if err != nil {
		return nil, nil, 0, err
	}
	if len(tagBytes) == 0 {
		return map[string][]string{}, nil, 0, nil
	}
	ver, frames, err := parseID3Tag(tagBytes)
	if err != nil {
		return nil, nil, 0, err
	}
	tags, cover := decodeID3Frames(ver, frames)
	// Another language or description counts only where the plain text is absent.
	for _, id := range []string{"COMM", "USLT"} {
		if tags[id] != nil {
			continue
		}
		for _, fr := range frames {
			if fr.id == id && !isITunesComment(ver, fr) {
				if vals := decodeSingleID3Frame(ver, fr); len(vals) > 0 {
					tags[id] = vals
				}
			}
		}
	}
	return tags, cover, ver, nil
}

// readID3Fields returns the values that a write of their keys would replace.
func readID3Fields(data []byte, ext string) (map[string][]string, *CoverArt, error) {
	tagBytes, err := extractID3TagBytes(data, ext)
	if err != nil || len(tagBytes) == 0 {
		return map[string][]string{}, nil, err
	}
	ver, frames, err := parseID3Tag(tagBytes)
	if err != nil {
		return nil, nil, err
	}
	tags, cover := decodeID3Frames(ver, frames)
	return tags, cover, nil
}

// WriteID3 updates ID3v2 tags in an .mp3, .wav, or .aiff/.aif buffer while preserving
// all audio frames and untouched metadata frames intact.
func WriteID3(data []byte, ext string, updates map[string][]string, cover *CoverArt, opts WriteOptions) ([]byte, error) {
	ext = strings.ToLower(ext)
	existingTag, err := extractID3TagBytes(data, ext)
	if err != nil {
		return nil, err
	}

	existing := id3Tag{ver: 4}
	if len(existingTag) > 0 {
		existing, err = scanID3Tag(existingTag)
		if err == nil {
			err = existing.problem
		}
		if known := byte(0xE0 | existing.ver<<2&id3Footer); err == nil && existing.flags&^known != 0 {
			err = fmt.Errorf("%w: the ID3v2 tag has unknown flags", ErrMutationRefused)
		}
		if err != nil {
			return nil, err
		}
	}
	existingVer := existing.ver

	// A v2.3 tag stays v2.3: converting it would rewrite frames nobody edited
	// and lose comment and lyrics descriptions.
	targetVer := byte(4)
	if opts.ID3v23Compat || existingVer == 3 {
		targetVer = 3
	}
	if len(opts.Restore) > 0 {
		targetVer = opts.Restore[0].Version
	}

	// Normalize update keys and filter empty slices unless AllowClear.
	normUpdates := make(map[string][]string, len(updates))
	for k, vals := range updates {
		if len(vals) == 0 && !opts.AllowClear {
			continue
		}
		nk := normalizeID3Key(k)
		if holdsTag(opts.Restore, nk) {
			vals = nil
		}
		// In ID3v2.3 compat mode, TDRC splits into TYER (+ optional TDAT).
		if targetVer == 3 && nk == "TDRC" {
			if len(vals) == 0 {
				if _, restoring := updates["TYER"]; !restoring {
					normUpdates["TYER"] = nil
					normUpdates["TDAT"] = nil
				}
				normUpdates["TDRC"] = nil
			} else {
				yr, dm := splitID3v23Date(vals[0])
				if yr != "" {
					normUpdates["TYER"] = []string{yr}
				}
				if dm != "" {
					normUpdates["TDAT"] = []string{dm}
				} else {
					normUpdates["TDAT"] = nil
				}
				normUpdates["TDRC"] = nil
			}
			continue
		}
		// In ID3v2.4, if caller sets TYER, map to TDRC if TDRC wasn't explicitly set.
		if targetVer == 4 && nk == "TYER" {
			if _, hasTDRC := updates["TDRC"]; !hasTDRC {
				normUpdates["TDRC"] = vals
				normUpdates["TYER"] = nil
				normUpdates["TDAT"] = nil
				continue
			}
		}
		normUpdates[nk] = vals
	}

	// Readers prefer the v2.3 date frames, so leaving them would hide a new v2.4 date.
	if (len(normUpdates["TDRC"]) > 0 || len(normUpdates["TDRL"]) > 0) && len(normUpdates["TYER"]) == 0 {
		normUpdates["TYER"] = nil
		normUpdates["TDAT"] = nil
	}

	// The header flags say how the kept frames are stored, so they stay too. The
	// frames of a v2.3 tag were read without their unsynchronisation.
	tag := id3Tag{ver: targetVer, padding: existing.padding}
	if targetVer == existingVer {
		tag.flags, tag.extended = existing.flags, existing.extended
		if targetVer == 3 {
			tag.flags &^= id3Unsync
		}
	}
	restored := make([]id3Frame, len(opts.Restore))
	restoredKeys, restoredData := restoredTags(opts.Restore, strings.ToUpper)
	for i, raw := range opts.Restore {
		if restored[i], err = raw.id3Frame(); err != nil {
			return nil, err
		}
	}
	replaces := func(ver byte, fr id3Frame) bool {
		// Journals from before some comments lost their key restore those too.
		if len(restored) > 0 && restoredData[fr.stamp()] > 0 {
			return true
		}
		switch key := id3FrameKey(ver, fr); key {
		case "":
			return false
		case "APIC":
			picture, _ := fr.plain(ver)
			old := decodeAPICFrame(picture.data)
			return cover != nil && (old == nil || old.PictureType == 3)
		case "POPM":
			vals, replaced := normUpdates[key]
			return replaced && (len(vals) == 0 || strings.EqualFold(id3RatingOwner(vals[0]), popmOwner(ver, fr))) || restoredKeys[key]
		default:
			_, replaced := normUpdates[key]
			return replaced || replacesUserText(normUpdates, key) || restoredKeys[strings.ToUpper(key)]
		}
	}

	// Keep untouched frames, re-encoding known text frames if switching versions.
	var outFrames []id3Frame
	var counter []byte // how often the track was played, which a rating leaves
	for _, fr := range existing.frames {
		if replaces(existingVer, fr) {
			if plain, _ := fr.plain(existingVer); fr.id == "POPM" {
				if i := bytes.IndexByte(plain.data, 0); i >= 0 && i+2 < len(plain.data) {
					counter = plain.data[i+2:]
				}
			}
			continue
		}
		if existingVer != targetVer {
			if fr, err = fr.convert(existingVer, targetVer); err != nil {
				return nil, err
			}
		}
		outFrames = append(outFrames, fr)
	}
	kept := slices.Clone(outFrames)

	// Append updated frames in deterministic sorted key order.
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
		fr, ok, err := encodeID3Frame(targetVer, k, vals)
		if err != nil {
			return nil, err
		}
		if ok {
			if fr.id == "POPM" && counter != nil {
				fr.data = append(fr.data[:len(fr.data)-4], counter...)
			}
			outFrames = append(outFrames, fr.stored(tag.flags))
		}
	}
	outFrames = placeRestored(outFrames, restored, opts.Restore)

	if cover != nil && len(cover.Data) > 0 {
		outFrames = append(outFrames, encodeAPICFrame(targetVer, cover).stored(tag.flags))
	}

	var newTag []byte
	if tag.frames = outFrames; len(tag.frames) > 0 || tag.padding > 0 {
		if newTag, err = tag.serialize(); err != nil {
			return nil, err
		}
	}
	out, err := replaceID3TagBytes(data, ext, newTag)
	if err != nil {
		return nil, err
	}
	if err := verifyID3(data, out, ext, tag, kept, restoredData, replaces); err != nil {
		return nil, err
	}
	return out, nil
}

// replacesUserText matches custom TXXX frames by name ignoring case, as
// readers do, so an older spelling cannot sit beside the new value.
func replacesUserText(updates map[string][]string, key string) bool {
	if !strings.HasPrefix(key, "TXXX:") {
		return false
	}
	for update := range updates {
		if strings.EqualFold(update, key) {
			return true
		}
	}
	return false
}

func normalizeID3Key(k string) string {
	if strings.HasPrefix(strings.ToUpper(k), "TXXX:") {
		return "TXXX:" + k[5:]
	}
	if strings.HasPrefix(strings.ToUpper(k), "UFID:") {
		return "UFID:" + k[5:]
	}
	return strings.ToUpper(strings.TrimSpace(k))
}

func splitID3v23Date(v string) (tyer, tdat string) {
	v = strings.TrimSpace(v)
	if len(v) >= 4 {
		tyer = v[:4]
	}
	if len(v) >= 10 && v[4] == '-' && v[7] == '-' {
		// TDAT is DDMM per ID3v2.3 spec.
		tdat = v[8:10] + v[5:7]
	}
	return tyer, tdat
}

func extractID3TagBytes(data []byte, ext string) ([]byte, error) {
	switch ext {
	case ".mp3", "":
		if len(data) < 10 || string(data[0:3]) != "ID3" {
			return nil, nil
		}
		sz := int(decodeSynchsafe(data[6:10]))
		total := 10 + sz
		if data[5]&0x10 != 0 {
			total += 10 // footer present
		}
		if total > len(data) {
			return nil, fmt.Errorf("%w: truncated ID3v2 header", ErrInvalidContainer)
		}
		return data[:total], nil
	case ".wav", ".aiff", ".aif":
		file, err := parseIFF(data, ext)
		if err != nil {
			return nil, err
		}
		for _, chunk := range file.chunks {
			if isID3Chunk(chunk.id) {
				return chunk.data, nil
			}
		}
		return nil, nil
	default:
		return nil, fmt.Errorf("%w: unsupported ID3 container %q", ErrInvalidContainer, ext)
	}
}

func replaceID3TagBytes(data []byte, ext string, newTag []byte) ([]byte, error) {
	switch ext {
	case ".mp3", "":
		audioStart := 0
		if len(data) >= 10 && string(data[0:3]) == "ID3" {
			sz := int(decodeSynchsafe(data[6:10]))
			audioStart = 10 + sz
			if data[5]&0x10 != 0 {
				audioStart += 10
			}
			if audioStart > len(data) {
				return nil, fmt.Errorf("%w: truncated ID3v2 header", ErrInvalidContainer)
			}
		}
		out := make([]byte, 0, len(newTag)+len(data)-audioStart)
		out = append(out, newTag...)
		out = append(out, data[audioStart:]...)
		return out, nil
	case ".wav", ".aiff", ".aif":
		file, err := parseIFF(data, ext)
		if err != nil {
			return nil, err
		}
		return file.replaceID3(newTag)
	default:
		return nil, fmt.Errorf("%w: unsupported ID3 container %q", ErrInvalidContainer, ext)
	}
}

// iffFile is a RIFF or IFF container. rest is what follows the last chunk.
type iffFile struct {
	order binary.ByteOrder
	magic string
	form  string
	// excess is how much more the header counts than the form and the chunks.
	excess int64
	chunks []iffChunk
	rest   []byte
	// problem says why the file cannot take a tag safely.
	problem error
}

// iffChunk is a chunk; raw also has its header and padding byte.
type iffChunk struct {
	id        string
	data, raw []byte
}

func isID3Chunk(id string) bool { return id == "id3 " || id == "ID3 " }

func parseIFF(data []byte, ext string) (iffFile, error) {
	file := iffFile{order: binary.BigEndian, magic: "FORM"}
	if ext == ".wav" {
		file.order, file.magic = binary.LittleEndian, "RIFF"
	}
	if len(data) < 12 || string(data[:4]) != file.magic {
		return file, fmt.Errorf("%w: invalid %s header", ErrInvalidContainer, file.magic)
	}
	file.form = string(data[8:12])
	if ext == ".wav" && file.form != "WAVE" || ext != ".wav" && file.form != "AIFF" && file.form != "AIFC" {
		return file, fmt.Errorf("%w: unexpected %s form %q", ErrInvalidContainer, file.magic, file.form)
	}
	declared := 8 + int64(file.order.Uint32(data[4:8]))
	off, size := int64(12), int64(len(data))
	tags := 0
	for off+8 <= min(declared, size) {
		id := string(data[off : off+4])
		if strings.ContainsFunc(id, func(r rune) bool { return r < ' ' || r > '~' }) {
			file.problem = fmt.Errorf("%w: unexpected data after the %s chunks", ErrMutationRefused, file.magic)
			break
		}
		end := off + 8 + int64(file.order.Uint32(data[off+4:off+8]))
		if end > size {
			return file, fmt.Errorf("%w: %s chunk %q out of bounds", ErrInvalidContainer, file.magic, id)
		}
		next := min(end+(end-off)&1, size)
		if len(file.chunks) == maxTagItems {
			return file, fmt.Errorf("%w: more than %d %s chunks", ErrMutationRefused, maxTagItems, file.magic)
		}
		chunk := iffChunk{id, data[off+8 : end], data[off:next]}
		file.chunks = append(file.chunks, chunk)
		// A recording that was never finished says it holds no audio, and
		// players then play the rest of the file. A chunk after it would end that.
		if len(chunk.data) == 0 && next < size && (id == "data" || id == "SSND") {
			file.problem = fmt.Errorf("%w: the audio size of the file is not set", ErrMutationRefused)
		}
		if isID3Chunk(id) {
			if tags++; tags > 1 {
				file.problem = fmt.Errorf("%w: the file has more than one ID3 chunk", ErrMutationRefused)
			}
		}
		off = next
	}
	file.excess, file.rest = declared-off, data[off:]
	if len(file.chunks) == 0 && len(file.rest) > 0 {
		file.problem = fmt.Errorf("%w: the %s size of the file is not set", ErrMutationRefused, file.magic)
	}
	return file, nil
}

// replaceID3 renders the file with its ID3 chunk replaced by tag, or without
// that chunk for an empty tag.
func (file iffFile) replaceID3(tag []byte) ([]byte, error) {
	if file.problem != nil {
		return nil, file.problem
	}
	total := int64(12 + 8 + len(tag) + 1 + len(file.rest) + 1)
	for _, chunk := range file.chunks {
		total += int64(len(chunk.raw))
	}
	if total > math.MaxUint32 {
		return nil, fmt.Errorf("%w: %s size overflow", ErrInvalidContainer, file.magic)
	}
	out := append(make([]byte, 0, total), file.magic...)
	out = append(append(out, 0, 0, 0, 0), file.form...)
	written := len(tag) == 0
	addTag := func(id string) {
		if written {
			return
		}
		written = true
		if len(out)&1 == 1 {
			out = append(out, 0)
		}
		var size [4]byte
		file.order.PutUint32(size[:], uint32(len(tag))) //nolint:gosec // G115: total is checked above.
		out = append(append(append(out, id...), size[:]...), tag...)
		if len(tag)&1 == 1 {
			out = append(out, 0)
		}
	}
	for _, chunk := range file.chunks {
		if isID3Chunk(chunk.id) {
			addTag(chunk.id)
		} else {
			out = append(out, chunk.raw...)
		}
	}
	if file.magic == "RIFF" {
		addTag("id3 ")
	} else {
		addTag("ID3 ")
	}
	size := int64(len(out)) - 8 + file.excess
	if file.excess+int64(len(out)) >= math.MaxUint32 {
		size = math.MaxUint32
	}
	file.order.PutUint32(out[4:8], uint32(size)) //nolint:gosec // G115: at least the form, at most MaxUint32.
	return append(out, file.rest...), nil
}

// scanID3Tag parses a tag. Writers disagree about frame sizes and about
// unsynchronisation, so a tag that does not end where it should is read the
// other way before it counts as damaged.
func scanID3Tag(tag []byte) (id3Tag, error) {
	if len(tag) < 10 || string(tag[0:3]) != "ID3" {
		return id3Tag{}, fmt.Errorf("%w: missing ID3 magic", ErrInvalidContainer)
	}
	out := id3Tag{ver: tag[3], flags: tag[5]}
	if out.ver != 3 && out.ver != 4 {
		return id3Tag{}, fmt.Errorf("%w: unsupported ID3v2.%d version", ErrInvalidContainer, out.ver)
	}
	tagSize := int(decodeSynchsafe(tag[6:10]))
	if 10+tagSize > len(tag) {
		return id3Tag{}, fmt.Errorf("%w: ID3v2 tag truncated", ErrInvalidContainer)
	}
	body := tag[10 : 10+tagSize]

	// first is the reading the specification asks for, second the one some
	// writers need.
	first, second := out, out
	preferSecond, certain := false, false
	if out.ver == 4 {
		first.walk(body, func(b []byte) uint32 {
			if (b[0]|b[1]|b[2]|b[3])&0x80 != 0 {
				return math.MaxUint32
			}
			return decodeSynchsafe(b)
		})
		second.walk(body, binary.BigEndian.Uint32)
	} else {
		first.walk(body, binary.BigEndian.Uint32)
		second = first
		if out.flags&id3Unsync != 0 {
			first = out
			first.walk(undoUnsync(body), binary.BigEndian.Uint32)
			encoded, known := isUnsynced(body)
			preferSecond, certain = !encoded, known
		}
	}
	equal := slices.EqualFunc(first.frames, second.frames, id3Frame.equal)
	switch {
	case first.problem != nil && second.problem == nil:
		return second, nil
	case first.problem != nil || second.problem != nil || equal || certain && !preferSecond:
		return first, nil
	case certain:
		return second, nil
	}
	first.problem = fmt.Errorf("%w: the ID3v2 tag can be read in two ways", ErrMutationRefused)
	if preferSecond {
		first.frames = second.frames
	}
	return first, nil
}

// walk reads the frames of body. It reports a problem unless they end at the
// padding or the end of body.
func (t *id3Tag) walk(body []byte, frameSize func([]byte) uint32) {
	refuse := func(format string, args ...any) {
		t.problem = fmt.Errorf("%w: "+format, append([]any{ErrMutationRefused}, args...)...)
	}
	pos := 0
	if t.flags&id3Extended != 0 {
		size := int64(math.MaxInt64)
		if len(body) >= 6 {
			if size = int64(decodeSynchsafe(body)); t.ver == 3 {
				size = 4 + int64(binary.BigEndian.Uint32(body))
			}
		}
		if size < 6 || size > int64(len(body)) {
			refuse("invalid ID3v2 extended header")
			return
		}
		pos = int(size)
		t.extended = body[:pos:pos]
		if t.ver == 3 && body[4]&0x80 != 0 || t.ver == 4 && body[5]&0x20 != 0 {
			refuse("the ID3v2 tag has a checksum")
		}
	}
	text := int64(0)
	for pos+10 <= len(body) && body[pos] != 0 {
		id := string(body[pos : pos+4])
		size := int64(frameSize(body[pos+4 : pos+8]))
		if !validID3FrameID(id) {
			break
		}
		if size > int64(len(body)-pos-10) {
			refuse("ID3v2 frame %q truncated", id)
			return
		}
		if len(t.frames) == maxTagItems {
			refuse("the ID3v2 tag has more than %d frames", maxTagItems)
			return
		}
		if id != "APIC" && id3FrameKey(t.ver, id3Frame{id: id}) != "" || id == "TXXX" || id == "UFID" {
			if text += size; text > maxTagText {
				refuse("the ID3v2 tag has more than %d bytes of text", maxTagText)
				return
			}
		}
		end := pos + 10 + int(size)
		t.frames = append(t.frames, id3Frame{
			id: id, flags: [2]byte(body[pos+8 : pos+10]), data: body[pos+10 : end : end],
			tagUnsync: t.ver == 4 && t.flags&id3Unsync != 0,
		})
		pos = end
	}
	t.padding = len(body) - pos
	if len(bytes.TrimLeft(body[pos:], "\x00")) > 0 {
		refuse("unexpected data after the ID3v2 frames")
	}
}

// stamp returns the frame as RawTag.Data holds it.
func (fr id3Frame) stamp() string { return fr.id + string(fr.flags[:]) + string(fr.data) }

func (fr id3Frame) equal(other id3Frame) bool {
	return fr.id == other.id && fr.flags == other.flags && bytes.Equal(fr.data, other.data)
}

// validID3FrameID also takes the three-letter names that iTunes left in v2.3
// tags, which end with a space or a zero.
func validID3FrameID(id string) bool {
	for i, c := range []byte(id) {
		if (c < 'A' || c > 'Z') && (c < '0' || c > '9') && (i != 3 || c != ' ' && c != 0) {
			return false
		}
	}
	return true
}

func parseID3Tag(tag []byte) (byte, []id3Frame, error) {
	parsed, err := scanID3Tag(tag)
	return parsed.ver, parsed.frames, err
}

// plain returns the frame with its data as the frame type defines it, and the
// flags that say otherwise cleared. A compressed or encrypted frame has none.
// known is false when nothing tells whether the data was unsynchronised.
func (fr id3Frame) plain(ver byte) (out id3Frame, known bool) {
	out, known = fr, true
	out.tagUnsync = false
	flags := fr.flags[1]
	out.flags[1] = 0
	if ver == 3 {
		if flags&id3v23FormatMask&^id3v23Grouped != 0 {
			out.data = nil
		} else if flags&id3v23Grouped != 0 {
			out.data = out.data[min(1, len(out.data)):]
		}
		return out, true
	}
	if flags&id3v24Opaque != 0 {
		out.data = nil
		return out, true
	}
	if flags&id3v24Grouped != 0 {
		out.data = out.data[min(1, len(out.data)):]
	}
	length := -1
	if flags&id3v24DataLength != 0 && len(out.data) >= 4 {
		length = int(decodeSynchsafe(out.data))
		out.data = out.data[4:]
	}
	if fr.tagUnsync || flags&id3v24Unsync != 0 {
		undone := undoUnsync(out.data)
		encoded, sure := isUnsynced(out.data)
		if length >= 0 && len(undone) != len(out.data) && (length == len(undone) || length == len(out.data)) {
			encoded, sure = length == len(undone), true
		}
		known = sure
		if encoded {
			out.data = undone
		}
	}
	return out, known
}

// stored returns a new plain frame as a tag with these header flags holds it.
func (fr id3Frame) stored(tagFlags byte) id3Frame {
	if tagFlags&id3Unsync == 0 {
		return fr
	}
	data := make([]byte, 0, len(fr.data))
	for i, b := range fr.data {
		data = append(data, b)
		if b == 0xFF && (i+1 == len(fr.data) || fr.data[i+1] == 0 || fr.data[i+1] >= 0xE0) {
			data = append(data, 0)
		}
	}
	fr.data, fr.tagUnsync = data, true
	fr.flags[1] |= id3v24Unsync
	return fr
}

// convert returns the frame for another tag version.
func (fr id3Frame) convert(from, to byte) (id3Frame, error) {
	plain, known := fr.plain(from)
	if !known || len(fr.data) > 0 && plain.data == nil {
		return fr, fmt.Errorf("%w: ID3 frame %q cannot be converted", ErrMutationRefused, fr.id)
	}
	if key := id3FrameKey(from, plain); key != "" {
		if decoded := decodeSingleID3Frame(from, plain); decoded != nil {
			// A frame whose text cannot be converted stays as it is.
			if encoded, ok, err := encodeID3Frame(to, key, legacyTexts(decoded)); err == nil && ok {
				return encoded, nil
			}
		}
	}
	if to == 3 && (fr.id == "COMM" || fr.id == "USLT") && len(plain.data) > 0 && plain.data[0] > 1 {
		return fr, fmt.Errorf("%w: ID3 frame %q cannot be converted", ErrMutationRefused, fr.id)
	}
	if to == 3 {
		plain.flags[0] <<= 1
	} else {
		plain.flags[0] >>= 1
	}
	return plain, nil
}

// Header flags of a tag.
const (
	id3Unsync   = 0x80
	id3Extended = 0x40
	id3Footer   = 0x10
)

// Bits of the second flag byte of a frame that change how the data after the
// frame header is laid out. An opaque frame is compressed or encrypted.
const (
	id3v23FormatMask = 0xE0
	id3v23Grouped    = 0x20
	id3v24DataLength = 0x01
	id3v24Unsync     = 0x02
	id3v24Opaque     = 0x0C
	id3v24Grouped    = 0x40
)

// undoUnsync removes the zero byte ID3 unsynchronisation puts after each 0xFF.
func undoUnsync(data []byte) []byte {
	return bytes.ReplaceAll(data, []byte{0xFF, 0x00}, []byte{0xFF})
}

// isUnsynced reports whether data that is flagged as unsynchronised is. Some
// writers only set the flag. The encoding leaves no 0xFF in front of a byte
// from 0xE0, and adds its zero byte only in front of those and of a zero.
// known is false when the data fits both.
func isUnsynced(data []byte) (encoded, known bool) {
	inserted, unclear := false, false
	for i, b := range data {
		if b != 0xFF || i+1 == len(data) {
			continue
		}
		switch next := data[i+1]; {
		case next >= 0xE0:
			return false, true
		case next == 0 && i+2 < len(data) && data[i+2] >= 0xE0:
			inserted = true
		case next == 0:
			unclear = true
		}
	}
	return true, inserted || !unclear
}

// serialize renders the tag, with a footer when its flags say so.
func (t id3Tag) serialize() ([]byte, error) {
	total := len(t.extended) + t.padding
	for _, fr := range t.frames {
		total += 10 + len(fr.data)
	}
	if total > 0x0FFFFFFF {
		return nil, fmt.Errorf("%w: ID3v2 tag exceeds synchsafe limit", ErrInvalidContainer)
	}
	size := encodeSynchsafe(uint32(total)) //nolint:gosec // G115: checked above.
	out := append(make([]byte, 0, 20+total), 'I', 'D', '3', t.ver, 0, t.flags)
	out = append(append(out, size[:]...), t.extended...)
	for _, fr := range t.frames {
		if len(fr.id) != 4 {
			return nil, fmt.Errorf("%w: ID3 frame id %q", ErrMutationRefused, fr.id)
		}
		size := encodeSynchsafe(uint32(len(fr.data))) //nolint:gosec // G115: total is checked above.
		if t.ver == 3 {
			binary.BigEndian.PutUint32(size[:], uint32(len(fr.data))) //nolint:gosec // G115: total is checked above.
		}
		out = append(append(out, fr.id...), size[:]...)
		out = append(append(out, fr.flags[:]...), fr.data...)
	}
	out = append(out, make([]byte, t.padding)...)
	if t.ver == 4 && t.flags&id3Footer != 0 {
		out = append(append(out, '3', 'D', 'I'), out[3:10]...)
	}
	return out, nil
}

// id3FrameKey returns the key an update names the frame by, or "" when no
// update can replace it.
func id3FrameKey(ver byte, fr id3Frame) string {
	fr, _ = fr.plain(ver)
	switch fr.id {
	case "TXXX":
		if len(fr.data) < 2 {
			return ""
		}
		desc, _ := splitEncodedTwoPart(fr.data[0], fr.data[1:])
		return "TXXX:" + legacyText(desc)
	case "UFID":
		idx := bytes.IndexByte(fr.data, 0)
		if idx < 0 {
			return ""
		}
		return "UFID:" + legacyText(string(fr.data[:idx]))
	case "COMM", "USLT":
		// A tag may have one for each language and description. A write is about
		// the plain English one, which it creates.
		if len(fr.data) < 5 {
			return fr.id
		}
		if desc, _ := splitEncodedTwoPart(fr.data[0], fr.data[4:]); desc != "" || !strings.EqualFold(string(fr.data[1:4]), "eng") {
			return ""
		}
		return fr.id
	case "TIT2", "TIT3", "TALB", "TPE1", "TPE2", "TSOP", "TSOA", "TSO2", "TRCK", "TPOS",
		"TDRC", "TYER", "TDAT", "TCON", "TCOM", "TCMP", "TBPM", "POPM",
		"TPUB", "TLAN", "PCST", "TDES", "TGID", "WFED", "TDRL", "MVNM", "MVIN", "APIC":
		return fr.id
	default:
		return ""
	}
}

// isITunesComment reports whether the frame is a comment in which iTunes keeps
// its gapless playback data.
func isITunesComment(ver byte, fr id3Frame) bool {
	fr, _ = fr.plain(ver)
	if fr.id != "COMM" || len(fr.data) < 5 {
		return false
	}
	desc, _ := splitEncodedTwoPart(fr.data[0], fr.data[4:])
	return strings.HasPrefix(desc, "iTun")
}

// popmOwner returns whose rating the frame holds.
func popmOwner(ver byte, fr id3Frame) string {
	fr, _ = fr.plain(ver)
	owner, _, _ := bytes.Cut(fr.data, []byte{0})
	return string(owner)
}

// id3RatingOwner returns whose rating a value of the form "owner:rating" is.
func id3RatingOwner(val string) string {
	return val[:max(strings.LastIndex(val, ":"), 0)]
}

func decodeID3Frames(ver byte, frames []id3Frame) (map[string][]string, *CoverArt) {
	tags := make(map[string][]string)
	var cover *CoverArt
	for _, fr := range frames {
		if fr.id == "APIC" {
			picture, _ := fr.plain(ver)
			if c := decodeAPICFrame(picture.data); c != nil && (cover == nil || c.PictureType == 3) {
				cover = c
			}
			continue
		}
		key := id3FrameKey(ver, fr)
		if key == "" {
			continue
		}
		vals := decodeSingleID3Frame(ver, fr)
		if len(vals) > 0 {
			tags[key] = vals
		}
	}
	return tags, cover
}

func decodeSingleID3Frame(ver byte, fr id3Frame) []string {
	fr, _ = fr.plain(ver)
	switch fr.id {
	case "WFED":
		if len(fr.data) == 0 {
			return nil
		}
		return []string{strings.TrimRight(string(fr.data), "\x00")}
	case "PCST":
		if len(fr.data) == 4 && fr.data[0] == 0 && fr.data[1] == 0 && fr.data[2] == 0 && fr.data[3] == 0 {
			return []string{"1"}
		}
		if len(fr.data) > 1 {
			return decodeTextPayload(ver, fr.data)
		}
		return []string{"1"}
	case "UFID":
		idx := bytes.IndexByte(fr.data, 0)
		if idx < 0 {
			return nil
		}
		return []string{string(fr.data[idx+1:])}
	case "POPM":
		idx := bytes.IndexByte(fr.data, 0)
		if idx < 0 || idx+1 >= len(fr.data) {
			return nil
		}
		email := string(fr.data[:idx])
		rating := strconv.Itoa(int(fr.data[idx+1]))
		if email != "" {
			return []string{email + ":" + rating}
		}
		return []string{rating}
	case "USLT", "COMM":
		if len(fr.data) < 5 {
			return nil
		}
		enc := fr.data[0]
		_, text := splitEncodedTwoPart(enc, fr.data[4:])
		return []string{text}
	case "TXXX":
		if len(fr.data) < 2 {
			return nil
		}
		enc := fr.data[0]
		_, rest := splitEncodedTwoPartBytes(enc, fr.data[1:])
		return splitDecodedTextValues(ver, enc, rest)
	default:
		if strings.HasPrefix(fr.id, "T") || fr.id == "MVNM" || fr.id == "MVIN" {
			return decodeTextPayload(ver, fr.data)
		}
		return nil
	}
}

func decodeTextPayload(ver byte, data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	enc := data[0]
	return splitDecodedTextValues(ver, enc, data[1:])
}

func splitDecodedTextValues(ver byte, enc byte, raw []byte) []string {
	s := decodeID3String(enc, raw)
	// Strip trailing NULs.
	s = strings.TrimRight(s, "\x00")
	if s == "" {
		return nil
	}
	if strings.Contains(s, "\x00") {
		parts := strings.SplitN(s, "\x00", maxTagItems)
		var out []string
		for _, p := range parts {
			if p != "" {
				out = append(out, p)
			}
		}
		return out
	}
	if ver == 3 && strings.Contains(s, "; ") {
		parts := strings.SplitN(s, "; ", maxTagItems)
		var out []string
		for _, p := range parts {
			if p != "" {
				out = append(out, p)
			}
		}
		return out
	}
	return []string{s}
}

func decodeID3String(enc byte, raw []byte) string {
	switch enc {
	case 0: // ISO-8859-1
		r := make([]rune, len(raw))
		for i, b := range raw {
			r[i] = rune(b)
		}
		return string(r)
	case 1: // UTF-16 with BOM
		if len(raw) < 2 {
			return ""
		}
		le := true
		start := 0
		if raw[0] == 0xFF && raw[1] == 0xFE {
			le = true
			start = 2
		} else if raw[0] == 0xFE && raw[1] == 0xFF {
			le = false
			start = 2
		}
		return decodeUTF16(raw[start:], le)
	case 2: // UTF-16BE without BOM
		return decodeUTF16(raw, false)
	case 3: // UTF-8
		return string(raw)
	default:
		return string(raw)
	}
}

func decodeUTF16(raw []byte, le bool) string {
	n := len(raw) / 2
	u := make([]uint16, n)
	for i := range n {
		if le {
			u[i] = binary.LittleEndian.Uint16(raw[2*i : 2*i+2])
		} else {
			u[i] = binary.BigEndian.Uint16(raw[2*i : 2*i+2])
		}
	}
	return string(utf16.Decode(u))
}

func encodeUTF16LEWithBOM(s string) []byte {
	u := utf16.Encode([]rune(s))
	out := make([]byte, 2+len(u)*2)
	out[0] = 0xFF
	out[1] = 0xFE
	for i, v := range u {
		binary.LittleEndian.PutUint16(out[2+2*i:4+2*i], v)
	}
	return out
}

func splitEncodedTwoPartBytes(enc byte, raw []byte) (part1, part2 []byte) {
	if enc == 1 || enc == 2 {
		for i := 0; i+1 < len(raw); i += 2 {
			if raw[i] == 0 && raw[i+1] == 0 {
				return raw[:i], raw[i+2:]
			}
		}
		return raw, nil
	}
	idx := bytes.IndexByte(raw, 0)
	if idx < 0 {
		return raw, nil
	}
	return raw[:idx], raw[idx+1:]
}

func splitEncodedTwoPart(enc byte, raw []byte) (string, string) {
	p1, p2 := splitEncodedTwoPartBytes(enc, raw)
	return strings.TrimRight(decodeID3String(enc, p1), "\x00"), strings.TrimRight(decodeID3String(enc, p2), "\x00")
}

// encodeID3Frame encodes text for key, and reports whether it knows the frame.
func encodeID3Frame(ver byte, key string, vals []string) (id3Frame, bool, error) {
	if len(vals) == 0 {
		return id3Frame{}, false, nil
	}
	if err := checkText(key, vals); err != nil {
		return id3Frame{}, false, err
	}
	if strings.HasPrefix(key, "TXXX:") {
		desc := key[5:]
		var payload []byte
		if ver == 4 {
			payload = append(payload, 0x03)
			payload = append(payload, desc...)
			payload = append(payload, 0x00)
			payload = append(payload, strings.Join(vals, "\x00")...)
		} else {
			payload = append(payload, 0x01)
			payload = append(payload, encodeUTF16LEWithBOM(desc)...)
			payload = append(payload, 0x00, 0x00)
			payload = append(payload, encodeUTF16LEWithBOM(strings.Join(vals, "; "))...)
		}
		return id3Frame{id: "TXXX", data: payload}, true, nil
	}
	if strings.HasPrefix(key, "UFID:") {
		owner := key[5:]
		payload := make([]byte, 0, len(owner)+1+len(vals[0]))
		payload = append(payload, owner...)
		payload = append(payload, 0x00)
		payload = append(payload, vals[0]...)
		return id3Frame{id: "UFID", data: payload}, true, nil
	}

	switch key {
	case "WFED":
		return id3Frame{id: "WFED", data: []byte(vals[0])}, true, nil
	case "PCST":
		v := strings.ToLower(strings.TrimSpace(vals[0]))
		if v == "1" || v == "true" {
			return id3Frame{id: "PCST", data: []byte{0, 0, 0, 0}}, true, nil
		}
		return id3Frame{}, false, nil
	case "POPM":
		email := ""
		ratingStr := vals[0]
		if idx := strings.LastIndex(vals[0], ":"); idx >= 0 {
			email = vals[0][:idx]
			ratingStr = vals[0][idx+1:]
		}
		r, err := strconv.Atoi(strings.TrimSpace(ratingStr))
		if err != nil || r < 0 {
			r = 0
		}
		if r > 255 {
			r = 255
		}
		payload := make([]byte, 0, len(email)+6)
		payload = append(payload, email...)
		payload = append(payload, 0x00, byte(r), 0, 0, 0, 0)
		return id3Frame{id: "POPM", data: payload}, true, nil
	case "USLT", "COMM":
		var payload []byte
		if ver == 4 {
			payload = append(payload, 0x03, 'e', 'n', 'g', 0x00)
			payload = append(payload, vals[0]...)
		} else {
			payload = append(payload, 0x01, 'e', 'n', 'g', 0xFF, 0xFE, 0x00, 0x00)
			payload = append(payload, encodeUTF16LEWithBOM(vals[0])...)
		}
		return id3Frame{id: key, data: payload}, true, nil
	case "TIT2", "TIT3", "TALB", "TPE1", "TPE2", "TSOP", "TSOA", "TSO2", "TRCK", "TPOS",
		"TDRC", "TYER", "TDAT", "TCON", "TCOM", "TCMP", "TBPM", "TPUB", "TLAN",
		"TDES", "TGID", "TDRL", "MVNM", "MVIN":
		var payload []byte
		if ver == 4 {
			payload = append(payload, 0x03)
			payload = append(payload, strings.Join(vals, "\x00")...)
		} else {
			payload = append(payload, 0x01)
			payload = append(payload, encodeUTF16LEWithBOM(strings.Join(vals, "; "))...)
		}
		return id3Frame{id: key, data: payload}, true, nil
	default:
		return id3Frame{}, false, nil
	}
}

func encodeAPICFrame(ver byte, cover *CoverArt) id3Frame {
	mime := cover.MIMEType
	if mime == "" {
		mime = "image/jpeg"
	}
	picType := cover.PictureType
	if picType == 0 {
		picType = 3 // Front Cover
	}
	var payload []byte
	if ver == 4 {
		payload = append(payload, 0x03)
		payload = append(payload, mime...)
		payload = append(payload, 0x00, picType)
		payload = append(payload, cover.Description...)
		payload = append(payload, 0x00)
	} else {
		payload = append(payload, 0x00)
		payload = append(payload, mime...)
		payload = append(payload, 0x00, picType)
		payload = append(payload, cover.Description...)
		payload = append(payload, 0x00)
	}
	payload = append(payload, cover.Data...)
	return id3Frame{id: "APIC", data: payload}
}

func decodeAPICFrame(data []byte) *CoverArt {
	if len(data) < 4 {
		return nil
	}
	enc := data[0]
	rest := data[1:]
	mimeEnd := bytes.IndexByte(rest, 0)
	if mimeEnd < 0 || mimeEnd+2 > len(rest) {
		return nil
	}
	mime := string(rest[:mimeEnd])
	picType := rest[mimeEnd+1]
	descBytes, imgBytes := splitEncodedTwoPartBytes(enc, rest[mimeEnd+2:])
	return &CoverArt{
		MIMEType:    mime,
		PictureType: picType,
		Description: strings.TrimRight(decodeID3String(enc, descBytes), "\x00"),
		Data:        append([]byte(nil), imgBytes...),
	}
}
