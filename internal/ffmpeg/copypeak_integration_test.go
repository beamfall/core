package ffmpeg

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// TestProbeCopyPeakMatchesRealCopyHLSSegments builds a VBR-ish H.264 source,
// stream-copies it through the real HLS muxer at the production 4s target, and
// requires the analyzer's segment count to match and its peak to cover every
// real segment's video payload (a segment file adds only container overhead).
func TestProbeCopyPeakMatchesRealCopyHLSSegments(t *testing.T) {
	bin, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is unavailable")
	}
	for _, container := range []string{"mp4", "mkv"} {
		t.Run(container, func(t *testing.T) {
			checkCopyPeakHLS(t, bin, container)
		})
	}
}

func checkCopyPeakHLS(t *testing.T, bin, container string) {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "src."+container)
	gen := []string{"-v", "error", "-f", "lavfi", "-i", "testsrc2=size=320x240:rate=25:duration=14",
		"-c:v", "libx264", "-g", "50", "-keyint_min", "50", "-sc_threshold", "0", "-bf", "2", "-y", src}
	if out, err := exec.CommandContext(t.Context(), bin, gen...).CombinedOutput(); err != nil { // #nosec G204 -- resolved ffmpeg and fixed argv.
		t.Skipf("libx264 unavailable: %v: %s", err, out)
	}
	peak, err := New().ProbeCopyPeak(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	segDir := filepath.Join(dir, "hls")
	if err := os.Mkdir(segDir, 0o700); err != nil {
		t.Fatal(err)
	}
	mux := []string{"-v", "error", "-i", src, "-c", "copy", "-f", "hls", "-hls_time", "4", "-hls_playlist_type", "vod",
		"-hls_segment_type", "fmp4", "-hls_segment_filename", filepath.Join(segDir, "seg%d.m4s"), filepath.Join(segDir, "index.m3u8")}
	if out, err := exec.CommandContext(t.Context(), bin, mux...).CombinedOutput(); err != nil { // #nosec G204 -- resolved ffmpeg and fixed argv.
		t.Fatalf("copy hls: %v: %s", err, out)
	}
	segs, _ := filepath.Glob(filepath.Join(segDir, "seg*.m4s"))
	if peak.Segments != len(segs) {
		t.Fatalf("analyzer segments = %d, real muxer wrote %d", peak.Segments, len(segs))
	}
	var largest int64
	for _, s := range segs {
		info, err := os.Stat(s)
		if err != nil {
			t.Fatal(err)
		}
		largest = max(largest, info.Size())
	}
	// The largest real segment (payload + a few hundred bytes of boxes) over the
	// 4s target must not exceed the analyzed peak by more than that overhead.
	slack := int64(2048) * 8 * int64(time.Second) / int64(4*time.Second)
	if realPeak := largest * 8 / 4; peak.PeakBitsPerSecond+slack < realPeak {
		t.Fatalf("analyzed peak %d understates real segment rate %d", peak.PeakBitsPerSecond, realPeak)
	}
	if peak.PeakBitsPerSecond < peak.AverageBitsPerSecond {
		t.Fatalf("peak %d below average %d", peak.PeakBitsPerSecond, peak.AverageBitsPerSecond)
	}
}
