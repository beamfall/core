//go:build darwin || linux

package skipdetect

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// A group spanning two claims must not decode the same fixed windows for
// every pair. Silent loudness keeps the variable-range confirmation out of
// the count, while the spectral fixture has a real intro and credits.
func TestSweepReusesSignaturesAcrossClaims(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(ctx, storetest.MigratedDataDir(t), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	lib, err := st.CreateUngrantedLibraryWithRoots(ctx, "Local", false, "", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	enable(t, st, lib.ID)
	det := &fakeDetector{framesByPath: map[string][]uint32{}, fingerprintByPath: map[string][]float64{}}
	var ids []store.MediaID
	for i := range 4 {
		m, path := seedVideo(t, st, lib.ID, fmt.Sprintf("part-%d", i), 1800)
		det.framesByPath[path] = join(noise(1, 30), noise(uint64(2+i), 1710), noise(7, 60))
		det.fingerprintByPath[path] = make([]float64, 1800)
		ids = append(ids, m.ID)
	}
	linkOrderedContainer(t, st, lib.ID, "container-cache", ids...)
	job, err := NewSweepJob(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.EnqueueJob(ctx, job); err != nil {
		t.Fatal(err)
	}
	job, err = st.ClaimNextJob(ctx, "worker", nil, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	handle := SweepHandler(NewService(st, det))
	result, err := handle(ctx, job)
	if !errors.Is(err, jobs.ErrYielded) {
		t.Fatalf("first claim: %v", err)
	}
	job.Checkpoint = result.Checkpoint
	if _, err := handle(ctx, job); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		markers := markersOf(t, st, id)
		wantSegment(t, markers, "intro", 0, 30)
		wantSegment(t, markers, "credits", 1740, 1800)
	}
	// Four heads, four tails, two opening and three full loudness reads.
	if got := det.fingerprintCalls + det.tailCalls; got != 13 {
		t.Fatalf("decoded %d windows across four items, want 13", got)
	}
}

func signatureTestFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSignatureCacheFileChanges(t *testing.T) {
	path := signatureTestFile(t)
	c := &signatureCache[uint32]{maxSamples: 10}
	var calls uint32
	check := func(want uint32, during func()) {
		t.Helper()
		samples, err := c.read(t.Context(), path, signatureKey{windows: 1}, func() ([]uint32, error) {
			calls++
			if during != nil {
				during()
			}
			return []uint32{calls}, nil
		})
		if err != nil || len(samples) != 1 || samples[0] != want || calls != want {
			t.Fatalf("samples %v, err %v after %d calls, want %d", samples, err, calls, want)
		}
	}
	check(1, nil)
	check(1, nil)

	// Replace with another file of the exact same size and timestamp.
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	other := signatureTestFile(t)
	if err := os.Chtimes(other, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(other, path); err != nil {
		t.Fatal(err)
	}
	check(2, nil)
	if err := os.Truncate(path, 4); err != nil {
		t.Fatal(err)
	}
	check(3, func() {
		if err := os.Truncate(path, 3); err != nil {
			t.Fatal(err)
		}
	})
	if len(c.items) != 2 {
		t.Fatal("stored an unstable decode")
	}
	check(4, nil)
	check(4, nil)
}

func TestSignatureCacheFailedReadsAndCancellation(t *testing.T) {
	path := signatureTestFile(t)
	c := &signatureCache[float64]{maxSamples: 8}
	key := signatureKey{windows: 4}
	cancelled, cancel := context.WithCancel(t.Context())
	if _, err := c.read(cancelled, path, key, func() ([]float64, error) {
		cancel()
		return []float64{1}, nil
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel during decode: %v", err)
	}
	failure := errors.New("decoder failed")
	if _, err := c.read(t.Context(), path, key, func() ([]float64, error) {
		return []float64{2}, failure
	}); !errors.Is(err, failure) {
		t.Fatalf("decode error lost: %v", err)
	}
	if len(c.items) != 0 {
		t.Fatal("cached a failed or canceled read")
	}
	if _, err := c.read(t.Context(), path, key, func() ([]float64, error) {
		return []float64{3}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.read(cancelled, path, key, func() ([]float64, error) {
		t.Fatal("decoded after cancellation")
		return nil, nil
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled hit: %v", err)
	}
}

func TestSignatureCacheBudgetAndOrder(t *testing.T) {
	path := signatureTestFile(t)
	c := &signatureCache[uint32]{maxSamples: 4}
	calls := 0
	for _, step := range []struct{ windows, wantCalls int }{{1, 1}, {2, 2}, {1, 2}, {3, 3}, {1, 3}, {5, 4}, {5, 5}, {1, 5}, {2, 6}} {
		key := signatureKey{windows: step.windows}
		_, err := c.read(t.Context(), path, key, func() ([]uint32, error) {
			calls++
			return make([]uint32, step.windows, 100), nil
		})
		if err != nil || calls != step.wantCalls || c.samples > c.maxSamples {
			t.Fatalf("step %+v: err %v, calls %d, samples %d", step, err, calls, c.samples)
		}
		for _, item := range c.items {
			if cap(item.Value.(signatureEntry[uint32]).values) > c.maxSamples {
				t.Fatal("retained oversized allocation")
			}
		}
	}
	c.clear()
	if c.samples != 0 || len(c.items) != 0 || c.order.Len() != 0 {
		t.Fatal("sweep completion retained cache entries")
	}
}
