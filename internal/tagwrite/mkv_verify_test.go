package tagwrite

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// mkvParts is a small file as mkvmerge writes it, element by element.
type mkvParts map[string][]byte

func testMKVParts() mkvParts {
	return mkvParts{
		"header":  ebml(mkvEBML, ebml(0x4286, []byte{1}), ebml(0x4282, []byte("matroska")), ebml(0x4287, []byte{4})),
		"info":    slices.Concat(ebml(mkvTimestampScale, []byte{0x0F, 0x42, 0x40}), ebml(0x4D80, []byte("libebml")), ebml(mkvSegmentUID, []byte("0123456789abcdef")), ebml(mkvTitle, []byte("Old"))),
		"video":   slices.Concat(ebml(mkvTrackNumber, []byte{1}), ebml(0x73C5, []byte{77}), ebml(mkvTrackType, []byte{1}), ebml(mkvCodecID, []byte("V_MPEG4/ISO/AVC")), ebml(0x22B59C, []byte("fre"))),
		"picture": slices.Concat(ebml(0xB0, []byte{64}), ebml(0xBA, []byte{0, 64})),
		"sound": slices.Concat(ebml(mkvTrackNumber, []byte{2}), ebml(0x73C5, []byte{88}), ebml(mkvTrackType, []byte{2}), ebml(mkvCodecID, []byte("A_AAC")),
			ebml(mkvDefaultDuration, be32(20_000_000)), ebml(0xE1, ebml(0xB5, be32(int(math.Float32bits(48000)))))),
		"chapter":    slices.Concat(ebml(0x73C4, []byte{9}), ebml(0x91, []byte{0})),
		"display":    slices.Concat(ebml(mkvChapterString, []byte("One")), ebml(mkvChapterLanguage, []byte("fre"))),
		"attachment": slices.Concat(ebml(0x466E, []byte("a.ttf")), ebml(0x4660, []byte("font/ttf")), ebml(0x465C, []byte("the font")), ebml(0x46AE, []byte{5})),
		"tags": slices.Concat(ebml(mkvTag, ebml(mkvTargets, ebml(mkvTargetType, []byte{50})), ebmlTag("DIRECTOR", "Bo", ebml(mkvTagLanguage, []byte("und")))),
			ebml(mkvTag, ebml(mkvTargets, ebml(mkvTrackUID, []byte{88})), ebmlTag("BPS", "128"))),
		"blocks": slices.Concat(ebml(0xA3, []byte("\x81\x00\x00\x80picture")), ebml(0xA0, ebml(0xA1, []byte("\x82\x00\x05\x00sound")), ebml(0x75A2, []byte{1}))),
	}
}

func (p mkvParts) file() []byte {
	return slices.Concat(p["header"], ebml(mkvSegment, ebml(mkvInfo, p["info"]),
		ebml(mkvTracks, ebml(mkvTrackEntry, p["video"], ebml(0xE0, p["picture"])), ebml(mkvTrackEntry, p["sound"])),
		ebml(mkvChapters, ebml(mkvEditionEntry, ebml(mkvChapterAtom, p["chapter"], ebml(mkvChapterText, p["display"])))),
		ebml(mkvAttachments, ebml(mkvAttachedFile, p["attachment"])), p["more"],
		ebml(mkvCluster, ebml(0xE7, []byte{0}), p["blocks"]), ebml(mkvTags, p["tags"])), p["after"])
}

func compareMKVFiles(was, is []byte, requested map[string]string) error {
	old, err := readMKVTree(bytes.NewReader(was), int64(len(was)), nil)
	if err != nil {
		return err
	}
	tree, err := readMKVTree(bytes.NewReader(is), int64(len(is)), old)
	if err != nil {
		return err
	}
	return compareMKV(old, tree, requested)
}

