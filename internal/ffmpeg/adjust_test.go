package ffmpeg

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestAudioAdjustFilters(t *testing.T) {
	for _, tc := range []struct {
		adjust AudioAdjust
		want   string
	}{
		{AudioAdjust{}, ""},
		{AudioAdjust{Tempo: 1}, ""},
		// Tempo alone: the pitch is untouched.
		{AudioAdjust{Tempo: 0.9}, "atempo=0.9"},
		{AudioAdjust{Tempo: 1.25}, "atempo=1.25"},
		// Pitch alone: the rate change moves pitch and speed, atempo restores
		// the recorded speed.
		{AudioAdjust{PitchSemitones: 2}, "aresample=48000,asetrate=53878,aresample=48000,atempo=0.890902"},
		{AudioAdjust{PitchSemitones: -3}, "aresample=48000,asetrate=40363,aresample=48000,atempo=1.189208"},
		// Both, including the extremes of the accepted ranges, stay inside the
		// 0.5..2 one atempo instance takes.
		{AudioAdjust{PitchSemitones: 2, Tempo: 0.8}, "aresample=48000,asetrate=53878,aresample=48000,atempo=0.712721"},
		{AudioAdjust{PitchSemitones: MaxPitchShiftSemitones, Tempo: MinTempo}, "aresample=48000,asetrate=67882,aresample=48000,atempo=0.530332"},
		{AudioAdjust{PitchSemitones: MinPitchShiftSemitones, Tempo: MaxTempo}, "aresample=48000,asetrate=33941,aresample=48000,atempo=1.767773"},
	} {
		if got := strings.Join(tc.adjust.Filters(), ","); got != tc.want {
			t.Errorf("%+v filters = %q, want %q", tc.adjust, got, tc.want)
		}
	}
}

func TestAudioAdjustTimeline(t *testing.T) {
	adjust := AudioAdjust{Tempo: 0.8}
	if got := adjust.SourceSeconds(40); got != 32 {
		t.Fatalf("output 40s at tempo 0.8 plays source %vs, want 32", got)
	}
	if got := adjust.OutputSeconds(200); got != 250 {
		t.Fatalf("200s of source at tempo 0.8 lasts %ds, want 250", got)
	}
	if got := (AudioAdjust{Tempo: 1.25}).OutputSeconds(201); got != 161 {
		t.Fatalf("201s at tempo 1.25 lasts %ds, want 161 (rounded up)", got)
	}
	if got := adjust.OutputPosition(41); got != 51 {
		t.Fatalf("source 41s at tempo 0.8 plays at output %ds, want 51 (rounded down)", got)
	}
	if got := (AudioAdjust{PitchSemitones: 3}).OutputSeconds(200); got != 200 {
		t.Fatalf("a pitch shift alone keeps the duration: %d", got)
	}
}

func TestAudioArgsAdjustLeadsFilterChain(t *testing.T) {
	gain := -3.5
	args := Rendition{AudioCodec: "aac", AudioChannels: 2, AudioGainDB: &gain}.WithAudioAdjust(AudioAdjust{Tempo: 1.1}).audioArgs()
	if got, want := argAfter(args, "-af"), "atempo=1.1,volume=-3.5dB"; got != want {
		t.Fatalf("-af = %q, want %q", got, want)
	}
	// An adjusted stream cannot be stream-copied.
	args = Rendition{AudioCodec: "copy"}.WithAudioAdjust(AudioAdjust{PitchSemitones: 1}).audioArgs()
	if argAfter(args, "-c:a") != "aac" || !strings.HasPrefix(argAfter(args, "-af"), "aresample=48000,asetrate=") {
		t.Fatalf("adjusted copy must re-encode with the adjustment: %q", args)
	}
	if args := (Rendition{AudioCodec: "copy"}).audioArgs(); !slices.Equal(args, []string{"-c:a", "copy"}) {
		t.Fatalf("unadjusted copy changed: %q", args)
	}
}

