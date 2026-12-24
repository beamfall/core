package tagwrite

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// testMP3 is sound that players and the writer take for an MP3.
func testMP3() []byte {
	return slices.Concat(bytes.Repeat(append([]byte{0xFF, 0xFB, 0x90, 0x00}, make([]byte, 413)...), 3), []byte("TAG"), make([]byte, 125))
}

// id3Files returns an MP3, WAV and AIFF file that hold the tag.
func id3Files(tag []byte) map[string][]byte {
	format, pcm := iffChunkBytes("fmt ", le32(16), make([]byte, 16)), iffChunkBytes("data", le32(4), []byte("PCM!"))
	aiff := slices.Concat([]byte("AIFF"), iffChunkBytes("SSND", be32(4), []byte("PCM!")), iffChunkBytes("ID3 ", be32(len(tag)), tag))
	return map[string][]byte{
		"a.mp3":  slices.Concat(tag, testMP3()),
		"a.wav":  wav("RIFF", -1, format, pcm, iffChunkBytes("id3 ", le32(len(tag)), tag)),
		"a.aiff": slices.Concat([]byte("FORM"), be32(len(aiff)), aiff),
	}
}

// TestWriteKeepsOtherLanguagesAndOwners: a frame type may occur once for each
// language, description or owner, and an update is about one of them.
func TestWriteKeepsOtherLanguagesAndOwners(t *testing.T) {
	keep := [][]byte{
		id3Plain("COMM", []byte("\x00fra\x00Bonjour")),
		id3Plain("COMM", []byte("\x00engSongs-DB_Custom1\x00mood")),
		id3Plain("COMM", []byte("\x00engiTunNORM\x00 00000000")),
		id3Plain("USLT", []byte("\x00fra\x00La la")),
		id3Plain("USLT", []byte("\x00engkaraoke\x00Na na")),
		id3Plain("POPM", []byte("other@example.test\x00\x40\x00\x00\x00\x07")),
		id3Plain("UFID", []byte("http://example.test\x00id")),
		id3Plain("TXXX", []byte("\x00MOODS\x00calm")),
	}
	change := [][]byte{
		id3Plain("TIT2", []byte("\x00Old")),
		id3Plain("COMM", []byte("\x00eng\x00Hello")),
		id3Plain("USLT", []byte("\x00eng\x00Do re")),
		id3Plain("POPM", []byte("me@example.test\x00\x40\x00\x00\x01\x02")),
		id3Plain("UFID", []byte("http://musicbrainz.org\x00old")),
	}
	updates := map[string][]string{
		"TIT2": {"New"}, "COMM": {"Hi"}, "USLT": {"Mi fa"}, "POPM": {"me@example.test:200"}, "UFID:http://musicbrainz.org": {"new"},
	}
	for file, data := range id3Files(id3Raw(3, 0, slices.Concat(slices.Concat(keep...), slices.Concat(change...)))) {
		out, undone, err := writeContent(file, data, updates)
		if err != nil {
			t.Errorf("%s: %v", file, err)
			continue
		}
		if !bytes.Equal(undone, data) {
			t.Errorf("%s: the undo differs", file)
		}
		for _, frame := range keep {
			if bytes.Count(out, frame) != 1 {
				t.Errorf("%s: lost %q", file, frame)
			}
		}
		for _, frame := range change {
			if bytes.Contains(out, frame) {
				t.Errorf("%s: kept %q", file, frame)
			}
		}
		// The rating is new, and how often the track was played is not.
		if !bytes.Contains(out, []byte("me@example.test\x00\xC8\x00\x00\x01\x02")) {
			t.Errorf("%s: the play counter changed", file)
		}
	}
	// A file with only another language gets a second frame.
	data := slices.Concat(id3Raw(4, 0, keep[0], keep[3]), testMP3())
	out, undone, err := writeContent("a.mp3", data, map[string][]string{"COMM": {"Hi"}, "USLT": {"Mi"}})
	if err != nil || !bytes.Contains(out, keep[0]) || !bytes.Contains(out, keep[3]) || !bytes.Equal(undone, data) {
		t.Errorf("another language: %v", err)
	}
	if tags, _, _, err := ReadID3(data, ".mp3"); err != nil || !slices.Equal(tags["COMM"], []string{"Bonjour"}) {
		t.Errorf("reading the only comment = %q, %v", tags["COMM"], err)
	}
}

