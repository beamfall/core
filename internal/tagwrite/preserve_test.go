package tagwrite

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func serializeID3Tag(ver byte, frames []id3Frame) ([]byte, error) {
	return id3Tag{ver: ver, frames: frames}.serialize()
}

func TestWriteID3KeepsTagVersionAndUntouchedFrames(t *testing.T) {
	comment := id3Frame{id: "COMM", data: append([]byte{0, 'e', 'n', 'g'}, "iTunSMPB\x00 00000000"...)}
	tag, err := serializeID3Tag(3, []id3Frame{comment})
	if err != nil {
		t.Fatal(err)
	}
	out, err := WriteID3(append(tag, 0xFF, 0xFB, 0x90, 0x00), ".mp3", map[string][]string{"TIT2": {"New"}}, nil, WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	written, err := extractID3TagBytes(out, ".mp3")
	if err != nil {
		t.Fatal(err)
	}
	ver, frames, err := parseID3Tag(written)
	if err != nil {
		t.Fatal(err)
	}
	if ver != 3 {
		t.Fatalf("version = %d, want 3", ver)
	}
	for _, fr := range frames {
		if fr.id == "COMM" && string(fr.data) == string(comment.data) {
			return
		}
	}
	t.Fatal("untouched comment frame was rewritten")
}

func TestXMPPreservedElementsKeepPrefixes(t *testing.T) {
	existing := []byte(`<x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">` +
		`<rdf:Description rdf:about="" xmlns:crs="http://ns.adobe.com/camera-raw-settings/1.0/">` +
		`<crs:ToneCurve><rdf:Seq><rdf:li xml:lang="en">0, 0</rdf:li></rdf:Seq></crs:ToneCurve>` +
		`<crs:Look xmlns:foo="urn:foo"><foo:bar>1</foo:bar></crs:Look></rdf:Description></rdf:RDF></x:xmpmeta>`)
	out, err := BuildXMPPacket(existing, map[string][]string{"dc:title": {"New"}}, WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	head, tail, _ := bytes.Cut(existing, []byte("</rdf:Description>"))
	if !bytes.HasPrefix(out, head) || !bytes.HasSuffix(out, append([]byte("</rdf:Description>"), tail...)) {
		t.Errorf("untouched content changed: %s", out)
	}
}

func TestWriteMP4ReplacesFreeformAtomsIgnoringCase(t *testing.T) {
	items, err := parseMP4Boxes(encodeMP4IlstItem("----:com.apple.iTunes:asin", []string{"B0"}))
	if err != nil {
		t.Fatal(err)
	}
	edit := newMP4TagEdit(map[string][]string{"----:com.apple.iTunes:ASIN": nil}, nil, WriteOptions{AllowClear: true})
	if !edit.replaces(items[0]) {
		t.Fatal("a differently cased atom would be kept beside the new one")
	}
}

// Unsynchronisation puts a zero after 0xFF bytes. An unsynchronised tag must
// read right, and an edit of one field must keep the others and the picture.
func TestWriteID3UndoesUnsynchronisation(t *testing.T) {
	jpeg := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0xFF, 0x00, 0xFF, 0x00, 0x00, 0xFF, 0xD9}
	title := append([]byte{1}, encodeUTF16LEWithBOM("ÿ Été")...)
	apic := encodeAPICFrame(3, &CoverArt{MIMEType: "image/jpeg", PictureType: 3, Data: jpeg})
	tests := map[string][]byte{}

	plain, err := serializeID3Tag(3, []id3Frame{{id: "TIT2", data: title}, apic})
	if err != nil {
		t.Fatal(err)
	}
	body := unsyncID3(plain[10:])
	size := encodeSynchsafe(uint32(len(body))) //nolint:gosec // G115: small test fixture.
	tests["v2.3"] = slices.Concat([]byte{'I', 'D', '3', 3, 0, 0x80}, size[:], body)

	for name, header := range map[string]byte{"v2.4 all frames": 0x80, "v2.4 frame flags": 0} {
		var frames []id3Frame
		for _, fr := range []id3Frame{{id: "TIT2", data: title}, apic} {
			length := encodeSynchsafe(uint32(len(fr.data))) //nolint:gosec // G115: small test fixture.
			frames = append(frames, id3Frame{id: fr.id, flags: [2]byte{0, 0x03}, data: append(length[:], unsyncID3(fr.data)...)})
		}
		tag, err := serializeID3Tag(4, frames)
		if err != nil {
			t.Fatal(err)
		}
		tag[5] = header
		tests[name] = tag
	}
	for name, tag := range tests {
		t.Run(name, func(t *testing.T) {
			if !bytes.Contains(tag, []byte{0xFF, 0x00, 0xFE}) {
				t.Fatal("the fixture is not unsynchronised")
			}
			data := append(tag, 0xFF, 0xFB, 0x90, 0x00)
			check := func(data []byte) {
				t.Helper()
				tags, cover, _, err := ReadID3(data, ".mp3")
				if err != nil {
					t.Fatal(err)
				}
				if got := tags["TIT2"]; !slices.Equal(got, []string{"ÿ Été"}) {
					t.Errorf("title = %q", got)
				}
				if cover == nil || !bytes.Equal(cover.Data, jpeg) {
					t.Errorf("cover = %+v, want %x", cover, jpeg)
				}
			}
			check(data)
			out, err := WriteID3(data, ".mp3", map[string][]string{"TALB": {"New"}}, nil, WriteOptions{})
			if err != nil {
				t.Fatal(err)
			}
			check(out)
		})
	}
}

// unsyncID3 applies unsynchronisation as the ID3v2 standard describes it.
func unsyncID3(data []byte) []byte {
	var out []byte
	for i, b := range data {
		if i > 0 && data[i-1] == 0xFF && (b >= 0xE0 || b == 0) {
			out = append(out, 0)
		}
		out = append(out, b)
	}
	return out
}

// QuickTime writers store text as UTF-16; it must not read as raw bytes.
func TestReadMP4DecodesUTF16Text(t *testing.T) {
	utf16be := []byte{0x00, 0xC9, 0x00, 't', 0x00, 0xE9}
	freeform := slices.Concat(
		buildMP4Box("mean", append(make([]byte, 4), "com.apple.iTunes"...)),
		buildMP4Box("name", append(make([]byte, 4), "MOOD"...)),
		buildMP4DataBox(2, utf16be))
	title := buildMP4Box("\xa9nam", buildMP4DataBox(2, utf16be))
	ilst := slices.Concat(title,
		buildMP4Box("\xa9alb", buildMP4DataBox(2, append([]byte{0xFE, 0xFF}, utf16be...))),
		buildMP4Box("\xa9ART", buildMP4DataBox(5, []byte{0xFF, 0xFE, 0xC9, 0x00, 't', 0x00, 0xE9, 0x00})),
		buildMP4Box("----", freeform))
	data := buildMP4Box("moov", buildMP4Box("udta", buildMP4Box("meta", slices.Concat(make([]byte, 4), defaultMP4Hdlr(), buildMP4Box("ilst", ilst)))))
	tags, _, err := ReadMP4(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"\xa9nam", "\xa9alb", "\xa9ART", "----:com.apple.iTunes:MOOD"} {
		if got := tags[normalizeMP4Key(key)]; !slices.Equal(got, []string{"Été"}) {
			t.Errorf("%q = %q, want Été", key, got)
		}
	}
	// An edit of another field leaves the item's own bytes.
	out, err := WriteMP4(data, map[string][]string{"\xa9gen": {"Folk"}}, nil, WriteOptions{})
	if err != nil || !bytes.Contains(out, title) {
		t.Errorf("the UTF-16 title was rewritten: %v", err)
	}
}

func TestWriteMP4ShiftsFragmentOffsets(t *testing.T) {
	ftyp := buildMP4Box("ftyp", []byte("isom\x00\x00\x02\x00"))
	moov := buildMP4Box("moov", buildMP4Box("mvhd", make([]byte, 100)))
	moofAt := uint64(len(ftyp) + len(moov))
	tfhd := slices.Concat([]byte{0, 0, 0, 1, 0, 0, 0, 1}, binary.BigEndian.AppendUint64(nil, moofAt))
	moof := buildMP4Box("moof", slices.Concat(buildMP4Box("mfhd", make([]byte, 8)), buildMP4Box("traf", buildMP4Box("tfhd", tfhd))))
	entry32 := binary.BigEndian.AppendUint32(make([]byte, 4), uint32(moofAt)) //nolint:gosec // G115: small test fixture.
	entry64 := binary.BigEndian.AppendUint64(make([]byte, 8), moofAt)
	mfra := buildMP4Box("mfra", slices.Concat(
		buildMP4Box("tfra", slices.Concat([]byte{0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 2}, entry32, []byte{1, 1, 1}, entry32, []byte{1, 1, 1})),
		buildMP4Box("tfra", slices.Concat([]byte{1, 0, 0, 0, 0, 0, 0, 2, 0, 0, 0, 0x3F, 0, 0, 0, 1}, entry64, make([]byte, 12)))))
	data := slices.Concat(ftyp, moov, moof, buildMP4Box("mdat", []byte("media")), mfra)

	out, err := WriteMP4(data, map[string][]string{"\xa9nam": {"A new title"}}, nil, WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	at := bytes.Index(out, []byte("moof")) - 4
	if at == int(moofAt) { //nolint:gosec // G115: small test fixture.
		t.Fatal("the moov atom kept its size")
	}
	tail := out[at:]
	field := func(name string, skip, width int) uint64 {
		t.Helper()
		i := bytes.Index(tail, []byte(name))
		value := uint64(0)
		for _, b := range tail[i+4+skip : i+4+skip+width] {
			value = value<<8 | uint64(b)
		}
		return value
	}
	got := []uint64{field("tfhd", 8, 8), field("tfra", 20, 4), field("tfra", 31, 4)}
	tail = tail[bytes.Index(tail, []byte("tfra"))+4:]
	got = append(got, field("tfra", 24, 8))
	want := uint64(at) //nolint:gosec // G115: an index.
	if !slices.Equal(got, []uint64{want, want, want, want}) {
		t.Errorf("offsets = %v, want all %d", got, want)
	}
	indexed := slices.Concat(ftyp, buildMP4Box("sidx", make([]byte, 32)), moov, moof)
	if _, err := WriteMP4(indexed, map[string][]string{"\xa9nam": {"A new title"}}, nil, WriteOptions{}); !errors.Is(err, ErrMutationRefused) {
		t.Errorf("index before moov = %v, want a refusal", err)
	}
}

// An undo looks each written field up in the prior tags, so they must carry
// the name the caller wrote, not FFmpeg's.
func TestWriteMKVTagsReportsRequestedNames(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := os.WriteFile(filepath.Join(dir, "a.mkv"), []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}
	var written map[string]string
	res, err := WriteMKVTags(context.Background(), root, "a.mkv", map[string][]string{"PART_NUMBER": {"4"}}, WriteOptions{}, &MKVAdapter{
		ExecRemux: func(_ context.Context, _, dst string, metadata map[string]string) error {
			written = metadata
			return os.WriteFile(dst, []byte("remuxed"), 0o600)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if written["track"] != "4" || len(res.Diffs) != 1 || res.Diffs[0].Key != "part_number" {
		t.Errorf("metadata = %v, diffs = %+v", written, res.Diffs)
	}
}
