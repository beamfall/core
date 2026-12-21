package ffmpeg

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

// pkt renders one ffprobe packet line.
func pkt(pts, dts float64, dur float64, size int, key bool) string {
	flags := "__"
	if key {
		flags = "K_"
	}
	return fmt.Sprintf("%.6f,%.6f,%.6f,%d,%s\n", pts, dts, dur, size, flags)
}

// gop writes seconds of 1-fps packets starting at t, the first a keyframe.
func gop(b *strings.Builder, t float64, seconds, keySize, size int) {
	for i := 0; i < seconds; i++ {
		s := size
		if i == 0 {
			s = keySize
		}
		b.WriteString(pkt(t+float64(i), t+float64(i), 1, s, i == 0))
	}
}

func TestCopyPeakHighVBRSegmentExceedsAverage(t *testing.T) {
	var b strings.Builder
	// 5 segments of 4s: four light (400 kB total) and one heavy (4 MB).
	for i := range 5 {
		size := 100_000
		if i == 2 {
			size = 1_000_000
		}
		gop(&b, float64(i*4), 4, size, size)
	}
	got, err := AnalyzeCopyPeak(strings.NewReader(b.String()), 0)
	if err != nil {
		t.Fatal(err)
	}
	if got.Segments != 5 || got.Duration != 20*time.Second {
		t.Fatalf("segments=%d duration=%v", got.Segments, got.Duration)
	}
	if want := int64(4 * 1_000_000 * 8 / 4); got.PeakBitsPerSecond != want {
		t.Fatalf("peak = %d, want %d", got.PeakBitsPerSecond, want)
	}
	if got.PeakBitsPerSecond < 3*got.AverageBitsPerSecond {
		t.Fatalf("peak %d should far exceed average %d", got.PeakBitsPerSecond, got.AverageBitsPerSecond)
	}
}

func TestCopyPeakCutsOnlyAtKeyframesPastTarget(t *testing.T) {
	var b strings.Builder
	gop(&b, 0, 2, 1000, 1000) // keyframe at 0, 2s GOP
	gop(&b, 2, 2, 1000, 1000) // keyframe at 2s: <4s, no cut; keyframe at 4s cuts
	gop(&b, 4, 3, 1000, 1000) // short final segment
	got, err := AnalyzeCopyPeak(strings.NewReader(b.String()), 0)
	if err != nil {
		t.Fatal(err)
	}
	if got.Segments != 2 {
		t.Fatalf("segments = %d, want 2 (4s then 3s)", got.Segments)
	}
}

func TestCopyPeakFinalShortSegmentCounts(t *testing.T) {
	var b strings.Builder
	gop(&b, 0, 4, 1000, 1000)
	b.WriteString(pkt(4, 4, 0.5, 500_000, true)) // 0.5s tail holding 4 Mbit
	got, err := AnalyzeCopyPeak(strings.NewReader(b.String()), 0)
	if err != nil {
		t.Fatal(err)
	}
	if want := int64(8_000_000); got.PeakBitsPerSecond != want {
		t.Fatalf("peak = %d, want %d", got.PeakBitsPerSecond, want)
	}
}

func TestCopyPeakReorderedPTSUsesDTS(t *testing.T) {
	// B-frame stream: pts runs ahead of dts but dts is monotonic.
	in := "0.083,0.000,0.041,1000,K_\n0.208,0.041,0.041,500,__\n0.125,0.083,0.041,500,__\n"
	if _, err := AnalyzeCopyPeak(strings.NewReader(in), 0); err != nil {
		t.Fatalf("reordered pts rejected: %v", err)
	}
}

