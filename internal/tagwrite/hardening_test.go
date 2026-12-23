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

func TestRewriteCompanionPathsCueAndM3U(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	cueContent := "TITLE \"Disc 1\"\nFILE \"old-track.flac\" WAVE\n  TRACK 01 AUDIO\n"
	m3uContent := "#EXTM3U\n#EXTINF:120,Track\nold-track.flac\n"
	if err := os.WriteFile(filepath.Join(dir, "new-track.cue"), []byte(cueContent), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "new-track.m3u"), []byte(m3uContent), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, changed, err := RewriteCompanionPaths(ctx, root, "new-track.cue", "old-track.flac", "new-track.flac", WriteOptions{}); err != nil || !changed {
		t.Fatalf("RewriteCompanionPaths(.cue): changed=%v err=%v", changed, err)
	}
	if _, changed, err := RewriteCompanionPaths(ctx, root, "new-track.m3u", "old-track.flac", "new-track.flac", WriteOptions{}); err != nil || !changed {
		t.Fatalf("RewriteCompanionPaths(.m3u): changed=%v err=%v", changed, err)
	}

	gotCue, _ := root.ReadFile("new-track.cue")
	if !bytes.Contains(gotCue, []byte(`FILE "new-track.flac" WAVE`)) {
		t.Fatalf("unexpected .cue content: %s", string(gotCue))
	}
	gotM3U, _ := root.ReadFile("new-track.m3u")
	if !bytes.Contains(gotM3U, []byte("new-track.flac\n")) {
		t.Fatalf("unexpected .m3u content: %s", string(gotM3U))
	}
}
