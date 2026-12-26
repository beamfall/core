package tagwrite

import (
	"bytes"
	"encoding/binary"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fuzzWrites checks a format with any content: a write never panics or grows a
// file without reason, and is refused or loses nothing. An undo gives the old
// bytes, or the same content where the old layout was not a valid one.
func fuzzWrites(f *testing.F, file string, same func(data, undone []byte) error, updates ...map[string][]string) {
	f.Helper()
	for _, tc := range losslessCases() {
		if filepath.Ext(tc.file) == filepath.Ext(file) {
			for i := range updates {
				f.Add(tc.data, uint8(i)) //nolint:gosec // G115: a small count.
			}
		}
	}
	f.Fuzz(func(t *testing.T, data []byte, pick uint8) {
		update := updates[int(pick)%len(updates)]
		out, undone, err := writeContent(file, data, update)
		if err != nil {
			if out != nil || strings.HasPrefix(err.Error(), "undo: ") || strings.Contains(err.Error(), " was [") {
				t.Fatalf("%v\n%q\n%q", err, data, out)
			}
			return
		}
		if len(out) > 2*len(data)+1<<20 {
			t.Fatalf("%d bytes grew to %d", len(data), len(out))
		}
		if !bytes.Equal(data, undone) {
			err := errChanged("the bytes")
			if same != nil {
				err = same(data, undone)
			}
			if err != nil {
				t.Fatalf("undo: %v\n%q\n%q\n%q", err, data, out, undone)
			}
		}
	})
}

func sameID3(ext string) func(data, undone []byte) error {
	return func(data, undone []byte) error {
		raw, err := extractID3TagBytes(data, ext)
		if err != nil {
			return err
		}
		var tag id3Tag
		if len(raw) > 0 {
			if tag, err = scanID3Tag(raw); err != nil {
				return err
			}
			// A write that removes the last frame removes the tag, and an undo
			// makes one without a revision and the experimental flag.
			at := bytes.Index(data, raw[:10])
			if head := bytes.Index(undone, []byte{'I', 'D', '3', raw[3], 0}); head >= 0 && at >= 0 {
				data = bytes.Clone(data)
				data[at+4], data[at+5] = 0, data[at+5]&^0x20|undone[head+5]&0x20
				if raw, err = extractID3TagBytes(data, ext); err != nil {
					return err
				}
				if tag, err = scanID3Tag(raw); err != nil {
					return err
				}
			}
		}
		return verifyID3(data, undone, ext, tag, tag.frames, nil, func(byte, id3Frame) bool { return false })
	}
}

var fuzzID3Updates = []map[string][]string{
	{"TIT2": {"New"}, "TXXX:mood": {"calm"}},
	{"TIT2": nil, "TALB": nil, "COMM": nil},
	{"TPE1": {"One", "Two"}, "TYER": {"1999"}},
}

func FuzzWriteMP3(f *testing.F)  { fuzzWrites(f, "a.mp3", sameID3(".mp3"), fuzzID3Updates...) }
func FuzzWriteWAV(f *testing.F)  { fuzzWrites(f, "a.wav", sameID3(".wav"), fuzzID3Updates...) }
func FuzzWriteAIFF(f *testing.F) { fuzzWrites(f, "a.aiff", sameID3(".aiff"), fuzzID3Updates...) }

func FuzzWriteFLAC(f *testing.F) {
	fuzzWrites(f, "a.flac", func(data, undone []byte) error {
		return verifyFLAC(data, undone, nil, func(vorbisComment) bool { return false }, func(flacBlock) bool { return false })
	}, map[string][]string{"TITLE": {"New"}}, map[string][]string{"A": nil, "TITLE": nil}, map[string][]string{"ARTIST": {"One", "Two"}})
}

func FuzzWriteMP4(f *testing.F) {
	deep := slices.Concat(buildMP4Box("moov", slices.Concat(fullBox("mvhd"), nestedMP4("trak", 200))), buildMP4Box("mdat", []byte("media")))
	table := slices.Concat(be32(2000), bytes.Repeat(be32(8200), 1000), bytes.Repeat(be32(8208), 1000))
	f.Add(deep, uint8(0))
	f.Add(append(mp4File(nil, fullBox("stco", table)), bytes.Repeat(buildMP4Box("free", nil), 100)...), uint8(0))
	fuzzWrites(f, "a.mp4", func(data, undone []byte) error {
		return verifyMP4(data, undone, nil, func(mp4Box) bool { return false })
	}, map[string][]string{"\xa9nam": {"A new title"}}, map[string][]string{"\xa9nam": nil}, map[string][]string{"trkn": {"3/9"}, "\xa9ART": {"One"}})
}

var fuzzXMPUpdates = []map[string][]string{
	{"dc:title": {"New"}, "dc:subject": {"a", "b"}},
	{"dc:title": nil, "dc:description": nil},
}

func FuzzWriteJPEG(f *testing.F) { fuzzWrites(f, "a.jpg", nil, fuzzXMPUpdates...) }
func FuzzWritePNG(f *testing.F)  { fuzzWrites(f, "a.png", nil, fuzzXMPUpdates...) }
func FuzzWriteXMP(f *testing.F)  { fuzzWrites(f, "a.xmp", nil, fuzzXMPUpdates...) }

func FuzzWriteWebP(f *testing.F) {
	fuzzWrites(f, "a.webp", func(data, undone []byte) error {
		// The flag that announces XMP is right now, also if it was not.
		if data = bytes.Clone(data); len(data) > 20 && len(undone) > 20 && string(data[12:16]) == "VP8X" {
			data[20] = data[20]&^4 | undone[20]&4
		}
		if !bytes.Equal(data, undone) {
			return errChanged("the bytes")
		}
		return nil
	}, fuzzXMPUpdates...)
}

func FuzzWriteNFO(f *testing.F) {
	fuzzWrites(f, "a.nfo", nil, map[string][]string{"title": {"New"}}, map[string][]string{"actor/name": {"Bo", "Cy"}}, map[string][]string{"title": nil, "genre": {"One", "Two"}})
}

func FuzzWriteLRC(f *testing.F) {
	fuzzWrites(f, "a.lrc", nil, map[string][]string{"ti": {"New"}}, map[string][]string{"ti": nil, "ar": {"One"}})
}

func FuzzWriteJSON(f *testing.F) {
	fuzzWrites(f, "a.json", nil, map[string][]string{"title": {"New"}, "tags": {"a", "b"}}, map[string][]string{"title": nil})
}

func FuzzWriteOPF(f *testing.F) {
	f.Add([]byte(`<package xmlns:opf="http://www.idpf.org/2007/opf"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title id="t">Old</dc:title><dc:creator opf:role="aut">Ada</dc:creator><meta name="calibre:series" content="S"/></metadata><guide/></package>`), uint8(0))
	fuzzWrites(f, "a.opf", nil, map[string][]string{"dc:title": {"New"}}, map[string][]string{"dc:title": nil, "calibre:series": {"T"}}, map[string][]string{"dc:creator[aut]": {"Ada", "Bo"}})
}

func FuzzReadMatroska(f *testing.F) {
	seek := ebml(mkvSeekHead, ebml(mkvSeek, ebml(mkvSeekID, binary.BigEndian.AppendUint32(nil, mkvTags)), ebml(mkvSeekPosition, make([]byte, 8))))
	body := slices.Concat(seek, ebml(mkvInfo, ebml(mkvTitle, []byte("Old"))),
		ebml(mkvTracks, ebml(mkvTrackEntry, ebml(0x83, []byte{1}), ebml(mkvFlagDefault, []byte{0}))),
		ebml(mkvChapters, ebml(mkvEditionEntry, ebml(mkvChapterAtom, ebml(mkvChapterText, ebml(mkvChapterString, []byte("One")))))),
		ebml(mkvTags, ebml(mkvTag, ebmlTag("ARTIST", "Ada", ebmlTag("SORT", "ada")))))
	f.Add(slices.Concat(ebml(mkvEBML), ebml(mkvSegment, body)))
	f.Add(testMKVParts().file())
	parts, deep := testMKVParts(), []byte(nil)
	for range 40 {
		deep = ebml(mkvChapterAtom, deep)
	}
	parts["chapter"] = deep
	f.Add(parts.file())
	parts = testMKVParts()
	parts["blocks"] = slices.Concat(ebml(0xA3, []byte("\x82\x00\x03\x82\x02\x01\x02abcdef")), ebml(0xA3, []byte("\x82\x00\x03\x86\x02\x81\xc0abcdef")), ebml(0xA3, []byte("\x82\x00\x03\x84\x02abcdef")))
	f.Add(parts.file())
	f.Fuzz(func(t *testing.T, data []byte) {
		tags, err := readMKVTags(bytes.NewReader(data))
		size := 0
		for name, vals := range tags {
			size += len(name) + len(strings.Join(vals, ""))
		}
		if err == nil && size > maxMKVMetadata {
			t.Fatalf("%d bytes gave %d bytes of tags", len(data), size)
		}
		_, _ = mkvDispositionArgs(bytes.NewReader(data))
		tree, err := readMKVTree(bytes.NewReader(data), int64(len(data)), nil)
		if err != nil {
			return
		}
		again, err := readMKVTree(bytes.NewReader(data), int64(len(data)), tree)
		if err != nil && len(tree.streams) == 0 {
			t.Fatalf("second read: %v", err)
		}
		if err == nil {
			if _, listed := tree.tagList(nil); listed == nil {
				if err := compareMKV(tree, again, nil); err != nil {
					t.Fatalf("a file differs from itself: %v", err)
				}
			}
		}
	})
}
