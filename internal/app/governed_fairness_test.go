package app

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/governor"
	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/store"
)

// TestGovernedSweepHandsBudgetSlotToWaitingKind is the CORE-4040 owner report
// through the wrapper the job registry uses: asset-catch-up yields at every
// batch with no retry delay, as genassets.CatchUpHandler does, while
// artwork-sweep is refused the one slot. Within a bounded number of minutes
// the catch-up's claim must be refused and artwork-sweep must run.
func TestGovernedSweepHandsBudgetSlotToWaitingKind(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	now := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		defer mu.Unlock()
		now = now.Add(d)
	}
	g := governor.NewWithOptions(governor.Options{BackgroundCPUBudget: 1, Now: clock})
	ctx := context.Background()
	catchUpJob := store.Job{ID: "catch-up-1", Kind: "asset-catch-up"}
	artworkJob := store.Job{ID: "artwork-1", Kind: "artwork-sweep"}

	artworkRuns := 0
	artwork := governedSweep(g, nil, func(context.Context, store.Job) (jobs.Result, error) {
		artworkRuns++
		return jobs.Result{Checkpoint: []byte("artwork-done")}, nil
	})
	catchUpRuns := 0
	catchUp := governedSweep(g, nil, func(ctx context.Context, _ store.Job) (jobs.Result, error) {
		catchUpRuns++
		// While the catch-up holds the slot, artwork-sweep's retry is refused
		// and re-queued for later.
		result, err := artwork(ctx, artworkJob)
		if !errors.Is(err, jobs.ErrYielded) || result.RunAfter.IsZero() {
			t.Fatalf("artwork-sweep while the slot is held = (%+v, %v), want a delayed yield", result, err)
		}
		return jobs.Result{}, jobs.ErrYielded // batch boundary, re-queued at once
	})

	refusedAt := -1
	for minute := 0; minute <= 10; minute++ {
		before := catchUpRuns
		result, err := catchUp(ctx, catchUpJob)
		if !errors.Is(err, jobs.ErrYielded) {
			t.Fatalf("catch-up batch %d err = %v, want a yield", minute, err)
		}
		if catchUpRuns == before {
			if result.RunAfter.IsZero() {
				t.Fatal("refused catch-up re-queued with no retry delay")
			}
			refusedAt = minute
			break
		}
		advance(time.Minute)
	}
	if refusedAt < 0 {
		t.Fatalf("asset-catch-up kept the slot for 10 minutes over %d batches while artwork-sweep waited", catchUpRuns)
	}
	if refusedAt == 0 {
		t.Fatal("asset-catch-up refused at once, want it to keep the slot for a turn")
	}
	result, err := artwork(ctx, artworkJob)
	if err != nil || string(result.Checkpoint) != "artwork-done" || artworkRuns != 1 {
		t.Fatalf("artwork-sweep after the handoff = (%+v, %v), runs = %d, want it to run", result, err, artworkRuns)
	}
}
