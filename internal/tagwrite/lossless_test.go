package tagwrite

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// losslessCase is a file that a careless write would damage.
type losslessCase struct {
	name    string
	file    string
	data    []byte
	updates map[string][]string
	refused bool
	// kept are pieces that the written file must hold.
	kept [][]byte
	// undone is what an undo gives where that is not data.
	undone []byte
}

func sync32(n int) []byte {
	return []byte{byte(n >> 21 & 127), byte(n >> 14 & 127), byte(n >> 7 & 127), byte(n & 127)} //nolint:gosec // G115: masked.
}

func be32(n int) []byte { return binary.BigEndian.AppendUint32(nil, uint32(n)) }    //nolint:gosec // G115: small test fixture.
func le32(n int) []byte { return binary.LittleEndian.AppendUint32(nil, uint32(n)) } //nolint:gosec // G115: small test fixture.

func id3Raw(ver, flags byte, body ...[]byte) []byte {
	joined := slices.Concat(body...)
	return slices.Concat([]byte{'I', 'D', '3', ver, 0, flags}, sync32(len(joined)), joined)
}

func id3Plain(id string, data []byte) []byte {
	return slices.Concat([]byte(id), be32(len(data)), []byte{0, 0}, data)
}

func iffChunkBytes(id string, size []byte, data []byte) []byte {
	out := slices.Concat([]byte(id), size, data)
	if len(data)%2 == 1 {
		out = append(out, 0)
	}
	return out
}

func wav(id string, size int, chunks ...[]byte) []byte {
	body := slices.Concat(chunks...)
	if size < 0 {
		size = len(body) + 4
	}
	return slices.Concat([]byte(id), le32(size), []byte("WAVE"), body)
}

func fullBox(typ string, body ...[]byte) []byte {
	return buildMP4Box(typ, slices.Concat(append([][]byte{make([]byte, 4)}, body...)...))
}

func mp4File(udta []byte, stbl ...[]byte) []byte {
	return slices.Concat(buildMP4Box("ftyp", []byte("isom\x00\x00\x02\x00")),
		buildMP4Box("moov", slices.Concat(buildMP4Box("mvhd", make([]byte, 100)),
			buildMP4Box("trak", buildMP4Box("mdia", buildMP4Box("minf", buildMP4Box("stbl", slices.Concat(stbl...))))), udta)),
		buildMP4Box("mdat", []byte("media")))
}

// testImages returns a small picture in each format that holds XMP.
func testImages() (jpg, pngFile, webp []byte) {
	picture := image.NewGray(image.Rect(0, 0, 4, 4))
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, picture, nil)
	jpg = bytes.Clone(buf.Bytes())
	buf.Reset()
	_ = png.Encode(&buf, picture)
	// The header of a 4 by 4 key frame is all that a writer reads of the picture.
	return jpg, buf.Bytes(), webpFile(iffChunkBytes("VP8 ", le32(12), []byte("\x10\x00\x00\x9d\x01\x2a\x04\x00\x04\x00\x00\x00")))
}

func webpFile(chunks ...[]byte) []byte {
	body := append([]byte("WEBP"), slices.Concat(chunks...)...)
	return slices.Concat([]byte("RIFF"), le32(len(body)), body)
}

func pngChunk(id string, data []byte) []byte {
	typed := append([]byte(id), data...)
	return slices.Concat(be32(len(data)), typed, binary.BigEndian.AppendUint32(nil, crc32.ChecksumIEEE(typed)))
}

// withXMP returns a JPEG, PNG and WebP file that hold the packets.
func withXMP(packets ...[]byte) (jpg, pngFile, webp []byte) {
	jpg, pngFile, webp = testImages()
	var segments, texts [][]byte
	chunks := [][]byte{iffChunkBytes("VP8X", le32(10), []byte{4, 0, 0, 0, 3, 0, 0, 3, 0, 0}), webp[12:]}
	for _, packet := range packets {
		body := append([]byte("http://ns.adobe.com/xap/1.0/\x00"), packet...)
		segments = append(segments, slices.Concat([]byte{0xFF, 0xE1}, binary.BigEndian.AppendUint16(nil, uint16(len(body)+2)), body)) //nolint:gosec // G115: small test fixture.
		texts = append(texts, pngChunk("iTXt", append([]byte("XML:com.adobe.xmp\x00\x00\x00\x00\x00"), packet...)))
		chunks = append(chunks, iffChunkBytes("XMP ", le32(len(packet)), packet))
	}
	return slices.Insert(jpg, 2, slices.Concat(segments...)...), slices.Insert(pngFile, 33, slices.Concat(texts...)...), webpFile(chunks...)
}

