package tagwrite

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
)

// The checks below read a written file again before it replaces the old one.
// They walk all of both files and refuse any difference that is not listed at
// the check, so that a mistake of a writer, or a part of a file that nobody
// thought of, is refused instead of losing data. Old and new content are in
// memory already, so they compare in place.

func errChanged(what string) error {
	return fmt.Errorf("%w: the write would change %s", ErrMutationRefused, what)
}

// restoredAll reports whether out has what an undo restores as often as wanted.
func restoredAll(want, out map[string]int) bool {
	for data, n := range want {
		if out[data] < n {
			return false
		}
	}
	return true
}

// verifyID3 lets a write change the frames of the updated and restored tags, the
// size of the tag, and the size of the file in a RIFF or IFF header. want is the
// header and the padding of the new tag, and kept are the frames that stay.
func verifyID3(data, out []byte, ext string, want id3Tag, kept []id3Frame, restored map[string]int, replaces func(byte, id3Frame) bool) error {
	oldTag, err := extractID3TagBytes(data, ext)
	if err != nil {
		return err
	}
	newTag, err := extractID3TagBytes(out, ext)
	if err != nil {
		return errChanged("the file layout")
	}
	unsync := byte(0)
	if want.ver == 3 {
		unsync = id3Unsync // Its frames are written without.
	}
	var frames []id3Frame
	found := map[string]int{}
	if len(newTag) > 0 {
		tag, err := scanID3Tag(newTag)
		if err != nil || tag.problem != nil {
			return errChanged("the layout of the ID3 tag")
		}
		if tag.ver != want.ver || (tag.flags^want.flags)&^unsync != 0 || tag.padding != want.padding || !bytes.Equal(tag.extended, want.extended) {
			return errChanged("the layout of the ID3 tag")
		}
		frames = slices.DeleteFunc(tag.frames, func(fr id3Frame) bool {
			if !replaces(tag.ver, fr) {
				return false
			}
			if len(restored) > 0 {
				found[fr.stamp()]++
			}
			return true
		})
	}
	if !restoredAll(restored, found) {
		return errChanged("a restored ID3 frame")
	}
	if !slices.EqualFunc(kept, frames, id3Frame.equal) {
		return errChanged("other ID3 frames")
	}
	if ext == ".mp3" || ext == "" {
		if !bytes.Equal(data[len(oldTag):], out[len(newTag):]) {
			return errChanged("the audio")
		}
		return nil
	}
	was, err := parseIFF(data, ext)
	if err != nil {
		return err
	}
	is, err := parseIFF(out, ext)
	if err != nil || is.problem != nil {
		return errChanged("the file layout")
	}
	isTag := func(chunk iffChunk) bool { return isID3Chunk(chunk.id) }
	if was.magic != is.magic || was.form != is.form || !bytes.Equal(was.rest, is.rest) || !slices.EqualFunc(slices.DeleteFunc(was.chunks, isTag), slices.DeleteFunc(is.chunks, isTag),
		func(a, b iffChunk) bool {
			// The last chunk may gain the padding byte that it lacked.
			return a.id == b.id && bytes.Equal(a.data, b.data) && (bytes.HasPrefix(a.raw, b.raw) || bytes.HasPrefix(b.raw, a.raw))
		}) {
		return errChanged("other chunks")
	}
	return nil
}

