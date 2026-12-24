package tagwrite

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
)

// ErrInvalidContainer is returned when an audio/media container cannot be parsed safely.
var ErrInvalidContainer = errors.New("tagwrite: invalid container format")

type id3Frame struct {
	id    string
	flags [2]byte
	data  []byte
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
	return tags, cover, ver, nil
}

// WriteID3 updates ID3v2 tags in an .mp3, .wav, or .aiff/.aif buffer while preserving
// all audio frames and untouched metadata frames intact.
func WriteID3(data []byte, ext string, updates map[string][]string, cover *CoverArt, opts WriteOptions) ([]byte, error) {
	ext = strings.ToLower(ext)
	existingTag, err := extractID3TagBytes(data, ext)
	if err != nil {
		return nil, err
	}

	var existingFrames []id3Frame
	var existingVer byte = 4
	if len(existingTag) > 0 {
		existingVer, existingFrames, err = parseID3Tag(existingTag)
		if err != nil {
			return nil, err
		}
	}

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

	// Keep untouched frames, re-encoding known text frames if switching versions.
	var outFrames []id3Frame
	for _, fr := range existingFrames {
		key := id3FrameKey(existingVer, fr)
		if key == "" {
			// Unknown/binary frame: keep as-is.
			outFrames = append(outFrames, fr)
			continue
		}
		if key == "APIC" && cover != nil {
			continue
		}
		if _, replaced := normUpdates[key]; replaced || replacesUserText(normUpdates, key) || holdsTag(opts.Restore, key) {
			continue
		}
		// Re-encode text/known frames if converting between v2.3 and v2.4.
		if existingVer != targetVer {
			if decoded := decodeSingleID3Frame(existingVer, fr); decoded != nil {
				// A frame whose text cannot be converted stays as it is.
				if reencoded, ok, err := encodeID3Frame(targetVer, key, legacyTexts(decoded)); err == nil && ok {
					outFrames = append(outFrames, reencoded)
					continue
				}
			}
		}
		outFrames = append(outFrames, fr)
	}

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
			outFrames = append(outFrames, fr)
		}
	}
	for _, tag := range opts.Restore {
		fr, err := tag.id3Frame()
		if err != nil {
			return nil, err
		}
		outFrames = append(outFrames, fr)
	}

	if cover != nil && len(cover.Data) > 0 {
		outFrames = append(outFrames, encodeAPICFrame(targetVer, cover))
	}

	newTag, err := serializeID3Tag(targetVer, outFrames)
	if err != nil {
		return nil, err
	}
	return replaceID3TagBytes(data, ext, newTag)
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
	case ".wav":
		return extractRIFFChunk(data, "WAVE", func(id string) bool {
			return id == "id3 " || id == "ID3 "
		})
	case ".aiff", ".aif":
		return extractAIFFChunk(data, "ID3 ")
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
	case ".wav":
		return replaceRIFFChunk(data, "WAVE", "id3 ", func(id string) bool {
			return id == "id3 " || id == "ID3 "
		}, newTag)
	case ".aiff", ".aif":
		return replaceAIFFChunk(data, "ID3 ", newTag)
	default:
		return nil, fmt.Errorf("%w: unsupported ID3 container %q", ErrInvalidContainer, ext)
	}
}

func extractRIFFChunk(data []byte, formType string, match func(string) bool) ([]byte, error) {
	if len(data) < 12 || string(data[0:4]) != "RIFF" || string(data[8:12]) != formType {
		return nil, fmt.Errorf("%w: invalid RIFF/%s header", ErrInvalidContainer, formType)
	}
	end := min(8+int(binary.LittleEndian.Uint32(data[4:8])), len(data))
	for off := 12; off+8 <= end; {
		id := string(data[off : off+4])
		sz := int(binary.LittleEndian.Uint32(data[off+4 : off+8]))
		if off+8+sz > len(data) {
			return nil, fmt.Errorf("%w: RIFF chunk %q out of bounds", ErrInvalidContainer, id)
		}
		if match(id) {
			return data[off+8 : off+8+sz], nil
		}
		off += 8 + sz + (sz & 1)
	}
	return nil, nil
}

