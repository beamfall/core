package ffmpeg

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestMultiSegmentArgsSnapshot pins the dual-rung command line (CORE-0025):
// one input seek and decode, a split into each rung's scale, then one full
// output per rung with its own encoder, rate control, audio and muxer.
func TestMultiSegmentArgsSnapshot(t *testing.T) {
	first := uploadOutput{base: "unix:/run/bfo-a", unixDir: "/run/bfo-a"}
	pair := uploadOutput{base: "unix:/run/bfo-a/pair", unixDir: "/run/bfo-a/pair"}
	got := multiSegmentArgs("/media/film.mkv", []Rendition{
		{Height: 1080, VideoKbps: 8000, SourceVideoCodec: "h264", SourceVideoBitDepth: 8},
		{Height: 720, VideoKbps: 4000, SourceVideoCodec: "h264", SourceVideoBitDepth: 8},
	}, [][]string{first.segmentOutputArgs(), pair.segmentOutputArgs()}, 3, 4)
	output := func(label, kbps, bufsize, dir string) []string {
		out := []string{
			"-map", label, "-map", "0:a:0?", "-threads", encodeThreads(""),
			"-c:v", "libx264", "-preset", "veryfast", "-crf", "23", "-sc_threshold", "0", "-pix_fmt", "yuv420p", "-profile:v", "high", "-level:v", "4.2", "-a53cc", "0",
			"-force_key_frames", "expr:gte(t,n_forced*4)",
			"-maxrate", kbps, "-bufsize", bufsize,
			"-c:a", "aac", "-ac", "2", "-b:a", "192k", "-maxrate:a", "192k", "-bufsize:a", "768k",
		}
		out = append(out, clientMetadataStripArgs()...)
		return append(out,
			"-output_ts_offset", "12", "-f", "hls", "-hls_time", "4", "-hls_list_size", "0",
			"-hls_segment_type", "fmp4", "-hls_segment_options", "movflags=+frag_discont",
			"-hls_fmp4_init_filename", "init.mp4", "-start_number", "3",
			"-protocol_whitelist", "unix", "-hls_flags", "independent_segments",
			"-hls_segment_filename", dir+"/seg%05d.m4s", "--", dir+"/live.m3u8",
		)
	}
	want := []string{
		"-v", "error", "-progress", "pipe:1", "-ss", "12",
		"-format_whitelist", productionFormatAllowlist, "-protocol_whitelist", "file",
		"-i", "/media/film.mkv",
		"-filter_complex", `[0:v:0]split=2[s0][s1];[s0]scale=-2:min(ih\,1080)[v0];[s1]scale=-2:min(ih\,720)[v1]`,
	}
	if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
		want = slices.Insert(want, slices.Index(want, "-i"), "-filter_complex_threads", "2")
	}
	want = append(want, output("[v0]", "8000k", "16000k", "unix:/run/bfo-a")...)
	want = append(want, output("[v1]", "4000k", "8000k", "unix:/run/bfo-a/pair")...)
	if !slices.Equal(got, want) {
		t.Fatalf("dual-rung argv changed:\n got %q\nwant %q", got, want)
	}
}

// TestMultiRungGraphRunsSharedFiltersOnce keeps the filters both rungs share
// (here the deinterlace) ahead of the split, so they run once.
func TestMultiRungGraphRunsSharedFiltersOnce(t *testing.T) {
	selected := 1
	graph := multiRungGraph([]Rendition{
		{Height: 720, FieldOrder: "tt", AudioStreamIndex: &selected},
		{Height: 480, FieldOrder: "tt", AudioStreamIndex: &selected},
	})
	want := `[0:v:0]yadif=deint=interlaced,split=2[s0][s1];[s0]scale=-2:min(ih\,720)[v0];[s1]scale=-2:min(ih\,480)[v1]`
	if graph != want {
		t.Fatalf("graph = %q, want %q", graph, want)
	}
	// An anamorphic source is squared once, ahead of the split, and each rung
	// keeps that aspect under its own height cap (CORE-0410).
	anamorphic := multiRungGraph([]Rendition{
		{Height: 720, SampleAspectRatio: "32:27", AudioStreamIndex: &selected},
		{Height: 480, SampleAspectRatio: "32:27", AudioStreamIndex: &selected},
	})
	wantAnamorphic := `[0:v:0]scale=trunc(iw*sar/2)*2:ih,split=2[s0][s1];[s0]scale=-2:min(ih\,720),setsar=1[v0];[s1]scale=-2:min(ih\,480),setsar=1[v1]`
	if anamorphic != wantAnamorphic {
		t.Fatalf("anamorphic graph = %q, want %q", anamorphic, wantAnamorphic)
	}
	// A rung with nothing of its own after the split passes frames through.
	if graph := multiRungGraph([]Rendition{{Height: 720}, {}}); !strings.HasSuffix(graph, ";[s1]null[v1]") {
		t.Fatalf("source-size rung graph = %q, want a null tail", graph)
	}
}