// verifyFLAC lets a write change the updated and restored comments, the front
// cover for a new one, and the vendor text where the file had none.
func verifyFLAC(data, out []byte, restored map[string]int, replaces func(vorbisComment) bool, replacesPicture func(flacBlock) bool) error {
	found := map[string]int{}
	read := func(data []byte) (others []flacBlock, vendor string, comments []vorbisComment, audio []byte, err error) {
		blocks, at, err := parseFLACMetadata(data)
		if err != nil {
			return nil, "", nil, nil, err
		}
		for _, b := range blocks {
			switch {
			case b.blockType == flacBlockVorbisComment:
				if vendor, comments, err = parseVorbisComment(b.data); err != nil {
					return nil, "", nil, nil, err
				}
				clear(found)
				comments = slices.DeleteFunc(comments, func(c vorbisComment) bool {
					if !replaces(c) {
						return false
					}
					found[string(c)]++
					return true
				})
			case !replacesPicture(b):
				others = append(others, b)
			}
		}
		return others, vendor, comments, data[at:], nil
	}
	others, vendor, comments, audio, err := read(data)
	if err != nil {
		return err
	}
	newOthers, newVendor, newComments, newAudio, err := read(out)
	switch {
	case err != nil:
		return errChanged("the file layout")
	case !restoredAll(restored, found):
		return errChanged("a restored comment")
	case !bytes.Equal(audio, newAudio):
		return errChanged("the audio")
	case !slices.Equal(comments, newComments), vendor != newVendor && vendor != "" && vendor != flacOwnVendor:
		return errChanged("other comments")
	case !slices.EqualFunc(others, newOthers, func(a, b flacBlock) bool { return a.blockType == b.blockType && bytes.Equal(a.data, b.data) }):
		return errChanged("other metadata blocks")
	}
	return nil
}

// verifyMP4 lets a write change the updated and restored items, the boxes around
// the items where the file had none or the write removes its own, the sizes of
// the boxes around them, and media offsets that follow what they point to.
func verifyMP4(data, out []byte, restored map[string]int, replaces func(mp4Box) bool) error {
	oldTop, err := parseMP4Boxes(data)
	if err != nil {
		return err
	}
	newTop, err := parseMP4Boxes(out)
	first := slices.IndexFunc(oldTop, func(b mp4Box) bool { return b.typ == "moov" })
	if err != nil || len(oldTop) != len(newTop) || first < 0 {
		return errChanged("the file layout")
	}
	oldMoov, newMoov := oldTop[first], newTop[first]
	threshold := oldMoov.off + oldMoov.size
	moved := len(out) != len(data)

	// place is where data of the old file is in the new one.
	place := func(at int64) int64 {
		if at >= int64(len(data)) {
			return at + int64(len(out)-len(data))
		}
		i, exact := slices.BinarySearchFunc(oldTop, at, func(b mp4Box, at int64) int { return cmp.Compare(int64(b.off), at) })
		if !exact {
			i--
		}
		if i < 0 || i == first {
			return at
		}
		return at + int64(newTop[i].off-oldTop[i].off)
	}
	// same compares two boxes of one size and what their offsets point to.
	same := func(was, is mp4Box) error {
		if was.typ != is.typ || was.size != is.size {
			return errChanged("the file layout")
		}
		var before, after []mp4Offset
		if moved {
			if before, err = mp4Offsets(was, int64(threshold)); err != nil {
				return err
			}
			// A base that moved may have crossed the end of the old moov.
			if after, err = mp4Offsets(is, int64(newMoov.off+newMoov.size)); err != nil || len(before) != len(after) {
				return errChanged("the media offsets")
			}
		}
		from := 0
		for i, offset := range before {
			at := offset.at - was.off
			if after[i].at-is.off != at || after[i].width != offset.width || at < from {
				return errChanged("the media offsets")
			}
			if !bytes.Equal(data[was.off+from:was.off+at], out[is.off+from:is.off+at]) {
				return errChanged(fmt.Sprintf("the %s atom", was.typ))
			}
			if after[i].value(out) != place(offset.value(data)) {
				return errChanged("the media offsets")
			}
			from = at + offset.width
		}
		if !bytes.Equal(data[was.off+from:was.off+was.size], out[is.off+from:is.off+is.size]) {
			return errChanged(fmt.Sprintf("the %s atom", was.typ))
		}
		return nil
	}
	for i := range oldTop {
		if i != first {
			if err := same(oldTop[i], newTop[i]); err != nil {
				return err
			}
		}
	}

	// size is how a box says its size, which stays the same.
	size := func(data []byte, b mp4Box) uint32 { return min(2, binary.BigEndian.Uint32(data[b.off:])) }
	oldPath, err := findMP4TagPath(oldTop)
	if err != nil {
		return err
	}
	newPath, err := findMP4TagPath(newTop)
	if err != nil {
		return errChanged("the file layout")
	}
	// Along the path to the items, all other boxes stay as they are.
	for depth := range len(mp4TagPath) - 1 {
		if depth < min(len(oldPath), len(newPath)) {
			was, is := oldPath[depth], newPath[depth]
			if was.hdrSize != is.hdrSize || size(data, was) != size(out, is) || !bytes.Equal(mp4BoxEnd(was), mp4BoxEnd(is)) {
				return errChanged("the file layout")
			}
		}
		var was, is []mp4Box
		if depth < len(oldPath) {
			if was, err = mp4OtherBoxes(oldPath, depth); err != nil {
				return err
			}
		}
		if depth < len(newPath) {
			if is, err = mp4OtherBoxes(newPath, depth); err != nil {
				return errChanged("the file layout")
			}
		}
		if depth == 2 && depth >= min(len(oldPath), len(newPath)) {
			// The write added or removed the box around the items.
			ours := append(was, is...)
			if len(ours) > 1 || len(ours) == 1 && ours[0].typ != "hdlr" {
				return errChanged("other metadata")
			}
			continue
		}
		if len(was) != len(is) {
			return errChanged("the file layout")
		}
		for i := range was {
			if err := same(was[i], is[i]); err != nil {
				return err
			}
		}
	}
	if len(oldPath) > 2 && len(newPath) > 2 && !bytes.Equal(oldPath[2].payload[:4], newPath[2].payload[:4]) {
		return errChanged("other metadata")
	}
	was, _, err := mp4KeptItems(oldPath, replaces)
	if err != nil {
		return err
	}
	is, found, err := mp4KeptItems(newPath, replaces)
	if err != nil || !slices.EqualFunc(was, is, bytes.Equal) {
		return errChanged("other metadata")
	}
	if !restoredAll(restored, found) {
		return errChanged("a restored MP4 item")
	}
	return nil
}

