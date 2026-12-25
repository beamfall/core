package ffmpeg

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func argAfter(args []string, flag string) string {
	if i := slices.Index(args, flag); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}

func TestComposedHLSArgsGraphics(t *testing.T) {
	args := composedHLSArgs("/lib/song.mp3", "/cache/r/composed", ComposedPicture{GraphicsPath: "/lib/song.cdg"}, Rendition{VideoKbps: 1500})
	if got := strings.Join(args[2:12], " "); got != "-f rawvideo -pix_fmt rgba -s 960x540 -r 30 -i pipe:0" {
		t.Fatalf("the presenter's frames must be the first input: %q", args)
	}
	if slices.Contains(args, "/lib/song.cdg") {
		t.Fatalf("FFmpeg must not read the graphics file: %q", args)
	}
	if got, want := argAfter(args, "-vf"), "format=yuv420p"; got != want {
		t.Fatalf("-vf = %q\nwant %q", got, want)
	}
	for _, want := range [][]string{
		{"-i", "/lib/song.mp3"}, {"-map", "0:v:0"}, {"-map", "1:a:0"}, {"-c:v", "libx264"},
		{"-maxrate", "1500k"}, {"-c:a", "aac"}, {"-hls_segment_type", "fmp4"},
	} {
		if !slices.Contains(args, want[0]) || !containsPair(args, want[0], want[1]) {
			t.Errorf("missing %q %q in %q", want[0], want[1], args)
		}
	}
	if !slices.Contains(args, "-shortest") || args[len(args)-1] != "/cache/r/composed/index.m3u8" {
		t.Fatalf("audio must bound the output and the playlist close the args: %q", args)
	}
}

func TestComposedHLSArgsTimedText(t *testing.T) {
	args := composedHLSArgs("/lib/song.ogg", "/cache/precompute:m1:fp:composed/composed", ComposedPicture{TimedTextPath: "/cache/precompute:m1:fp:composed/composed/picture.ass"}, Rendition{})
	wantCanvas := append(syntheticInputArgs(), "-f", "lavfi", "-i", "color=c=black:s=960x540:r=30")
	if !slices.Equal(args[2:2+len(wantCanvas)], wantCanvas) {
		t.Fatalf("canvas input = %q, want %q", args[2:2+len(wantCanvas)], wantCanvas)
	}
	if got, want := argAfter(args, "-vf"), `ass=filename=/cache/precompute\\:m1\\:fp\\:composed/composed/picture.ass,format=yuv420p`; got != want {
		t.Fatalf("-vf = %q\nwant %q", got, want)
	}
}

func containsPair(args []string, flag, value string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag && args[i+1] == value {
			return true
		}
	}
	return false
}

