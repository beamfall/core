package ffmpeg

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestProbeKeyframesFastMatchesFFprobeOnMP4AndMKV(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}
	r := New()
	dir := t.TempDir()
	for _, ext := range []string{".mp4", ".mkv"} {
		src := filepath.Join(dir, "sample"+ext)
		cmd := r.hardenedCommand(context.Background(), "ffmpeg", nil, []string{dir}, []string{
			"-v", "error", "-y",
			"-f", "lavfi", "-i", "testsrc2=size=160x90:rate=24:duration=12",
			"-c:v", "libx264", "-preset", "ultrafast",
			"-g", "96", "-keyint_min", "96", "-sc_threshold", "0",
			src,
		})
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("synthesize %s: %v\n%s", ext, err, out)
		}
		fastIdx, ok := probeKeyframesFast(src)
		if !ok {
			t.Fatalf("probeKeyframesFast(%s) returned false", ext)
		}
		if len(fastIdx.Keyframes) < 3 {
			t.Fatalf("probeKeyframesFast(%s) keyframes = %v, want >= 3", ext, fastIdx.Keyframes)
		}
		if fastIdx.Keyframes[0] != 0 {
			t.Fatalf("probeKeyframesFast(%s) first keyframe = %v, want 0", ext, fastIdx.Keyframes[0])
		}
		if fastIdx.Duration < 11_900_000_000 {
			t.Fatalf("probeKeyframesFast(%s) duration = %v, want ~12s", ext, fastIdx.Duration)
		}
	}
}

// TestProbeKeyframesCountsFromTheContainerStart pins the keyframe index to
// ffprobe's reading when a Matroska container starts away from zero
// (CORE-3506). A track's CodecDelay moves the start below zero under FFmpeg 8
// (Opus and primed AAC) and the index counts from that start, not from the
// absolute cue times, so the cue-only fast path must leave such files to ffprobe.
func TestProbeKeyframesCountsFromTheContainerStart(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not installed", tool)
		}
	}
	dir := t.TempDir()
	for _, tc := range []struct {
		name, shift, audio string
	}{
		{"codec delay below zero", "0", "libopus"},
		{"start above zero", "0.5", "aac"},
	} {
		src := filepath.Join(dir, tc.name+".mkv")
		out, err := exec.Command("ffmpeg", "-v", "error", "-y", // #nosec G204 -- fixed argv, temp paths
			"-itsoffset", tc.shift, "-f", "lavfi", "-i", "testsrc2=size=160x90:rate=24:duration=12",
			"-itsoffset", tc.shift, "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=12",
			"-c:v", "libx264", "-preset", "ultrafast", "-g", "48", "-keyint_min", "48", "-sc_threshold", "0",
			"-c:a", tc.audio, src).CombinedOutput()
		if err != nil {
			t.Skipf("%s fixture unavailable: %v\n%s", tc.name, err, out)
		}
		csv, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "v:0", // #nosec G204 -- fixed argv, temp path
			"-show_entries", "packet=pts,dts,flags:stream=time_base:format=start_time,duration",
			"-of", "csv=p=1", "--", src).Output()
		if err != nil {
			t.Fatal(err)
		}
		want, err := ParseKeyframeCSV(csv)
		if err != nil {
			t.Fatal(err)
		}
		got, err := New().ProbeKeyframes(context.Background(), src)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Keyframes) != len(want.Keyframes) {
			t.Fatalf("%s: fast %v, ffprobe %v", tc.name, got.Keyframes, want.Keyframes)
		}
		for i := range want.Keyframes {
			if d := got.Keyframes[i] - want.Keyframes[i]; d < -time.Millisecond || d > time.Millisecond {
				t.Fatalf("%s: fast %v, ffprobe %v", tc.name, got.Keyframes, want.Keyframes)
			}
		}
	}
}

func mp4Box(tag string, payload []byte) []byte {
	out := make([]byte, 8+len(payload))
	n := uint32(len(out))                                                          //nolint:gosec // G115: tiny synthetic test box
	out[0], out[1], out[2], out[3] = byte(n>>24), byte(n>>16), byte(n>>8), byte(n) //nolint:gosec // G115: big-endian byte extraction
	copy(out[4:8], tag)
	copy(out[8:], payload)
	return out
}

func mp4FullBox(tag string, version byte, payload []byte) []byte {
	full := make([]byte, 4+len(payload))
	full[0] = version
	copy(full[4:], payload)
	return mp4Box(tag, full)
}

func TestRoundUpMicrosOverflow(t *testing.T) {
	// Large values that previously overflowed num*1_000_000 before dividing by den.
	if got, ok := roundUpMicros(1<<50, 1<<50); !ok || got != time.Second {
		t.Fatalf("roundUpMicros(1<<50, 1<<50) = (%v, %v), want (1s, true)", got, ok)
	}
	// Values exceeding max time.Duration (~292 years) must fail closed.
	if _, ok := roundUpMicros(1<<62, 1); ok {
		t.Fatal("roundUpMicros(1<<62, 1) succeeded, want overflow rejection")
	}
}

func TestParseMP4VideoTrakRejectsMalformedSttsCttsWithoutSpinning(t *testing.T) {
	// Minimal mdhd (v0, timescale=1000, duration=1000) + hdlr (vide).
	mdhd := make([]byte, 20)
	mdhd[10], mdhd[11] = 0x03, 0xe8 // timescale 1000
	mdhd[14], mdhd[15] = 0x03, 0xe8 // duration 1000
	hdlr := make([]byte, 20)
	copy(hdlr[4:8], "vide")

	cases := []struct {
		name string
		stts []byte
		ctts []byte
		stss []byte
	}{
		{
			name: "stss exceeds stts sample count",
			// 1 entry: count=1, delta=1000
			stts: []byte{0, 0, 0, 1, 0, 0, 0, 1, 0, 0, 0x03, 0xe8},
			// 1 sync sample at index 5 (past total stts count 1)
			stss: []byte{0, 0, 0, 1, 0, 0, 0, 5},
		},
		{
			name: "zero-count stts entry",
			// 1 entry: count=0, delta=1000
			stts: []byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0x03, 0xe8},
			stss: []byte{0, 0, 0, 1, 0, 0, 0, 2},
		},
		{
			name: "zero-count ctts entry",
			stts: []byte{0, 0, 0, 1, 0, 0, 0, 10, 0, 0, 0x03, 0xe8},
			// 1 entry: count=0, offset=0
			ctts: []byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0},
			stss: []byte{0, 0, 0, 1, 0, 0, 0, 2},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stbl []byte
			stbl = append(stbl, mp4FullBox("stts", 0, tc.stts)...)
			if tc.ctts != nil {
				stbl = append(stbl, mp4FullBox("ctts", 0, tc.ctts)...)
			}
			stbl = append(stbl, mp4FullBox("stss", 0, tc.stss)...)
			minf := mp4Box("minf", mp4Box("stbl", stbl))
			var mdia []byte
			mdia = append(mdia, mp4FullBox("mdhd", 0, mdhd)...)
			mdia = append(mdia, mp4FullBox("hdlr", 0, hdlr)...)
			mdia = append(mdia, minf...)
			trak := mp4Box("mdia", mdia)
			if _, _, ok := parseMP4VideoTrak(trak); ok {
				t.Fatalf("parseMP4VideoTrak(%s) = ok, want false", tc.name)
			}
		})
	}
}