func TestHLSSegmentArgsAudioOnlyAdjusted(t *testing.T) {
	rendition := Rendition{AudioOnly: true, AudioCodec: "aac", AudioChannels: 2}.WithAudioAdjust(AudioAdjust{PitchSemitones: -2, Tempo: 0.8})
	args := hlsSegmentArgs("/lib/song.flac", "/scratch/s/audio", 10, 4, rendition)
	// Output segment 10 of 4s starts at output 40s, which plays source 32s.
	if !containsPair(args, "-ss", "32") || !containsPair(args, "-output_ts_offset", "40") || !containsPair(args, "-start_number", "10") {
		t.Fatalf("segment 10 must seek the source to 32s and stamp output 40s: %q", args)
	}
	if !containsPair(args, "-map", "0:a:0") || slices.Contains(args, "-c:v") || slices.Contains(args, "-force_key_frames") || slices.Contains(args, "-vf") {
		t.Fatalf("audio-only encode must map only the audio: %q", args)
	}
	if !strings.HasPrefix(argAfter(args, "-af"), "aresample=48000,asetrate=42763,aresample=48000,atempo=") {
		t.Fatalf("-af = %q", argAfter(args, "-af"))
	}
	index := 3
	rendition.AudioStreamIndex = &index
	if args := hlsSegmentArgs("/lib/song.flac", "/d", 0, 4, rendition); !containsPair(args, "-map", "0:3") || !containsPair(args, "-ss", "0") {
		t.Fatalf("selected audio stream must be mapped: %q", args)
	}
	// A fractional source position keeps millisecond precision.
	if args := hlsSegmentArgs("/lib/song.flac", "/d", 1, 4, Rendition{AudioOnly: true}.WithAudioAdjust(AudioAdjust{Tempo: 0.9})); !containsPair(args, "-ss", "3.6") {
		t.Fatalf("segment 1 at tempo 0.9 must seek to 3.6s: %q", args)
	}
}

func TestHLSSegmentArgsUnadjustedUnchanged(t *testing.T) {
	args := hlsSegmentArgs("/lib/film.mkv", "/d", 3, 4, Rendition{Height: 720, VideoKbps: 3000})
	if !containsPair(args, "-ss", "12") || !containsPair(args, "-force_key_frames", "expr:gte(t,n_forced*4)") || !containsPair(args, "-c:v", "libx264") || slices.Contains(args, "-map") {
		t.Fatalf("unadjusted video encode changed: %q", args)
	}
}

func TestStartHLSSegmentsAllowsAdjustedSourceVideo(t *testing.T) {
	args := hlsSegmentArgs("/lib/film.mkv", "/d", 0, 4, Rendition{Height: 720}.WithAudioAdjust(AudioAdjust{Tempo: 0.9}))
	vf := argAfter(args, "-vf")
	if !strings.Contains(vf, "setpts=(PTS-STARTPTS)/0.9") {
		t.Fatalf("adjusted source video -vf = %q, want setpts=(PTS-STARTPTS)/0.9", vf)
	}
}

func TestComposedSegmentArgsTempoGraphics(t *testing.T) {
	picture := ComposedPicture{GraphicsPath: "/lib/song.cdg"}
	rendition := Rendition{VideoKbps: 1500}.WithAudioAdjust(AudioAdjust{Tempo: 0.8})
	args := composedSegmentArgs("/lib/song.mp3", "/scratch/s/composed", picture, 10, 4, rendition)
	// The presenter draws source time itself (startComposedProcess), so the
	// rawvideo picture needs no retiming filters.
	if got, want := argAfter(args, "-vf"), "format=yuv420p"; got != want {
		t.Fatalf("-vf = %q\nwant %q", got, want)
	}
	if !containsPair(args, "-ss", "32") || !containsPair(args, "-output_ts_offset", "40") || argAfter(args, "-af") != "atempo=0.8" {
		t.Fatalf("audio must seek source 32s, play at tempo 0.8 and land at output 40s: %q", args)
	}
	args = composedSegmentArgs("/lib/song.mp3", "/d", picture, 0, 4, rendition)
	if got := argAfter(args, "-vf"); got != "format=yuv420p" || slices.Contains(args, "-ss") {
		t.Fatalf("from the start: -vf = %q in %q", got, args)
	}
}