func TestEscapeFilterValue(t *testing.T) {
	for in, want := range map[string]string{
		"plain/path.ass": "plain/path.ass",
		"a:b":            `a\\:b`,
		"it's":           `it\\\'s`,
		`back\slash`:     `back\\\\slash`,
		"a,b;c[d]":       `a\,b\;c\[d\]`,
	} {
		if got := escapeFilterValue(in); got != want {
			t.Errorf("escapeFilterValue(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStartBackgroundComposedHLSRefusesOutsideConfinement(t *testing.T) {
	src := t.TempDir()
	audio := filepath.Join(src, "song.mp3")
	out := t.TempDir()
	elsewhere := t.TempDir()
	writeFile := func(path string) string {
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	writeFile(audio)
	outsideGraphics := writeFile(filepath.Join(elsewhere, "song.cdg"))
	linkedGraphics := filepath.Join(src, "linked.cdg")
	if err := os.Symlink(outsideGraphics, linkedGraphics); err != nil {
		t.Fatal(err)
	}
	outsideText := writeFile(filepath.Join(elsewhere, "picture.ass"))
	cases := map[string]ComposedPicture{
		"graphics elsewhere":         {GraphicsPath: outsideGraphics},
		"graphics symlinked outward": {GraphicsPath: linkedGraphics},
		"timed text outside out dir": {TimedTextPath: outsideText},
	}
	r := New()
	for name, picture := range cases {
		if _, err := r.StartBackgroundComposedHLS(context.Background(), audio, out, picture, Rendition{}); !errors.Is(err, ErrComposedPictureOutsideConfinement) {
			t.Errorf("%s: err = %v, want ErrComposedPictureOutsideConfinement", name, err)
		}
	}
	for name, picture := range map[string]ComposedPicture{
		"neither":   {},
		"both":      {GraphicsPath: outsideGraphics, TimedTextPath: outsideText},
		"flag-like": {GraphicsPath: "-i"},
	} {
		if _, err := r.StartBackgroundComposedHLS(context.Background(), audio, out, picture, Rendition{}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := r.StartBackgroundComposedHLS(context.Background(), "-f", out, ComposedPicture{TimedTextPath: outsideText}, Rendition{}); err == nil {
		t.Error("flag-like audio source accepted")
	}
}

// requireComposeCapableFFmpeg skips unless ffmpeg/ffprobe are installed.
func requireComposeCapableFFmpeg(t *testing.T) {
	t.Helper()
	for _, bin := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed", bin)
		}
	}
}

// requirePictureCapableFFmpeg skips unless ffmpeg has what the picture kind
// needs: graphics are drawn in-process (cdgrender), subtitles need libass.
func requirePictureCapableFFmpeg(t *testing.T, kind string) {
	t.Helper()
	if kind == "graphics" {
		return
	}
	filters, _ := exec.Command("ffmpeg", "-hide_banner", "-filters").Output()
	if !strings.Contains(string(filters), " ass ") {
		t.Skip("ffmpeg lacks the libass filter")
	}
}

func synthesizeAudio(t *testing.T, path string) {
	t.Helper()
	gen := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=6", "-y", path)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("synthesize audio: %v\n%s", err, out)
	}
}

// graphicsTrack is a minimal subcode graphics stream: a color table, a screen
// fill, and a row of tiles, then idle packets — a whole number of 24-byte
// packets at 300 per second.
func graphicsTrack(seconds int) []byte {
	packet := func(instruction byte, data ...byte) []byte {
		p := make([]byte, 24)
		p[0], p[1] = 0x09, instruction
		copy(p[4:20], data)
		return p
	}
	var out []byte
	out = append(out, packet(30, 0x00, 0x04, 0x3E, 0x30)...) // color table: dark blue, amber
	out = append(out, packet(1, 0, 0)...)                    // fill the screen with color 0
	for col := byte(10); col < 40; col++ {
		tile := []byte{0, 1, 6, col}
		for row := 0; row < 12; row++ {
			tile = append(tile, 0x2A)
		}
		out = append(out, packet(6, tile...)...)
	}
	for len(out) < seconds*300*24 {
		out = append(out, make([]byte, 24)...)
	}
	return out
}

func probeHLS(t *testing.T, playlist string) string {
	t.Helper()
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_type,codec_name,width,height",
		"-show_entries", "format=duration", "-of", "compact", playlist).CombinedOutput()
	if err != nil {
		t.Fatalf("ffprobe %s: %v\n%s", playlist, err, out)
	}
	return string(out)
}

// io:ffmpeg-start-background-composed-hls
func TestStartBackgroundComposedHLSRealEncode(t *testing.T) {
	requireComposeCapableFFmpeg(t)
	// Directory names carry every filtergraph-special character, so the
	// escaping is proven by FFmpeg itself, not only by string comparison.
	root := t.TempDir()
	src := filepath.Join(root, "src")
	if err := os.MkdirAll(src, 0o700); err != nil {
		t.Fatal(err)
	}
	audio := filepath.Join(src, "song.mp3")
	synthesizeAudio(t, audio)
	graphics := filepath.Join(src, "song.cdg")
	if err := os.WriteFile(graphics, graphicsTrack(6), 0o600); err != nil {
		t.Fatal(err)
	}
	const ass = "[Script Info]\nScriptType: v4.00+\nPlayResX: 1280\nPlayResY: 720\n\n[V4+ Styles]\n" +
		"Format: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding\n" +
		"Style: Default,Sans,64,&H0000B4FF,&H00FFFFFF,&H00000000,&H80000000,-1,0,0,0,100,100,0,0,1,4,2,2,60,60,0,1\n\n" +
		"[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\n" +
		"Dialogue: 0,0:00:00.50,0:00:05.00,Default,,0,0,300,,{\\k50}{\\kf200}Hello {\\kf200}world\n"

	for name, compose := range map[string]func(dir string) ComposedPicture{
		"graphics": func(string) ComposedPicture { return ComposedPicture{GraphicsPath: graphics} },
		"timed text": func(dir string) ComposedPicture {
			path := filepath.Join(dir, "picture.ass")
			if err := os.WriteFile(path, []byte(ass), 0o600); err != nil {
				t.Fatal(err)
			}
			return ComposedPicture{TimedTextPath: path}
		},
	} {
		t.Run(name, func(t *testing.T) {
			requirePictureCapableFFmpeg(t, name)
			dir := filepath.Join(root, "precompute:m1:fp,x;y[z]'q", strings.ReplaceAll(name, " ", "-"))
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			proc, err := New().StartBackgroundComposedHLS(context.Background(), audio, dir, compose(dir), Rendition{Height: 720, VideoKbps: 1500, AudioCodec: "aac", AudioChannels: 2})
			if err != nil {
				t.Fatal(err)
			}
			if err := proc.Wait(); err != nil {
				t.Fatalf("encode: %v", err)
			}
			probe := probeHLS(t, filepath.Join(dir, "index.m3u8"))
			for _, want := range []string{"codec_name=h264|codec_type=video|width=960|height=540", "codec_name=aac|codec_type=audio"} {
				if !strings.Contains(probe, want) {
					t.Errorf("probe missing %q:\n%s", want, probe)
				}
			}
			// The held last frame keeps the picture as long as the audio.
			if !strings.Contains(probe, "duration=6.") && !strings.Contains(probe, "duration=5.9") {
				t.Errorf("duration not bounded by the 6s audio:\n%s", probe)
			}
		})
	}
}

func TestComposedSegmentArgsStartOffsetGraphics(t *testing.T) {
	args := composedSegmentArgs("/lib/song.mp3", "/scratch/s/composed", ComposedPicture{GraphicsPath: "/lib/song.cdg"}, 3, 4, Rendition{VideoKbps: 1500})
	if got, want := argAfter(args, "-vf"), "format=yuv420p"; got != want {
		t.Fatalf("-vf = %q\nwant %q", got, want)
	}
	// The presenter starts at the segment's source time itself, so only the
	// audio input seeks, and the output timestamps land on the absolute position.
	picture := slices.Index(args, "pipe:0")
	audio := slices.Index(args, "/lib/song.mp3")
	seek := slices.Index(args, "-ss")
	if seek < picture || seek > audio || args[seek+1] != "12" {
		t.Fatalf("only the audio input may seek, to 12s: %q", args)
	}
	for _, want := range [][]string{
		{"-output_ts_offset", "12"}, {"-start_number", "3"}, {"-progress", "pipe:1"},
		{"-force_key_frames", "expr:gte(t,n_forced*4)"}, {"-map", "1:a:0"},
	} {
		if !containsPair(args, want[0], want[1]) {
			t.Errorf("missing %q %q in %q", want[0], want[1], args)
		}
	}
	if args[len(args)-1] != "/scratch/s/composed/live.m3u8" {
		t.Fatalf("live encode writes the unserved live playlist: %q", args)
	}
}

func TestComposedSegmentArgsStartOffsetTimedText(t *testing.T) {
	args := composedSegmentArgs("/lib/song.ogg", "/scratch/s/composed", ComposedPicture{TimedTextPath: "/scratch/s/composed/picture.ass"}, 2, 4, Rendition{})
	if got, want := argAfter(args, "-vf"), "setpts=PTS+8/TB,ass=filename=/scratch/s/composed/picture.ass,setpts=PTS-STARTPTS,format=yuv420p"; got != want {
		t.Fatalf("-vf = %q\nwant %q", got, want)
	}
	if !containsPair(args, "-ss", "8") || !containsPair(args, "-output_ts_offset", "8") {
		t.Fatalf("audio seek and output offset must both be 8s: %q", args)
	}
}

func TestComposedSegmentArgsFromStartMatchPrecomputedRecipe(t *testing.T) {
	picture := ComposedPicture{GraphicsPath: "/lib/song.cdg"}
	live := composedSegmentArgs("/lib/song.mp3", "/d", picture, 0, 4, Rendition{VideoKbps: 1500})
	precomputed := composedHLSArgs("/lib/song.mp3", "/d", picture, Rendition{VideoKbps: 1500})
	if argAfter(live, "-vf") != argAfter(precomputed, "-vf") || slices.Contains(live, "-ss") {
		t.Fatalf("a live encode from the start must draw exactly the precomputed picture:\nlive %q\nprecomputed %q", live, precomputed)
	}
}

func TestStartHLSSegmentsRefusesComposedPictureOutsideConfinement(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "lib", "song.mp3")
	out := filepath.Join(root, "out")
	elsewhere := filepath.Join(root, "elsewhere")
	for _, dir := range []string{filepath.Dir(src), out, elsewhere} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	text := filepath.Join(elsewhere, "picture.ass")
	for _, file := range []string{src, text} {
		if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	rendition := Rendition{}.WithComposedPicture(ComposedPicture{TimedTextPath: text})
	if _, err := New().StartHLSSegments(context.Background(), src, out, 0, 4, rendition); !errors.Is(err, ErrComposedPictureOutsideConfinement) {
		t.Fatalf("StartHLSSegments = %v, want ErrComposedPictureOutsideConfinement", err)
	}
}

// TestStartHLSSegmentsComposedRealEncodeFromOffset proves the live recipe's
// start-offset filter graph is accepted by FFmpeg and yields the remainder of
// the song, picture and audio both, for each picture kind.
func TestStartHLSSegmentsComposedRealEncodeFromOffset(t *testing.T) {
	requireComposeCapableFFmpeg(t)
	root := t.TempDir()
	src := filepath.Join(root, "src")
	if err := os.MkdirAll(src, 0o700); err != nil {
		t.Fatal(err)
	}
	audio := filepath.Join(src, "song.mp3")
	synthesizeAudio(t, audio)
	graphics := filepath.Join(src, "song.cdg")
	if err := os.WriteFile(graphics, graphicsTrack(6), 0o600); err != nil {
		t.Fatal(err)
	}
	const ass = "[Script Info]\nScriptType: v4.00+\nPlayResX: 1280\nPlayResY: 720\n\n[Events]\n" +
		"Format: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\n" +
		"Dialogue: 0,0:00:04.50,0:00:05.50,Default,,0,0,0,,Line\n"
	for name, compose := range map[string]func(dir string) ComposedPicture{
		"graphics": func(string) ComposedPicture { return ComposedPicture{GraphicsPath: graphics} },
		"timed text": func(dir string) ComposedPicture {
			path := filepath.Join(dir, "picture.ass")
			if err := os.WriteFile(path, []byte(ass), 0o600); err != nil {
				t.Fatal(err)
			}
			return ComposedPicture{TimedTextPath: path}
		},
	} {
		t.Run(name, func(t *testing.T) {
			requirePictureCapableFFmpeg(t, name)
			dir := filepath.Join(root, strings.ReplaceAll(name, " ", "-"))
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			rendition := Rendition{Height: 720, VideoKbps: 1500, AudioCodec: "aac", AudioChannels: 2}.WithComposedPicture(compose(dir))
			proc, err := New().StartHLSSegments(context.Background(), audio, dir, 1, 4, rendition)
			if err != nil {
				t.Fatal(err)
			}
			if err := proc.Wait(); err != nil {
				t.Fatalf("encode: %v", err)
			}
			if _, err := os.Stat(filepath.Join(dir, "seg00001.m4s")); err != nil {
				t.Fatalf("first live segment must be numbered from the start segment: %v", err)
			}
			probe := probeHLS(t, filepath.Join(dir, "live.m3u8"))
			for _, want := range []string{"codec_name=h264|codec_type=video|width=960|height=540", "codec_name=aac|codec_type=audio"} {
				if !strings.Contains(probe, want) {
					t.Errorf("probe missing %q:\n%s", want, probe)
				}
			}
		})
	}
}

// CORE-1873: a selected audio track replaces the first-audio map in both the
// live and precomputed composed encodes, so the picture plays over the track
// the viewer picked.
func TestComposedArgsMapSelectedAudioTrack(t *testing.T) {
	index := 2
	rendition := Rendition{VideoKbps: 1500, AudioStreamIndex: &index}
	picture := ComposedPicture{GraphicsPath: "/lib/song.cdg"}
	for name, args := range map[string][]string{
		"live":        composedSegmentArgs("/lib/song.mkv", "/scratch/s/composed", picture, 0, 4, rendition),
		"precomputed": composedHLSArgs("/lib/song.mkv", "/cache/r/composed", picture, rendition),
	} {
		if !containsPair(args, "-map", "1:2") || containsPair(args, "-map", "1:a:0") {
			t.Errorf("%s: audio map = %q, want -map 1:2 only", name, args)
		}
		if !containsPair(args, "-map", "0:v:0") {
			t.Errorf("%s: picture map missing: %q", name, args)
		}
	}
}

// TestComposedWaitReportsPresenterFailure proves Wait joins the in-process
// presenter and reports its error even though FFmpeg itself exited cleanly
// (a dead presenter only ends the picture, which -shortest hides).
func TestComposedWaitReportsPresenterFailure(t *testing.T) {
	failure := errors.New("presenter failed")
	cmd := exec.CommandContext(t.Context(), "sh", "-c", "exit 0")
	p, err := startHLSProcessWith(t.Context(), cmd, false, func() error { return failure })
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Wait(); !errors.Is(err, failure) {
		t.Fatalf("Wait = %v, want the presenter's error", err)
	}
	if err := p.Wait(); !errors.Is(err, failure) {
		t.Fatalf("second Wait = %v, want the same joined error", err)
	}
}
