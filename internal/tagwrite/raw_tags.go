package tagwrite

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
)

// rawXMPPartKey names the whole part of an image that holds its XMP packet. It is
// empty for an image without one.
const rawXMPPartKey = "xmp part"

// RawTag is one embedded tag as its file holds it: an ID3 frame, a Vorbis
// comment, an MP4 item or the XMP part of an image. It keeps what the text of a tag does not say, such as
// its encoding.
type RawTag struct {
	Key string
	// Version is the ID3v2 version whose layout Data has.
	Version byte `json:",omitempty"`
	Data    []byte
	// Pos is the place of the tag among all of the file, from 1. An undo puts
	// the tag there. It is 0 in journals from before it was kept.
	Pos int `json:",omitempty"`
}

// readEmbeddedTags returns the embedded tags of an audio or MP4 file in their order,
// without cover art.
func readEmbeddedTags(data []byte, format string) ([]RawTag, error) {
	var tags []RawTag
	switch format {
	case "mp3", "wav", "aiff", "aif":
		tagBytes, err := extractID3TagBytes(data, "."+format)
		if err != nil || len(tagBytes) == 0 {
			return nil, err
		}
		ver, frames, err := parseID3Tag(tagBytes)
		if err != nil {
			return nil, err
		}
		for i, fr := range frames {
			if key := id3FrameKey(ver, fr); key != "" && key != "APIC" {
				tags = append(tags, RawTag{Key: key, Version: ver, Data: slices.Concat([]byte(fr.id), fr.flags[:], fr.data), Pos: i + 1})
			}
		}
	case "flac":
		blocks, _, err := parseFLACMetadata(data)
		if err != nil {
			return nil, err
		}
		for _, b := range blocks {
			if b.blockType != flacBlockVorbisComment {
				continue
			}
			_, comments, err := parseVorbisComment(b.data)
			if err != nil {
				return nil, err
			}
			for i, comment := range comments {
				if key := comment.key(); key != "" {
					tags = append(tags, RawTag{Key: key, Data: []byte(comment), Pos: i + 1})
				}
			}
			break
		}
	case "mp4", "m4a", "m4b", "m4v", "mov":
		ilst, err := findMP4Ilst(data)
		if err != nil {
			return nil, err
		}
		items, err := parseMP4Items(ilst)
		if err != nil {
			return nil, err
		}
		for i, it := range items {
			if key, _ := decodeMP4IlstItem(it); key != "" && it.typ != "covr" {
				tags = append(tags, RawTag{Key: key, Data: bytes.Clone(ilst[it.off : it.off+it.size]), Pos: i + 1})
			}
		}
	}
	return tags, nil
}

// replacedTags returns the tags of before whose field after holds differently.
func replacedTags(before, after []RawTag) []RawTag {
	fields := func(tags []RawTag) map[string][][]byte {
		out := map[string][][]byte{}
		for _, tag := range tags {
			key := strings.ToLower(tag.Key)
			out[key] = append(out[key], tag.Data)
		}
		return out
	}
	was, is := fields(before), fields(after)
	var out []RawTag
	for _, tag := range before {
		if key := strings.ToLower(tag.Key); !slices.EqualFunc(was[key], is[key], bytes.Equal) {
			out = append(out, tag)
		}
	}
	return out
}

// placeRestored puts each restored item where its tag was in the file.
func placeRestored[T any](items, restored []T, tags []RawTag) []T {
	order := make([]int, len(tags))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return tags[a].Pos - tags[b].Pos })
	kept := items
	items = make([]T, 0, len(kept)+len(restored))
	var last []T
	for _, i := range order {
		if tags[i].Pos == 0 {
			last = append(last, restored[i])
			continue
		}
		for len(items) < tags[i].Pos-1 && len(kept) > 0 {
			items, kept = append(items, kept[0]), kept[1:]
		}
		items = append(items, restored[i])
	}
	return append(append(items, kept...), last...)
}

// restoredTags returns the keys in the form of fold, and how often each stored
// tag occurs.
func restoredTags(tags []RawTag, fold func(string) string) (keys map[string]bool, data map[string]int) {
	keys, data = make(map[string]bool, len(tags)), make(map[string]int, len(tags))
	for _, tag := range tags {
		keys[fold(tag.Key)] = true
		data[string(tag.Data)]++
	}
	return keys, data
}

func holdsTag(tags []RawTag, key string) bool {
	return slices.ContainsFunc(tags, func(tag RawTag) bool { return strings.EqualFold(tag.Key, key) })
}

// HoldsRaw reports whether an undo can put the tag back as the file held it.
func (p *PriorTagSnapshot) HoldsRaw(key string) bool {
	return holdsTag(p.Raw, key) || holdsTag(p.Raw, rawXMPPartKey)
}

// id3Frame returns the frame that readEmbeddedTags stored.
func (t RawTag) id3Frame() (id3Frame, error) {
	if len(t.Data) < 6 {
		return id3Frame{}, fmt.Errorf("%w: stored ID3 frame of %q is too short", ErrMutationRefused, t.Key)
	}
	return id3Frame{id: string(t.Data[:4]), flags: [2]byte(t.Data[4:6]), data: t.Data[6:]}, nil
}

// checkText refuses text that lost characters. Writing it would replace what
// the file holds with damage.
func checkText(key string, vals []string) error {
	if DamagedText(append([]string{key}, vals...)) {
		return fmt.Errorf("%w: the text of tag %q is damaged", ErrMutationRefused, key)
	}
	return nil
}
