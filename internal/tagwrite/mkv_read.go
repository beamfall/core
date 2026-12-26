package tagwrite

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

// Matroska element IDs the tag reader uses.
const (
	mkvEBML          = 0x1A45DFA3
	mkvSegment       = 0x18538067
	mkvSeekHead      = 0x114D9B74
	mkvSeek          = 0x4DBB
	mkvSeekID        = 0x53AB
	mkvSeekPosition  = 0x53AC
	mkvInfo          = 0x1549A966
	mkvTitle         = 0x7BA9
	mkvCluster       = 0x1F43B675
	mkvTags          = 0x1254C367
	mkvTag           = 0x7373
	mkvTargets       = 0x63C0
	mkvTargetType    = 0x68CA
	mkvTrackUID      = 0x63C5
	mkvEditionUID    = 0x63C9
	mkvChapterUID    = 0x63C4
	mkvAttachmentUID = 0x63C6
	mkvSimpleTag     = 0x67C8
	mkvTagName       = 0x45A3
	mkvTagLanguage   = 0x447A
	mkvTagString     = 0x4487
	mkvTagBinary     = 0x4485
	mkvTracks        = 0x1654AE6B
	mkvTrackEntry    = 0xAE
	mkvFlagDefault   = 0x88
	mkvChapters      = 0x1043A770
	mkvEditionEntry  = 0x45B9
	mkvChapterAtom   = 0xB6
	mkvChapterText   = 0x80
	mkvChapterString = 0x85

	mkvCues            = 0x1C53BB6B
	mkvAttachments     = 0x1941A469
	mkvAttachedFile    = 0x61A7
	mkvSegmentUID      = 0x73A4
	mkvTimestampScale  = 0x2AD7B1
	mkvTrackNumber     = 0xD7
	mkvTrackType       = 0x83
	mkvCodecID         = 0x86
	mkvDefaultDuration = 0x23E383
	mkvColour          = 0x55B0
	mkvBitDepth        = 0x6264
	mkvEditionDefault  = 0x45DB
	mkvChapterEnd      = 0x92
	mkvChapterLanguage = 0x437C
)

const (
	// maxMKVMetadata bounds the metadata read into memory from one file. The
	// index may name many elements that overlap, so it is not a limit for each.
	maxMKVMetadata = 16 << 20
	// maxMKVHeaders bounds the element headers read from one file.
	maxMKVHeaders = 4096
	// maxMKVTags bounds the tags read from one file.
	maxMKVTags = 1 << 16
	// mkvUnknownSize marks an element that runs to the end of its parent.
	mkvUnknownSize = -1
	// mkvWholeFile is the target level of tags about the file itself, and the
	// level of a tag that names none.
	mkvWholeFile = 50
)

// readMKVTags returns the title and the file-level tags of a Matroska or WebM
// file under their Matroska names.
func readMKVTags(r io.ReaderAt) (map[string][]string, error) {
	tags := map[string][]string{}
	title, count := "", 0
	if err := walkMKVMetadata(r, []uint32{mkvInfo, mkvTags}, func(id uint32, body []byte) error {
		if id == mkvTags {
			return readMKVTagList(body, tags, &count)
		}
		return eachMKVElement(body, func(id uint32, data []byte) error {
			if id == mkvTitle {
				title = mkvString(data)
			}
			return nil
		})
	}); err != nil {
		return nil, err
	}
	if title != "" && len(tags["TITLE"]) == 0 {
		tags["TITLE"] = []string{title}
	}
	return tags, nil
}

