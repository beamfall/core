package governor

import (
	"context"
	"errors"
	"testing"
	"time"
)

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time          { return c.t }
func (c *fakeClock) advance(d time.Duration) { c.t = c.t.Add(d) }

func newFakeGovernor(opts Options) (*Governor, *fakeClock) {
	clock := &fakeClock{t: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)}
	opts.Now = clock.now
	return NewWithOptions(opts), clock
}

// TestIncumbentCannotRetakeSlotAheadOfOlderWaiter is the CORE-4040 starvation
// case: a sweep releases its only budget slot at a batch boundary and asks
// again at once, while other sweeps refused earlier retry on a fixed delay.
// The older waiter must get the slot.
func TestIncumbentCannotRetakeSlotAheadOfOlderWaiter(t *testing.T) {
	g, clock := newFakeGovernor(Options{BackgroundCPUBudget: 1})
	ctx := context.Background()

	held, refusal := g.BeginSweepFor(ctx, "catch-up")
	if refusal != Admitted {
		t.Fatalf("first sweep refused: %q", refusal)
	}
	clock.advance(time.Second)
	if _, refusal := g.BeginSweepFor(ctx, "asset-sweep"); refusal != RefusedBudget {
		t.Fatalf("second sweep refusal = %q, want %q", refusal, RefusedBudget)
	}

	clock.advance(time.Second)
	held.Release()
	if _, refusal := g.BeginSweepFor(ctx, "catch-up"); refusal != RefusedTurn {
		t.Fatalf("incumbent re-ask refusal = %q, want %q", refusal, RefusedTurn)
	}
	next, refusal := g.BeginSweepFor(ctx, "asset-sweep")
	if refusal != Admitted {
		t.Fatalf("older waiter refused: %q", refusal)
	}
	next.Release()
	// The former incumbent is now the oldest waiter and takes its turn.
	if _, refusal := g.BeginSweepFor(ctx, "catch-up"); refusal != Admitted {
		t.Fatalf("former incumbent refused on its turn: %q", refusal)
	}
}

// TestUnkeyedAndStaleWaitersDoNotBlock keeps unkeyed callers outside fairness
// and forgets a waiter that stopped asking.
func TestUnkeyedAndStaleWaitersDoNotBlock(t *testing.T) {
	g, clock := newFakeGovernor(Options{BackgroundCPUBudget: 1})
	ctx := context.Background()
	held, _ := g.BeginGenerationFor(ctx, "a")
	if _, refusal := g.BeginGenerationFor(ctx, "b"); refusal != RefusedBudget {
		t.Fatalf("refusal = %q, want budget", refusal)
	}
	held.Release()
	if lease, ok := g.BeginGeneration(ctx); !ok {
		t.Fatal("unkeyed generation refused by keyed fairness")
	} else {
		lease.Release()
	}
	clock.advance(waiterTTL + time.Second)
	if _, refusal := g.BeginGenerationFor(ctx, "c"); refusal != Admitted {
		t.Fatalf("stale waiter still blocks: %q", refusal)
	}
}

// TestWaitingSweepDoesNotBlockGenerationDuringScan: a sweep that cannot run
// while a scan holds priority must not hold the line for generation work.
func TestWaitingSweepDoesNotBlockGenerationDuringScan(t *testing.T) {
	g, clock := newFakeGovernor(Options{BackgroundCPUBudget: 1})
	ctx := context.Background()
	scan, _ := g.BeginScanFor(ctx, "scan")
	if _, refusal := g.BeginSweepFor(ctx, "sweep"); refusal != RefusedScan {
		t.Fatalf("sweep refusal = %q, want scan", refusal)
	}
	clock.advance(time.Second)
	gen, refusal := g.BeginGenerationFor(ctx, "convert")
	if refusal != Admitted {
		t.Fatalf("generation refused behind a scan-blocked sweep: %q", refusal)
	}
	gen.Release()
	scan.Release()
}

// TestAdmissionResumesAfterPlaybackEnds: a keyed job refused for playback is
// admitted once the transcode lease is released.
func TestAdmissionResumesAfterPlaybackEnds(t *testing.T) {
	g, _ := newFakeGovernor(Options{BackgroundCPUBudget: 1})
	ctx := context.Background()
	tx := g.BeginTranscode()
	if _, refusal := g.BeginSweepFor(ctx, "sweep"); refusal != RefusedPlayback {
		t.Fatalf("refusal = %q, want playback", refusal)
	}
	snap := g.Snapshot()
	if snap.ActiveTranscodes != 1 || snap.OldestTranscodeSince.IsZero() {
		t.Fatalf("snapshot transcodes = %d since %v", snap.ActiveTranscodes, snap.OldestTranscodeSince)
	}
	if len(snap.Waiters) != 1 || snap.Waiters[0].Reason != RefusedPlayback {
		t.Fatalf("snapshot waiters = %+v", snap.Waiters)
	}
	tx.Release()
	lease, refusal := g.BeginSweepFor(ctx, "sweep")
	if refusal != Admitted {
		t.Fatalf("refused after playback ended: %q", refusal)
	}
	snap = g.Snapshot()
	if len(snap.Waiters) != 0 || len(snap.Leases) != 1 || snap.Leases[0].Key != "sweep" || snap.Leases[0].Kind != "sweep" {
		t.Fatalf("snapshot after admission = %+v", snap)
	}
	lease.Release()
}

