package app

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/beamfall/core/internal/governor"
	"github.com/beamfall/core/internal/store"
)

// TestGovernorStateSurvivesRestart saves a governor's per-kind state to a
// real catalog, reopens it, and restores a new governor from it: yields and
// the waiter carry over, and the slot the first process held is reaped
// (CORE-4184).
func TestGovernorStateSurvivesRestart(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ctx := context.Background()
	st, err := store.Open(ctx, dir, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	first := governor.NewWithOptions(governor.Options{BackgroundCPUBudget: 1})
	if _, ok := first.BeginSweepFor(ctx, "asset-catch-up"); !ok {
		t.Fatal("holder not admitted")
	}
	if _, ok := first.BeginSweepFor(ctx, "artwork-sweep"); ok {
		t.Fatal("waiter admitted past a one-slot budget")
	}
	if err := first.SaveState(ctx, governorStateStore{store: st}); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	st, err = store.Open(ctx, dir, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	second := governor.NewWithOptions(governor.Options{BackgroundCPUBudget: 1})
	restoreGovernorState(ctx, second, st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if second.ActiveGeneration() != 0 {
		t.Fatalf("restored governor holds %d slots, want the dead holder reaped", second.ActiveGeneration())
	}
	if _, ok := second.BeginSweepFor(ctx, "asset-catch-up"); ok {
		t.Fatal("the previous holder took the slot ahead of the restored waiter")
	}
	lease, ok := second.BeginSweepFor(ctx, "artwork-sweep")
	if !ok {
		t.Fatal("the restored waiter was refused the free slot")
	}
	defer lease.Release()
	for _, s := range second.KindStates() {
		if s.Kind == "artwork-sweep" && s.Yields != 1 {
			t.Fatalf("restored yields = %d, want 1", s.Yields)
		}
	}
}