func losslessCases() []losslessCase {
	audio := bytes.Repeat([]byte{0xFF, 0xFB, 0x90, 0x00, 1, 2, 3}, 40)
	// Stored without unsynchronisation, though the tag's flag says otherwise.
	picture := slices.Concat([]byte("\x00image/jpeg\x00\x03\x00"), []byte{0xFF, 0xD8, 0xFF, 0xE0, 0, 16}, bytes.Repeat([]byte{0xFF, 0, 7, 0xFF, 0, 0xE1}, 40), []byte{0xFF, 0xD9})
	frame := func(id string, data []byte) []byte {
		return slices.Concat([]byte(id), sync32(len(data)), []byte{0, 0}, data)
	}
	long := []byte("\x03" + strings.Repeat("long ", 60))
	title := map[string][]string{"TIT2": {"New"}}
	pcm := iffChunkBytes("data", le32(9), []byte("the audio"))
	format := iffChunkBytes("fmt ", le32(16), make([]byte, 16))
	aiff := func(size int, chunks ...[]byte) []byte {
		body := slices.Concat(chunks...)
		if size < 0 {
			size = len(body) + 4
		}
		return slices.Concat([]byte("FORM"), be32(size), []byte("AIFF"), body)
	}
	ssnd := iffChunkBytes("SSND", be32(9), []byte("the audio"))
	atom := func(n int) []byte { return binary.BigEndian.AppendUint32(nil, uint32(n)) } //nolint:gosec // G115: small test fixture.
	mp4Title := map[string][]string{"\xa9nam": {"A new title"}}
	nfo := `<?xml version="1.0"?>
<movie>
  <title>Old</title>
  <actor><name>Ada</name><role>Queen</role><thumb>a.jpg</thumb></actor>
  <actor><name>Bo</name><role>King</role></actor>
</movie>
https://example.com/title/1
`
	alt := "<rdf:Alt>\n  <rdf:li xml:lang=\"x-default\">a</rdf:li>\n </rdf:Alt>"
	cases := []losslessCase{
		{name: "ID3 lying unsync flag", file: "a.mp3", data: slices.Concat(id3Raw(4, 0x80, frame("APIC", picture), frame("TALB", []byte("\x03Album"))), audio), updates: title, kept: [][]byte{picture, audio}},
		{name: "ID3v2.3 lying unsync flag", file: "a.mp3", data: slices.Concat(id3Raw(3, 0x80, id3Plain("APIC", picture)), audio), updates: title, kept: [][]byte{picture, audio},
			undone: slices.Concat(id3Raw(3, 0, id3Plain("APIC", picture)), audio)},
		{name: "ID3v2.4 plain sizes", file: "a.mp3", data: slices.Concat(id3Raw(4, 0, id3Plain("TALB", long), id3Plain("TPE1", []byte("\x03Artist")), make([]byte, 20)), audio), updates: title, kept: [][]byte{long, []byte("\x03Artist"), audio},
			undone: slices.Concat(id3Raw(4, 0, frame("TALB", long), frame("TPE1", []byte("\x03Artist")), make([]byte, 20)), audio)},
		{name: "ID3 junk before the padding", file: "a.mp3", data: slices.Concat(id3Raw(4, 0, frame("TALB", []byte("\x03Album")), []byte("tag?\x00\x00\x00\x05\x00\x00other"), make([]byte, 20)), audio), updates: title, refused: true},
		{name: "ID3 frame past the end", file: "a.mp3", data: slices.Concat(id3Raw(3, 0, id3Plain("TALB", []byte("\x00Album")), []byte("TPE1\x00\x00\xFF\x00\x00\x00Artist")), audio), updates: title, refused: true},
		{name: "ID3 padding", file: "a.mp3", data: slices.Concat(id3Raw(3, 0, id3Plain("TIT2", []byte("\x00Old")), make([]byte, 64)), audio), updates: title, kept: [][]byte{audio}},
		{name: "WAV", file: "a.wav", data: wav("RIFF", -1, format, pcm, iffChunkBytes("LIST", le32(4), []byte("INFO"))), updates: title, kept: [][]byte{format, pcm}},
		{name: "WAV size never set", file: "a.wav", data: wav("RIFF", 0, format, pcm), updates: title, refused: true},
		{name: "WAV data size never set", file: "a.wav", data: wav("RIFF", 0, format, iffChunkBytes("data", le32(0), []byte("the audio!"))), updates: title, refused: true},
		{name: "WAV size unknown", file: "a.wav", data: wav("RIFF", 0xFFFFFFFF, format, iffChunkBytes("data", le32(0xFFFFFFFF), []byte("the audio!"))), updates: title, refused: true},
		{name: "WAV RF64", file: "a.wav", data: wav("RF64", 0xFFFFFFFF, iffChunkBytes("ds64", le32(28), make([]byte, 28)), format, iffChunkBytes("data", le32(0xFFFFFFFF), []byte("the audio!"))), updates: title, refused: true},
		{name: "W64", file: "a.wav", data: slices.Concat([]byte("riff\x2e\x91\xcf\x11\xa5\xd6\x28\xdb\x04\xc1\x00\x00"), make([]byte, 64)), updates: title, refused: true},
		{name: "WAV bytes after the end", file: "a.wav", data: append(wav("RIFF", -1, format, pcm), "trailing notes"...), updates: title, kept: [][]byte{format, pcm, []byte("trailing notes")}},
		{name: "AIFF", file: "a.aiff", data: aiff(-1, ssnd), updates: title, kept: [][]byte{ssnd}},
		{name: "AIFF size never set", file: "a.aiff", data: aiff(0, ssnd), updates: title, refused: true},
		{name: "AIFF bytes after the end", file: "a.aiff", data: append(aiff(-1, ssnd), "trailing notes"...), updates: title, kept: [][]byte{ssnd, []byte("trailing notes")}},
		{name: "FLAC bytes kept", file: "a.flac", data: []byte("fLaC\x00\x00\x00\x04info\x84\x00\x00\x19\x03\x00\x00\x00Ven\x01\x00\x00\x00\x06\x00\x00\x00NOKEY!\xFF\xF8frames"), updates: map[string][]string{"TITLE": {"New"}}, refused: true},
		{name: "FLAC comment without a key", file: "a.flac", data: []byte("fLaC\x00\x00\x00\x04info\x84\x00\x00\x15\x03\x00\x00\x00Ven\x01\x00\x00\x00\x06\x00\x00\x00NOKEY!\xFF\xF8frames"), updates: map[string][]string{"TITLE": {"New"}}, kept: [][]byte{[]byte("NOKEY!"), []byte("Ven"), []byte("\xFF\xF8frames")}},
		{name: "MP4 auxiliary offsets", file: "a.mp4", data: mp4File(nil, fullBox("stco", be32(1), atom(292)), fullBox("saio", be32(1), atom(294))), updates: mp4Title},
		{name: "MP4 with tags", file: "a.mp4", data: mp4File(buildMP4Box("udta", slices.Concat(buildMP4Box("name", []byte("kept")), fullBox("meta", defaultMP4Hdlr(),
			buildMP4Box("ilst", slices.Concat(buildMP4Box("\xa9nam", buildMP4Box("data", []byte("\x00\x00\x00\x01\x00\x00\x00\x00Old"))), buildMP4Box("\xa9ART", buildMP4Box("data", []byte("\x00\x00\x00\x01\x00\x00\x00\x00Ada"))), buildMP4Box("what", []byte("ever")))),
			buildMP4Box("free", make([]byte, 30))))), fullBox("stco", be32(0))), updates: mp4Title, kept: [][]byte{[]byte("Ada"), []byte("whatever"), []byte("kept")}},
		{name: "MP4 offsets of items", file: "a.mp4", data: mp4File(nil, fullBox("iloc", make([]byte, 20))), updates: mp4Title, refused: true},
		{name: "MOV user data with an end mark", file: "a.mov", data: mp4File(buildMP4Box("udta", slices.Concat(buildMP4Box("\xa9swr", []byte("\x00\x04\x00\x00maker")), make([]byte, 4))), fullBox("stco", be32(1), be32(16))), updates: mp4Title, kept: [][]byte{[]byte("maker")}},
		{name: "MOV tags with an end mark", file: "a.mov", data: mp4File(buildMP4Box("udta", slices.Concat(fullBox("meta", defaultMP4Hdlr(), buildMP4Box("ilst", encodeMP4IlstItem("\u00a9nam", []string{"Old"}))), make([]byte, 4))), fullBox("stco", be32(1), be32(16))), updates: mp4Title},
		{name: "FLAC seek table", file: "a.flac", data: slices.Concat([]byte("fLaC\x00\x00\x00\x04info\x03\x00\x00\x12seek table 18 byte\x04\x00\x00\x15\x03\x00\x00\x00Ven\x01\x00\x00\x00\x06\x00\x00\x00A=B=C!\x05\x00\x00\x03cue\x81\x00\x00\x02\x00\x00"), []byte("\xff\xf8frames")), updates: map[string][]string{"TITLE": {"New"}}, kept: [][]byte{[]byte("seek table 18 byte"), []byte("\x05\x00\x00\x03cue"), []byte("frames")}},
		{name: "NFO without XML", file: "a.nfo", data: []byte("https://example.com/title/1\n"), updates: map[string][]string{"title": {"New"}}, refused: true},
		{name: "NFO", file: "a.nfo", data: []byte(nfo), updates: map[string][]string{"title": {"New"}, "actor/name": {"Bo", "Cy"}}, kept: [][]byte{[]byte("<role>King</role>"), []byte("</movie>\nhttps://example.com/title/1\n"), []byte("Cy")}},
		{name: "NFO actors with one name", file: "a.nfo", data: []byte(strings.Replace(nfo, "Bo", "Ada", 1)), updates: map[string][]string{"actor/name": {"Ada"}}, refused: true},
		{name: "LRC mixed line ends", file: "a.lrc", data: []byte("\ufeff[ti:Old]\r\n[00:01.00]One\n[00:02.00]Two  \r\n[00:03.00]Three"), updates: map[string][]string{"ti": {"New"}}, kept: [][]byte{[]byte("\ufeff[ti:New]\r\n[00:01.00]One\n[00:02.00]Two  \r\n[00:03.00]Three")}},
		{name: "JSON repeated field", file: "a.json", data: []byte(`{"title":"Old","n":1.50,"n":12345678901234567890}`), updates: map[string][]string{"title": {"New"}}, kept: [][]byte{[]byte(`"n":1.50,"n":12345678901234567890}`)}},
		{name: "JSON repeated title", file: "a.json", data: []byte(`{"title":"Old","title":"Other"}`), updates: map[string][]string{"title": {"New"}}, refused: true},
		{name: "XMP indented title", file: "a.xmp", data: xmpFixture("", "<dc:title>\n "+alt+"\n</dc:title>"), updates: map[string][]string{"dc:title": {"New"}}},
		{name: "XMP indented keywords", file: "a.xmp", data: xmpFixture("", "<dc:subject>\n <rdf:Bag>\n  <rdf:li>a</rdf:li>\n  <rdf:li>b</rdf:li>\n </rdf:Bag>\n</dc:subject>"), updates: map[string][]string{"dc:title": {"New"}}, kept: [][]byte{[]byte("<rdf:li>b</rdf:li>")}},
		{name: "XMP indented unknown property", file: "a.xmp", data: xmpFixture("", "<my:one xmlns:my=\"urn:my\">\n <my:two>\n  <my:three>a</my:three>\n </my:two>\n</my:one>"), updates: map[string][]string{"dc:title": {"New"}}, kept: [][]byte{[]byte("<my:three>a</my:three>")}},
		{name: "XMP undefined text", file: "a.xmp", data: []byte("notes, not a packet"), updates: map[string][]string{"dc:title": {"New"}}, refused: true},
	}
	dcTitle := map[string][]string{"dc:title": {"New"}}
	add := func(name string, updates map[string][]string, refused bool, jpg, pngFile, webp []byte, kept ...[]byte) {
		for file, data := range map[string][]byte{"a.jpg": jpg, "a.png": pngFile, "a.webp": webp} {
			cases = append(cases, losslessCase{name: file + " " + name, file: file, data: data, updates: updates, refused: refused, kept: kept})
		}
	}
	jpg, pngFile, webp := testImages()
	add("without XMP", dcTitle, false, jpg, pngFile, webp)
	jpg, pngFile, webp = withXMP(xmpFixture("", "<dc:title><rdf:Alt><rdf:li xml:lang=\"x-default\">a</rdf:li></rdf:Alt></dc:title><dc:rights>mine</dc:rights>"))
	add("with XMP", dcTitle, false, jpg, pngFile, webp, []byte("<dc:rights>mine</dc:rights>"))
	end := []byte("more after the end")
	add("bytes after the end", dcTitle, false, append(slices.Clone(jpg), end...), append(slices.Clone(pngFile), end...), append(slices.Clone(webp), end...), end)
	jpg, pngFile, webp = withXMP(xmpFixture("", ""), xmpFixture("", "<dc:rights>mine</dc:rights>"))
	add("two packets", dcTitle, true, jpg, pngFile, webp)
	jpg, pngFile, webp = withXMP(xmpFixture("", `<dc:title><rdf:Alt><rdf:li xml:lang="x-default"></rdf:li><rdf:li xml:lang="fr">Bonjour</rdf:li></rdf:Alt></dc:title>`))
	add("no default title", dcTitle, false, jpg, pngFile, webp, []byte("Bonjour"))
	return cases
}

