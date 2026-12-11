package ffmpeg

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestMultiSegmentArgsSnapshot pins the dual-rung command line (CORE-0025):
// one input seek and decode, a split into each rung's scale, then one full
// output per rung with its own encoder, rate control, audio and muxer.
func TestMultiSegmentArgsSnapshot(t *testing.T) {
	got := multiSegmentArgs("/media/film.mkv", []RungOutput{
		{Dir: "/hls/1080p", Rendition: Rendition{Height: 1080, VideoKbps: 8000}},
		{Dir: "/hls/720p", Rendition: Rendition{Height: 720, VideoKbps: 4000}},
	}, 3, 4)
	output := func(label, kbps, bufsize, dir string) []string {
		out := []string{
			"-map", label, "-map", "0:a:0?", "-threads", "4",
			"-c:v", "libx264", "-preset", "veryfast", "-crf", "23", "-sc_threshold", "0", "-pix_fmt", "yuv420p", "-profile:v", "high", "-level:v", "4.2",
			"-force_key_frames", "expr:gte(t,n_forced*4)",
			"-maxrate", kbps, "-bufsize", bufsize,
			"-c:a", "aac", "-ac", "2", "-b:a", "192k", "-maxrate:a", "192k", "-bufsize:a", "768k",
		}
		out = append(out, clientMetadataStripArgs()...)
		return append(out,
			"-output_ts_offset", "12", "-f", "hls", "-hls_time", "4", "-hls_list_size", "0",
			"-hls_segment_type", "fmp4", "-hls_fmp4_init_filename", "init.mp4", "-start_number", "3",
			"-hls_flags", "temp_file+independent_segments",
			"-hls_segment_filename", dir+"/seg%05d.m4s", "--", dir+"/live.m3u8",
		)
	}
	want := []string{
		"-v", "error", "-progress", "pipe:1", "-ss", "12", "-protocol_whitelist", "file", "-i", "/media/film.mkv",
		"-filter_complex", `[0:v:0]split=2[s0][s1];[s0]scale=-2:min(ih\,1080)[v0];[s1]scale=-2:min(ih\,720)[v1]`,
	}
	want = append(want, output("[v0]", "8000k", "16000k", "/hls/1080p")...)
	want = append(want, output("[v1]", "4000k", "8000k", "/hls/720p")...)
	if !slices.Equal(got, want) {
		t.Fatalf("dual-rung argv changed:\n got %q\nwant %q", got, want)
	}
}

// TestMultiRungGraphRunsSharedFiltersOnce keeps the filters both rungs share
// (here the deinterlace) ahead of the split, so they run once.
func TestMultiRungGraphRunsSharedFiltersOnce(t *testing.T) {
	selected := 1
	graph := multiRungGraph([]RungOutput{
		{Rendition: Rendition{Height: 720, FieldOrder: "tt", AudioStreamIndex: &selected}},
		{Rendition: Rendition{Height: 480, FieldOrder: "tt", AudioStreamIndex: &selected}},
	})
	want := `[0:v:0]yadif=deint=interlaced,split=2[s0][s1];[s0]scale=-2:min(ih\,720)[v0];[s1]scale=-2:min(ih\,480)[v1]`
	if graph != want {
		t.Fatalf("graph = %q, want %q", graph, want)
	}
	// A rung with nothing of its own after the split passes frames through.
	if graph := multiRungGraph([]RungOutput{{Rendition: Rendition{Height: 720}}, {Rendition: Rendition{}}}); !strings.HasSuffix(graph, ";[s1]null[v1]") {
		t.Fatalf("source-size rung graph = %q, want a null tail", graph)
	}
}

// TestStartHLSSegmentsMultiRefusesUnshareableRenditions refuses, before any
// spawn, the shapes one decode cannot fan out, so the caller falls back to a
// single-rung process.
func TestStartHLSSegmentsMultiRefusesUnshareableRenditions(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "film.mkv")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	dirA, dirB := filepath.Join(root, "720p"), filepath.Join(root, "480p")
	base := Rendition{Height: 480, VideoKbps: 1500}
	for name, other := range map[string]Rendition{
		"copy video": {CopyVideo: true},
		"audio only": {AudioOnly: true},
		"burn-in":    base.WithBurnSubtitle(3),
		"composed":   base.WithComposedPicture(ComposedPicture{GraphicsPath: "/art.png"}),
		"adjusted":   base.WithAudioAdjust(AudioAdjust{PitchSemitones: 2}),
	} {
		_, err := New().StartHLSSegmentsMulti(context.Background(), src, []RungOutput{
			{Dir: dirA, Rendition: Rendition{Height: 720, VideoKbps: 4000}},
			{Dir: dirB, Rendition: other},
		}, 0, 4)
		if !errors.Is(err, ErrMultiRungUnsupported) {
			t.Fatalf("%s: err = %v, want ErrMultiRungUnsupported", name, err)
		}
	}
	three := []RungOutput{{Dir: dirA, Rendition: base}, {Dir: dirB, Rendition: base}, {Dir: filepath.Join(root, "360p"), Rendition: base}}
	if _, err := New().StartHLSSegmentsMulti(context.Background(), src, three, 0, 4); err == nil || errors.Is(err, ErrMultiRungUnsupported) {
		t.Fatalf("three rungs: err = %v, want a count error", err)
	}
	same := []RungOutput{{Dir: dirA, Rendition: base}, {Dir: dirA, Rendition: base}}
	if _, err := New().StartHLSSegmentsMulti(context.Background(), src, same, 0, 4); err == nil {
		t.Fatal("one directory for both rungs was accepted")
	}
}

// TestStartHLSSegmentsMultiRealEncode runs the dual-rung command through
// FFmpeg: one process writes both rungs from the requested segment, each at
// its own height, with audio in both.
func TestStartHLSSegmentsMultiRealEncode(t *testing.T) {
	requireSegmentFFmpeg(t)
	root := t.TempDir()
	src := filepath.Join(root, "film.mkv")
	synthesizeSegmentSource(t, src,
		"-f", "lavfi", "-i", "testsrc=size=320x240:rate=25:duration=8",
		"-f", "lavfi", "-i", "anullsrc=r=48000:cl=stereo",
		"-t", "8", "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-c:a", "aac")
	dirs := []string{filepath.Join(root, "240p"), filepath.Join(root, "120p")}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	proc, err := New().StartHLSSegmentsMulti(context.Background(), src, []RungOutput{
		{Dir: dirs[0], Rendition: Rendition{Height: 240, VideoKbps: 800}},
		{Dir: dirs[1], Rendition: Rendition{Height: 120, VideoKbps: 300}},
	}, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := proc.Wait(); err != nil {
		t.Fatalf("encode: %v\n%s", err, proc.StderrTail())
	}
	for i, height := range []string{"height=240", "height=120"} {
		for _, name := range []string{"init.mp4", "seg00001.m4s", "seg00003.m4s"} {
			if _, err := os.Stat(filepath.Join(dirs[i], name)); err != nil {
				t.Fatalf("%s: %v", filepath.Base(dirs[i]), err)
			}
		}
		if _, err := os.Stat(filepath.Join(dirs[i], "seg00000.m4s")); err == nil {
			t.Fatalf("%s: segment 0 written by an encode that started at 1", filepath.Base(dirs[i]))
		}
		probe := probeSegmentStreams(t, filepath.Join(dirs[i], "live.m3u8"), "stream=codec_type,height")
		if !strings.Contains(probe, height) || !strings.Contains(probe, "codec_type=audio") {
			t.Fatalf("%s streams:\n%s", filepath.Base(dirs[i]), probe)
		}
	}
}