// mp4OtherBoxes returns the children of path[depth] that are not on the path,
// with their place in the file.
func mp4OtherBoxes(path []mp4Box, depth int) ([]mp4Box, error) {
	parent := path[depth]
	boxes, skip, err := mp4Children(parent)
	if err != nil {
		return nil, err
	}
	var others []mp4Box
	for _, b := range boxes {
		b.off += parent.off + parent.hdrSize + skip
		if depth+1 >= len(path) || b.off != path[depth+1].off {
			others = append(others, b)
		}
	}
	return others, nil
}

// mp4KeptItems returns the items that a write leaves alone, and how often each
// of the others occurs.
func mp4KeptItems(path []mp4Box, replaces func(mp4Box) bool) ([][]byte, map[string]int, error) {
	others := map[string]int{}
	if len(path) < len(mp4TagPath) {
		return nil, others, nil
	}
	ilst := path[len(path)-1].payload
	items, err := parseMP4Items(ilst)
	if err != nil {
		return nil, nil, err
	}
	var kept [][]byte
	for _, it := range items {
		if raw := ilst[it.off : it.off+it.size]; replaces(it) {
			others[string(raw)]++
		} else {
			kept = append(kept, raw)
		}
	}
	return kept, others, nil
}

// xmlFilter returns an element without the attributes that an update replaced.
// It reports false for an element that is itself part of the update. block
// counts the elements at the top, and path names the parents.
type xmlFilter func(block int, path []string, t xml.StartElement) (xml.StartElement, bool)