// writeContent returns the content that a write gives and what an undo of it
// gives, as WriteTags and the store do them.
func writeContent(file string, data []byte, updates map[string][]string) (out, undone []byte, err error) {
	format := strings.TrimPrefix(filepath.Ext(file), ".")
	req := TagWriteRequest{Tags: updates, Options: WriteOptions{AllowClear: true}}
	out, prior, newTags, err := updateContent(bytes.Clone(data), format, file, req)
	if err != nil {
		return nil, nil, err
	}
	for key, vals := range decodeLegacyTags(prior.Tags) {
		if _, updated := lookupTag(updates, key); !updated && !slices.Equal(vals, newTags[key]) && !related(updates, key) {
			return nil, nil, fmt.Errorf("%s was %q and is %q", key, vals, newTags[key])
		}
	}
	if prior.RawSidecar != nil || isCreatableSidecarFormat(format) {
		return out, prior.RawSidecar, nil
	}
	restore := map[string][]string{}
	for key := range updates {
		restore[key], _ = lookupTag(prior.Tags, key)
	}
	undone, _, _, err = updateContent(bytes.Clone(out), format, file, TagWriteRequest{Tags: restore, Options: WriteOptions{AllowClear: true, Restore: prior.Raw}})
	if err != nil {
		return nil, nil, fmt.Errorf("undo: %v", err) //nolint:errorlint // A refused undo is not a refused write.
	}
	return out, undone, nil
}

