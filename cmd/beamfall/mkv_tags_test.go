package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/tagwrite"
)

type mkvProbe struct {
	Streams []struct {
		CodecType string            `json:"codec_type"`
		Tags      map[string]string `json:"tags"`
	} `json:"streams"`
	Chapters []struct {
		Tags map[string]string `json:"tags"`
	} `json:"chapters"`
	Format struct {
		Tags map[string]string `json:"tags"`
	} `json:"format"`
}

// TestWriteMKVTagsWithRealFFmpeg runs the real remux through the confinement
// shim, which only this package's test binary provides: the requested tag
// changes, and every stream packet, chapter, language and other tag survives.
func TestWriteMKVTagsWithRealFFmpeg(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	ffprobePath, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe not installed")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "film.mkv")
	subtitles := filepath.Join(dir, "in.srt")
	chapters := filepath.Join(dir, "in.txt")
	for path, text := range map[string]string{
		subtitles: "1\n00:00:00,000 --> 00:00:00,400\nBonjour\n",
		chapters:  ";FFMETADATA1\n[CHAPTER]\nTIMEBASE=1/1000\nSTART=0\nEND=500\ntitle=Opening\n",
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command(ffmpegPath, "-v", "error", // #nosec G204 -- test fixture
		"-f", "lavfi", "-i", "testsrc=s=64x64:d=0.5:r=10", "-f", "lavfi", "-i", "sine=d=0.5", "-i", subtitles, "-i", chapters,
		"-map", "0", "-map", "1", "-map", "1", "-map", "2", "-map_metadata", "3", "-map_chapters", "3",
		"-c:v", "mpeg4", "-c:a", "flac", "-c:s", "srt",
		"-metadata", "title=Old Title", "-metadata", "comment=Keep me",
		"-metadata:s:a:0", "language=eng", "-metadata:s:a:1", "language=fre", "-metadata:s:s:0", "language=fre",
		file).CombinedOutput(); err != nil {
		t.Fatalf("encode: %v: %s", err, out)
	}
	probe := func() (got mkvProbe, packets string) {
		t.Helper()
		out, err := exec.Command(ffprobePath, "-v", "error", "-show_format", "-show_streams", "-show_chapters", "-of", "json", file).Output() // #nosec G204 -- test fixture
		if err != nil {
			t.Fatalf("ffprobe: %v", err)
		}
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatal(err)
		}
		hash, err := exec.Command(ffmpegPath, "-v", "error", "-i", file, "-map", "0", "-c", "copy", "-f", "streamhash", "-").Output() // #nosec G204 -- test fixture
		if err != nil {
			t.Fatalf("streamhash: %v", err)
		}
		// Each stream line is index, type, hash ("0,v,SHA256=..." or, from newer
		// FFmpeg, "0, size, ..."); header lines describe the muxer.
		var lines strings.Builder
		for line := range strings.Lines(string(hash)) {
			if !strings.HasPrefix(line, "#") {
				lines.WriteString(line)
			}
		}
		return got, lines.String()
	}
	before, packetsBefore := probe()
	if len(before.Streams) != 4 || len(before.Chapters) != 1 || strings.Count(packetsBefore, "\n") != 4 {
		t.Fatalf("fixture = %+v, packets %q", before, packetsBefore)
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	// io:ffmpeg-remux-metadata
	res, err := tagwrite.WriteTags(context.Background(), tagwrite.TagWriteRequest{Root: root, RelPath: "film.mkv", Tags: map[string][]string{"title": {"Été 1959"}}})
	if err != nil {
		t.Fatalf("WriteTags: %v", err)
	}
	if !res.Changed || len(res.Prior.Tags["title"]) != 1 || res.Prior.Tags["title"][0] != "Old Title" {
		t.Errorf("result = %+v, prior = %+v", res, res.Prior)
	}

	after, packetsAfter := probe()
	if packetsAfter != packetsBefore {
		t.Errorf("stream packets changed:\n%s\nwant:\n%s", packetsAfter, packetsBefore)
	}
	tag := func(tags map[string]string, name string) string {
		for key, value := range tags {
			if strings.EqualFold(key, name) {
				return value
			}
		}
		return ""
	}
	if got := tag(after.Format.Tags, "title"); got != "Été 1959" {
		t.Errorf("title = %q", got)
	}
	if got := tag(after.Format.Tags, "comment"); got != "Keep me" {
		t.Errorf("comment = %q, want it kept", got)
	}
	if len(after.Chapters) != 1 || tag(after.Chapters[0].Tags, "title") != "Opening" {
		t.Errorf("chapters = %+v", after.Chapters)
	}
	if len(after.Streams) != len(before.Streams) {
		t.Fatalf("streams = %+v", after.Streams)
	}
	for i, stream := range after.Streams {
		want := before.Streams[i]
		if stream.CodecType != want.CodecType || tag(stream.Tags, "language") != tag(want.Tags, "language") {
			t.Errorf("stream %d = %+v, want %+v", i, stream, want)
		}
	}
}
