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

func TestVorbisHugeCommentCountRejected(t *testing.T) {
	var buf bytes.Buffer
	var u32 [4]byte
	binary.LittleEndian.PutUint32(u32[:], 3) // vendor len = 3
	buf.Write(u32[:])
	buf.WriteString("ref")
	binary.LittleEndian.PutUint32(u32[:], 0x7fffffff) // malformed huge count
	buf.Write(u32[:])

	_, _, err := parseVorbisComment(buf.Bytes())
	if !errors.Is(err, ErrInvalidContainer) {
		t.Fatalf("parseVorbisComment huge count = %v, want ErrInvalidContainer", err)
	}
}

func TestForbiddenExtensionsAndSymlinksRefused(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	for _, name := range []string{"photo.aae", "track.cdg"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := WriteTags(ctx, TagWriteRequest{
			Root:    root,
			RelPath: name,
			Tags:    map[string][]string{"title": {"Blocked"}},
		})
		if !errors.Is(err, ErrMutationRefused) {
			t.Fatalf("WriteTags(%s) = %v, want ErrMutationRefused", name, err)
		}
	}

	target := filepath.Join(dir, "real.lrc")
	if err := os.WriteFile(target, []byte("[ti:Real]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.lrc")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}
	if _, err := WriteTags(ctx, TagWriteRequest{
		Root:    root,
		RelPath: "link.lrc",
		Tags:    map[string][]string{"ti": {"Mutated"}},
	}); !errors.Is(err, ErrMutationRefused) {
		t.Fatalf("WriteTags(symlink) = %v, want ErrMutationRefused", err)
	}
}

func TestExtendedTagKeyRoundTrips(t *testing.T) {
	// NFO uniqueid[code] + actor/name
	nfoBytes, err := WriteNFO(nil, "item", map[string][]string{
		"title":          {"Sample"},
		"uniqueid[code]": {"CODE-123"},
		"actor/name":     {"Ada Lovelace"},
	}, WriteOptions{})
	if err != nil {
		t.Fatalf("WriteNFO: %v", err)
	}
	blocks, err := ReadNFO(nfoBytes)
	if err != nil {
		t.Fatalf("ReadNFO: %v", err)
	}
	nfoTags := NFOTags(blocks)
	if !slices.Equal(nfoTags["uniqueid[code]"], []string{"CODE-123"}) || !slices.Equal(nfoTags["actor/name"], []string{"Ada Lovelace"}) {
		t.Fatalf("unexpected NFO tags: %+v", nfoTags)
	}

	// OPF dc:creator[aut] + dc:identifier[ISBN] + meta[abridged]
	opfBytes, err := WriteOPF(nil, map[string][]string{
		"dc:title":            {"Book"},
		"dc:creator[aut]":     {"Author One"},
		"dc:identifier[ISBN]": {"978-0-00-000000-0"},
		"meta[abridged]":      {"false"},
	}, WriteOptions{})
	if err != nil {
		t.Fatalf("WriteOPF: %v", err)
	}
	opfTags, err := ReadOPF(opfBytes)
	if err != nil {
		t.Fatalf("ReadOPF: %v", err)
	}
	if !slices.Equal(opfTags["dc:creator[aut]"], []string{"Author One"}) ||
		!slices.Equal(opfTags["dc:identifier[ISBN]"], []string{"978-0-00-000000-0"}) ||
		!slices.Equal(opfTags["meta[abridged]"], []string{"false"}) {
		t.Fatalf("unexpected OPF tags: %+v", opfTags)
	}

	// XMP photoshop:City + xmp:CreateDate + exif:DateTimeOriginal + tiff:Make + tiff:Model
	xmpBytes, err := BuildXMPPacket(nil, map[string][]string{
		"photoshop:City":        {"Zurich"},
		"xmp:CreateDate":        {"2024-06-01"},
		"exif:DateTimeOriginal": {"2024:06:01 12:00:00"},
		"tiff:Make":             {"Leica"},
		"tiff:Model":            {"M11"},
	}, WriteOptions{})
	if err != nil {
		t.Fatalf("BuildXMPPacket: %v", err)
	}
	xmpTags, err := ParseXMPPacket(xmpBytes)
	if err != nil {
		t.Fatalf("ParseXMPPacket: %v", err)
	}
	if !slices.Equal(xmpTags["photoshop:City"], []string{"Zurich"}) ||
		!slices.Equal(xmpTags["xmp:CreateDate"], []string{"2024-06-01"}) ||
		!slices.Equal(xmpTags["exif:DateTimeOriginal"], []string{"2024:06:01 12:00:00"}) ||
		!slices.Equal(xmpTags["tiff:Make"], []string{"Leica"}) ||
		!slices.Equal(xmpTags["tiff:Model"], []string{"M11"}) {
		t.Fatalf("unexpected XMP tags: %+v", xmpTags)
	}
}

