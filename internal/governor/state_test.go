package governor

import (
	"context"
	"errors"
	"testing"
	"time"
)

type memStateStore struct {
	saved []KindState
	saves int
	err   error
}

func (m *memStateStore) SaveGovernorKindStates(_ context.Context, states []KindState) error {
	if m.err != nil {
		return m.err
	}
	m.saved = append([]KindState(nil), states...)
	m.saves++
	return nil
}

func stateFor(states []KindState, kind string) KindState {
	for _, s := range states {
		if s.Kind == kind {
			return s
		}
	}
	return KindState{}
}

// TestKindStatesReportHoldingWaitingAndYields covers the per-kind state
// (CORE-4184): the holder, the waiter and since when it waits, and one yield
// per refusal and per preemption, a lease preempted twice counting once.
func TestKindStatesReportHoldingWaitingAndYields(t *testing.T) {
	clock := newFakeClock()
	g := NewWithOptions(Options{BackgroundCPUBudget: 1, Now: clock.Now})
	ctx := context.Background()
	holder, ok := g.BeginSweepFor(ctx, "asset-catch-up")
	if !ok {
		t.Fatal("first sweep not admitted")
	}
	refusedAt := clock.Now()
	if _, ok := g.BeginSweepFor(ctx, "artwork-sweep"); ok {
		t.Fatal("second kind admitted past a one-slot budget")
	}
	clock.Advance(30 * time.Second)
	if _, ok := g.BeginSweepFor(ctx, "artwork-sweep"); ok {
		t.Fatal("second kind admitted on retry while the slot is held")
	}
	states := g.KindStates()
	if got := stateFor(states, "asset-catch-up"); got.Holding != 1 || !got.WaitingSince.IsZero() || got.Yields != 0 {
		t.Fatalf("holder state = %+v", got)
	}
	if got := stateFor(states, "artwork-sweep"); got.Holding != 0 || !got.WaitingSince.Equal(refusedAt) || got.Yields != 2 {
		t.Fatalf("waiter state = %+v, want waiting since %v with 2 yields", got, refusedAt)
	}

	transcode := g.BeginTranscode()
	if g.PreemptSweeps() != 1 {
		t.Fatal("PreemptSweeps did not reach the held sweep")
	}
	if got := stateFor(g.KindStates(), "asset-catch-up"); got.Yields != 1 {
		t.Fatalf("a lease preempted twice yields = %d, want 1", got.Yields)
	}
	holder.Release()
	transcode.Release()
	if got := stateFor(g.KindStates(), "asset-catch-up"); got.Holding != 0 {
		t.Fatalf("released holder still holding: %+v", got)
	}
	clock.Advance(waiterTTL + time.Second)
	if got := stateFor(g.KindStates(), "artwork-sweep"); !got.WaitingSince.IsZero() || got.Yields != 2 {
		t.Fatalf("expired waiter state = %+v, want not waiting and yields kept", got)
	}
}

// TestSaveStateWritesOnlyChangesAndRetriesFailures: an unchanged governor
// skips the write, and a failed write is retried on the next call.
func TestSaveStateWritesOnlyChangesAndRetriesFailures(t *testing.T) {
	clock := newFakeClock()
	g := NewWithOptions(Options{BackgroundCPUBudget: 1, Now: clock.Now})
	ctx := context.Background()
	store := &memStateStore{}
	if err := g.SaveState(ctx, store); err != nil || store.saves != 0 {
		t.Fatalf("idle governor saved: saves=%d err=%v", store.saves, err)
	}
	lease, _ := g.BeginGenerationFor(ctx, "convert")
	g.BeginGenerationFor(ctx, "label-map")
	store.err = errors.New("disk full")
	if err := g.SaveState(ctx, store); err == nil {
		t.Fatal("failed save reported success")
	}
	store.err = nil
	if err := g.SaveState(ctx, store); err != nil || store.saves != 1 {
		t.Fatalf("retry after failure: saves=%d err=%v", store.saves, err)
	}
	if got := stateFor(store.saved, "label-map"); got.WaitingSince.IsZero() || got.Yields != 1 {
		t.Fatalf("saved waiter = %+v", got)
	}
	if err := g.SaveState(ctx, store); err != nil || store.saves != 1 {
		t.Fatalf("unchanged state saved again: saves=%d err=%v", store.saves, err)
	}
	lease.Release()
	if err := g.SaveState(ctx, store); err != nil || store.saves != 2 {
		t.Fatalf("release not saved: saves=%d err=%v", store.saves, err)
	}
}