func replaceRIFFChunk(data []byte, formType, chunkID string, match func(string) bool, payload []byte) ([]byte, error) {
	if len(data) < 12 || string(data[0:4]) != "RIFF" || string(data[8:12]) != formType {
		return nil, fmt.Errorf("%w: invalid RIFF/%s header", ErrInvalidContainer, formType)
	}
	end := min(8+int(binary.LittleEndian.Uint32(data[4:8])), len(data))
	var body bytes.Buffer
	body.WriteString(formType)
	replaced := false
	for off := 12; off+8 <= end; {
		id := string(data[off : off+4])
		sz := int(binary.LittleEndian.Uint32(data[off+4 : off+8]))
		if off+8+sz > len(data) {
			return nil, fmt.Errorf("%w: RIFF chunk %q out of bounds", ErrInvalidContainer, id)
		}
		next := off + 8 + sz + (sz & 1)
		if next > len(data) {
			next = len(data)
		}
		if match(id) {
			if !replaced && len(payload) > 0 {
				writeRIFFChunk(&body, chunkID, payload)
				replaced = true
			}
		} else {
			writeRIFFChunk(&body, id, data[off+8:off+8+sz])
		}
		off = next
	}
	if !replaced && len(payload) > 0 {
		writeRIFFChunk(&body, chunkID, payload)
	}
	if int64(body.Len()) > math.MaxUint32 {
		return nil, fmt.Errorf("%w: RIFF size overflow", ErrInvalidContainer)
	}
	out := make([]byte, 8+body.Len())
	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], uint32(body.Len())) //nolint:gosec // G115: bounds-checked above.
	copy(out[8:], body.Bytes())
	return out, nil
}

func writeRIFFChunk(buf *bytes.Buffer, id string, payload []byte) {
	buf.WriteString(id)
	var sz [4]byte
	binary.LittleEndian.PutUint32(sz[:], uint32(len(payload))) //nolint:gosec // G115: bounded by caller.
	buf.Write(sz[:])
	buf.Write(payload)
	if len(payload)&1 == 1 {
		buf.WriteByte(0)
	}
}

func extractAIFFChunk(data []byte, chunkID string) ([]byte, error) {
	if len(data) < 12 || string(data[0:4]) != "FORM" || (string(data[8:12]) != "AIFF" && string(data[8:12]) != "AIFC") {
		return nil, fmt.Errorf("%w: invalid FORM/AIFF header", ErrInvalidContainer)
	}
	end := min(8+int(binary.BigEndian.Uint32(data[4:8])), len(data))
	for off := 12; off+8 <= end; {
		id := string(data[off : off+4])
		sz := int(binary.BigEndian.Uint32(data[off+4 : off+8]))
		if off+8+sz > len(data) {
			return nil, fmt.Errorf("%w: AIFF chunk %q out of bounds", ErrInvalidContainer, id)
		}
		if id == chunkID {
			return data[off+8 : off+8+sz], nil
		}
		off += 8 + sz + (sz & 1)
	}
	return nil, nil
}

