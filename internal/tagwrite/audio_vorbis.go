package tagwrite

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
)

const (
	flacMagic               = "fLaC"
	flacBlockVorbisComment  = 4
	flacBlockPicture        = 6
	flacMaxBlockPayloadSize = (1 << 24) - 1
	flacOwnVendor           = "Beamfall"
)

type flacBlock struct {
	blockType byte
	data      []byte
}

// ReadFLAC parses VORBIS_COMMENT and PICTURE metadata blocks from a FLAC byte slice.
func ReadFLAC(data []byte) (map[string][]string, *CoverArt, error) {
	blocks, _, err := parseFLACMetadata(data)
	if err != nil {
		return nil, nil, err
	}
	tags := make(map[string][]string)
	var cover *CoverArt
	text := 0
	for _, b := range blocks {
		switch b.blockType {
		case flacBlockVorbisComment:
			if text += len(b.data); text > maxTagText {
				return nil, nil, fmt.Errorf("%w: more than %d bytes of Vorbis comments", ErrMutationRefused, maxTagText)
			}
			_, comments, err := parseVorbisComment(b.data)
			if err != nil {
				return nil, nil, err
			}
			for _, comment := range comments {
				if key := comment.key(); key != "" {
					tags[key] = append(tags[key], comment.value())
				}
			}
		case flacBlockPicture:
			pic, err := parseFLACPicture(b.data)
			if err == nil && (cover == nil || pic.PictureType == 3) {
				cover = pic
			}
		}
	}
	return tags, cover, nil
}

