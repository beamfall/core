//go:build io_e2e

package ioe2e

import (
	"testing"

	"github.com/beamfall/core/internal/ffmpeg"
)

// io:ffmpeg-probe-keyframes
func TestProbeKeyframesJourney(t *testing.T) {
	r := newRunner(t)
	src := fixtures(t).Path("av_basic")

	index, err := r.ProbeKeyframes(ctx(t), src)
	if err != nil {
		t.Fatalf("ProbeKeyframes(%s): %v", src, err)
	}
	if len(index.Keyframes) == 0 {
		t.Fatalf("ProbeKeyframes(%s): no keyframes", src)
	}
	if index.Duration <= 0 {
		t.Fatalf("ProbeKeyframes(%s): duration %v, want > 0", src, index.Duration)
	}
	for i := 1; i < len(index.Keyframes); i++ {
		if index.Keyframes[i] <= index.Keyframes[i-1] {
			t.Fatalf("keyframes not strictly increasing at %d: %v", i, index.Keyframes)
		}
	}
}

// io:ffmpeg-probe-copy-peak
func TestProbeCopyPeakJourney(t *testing.T) {
	r := newRunner(t)
	src := fixtures(t).Path("av_basic")

	peak, err := r.ProbeCopyPeak(ctx(t), src)
	if err != nil {
		t.Fatalf("ProbeCopyPeak(%s): %v", src, err)
	}
	if peak.Segments <= 0 {
		t.Fatalf("ProbeCopyPeak(%s): %d segments, want > 0", src, peak.Segments)
	}
	if peak.AverageBitsPerSecond <= 0 {
		t.Fatalf("ProbeCopyPeak(%s): average %d bit/s, want > 0", src, peak.AverageBitsPerSecond)
	}
	if peak.PeakBitsPerSecond < peak.AverageBitsPerSecond {
		t.Fatalf("ProbeCopyPeak(%s): peak %d below average %d", src, peak.PeakBitsPerSecond, peak.AverageBitsPerSecond)
	}
}

// io:ffmpeg-start-hls-keyframe-segments
func TestStartHLSKeyframeSegmentsJourney(t *testing.T) {
	r := newRunner(t)
	src := fixtures(t).Path("av_basic")
	dir := t.TempDir()

	proc, err := r.StartHLSKeyframeSegments(ctx(t), src, dir, 0, 0, ffmpeg.Rendition{CopyVideo: true})
	if err != nil {
		t.Fatalf("StartHLSKeyframeSegments(%s): %v", src, err)
	}
	defer proc.Stop()

	waitForSegments(t, dir)
	_, segs := hlsArtifacts(t, dir, "live.m3u8")
	if len(segs) == 0 {
		t.Fatalf("no .m4s segments in %s after polling", dir)
	}
	requireNonEmptyFile(t, segs[0])
}

// io:ffmpeg-probe-copy-peak
func TestProbeCopyPeakJourney(t *testing.T) {
	r := newRunner(t)
	src := fixtures(t).Path("av_basic")

	peak, err := r.ProbeCopyPeak(ctx(t), src)
	if err != nil {
		t.Fatalf("ProbeCopyPeak(%s): %v", src, err)
	}
	if peak.Algorithm != ffmpeg.CopyPeakAlgorithmVersion {
		t.Fatalf("ProbeCopyPeak(%s): algorithm %d, want %d", src, peak.Algorithm, ffmpeg.CopyPeakAlgorithmVersion)
	}
	if peak.Segments == 0 || peak.Duration <= 0 {
		t.Fatalf("ProbeCopyPeak(%s): segments %d duration %v, want both > 0", src, peak.Segments, peak.Duration)
	}
	if peak.PeakBitsPerSecond <= 0 || peak.AverageBitsPerSecond <= 0 {
		t.Fatalf("ProbeCopyPeak(%s): peak %d average %d, want both > 0", src, peak.PeakBitsPerSecond, peak.AverageBitsPerSecond)
	}
}