func replaceAIFFChunk(data []byte, chunkID string, payload []byte) ([]byte, error) {
	if len(data) < 12 || string(data[0:4]) != "FORM" || (string(data[8:12]) != "AIFF" && string(data[8:12]) != "AIFC") {
		return nil, fmt.Errorf("%w: invalid FORM/AIFF header", ErrInvalidContainer)
	}
	formType := string(data[8:12])
	end := min(8+int(binary.BigEndian.Uint32(data[4:8])), len(data))
	var body bytes.Buffer
	body.WriteString(formType)
	replaced := false
	for off := 12; off+8 <= end; {
		id := string(data[off : off+4])
		sz := int(binary.BigEndian.Uint32(data[off+4 : off+8]))
		if off+8+sz > len(data) {
			return nil, fmt.Errorf("%w: AIFF chunk %q out of bounds", ErrInvalidContainer, id)
		}
		next := off + 8 + sz + (sz & 1)
		if next > len(data) {
			next = len(data)
		}
		if id == chunkID {
			if !replaced && len(payload) > 0 {
				writeAIFFChunk(&body, chunkID, payload)
				replaced = true
			}
		} else {
			writeAIFFChunk(&body, id, data[off+8:off+8+sz])
		}
		off = next
	}
	if !replaced && len(payload) > 0 {
		writeAIFFChunk(&body, chunkID, payload)
	}
	if int64(body.Len()) > math.MaxUint32 {
		return nil, fmt.Errorf("%w: AIFF size overflow", ErrInvalidContainer)
	}
	out := make([]byte, 8+body.Len())
	copy(out[0:4], "FORM")
	binary.BigEndian.PutUint32(out[4:8], uint32(body.Len())) //nolint:gosec // G115: bounds-checked above.
	copy(out[8:], body.Bytes())
	return out, nil
}

func writeAIFFChunk(buf *bytes.Buffer, id string, payload []byte) {
	buf.WriteString(id)
	var sz [4]byte
	binary.BigEndian.PutUint32(sz[:], uint32(len(payload))) //nolint:gosec // G115: bounded by caller.
	buf.Write(sz[:])
	buf.Write(payload)
	if len(payload)&1 == 1 {
		buf.WriteByte(0)
	}
}

func parseID3Tag(tag []byte) (byte, []id3Frame, error) {
	if len(tag) < 10 || string(tag[0:3]) != "ID3" {
		return 0, nil, fmt.Errorf("%w: missing ID3 magic", ErrInvalidContainer)
	}
	ver := tag[3]
	if ver != 3 && ver != 4 {
		return 0, nil, fmt.Errorf("%w: unsupported ID3v2.%d version", ErrInvalidContainer, ver)
	}
	flags := tag[5]
	tagSize := int(decodeSynchsafe(tag[6:10]))
	if 10+tagSize > len(tag) {
		return 0, nil, fmt.Errorf("%w: ID3v2 tag truncated", ErrInvalidContainer)
	}
	body := tag[10 : 10+tagSize]
	unsynced := flags&0x80 != 0
	if ver == 3 && unsynced {
		body = undoUnsync(body)
	}
	pos := 0
	// Skip optional extended header.
	if flags&0x40 != 0 {
		if len(body) < 4 {
			return 0, nil, fmt.Errorf("%w: truncated ID3v2 extended header", ErrInvalidContainer)
		}
		var extSize int
		if ver == 4 {
			extSize = int(decodeSynchsafe(body[0:4]))
		} else {
			extSize = 4 + int(binary.BigEndian.Uint32(body[0:4]))
		}
		if extSize > len(body) {
			return 0, nil, fmt.Errorf("%w: invalid ID3v2 extended header size", ErrInvalidContainer)
		}
		pos = extSize
	}

	var frames []id3Frame
	for pos+10 <= len(body) {
		// Padding starts with 0x00.
		if body[pos] == 0 {
			break
		}
		id := string(body[pos : pos+4])
		var frameSize int
		if ver == 4 {
			frameSize = int(decodeSynchsafe(body[pos+4 : pos+8]))
		} else {
			frameSize = int(binary.BigEndian.Uint32(body[pos+4 : pos+8]))
		}
		var frFlags [2]byte
		frFlags[0] = body[pos+8]
		frFlags[1] = body[pos+9]
		pos += 10
		if frameSize < 0 || pos+frameSize > len(body) {
			return 0, nil, fmt.Errorf("%w: ID3v2 frame %q truncated", ErrInvalidContainer, id)
		}
		frameData := append([]byte(nil), body[pos:pos+frameSize]...)
		if ver == 4 {
			// serializeID3Tag writes plain frames, so the flags go with the encoding.
			if unsynced || frFlags[1]&id3v24Unsync != 0 {
				frameData = undoUnsync(frameData)
				frFlags[1] &^= id3v24Unsync
			}
			if frFlags[1]&id3v24FormatMask == id3v24DataLength && len(frameData) >= 4 {
				frameData = frameData[4:]
				frFlags[1] &^= id3v24DataLength
			}
		}
		frames = append(frames, id3Frame{id: id, flags: frFlags, data: frameData})
		pos += frameSize
	}
	return ver, frames, nil
}

