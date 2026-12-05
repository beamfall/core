package ffmpeg

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// TestEncodedAudioRateControlBoundsHLSSegments exercises the actual encoders
// and fMP4 HLS muxer with high-entropy audio. BANDWIDTH is a segment peak, not
// merely the -b:a target, so every generated media segment must fit inside the
// target plus playback's conservative 128 kbit/s mux/segment allowance.
func TestEncodedAudioRateControlBoundsHLSSegments(t *testing.T) {
	binary, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is unavailable")
	}
	for _, tc := range []struct {
		name, codec, source string
		channels            int
	}{
		{"aac stereo", "aac", independentNoiseSource("stereo", 2), 2},
		{"eac3 5.1", "eac3", independentNoiseSource("5.1", 6), 6},
		{"eac3 7.1 downmixes to 5.1", "eac3", independentNoiseSource("7.1", 8), 8},
		{"opus 7.1", "libopus", independentNoiseSource("7.1", 8), 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertNoiseChannelsIndependent(t, binary, tc.source, tc.channels)
			dir := t.TempDir()
			rendition := Rendition{AudioCodec: tc.codec, AudioChannels: tc.channels}
			args := []string{"-v", "error", "-f", "lavfi", "-i", tc.source, "-map", "0:a:0"}
			args = append(args, rendition.audioArgs()...)
			args = append(args, hlsMuxArgs(dir)...)
			if out, err := exec.CommandContext(t.Context(), binary, args...).CombinedOutput(); err != nil { // #nosec G204 -- resolved ffmpeg binary and fixed test-owned argv.
				t.Fatalf("encode: %v: %s", err, out)
			}
			assertHLSSegmentsWithinAudioBudget(t, dir, AudioBitrateKbps(tc.codec, tc.channels)*1000+128_000)
		})
	}
}

func independentNoiseSource(layout string, channels int) string {
	expressions := make([]string, channels)
	for channel := range channels {
		// FFmpeg initializes every random() state slot to the same seed. Seed each
		// slot explicitly on its first sample so the encoder cannot exploit
		// byte-identical channels in what is meant to be adversarial surround.
		expressions[channel] = fmt.Sprintf(
			"if(eq(n,0),st(%d,%d),0);2*random(%d)-1",
			channel, channel+1, channel,
		)
	}
	return fmt.Sprintf("aevalsrc='%s':channel_layout=%s:sample_rate=48000:duration=13", strings.Join(expressions, "|"), layout)
}

func assertNoiseChannelsIndependent(t *testing.T, binary, source string, channels int) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), binary,
		"-v", "error", "-f", "lavfi", "-i", source,
		"-t", "0.05", "-f", "f32le", "-c:a", "pcm_f32le", "pipe:1",
	) // #nosec G204 -- resolved ffmpeg binary and fixed test-owned argv.
	raw, err := cmd.Output()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			t.Fatalf("render independent noise probe: %v: %s", err, exitErr.Stderr)
		}
		t.Fatalf("render independent noise probe: %v", err)
	}
	const sampleBytes = 4
	frameBytes := channels * sampleBytes
	if len(raw) < frameBytes*10 || len(raw)%frameBytes != 0 {
		t.Fatalf("noise probe returned %d bytes for %d channels", len(raw), channels)
	}
	for left := range channels {
		for right := left + 1; right < channels; right++ {
			different := false
			for frame := 0; frame < len(raw)/frameBytes; frame++ {
				base := frame * frameBytes
				leftSample := raw[base+left*sampleBytes : base+(left+1)*sampleBytes]
				rightSample := raw[base+right*sampleBytes : base+(right+1)*sampleBytes]
				if !slices.Equal(leftSample, rightSample) {
					different = true
					break
				}
			}
			if !different {
				t.Fatalf("noise probe channels %d and %d are byte-identical", left, right)
			}
		}
	}
}

func assertHLSSegmentsWithinAudioBudget(t *testing.T, dir string, budget int) {
	t.Helper()
	playlist, err := os.ReadFile(filepath.Join(dir, "index.m3u8")) // #nosec G304 -- dir is a test-owned TempDir.
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(playlist)), "\n")
	segments := 0
	for i, line := range lines {
		if !strings.HasPrefix(line, "#EXTINF:") || i+1 >= len(lines) {
			continue
		}
		duration, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimPrefix(line, "#EXTINF:"), ","), 64)
		if err != nil || duration <= 0 {
			t.Fatalf("invalid EXTINF %q", line)
		}
		segment := lines[i+1]
		if filepath.Base(segment) != segment || !strings.HasSuffix(segment, ".m4s") {
			t.Fatalf("unsafe generated segment reference %q", segment)
		}
		info, err := os.Stat(filepath.Join(dir, segment)) // #nosec G703 -- segment is restricted to one test-owned path component above.
		if err != nil {
			t.Fatal(err)
		}
		bitsPerSecond := int(float64(info.Size()*8) / duration)
		if bitsPerSecond > budget {
			t.Fatalf("segment %s = %d bit/s, exceeds enforced audio+fMP4 budget %d", lines[i+1], bitsPerSecond, budget)
		}
		segments++
	}
	if segments < 3 {
		t.Fatalf("playlist contained only %d measured media segments: %s", segments, playlist)
	}
}