// walkMKVMetadata calls fn with the body of every element in wanted. It reads the
// metadata in front of the first cluster and what the seek index points to, never
// the streams.
func walkMKVMetadata(r io.ReaderAt, wanted []uint32, fn func(id uint32, body []byte) error) error {
	id, size, head, err := readMKVHeader(r, 0)
	if err != nil || id != mkvEBML || size < 0 {
		return fmt.Errorf("%w: not a Matroska file", ErrInvalidContainer)
	}
	at := head + size
	id, size, head, err = readMKVHeader(r, at)
	if err != nil || id != mkvSegment {
		return fmt.Errorf("%w: Matroska file has no segment", ErrInvalidContainer)
	}
	segment := at + head
	end := int64(-1)
	if size >= 0 {
		end = segment + size
	}

	budget := int64(maxMKVMetadata)
	seen := map[int64]bool{}
	type indexEntry struct {
		pos    int64
		target uint64
	}
	var indexed []indexEntry
	headers := 0
	// visit reads the element at pos and returns the offset after it, or -1
	// when the walk cannot go on from there.
	visit := func(pos int64) (int64, error) {
		headers++
		if headers > maxMKVHeaders {
			return -1, fmt.Errorf("%w: too many Matroska elements", ErrMutationRefused)
		}
		id, size, head, err := readMKVHeader(r, pos)
		if errors.Is(err, io.EOF) {
			return -1, nil
		}
		if err != nil {
			return -1, err
		}
		if id == mkvCluster || size < 0 {
			return -1, nil
		}
		next := pos + head + size
		if id != mkvSeekHead && !slices.Contains(wanted, id) || seen[pos] {
			return next, nil
		}
		seen[pos] = true
		if budget -= size; budget < 0 {
			return -1, fmt.Errorf("%w: Matroska metadata exceeds %d bytes", ErrMutationRefused, maxMKVMetadata)
		}
		body := make([]byte, size)
		if n, err := r.ReadAt(body, pos+head); n < len(body) {
			return -1, fmt.Errorf("%w: truncated Matroska metadata: %w", ErrInvalidContainer, err)
		}
		if id != mkvSeekHead {
			return next, fn(id, body)
		}
		return next, eachMKVElement(body, func(id uint32, data []byte) error {
			if id != mkvSeek {
				return nil
			}
			var target, offset uint64
			if err := eachMKVElement(data, func(id uint32, data []byte) error {
				switch id {
				case mkvSeekID:
					target = mkvUint(data)
				case mkvSeekPosition:
					offset = mkvUint(data)
				}
				return nil
			}); err != nil {
				return err
			}
			if known := target == mkvSeekHead || slices.ContainsFunc(wanted, func(id uint32) bool { return uint64(id) == target }); known && offset < 1<<62 {
				if len(indexed) == maxMKVHeaders {
					return fmt.Errorf("%w: too many Matroska index entries", ErrMutationRefused)
				}
				indexed = append(indexed, indexEntry{segment + int64(offset), target}) //nolint:gosec // G115: bounded above.
			}
			return nil
		})
	}

	for pos := segment; pos >= 0 && (end < 0 || pos < end); {
		if pos, err = visit(pos); err != nil {
			return err
		}
	}
	for i := 0; i < len(indexed); i++ {
		// An index entry left behind by an editor points at something else.
		id, _, _, err := readMKVHeader(r, indexed[i].pos)
		if err != nil || uint64(id) != indexed[i].target {
			if headers++; headers > maxMKVHeaders {
				return fmt.Errorf("%w: too many Matroska elements", ErrMutationRefused)
			}
			continue
		}
		if _, err := visit(indexed[i].pos); err != nil {
			return err
		}
	}
	return nil
}