// TestWriteRefusesToLoseValues: an update that has fewer values than the file
// holds apart would lose the others.
func TestWriteRefusesToLoseValues(t *testing.T) {
	flac := func(comments ...string) []byte {
		list := make([]vorbisComment, len(comments))
		for i, comment := range comments {
			list[i] = vorbisComment(comment)
		}
		block, err := serializeVorbisComment("x", list)
		if err != nil {
			t.Fatal(err)
		}
		return slices.Concat([]byte("fLaC\x84"), be32(len(block))[1:], block)
	}
	items := func(items ...[]byte) []byte {
		return mp4File(buildMP4Box("udta", fullBox("meta", defaultMP4Hdlr(), buildMP4Box("ilst", slices.Concat(items...)))))
	}
	mp3 := func(ver byte, frames ...[]byte) []byte { return slices.Concat(id3Raw(ver, 0, frames...), testMP3()) }
	for name, tc := range map[string]struct {
		file string
		data []byte
		key  string
	}{
		"FLAC repeats":   {"a.flac", flac("ARTIST=One", "artist=Two"), "ARTIST"},
		"ID3v2.4 values": {"a.mp3", mp3(4, id3Plain("TPE1", []byte("\x03One\x00Two"))), "TPE1"},
		"ID3v2.3 values": {"a.mp3", mp3(3, id3Plain("TPE1", []byte("\x00One; Two"))), "TPE1"},
		"ID3 repeats":    {"a.mp3", mp3(3, id3Plain("TPE1", []byte("\x00One")), id3Plain("TPE1", []byte("\x00Two"))), "TPE1"},
		"ID3 user text":  {"a.mp3", mp3(3, id3Plain("TXXX", []byte("\x00Mood\x00One")), id3Plain("TXXX", []byte("\x00MOOD\x00Two"))), "TXXX:mood"},
		"MP4 data atoms": {"a.m4a", items(encodeMP4IlstItem("\xa9ART", []string{"One", "Two"})), "\xa9ART"},
		"MP4 repeats":    {"a.m4a", items(encodeMP4IlstItem("\xa9ART", []string{"One"}), encodeMP4IlstItem("\xa9ART", []string{"Two"})), "©ART"},
		"MP4 free form":  {"a.m4a", items(encodeMP4IlstItem("----:com.apple.iTunes:mood", []string{"One", "Two"})), "----:com.apple.iTunes:MOOD"},
		"NFO repeats":    {"a.nfo", []byte("<movie><genre>One</genre><genre>Two</genre></movie>"), "genre"},
		"OPF list":       {"a.opf", []byte(`<package xmlns="http://www.idpf.org/2007/opf"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:creator>One</dc:creator><dc:creator>Two</dc:creator></metadata></package>`), "dc:creator"},
		"JSON list":      {"metadata.json", []byte(`{"authors":["One","Two"]}`), "authors"},
	} {
		for _, vals := range [][]string{{"One"}, {"New"}} {
			if _, _, err := writeContent(tc.file, tc.data, map[string][]string{tc.key: vals}); !errors.Is(err, ErrMutationRefused) {
				t.Errorf("%s: writing %q = %v", name, vals, err)
			}
		}
		for _, vals := range [][]string{{"One", "New"}, {"One; Two"}, {"One/Two"}} {
			if _, _, err := writeContent(tc.file, tc.data, map[string][]string{tc.key: vals}); err != nil {
				t.Errorf("%s: writing %q: %v", name, vals, err)
			}
		}
	}
}

