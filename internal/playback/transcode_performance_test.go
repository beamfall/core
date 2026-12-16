package playback

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
)

// BEAMFALL_TRANSCODE_PERF=1 go test ./internal/playback -run '^TestTranscodePerformance$' -v -count=3
// Add BEAMFALL_TRANSCODE_VMAF=1 for libvmaf scoring on builds that include it.
// Measure end-to-end requests. A paired encode can do more work per request.
// Keep this separate from the hardware-independent admission and latency floors.
// Run on an idle host. The source is generated once, outside the timed region.
func TestTranscodePerformance(t *testing.T) {
	if os.Getenv("BEAMFALL_TRANSCODE_PERF") != "1" {
		t.Skip("opt-in real encoder matrix")
	}
	ctx := t.Context()
	src := filepath.Join(t.TempDir(), "source.mp4")
	runFFmpeg(t, "-f", "lavfi", "-i", "testsrc2=s=1920x1080:r=30:d=32",
		"-f", "lavfi", "-i", "sine=duration=32", "-c:v", "libx264", "-threads", "4", "-preset", "veryfast", "-c:a", "aac", src)
	probe, err := ffmpeg.New().Probe(ctx, src)
	if err != nil || probe.VideoWidth != 1920 || probe.VideoHeight != 1080 || probe.VideoCodec != "h264" || probe.AudioCodec != "aac" {
		t.Fatalf("fixture probe: %+v %v", probe, err)
	}
	var signal VideoSignal
	for _, v := range probe.Streams {
		if v.Type == "video" {
			signal = VideoSignal{Codec: v.Codec, Profile: v.Profile, Level: v.Level, BitDepth: v.BitDepth, SampleAspectRatio: v.SampleAspectRatio, FieldOrder: v.FieldOrder}
			break
		}
	}
	if signal.Codec == "" {
		t.Fatal("missing video signal")
	}
	devices := ffmpeg.ProbeHardwareAccel(ctx, ffmpeg.HWAccelOptions{})
	t.Logf("probes=%+v source=%+v", devices, signal)
	for _, backend := range append([]ffmpeg.HWAccel{""}, devices.Working...) {
		runner := ffmpeg.New()
		runner.SetHardwareEncode(devices.HardwareEncode(backend))
		label := string(backend)
		if label == "" {
			label = "software"
		} else {
			t.Logf("%s SDR decode probe=%v", backend, ffmpeg.ProbeSDRDeviceDecode(ctx, backend, signal.Codec))
		}
		for _, codec := range []string{"h264", "hevc", "av1"} {
			if !runner.SupportsTranscodeCodec(codec) {
				continue
			}
			for _, count := range []int{1, 3} {
				t.Run(fmt.Sprintf("%s/%s/%d", label, codec, count), func(t *testing.T) {
					runTranscodeSample(t, runner, src, signal, codec, count)
				})
			}
		}
	}
}

func runTranscodeSample(t *testing.T, runner *ffmpeg.Runner, src string, signal VideoSignal, codec string, count int) {
	s := newTestSessions(t, runner, t.TempDir(), nil)
	defer s.Close()
	s.SetTranscodeCap(2 * count)
	svc := Service{sessions: s}
	profile := CapabilityProfile{VideoCodecs: []VideoCodecCap{{Codec: codec}}}
	limit := 0
	id := "720p"
	if codec != "h264" {
		limit = 3000000
		id += "-" + codec
	}
	caps := svc.ladderCaps(profile, quirkOverlay{}.withClientCeiling(limit), ffmpeg.AudioProfile{}, false)
	var wg sync.WaitGroup
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	type sample struct {
		first, second, seek time.Duration
		path, pair          string
		fallback            bool
	}
	samples := make([]sample, count)
	start := time.Now()
	for i := range count {
		wg.Go(func() {
			key := SessionKey{SessionID: store.SessionID(fmt.Sprintf("perf-%d", i)), MediaID: store.MediaID(fmt.Sprintf("source-%d", i))}
			get := func(segment int) (string, error) {
				return s.FilePathPriorityWithBurnSubtitleAudioLadder(ctx, key, src, 32, 1920, 1080, false, false, caps, signal, -1, ffmpeg.AudioProfile{}, PriorityNormal, fmt.Sprintf("%s/seg%05d.m4s", id, segment))
			}
			var result sample
			if _, err := get(0); err != nil {
				t.Error(err)
				return
			}
			result.first = time.Since(start)
			s.mu.Lock()
			if h := s.sessions[key]; h != nil && h.run != nil {
				result.pair = h.run.pair
			}
			s.mu.Unlock()
			if _, err := get(1); err != nil {
				t.Error(err)
				return
			}
			result.second = time.Since(start)
			seek := time.Now()
			path, err := get(6)
			if err != nil {
				t.Error(err)
				return
			}
			result.seek = time.Since(seek)
			result.path = path
			s.mu.Lock()
			if h := s.sessions[key]; h != nil {
				result.fallback = h.forceSoftware.Load()
			}
			s.mu.Unlock()
			samples[i] = result
		})
	}
	wg.Wait()
	if t.Failed() {
		return
	}
	for i, r := range samples {
		init := mustRead(t, filepath.Join(filepath.Dir(r.path), "init.mp4"))
		segment := mustRead(t, r.path)
		file := filepath.Join(t.TempDir(), "segment.mp4")
		if err := os.WriteFile(file, append(init, segment...), 0600); err != nil {
			t.Fatal(err)
		}
		out, err := runner.Probe(ctx, file)
		if err != nil || out.VideoCodec != codec || out.AudioCodec != "aac" || out.VideoWidth != 1280 || out.VideoHeight != 720 {
			t.Fatalf("segment probe %v %+v", err, out)
		}
		if i == 0 && os.Getenv("BEAMFALL_TRANSCODE_VMAF") == "1" {
			// Compare the same 120 frames outside the timed region. Reset
			// both segment and source PTS to remove the seek timestamp.
			cmd := exec.CommandContext(ctx, "ffmpeg", // #nosec G204 -- only the two test-generated files and fixed graph are passed to FFmpeg.
				"-nostdin", "-hide_banner", "-nostats", "-i", file, "-ss", "24", "-t", "4", "-i", src,
				"-filter_complex", "[0:v]setpts=PTS-STARTPTS[dist];[1:v]scale=1280:720,setpts=PTS-STARTPTS[ref];[dist][ref]libvmaf=shortest=1",
				"-an", "-f", "null", "-")
			output, err := cmd.CombinedOutput()
			_, score, found := strings.Cut(string(output), "VMAF score:")
			if err != nil || !found {
				t.Fatalf("quality comparison %v: %s", err, output)
			}
			t.Logf("segment_vmaf=%s", strings.SplitN(strings.TrimSpace(score), "\n", 2)[0])
		}
		t.Logf("session=%d first_ms=%d second_ms=%d seek_request_ms=%d segment_bytes=%d output=%s fallback=%t paired_rung=%q", i, r.first.Milliseconds(), r.second.Milliseconds(), r.seek.Milliseconds(), len(segment), out.VideoCodec, r.fallback, r.pair)
	}
}

