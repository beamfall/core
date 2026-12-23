package genassets

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"sync"
	"testing"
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