// TestSweepHeldPastBoundIsReaped: a sweep that keeps its slot past
// MaxSweepHold while another job waits is cancelled with ErrHoldExpired and
// its slot returned; its later Release does not double-count.
func TestSweepHeldPastBoundIsReaped(t *testing.T) {
	g, clock := newFakeGovernor(Options{BackgroundCPUBudget: 1, MaxSweepHold: time.Hour})
	ctx := context.Background()
	held, _ := g.BeginSweepFor(ctx, "leaky")

	clock.advance(2 * time.Hour)
	// Nobody waits yet: a long sweep with no contention keeps running.
	if snap := g.Snapshot(); snap.Reaped != 0 {
		t.Fatalf("reaped with no waiter")
	}
	if _, refusal := g.BeginSweepFor(ctx, "waiter"); refusal != RefusedBudget {
		t.Fatalf("first ask refusal = %q, want budget (reap needs a waiter first)", refusal)
	}
	clock.advance(30 * time.Second)
	lease, refusal := g.BeginSweepFor(ctx, "waiter")
	if refusal != Admitted {
		t.Fatalf("waiter refused after reap: %q", refusal)
	}
	if !errors.Is(context.Cause(held.Context()), ErrHoldExpired) || !Yielded(context.Cause(held.Context())) {
		t.Fatalf("reaped lease cause = %v, want ErrHoldExpired", context.Cause(held.Context()))
	}
	held.Release()
	if got := g.ActiveGeneration(); got != 1 {
		t.Fatalf("ActiveGeneration after stale release = %d, want 1", got)
	}
	if snap := g.Snapshot(); snap.Reaped != 1 {
		t.Fatalf("Reaped = %d, want 1", snap.Reaped)
	}
	lease.Release()
}

// TestGenerationIsNotReaped: only sweeps, which checkpoint per batch, are
// reaped; a long generation keeps its slot.
func TestGenerationIsNotReaped(t *testing.T) {
	g, clock := newFakeGovernor(Options{BackgroundCPUBudget: 1, MaxSweepHold: time.Minute})
	ctx := context.Background()
	held, _ := g.BeginGenerationFor(ctx, "convert")
	g.BeginSweepFor(ctx, "sweep")
	clock.advance(time.Hour)
	if _, refusal := g.BeginSweepFor(ctx, "sweep"); refusal != RefusedBudget {
		t.Fatalf("refusal = %q, want budget", refusal)
	}
	if held.Context().Err() != nil {
		t.Fatal("generation lease reaped")
	}
	held.Release()
}

// TestSlotFreedHookFiresOnlyWhenJobsWait: a released or reaped slot wakes the
// host when keyed jobs wait for it, so the slot is not left idle until the
// host's next poll, and stays quiet when nobody waits (CORE-4040).
func TestSlotFreedHookFiresOnlyWhenJobsWait(t *testing.T) {
	freed := 0
	g, clock := newFakeGovernor(Options{BackgroundCPUBudget: 1, OnSlotFreed: func() { freed++ }})
	ctx := context.Background()

	alone, _ := g.BeginSweepFor(ctx, "a")
	alone.Release()
	if freed != 0 {
		t.Fatalf("hook fired %d times with no waiter", freed)
	}

	held, _ := g.BeginSweepFor(ctx, "a")
	if _, refusal := g.BeginSweepFor(ctx, "b"); refusal != RefusedBudget {
		t.Fatalf("waiter refusal = %q", refusal)
	}
	held.Release()
	held.Release()
	if freed != 1 {
		t.Fatalf("hook fired %d times after release with a waiter, want 1", freed)
	}

	// A reap frees the slot too. "a" was refused before "c", so "c" stays
	// refused and the hook tells the host to retry "a".
	next, _ := g.BeginSweepFor(ctx, "b")
	if _, refusal := g.BeginSweepFor(ctx, "a"); refusal != RefusedBudget {
		t.Fatalf("a refusal = %q", refusal)
	}
	clock.advance(DefaultMaxSweepHold - time.Minute)
	if _, refusal := g.BeginSweepFor(ctx, "a"); refusal != RefusedBudget {
		t.Fatalf("a retry refusal = %q", refusal)
	}
	clock.advance(90 * time.Second)
	if _, refusal := g.BeginSweepFor(ctx, "c"); refusal != RefusedTurn {
		t.Fatalf("c refusal after reap = %q, want %q", refusal, RefusedTurn)
	}
	if freed != 2 {
		t.Fatalf("hook fired %d times after reap, want 2", freed)
	}
	next.Release()
	if freed != 2 {
		t.Fatalf("release of a reaped lease fired the hook")
	}
}