// TestMKVVerifierRefusesEveryLoss takes one thing at a time from a file.
func TestMKVVerifierRefusesEveryLoss(t *testing.T) {
	unknown := ebml(0x4DBF, []byte("new in a later version"))
	for name, tc := range map[string]struct {
		part string
		has  []byte
	}{
		"BCP 47 language":         {"video", ebml(0x22B59D, []byte("fr-CA"))},
		"track name":              {"sound", ebml(0x536E, []byte("Dub"))},
		"forced track":            {"sound", ebml(0x55AA, []byte{1})},
		"mastering metadata":      {"picture", ebml(mkvColour, ebml(0x55D0, ebml(0x55D9, make([]byte, 7), []byte{1})))},
		"picture rotation":        {"picture", ebml(0x7670, ebml(0x7675, be32(int(math.Float32bits(90)))))},
		"Dolby Vision":            {"video", ebml(0x41E4, ebml(0x41E7, []byte("dvcC")), ebml(0x41ED, []byte("config")))},
		"codec data":              {"video", ebml(0x63A2, []byte("private"))},
		"compression":             {"sound", ebml(0x6D80, ebml(0x6240, ebml(0x5034, ebml(0x4254, []byte{3}))))},
		"chapter language":        {"display", ebml(0x437D, []byte("fr-CA"))},
		"chapter country":         {"display", ebml(0x437E, []byte("ca"))},
		"second chapter language": {"display", ebml(mkvChapterLanguage, []byte("eng"))},
		"hidden chapter":          {"chapter", ebml(0x98, []byte{1})},
		"nested chapter":          {"chapter", ebml(mkvChapterAtom, ebml(0x91, []byte{0}))},
		"chapter end":             {"chapter", ebml(mkvChapterEnd, []byte{3})},
		"file UID":                {"info", ebml(0x3EB923, []byte("0123456789abcdef"))},
		"date":                    {"info", ebml(0x4461, make([]byte, 8))},
		"attachment description":  {"attachment", ebml(0x467E, []byte("a font"))},
		"second attachment":       {"more", ebml(mkvAttachments, ebml(mkvAttachedFile, ebml(0x466E, []byte("b.ttf"))))},
		"file tag":                {"tags", ebml(mkvTag, ebmlTag("ARTIST", "Ada"))},
		"tag language":            {"tags", ebml(mkvTag, ebmlTag("ARTIST", "Ada", ebml(0x447B, []byte("fr-CA"))))},
		"nested tag":              {"tags", ebml(mkvTag, ebmlTag("ARTIST", "Ada", ebmlTag("SORT_WITH", "Ad")))},
		"title in a language":     {"tags", ebml(mkvTag, ebmlTag("TITLE", "Vieux", ebml(mkvTagLanguage, []byte("fre"))))},
		"track tag":               {"tags", ebml(mkvTag, ebml(mkvTargets, ebml(mkvTrackUID, []byte{77})), ebmlTag("TITLE", "Dub"))},
		"block addition":          {"blocks", ebml(0xA0, ebml(0xA1, []byte("\x81\x00\x09\x00more")), ebml(0x75A1, ebml(0xA6, ebml(0xA5, []byte("alpha")))))},
		"frame":                   {"blocks", ebml(0xA3, []byte("\x81\x00\x09\x00more"))},
		"unknown in the info":     {"info", unknown},
		"unknown in a track":      {"video", unknown},
		"unknown in a picture":    {"picture", unknown},
		"unknown in a chapter":    {"display", unknown},
		"unknown in a font":       {"attachment", unknown},
		"unknown in the tags":     {"tags", unknown},
		"unknown in the file":     {"more", unknown},
		"unknown in a cluster":    {"blocks", unknown},
		"after the end":           {"after", []byte("notes")},
	} {
		parts := testMKVParts()
		is := parts.file()
		parts[tc.part] = slices.Concat(parts[tc.part], tc.has)
		was := parts.file()
		if err := compareMKVFiles(was, is, map[string]string{"title": "title"}); !errors.Is(err, ErrMutationRefused) {
			t.Errorf("%s: lost without a refusal, %v", name, err)
		}
	}
	// Any other value of what is there.
	for part, change := range map[string][2]string{
		"info": {"0123456789abcdef", "0123456789abcdeX"}, "video": {"fre", "eng"}, "picture": {"\x00\x40", "\x00\x41"}, "sound": {"A_AAC", "A_AC3"},
		"display": {"fre", "und"}, "attachment": {"the font", "the f0nt"}, "tags": {"128", "129"}, "blocks": {"\x00\x05\x00s", "\x00\x06\x00s"}, "header": {"matroska", "webm\x00\x00\x00\x00"},
	} {
		parts := testMKVParts()
		was := parts.file()
		if parts[part] = bytes.Replace(parts[part], []byte(change[0]), []byte(change[1]), 1); bytes.Equal(parts.file(), was) {
			t.Fatalf("%s did not change", part)
		}
		if err := compareMKVFiles(was, parts.file(), nil); !errors.Is(err, ErrMutationRefused) {
			t.Errorf("%s: %q became %q without a refusal, %v", part, change[0], change[1], err)
		}
	}
}