// A companion follows the moved file and nothing else. It may have moved too,
// so its references start at the folder it came from.
func TestRewriteCompanionPathsFollowOnlyTheMovedFile(t *testing.T) {
	const old, renamed = "/lib/Album/song.mp3", "/lib/Album/new.mp3"
	for _, tc := range []struct {
		name, file, text, want string
		move                   MediaMove
	}{
		{name: "other files", file: "a.m3u", move: MediaMove{OldMedia: old, NewMedia: renamed},
			text: "\ufeffsong.mp3\r\n#EXTM3U\n#EXTINF:1,song.mp3\r\n../Other/song.mp3\n../Album/song.mp3\r\nhttp://example.com/song.mp3\nfile:///lib/Album/song.mp3\n/lib/Album/song.mp3\n/else/song.mp3\nC:\\Music\\song.mp3\n\\\\nas\\song.mp3\n ./song.mp3 \nsub\\song.mp3\n..\\Album\\song.mp3\nsong.mp3.bak\nsong.mp3",
			want: "\ufeffnew.mp3\r\n#EXTM3U\n#EXTINF:1,song.mp3\r\n../Other/song.mp3\n../Album/new.mp3\r\nhttp://example.com/song.mp3\nfile:///lib/Album/song.mp3\n/lib/Album/new.mp3\n/else/song.mp3\nC:\\Music\\song.mp3\n\\\\nas\\song.mp3\n ./new.mp3 \nsub\\song.mp3\n..\\Album\\new.mp3\nsong.mp3.bak\nnew.mp3"},
		{name: "both in a new folder", file: "a.m3u8", move: MediaMove{OldMedia: old, NewMedia: "/lib/B/new.mp3", NewCompanion: "/lib/B/a.m3u8"},
			text: "song.mp3\n../Album/song.mp3\n../B/song.mp3\n", want: "new.mp3\nnew.mp3\n../B/song.mp3\n"},
		{name: "folders apart", file: "a.m3u", move: MediaMove{OldMedia: "/lib/Album/cd/song.mp3", NewMedia: "/lib/B/cd 1/new.mp3", NewCompanion: "/lib/B/a.m3u"},
			text: "cd/song.mp3\ncd\\song.mp3\nsong.mp3\n", want: "cd 1/new.mp3\ncd 1\\new.mp3\nsong.mp3\n"},
		{name: "letter case is another file", file: "a.m3u", move: MediaMove{OldMedia: old, NewMedia: renamed}, text: "Song.mp3\n"},
		{name: "letter case is the same file", file: "a.m3u", move: MediaMove{OldMedia: old, NewMedia: renamed, FoldsCase: true}, text: "Song.MP3\n", want: "new.mp3\n"},
		{name: "decomposed name", file: "a.m3u", move: MediaMove{OldMedia: "/lib/Album/\u00e9.mp3", NewMedia: renamed}, text: "e\u0301.mp3\n", want: "new.mp3\n"},
		{name: "percent signs", file: "a.m3u", move: MediaMove{OldMedia: "/lib/Album/a b.mp3", NewMedia: "/lib/Album/50% #1.mp3"},
			text: "a%20b.mp3\na%2520b.mp3\na b.mp3\n", want: "50%25%20%231.mp3\na%2520b.mp3\n50% #1.mp3\n"},
		{name: "name that reads as a comment", file: "a.m3u", move: MediaMove{OldMedia: old, NewMedia: "/lib/Album/#1.mp3"}, text: "song.mp3\n", want: "./#1.mp3\n"},
		{name: "unknown encoding", file: "a.m3u", move: MediaMove{OldMedia: old, NewMedia: "/lib/Album/\u00e9.mp3"}, text: "#EXTINF:1,\xe9\nsong.mp3\n"},
		{name: "unknown encoding kept", file: "a.m3u", move: MediaMove{OldMedia: old, NewMedia: renamed}, text: "#EXTINF:1,\xe9\r\nsong.mp3\r\n", want: "#EXTINF:1,\xe9\r\nnew.mp3\r\n"},
		{name: "cue", file: "a.cue", move: MediaMove{OldMedia: old, NewMedia: "/lib/Album/new one.mp3"},
			text: "REM song.mp3\r\n\tfile  \"song.mp3\"  MP3\nFILE \"../Other/song.mp3\" MP3\nFILE \"http://example.com/song.mp3\" MP3\nFILE song.mp3 MP3\n  TITLE \"song.mp3\"",
			want: "REM song.mp3\r\n\tfile  \"new one.mp3\"  MP3\nFILE \"../Other/song.mp3\" MP3\nFILE \"http://example.com/song.mp3\" MP3\nFILE \"new one.mp3\" MP3\n  TITLE \"song.mp3\""},
		{name: "quote in a cue", file: "a.cue", move: MediaMove{OldMedia: old, NewMedia: "/lib/Album/a\"b.mp3"}, text: "FILE \"song.mp3\" MP3\n"},
		{name: "UltraStar", file: "a.txt", move: MediaMove{OldMedia: old, NewMedia: renamed},
			text: "#TITLE:song.mp3\r\n#MP3:song.mp3\r\n#AUDIO: song.mp3\n#VIDEO:song.mp3.mp4\n#COVER:c.jpg\n: 0 4 12 Hel\nE",
			want: "#TITLE:song.mp3\r\n#MP3:new.mp3\r\n#AUDIO: new.mp3\n#VIDEO:song.mp3.mp4\n#COVER:c.jpg\n: 0 4 12 Hel\nE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			if err := os.WriteFile(filepath.Join(dir, tc.file), []byte(tc.text), 0o600); err != nil {
				t.Fatal(err)
			}
			tc.move.OldCompanion = "/lib/Album/" + tc.file
			if tc.move.NewCompanion == "" {
				tc.move.NewCompanion = tc.move.OldCompanion
			}
			if tc.want == "" {
				tc.want = tc.text
			}
			raw, changed, err := RewriteCompanionPaths(context.Background(), root, tc.file, tc.move, WriteOptions{})
			if err != nil || changed != (tc.want != tc.text) || changed && string(raw) != tc.text {
				t.Fatalf("changed=%v err=%v raw=%q", changed, err, raw)
			}
			if got, _ := root.ReadFile(tc.file); string(got) != tc.want {
				t.Errorf("got  %q\nwant %q", got, tc.want)
			}
		})
	}
}