func TestCopyPeakRejectsUntrustworthyInput(t *testing.T) {
	cases := map[string]struct {
		in   string
		want error
	}{
		"empty":         {"", ErrCopyPeakNoVideo},
		"no keyframe":   {pkt(0, 0, 1, 10, false), ErrCopyPeakNoVideo},
		"negative size": {"0,0,1,-5,K_\n", ErrCopyPeakMalformed},
		"huge size":     {"0,0,1,99999999999,K_\n", ErrCopyPeakMalformed},
		"bad fields":    {"0,0,K_\n", ErrCopyPeakMalformed},
		"nan dts":       {"NaN,NaN,1,10,K_\n", ErrCopyPeakTimestamps},
		"missing ts":    {"N/A,N/A,1,10,K_\n", ErrCopyPeakTimestamps},
		"backwards":     {pkt(5, 5, 1, 10, true) + pkt(4, 4, 1, 10, false), ErrCopyPeakTimestamps},
		"zero span":     {"0,0,0,10,K_\n", ErrCopyPeakTimestamps},
		"negative dur":  {"0,0,-1,10,K_\n", ErrCopyPeakMalformed},
		"inf":           {"0,Inf,1,10,K_\n", ErrCopyPeakTimestamps},
		"overlong line": {strings.Repeat("9", 4096) + "\n", ErrCopyPeakMalformed},
	}
	for name, tc := range cases {
		if _, err := AnalyzeCopyPeak(strings.NewReader(tc.in), 0); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", name, err, tc.want)
		}
	}
}

func TestCopyPeakNeverWrapsOrUnderstates(t *testing.T) {
	if got := ceilRate(math.MaxUint64, time.Nanosecond); got != math.MaxInt64 {
		t.Fatalf("overflow rate = %d, want saturation", got)
	}
	if got := ceilRate(1, 10*time.Second); got != 1 {
		t.Fatalf("sub-bit rate rounds down to %d, must round up to 1", got)
	}
	if got := satAdd(math.MaxUint64, 5); got != math.MaxUint64 {
		t.Fatalf("satAdd wrapped: %d", got)
	}
}

func TestCopyPeakMemoryIsConstantInSourceLength(t *testing.T) {
	// 300k packets would fail if the analyzer buffered packets.
	var b strings.Builder
	for i := range 300_000 {
		t0 := float64(i) / 1000
		b.WriteString(pkt(t0, t0, 0.001, 100, i%1000 == 0))
	}
	if _, err := AnalyzeCopyPeak(strings.NewReader(b.String()), 0); err != nil {
		t.Fatal(err)
	}
}

func TestCopyPeakAcceptsFFprobeSectionPrefix(t *testing.T) {
	in := "packet,0.000000,-0.080000,0.040000,1909,K__\npacket,0.160000,-0.040000,0.040000,434,___\n"
	if _, err := AnalyzeCopyPeak(strings.NewReader(in), 0); err != nil {
		t.Fatal(err)
	}
}

func TestCopyPeakLeadingReorderedPresentationTimes(t *testing.T) {
	// Matroska H.264 can omit DTS until the decoder reorder buffer fills.
	const prefix = "packet,0,N/A,0.02,100,K__\npacket,0.16,N/A,0.02,200,___\npacket,0.08,N/A,0.02,300,___\n"
	in := prefix + pkt(.04, 0, .02, 400, false) + pkt(4, 3.94, 1, 100, true)
	got, err := AnalyzeCopyPeak(strings.NewReader(in), 0)
	if err != nil {
		t.Fatal(err)
	}
	if got.Segments != 2 || got.Duration != 5*time.Second || got.PeakBitsPerSecond != 2000 || got.AverageBitsPerSecond != 1760 {
		t.Fatalf("all pre-roll bytes must count in the first measured segment: %+v", got)
	}
	for name, bad := range map[string]string{
		"missing duration":  strings.Replace(in, "N/A,0.02", "N/A,N/A", 1),
		"mismatched anchor": prefix + pkt(.04, .02, .02, 100, false),
		"unresolved":        prefix,
		"before start":      prefix + pkt(.04, -.02, .02, 100, false),
		"keyframe in gap":   prefix + "0.12,N/A,0.02,100,K__\n" + pkt(.04, 0, .02, 100, false),
		"regressing DTS":    in + pkt(5, 3, 1, 100, false),
		"late gap":          pkt(0, 0, 1, 100, true) + "1,N/A,1,100,__\n" + pkt(2, .5, 1, 100, false),
		"excessive gap":     prefix + strings.Repeat("0.12,N/A,0.02,100,__\n", 17) + pkt(.04, 0, .02, 100, false),
	} {
		if _, err := AnalyzeCopyPeak(strings.NewReader(bad), 0); !errors.Is(err, ErrCopyPeakTimestamps) {
			t.Errorf("%s: got %v, want timestamps error", name, err)
		}
	}
}