// TestStartUploadedHLSSegmentsMultiRefusesUnshareableRenditions refuses,
// before any spawn, the shapes one decode cannot fan out, so the caller falls
// back to a single-rung process. SharesEncode gives the same answer up front.
func TestStartUploadedHLSSegmentsMultiRefusesUnshareableRenditions(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "film.mkv")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	first := UploadedLiveEndpoint{Output: "unix:/tmp/bfo-a"}
	pair := UploadedLiveEndpoint{Output: "unix:/tmp/bfo-a/pair"}
	top := Rendition{Height: 720, VideoKbps: 4000}
	base := Rendition{Height: 480, VideoKbps: 1500}
	for name, other := range map[string]Rendition{
		"copy video": {CopyVideo: true},
		"audio only": {AudioOnly: true},
		"burn-in":    base.WithBurnSubtitle(3),
		"composed":   base.WithComposedPicture(ComposedPicture{GraphicsPath: "/art.png"}),
		"adjusted":   base.WithAudioAdjust(AudioAdjust{PitchSemitones: 2}),
	} {
		if New().SharesEncode(context.Background(), src, []Rendition{top, other}) {
			t.Fatalf("%s: SharesEncode = true", name)
		}
		_, err := New().StartUploadedHLSSegmentsMulti(context.Background(), src, []UploadedRungOutput{
			{Endpoint: first, Rendition: top},
			{Endpoint: pair, Rendition: other},
		}, 0, 4)
		if !errors.Is(err, ErrMultiRungUnsupported) {
			t.Fatalf("%s: err = %v, want ErrMultiRungUnsupported", name, err)
		}
	}
	if !New().SharesEncode(context.Background(), src, []Rendition{top, base}) {
		t.Fatal("SharesEncode refused two plain software rungs")
	}
	three := []UploadedRungOutput{{Endpoint: first, Rendition: base}, {Endpoint: pair, Rendition: base}, {Endpoint: pair, Rendition: base}}
	if _, err := New().StartUploadedHLSSegmentsMulti(context.Background(), src, three, 0, 4); err == nil || errors.Is(err, ErrMultiRungUnsupported) {
		t.Fatalf("three rungs: err = %v, want a count error", err)
	}
}

// TestStartUploadedHLSSegmentsMultiRefusesLayout: an uploaded multi-rung
// encode keeps the single-rung confinement, so every output is a Unix socket
// directory and the second sits directly inside the first.
func TestStartUploadedHLSSegmentsMultiRefusesLayout(t *testing.T) {
	src := filepath.Join(t.TempDir(), "film.mkv")
	rendition := Rendition{Height: 240, VideoKbps: 800}
	cases := map[string][2]string{
		"http output":       {"unix:/tmp/bfo-a", "http://127.0.0.1:9/tok/out"},
		"sibling directory": {"unix:/tmp/bfo-a", "unix:/tmp/bfo-b"},
		"grandchild":        {"unix:/tmp/bfo-a", "unix:/tmp/bfo-a/x/pair"},
	}
	for label, outs := range cases {
		t.Run(label, func(t *testing.T) {
			_, err := New().StartUploadedHLSSegmentsMulti(context.Background(), src, []UploadedRungOutput{
				{Endpoint: UploadedLiveEndpoint{Output: outs[0]}, Rendition: rendition},
				{Endpoint: UploadedLiveEndpoint{Output: outs[1]}, Rendition: Rendition{Height: 120, VideoKbps: 300}},
			}, 0, 4)
			if err == nil {
				t.Fatal("layout accepted")
			}
		})
	}
	_, err := New().StartUploadedHLSSegmentsMulti(context.Background(), src, []UploadedRungOutput{
		{Endpoint: UploadedLiveEndpoint{Output: "unix:/tmp/bfo-a"}, Rendition: Rendition{Height: 240, CopyVideo: true}},
		{Endpoint: UploadedLiveEndpoint{Output: "unix:/tmp/bfo-a/pair"}, Rendition: rendition},
	}, 0, 4)
	if !errors.Is(err, ErrMultiRungUnsupported) {
		t.Fatalf("copied video = %v, want ErrMultiRungUnsupported", err)
	}
}

