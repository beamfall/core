package ffmpeg

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// assertStripsMetadata fails unless args carry the client metadata strip as
// output options: after the last input and before the output operand.
func assertStripsMetadata(t *testing.T, name string, args []string) {
	t.Helper()
	strip := clientMetadataStripArgs()
	at := -1
	for i := range args {
		if slices.Equal(args[i:min(i+len(strip), len(args))], strip) {
			at = i
			break
		}
	}
	if at < 0 {
		t.Fatalf("%s: no client metadata strip in %q", name, args)
	}
	lastInput := -1
	for i, arg := range args {
		if arg == "-i" {
			lastInput = i
		}
	}
	if at < lastInput {
		t.Fatalf("%s: strip at %d precedes the last input at %d, so it is an input option: %q", name, at, lastInput, args)
	}
	if at+len(strip) >= len(args) {
		t.Fatalf("%s: strip is not followed by an output: %q", name, args)
	}
}

func refusesStrip(t *testing.T, name string, args []string) {
	t.Helper()
	for _, arg := range args {
		if strings.HasPrefix(arg, "-map_metadata") || arg == "-map_chapters" {
			t.Fatalf("%s: carries %s, want the source metadata kept: %q", name, arg, args)
		}
	}
}

func TestClientMetadataStripArgsKeepTrackLanguage(t *testing.T) {
	args := clientMetadataStripArgs()
	if !slices.Equal(args[:4], []string{"-map_metadata:g", "-1", "-map_chapters", "-1"}) {
		t.Fatalf("strip must drop global metadata and chapters only: %q", args[:4])
	}
	if slices.Contains(args, "-map_metadata") {
		t.Fatal("a bare -map_metadata -1 resets every track language to und")
	}
	deleted := map[string]bool{}
	for i := 4; i < len(args); i += 2 {
		if args[i] != "-metadata:s" || !strings.HasSuffix(args[i+1], "=") {
			t.Fatalf("per-stream deletions must be -metadata:s key=, got %q %q", args[i], args[i+1])
		}
		deleted[strings.TrimSuffix(args[i+1], "=")] = true
	}
	for _, key := range []string{"location", "location-eng", "com.apple.quicktime.location.ISO6709", "com.apple.quicktime.make", "com.apple.quicktime.model", "creation_time"} {
		if !deleted[key] {
			t.Errorf("per-stream %s is not deleted", key)
		}
	}
	for _, key := range []string{"language", "title", "handler_name"} {
		if deleted[key] {
			t.Errorf("per-stream %s must survive", key)
		}
	}
}

func TestClientBoundArgsStripMetadata(t *testing.T) {
	audio := 2
	video := Rendition{Height: 720, VideoCodec: "h264", VideoKbps: 3000, AudioCodec: "aac", AudioChannels: 2, AudioStreamIndex: &audio}
	audioOnly := Rendition{AudioOnly: true, AudioCodec: "aac", AudioChannels: 2, AudioStreamIndex: &audio}
	copyVideo := Rendition{CopyVideo: true, AudioCodec: "aac", AudioChannels: 2}
	pack, _ := PackProfileByName("pack-720p")
	encrypted, _, err := encryptedSegmentArgs(testEncryptedEndpoint(), 3, 4, video)
	if err != nil {
		t.Fatal(err)
	}
	upload, err := parseUploadOutput("unix:/run/bfo-a")
	if err != nil {
		t.Fatal(err)
	}
	uploaded := func(rendition Rendition) []string {
		return hlsArgsForIO(segmentIO{input: "/lib/a.mov", inputOptions: inputProtocolArgs(), outputArgs: uploadedHLSOutputArgs("unix:/run/bfo-a", upload)}, rendition)
	}
	for name, args := range map[string][]string{
		"hls video":            hlsArgs("/lib/a.mov", "/cache/r", video),
		"hls audio only":       hlsArgs("/lib/a.mov", "/cache/r", audioOnly),
		"hls copy video":       hlsArgs("/lib/a.mov", "/cache/r", copyVideo),
		"hls segments":         hlsSegmentArgs("/lib/a.mov", "/cache/r", 5, 4, video),
		"hls segments audio":   hlsSegmentArgs("/lib/a.mov", "/cache/r", 5, 4, audioOnly),
		"keyframe segments":    keyframeSegmentArgs("/lib/a.mov", "/cache/r", 5, 20*time.Second, copyVideo),
		"encrypted segments":   encrypted,
		"uploaded hls":         uploaded(video),
		"uploaded hls audio":   uploaded(audioOnly),
		"live tune":            liveHLSArgs("/cache/live", video),
		"live tune copy video": liveHLSArgs("/cache/live", copyVideo),
		"composed hls":         composedHLSArgs("/lib/song.mp3", "/cache/r", ComposedPicture{GraphicsPath: "/lib/song.cdg"}, Rendition{VideoKbps: 1500}),
		"composed segments":    composedSegmentArgs("/lib/song.mp3", "/cache/r", ComposedPicture{GraphicsPath: "/lib/song.cdg"}, 2, 4, Rendition{VideoKbps: 1500}),
		"pipe rendition":       pipeRenditionArgs("http://127.0.0.1:4000/s", time.Second, video, 4),
		"pipe sample clip":     pipeSampleClipArgs("http://127.0.0.1:4000/s", time.Second, []float64{1, 5}, 2, 320, 10),
		"pipe pack transcode":  pipeArgs("http://127.0.0.1:4000/s", time.Second, pack),
		"pack convert profile": append(pack.encodeArgs(), "-f", "mp4", "out"),
	} {
		assertStripsMetadata(t, name, args)
	}
}