// TestMKVVerifierAllowsALayout: a remux writes the same values in other ways.
func TestMKVVerifierAllowsALayout(t *testing.T) {
	parts := testMKVParts()
	was := parts.file()
	parts["header"] = ebml(mkvEBML, ebml(0x4282, []byte("matroska\x00\x00")))
	parts["info"] = slices.Concat(ebml(0xEC, make([]byte, 30)), ebml(0x4D80, []byte("Lavf")), ebml(mkvSegmentUID, []byte("0123456789abcdef")), ebml(mkvTitle, []byte("New")), ebml(0x4489, make([]byte, 8)))
	parts["picture"] = slices.Concat(ebml(0xBA, []byte{64}), ebml(0xB0, []byte{64}), ebml(0x54B0, []byte{64}), ebml(0x54BA, []byte{64}), ebml(mkvColour, ebml(0x55B7, []byte{1})))
	parts["video"] = bytes.Replace(parts["video"], []byte{77}, []byte{1}, 1)
	parts["sound"] = slices.Concat(ebml(mkvTrackNumber, []byte{3}), ebml(0x73C5, []byte{2}), ebml(mkvTrackType, []byte{2}), ebml(mkvCodecID, []byte("A_AAC")), ebml(mkvFlagDefault, []byte{1}),
		ebml(0xE1, ebml(0xB5, binary.BigEndian.AppendUint64(nil, math.Float64bits(48000))), ebml(0x9F, []byte{1}), ebml(mkvBitDepth, []byte{32})))
	parts["chapter"] = slices.Concat(ebml(0x73C4, []byte{1}), ebml(0x91, []byte{0, 0}), ebml(mkvChapterEnd, []byte{8}))
	parts["tags"] = slices.Concat(ebml(mkvTag, ebml(mkvTargets, ebml(mkvTrackUID, []byte{2})), ebmlTag("BPS", "128"), ebmlTag("DURATION", "00:00:01")), ebml(mkvTag, ebmlTag("DIRECTOR", "Bo"), ebmlTag("ENCODER", "Lavf")))
	parts["blocks"] = slices.Concat(ebml(0xA3, []byte("\x81\x00\x00\x80picture")), ebml(mkvCluster, ebml(0xE7, []byte{5}), ebml(0xA0, ebml(0x75A2, []byte{0, 1}), ebml(0xA1, []byte("\x83\x00\x00\x00sound")))))
	is := parts.file()
	// Clusters of unknown size, as a live writer leaves them.
	cluster := binary.BigEndian.AppendUint32(nil, mkvCluster)
	for at := 0; ; {
		i := bytes.Index(is[at:], cluster)
		if i < 0 {
			break
		}
		at += i + 4
		copy(is[at:], "\x01\xff\xff\xff\xff\xff\xff\xff")
	}
	if err := compareMKVFiles(was, is, map[string]string{"title": "title"}); err != nil {
		t.Error(err)
	}
	if err := compareMKVFiles(was, is, nil); !errors.Is(err, ErrMutationRefused) {
		t.Errorf("a title that nobody asked for gave %v", err)
	}
}

