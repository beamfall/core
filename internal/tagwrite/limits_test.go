package tagwrite

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// nestedMP4 returns depth boxes, one in the other.
func nestedMP4(typ string, depth int) []byte {
	out := make([]byte, 0, 8*depth)
	for left := depth; left > 0; left-- {
		out = append(append(out, be32(8*left)...), typ...)
	}
	return out
}

// TestDeepNestingIsRefused: a stack overflow cannot be recovered, so it would
// end the server.
func TestDeepNestingIsRefused(t *testing.T) {
	deep := nestedMP4("trak", 6<<20)
	file := slices.Concat(buildMP4Box("moov", slices.Concat(fullBox("mvhd"), deep)), buildMP4Box("mdat", []byte("media")))
	updates := map[string][]string{"\xa9nam": {"New"}}
	if _, _, err := writeContent("a.mp4", file, updates); !errors.Is(err, ErrMutationRefused) {
		t.Errorf("MP4: %v", err)
	}
	var master []byte
	for range 2000 {
		master = ebml(0xE0, master)
	}
	head := func(track []byte) []byte {
		return slices.Concat(ebml(mkvEBML), ebml(mkvSegment, ebml(mkvTracks, ebml(mkvTrackEntry, track))))
	}
	if _, err := readMKVTree(bytes.NewReader(head(master)), int64(len(head(master))), nil); !errors.Is(err, ErrMutationRefused) {
		t.Errorf("Matroska: %v", err)
	}
	for name, open := range map[string]string{"a.xmp": "<rdf:Description>", "a.nfo": "<movie>", "a.opf": "<package>", "a.json": `{"title":`} {
		_, _, _ = writeContent(name, []byte(strings.Repeat(open, 1<<18)), map[string][]string{"title": {"New"}, "dc:title": {"New"}})
	}
}

// TestLargeTablesAreCheckedFast: the number of boxes, offsets, frames and
// comments of a file must not multiply.
func TestLargeTablesAreCheckedFast(t *testing.T) {
	const boxes, offsets = 200_000, 200_000
	table := slices.Concat(be32(offsets))
	first := 24 + 8 + 108 + 8*4 + 16 + 4*offsets
	for i := range offsets {
		table = append(table, be32(first+8*(i%boxes))...)
	}
	mp4 := append(mp4File(nil, fullBox("stco", table)), bytes.Repeat(buildMP4Box("free", nil), boxes)...)
	frames := bytes.Repeat(id3Plain("TXXX", []byte("\x00mood\x00calm")), 40_000)
	comments := slices.Concat(le32(0), le32(50_000), bytes.Repeat(append(le32(6), "MOOD=x"...), 50_000))
	flac := slices.Concat([]byte("fLaC\x84"), be32(len(comments))[1:], comments)
	items := bytes.Repeat(encodeMP4IlstItem("----:com.apple.iTunes:mood", []string{"calm"}), 40_000)
	for _, tc := range []losslessCase{
		{name: "MP4 offsets", file: "a.mp4", data: mp4, updates: map[string][]string{"\xa9nam": {"New"}}},
		{name: "MP4 items", file: "a.mp4", data: mp4File(buildMP4Box("udta", fullBox("meta", defaultMP4Hdlr(), buildMP4Box("ilst", items)))), updates: map[string][]string{"----:com.apple.iTunes:mood": {"New"}}},
		{name: "ID3 frames", file: "a.mp3", data: append(id3Raw(3, 0, frames), testMP3()...), updates: map[string][]string{"TXXX:mood": {"New"}}},
		{name: "FLAC comments", file: "a.flac", data: flac, updates: map[string][]string{"MOOD": {"New"}}},
	} {
		start := time.Now()
		_, undone, err := writeContent(tc.file, tc.data, tc.updates)
		if err != nil || !bytes.Equal(undone, tc.data) {
			t.Errorf("%s: %v, exact undo %t", tc.name, err, bytes.Equal(undone, tc.data))
		}
		if took := time.Since(start); took > 12*time.Second {
			t.Errorf("%s: %d bytes took %v", tc.name, len(tc.data), took)
		}
	}
}

// TestTagReadMemory: tags full of tiny parts must not take many times the size
// of the file.
func TestTagReadMemory(t *testing.T) {
	const size = 24 << 20
	fill := func(part []byte) []byte { return bytes.Repeat(part, size/len(part)) }
	var blocks []byte
	for range 6 {
		comments := slices.Concat(le32(0), le32(50_000), bytes.Repeat(append(le32(60), strings.Repeat("A=", 30)...), 50_000))
		blocks = append(append(append(blocks, 4), be32(len(comments))[1:]...), comments...)
	}
	for name, data := range map[string][]byte{
		"a.mp3":  id3Raw(3, 0, fill(id3Plain("TIT2", nil))),
		"b.mp3":  id3Raw(3, 0, id3Plain("TIT2", append([]byte{3}, fill([]byte("a\x00"))...))),
		"a.wav":  wav("RIFF", -1, fill(iffChunkBytes("junk", le32(0), nil))),
		"a.flac": append(append([]byte("fLaC"), blocks...), 0x80, 0, 0, 0),
		"b.flac": append(append([]byte("fLaC"), fill([]byte{4, 0, 0, 0})...), 0x80, 0, 0, 0),
		"a.mp4":  mp4File(buildMP4Box("udta", fullBox("meta", defaultMP4Hdlr(), buildMP4Box("ilst", fill(buildMP4Box("\xa9nam", nil)))))),
		"b.mp4":  append(mp4File(nil), fill(buildMP4Box("free", nil))...),
		"a.nfo":  []byte("<movie>" + string(fill([]byte("<a/>"))) + "</movie>"),
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		_, _, err = ReadTags(root, name)
		runtime.ReadMemStats(&after)
		_ = root.Close()
		if took := after.TotalAlloc - before.TotalAlloc; took > 10*uint64(len(data)) {
			t.Errorf("%s: %d bytes took %d of memory in all, %v", name, len(data), took, err)
		}
	}
}

// TestDamagedFilesAreRefusedAlone: a refusal leaves one file out, while another
// error undoes the whole batch.
func TestDamagedFilesAreRefusedAlone(t *testing.T) {
	jpg, _, webp := testImages()
	for name, data := range map[string][]byte{
		"a.mp3":  id3Raw(9, 0),
		"a.wav":  []byte("RIFF"),
		"a.flac": []byte("fLaC\x84\xff\xff\xff"),
		"a.mov":  mp4File(buildMP4Box("udta", make([]byte, 5))),
		"a.jpg":  jpg[:40],
		"a.webp": webp[:20],
		"a.nfo":  []byte("<movie><title>"),
		"a.json": []byte("{"),
		"a.mkv":  []byte("not Matroska"),
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		_, err = WriteTags(t.Context(), TagWriteRequest{Root: root, RelPath: name, Tags: map[string][]string{"title": {"New"}, "dc:title": {"New"}, "TIT2": {"New"}, "\xa9nam": {"New"}}})
		_ = root.Close()
		if !errors.Is(err, ErrMutationRefused) {
			t.Errorf("%s: %v", name, err)
		}
		if now, err := os.ReadFile(filepath.Join(dir, name)); err != nil || !bytes.Equal(now, data) { // #nosec G304 -- test directory
			t.Errorf("%s changed: %v", name, err)
		}
	}
}