// readMKVTagList adds the tags about the file itself. Tags of a track, chapter,
// edition or attachment, or of a collection the file is part of, are not its own.
func readMKVTagList(body []byte, tags map[string][]string, count *int) error {
	languages := map[string]string{}
	return eachMKVElement(body, func(id uint32, data []byte) error {
		if id != mkvTag {
			return nil
		}
		wholeFile := true
		type simpleTag struct{ name, language, text string }
		var found []simpleTag
		err := eachMKVElement(data, func(id uint32, data []byte) error {
			switch id {
			case mkvTargets:
				return eachMKVElement(data, func(id uint32, data []byte) error {
					switch id {
					case mkvTargetType:
						if level := mkvUint(data); level != 0 && level != mkvWholeFile {
							wholeFile = false
						}
					case mkvTrackUID, mkvEditionUID, mkvChapterUID, mkvAttachmentUID:
						if mkvUint(data) != 0 {
							wholeFile = false
						}
					}
					return nil
				})
			case mkvSimpleTag:
				tag := simpleTag{language: "und"}
				hasText := false
				err := eachMKVElement(data, func(id uint32, data []byte) error {
					switch id {
					case mkvTagName:
						tag.name = strings.ToUpper(strings.TrimSpace(mkvString(data)))
					case mkvTagLanguage:
						tag.language = mkvString(data)
					case mkvTagString:
						tag.text, hasText = mkvString(data), true
					}
					return nil
				})
				if tag.name != "" && hasText && tag.text != "" && len(found) <= maxMKVTags {
					found = append(found, tag)
				}
				return err
			}
			return nil
		})
		if err != nil || !wholeFile {
			return err
		}
		for _, tag := range found {
			// The first language of a name wins; its other values are a list.
			if language, ok := languages[tag.name]; ok && language != tag.language {
				continue
			}
			languages[tag.name] = tag.language
			if *count++; *count > maxMKVTags {
				return fmt.Errorf("%w: too many Matroska tags", ErrMutationRefused)
			}
			tags[tag.name] = append(tags[tag.name], tag.text)
		}
		return nil
	})
}

// readMKVHeader returns the ID, the payload size and the header length of the
// element at pos.
func readMKVHeader(r io.ReaderAt, pos int64) (id uint32, size, head int64, err error) {
	var buf [12]byte
	n, err := r.ReadAt(buf[:], pos)
	if n == 0 {
		return 0, 0, 0, errors.Join(err, io.EOF)
	}
	id, size, length, err := parseMKVHeader(buf[:n])
	return id, size, int64(length), err
}

func parseMKVHeader(data []byte) (id uint32, size int64, length int, err error) {
	malformed := fmt.Errorf("%w: malformed Matroska element", ErrInvalidContainer)
	if len(data) == 0 {
		return 0, 0, 0, malformed
	}
	width := 1
	for ; width <= 4 && data[0]&(0x80>>(width-1)) == 0; width++ {
	}
	if width > 4 || len(data) <= width {
		return 0, 0, 0, malformed
	}
	for _, b := range data[:width] {
		id = id<<8 | uint32(b)
	}
	data = data[width:]
	sizeWidth := 1
	for ; sizeWidth <= 8 && data[0]&(0x80>>(sizeWidth-1)) == 0; sizeWidth++ {
	}
	if sizeWidth > 8 || len(data) < sizeWidth {
		return 0, 0, 0, malformed
	}
	value := int64(data[0]) & (0x80>>(sizeWidth-1) - 1)
	for _, b := range data[1:sizeWidth] {
		value = value<<8 | int64(b)
	}
	if value == 1<<(7*sizeWidth)-1 {
		value = mkvUnknownSize
	}
	return id, value, width + sizeWidth, nil
}

// eachMKVElement calls fn with every direct child in body.
func eachMKVElement(body []byte, fn func(id uint32, data []byte) error) error {
	for len(body) > 0 {
		id, size, head, err := parseMKVHeader(body)
		if err != nil {
			return err
		}
		body = body[head:]
		if size < 0 || size > int64(len(body)) {
			return fmt.Errorf("%w: truncated Matroska element", ErrInvalidContainer)
		}
		if err := fn(id, body[:size]); err != nil {
			return err
		}
		body = body[size:]
	}
	return nil
}

func mkvUint(data []byte) uint64 {
	if len(data) > 8 {
		return 0
	}
	var buf [8]byte
	copy(buf[8-len(data):], data)
	return binary.BigEndian.Uint64(buf[:])
}

func mkvString(data []byte) string { return strings.TrimRight(string(data), "\x00") }