// Bits of the second flag byte of an ID3v2.4 frame. The mask covers every one
// that changes how the data after the frame header is laid out.
const (
	id3v24DataLength = 0x01
	id3v24Unsync     = 0x02
	id3v24FormatMask = 0x4F
)

// undoUnsync removes the zero byte ID3 unsynchronisation puts after each 0xFF.
func undoUnsync(data []byte) []byte {
	return bytes.ReplaceAll(data, []byte{0xFF, 0x00}, []byte{0xFF})
}

func serializeID3Tag(ver byte, frames []id3Frame) ([]byte, error) {
	var body bytes.Buffer
	for _, fr := range frames {
		if len(fr.id) != 4 {
			continue
		}
		body.WriteString(fr.id)
		if ver == 4 {
			if len(fr.data) > 0x0FFFFFFF {
				return nil, fmt.Errorf("%w: ID3v2.4 frame too large", ErrInvalidContainer)
			}
			sz := encodeSynchsafe(uint32(len(fr.data))) //nolint:gosec // G115: checked above.
			body.Write(sz[:])
		} else {
			if uint64(len(fr.data)) > math.MaxUint32 {
				return nil, fmt.Errorf("%w: ID3v2.3 frame too large", ErrInvalidContainer)
			}
			var sz [4]byte
			binary.BigEndian.PutUint32(sz[:], uint32(len(fr.data))) //nolint:gosec // G115: checked above.
			body.Write(sz[:])
		}
		body.Write(fr.flags[:])
		body.Write(fr.data)
	}
	if body.Len() > 0x0FFFFFFF {
		return nil, fmt.Errorf("%w: ID3v2 tag exceeds synchsafe limit", ErrInvalidContainer)
	}
	header := make([]byte, 10)
	copy(header[0:3], "ID3")
	header[3] = ver
	header[4] = 0
	header[5] = 0
	sz := encodeSynchsafe(uint32(body.Len())) //nolint:gosec // G115: checked above.
	copy(header[6:10], sz[:])

	out := make([]byte, 0, 10+body.Len())
	out = append(out, header...)
	out = append(out, body.Bytes()...)
	return out, nil
}

func id3FrameKey(ver byte, fr id3Frame) string {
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
	case "TIT2", "TIT3", "TALB", "TPE1", "TPE2", "TSOP", "TSOA", "TSO2", "TRCK", "TPOS",
		"TDRC", "TYER", "TDAT", "TCON", "TCOM", "TCMP", "USLT", "TBPM", "POPM",
		"COMM", "TPUB", "TLAN", "PCST", "TDES", "TGID", "WFED", "TDRL", "MVNM", "MVIN", "APIC":
		return fr.id
	default:
		_ = ver
		return ""
	}
}

func decodeID3Frames(ver byte, frames []id3Frame) (map[string][]string, *CoverArt) {
	tags := make(map[string][]string)
	var cover *CoverArt
	for _, fr := range frames {
		if fr.id == "APIC" {
			if c := decodeAPICFrame(fr.data); c != nil && (cover == nil || c.PictureType == 3) {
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
		parts := strings.Split(s, "\x00")
		var out []string
		for _, p := range parts {
			if p != "" {
				out = append(out, p)
			}
		}
		return out
	}
	if ver == 3 && strings.Contains(s, "; ") {
		parts := strings.Split(s, "; ")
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
