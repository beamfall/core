package governor

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// TestFairAdmissionHandsSlotToWaitingKind replays the CORE-4040 starvation: a
// sweep that is always eligible yields at every one-second batch and re-claims
// at once, while a second kind retries 30 s after each refusal. The second
// kind must get the one slot within a quantum, and the slot must keep passing
// between the two.
func TestFairAdmissionHandsSlotToWaitingKind(t *testing.T) {
	clock := newFakeClock()
	g := NewWithOptions(Options{BackgroundCPUBudget: 1, Now: clock.Now})
	ctx := context.Background()
	const (
		batch = time.Second
		retry = 30 * time.Second
	)
	type job struct {
		kind  string
		next  time.Time
		lease *GenerationLease
		ends  time.Time
		runs  int
		first time.Time
	}
	start := clock.Now()
	sweep := &job{kind: "asset-catch-up", next: start}
	other := &job{kind: "artwork-sweep", next: start}
	handoffs := 0
	var holder *job
	for clock.Now().Sub(start) < 40*time.Minute {
		now := clock.Now()
		// The sweep goes first in each tick, so it re-claims in the same instant
		// it yields, as the job runner's immediate re-queue does.
		for _, j := range []*job{sweep, other} {
			if j.lease != nil && !now.Before(j.ends) {
				j.lease.Release()
				j.lease = nil
				j.next = now
			}
			if j.lease != nil || now.Before(j.next) {
				continue
			}
			lease, ok := g.BeginSweepFor(ctx, j.kind)
			if !ok {
				j.next = now.Add(retry)
				continue
			}
			j.lease, j.ends = lease, now.Add(batch)
			if j.runs == 0 {
				j.first = now
			}
			j.runs++
			if holder != j {
				handoffs++
				holder = j
			}
		}
		if got := g.ActiveGeneration(); got > 1 {
			t.Fatalf("ActiveGeneration = %d at %s, want at most the one-slot budget", got, now.Sub(start))
		}
		clock.Advance(batch)
	}
	if other.runs == 0 {
		t.Fatalf("%s never ran while %s stayed eligible (sweep ran %d batches)", other.kind, sweep.kind, sweep.runs)
	}
	if bound := turnQuantum + retry + batch; other.first.Sub(start) > bound {
		t.Fatalf("%s first ran after %s, want within %s", other.kind, other.first.Sub(start), bound)
	}
	// 40 minutes of 5-minute turns, each handoff costing at most one retry.
	if handoffs < 7 {
		t.Fatalf("slot changed hands %d times in 40 minutes, want turns to keep alternating", handoffs)
	}
	if sweep.runs < 800 || other.runs < 800 { // at least a third of 40 minutes each
		t.Fatalf("batches: %s=%d %s=%d, want both kinds to share the slot", sweep.kind, sweep.runs, other.kind, other.runs)
	}
}

// TestFairAdmissionReservesFreeSlotForOldestWaiter checks that a free slot is
// kept for the oldest waiter, and released to others once that waiter stops
// asking for longer than waiterTTL.
func TestFairAdmissionReservesFreeSlotForOldestWaiter(t *testing.T) {
	clock := newFakeClock()
	g := NewWithOptions(Options{BackgroundCPUBudget: 1, Now: clock.Now})
	ctx := context.Background()
	incumbent, ok := g.BeginSweepFor(ctx, "asset-sweep")
	if !ok {
		t.Fatal("first sweep refused on an idle governor")
	}
	clock.Advance(turnQuantum - time.Minute)
	if _, ok := g.BeginSweepFor(ctx, "skip-detect-sweep"); ok {
		t.Fatal("second kind admitted while the slot is held")
	}
	clock.Advance(time.Minute)
	incumbent.Release()
	if _, ok := g.BeginSweepFor(ctx, "asset-sweep"); ok {
		t.Fatal("incumbent re-took the slot after its quantum while another kind waits")
	}
	if _, ok := g.BeginGenerationFor(ctx, "copy-peak-scan"); ok {
		t.Fatal("a newcomer took the slot reserved for the oldest waiter")
	}
	// The waiter never comes back (its job was cancelled): once it has been
	// silent past waiterTTL the slot goes to the next waiter in line.
	clock.Advance(waiterTTL)
	if _, ok := g.BeginGenerationFor(ctx, "copy-peak-scan"); ok {
		t.Fatal("copy-peak-scan jumped ahead of asset-sweep, which queued first")
	}
	next, ok := g.BeginSweepFor(ctx, "asset-sweep")
	if !ok {
		t.Fatal("slot stayed reserved for a waiter that stopped asking")
	}
	next.Release()
}