// sameXML reports whether two documents are equal, apart from what filter drops
// and white space around text.
func sameXML(a, b []byte, filter xmlFilter) bool {
	left, right := newXMLReader(a, filter), newXMLReader(b, filter)
	for {
		was, err := left.next()
		is, newErr := right.next()
		if err != nil || newErr != nil {
			return errors.Is(err, io.EOF) && errors.Is(newErr, io.EOF)
		}
		if !reflect.DeepEqual(was, is) {
			return false
		}
	}
}

type xmlReader struct {
	dec     *xml.Decoder
	filter  xmlFilter
	path    []string
	block   int
	pending xml.Token
}

func newXMLReader(data []byte, filter xmlFilter) *xmlReader {
	return &xmlReader{dec: xml.NewDecoder(bytes.NewReader(data)), filter: filter, block: -1}
}

// next returns the next token. Text comes as one string for all pieces between
// two other tokens.
func (r *xmlReader) next() (any, error) {
	if tok := r.pending; tok != nil {
		r.pending = nil
		return tok, nil
	}
	var text strings.Builder
	for {
		tok, err := r.dec.Token()
		if err != nil && (!errors.Is(err, io.EOF) || text.Len() == 0) {
			return nil, err
		}
		if err != nil {
			return text.String(), nil
		}
		switch t := tok.(type) {
		case xml.CharData:
			text.Write(bytes.TrimSpace(t))
			continue
		case xml.StartElement:
			if len(r.path) == 0 {
				r.block++
			}
			kept, ok := r.filter(r.block, r.path, t)
			if !ok {
				if err := r.dec.Skip(); err != nil {
					return nil, err
				}
				continue
			}
			tok = kept.Copy()
			r.path = append(r.path, t.Name.Local)
		case xml.EndElement:
			r.path = r.path[:len(r.path)-1]
		default:
			tok = xml.CopyToken(tok)
		}
		if text.Len() > 0 {
			r.pending = tok
			return text.String(), nil
		}
		return tok, nil
	}
}

func verifyXMP(data, out []byte, was xmpPacket, replaced map[string]bool, values map[string][]string) error {
	is, err := readXMPPacket(out)
	if err != nil {
		return errChanged("the layout of the xmp packet")
	}
	if !sameXML(data, out, func(_ int, path []string, t xml.StartElement) (xml.StartElement, bool) {
		if len(path) > 0 && path[len(path)-1] == "Description" {
			return t, len(path) > 1 && path[len(path)-2] != "RDF" || !replaced[xmpKey(t.Name)]
		}
		if t.Name.Local == "Description" && len(path) > 0 && path[len(path)-1] == "RDF" {
			t.Attr = slices.DeleteFunc(slices.Clone(t.Attr), func(a xml.Attr) bool { return replaced[xmpKey(a.Name)] })
		}
		return t, true
	}) {
		return errChanged("other xmp properties")
	}
	of := func(packet xmpPacket, key string) []xmpProp {
		return slices.DeleteFunc(slices.Clone(packet.props), func(p xmpProp) bool { return p.key != key })
	}
	for _, prop := range was.props {
		if replaced[prop.key] && prop.complex {
			return errChanged("a structured xmp property")
		}
	}
	for _, key := range []string{"dc:title", "dc:description"} {
		if replaced[key] && !slices.Equal(otherLanguages(of(was, key)), otherLanguages(of(is, key))) {
			return errChanged("text in other languages")
		}
	}
	if replaced[xmpLocationKey] {
		fields := func(packet xmpPacket) map[string]string {
			out := map[string]string{}
			for _, prop := range of(packet, xmpLocationKey) {
				for field, text := range prop.location {
					if _, updated := values[xmpLocationPrefix+field]; !updated && strings.TrimSpace(text) != "" {
						out[field] = strings.TrimSpace(text)
					}
				}
			}
			return out
		}
		if !reflect.DeepEqual(fields(was), fields(is)) {
			return errChanged("other location fields")
		}
	}
	return nil
}