// The stock build can lack tonemapx and libass. Report skips separately
// from successful renders. Use the conforming build to require HDR support.
func TestTranscodeQualification(t *testing.T) {
	if os.Getenv("BEAMFALL_TRANSCODE_PERF") != "1" {
		t.Skip("opt-in real encoder matrix")
	}
	ctx := t.Context()

	for _, class := range []ffmpeg.TransferClass{ffmpeg.TransferClassPQ, ffmpeg.TransferClassHLG} {
		t.Run(string(class), func(t *testing.T) {
			probe := ffmpeg.ProbeToneMap(ctx, ffmpeg.ToneMapOptions{Class: class})
			if probe.Status != ffmpeg.ToneMapWorking {
				if os.Getenv("BEAMFALL_FFMPEG_CONFORMING") == "1" {
					t.Fatalf("required tone map unavailable: %+v", probe)
				}
				t.Skipf("tone map unavailable: %+v", probe)
			}
			t.Logf("highlight %.1f to %.1f", probe.BaselineHighlight, probe.ToneMappedHighlight)
			transfer := "smpte2084"
			if class == ffmpeg.TransferClassHLG {
				transfer = "arib-std-b67"
			}
			qualifyHDRSegment(t, transfer)
		})
	}
	// The center-only tone starts at one second. Decoded AAC includes priming.
	for _, tc := range []struct {
		name, layout string
		channels     int
		burn         bool
	}{{"5.1", "5.1", 6, false}, {"7.1", "7.1", 8, false}, {"ASS", "7.1", 8, true}} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.burn && !ffmpeg.TextSubtitleBurnInSupportedContext(ctx) {
				t.Skip("ASS filter and muxer not verified")
			}
			dir := t.TempDir()
			src := filepath.Join(dir, "surround.mkv")
			audio := "aevalsrc=0|0|0.4*sin(2*PI*440*t)*gte(t\\,1)" + strings.Repeat("|0", tc.channels-3) + ":s=48000:d=8:c=" + tc.layout + ",aformat=sample_fmts=s16"
			args := []string{"-f", "lavfi", "-i", "color=s=1280x720:r=30:d=8", "-f", "lavfi", "-i", audio}
			burn := -1
			if tc.burn {
				sub := filepath.Join(dir, "track.ass")
				const script = `[Script Info]
ScriptType: v4.00+
PlayResX: 1280
PlayResY: 720

[V4+ Styles]
Format: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding
Style: Default,Arial,56,&H00FFFFFF,&H000000FF,&H00000000,&H00000000,0,-1,0,0,100,100,0,0,1,2,0,2,20,20,20,1

[Events]
Format: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text
Dialogue: 0,0:00:01.00,0:00:03.00,Default,,0,0,0,,Beamfall
`
				if err := os.WriteFile(sub, []byte(script), 0600); err != nil {
					t.Fatal(err)
				}
				args = append(args, "-i", sub, "-c:s", "copy")
				burn = 2
			}
			runFFmpeg(t, append(args, "-c:v", "libx264", "-preset", "ultrafast", "-threads", "2", "-c:a", "flac", src)...)
			runner := ffmpeg.New()
			checkAudio := func(path, codec string, channels int) {
				t.Helper()
				p, err := runner.Probe(ctx, path)
				if err != nil {
					t.Fatal(err)
				}
				for _, stream := range p.Streams {
					if stream.Type == "audio" && stream.Codec == codec && stream.Channels == channels {
						return
					}
				}
				t.Fatalf("expected %s with %d channels, got %+v", codec, channels, p.Streams)
			}
			checkAudio(src, "flac", tc.channels)
			s := newTestSessions(t, runner, t.TempDir(), nil)
			defer s.Close()
			get := func(name string) []byte {
				path, err := s.FilePathShaped(ctx, SessionKey{SessionID: "downmix", MediaID: "source"}, src, 8, 1280, 720, false, false, ladderCaps{}, VideoSignal{Codec: "h264"}, burn, ffmpeg.AudioProfile{}, nil, StreamShape{BurnSubtitleText: burn >= 0}, PriorityNormal, "480p/"+name)
				if err != nil {
					t.Fatal(err)
				}
				return mustRead(t, path)
			}
			seg := get("seg00000.m4s")
			out := filepath.Join(dir, "first.mp4")
			if err := os.WriteFile(out, append(get("init.mp4"), seg...), 0600); err != nil {
				t.Fatal(err)
			}
			checkAudio(out, "aac", 2)
			if burn >= 0 {
				// A white cue on black must appear and disappear in the video pixels.
				for _, at := range []string{"0.5", "1.5", "3.5"} {
					frame := filepath.Join(dir, at+".gray")
					runFFmpeg(t, "-i", out, "-ss", at, "-frames:v", "1", "-pix_fmt", "gray", "-f", "rawvideo", frame)
					pixels := mustRead(t, frame)
					if len(pixels) != 854*480 {
						t.Fatalf("missing or wrong-sized frame at %s", at)
					}
					bright := 0
					for _, v := range pixels {
						if v > 128 {
							bright++
						}
					}
					t.Logf("subtitle at %ss: %d bright pixels", at, bright)
					if (bright > 10) != (at == "1.5") {
						t.Errorf("incorrect burn at %ss", at)
					}
				}
			}
			for i, v := range decodeMonoF32(t, out, 48000) {
				if v > 0.01 || v < -0.01 {
					ms := i / 48
					t.Logf("stereo AAC center marker at %d ms", ms)
					if ms < 960 || ms > 1040 {
						t.Errorf("center marker outside 40 ms tolerance at %d ms", ms)
					}
					return
				}
			}
			t.Fatal("center channel lost in downmix")
		})
	}
}

