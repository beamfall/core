package playback

import (
	"context"
	"testing"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
)

// fixedCopyPeak answers every fingerprint with a measured 5 Mbit/s peak, so
// audio-copy tests exercise session mechanics without a scan. Evidence-gate
// tests call realCopyPeakFacts.
type fixedCopyPeak struct{}

func (fixedCopyPeak) CopyPeakFactFor(_ context.Context, fp string, alg int) (store.CopyPeakFact, bool, error) {
	return store.CopyPeakFact{ContentFingerprint: fp, Algorithm: alg, PeakBitsPerSecond: 5_000_000}, alg == ffmpeg.CopyPeakAlgorithmVersion, nil
}

func init() {
	copyPeakFactsFor = func(*store.Store) copyPeakFacts { return fixedCopyPeak{} }
}

func realCopyPeakFacts(t *testing.T) {
	t.Helper()
	prev := copyPeakFactsFor
	copyPeakFactsFor = func(st *store.Store) copyPeakFacts { return st }
	t.Cleanup(func() { copyPeakFactsFor = prev })
}

// copyEvidenceCaps are byte-layer caps carrying valid copy-peak evidence, the
// default for fixtures that exercise audio-copy sessions.
func copyEvidenceCaps() ladderCaps {
	return ladderCaps{CopyPeakBPS: 5_000_000, CopyPeakAlgorithm: ffmpeg.CopyPeakAlgorithmVersion}
}
