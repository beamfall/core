package store

import (
	"testing"
	"time"
)

func TestCopyPeakFactRoundTripAndRejectsInvalid(t *testing.T) {
	t.Parallel()
	s := openSeeded(t)
	ctx := t.Context()
	if _, ok, err := s.CopyPeakFactFor(ctx, "fp", 1); err != nil || ok {
		t.Fatalf("empty store: ok=%v err=%v", ok, err)
	}
	f := CopyPeakFact{ContentFingerprint: "fp", Algorithm: 1, PeakBitsPerSecond: 250_000_000, AverageBitsPerSec: 9_000_000,
		Segments: 5, Duration: 20 * time.Second, MeasuredAt: time.UnixMilli(1_700_000_000_000)}
	if err := s.PutCopyPeakFact(ctx, f); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.CopyPeakFactFor(ctx, "fp", 1)
	if err != nil || !ok || got.PeakBitsPerSecond != f.PeakBitsPerSecond || got.Duration != f.Duration {
		t.Fatalf("round trip = %+v ok=%v err=%v", got, ok, err)
	}
	if _, ok, _ := s.CopyPeakFactFor(ctx, "fp", 2); ok {
		t.Fatal("other algorithm version must not match")
	}
	for _, bad := range []CopyPeakFact{
		{ContentFingerprint: "fp", Algorithm: 1, PeakBitsPerSecond: 0, Segments: 1, Duration: time.Second},
		{ContentFingerprint: "fp", Algorithm: 1, PeakBitsPerSecond: -5, Segments: 1, Duration: time.Second},
		{ContentFingerprint: "", Algorithm: 1, PeakBitsPerSecond: 5, Segments: 1, Duration: time.Second},
		{ContentFingerprint: "fp", Algorithm: 1, PeakBitsPerSecond: 5, Segments: 0, Duration: time.Second},
	} {
		if err := s.PutCopyPeakFact(ctx, bad); err == nil {
			t.Fatalf("accepted invalid fact %+v", bad)
		}
	}
}