// TestWriteRefusesOtherContent: a tag in front of an M4A file that is named .mp3
// makes it unplayable, and so on.
func TestWriteRefusesOtherContent(t *testing.T) {
	jpg, pngFile, webp := testImages()
	mp3, m4a := testMP3(), mp4File(nil)
	title := id3Raw(3, 0, id3Plain("TIT2", []byte("\x00Old")))
	contents := map[string][]byte{
		"m4a": m4a, "mp3": mp3, "jpg": jpg, "png": pngFile, "webp": webp,
		"wav":        id3Files(title)["a.wav"],
		"aiff":       id3Files(title)["a.aiff"],
		"flac":       slices.Concat([]byte("fLaC\x84"), be32(8)[1:], make([]byte, 8)),
		"tagged m4a": slices.Concat(title, m4a), "two tags": slices.Concat(title, title, mp3),
		"tagged flac": slices.Concat(title, []byte("fLaC\x84\x00\x00\x00")),
		"adts":        bytes.Repeat([]byte("\xFF\xF1\x50\x80\x02\x1F\xFCabcdefghij"), 4),
		"ogg":         []byte("OggS\x00\x02 and so on"),
		"one frame":   append([]byte{0xFF, 0xFB, 0x90, 0x00}, bytes.Repeat([]byte("noise"), 200)...),
		"text":        []byte("not a media file"),
		"wide text":   []byte("\xff\xfe[\x000\x000\x00"),
	}
	fits := map[string][]string{
		"a.mp3": {"mp3"}, "a.wav": {"wav"}, "a.aiff": {"aiff"}, "a.flac": {"flac"}, "a.jpg": {"jpg"}, "a.jpeg": {"jpg"}, "a.png": {"png"}, "a.webp": {"webp"},
		"a.m4a": {"m4a"}, "a.mp4": {"m4a"}, "a.mov": {"m4a"}, "a.nfo": nil, "a.json": nil, "a.opf": nil, "a.xmp": nil,
	}
	for file, own := range fits {
		updates := map[string][]string{"title": {"New"}}
		switch filepath.Ext(file) {
		case ".mp3", ".wav", ".aiff":
			updates = map[string][]string{"TIT2": {"New"}}
		case ".m4a", ".mp4", ".mov":
			updates = map[string][]string{"©nam": {"New"}}
		case ".jpg", ".jpeg", ".png", ".webp", ".xmp":
			updates = map[string][]string{"dc:title": {"New"}}
		}
		for name, data := range contents {
			_, _, err := writeContent(file, data, updates)
			if fit := slices.Contains(own, name); fit != (err == nil) {
				t.Errorf("%s with %s content: %v", file, name, err)
			}
		}
	}
	if _, _, err := writeContent("a.lrc", contents["wide text"], map[string][]string{"ti": {"New"}}); err == nil {
		t.Error("an .lrc file in UTF-16 was written")
	}
	if _, _, err := writeContent("a.mp3", slices.Concat(title, make([]byte, 900), mp3), map[string][]string{"TIT2": {"New"}}); err != nil {
		t.Errorf("zeros after the tag: %v", err)
	}
}

// TestUndoOfOtherContent: a write by an earlier version can still be undone.
func TestUndoOfOtherContent(t *testing.T) {
	m4a := mp4File(nil)
	undone, _, _, err := updateContent(slices.Concat(id3Raw(4, 0, id3Plain("TIT2", []byte("\x03New"))), m4a), "mp3", "a.mp3",
		TagWriteRequest{Tags: map[string][]string{"TIT2": nil}, Options: WriteOptions{AllowClear: true}})
	if err != nil || !bytes.Equal(undone, m4a) {
		t.Errorf("undone = %q, %v", undone, err)
	}
}

// TestMPEGFrameSizes compares the sizes of frames with those that the format
// defines.
func TestMPEGFrameSizes(t *testing.T) {
	for header, want := range map[string]int{
		"\xFF\xFB\x90\x00": 417, "\xFF\xFB\x92\x00": 418, "\xFF\xFB\x94\x00": 384, "\xFF\xFA\xE8\x00": 1440, // MPEG-1 layer III
		"\xFF\xF3\x80\x00": 208, "\xFF\xE3\x18\x00": 72, // MPEG-2 and 2.5 layer III
		"\xFF\xFD\xA0\x00": 626, "\xFF\xF5\x80\x00": 417, // layer II
		"\xFF\xFF\x90\x00": 312, // layer I
		"\xFF\xFB\x00\x00": 0, "\xFF\xFB\xF0\x00": 0, "\xFF\xFB\x9C\x00": 0, "\xFF\xEB\x90\x00": 0, "\xFF\xF1\x90\x00": 0, "\xFF\xFB\x90": 0,
	} {
		if got := mpegFrameSize([]byte(header)); got != want {
			t.Errorf("%x: %d, want %d", header, got, want)
		}
	}
}