// TestStartUploadedHLSSegmentsMultiRealEncode runs one decode into two rungs,
// the second rung's socket directory nested in the first's, and probes each
// rung's uploaded playlist.
//
// io:ffmpeg-start-uploaded-hls-segments-multi
func TestStartUploadedHLSSegmentsMultiRealEncode(t *testing.T) {
	src := uploadedSource(t)
	top, first := newUnixUploadSink(t)
	pairDir := filepath.Join(strings.TrimPrefix(first.Output, "unix:"), "pair")
	if err := os.Mkdir(pairDir, 0o700); err != nil {
		t.Fatal(err)
	}
	pair := listenUnixUploadSink(t, pairDir)
	proc, err := New().StartUploadedHLSSegmentsMulti(context.Background(), src, []UploadedRungOutput{
		{Endpoint: first, Rendition: Rendition{Height: 64, VideoKbps: 200, SourceVideoCodec: "h264", SourceVideoBitDepth: 8}},
		{Endpoint: UploadedLiveEndpoint{Output: "unix:" + pairDir, Secret: uploadSinkToken}, Rendition: Rendition{Height: 48, VideoKbps: 120, SourceVideoCodec: "h264", SourceVideoBitDepth: 8}},
	}, 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer proc.Stop()
	deadline := time.Now().Add(60 * time.Second)
	uploadedBoth := func() bool {
		for _, sink := range []*uploadSink{top, pair} {
			if !sink.uploaded("live.m3u8") || !sink.uploaded("seg00000.m4s") {
				return false
			}
		}
		return true
	}
	for !uploadedBoth() {
		if time.Now().After(deadline) {
			t.Fatal("FFmpeg did not upload both rungs' playlist and first segment within the deadline")
		}
		time.Sleep(100 * time.Millisecond)
	}
	proc.Stop()
	requireUploadedStreams(t, filepath.Join(top.dir, "live.m3u8"))
	requireUploadedStreams(t, filepath.Join(pair.dir, "live.m3u8"))
}

func TestPairedScaleThreadBudget(t *testing.T) {
	top := Rendition{Height: 720, SourceVideoCodec: "h264", SourceVideoBitDepth: 8}
	lower := top
	lower.Height = 480
	lower.VideoCodec = "h264"
	pair := []Rendition{top, lower}
	if got := pairedScaleArgs(pair, "darwin", "arm64"); !slices.Equal(got, []string{"-filter_complex_threads", "2"}) {
		t.Fatalf("paired scale arguments = %q", got)
	}
	for _, tc := range []struct {
		name   string
		change func(*Rendition)
	}{
		{"hardware", func(r *Rendition) { r.hwAccel = HWAccelVideoToolbox }},
		{"HEVC output", func(r *Rendition) { r.VideoCodec = "hevc" }},
		{"unscaled", func(r *Rendition) { r.Height = 0 }},
		{"HEVC source", func(r *Rendition) { r.SourceVideoCodec = "hevc" }},
		{"unknown depth", func(r *Rendition) { r.SourceVideoBitDepth = 0 }},
		{"tone map", func(r *Rendition) { r.ColorTransfer = "smpte2084" }},
		{"deinterlace", func(r *Rendition) { r.FieldOrder = "tt" }},
		{"anamorphic", func(r *Rendition) { r.SampleAspectRatio = "4:3" }},
	} {
		changed := lower
		tc.change(&changed)
		if got := pairedScaleArgs([]Rendition{top, changed}, "darwin", "arm64"); len(got) != 0 {
			t.Errorf("%s: unexpected filter override %q", tc.name, got)
		}
	}
	if pairedScaleArgs(pair[:1], "darwin", "arm64") != nil || pairedScaleArgs(pair, "linux", "arm64") != nil || pairedScaleArgs(pair, "darwin", "amd64") != nil {
		t.Error("unexpected override outside paired Apple silicon encodes")
	}
}