// TestFairAdmissionQueuesInRefusalOrderAcrossPlayback checks that kinds refused
// while playback runs are admitted in the order they were first refused.
func TestFairAdmissionQueuesInRefusalOrderAcrossPlayback(t *testing.T) {
	clock := newFakeClock()
	g := NewWithOptions(Options{BackgroundCPUBudget: 1, Now: clock.Now})
	ctx := context.Background()
	tx := g.BeginTranscode()
	for _, kind := range []string{"artwork-sweep", "asset-sweep"} {
		if _, ok := g.BeginSweepFor(ctx, kind); ok {
			t.Fatalf("%s admitted during playback", kind)
		}
		clock.Advance(time.Second)
	}
	tx.Release()
	if _, ok := g.BeginSweepFor(ctx, "asset-sweep"); ok {
		t.Fatal("asset-sweep admitted ahead of artwork-sweep, which was refused first")
	}
	first, ok := g.BeginSweepFor(ctx, "artwork-sweep")
	if !ok {
		t.Fatal("oldest waiter refused a free slot")
	}
	first.Release()
	// artwork-sweep is within its quantum, so it may keep the slot between
	// batches even though asset-sweep waits.
	again, ok := g.BeginSweepFor(ctx, "artwork-sweep")
	if !ok {
		t.Fatal("holder refused between batches within its quantum")
	}
	again.Release()
}

// TestUnkeyedAdmissionSkipsFairness keeps the plain BeginSweep path for callers
// without a job kind.
func TestUnkeyedAdmissionSkipsFairness(t *testing.T) {
	clock := newFakeClock()
	g := NewWithOptions(Options{BackgroundCPUBudget: 1, Now: clock.Now})
	ctx := context.Background()
	held, _ := g.BeginSweepFor(ctx, "asset-sweep")
	if _, ok := g.BeginSweepFor(ctx, "artwork-sweep"); ok {
		t.Fatal("second kind admitted past the budget")
	}
	held.Release()
	plain, ok := g.BeginSweep(ctx)
	if !ok {
		t.Fatal("unkeyed sweep refused a free slot")
	}
	plain.Release()
}

// TestRefusalExplainsReasonHoldersAndWaitingOrder covers the refusal
// explanation the job runner logs (CORE-4040): each refused kind records why
// (budget spent, transcode active, scan active, waiting its turn), and the
// explanation names the holders and the waiting order.
func TestRefusalExplainsReasonHoldersAndWaitingOrder(t *testing.T) {
	clock := newFakeClock()
	g := NewWithOptions(Options{BackgroundCPUBudget: 1, Now: clock.Now})
	ctx := context.Background()
	holder, ok := g.BeginSweepFor(ctx, "asset-catch-up")
	if !ok {
		t.Fatal("first sweep not admitted")
	}
	if _, ok := g.BeginSweepFor(ctx, "artwork-sweep"); ok {
		t.Fatal("second kind admitted past a one-slot budget")
	}
	r := g.Refusal("artwork-sweep")
	if r.Reason != ReasonBudget || r.Position != 1 || !slices.Equal(r.Holders, []string{"asset-catch-up"}) || !slices.Equal(r.Waiting, []string{"artwork-sweep"}) {
		t.Fatalf("budget refusal = %+v", r)
	}

	transcode := g.BeginTranscode()
	if _, ok := g.BeginGenerationFor(ctx, "convert"); ok {
		t.Fatal("generation admitted during a transcode")
	}
	if r := g.Refusal("convert"); r.Reason != ReasonTranscode || r.Position != 2 || !slices.Equal(r.Waiting, []string{"artwork-sweep", "convert"}) {
		t.Fatalf("transcode refusal = %+v", r)
	}
	transcode.Release()
	holder.Release()

	// The slot is free, but artwork-sweep and convert waited first.
	if _, ok := g.BeginSweepFor(ctx, "decode-verify"); ok {
		t.Fatal("new kind took the slot ahead of earlier waiters")
	}
	if r := g.Refusal("decode-verify"); r.Reason != ReasonTurn || r.Position != 3 || len(r.Holders) != 0 {
		t.Fatalf("turn refusal = %+v", r)
	}
	states := g.KindStates()
	if s := stateFor(states, "convert"); s.Position != 2 || s.Reason != ReasonTranscode {
		t.Fatalf("convert state = %+v", s)
	}
	if s := stateFor(states, "asset-catch-up"); s.Position != 0 || s.Reason != "" {
		t.Fatalf("idle state = %+v", s)
	}
}

// TestRefusalReportsActiveScanForSweep covers a sweep refused behind a scan
// with budget to spare, and an unqueued kind falling back to the live blocker.
func TestRefusalReportsActiveScanForSweep(t *testing.T) {
	g := NewWithOptions(Options{BackgroundCPUBudget: 3, Now: newFakeClock().Now})
	ctx := context.Background()
	scan, ok := g.BeginScan(ctx)
	if !ok {
		t.Fatal("scan not admitted")
	}
	defer scan.Release()
	if _, ok := g.BeginSweepFor(ctx, "artwork-sweep"); ok {
		t.Fatal("sweep admitted during a scan")
	}
	if r := g.Refusal("artwork-sweep"); r.Reason != ReasonScan || r.Position != 1 {
		t.Fatalf("scan refusal = %+v", r)
	}
	if r := g.Refusal(""); r.Reason != ReasonScan || r.Position != 0 {
		t.Fatalf("unqueued refusal = %+v", r)
	}
}