func TestComposedSegmentArgsTempoTimedText(t *testing.T) {
	picture := ComposedPicture{TimedTextPath: "/scratch/s/composed/picture.ass"}
	rendition := Rendition{}.WithAudioAdjust(AudioAdjust{Tempo: 1.25, PitchSemitones: 1})
	args := composedSegmentArgs("/lib/song.ogg", "/scratch/s/composed", picture, 2, 4, rendition)
	// Output 8s plays source 10s: libass renders the text due at source time
	// and the frames are then stamped back onto the output clock.
	if got, want := argAfter(args, "-vf"), "setpts=PTS*1.25+10/TB,ass=filename=/scratch/s/composed/picture.ass,setpts=(PTS-STARTPTS)/1.25,format=yuv420p"; got != want {
		t.Fatalf("-vf = %q\nwant %q", got, want)
	}
	if !containsPair(args, "-ss", "10") || !containsPair(args, "-output_ts_offset", "8") {
		t.Fatalf("audio seek must be source 10s, output offset 8s: %q", args)
	}
}

func requireAdjustCapableFFmpeg(t *testing.T) {
	t.Helper()
	for _, bin := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed", bin)
		}
	}
	filters, _ := exec.Command("ffmpeg", "-hide_banner", "-filters").Output()
	if !strings.Contains(string(filters), " asetrate ") || !strings.Contains(string(filters), " atempo ") {
		t.Skip("ffmpeg lacks the asetrate or atempo filter")
	}
}

func TestStartHLSSegmentsAudioOnlyAdjustedRealEncode(t *testing.T) {
	requireAdjustCapableFFmpeg(t)
	root := t.TempDir()
	src := filepath.Join(root, "song.mp3")
	synthesizeAudio(t, src) // 6s
	for name, adjust := range map[string]AudioAdjust{
		"tempo":       {Tempo: 0.75},
		"pitch":       {PitchSemitones: -6},
		"pitch+tempo": {PitchSemitones: 4, Tempo: 1.25},
	} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(root, strings.ReplaceAll(name, "+", "-"))
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			rendition := Rendition{AudioOnly: true, AudioCodec: "aac", AudioChannels: 2}.WithAudioAdjust(adjust)
			proc, err := New().StartHLSSegments(context.Background(), src, dir, 0, 2, rendition)
			if err != nil {
				t.Fatal(err)
			}
			if err := proc.Wait(); err != nil {
				t.Fatalf("encode: %v", err)
			}
			probe := probeHLS(t, filepath.Join(dir, "live.m3u8"))
			if strings.Contains(probe, "codec_type=video") || !strings.Contains(probe, "codec_name=aac|codec_type=audio") {
				t.Fatalf("want one AAC audio stream and no video:\n%s", probe)
			}
			_, durationText, _ := strings.Cut(probe, "duration=")
			duration, err := strconv.ParseFloat(strings.TrimSpace(strings.Split(durationText, "\n")[0]), 64)
			if err != nil {
				t.Fatalf("duration in %q: %v", probe, err)
			}
			if want := float64(adjust.OutputSeconds(6)); duration < want-0.5 || duration > want+0.5 {
				t.Fatalf("output lasts %.2fs, want about %.0fs (6s at tempo %v)", duration, want, adjust.tempo())
			}
		})
	}
}