// TestWriteRefusesMediaElsewhere: such a file only points to its media.
func TestWriteRefusesMediaElsewhere(t *testing.T) {
	movie := func(flag byte) []byte {
		entry := buildMP4Box("alis", []byte{0, 0, 0, flag})
		dinf := buildMP4Box("dinf", fullBox("dref", be32(1), entry))
		return slices.Concat(buildMP4Box("ftyp", []byte("qt  \x00\x00\x02\x00")),
			buildMP4Box("moov", buildMP4Box("trak", buildMP4Box("mdia", buildMP4Box("minf", dinf)))), buildMP4Box("mdat", []byte("media")))
	}
	updates := map[string][]string{"©nam": {"New"}}
	if _, _, err := writeContent("a.mov", movie(0), updates); !errors.Is(err, ErrMutationRefused) {
		t.Errorf("media in another file: %v", err)
	}
	if _, _, err := writeContent("a.mov", movie(1), updates); err != nil {
		t.Errorf("media in the file: %v", err)
	}
}

// TestWriteRefusesASecondTitle: readers join a QuickTime title with the one that
// a write adds.
func TestWriteRefusesASecondTitle(t *testing.T) {
	handler := func(typ string) []byte {
		return buildMP4Box("hdlr", slices.Concat(make([]byte, 8), []byte(typ), make([]byte, 13)))
	}
	keyed := func(key, value string) []byte {
		return slices.Concat(handler("mdta"), fullBox("keys", be32(1), buildMP4Box("mdta", []byte(key))), buildMP4Box("ilst", buildMP4Box("\x00\x00\x00\x01", buildMP4DataBox(1, []byte(value)))))
	}
	text := func(typ, value string) []byte {
		return buildMP4Box(typ, slices.Concat(be32(len(value))[2:], []byte("\x55\xC4"), []byte(value)))
	}
	file := func(boxes ...[]byte) []byte {
		return slices.Concat(buildMP4Box("ftyp", []byte("qt  \x00\x00\x02\x00")), buildMP4Box("moov", slices.Concat(boxes...)), buildMP4Box("mdat", []byte("media")))
	}
	for name, tc := range map[string]struct {
		data    []byte
		refused bool
	}{
		"metadata of QuickTime": {file(buildMP4Box("meta", keyed("com.apple.quicktime.title", "Old"))), true},
		"ISO metadata":          {file(buildMP4Box("meta", append(make([]byte, 4), keyed("title", "Old")...))), true},
		"in the user data":      {file(buildMP4Box("udta", fullBox("meta", keyed("title", "Old")))), true},
		"user data text":        {file(buildMP4Box("udta", text("\xa9nam", "Old"))), true},
		"3GPP text":             {file(buildMP4Box("udta", buildMP4Box("titl", []byte("\x00\x00\x00\x00\x15\xC7Old\x00")))), true},
		"the same title":        {file(buildMP4Box("meta", keyed("title", "New")), buildMP4Box("udta", text("\xa9nam", "New"))), false},
		"another field":         {file(buildMP4Box("meta", keyed("com.apple.quicktime.creationdate", "2020"))), false},
		"a track":               {file(buildMP4Box("trak", buildMP4Box("udta", text("\xa9nam", "Sound")))), false},
	} {
		_, undone, err := writeContent("a.mov", tc.data, map[string][]string{"©nam": {"New"}, "©day": {"2021"}})
		if errors.Is(err, ErrMutationRefused) != tc.refused || err == nil && !bytes.Equal(undone, tc.data) || err != nil && !tc.refused {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestReplacementKeepsFileAttributes: the owner, the mode, the extended
// attributes and the access rules belong to the file and not to its content.
func TestReplacementKeepsFileAttributes(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	path := filepath.Join(dir, "a.mp3")
	if err := os.WriteFile(path, testMP3(), 0o600); err != nil {
		t.Fatal(err)
	}
	// #nosec G302 -- the test is about such modes.
	if err := os.Chmod(path, 0o664); err != nil {
		t.Fatal(err)
	}
	groups, _ := os.Getgroups()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	_, group := fileOwner(info)
	for _, gid := range groups {
		if gid != int(group) && os.Chown(path, -1, gid) == nil {
			break
		}
	}
	setTestAttributes(t, dir, path)
	read := func() fileMeta {
		t.Helper()
		f, err := os.Open(path) // #nosec G304 -- test fixture
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		meta, err := readFileMeta(f)
		if err != nil {
			t.Fatal(err)
		}
		return meta
	}
	was := read()
	t.Logf("before: %v", was)
	if _, err := WriteTags(t.Context(), TagWriteRequest{Root: root, RelPath: "a.mp3", Tags: map[string][]string{"TIT2": {"New"}}}); err != nil {
		t.Fatal(err)
	}
	if is := read(); !is.equal(was) {
		t.Errorf("after: %v", is)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Errorf("left %v, %v", entries, err)
	}
}

// TestWriteRefusesHardLinks: a replacement would leave the other name with the
// old content.
func TestWriteRefusesHardLinks(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for name, data := range map[string][]byte{"a.mp3": testMP3(), "a.nfo": []byte("<movie><title>Old</title></movie>"), "a.mkv": []byte("video")} {
		if err := errors.Join(root.WriteFile(name, data, 0o600), root.Link(name, "other "+name)); err != nil {
			t.Fatal(err)
		}
		info, err := root.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		if fileIdentityFromInfo(info).Links == 0 {
			t.Skip("the system does not count links")
		}
		req := TagWriteRequest{Root: root, RelPath: name, Tags: map[string][]string{"TIT2": {"New"}, "title": {"New"}},
			MKVRunner: &MKVAdapter{ExecRemux: func(context.Context, string, string, map[string]string) error {
				t.Error("the file was remuxed")
				return nil
			}}}
		if _, err := WriteTags(t.Context(), req); !errors.Is(err, ErrMutationRefused) {
			t.Errorf("%s: %v", name, err)
		}
		if got, _ := root.ReadFile(name); !bytes.Equal(got, data) {
			t.Errorf("%s changed", name)
		}
	}
}

// TestMKVWriteNeedsOneValue: an undo has only the text of the value, so the file
// must hold just that.
func TestMKVWriteNeedsOneValue(t *testing.T) {
	file := func(tags ...[]byte) []byte { return ebml(mkvTag, slices.Concat(tags...)) }
	language := ebml(mkvTagLanguage, []byte("fre"))
	for name, tc := range map[string]struct {
		info string
		tags []byte
		key  string
		want string
		ok   bool
	}{
		"none":              {key: "genre", ok: true},
		"one":               {tags: file(ebmlTag("Genre", "Drama")), key: "genre", want: "Drama", ok: true},
		"two":               {tags: file(ebmlTag("GENRE", "Drama"), ebmlTag("GENRE", "Crime")), key: "genre"},
		"in two groups":     {tags: slices.Concat(file(ebmlTag("GENRE", "Drama")), file(ebmlTag("GENRE", "Crime"))), key: "genre"},
		"with a language":   {tags: file(ebmlTag("GENRE", "Drama", language)), key: "genre"},
		"with an inner tag": {tags: file(ebmlTag("GENRE", "Drama", ebmlTag("URL", "x"))), key: "genre"},
		"empty":             {tags: file(ebmlTag("GENRE", "")), key: "genre"},
		"damaged text":      {tags: file(ebmlTag("GENRE", "Dram\xe9")), key: "genre"},
		"long":              {tags: file(ebmlTag("GENRE", strings.Repeat("x", maxMKVTagValue+1))), key: "genre"},
		"of a track":        {tags: file(ebml(mkvTargets, ebml(mkvTrackUID, []byte{88})), ebmlTag("GENRE", "Drama")), key: "genre", ok: true},
		"title":             {info: "Old", key: "title", want: "Old", ok: true},
		"title tag":         {tags: file(ebmlTag("TITLE", "Old")), key: "title", want: "Old", ok: true},
		"both titles":       {info: "Old", tags: file(ebmlTag("TITLE", "Old")), key: "title", want: "Old", ok: true},
		"two titles":        {info: "Old", tags: file(ebmlTag("TITLE", "Older")), key: "title"},
		"number":            {tags: file(ebmlTag("PART_NUMBER", "3")), key: "track", want: "3", ok: true},
		"renamed number":    {tags: file(ebmlTag("TRACK", "3")), key: "track"},
	} {
		parts := testMKVParts()
		parts["info"], parts["tags"] = ebml(mkvTimestampScale, []byte{0x0F, 0x42, 0x40}), tc.tags
		if tc.info != "" {
			parts["info"] = append(parts["info"], ebml(mkvTitle, []byte(tc.info))...)
		}
		data := parts.file()
		tree, err := readMKVTree(bytes.NewReader(data), int64(len(data)), nil)
		if err != nil {
			t.Fatal(name, err)
		}
		got, err := tree.requestedTags(map[string]string{tc.key: tc.key})
		if errors.Is(err, ErrMutationRefused) == tc.ok || got[tc.key] != tc.want {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
}

// TestMKVTagCount: FFmpeg takes minutes for a small file full of tags.
func TestMKVTagCount(t *testing.T) {
	for name, tc := range map[string]struct {
		tags []byte
		ok   bool
	}{
		"many":            {bytes.Repeat(ebml(mkvTag, ebmlTag("A", "1"), ebmlTag("B", "2")), maxMKVTagGroups), true},
		"too many":        {bytes.Repeat(ebml(mkvTag, ebmlTag("A", "1")), maxMKVTagGroups+1), false},
		"too many in one": {ebml(mkvTag, bytes.Repeat(ebmlTag("A", "1"), maxMKVSimpleTags+1)), false},
		"nested":          {ebml(mkvTag, ebmlTag("A", "1", bytes.Repeat(ebmlTag("B", "1"), maxMKVSimpleTags))), false},
	} {
		parts := testMKVParts()
		parts["tags"] = tc.tags
		data := parts.file()
		tree, err := readMKVTree(bytes.NewReader(data), int64(len(data)), nil)
		if err != nil {
			t.Fatal(name, err)
		}
		if err := tree.checkTagCount(); errors.Is(err, ErrMutationRefused) == tc.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestMKVWriteHasADeadline: a slow file must not hold up the others, and a stop by
// the caller is not the fault of the file.
func TestMKVWriteHasADeadline(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("a.mkv", []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err = WriteMKVTags(ctx, root, "a.mkv", map[string][]string{"title": {"New"}}, WriteOptions{}, &MKVAdapter{
		ExecRemux: func(ctx context.Context, _, _ string, _ map[string]string) error {
			if end, ok := ctx.Deadline(); !ok || time.Until(end) > tagWriteTime {
				t.Errorf("deadline = %v, %t", end, ok)
			}
			cancel()
			return ctx.Err()
		},
	})
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrMutationRefused) {
		t.Errorf("a stop by the caller = %v", err)
	}
	slow, stop := context.WithTimeoutCause(t.Context(), 0, errTooSlow)
	defer stop()
	if err := refuseSlow(slow, slow.Err()); !errors.Is(err, ErrMutationRefused) {
		t.Errorf("a slow file = %v", err)
	}
	if _, err := (contextReader{slow, strings.NewReader("x")}).Read(make([]byte, 1)); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a slow copy = %v", err)
	}
}

// TestWriteRefusesRenamedTags: FFmpeg would store the value under another name, or
// not find it to remove it again.
func TestWriteRefusesRenamedTags(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("a.mkv", testMKVParts().file(), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"LEAD_PERFORMER", "lead performer"} {
		if _, err := WriteMKVTags(t.Context(), root, "a.mkv", map[string][]string{key: {"Bo"}}, WriteOptions{}, nil); !errors.Is(err, ErrMutationRefused) {
			t.Errorf("writing %q = %v", key, err)
		}
	}
}

// TestWriteRefusesUnknownID3Flags: they are lost with the tag, and an undo cannot
// put them back.
func TestWriteRefusesUnknownID3Flags(t *testing.T) {
	for _, ver := range []byte{3, 4} {
		data := slices.Concat(id3Raw(ver, 1, id3Plain("TALB", []byte("\x00Old"))), testMP3())
		if _, _, err := writeContent("a.mp3", data, map[string][]string{"TALB": nil}); !errors.Is(err, ErrMutationRefused) {
			t.Errorf("version %d: %v", ver, err)
		}
	}
}