// WriteFLAC updates VORBIS_COMMENT and optional PICTURE metadata blocks in a FLAC
// file while preserving STREAMINFO, SEEKTABLE, CUESHEET, PADDING, and all audio
// frames byte-for-byte.
func WriteFLAC(data []byte, updates map[string][]string, cover *CoverArt, opts WriteOptions) ([]byte, error) {
	blocks, audioOffset, err := parseFLACMetadata(data)
	if err != nil {
		return nil, err
	}

	vendor := flacOwnVendor
	var existing []vorbisComment
	foundVC := false
	for _, b := range blocks {
		if b.blockType != flacBlockVorbisComment {
			continue
		}
		if foundVC {
			return nil, fmt.Errorf("%w: the FLAC file has more than one comment block", ErrMutationRefused)
		}
		foundVC = true
		vendor, existing, err = parseVorbisComment(b.data)
		if err != nil {
			return nil, err
		}
		if raw, err := serializeVorbisComment(vendor, existing); err != nil || !bytes.Equal(raw, b.data) {
			return nil, fmt.Errorf("%w: unexpected data after the FLAC comments", ErrMutationRefused)
		}
	}

	normUpdates := make(map[string][]string, len(updates))
	for k, vals := range updates {
		if len(vals) == 0 && !opts.AllowClear {
			continue
		}
		normUpdates[strings.ToUpper(strings.TrimSpace(k))] = vals
	}

	restoredKeys, restoredData := restoredTags(opts.Restore, strings.ToUpper)
	replaces := func(comment vorbisComment) bool {
		key := comment.key()
		_, replaced := normUpdates[key]
		return key != "" && (replaced || restoredKeys[key]) || restoredData[string(comment)] > 0
	}
	merged := slices.DeleteFunc(slices.Clone(existing), replaces)
	sortedKeys := make([]string, 0, len(normUpdates))
	for k := range normUpdates {
		sortedKeys = append(sortedKeys, k)
	}
	sort.Strings(sortedKeys)
	for _, k := range sortedKeys {
		if holdsTag(opts.Restore, k) {
			continue
		}
		if err := checkText(k, normUpdates[k]); err != nil {
			return nil, err
		}
		for _, v := range normUpdates[k] {
			merged = append(merged, vorbisComment(k+"="+v))
		}
	}
	restored := make([]vorbisComment, len(opts.Restore))
	for i, tag := range opts.Restore {
		restored[i] = vorbisComment(tag.Data)
	}
	merged = placeRestored(merged, restored, opts.Restore)

	vcBytes, err := serializeVorbisComment(vendor, merged)
	if err != nil {
		return nil, err
	}

	var picBytes []byte
	if cover != nil && len(cover.Data) > 0 {
		picBytes, err = serializeFLACPicture(cover)
		if err != nil {
			return nil, err
		}
	}

	replacesPicture := func(b flacBlock) bool {
		if picBytes == nil || b.blockType != flacBlockPicture {
			return false
		}
		old, err := parseFLACPicture(b.data)
		return err != nil || old.PictureType == 3
	}
	// An undo leaves no trace of a block that a write added.
	dropVC := len(merged) == 0 && vendor == flacOwnVendor

	var outBlocks []flacBlock
	picWritten := false
	for _, b := range blocks {
		switch b.blockType {
		case flacBlockVorbisComment:
			if !dropVC {
				outBlocks = append(outBlocks, flacBlock{blockType: flacBlockVorbisComment, data: vcBytes})
			}
		default:
			if !replacesPicture(b) {
				outBlocks = append(outBlocks, b)
			} else if !picWritten {
				outBlocks = append(outBlocks, flacBlock{blockType: flacBlockPicture, data: picBytes})
				picWritten = true
			}
		}
	}
	if !foundVC && !dropVC {
		outBlocks = append(outBlocks, flacBlock{blockType: flacBlockVorbisComment, data: vcBytes})
	}
	if picBytes != nil && !picWritten {
		outBlocks = append(outBlocks, flacBlock{blockType: flacBlockPicture, data: picBytes})
	}

	var out bytes.Buffer
	out.WriteString(flacMagic)
	for i, b := range outBlocks {
		if len(b.data) > flacMaxBlockPayloadSize {
			return nil, fmt.Errorf("%w: FLAC metadata block %d exceeds 16 MiB limit", ErrInvalidContainer, b.blockType)
		}
		hdr := b.blockType & 0x7F
		if i == len(outBlocks)-1 {
			hdr |= 0x80
		}
		var hdrBuf [4]byte
		binary.BigEndian.PutUint32(hdrBuf[:], uint32(len(b.data))) //nolint:gosec // G115: bounded by flacMaxBlockPayloadSize above.
		hdrBuf[0] = hdr
		out.Write(hdrBuf[:])
		out.Write(b.data)
	}
	out.Write(data[audioOffset:])
	if err := verifyFLAC(data, out.Bytes(), restoredData, replaces, replacesPicture); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func parseFLACMetadata(data []byte) ([]flacBlock, int, error) {
	if len(data) < 4 || string(data[0:4]) != flacMagic {
		return nil, 0, fmt.Errorf("%w: missing fLaC magic", ErrInvalidContainer)
	}
	pos := 4
	var blocks []flacBlock
	for {
		if pos+4 > len(data) {
			return nil, 0, fmt.Errorf("%w: truncated FLAC metadata block header", ErrInvalidContainer)
		}
		isLast := data[pos]&0x80 != 0
		blockType := data[pos] & 0x7F
		sz := int(data[pos+1])<<16 | int(data[pos+2])<<8 | int(data[pos+3])
		pos += 4
		if pos+sz > len(data) {
			return nil, 0, fmt.Errorf("%w: truncated FLAC metadata block %d", ErrInvalidContainer, blockType)
		}
		if len(blocks) == maxTagItems {
			return nil, 0, fmt.Errorf("%w: more than %d FLAC metadata blocks", ErrMutationRefused, maxTagItems)
		}
		blocks = append(blocks, flacBlock{
			blockType: blockType,
			data:      data[pos : pos+sz : pos+sz],
		})
		pos += sz
		if isLast {
			break
		}
	}
	return blocks, pos, nil
}

// vorbisComment is a comment as the block stores it, usually KEY=value.
type vorbisComment string

// key returns the key as readers know it, or "" for a comment without one.
func (c vorbisComment) key() string {
	key, _, ok := strings.Cut(string(c), "=")
	if !ok {
		return ""
	}
	return strings.ToUpper(legacyText(key))
}

func (c vorbisComment) value() string {
	_, value, _ := strings.Cut(string(c), "=")
	return value
}

func parseVorbisComment(data []byte) (string, []vorbisComment, error) {
	if len(data) < 8 {
		return "", nil, fmt.Errorf("%w: truncated VORBIS_COMMENT", ErrInvalidContainer)
	}
	vlen := int(binary.LittleEndian.Uint32(data[0:4]))
	if 4+vlen+4 > len(data) {
		return "", nil, fmt.Errorf("%w: invalid VORBIS_COMMENT vendor length", ErrInvalidContainer)
	}
	vendor := string(data[4 : 4+vlen])
	pos := 4 + vlen
	count := int(binary.LittleEndian.Uint32(data[pos : pos+4]))
	pos += 4
	if count < 0 || count > (len(data)-pos)/4 {
		return "", nil, fmt.Errorf("%w: VORBIS_COMMENT count %d exceeds remaining payload", ErrInvalidContainer, count)
	}
	if count > maxTagItems {
		return "", nil, fmt.Errorf("%w: more than %d Vorbis comments", ErrMutationRefused, maxTagItems)
	}
	comments := make([]vorbisComment, 0, count)
	for range count {
		if pos+4 > len(data) {
			return "", nil, fmt.Errorf("%w: truncated VORBIS_COMMENT entry header", ErrInvalidContainer)
		}
		clen := int(binary.LittleEndian.Uint32(data[pos : pos+4]))
		pos += 4
		if pos+clen > len(data) {
			return "", nil, fmt.Errorf("%w: truncated VORBIS_COMMENT entry", ErrInvalidContainer)
		}
		comments = append(comments, vorbisComment(data[pos:pos+clen]))
		pos += clen
	}
	return vendor, comments, nil
}

func serializeVorbisComment(vendor string, comments []vorbisComment) ([]byte, error) {
	var buf bytes.Buffer
	var u32 [4]byte
	if uint64(len(vendor)) > math.MaxUint32 || uint64(len(comments)) > math.MaxUint32 {
		return nil, fmt.Errorf("%w: VORBIS_COMMENT size overflow", ErrInvalidContainer)
	}
	binary.LittleEndian.PutUint32(u32[:], uint32(len(vendor))) //nolint:gosec // G115: checked above.
	buf.Write(u32[:])
	buf.WriteString(vendor)
	binary.LittleEndian.PutUint32(u32[:], uint32(len(comments))) //nolint:gosec // G115: checked above.
	buf.Write(u32[:])
	for _, entry := range comments {
		if uint64(len(entry)) > math.MaxUint32 {
			return nil, fmt.Errorf("%w: VORBIS_COMMENT entry too large", ErrInvalidContainer)
		}
		binary.LittleEndian.PutUint32(u32[:], uint32(len(entry))) //nolint:gosec // G115: checked above.
		buf.Write(u32[:])
		buf.WriteString(string(entry))
	}
	return buf.Bytes(), nil
}

func parseFLACPicture(data []byte) (*CoverArt, error) {
	if len(data) < 32 {
		return nil, fmt.Errorf("%w: truncated FLAC PICTURE block", ErrInvalidContainer)
	}
	pos := 0
	picType := binary.BigEndian.Uint32(data[pos : pos+4])
	pos += 4
	mimeLen := int(binary.BigEndian.Uint32(data[pos : pos+4]))
	pos += 4
	if pos+mimeLen+4 > len(data) {
		return nil, fmt.Errorf("%w: truncated FLAC PICTURE mime", ErrInvalidContainer)
	}
	mime := string(data[pos : pos+mimeLen])
	pos += mimeLen
	descLen := int(binary.BigEndian.Uint32(data[pos : pos+4]))
	pos += 4
	if pos+descLen+20 > len(data) {
		return nil, fmt.Errorf("%w: truncated FLAC PICTURE desc", ErrInvalidContainer)
	}
	desc := string(data[pos : pos+descLen])
	pos += descLen + 16 // skip width, height, depth, colors
	imgLen := int(binary.BigEndian.Uint32(data[pos : pos+4]))
	pos += 4
	if pos+imgLen > len(data) {
		return nil, fmt.Errorf("%w: truncated FLAC PICTURE data", ErrInvalidContainer)
	}
	return &CoverArt{
		MIMEType:    mime,
		Description: desc,
		PictureType: byte(picType & 0xFF),
		Data:        append([]byte(nil), data[pos:pos+imgLen]...),
	}, nil
}

func serializeFLACPicture(cover *CoverArt) ([]byte, error) {
	mime := cover.MIMEType
	if mime == "" {
		mime = "image/jpeg"
	}
	picType := uint32(cover.PictureType)
	if picType == 0 {
		picType = 3
	}
	if uint64(len(mime)) > math.MaxUint32 || uint64(len(cover.Description)) > math.MaxUint32 || uint64(len(cover.Data)) > math.MaxUint32 {
		return nil, fmt.Errorf("%w: FLAC PICTURE size overflow", ErrInvalidContainer)
	}
	var buf bytes.Buffer
	var u32 [4]byte
	put := func(v uint32) {
		binary.BigEndian.PutUint32(u32[:], v)
		buf.Write(u32[:])
	}
	put(picType)
	put(uint32(len(mime))) //nolint:gosec // G115: checked above.
	buf.WriteString(mime)
	put(uint32(len(cover.Description))) //nolint:gosec // G115: checked above.
	buf.WriteString(cover.Description)
	put(0)                       // width
	put(0)                       // height
	put(0)                       // depth
	put(0)                       // colors
	put(uint32(len(cover.Data))) //nolint:gosec // G115: checked above.
	buf.Write(cover.Data)
	return buf.Bytes(), nil
}