// TestMKVFramesOfOneBlock: FFmpeg gives each frame a block of its own.
func TestMKVFramesOfOneBlock(t *testing.T) {
	split := func(times ...byte) []byte {
		var blocks []byte
		for i, at := range times {
			blocks = append(blocks, ebml(0xA3, []byte{0x82, 0, at, 0x80}, []byte(strings.Repeat("x", 300*(i+1))))...)
		}
		return blocks
	}
	x := func(n int) []byte { return []byte(strings.Repeat("x", n)) }
	for name, laced := range map[string][]byte{
		"Xiph": slices.Concat([]byte("\x82\x00\x03\x82\x02\xff\x2d\xff\xff\x5a"), x(1800)),
		// 300 in two bytes, then a difference of 300 around 8191.
		"EBML": slices.Concat([]byte("\x82\x00\x03\x86\x02\x41\x2c\x61\x2b"), x(1800)),
	} {
		parts := testMKVParts()
		parts["blocks"] = ebml(0xA3, laced)
		was := parts.file()
		for _, tc := range []struct {
			times   []byte
			refused bool
		}{{times: []byte{3, 23, 43}}, {times: []byte{3, 22, 41}}, {times: []byte{4, 23, 43}, refused: true}, {times: []byte{3, 23, 49}, refused: true}, {times: []byte{3, 23}, refused: true}} {
			parts["blocks"] = split(tc.times...)
			if err := compareMKVFiles(was, parts.file(), nil); errors.Is(err, ErrMutationRefused) != tc.refused || err != nil && !tc.refused {
				t.Errorf("%s, times %v: %v", name, tc.times, err)
			}
		}
	}
	frames, err := splitMKVLaces([]byte("\x02abcdef"), 4)
	if err != nil || len(frames) != 3 || string(frames[2]) != "ef" {
		t.Errorf("equal sizes: %q, %v", frames, err)
	}
}

// TestMKVFieldsArePutBack: FFmpeg gives the file another UID and chapters no
// language, which can be undone in place.
func TestMKVFieldsArePutBack(t *testing.T) {
	parts := testMKVParts()
	was := parts.file()
	parts["info"] = slices.Concat(ebml(mkvSegmentUID, []byte("fedcba9876543210")), ebml(mkvTitle, []byte("Old")))
	parts["info"] = slices.Concat([]byte{0xBF, 0x84}, binary.LittleEndian.AppendUint32(nil, crc32.ChecksumIEEE(parts["info"])), parts["info"])
	parts["display"] = bytes.Replace(parts["display"], []byte("fre"), []byte("und"), 1)
	file := filepath.Join(t.TempDir(), "a.mkv")
	if err := os.WriteFile(file, parts.file(), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(file, os.O_RDWR, 0) // #nosec G304 -- test directory
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	old, err := readMKVTree(bytes.NewReader(was), int64(len(was)), nil)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := openMKVTree(t.Context(), f, old)
	if err != nil {
		t.Fatal(err)
	}
	if err := restoreMKVFields(f, old, tree); err != nil {
		t.Fatal(err)
	}
	is, err := os.ReadFile(file) // #nosec G304 -- test directory
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(compareMKV(old, tree, nil), compareMKVFiles(was, is, nil)); err != nil {
		t.Error(err)
	}
	info := is[bytes.Index(is, []byte{0xBF, 0x84})+2:]
	size := bytes.Index(info, binary.BigEndian.AppendUint32(nil, mkvTracks))
	if got, want := binary.LittleEndian.Uint32(info), crc32.ChecksumIEEE(info[4:size]); got != want {
		t.Errorf("checksum = %x, want %x", got, want)
	}
}