func lookupTag(tags map[string][]string, key string) ([]string, bool) {
	utf8Key := func(key string) string { return strings.Replace(key, "\xa9", "\u00a9", 1) } // MP4 names
	if !utf8.ValidString(key) {
		key = utf8Key(key)
	}
	for name, vals := range tags {
		if !utf8.ValidString(name) {
			name = utf8Key(name)
		}
		if strings.EqualFold(name, key) {
			return vals, true
		}
	}
	return nil, false
}

// related reports whether an update of one field also sets the field key.
func related(updates map[string][]string, key string) bool {
	return key == "actor/name" && updates[key] != nil
}

func TestWritesLoseNothing(t *testing.T) {
	for _, tc := range losslessCases() {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			if err := os.WriteFile(filepath.Join(dir, tc.file), tc.data, 0o600); err != nil {
				t.Fatal(err)
			}
			_, err = WriteTags(t.Context(), TagWriteRequest{Root: root, RelPath: tc.file, Tags: tc.updates, Options: WriteOptions{AllowClear: true}})
			got, readErr := root.ReadFile(tc.file)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if tc.refused {
				if err == nil || !bytes.Equal(got, tc.data) {
					t.Errorf("err = %v and the file is %q; want a refusal and no change", err, got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Equal(got, tc.data) {
				t.Error("the write changed nothing")
			}
			for _, piece := range tc.kept {
				if !bytes.Contains(got, piece) {
					t.Errorf("%.80q is gone from %.900q", piece, got)
				}
			}
			out, undone, err := writeContent(tc.file, tc.data, tc.updates)
			if err != nil || !bytes.Equal(out, got) {
				t.Fatalf("written again: %v", err)
			}
			want := tc.data
			if tc.undone != nil {
				want = tc.undone
			}
			if !bytes.Equal(undone, want) {
				t.Errorf("undone = %.900q\nwant %.900q", undone, want)
			}
		})
	}
}

// TestMP4AuxiliaryOffsetsMoveWithTheMedia: saio in a sample table, and track runs
// whose base is an explicit 0, name absolute places too.
func TestMP4AuxiliaryOffsetsMoveWithTheMedia(t *testing.T) {
	tables := func(at int) [][]byte {
		return [][]byte{fullBox("stco", be32(1), be32(at)), fullBox("saio", be32(1), be32(at+2))}
	}
	media := bytes.Index(mp4File(nil, tables(0)...), []byte("media"))
	out, err := WriteMP4(mp4File(nil, tables(media)...), map[string][]string{"\xa9nam": {"A title"}}, nil, WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	now := bytes.Index(out, []byte("media"))
	if now == media {
		t.Fatal("the media did not move")
	}
	for _, box := range tables(now) {
		if !bytes.Contains(out, box) {
			t.Errorf("no %q box for offset %d", box[4:8], now)
		}
	}

	fragment := func(moov []byte, at int) []byte {
		tfhd := buildMP4Box("tfhd", slices.Concat([]byte{0, 0, 0, 1, 0, 0, 0, 1}, make([]byte, 8)))
		trun := buildMP4Box("trun", slices.Concat([]byte{0, 0, 0, 1}, be32(1), be32(at)))
		return slices.Concat(moov, buildMP4Box("moof", slices.Concat(buildMP4Box("mfhd", make([]byte, 8)), buildMP4Box("traf", slices.Concat(tfhd, trun)))), buildMP4Box("mdat", []byte("fragment")))
	}
	head := mp4File(nil)
	at := bytes.Index(fragment(head, 0), []byte("fragment"))
	out, err = WriteMP4(fragment(head, at), map[string][]string{"\xa9nam": {"A title"}}, nil, WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	now = bytes.Index(out, []byte("fragment"))
	if want := buildMP4Box("trun", slices.Concat([]byte{0, 0, 0, 1}, be32(1), be32(now))); now == at || !bytes.Contains(out, want) {
		t.Errorf("the run of a fragment with base 0 does not point to its media at %d", now)
	}
}

// TestXMPPacketsReadInLinearTime: many descriptions with many properties.
func TestXMPPacketsReadInLinearTime(t *testing.T) {
	var data strings.Builder
	data.WriteString(`<x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">`)
	const count = 100000
	data.WriteString(strings.Repeat("<rdf:Description/>", count))
	data.WriteString(`<rdf:Description xmlns:dc="http://purl.org/dc/elements/1.1/">` + strings.Repeat("<dc:title>a</dc:title>", count) + `</rdf:Description></rdf:RDF></x:xmpmeta>`)
	start := time.Now()
	if _, err := BuildXMPPacket([]byte(data.String()), map[string][]string{"dc:subject": {"New"}}, WriteOptions{}); err != nil && !errors.Is(err, ErrMutationRefused) {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("%d bytes took %s", data.Len(), took)
	}
}

// TestMatroskaIndexCannotMultiplyTags: many index entries lead to Tags elements
// that overlap and share one long string.
func TestMatroskaIndexCannotMultiplyTags(t *testing.T) {
	const entries = 1500
	value := strings.Repeat("x", 1<<20)
	shared := ebml(mkvTag, ebmlTag("COMMENT", value))
	header := len(ebml(mkvTags))
	seek := func(target uint32, positions []int) []byte {
		var body [][]byte
		for _, at := range positions {
			body = append(body, ebml(mkvSeek, ebml(mkvSeekID, binary.BigEndian.AppendUint32(nil, target)), ebml(mkvSeekPosition, binary.BigEndian.AppendUint64(nil, uint64(at))))) //nolint:gosec // G115: small test fixture.
		}
		return ebml(mkvSeekHead, body...)
	}
	void := func(n int) []byte { return ebml(0xEC, make([]byte, n)) }
	build := func(target uint32, count int) []byte {
		index := len(seek(target, make([]int, count)))
		start := index + len(ebml(mkvCluster))
		// Each Tags element holds a Void that covers the later headers, and then
		// the one shared tag.
		unit := header + len(void(0))
		var body []byte
		var positions []int
		for i := range count {
			after := (count - i - 1) * unit
			tags := ebml(mkvTags, make([]byte, len(void(after))+len(shared)))[:header]
			positions = append(positions, start+len(body))
			body = slices.Concat(body, tags, void(after)[:len(void(0))])
		}
		return slices.Concat(ebml(mkvEBML), binary.BigEndian.AppendUint32(nil, mkvSegment), []byte{0xFF}, seek(target, positions), ebml(mkvCluster), body, shared)
	}
	for name, data := range map[string][]byte{"overlapping tags": build(mkvTags, entries), "entries for something else": build(mkvInfo, 3*maxMKVHeaders)} {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		_, err := readMKVTags(bytes.NewReader(data))
		runtime.ReadMemStats(&after)
		if used := after.TotalAlloc - before.TotalAlloc; !errors.Is(err, ErrMutationRefused) || used > 64<<20 {
			t.Errorf("%s: a file of %d bytes gave %v after %d bytes of memory", name, len(data), err, used)
		}
	}
	if tags, err := readMKVTags(bytes.NewReader(build(mkvTags, 3))); err != nil || len(tags["COMMENT"]) == 0 {
		t.Errorf("three entries = %d values, %v", len(tags["COMMENT"]), err)
	}
}

// TestVerifiersCatchLoss: the last check before a file is replaced sees a writer
// that dropped something.
func TestVerifiersCatchLoss(t *testing.T) {
	none := func() bool { return false }
	frames := []id3Frame{{id: "TIT2", data: []byte("\x03One")}, {id: "TALB", data: []byte("\x03Two")}}
	tag, err := serializeID3Tag(4, frames)
	if err != nil {
		t.Fatal(err)
	}
	mp3 := append(slices.Clone(tag), "\xff\xfbaudio"...)
	fewer, err := serializeID3Tag(4, frames[:1])
	if err != nil {
		t.Fatal(err)
	}
	flac := []byte("fLaC\x00\x00\x00\x04info\x84\x00\x00\x15\x03\x00\x00\x00Ven\x01\x00\x00\x00\x06\x00\x00\x00A=B=C!\xFF\xF8frames")
	mp4 := mp4File(nil, fullBox("stco", be32(0)))
	sound := wav("RIFF", -1, iffChunkBytes("data", le32(4), []byte("data")))
	id3 := func(data, out []byte, ext string) error {
		var want id3Tag
		if ext == ".mp3" {
			want = id3Tag{ver: 4, frames: frames}
		}
		return verifyID3(data, out, ext, want, want.frames, nil, func(byte, id3Frame) bool { return none() })
	}
	flacCheck := func(out []byte) error {
		return verifyFLAC(flac, out, nil, func(vorbisComment) bool { return none() }, func(flacBlock) bool { return none() })
	}
	nothing := func(mp4Box) bool { return none() }
	for name, check := range map[string][2]error{
		"mp3 frame":    {id3(mp3, append(slices.Clone(fewer), "\xff\xfbaudio"...), ".mp3"), id3(mp3, mp3, ".mp3")},
		"mp3 audio":    {id3(mp3, mp3[:len(mp3)-1], ".mp3"), nil},
		"wav chunk":    {id3(sound, wav("RIFF", -1), ".wav"), id3(sound, sound, ".wav")},
		"flac comment": {flacCheck(bytes.Replace(flac, []byte("A=B=C!"), []byte("A=B=C?"), 1)), flacCheck(flac)},
		"flac audio":   {flacCheck(flac[:len(flac)-1]), nil},
		"mp4 media":    {verifyMP4(mp4, bytes.Replace(mp4, []byte("media"), []byte("mediA"), 1), nil, nothing), verifyMP4(mp4, mp4, nil, nothing)},
		"mp4 box":      {verifyMP4(mp4, bytes.Replace(mp4, []byte("mvhd\x00"), []byte("mvhd\x01"), 1), nil, nothing), nil},
	} {
		if !errors.Is(check[0], ErrMutationRefused) || check[1] != nil {
			t.Errorf("%s: a loss gave %v and no change %v", name, check[0], check[1])
		}
	}
	keep := func(_ int, _ []string, t xml.StartElement) (xml.StartElement, bool) { return t, true }
	if sameXML([]byte("<a><b/>x</a>"), []byte("<a>x</a>"), keep) || !sameXML([]byte("<a>\n<b/></a>"), []byte("<a><b></b></a>"), keep) {
		t.Error("sameXML misses a lost element or sees one that is not there")
	}
	if missing := missingLine([]string{"a", "a", "b"}, []string{"b", "a"}); missing != "a" {
		t.Errorf("missingLine = %q", missing)
	}
}