// TestRestoreKeepsWaitingOrderAndYieldsAndReapsHeldSlots replays a restart:
// the saved waiting order decides who gets the free slot first, yields carry
// over, and slots the dead process held are reaped rather than restored.
func TestRestoreKeepsWaitingOrderAndYieldsAndReapsHeldSlots(t *testing.T) {
	clock := newFakeClock()
	g := NewWithOptions(Options{BackgroundCPUBudget: 1, Now: clock.Now})
	ctx := context.Background()
	earlier := clock.Now().Add(-10 * time.Minute)
	reaped := g.Restore([]KindState{
		{Kind: "asset-catch-up", Holding: 1, Yields: 3},
		{Kind: "label-map", WaitingSince: earlier.Add(time.Minute), Yields: 4},
		{Kind: "artwork-sweep", WaitingSince: earlier, Yields: 9},
	})
	if reaped != 1 {
		t.Fatalf("reaped = %d, want the one slot the dead process held", reaped)
	}
	if g.ActiveGeneration() != 0 {
		t.Fatalf("restored slots held = %d, want 0", g.ActiveGeneration())
	}
	if _, ok := g.BeginSweepFor(ctx, "asset-catch-up"); ok {
		t.Fatal("a kind that was not waiting took the slot ahead of restored waiters")
	}
	if _, ok := g.BeginGenerationFor(ctx, "label-map"); ok {
		t.Fatal("the second restored waiter took the slot ahead of the first")
	}
	lease, ok := g.BeginSweepFor(ctx, "artwork-sweep")
	if !ok {
		t.Fatal("the oldest restored waiter was refused the free slot")
	}
	defer lease.Release()
	states := g.KindStates()
	if got := stateFor(states, "artwork-sweep"); got.Holding != 1 || got.Yields != 9 || !got.WaitingSince.IsZero() {
		t.Fatalf("restored holder = %+v", got)
	}
	if got := stateFor(states, "label-map"); !got.WaitingSince.Equal(earlier.Add(time.Minute)) || got.Yields != 5 {
		t.Fatalf("restored waiter = %+v, want its original waiting time and one more yield", got)
	}
	if got := stateFor(states, "asset-catch-up"); got.Holding != 0 || got.Yields != 4 {
		t.Fatalf("reaped holder = %+v", got)
	}
}

// TestAbandonedLeaseIsReapedWhenHolderContextEnds: a holder whose context
// ends without calling Release (its job cancelled or its job lease lost) gives
// its slot back, and a scan lease stops blocking sweeps.
func TestAbandonedLeaseIsReapedWhenHolderContextEnds(t *testing.T) {
	g := New()
	parent, cancel := context.WithCancel(context.Background())
	if _, ok := g.BeginGenerationFor(parent, "convert"); !ok {
		t.Fatal("generation not admitted")
	}
	scanParent, cancelScan := context.WithCancel(context.Background())
	if _, ok := g.BeginScan(scanParent); !ok {
		t.Fatal("scan not admitted")
	}
	cancel()
	cancelScan()
	deadline := time.Now().Add(5 * time.Second)
	for g.ActiveGeneration() != 0 || g.ActiveScans() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("abandoned leases not reaped: generation=%d scans=%d", g.ActiveGeneration(), g.ActiveScans())
		}
		time.Sleep(time.Millisecond)
	}
	if got := stateFor(g.KindStates(), "convert"); got.Holding != 0 {
		t.Fatalf("reaped kind still holding: %+v", got)
	}
	sweep, ok := g.BeginSweepFor(context.Background(), "artwork-sweep")
	if !ok {
		t.Fatal("sweep refused after the abandoned scan was reaped")
	}
	sweep.Release()
}

// TestPreemptionDoesNotReap: preemption cancels only the lease's context, so
// the slot stays held until the holder releases after yielding.
func TestPreemptionDoesNotReap(t *testing.T) {
	g := New()
	lease, ok := g.BeginGenerationFor(context.Background(), "convert")
	if !ok {
		t.Fatal("generation not admitted")
	}
	transcode := g.BeginTranscode()
	defer transcode.Release()
	<-lease.Context().Done()
	time.Sleep(10 * time.Millisecond)
	if g.ActiveGeneration() != 1 {
		t.Fatalf("preempted lease released before its holder yielded: active=%d", g.ActiveGeneration())
	}
	lease.Release()
	if g.ActiveGeneration() != 0 {
		t.Fatal("release after preemption did not return the slot")
	}
}

// TestLeaseWithDoneParentIsReapedAtOnce covers admission under a parent that is
// already done: the reaper runs at once without racing the lease setup.
func TestLeaseWithDoneParentIsReapedAtOnce(t *testing.T) {
	g := New()
	parent, cancel := context.WithCancel(context.Background())
	cancel()
	lease, ok := g.BeginGenerationFor(parent, "convert")
	if ok {
		defer lease.Release()
	}
	deadline := time.Now().Add(5 * time.Second)
	for g.ActiveGeneration() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("lease under a done parent never reaped")
		}
		time.Sleep(time.Millisecond)
	}
}