// Check the session as well as the numerical probe. This low-frame-rate
// fixture tests 4K geometry and colour signalling, not sustained throughput.
func qualifyHDRSegment(t *testing.T, transfer string) {
	ctx := t.Context()
	dir := t.TempDir()
	src := filepath.Join(dir, "source.mp4")
	runFFmpeg(t, "-f", "lavfi", "-i", "testsrc2=size=3840x2160:r=2:d=8", "-vf", "format=yuv420p10le,setparams=color_primaries=bt2020:colorspace=bt2020nc:color_trc="+transfer, "-c:v", "libx264", "-threads", "2", "-preset", "ultrafast", src)
	runner := ffmpeg.New()
	check := func(path string, w, h, depth int, trc, primaries string) {
		t.Helper()
		p, err := runner.Probe(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		if p.VideoWidth != w || p.VideoHeight != h || len(p.Streams) != 1 {
			t.Fatalf("unexpected dimensions or stream count: %+v", p)
		}
		v := p.Streams[0]
		if v.BitDepth != depth || v.ColorTransfer != trc || v.ColorPrimaries != primaries {
			t.Fatalf("unexpected video signal: %+v", v)
		}
	}
	check(src, 3840, 2160, 10, transfer, "bt2020")
	s := newTestSessions(t, runner, t.TempDir(), nil)
	defer s.Close()
	signal := VideoSignal{Codec: "h264", BitDepth: 10, ColorTransfer: transfer, ColorPrimaries: "bt2020"}
	get := func(name string) []byte {
		path, err := s.FilePathPriorityWithBurnSubtitleAudioLadder(ctx, SessionKey{SessionID: "hdr", MediaID: "source"}, src, 8, 3840, 2160, false, false, ladderCaps{}, signal, -1, ffmpeg.AudioProfile{}, PriorityNormal, "1080p/"+name)
		if err != nil {
			t.Fatal(err)
		}
		return mustRead(t, path)
	}
	seg := get("seg00000.m4s")
	out := filepath.Join(dir, "first.mp4")
	if err := os.WriteFile(out, append(get("init.mp4"), seg...), 0600); err != nil {
		t.Fatal(err)
	}
	check(out, 1920, 1080, 8, "bt709", "bt709")
}