func TestPackPresetsStripAndConversionPresetsKeepMetadata(t *testing.T) {
	for name, profile := range packProfiles {
		if !profile.StripMetadata {
			t.Errorf("pack preset %s goes to a client but keeps the source metadata", name)
		}
	}
	for name, profile := range convertProfiles {
		if profile.StripMetadata {
			t.Errorf("conversion preset %s replaces the owner's file and must keep its metadata", name)
		}
		refusesStrip(t, "conversion "+name, profile.encodeArgs())
		refusesStrip(t, "conversion pipe "+name, pipeArgs("http://127.0.0.1:4000/s", time.Second, profile))
	}
}

// --- real-binary test ---------------------------------------------------------

// gpsTaggedMOV writes a one-second QuickTime clip tagged the way a phone tags
// one: an ISO 6709 position, make, model and capture time on the container,
// a capture time on each track, and a Spanish audio track.
func gpsTaggedMOV(t *testing.T, ffmpegPath, path string) {
	t.Helper()
	gen := exec.CommandContext(t.Context(), ffmpegPath, "-v", "error", // #nosec G204 -- resolved test binary, fixed args
		"-f", "lavfi", "-i", "testsrc2=size=160x120:rate=10",
		"-f", "lavfi", "-i", "sine=frequency=440",
		"-t", "2", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-g", "10", "-c:a", "aac",
		"-metadata", "location=+37.3349-122.0090/",
		"-metadata", "com.apple.quicktime.location.ISO6709=+37.3349-122.0090+010.000/",
		"-metadata", "com.apple.quicktime.make=Apple",
		"-metadata", "com.apple.quicktime.model=iPhone 18 Pro",
		"-metadata", "creation_time=2026-01-01T00:00:00Z",
		"-metadata:s", "creation_time=2026-01-01T00:00:00Z",
		"-metadata:s:a:0", "language=spa",
		"-movflags", "use_metadata_tags", "-y", path)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Skipf("could not synthesize test clip (ffmpeg build lacks libx264/aac?): %v\n%s", err, out)
	}
}

func probeTags(t *testing.T, ffprobePath, path string) string {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), ffprobePath, "-v", "error", // #nosec G204 -- resolved test binary, fixed args
		"-show_entries", "format_tags:stream_tags", "-of", "compact", path).CombinedOutput()
	if err != nil {
		t.Fatalf("ffprobe %s: %v\n%s", path, err, out)
	}
	return string(out)
}

var leakedTagMarkers = []string{"37.3349", "location", "ISO6709", "iPhone", "quicktime.make", "creation_time"}

func TestClientBoundOutputsCarryNoLocationRealBinary(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed; skipping real-binary metadata strip test")
	}
	ffprobePath, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe not installed; skipping real-binary metadata strip test")
	}
	root := t.TempDir()
	src := filepath.Join(root, "phone.mov")
	gpsTaggedMOV(t, ffmpegPath, src)
	if tags := probeTags(t, ffprobePath, src); !strings.Contains(tags, "37.3349") || !strings.Contains(tags, "iPhone") {
		t.Fatalf("fixture lacks the tags under test:\n%s", tags)
	}
	ctx := context.Background()
	audio := 1
	rendition := Rendition{CopyVideo: true, AudioCodec: "aac", AudioChannels: 2, AudioStreamIndex: &audio}

	outputs := map[string]string{}
	for _, path := range []string{"linear", "segments"} {
		dir := filepath.Join(root, path)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		var proc *HLSProcess
		if path == "linear" {
			proc, err = New().StartHLS(ctx, src, dir, rendition)
		} else {
			proc, err = New().StartHLSSegments(ctx, src, dir, 0, 2, rendition)
		}
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if err := proc.Wait(); err != nil {
			t.Fatalf("%s encode: %v", path, err)
		}
		outputs["hls "+path] = filepath.Join(dir, "init.mp4")
	}
	pack, _ := PackProfileByName("pack-480p")
	packOut := filepath.Join(root, "pack.mp4")
	if err := New().Convert(ctx, src, packOut, pack); err != nil {
		t.Fatalf("pack convert: %v", err)
	}
	outputs["offline pack"] = packOut
	clip := filepath.Join(root, "clip.mp4")
	if err := New().SampleClip(ctx, src, []float64{0, 1}, 0.5, 160, 10, clip); err != nil {
		t.Fatalf("sample clip: %v", err)
	}
	outputs["sample clip"] = clip

	for name, out := range outputs {
		tags := probeTags(t, ffprobePath, out)
		for _, marker := range leakedTagMarkers {
			if strings.Contains(tags, marker) {
				t.Errorf("%s still carries %q:\n%s", name, marker, tags)
			}
		}
		if name != "sample clip" && !strings.Contains(tags, "language=spa") {
			t.Errorf("%s lost the audio track language:\n%s", name, tags)
		}
	}

	// A Library conversion replaces the owner's file and keeps its metadata.
	conversion, _ := ConvertProfileByName("h264-mp4")
	converted := filepath.Join(root, "converted.mp4")
	if err := New().Convert(ctx, src, converted, conversion); err != nil {
		t.Fatalf("conversion: %v", err)
	}
	if tags := probeTags(t, ffprobePath, converted); !strings.Contains(tags, "37.3349") {
		t.Errorf("a Library conversion dropped the owner's location:\n%s", tags)
	}
}
