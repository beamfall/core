package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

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

// TestMKVPartNumberRoundTrip writes the part number of a real file, reads it
// back and undoes the write as the store does: from the prior tags, under the
// key the caller wrote.
func TestMKVPartNumberRoundTrip(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if out, err := exec.Command(ffmpegPath, "-v", "error", "-f", "lavfi", "-i", "sine=d=0.5", "-c:a", "flac", // #nosec G204 -- test fixture
		"-metadata", "title=Old Title", "-metadata", "PART_NUMBER=3", "-metadata", "director=Bo",
		filepath.Join(dir, "a.mkv")).CombinedOutput(); err != nil {
		t.Fatalf("encode: %v: %s", err, out)
	}
	check := func(want map[string]string) {
		t.Helper()
		tags, _, err := tagwrite.ReadTags(root, "a.mkv")
		if err != nil {
			t.Fatal(err)
		}
		for key, value := range want {
			if got := strings.Join(tags[key], "|"); got != value {
				t.Errorf("%s = %q, want %q (all: %v)", key, got, value, tags)
			}
		}
	}
	old := map[string]string{"TITLE": "Old Title", "PART_NUMBER": "3", "DIRECTOR": "Bo"}
	check(old)
	write := func(tags map[string][]string, opts tagwrite.WriteOptions) *tagwrite.TagWriteResult {
		t.Helper()
		// io:ffmpeg-remux-metadata
		res, err := tagwrite.WriteTags(context.Background(), tagwrite.TagWriteRequest{Root: root, RelPath: "a.mkv", Tags: tags, Options: opts})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	updates := map[string][]string{"PART_NUMBER": {"4"}, "DIRECTOR": {"Cy"}, "TITLE": {"New"}}
	res := write(updates, tagwrite.WriteOptions{})
	check(map[string]string{"TITLE": "New", "PART_NUMBER": "4", "DIRECTOR": "Cy"})
	restore := map[string][]string{}
	for key := range updates {
		restore[key] = nil
		for prior, vals := range res.Prior.Tags {
			if strings.EqualFold(prior, key) {
				restore[key] = vals
			}
		}
	}
	write(restore, tagwrite.WriteOptions{AllowClear: true})
	check(old)

	// Older journals have the names in lower case.
	write(updates, tagwrite.WriteOptions{})
	write(map[string][]string{"director": {"Bo"}, "part_number": {"3"}, "title": {"Old Title"}}, tagwrite.WriteOptions{AllowClear: true})
	check(old)
}

// TestWriteMKVTagsRefusesWhatFFmpegLoses: a remux keeps the picture metadata of
// a file, and where FFmpeg would drop or change something the file stays as it is.
func TestWriteMKVTagsRefusesWhatFFmpegLoses(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	cover := filepath.Join(dir, "cover.jpg")
	if out, err := exec.Command(ffmpegPath, "-v", "error", "-f", "lavfi", "-i", "testsrc=s=64x64:d=1", "-frames:v", "1", "-update", "1", cover).CombinedOutput(); err != nil { // #nosec G204 -- test fixture
		t.Fatalf("cover: %v: %s", err, out)
	}
	subtitles, chapters := filepath.Join(dir, "in.srt"), filepath.Join(dir, "in.txt")
	if err := errors.Join(os.WriteFile(subtitles, []byte("1\n00:00:00,000 --> 00:00:00,400\nBonjour\n"), 0o600),
		os.WriteFile(chapters, []byte(";FFMETADATA1\n[CHAPTER]\nTIMEBASE=1/1000\nSTART=0\nEND=500\ntitle=Opening\n"), 0o600)); err != nil {
		t.Fatal(err)
	}
	sound := []string{"-f", "lavfi", "-i", "sine=d=0.5", "-map", "0", "-map", "1", "-map", "1", "-c:v", "mpeg4", "-c:a", "flac"}
	for name, tc := range map[string]struct {
		args    []string
		edit    func([]byte) []byte
		kept    []byte
		refused bool
	}{
		"several tracks and tags": {args: append(sound, "-metadata", "artist=A", "-metadata", "comment-fre=B", "-metadata:s:a:0", "title=Dub")},
		"HDR metadata": {args: []string{"-map", "0", "-pix_fmt", "yuv420p10le", "-c:v", "libx265", "-x265-params",
			"log-level=none:hdr10=1:colorprim=bt2020:transfer=smpte2084:colormatrix=bt2020nc:max-cll=1000,400:master-display=G(13250,34500)B(7500,3000)R(34000,16000)WP(15635,16450)L(10000000,50)"}},
		"cover":            {args: []string{"-map", "0", "-c:v", "mpeg4", "-attach", cover, "-metadata:s:t", "mimetype=image/jpeg"}, refused: true},
		"no default sound": {args: append(sound, "-disposition:a:0", "forced", "-disposition:a:1", "0")},
		"no default subtitles": {args: []string{"-i", subtitles, "-map", "0", "-map", "1", "-map", "1", "-c:v", "mpeg4", "-c:s", "srt",
			"-disposition:v", "default", "-disposition:s:0", "0", "-disposition:s:1", "0"}},
		"chapter language": {args: []string{"-i", chapters, "-map", "0", "-c:v", "mpeg4"}, edit: func(b []byte) []byte {
			return bytes.Replace(b, []byte("\x43\x7c\x83und"), []byte("\x43\x7c\x83fre"), 1)
		}, kept: []byte("\x43\x7c\x83fre")},
		"BCP 47 language": {args: []string{"-map", "0", "-c:v", "mpeg4", "-metadata:s:v", "language=fre"}, refused: true, edit: func(b []byte) []byte {
			return bytes.Replace(b, []byte("\x22\xb5\x9c\x83fre"), []byte("\x22\xb5\x9d\x83fre"), 1)
		}},
		"two values of one name": {args: []string{"-map", "0", "-c:v", "mpeg4", "-metadata", "ARTIST1=A", "-metadata", "ARTIST2=B"}, refused: true,
			edit: func(b []byte) []byte {
				return bytes.ReplaceAll(bytes.ReplaceAll(b, []byte("ARTIST1"), []byte("ARTISTS")), []byte("ARTIST2"), []byte("ARTISTS"))
			}},
	} {
		t.Run(name, func(t *testing.T) {
			file := filepath.Join(dir, "a.mkv")
			args := append([]string{"-y", "-v", "error", "-f", "lavfi", "-i", "testsrc=s=64x64:d=0.5:r=10"}, tc.args...)
			if out, err := exec.Command(ffmpegPath, append(args, "-write_crc32", "0", file)...).CombinedOutput(); err != nil { // #nosec G204 -- test fixture
				if name == "HDR metadata" {
					t.Skipf("no HDR encoder: %s", out)
				}
				t.Fatalf("encode: %v: %s", err, out)
			}
			before, err := root.ReadFile("a.mkv")
			if err != nil {
				t.Fatal(err)
			}
			if tc.edit != nil {
				edited := tc.edit(before)
				if bytes.Equal(edited, before) {
					t.Fatal("the fixture has nothing to edit")
				}
				before = edited
				if err := os.WriteFile(file, before, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			// io:ffmpeg-remux-metadata
			_, err = tagwrite.WriteTags(context.Background(), tagwrite.TagWriteRequest{Root: root, RelPath: "a.mkv", Tags: map[string][]string{"title": {"New"}}})
			if refused := errors.Is(err, tagwrite.ErrMutationRefused); refused != tc.refused || err != nil && !refused {
				t.Fatalf("WriteTags = %v, want a refusal: %t", err, tc.refused)
			}
			after, readErr := root.ReadFile("a.mkv")
			if readErr != nil || tc.refused != bytes.Equal(before, after) {
				t.Errorf("the file is unchanged: %t, read %v", bytes.Equal(before, after), readErr)
			}
			uid := before[bytes.Index(before, []byte("\x73\xa4\x90")):][:19]
			if !bytes.Contains(after, uid) || !bytes.Contains(after, tc.kept) {
				t.Errorf("the UID %x or %q is gone", uid, tc.kept)
			}
		})
	}
}

// TestWriteMP4TagsKeepsFragmentsPlayable grows the moov atom of a fragmented
// file whose fragments and random access index hold absolute file offsets.
func TestWriteMP4TagsKeepsFragmentsPlayable(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "a.mp4")
	if out, err := exec.Command(ffmpegPath, "-v", "error", "-f", "lavfi", "-i", "testsrc=s=64x64:d=2:r=10", "-f", "lavfi", "-i", "sine=d=2", // #nosec G204 -- test fixture
		"-c:v", "mpeg4", "-g", "5", "-c:a", "aac", "-movflags", "frag_keyframe+empty_moov", file).CombinedOutput(); err != nil {
		t.Fatalf("encode: %v: %s", err, out)
	}
	decode := func(args ...string) string {
		t.Helper()
		args = append(append([]string{"-v", "error", "-xerror"}, args...), "-i", file, "-map", "0", "-f", "framemd5", "-")
		out, err := exec.Command(ffmpegPath, args...).CombinedOutput() // #nosec G204 -- test fixture
		if err != nil {
			t.Fatalf("decode: %v: %s", err, out)
		}
		return string(out)
	}
	before, seekedBefore := decode(), decode("-ss", "1")
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if _, err := tagwrite.WriteTags(context.Background(), tagwrite.TagWriteRequest{Root: root, RelPath: "a.mp4", Tags: map[string][]string{"\xa9nam": {strings.Repeat("A longer title ", 20)}}}); err != nil {
		t.Fatal(err)
	}
	if after := decode(); after != before {
		t.Errorf("decoded frames changed:\n%.600s\nwant:\n%.600s", after, before)
	}
	if after := decode("-ss", "1"); after != seekedBefore {
		t.Errorf("frames after a seek changed")
	}
}

// TestOrdinaryMKVFilesTakeTags writes a title into the kinds of file that people
// have, and puts the old one back.
func TestOrdinaryMKVFilesTakeTags(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	in := func(name string) string { return filepath.Join(dir, name) }
	for name, text := range map[string]string{
		"in.srt": "1\n00:00:00,100 --> 00:00:00,900\nBonjour\n\n2\n00:00:01,000 --> 00:00:01,500\nSalut\n",
		"in.txt": ";FFMETADATA1\n[CHAPTER]\nTIMEBASE=1/1000\nSTART=0\nEND=500\ntitle=Opening\n[CHAPTER]\nTIMEBASE=1/1000\nSTART=500\nEND=2000\ntitle=Credits\n",
		"in.ttf": "not much of a font",
	} {
		if err := os.WriteFile(in(name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	video := []string{"-f", "lavfi", "-i", "testsrc=s=64x48:d=2:r=24000/1001"}
	sound := []string{"-f", "lavfi", "-i", "sine=d=2:r=48000"}
	both := append(append([]string{}, video...), sound...)
	with := func(first []string, more ...string) []string { return append(append([]string{}, first...), more...) }
	for name, args := range map[string][]string{
		"h264 aac srt chapters.mkv": with(both, "-i", in("in.srt"), "-i", in("in.txt"), "-map", "0", "-map", "1", "-map", "2", "-map_chapters", "3", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-c:s", "srt", "-metadata:s:a:0", "language=fre", "-metadata:s:a:0", "title=Dub"),
		"h264 starting late.mkv":    with(both, "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-output_ts_offset", "3"),
		"h265 opus ass font.mkv":    with(both, "-i", in("in.srt"), "-map", "0", "-map", "1", "-map", "2", "-c:v", "libx265", "-x265-params", "log-level=none", "-c:a", "libopus", "-c:s", "ass", "-attach", in("in.ttf"), "-metadata:s:t", "mimetype=font/ttf", "-metadata:s:t", "filename=a.ttf"),
		"wide h264 ac3.mkv":         with(both, "-c:v", "libx264", "-pix_fmt", "yuv420p", "-aspect", "16:9", "-c:a", "ac3"),
		"interlaced mpeg2 mp3.mkv":  with(both, "-c:v", "mpeg2video", "-r", "25", "-flags", "+ildct+ilme", "-c:a", "libmp3lame"),
		"dts pcm.mkv":               with(both, "-map", "0", "-map", "1", "-map", "1", "-c:v", "mpeg4", "-c:a:0", "dca", "-strict", "-2", "-c:a:1", "pcm_s24le"),
		"vp9 opus.webm":             with(both, "-c:v", "libvpx-vp9", "-c:a", "libopus"),
		"vp8 opus vtt.webm":         with(both, "-i", in("in.srt"), "-map", "0", "-map", "1", "-map", "2", "-c:v", "libvpx", "-c:a", "libopus", "-c:s", "webvtt"),
		"vp9 with alpha.webm":       with(video, "-vf", "format=yuva420p", "-c:v", "libvpx-vp9"),
		"av1.mkv":                   with(video, "-c:v", "libsvtav1"),
		"flac.mka":                  with(sound, "-c:a", "flac", "-metadata", "artist=Ada"),
		"subtitles.mks":             {"-i", in("in.srt"), "-c:s", "srt", "-f", "matroska"},
		"live.mkv":                  with(both, "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-live", "1"),
		"dated.mkv":                 with(sound, "-c:a", "aac", "-metadata", "creation_time=2020-01-02T03:04:05Z"),
	} {
		t.Run(name, func(t *testing.T) {
			if out, err := exec.Command(ffmpegPath, append(append([]string{"-y", "-v", "error"}, args...), "-t", "2", in(name))...).CombinedOutput(); err != nil { // #nosec G204 -- test fixture
				t.Skipf("encode: %v: %.300s", err, out)
			}
			for _, tags := range []map[string][]string{{"title": {"New"}}, {"title": nil}} {
				// io:ffmpeg-remux-metadata
				_, err := tagwrite.WriteTags(context.Background(), tagwrite.TagWriteRequest{Root: root, RelPath: name, Tags: tags, Options: tagwrite.WriteOptions{AllowClear: true}})
				if strings.Contains(name, "mpeg2") && errors.Is(err, tagwrite.ErrMutationRefused) {
					continue // FFmpeg drops the codec data of the track.
				}
				if err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

// addMKVTags adds a Tags element in front of the first cluster of a live file,
// which names no size or place that this would change.
func addMKVTags(t *testing.T, file []byte, groups ...string) []byte {
	t.Helper()
	element := func(id string, body string) string {
		return id + string(binary.BigEndian.AppendUint32(nil, 0x10000000|uint32(len(body)))) + body //nolint:gosec // G115: small test fixture.
	}
	var body strings.Builder
	for _, group := range groups {
		var tags strings.Builder
		for tag := range strings.SplitSeq(group, ";") {
			name, value, _ := strings.Cut(tag, "=")
			tags.WriteString(element("\x67\xC8", element("\x45\xA3", name)+element("\x44\x87", value)))
		}
		body.WriteString(element("\x73\x73", tags.String()))
	}
	head, media, ok := bytes.Cut(file, []byte("\x1F\x43\xB6\x75"))
	if !ok {
		t.Fatal("no cluster")
	}
	return slices.Concat(head, []byte(element("\x12\x54\xC3\x67", body.String())), []byte("\x1F\x43\xB6\x75"), media)
}

// TestWriteMKVTagsNeedsAnUndo: FFmpeg reads one of several values, and an undo can
// put back only that. It also takes minutes for a small file full of tags.
func TestWriteMKVTagsNeedsAnUndo(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	made := filepath.Join(dir, "made.mkv")
	if out, err := exec.Command(ffmpegPath, "-v", "error", "-f", "lavfi", "-i", "sine=d=0.2", "-c:a", "flac", "-metadata", "title=Old", "-live", "1", made).CombinedOutput(); err != nil { // #nosec G204 -- test fixture
		t.Fatalf("encode: %v: %s", err, out)
	}
	file, err := root.ReadFile("made.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tagwrite.WriteTags(t.Context(), tagwrite.TagWriteRequest{Root: root, RelPath: "made.mkv", Tags: map[string][]string{"performer": {"Bo"}}}); !errors.Is(err, tagwrite.ErrMutationRefused) {
		t.Errorf("a tag that FFmpeg renames: %v", err)
	}
	many := make([]string, 10_000)
	for i := range many {
		many[i] = fmt.Sprintf("NAME%d=x", i)
	}
	full := make([]string, 200) // near the most that a write accepts
	for i := range full {
		full[i] = strings.TrimSuffix(strings.Repeat(fmt.Sprintf("NAME%d-N=x;", i), 20), ";")
		for n := range 20 {
			full[i] = strings.Replace(full[i], "-N=", fmt.Sprintf("-%d=", n), 1)
		}
	}
	for name, tc := range map[string]struct {
		tags    []string
		refused bool
		prior   map[string]string
	}{
		"one value each": {tags: []string{"GENRE=Drama;PART_NUMBER=3", "SUBJECT=Keep"},
			prior: map[string]string{"title": "Old", "genre": "Drama", "part_number": "3"}},
		"no value":       {tags: []string{"SUBJECT=Keep"}, prior: map[string]string{"title": "Old"}},
		"two genres":     {tags: []string{"GENRE=Drama;GENRE=Crime"}, refused: true},
		"another title":  {tags: []string{"TITLE=Older"}, refused: true},
		"the same title": {tags: []string{"TITLE=Old"}, prior: map[string]string{"title": "Old"}},
		"renamed":        {tags: []string{"TRACK=3"}, refused: true},
		"many tags":      {tags: many, refused: true},
		"full":           {tags: full, prior: map[string]string{"title": "Old"}},
	} {
		data := addMKVTags(t, file, tc.tags...)
		if err := root.WriteFile("a.mkv", data, 0o600); err != nil {
			t.Fatal(err)
		}
		updates := map[string][]string{"title": {"New"}, "genre": {"Noir"}, "part_number": {"4"}}
		write := func(tags map[string][]string) (*tagwrite.TagWriteResult, map[string][]string, error) {
			start := time.Now()
			res, err := tagwrite.WriteTags(t.Context(), tagwrite.TagWriteRequest{Root: root, RelPath: "a.mkv", Tags: tags, Options: tagwrite.WriteOptions{AllowClear: true}})
			if took := time.Since(start); took > 20*time.Second {
				t.Errorf("%s: took %v", name, took)
			} else {
				t.Logf("%s: took %v", name, took)
			}
			if err != nil {
				return nil, nil, err
			}
			is, _, err := tagwrite.ReadTags(root, "a.mkv")
			return res, is, err
		}
		was, _, err := tagwrite.ReadTags(root, "a.mkv")
		if err != nil {
			t.Fatal(name, err)
		}
		res, is, err := write(updates)
		if tc.refused {
			if got, _ := root.ReadFile("a.mkv"); !errors.Is(err, tagwrite.ErrMutationRefused) || !bytes.Equal(got, data) {
				t.Errorf("%s: %v, unchanged %t", name, err, bytes.Equal(got, data))
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		restore := map[string][]string{}
		for key := range updates {
			restore[key] = res.Prior.Tags[key]
			if got := strings.Join(restore[key], "|"); got != tc.prior[key] {
				t.Errorf("%s: %s was %q, want %q", name, key, got, tc.prior[key])
			}
		}
		if reflect.DeepEqual(is, was) {
			t.Errorf("%s: nothing changed", name)
		}
		if _, is, err = write(restore); err != nil || !reflect.DeepEqual(is, was) {
			t.Errorf("%s: undone to %.300q, want %.300q, %v", name, fmt.Sprint(is), fmt.Sprint(was), err)
		}
	}
}
