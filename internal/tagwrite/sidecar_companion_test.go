package tagwrite

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestNFOSingleAndMultiEpisode(t *testing.T) {
	orig := []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<movie>
  <title>Old Title</title>
  <actor><name>Jane Doe</name><role>Lead</role></actor>
</movie>
`)
	updated, err := WriteNFO(orig, "movie", map[string][]string{
		"title": {"New Title"},
		"genre": {"Sci-Fi", "Drama"},
	}, WriteOptions{})
	if err != nil {
		t.Fatalf("WriteNFO: %v", err)
	}
	if !strings.Contains(string(updated), "<actor><name>Jane Doe</name><role>Lead</role></actor>") {
		t.Fatalf("nested <actor> element was not preserved:\n%s", updated)
	}
	blocks, err := ReadNFO(updated)
	if err != nil || len(blocks) != 1 {
		t.Fatalf("ReadNFO: blocks=%d err=%v", len(blocks), err)
	}
	tags := NFOTags(blocks)
	if !slices.Equal(tags["title"], []string{"New Title"}) || !slices.Equal(tags["genre"], []string{"Sci-Fi", "Drama"}) {
		t.Fatalf("unexpected NFO tags: %+v", tags)
	}

	// Multi-episode <episodedetails> blocks.
	multi, err := WriteMultiEpisodeNFO([]NFOBlock{
		{RootTag: "episodedetails", Fields: []NFOField{{Name: "title", Value: "Part 1"}, {Name: "episode", Value: "1"}}},
		{RootTag: "episodedetails", Fields: []NFOField{{Name: "title", Value: "Part 2"}, {Name: "episode", Value: "2"}}},
	})
	if err != nil {
		t.Fatalf("WriteMultiEpisodeNFO: %v", err)
	}
	multiBlocks, err := ReadNFO(multi)
	if err != nil || len(multiBlocks) != 2 {
		t.Fatalf("ReadNFO multi: len=%d err=%v", len(multiBlocks), err)
	}
	if multiBlocks[0].RootTag != "episodedetails" || multiBlocks[1].RootTag != "episodedetails" {
		t.Fatalf("unexpected root tags: %+v", multiBlocks)
	}
}

func TestLRCPreservesTimedLyrics(t *testing.T) {
	orig := []byte("[ti:Old Song]\n[ar:Old Artist]\n[00:12.34]First line of lyrics\n[00:18.00]Second line with UTF-8 café\n")
	out, err := WriteLRC(orig, map[string][]string{
		"ti": {"New Song"},
		"al": {"New Album"},
	}, WriteOptions{})
	if err != nil {
		t.Fatalf("WriteLRC: %v", err)
	}
	s := string(out)
	if !strings.Contains(s, "[ti:New Song]\n") || !strings.Contains(s, "[ar:Old Artist]\n") || !strings.Contains(s, "[al:New Album]\n") {
		t.Fatalf("missing updated headers:\n%s", s)
	}
	if !strings.Contains(s, "[00:12.34]First line of lyrics\n[00:18.00]Second line with UTF-8 café\n") {
		t.Fatalf("timestamped lyric lines were altered:\n%s", s)
	}
}

func TestJSONSidecarArchiveDateOnlyAndAudiobookshelf(t *testing.T) {
	// Archive <stem>.json: date-only YYYY-MM-DD must NOT become T12:00:00Z.
	archiveOut, err := WriteJSONSidecar([]byte(`{"id":"arc-1","date":"2024-05-19"}`), map[string][]string{
		"title": {"Field Recording"},
		"date":  {"2024-05-19"},
	}, false, WriteOptions{})
	if err != nil {
		t.Fatalf("WriteJSONSidecar archive: %v", err)
	}
	if strings.Contains(string(archiveOut), "T12:00:00Z") || !strings.Contains(string(archiveOut), `"date": "2024-05-19"`) {
		t.Fatalf("date-only value was corrupted:\n%s", archiveOut)
	}

	// Audiobookshelf metadata.json: preserves chapters, formats arrays & booleans.
	absOrig := []byte(`{"title":"Old","chapters":[{"id":0,"start":0,"end":120,"title":"Intro"}]}`)
	absOut, err := WriteJSONSidecar(absOrig, map[string][]string{
		"title":     {"Dune"},
		"authors":   {"Frank Herbert"},
		"narrators": {"Scott Brick"},
		"explicit":  {"false"},
	}, true, WriteOptions{})
	if err != nil {
		t.Fatalf("WriteJSONSidecar ABS: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(absOut, &doc); err != nil {
		t.Fatalf("Unmarshal ABS: %v", err)
	}
	if _, ok := doc["chapters"]; !ok {
		t.Fatalf("ABS chapters were lost")
	}
	if doc["explicit"] != false {
		t.Fatalf("expected explicit=false boolean, got %#v", doc["explicit"])
	}
}

func TestOPFAndXMPRoundTrip(t *testing.T) {
	opfBytes, err := WriteOPF(nil, map[string][]string{
		"dc:title":       {"The Hobbit"},
		"dc:creator":     {"J.R.R. Tolkien"},
		"calibre:series": {"Middle-earth"},
	}, WriteOptions{})
	if err != nil {
		t.Fatalf("WriteOPF: %v", err)
	}
	opfTags, err := ReadOPF(opfBytes)
	if err != nil {
		t.Fatalf("ReadOPF: %v", err)
	}
	if !slices.Equal(opfTags["dc:title"], []string{"The Hobbit"}) || !slices.Equal(opfTags["calibre:series"], []string{"Middle-earth"}) {
		t.Fatalf("unexpected OPF tags: %+v", opfTags)
	}

	xmpBytes, err := BuildXMPPacket(nil, map[string][]string{
		"dc:description":                      {"Morning fog"},
		"dc:subject":                          {"nature", "fog"},
		"lr:hierarchicalSubject":              {"Nature|Weather|Fog"},
		"xmp:Rating":                          {"5"},
		"iptcExt:LocationCreated.CountryName": {"USA"},
		"iptcExt:LocationCreated.City":        {"Seattle"},
	}, WriteOptions{})
	if err != nil {
		t.Fatalf("BuildXMPPacket: %v", err)
	}
	xmpTags, err := ParseXMPPacket(xmpBytes)
	if err != nil {
		t.Fatalf("ParseXMPPacket: %v", err)
	}
	if !slices.Equal(xmpTags["dc:description"], []string{"Morning fog"}) ||
		!slices.Equal(xmpTags["lr:hierarchicalSubject"], []string{"Nature|Weather|Fog"}) ||
		!slices.Equal(xmpTags["iptcExt:LocationCreated.City"], []string{"Seattle"}) {
		t.Fatalf("unexpected XMP tags: %+v", xmpTags)
	}
}

func TestUltraStarCueAndM3URewriters(t *testing.T) {
	usOrig := "#TITLE:Old\n#ARTIST:Old Artist\n#MP3:old.mp3\n#BPM:120\n: 0 4 12 Hel\n* 4 4 14 lo\n- 8\nE\n"
	usOut, err := UpdateUltraStarHeaders([]byte(usOrig), map[string]string{
		"TITLE":    "Café Song",
		"MP3":      "new.mp3",
		"LANGUAGE": "French",
	}, WriteOptions{})
	if err != nil {
		t.Fatalf("UpdateUltraStarHeaders: %v", err)
	}
	s := string(usOut)
	if !strings.Contains(s, "#TITLE:Café Song\n") || !strings.Contains(s, "#MP3:new.mp3\n") || !strings.Contains(s, "#LANGUAGE:French\n") {
		t.Fatalf("UltraStar headers not updated:\n%s", s)
	}
	if !strings.HasSuffix(s, ": 0 4 12 Hel\n* 4 4 14 lo\n- 8\nE\n") {
		t.Fatalf("UltraStar note lines altered:\n%s", s)
	}

	cueOrig := "PERFORMER \"Artist\"\nFILE \"old name.flac\" WAVE\n  TRACK 01 AUDIO\n    INDEX 01 00:00:00\n"
	cueOut, changed := RewriteCueFilePaths([]byte(cueOrig), func(old string) string {
		if old == "old name.flac" {
			return "new name.flac"
		}
		return old
	})
	if !changed || !strings.Contains(string(cueOut), `FILE "new name.flac" WAVE`) {
		t.Fatalf("CUE rewrite failed: changed=%v\n%s", changed, cueOut)
	}

	m3uOrig := "#EXTM3U\n#EXTINF:180,Track 1\n01 - Old.mp3\n"
	m3uOut, changed := RewriteM3UPaths([]byte(m3uOrig), func(old string) string {
		return "01 - New.mp3"
	})
	if !changed || string(m3uOut) != "#EXTM3U\n#EXTINF:180,Track 1\n01 - New.mp3\n" {
		t.Fatalf("M3U rewrite failed: changed=%v\n%s", changed, m3uOut)
	}
}

func buildTestZip(t *testing.T, entries map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func TestSyncMP3GZip(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	defer func() { _ = root.Close() }()

	validCDG := make([]byte, 24*4)
	validZip := buildTestZip(t, map[string][]byte{
		"old-stem.mp3": []byte("mp3-data"),
		"old-stem.cdg": validCDG,
	})
	if err := os.WriteFile(filepath.Join(dir, "Artist - Song.zip"), validZip, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	changed, err := SyncMP3GZip(root, "Artist - Song.zip", WriteOptions{})
	if err != nil || !changed {
		t.Fatalf("SyncMP3GZip: changed=%v err=%v", changed, err)
	}
	// Second run should be a no-op.
	changed2, err := SyncMP3GZip(root, "Artist - Song.zip", WriteOptions{})
	if err != nil || changed2 {
		t.Fatalf("SyncMP3GZip second run: changed=%v err=%v", changed2, err)
	}

	// Verify internal names.
	raw, _ := root.ReadFile("Artist - Song.zip")
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatalf("zip.NewReader: %v", err)
	}
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	if !slices.Contains(names, "Artist - Song.mp3") || !slices.Contains(names, "Artist - Song.cdg") {
		t.Fatalf("unexpected synced zip names: %v", names)
	}

	// Reject nested directory.
	nestedZip := buildTestZip(t, map[string][]byte{
		"sub/song.mp3": []byte("mp3"),
		"sub/song.cdg": validCDG,
	})
	if _, _, err := SyncMP3GZipBytes(nestedZip, "outer"); !errors.Is(err, ErrInvalidMP3GZip) {
		t.Fatalf("expected ErrInvalidMP3GZip for nested dir, got %v", err)
	}

	// Reject invalid .cdg size (not multiple of 24).
	badCDGZip := buildTestZip(t, map[string][]byte{
		"song.mp3": []byte("mp3"),
		"song.cdg": make([]byte, 25),
	})
	if _, _, err := SyncMP3GZipBytes(badCDGZip, "outer"); !errors.Is(err, ErrInvalidMP3GZip) {
		t.Fatalf("expected ErrInvalidMP3GZip for bad cdg size, got %v", err)
	}
}

func TestMKVFFmpegAdapterArgsAndAtomicSwap(t *testing.T) {
	args := BuildMKVRemuxArgs("/in.mkv", "/out.mkv", map[string]string{"title": "Episode 1"})
	joined := strings.Join(args, " ")
	for _, want := range []string{"-protocol_whitelist file", "-map 0", "-c copy", "-map_metadata 0", "-metadata title=Episode 1"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("MKV args missing %q: %s", want, joined)
		}
	}

	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	defer func() { _ = root.Close() }()

	if err := os.WriteFile(filepath.Join(dir, "video.mkv"), []byte("orig-mkv"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	adapter := &MKVAdapter{
		ExecRemux: func(_ context.Context, srcPath, dstPath string, metadata map[string]string) error {
			if metadata["title"] != "New MKV Title" {
				t.Errorf("unexpected metadata: %+v", metadata)
			}
			return os.WriteFile(dstPath, []byte("remuxed-mkv"), 0o600)
		},
	}

	res, err := WriteTags(context.Background(), TagWriteRequest{
		Root:      root,
		RelPath:   "video.mkv",
		Tags:      map[string][]string{"title": {"New MKV Title"}},
		MKVRunner: adapter,
	})
	if err != nil {
		t.Fatalf("WriteTags MKV: %v", err)
	}
	if !res.Changed || res.Format != "mkv" {
		t.Fatalf("unexpected MKV result: %+v", res)
	}
	got, _ := root.ReadFile("video.mkv")
	if string(got) != "remuxed-mkv" {
		t.Fatalf("MKV content = %q, want remuxed-mkv", got)
	}
}
