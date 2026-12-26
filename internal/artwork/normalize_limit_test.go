package artwork

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// TestNormalizeArtworkConcurrencyIsBounded is CORE-3748: normalization runs
// outside the artwork locks, so the Service itself bounds how many FFmpeg
// normalizations run at once, and a caller whose context ends while waiting
// for a slot returns without starting one.
func TestNormalizeArtworkConcurrencyIsBounded(t *testing.T) {
	scaler := &gatedScaler{started: make(chan struct{}), release: make(chan struct{})}
	svc := NewService(nil, scaler, t.TempDir())
	const callers = 3 * maxConcurrentNormalizations
	var wg sync.WaitGroup
	errs := make(chan error, callers)
	for range callers {
		wg.Go(func() {
			_, err := svc.normalizeArtwork(t.Context(), "poster.jpg", "media-1", []byte("image"))
			errs <- err
		})
	}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(scaler.release) }) }
	defer func() { release(); wg.Wait() }()
	deadline := time.Now().Add(5 * time.Second)
	for scaler.inFlight.Load() < maxConcurrentNormalizations {
		if time.Now().After(deadline) {
			t.Fatalf("in-flight normalizations = %d, want %d", scaler.inFlight.Load(), maxConcurrentNormalizations)
		}
		time.Sleep(time.Millisecond)
	}
	// Give the waiting callers time to overrun the bound if nothing stops them.
	time.Sleep(50 * time.Millisecond)
	if got := scaler.calls.Load(); got != maxConcurrentNormalizations {
		t.Fatalf("normalizations started while slots were full = %d, want %d", got, maxConcurrentNormalizations)
	}

	// With every slot busy, a cancelled caller gives up instead of waiting.
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := svc.normalizeArtwork(ctx, "poster.jpg", "media-2", []byte("image"))
		done <- err
	}()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled normalization err = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled normalization blocked on a full slot")
	}

	release()
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("normalization err = %v", err)
		}
	}
	if got, peak := scaler.calls.Load(), scaler.peak.Load(); got != callers || peak != maxConcurrentNormalizations {
		t.Fatalf("normalization calls=%d peak=%d, want %d calls at peak %d", got, peak, callers, maxConcurrentNormalizations)
	}
}

func TestFFmpegConcurrencyIsBoundedInDerivativeLocked(t *testing.T) {
	scaler := &gatedScaler{started: make(chan struct{}), release: make(chan struct{})}
	svc := NewService(nil, scaler, t.TempDir())
	const callers = 3 * maxConcurrentFFmpeg
	originals := make([]string, callers)
	for i := range callers {
		p := filepath.Join(t.TempDir(), "poster.jpg")
		if err := os.WriteFile(p, []byte("src"), 0o600); err != nil {
			t.Fatal(err)
		}
		originals[i] = p
	}
	var wg sync.WaitGroup
	for i := range callers {
		wg.Go(func() {
			_, _ = svc.derivativeLocked(t.Context(), originals[i], "owner", SlotPoster, "w320", unguardedArtwork)
		})
	}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(scaler.release) }) }
	defer func() { release(); wg.Wait() }()
	deadline := time.Now().Add(5 * time.Second)
	for scaler.inFlight.Load() < maxConcurrentFFmpeg {
		if time.Now().After(deadline) {
			t.Fatalf("in-flight ffmpeg = %d, want %d", scaler.inFlight.Load(), maxConcurrentFFmpeg)
		}
		time.Sleep(time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	if got := scaler.calls.Load(); got != maxConcurrentFFmpeg {
		t.Fatalf("ffmpeg started while slots full = %d, want %d", got, maxConcurrentFFmpeg)
	}
	release()
	wg.Wait()
	if got, peak := scaler.calls.Load(), scaler.peak.Load(); got != callers || peak != maxConcurrentFFmpeg {
		t.Fatalf("ffmpeg calls=%d peak=%d, want %d at peak %d", got, peak, callers, maxConcurrentFFmpeg)
	}
}

func TestImportEntityPosterNormalizesBeforeEntityPosterMu(t *testing.T) {
	scaler := &gatedScaler{started: make(chan struct{}), release: make(chan struct{})}
	svc := NewService(nil, scaler, t.TempDir())
	done := make(chan error, 1)
	go func() {
		done <- svc.ImportEntityPoster(t.Context(), "entity-a", []byte("img"))
	}()
	select {
	case <-scaler.started:
	case <-time.After(5 * time.Second):
		t.Fatal("ImportEntityPoster did not start normalizeArtwork")
	}
	// entityPosterMu must NOT be held while normalizeArtwork is running.
	acquired := make(chan struct{})
	go func() {
		svc.entityPosterMu.Lock()
		close(acquired)
		svc.entityPosterMu.Unlock()
	}()
	select {
	case <-acquired:
	case <-time.After(2 * time.Second):
		close(scaler.release)
		t.Fatal("entityPosterMu was held while normalizeArtwork was in flight")
	}
	close(scaler.release)
	if err := <-done; err != nil {
		t.Fatalf("ImportEntityPoster = %v", err)
	}
}