// CORE-1976: night mode adds a compressor ahead of any gain and a limiter
// after it, forces a stream copy to re-encode, and leaves the default alone.
func TestAudioArgsNightModeFilterChain(t *testing.T) {
	const compressor = "acompressor=threshold=0.063:ratio=4:attack=20:release=250:makeup=3"
	const limiter = "alimiter=limit=0.89:level=disabled"
	args := Rendition{AudioCodec: "aac", AudioChannels: 2, NightMode: true}.audioArgs()
	if got, want := argAfter(args, "-af"), compressor+","+limiter; got != want {
		t.Fatalf("night mode -af = %q, want %q", got, want)
	}
	gain := -3.5
	args = Rendition{AudioCodec: "aac", AudioChannels: 2, AudioGainDB: &gain, NightMode: true}.WithAudioAdjust(AudioAdjust{Tempo: 1.1}).audioArgs()
	if got, want := argAfter(args, "-af"), "atempo=1.1,"+compressor+",volume=-3.5dB,"+limiter; got != want {
		t.Fatalf("night mode with adjust and gain -af = %q, want %q", got, want)
	}
	args = Rendition{AudioCodec: "copy", NightMode: true}.audioArgs()
	if argAfter(args, "-c:a") != "aac" || argAfter(args, "-af") != compressor+","+limiter {
		t.Fatalf("night-mode copy must re-encode with the chain: %q", args)
	}
	if args := (Rendition{AudioCodec: "aac", AudioChannels: 2}).audioArgs(); slices.Contains(args, "-af") {
		t.Fatalf("night mode off must add no filter: %q", args)
	}
}

// A synthetic clip, a loud tone then a quiet one, comes out with a smaller
// loudness gap and a peak under -1 dBFS (CORE-1976). Needs the host ffmpeg.
func TestNightModeFilterChainCompressesSyntheticClip(t *testing.T) {
	bin, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	// The sine source peaks at 0.125, so the gains below make a near-full-scale
	// first half and a very quiet second half.
	const clip = "sine=f=440:d=4,volume='if(lt(t,2),7,0.24)':eval=frame"
	measure := func(chain, window string) (peak, rms float64) {
		t.Helper()
		af := "atrim=" + window + ",asetpts=PTS-STARTPTS,"
		if chain != "" {
			af += chain + ","
		}
		af += "astats=metadata=1:reset=0,ametadata=print:key=lavfi.astats.Overall.Peak_level,ametadata=print:key=lavfi.astats.Overall.RMS_level"
		out, _ := exec.Command(bin, "-hide_banner", "-nostats", "-f", "lavfi", "-i", clip, "-af", af, "-f", "null", "-").CombinedOutput()
		return lastMeta(t, string(out), "Peak_level"), lastMeta(t, string(out), "RMS_level")
	}
	chain := strings.Join([]string{nightModeCompressorFilter, nightModeLimiterFilter}, ",")
	_, offLoud := measure("", "0.5:1.5")
	_, offQuiet := measure("", "2.5:3.5")
	onPeak, onLoud := measure(chain, "0.5:1.5")
	_, onQuiet := measure(chain, "2.5:3.5")
	if onPeak > -1 {
		t.Fatalf("night-mode peak = %.1f dBFS, want at most -1", onPeak)
	}
	if gap, offGap := onLoud-onQuiet, offLoud-offQuiet; gap >= offGap-6 {
		t.Fatalf("night mode did not narrow the loudness gap by 6 dB: on %.1f dB, off %.1f dB", gap, offGap)
	}
}

func lastMeta(t *testing.T, out, name string) float64 {
	t.Helper()
	key := "lavfi.astats.Overall." + name + "="
	i := strings.LastIndex(out, key)
	if i < 0 {
		t.Fatalf("no %s in ffmpeg output: %.300s", name, out)
	}
	rest := out[i+len(key):]
	if j := strings.IndexAny(rest, "\r\n"); j >= 0 {
		rest = rest[:j]
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(rest), 64)
	if err != nil {
		t.Fatalf("parse %s %q: %v", name, rest, err)
	}
	return v
}
