package genassets

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/beamfall/core/internal/store"
)

func TestEnsureWaveformGeneratesMissingEnvelopeOnce(t *testing.T) {
	// feature:waveform feature:generated-assets
	gen := &fakeGen{waveformSamples: []float64{0.2, 0.8, 0.4}}
	svc, st, _ := newTestService(t, gen)
	track := filepath.Join(t.TempDir(), "track.bin")
	if err := os.WriteFile(track, []byte("audio demand"), 0o600); err != nil {
		t.Fatal(err)
	}
	media, fingerprint := seedAudioMedia(t, st, track, "Demand Track")

	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			svc.EnsureWaveform(context.Background(), media.ID, fingerprint)
		}()
	}
	wg.Wait()
	if _, err := svc.AssetPath(fingerprint, WaveformName); err != nil {
		t.Fatalf("waveform not generated on demand: %v", err)
	}
	if gen.waveformCalls != 1 {
		t.Fatalf("waveform generations = %d, want 1 shared by concurrent requests", gen.waveformCalls)
	}
	svc.EnsureWaveform(context.Background(), media.ID, fingerprint)
	if gen.waveformCalls != 1 {
		t.Fatalf("an existing waveform was regenerated: %d calls", gen.waveformCalls)
	}
}

func TestEnsureWaveformLeavesVideoWithoutEnvelope(t *testing.T) {
	// feature:waveform feature:generated-assets
	gen := &fakeGen{waveformSamples: []float64{0.5}}
	svc, _, fingerprint := newTestService(t, gen)
	svc.EnsureWaveform(context.Background(), "media-alpha", fingerprint)
	if _, ok := svc.WaveformAsset(fingerprint); ok {
		t.Fatal("video Media got a waveform on demand")
	}
	if gen.waveformCalls != 0 {
		t.Fatalf("waveform generations = %d, want 0 for video", gen.waveformCalls)
	}
}

func TestNormalizeWaveformSanitizesNonFiniteSamples(t *testing.T) {
	samples := []float64{math.NaN(), -0.5, math.Inf(1), 0.25, 1.0, math.Inf(-1)}
	points := normalizeWaveform(bucketWaveform(samples, WaveformPoints))
	if len(points) != len(samples) {
		t.Fatalf("len(points) = %d, want %d", len(points), len(samples))
	}
	for i, p := range points {
		if math.IsNaN(p) || math.IsInf(p, 0) || p < 0 || p > 1 {
			t.Fatalf("point[%d] = %v, want finite in [0,1]", i, p)
		}
	}
	if points[4] != 1.0 || points[3] != 0.25 {
		t.Fatalf("points = %v, want [0 0 0 0.25 1 0]", points)
	}
}

func TestNegativeFailureCacheSkipsRepeatedFailures(t *testing.T) {
	gen := &fakeGen{waveformErr: errors.New("corrupt audio")}
	svc, st, _ := newTestService(t, gen)
	track := filepath.Join(t.TempDir(), "track.bin")
	if err := os.WriteFile(track, []byte("bad audio"), 0o600); err != nil {
		t.Fatal(err)
	}
	media, fingerprint := seedAudioMedia(t, st, track, "Bad Track")

	svc.EnsureWaveform(context.Background(), media.ID, fingerprint)
	svc.EnsureWaveform(context.Background(), media.ID, fingerprint)
	if gen.waveformCalls != 1 {
		t.Fatalf("EnsureWaveform called generator %d times after failure, want 1", gen.waveformCalls)
	}
	// Sweep also respects the negative failure cache.
	if failed := generateMediaAssets(context.Background(), svc, media.ID); !failed {
		t.Fatal("generateMediaAssets = false, want true")
	}
	if gen.waveformCalls != 1 {
		t.Fatalf("sweep called generator %d times after cached failure, want 1", gen.waveformCalls)
	}
}

// A failure on the Version a sweep fell back to says nothing about the primary:
// once the primary is back on disk the next sweep tries it, while the failed
// Version itself stays skipped.
func TestSweepRecordsFailureAgainstTheSourceItUsed(t *testing.T) {
	gen := &fakeGen{waveformErr: errors.New("corrupt audio")}
	svc, st, _ := newTestService(t, gen)
	dir := t.TempDir()
	primary, alternate := filepath.Join(dir, "primary.bin"), filepath.Join(dir, "alternate.bin")
	for _, path := range []string{primary, alternate} {
		if err := os.WriteFile(path, []byte(path), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	media, primaryFP := seedAudioMedia(t, st, primary, "Two Versions")
	if err := st.AddMediaFileVersion(t.Context(), media.ID, store.MediaFile{
		Path: alternate, ContentFingerprint: "sha256:alternate", VersionLabel: "alt",
	}, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(primary, primary+".away"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if !generateMediaAssets(t.Context(), svc, media.ID) {
			t.Fatal("sweep over the corrupt alternate reported success")
		}
	}
	if gen.waveformCalls != 1 {
		t.Fatalf("alternate tried %d times, want 1", gen.waveformCalls)
	}

	if err := os.Rename(primary+".away", primary); err != nil {
		t.Fatal(err)
	}
	gen.waveformErr, gen.waveformSamples = nil, []float64{0.5, 1}
	generateMediaAssets(t.Context(), svc, media.ID)
	if _, ok := svc.WaveformAsset(primaryFP); !ok {
		t.Fatal("returned primary was skipped for the alternate's failure")
	}
}
