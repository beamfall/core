package governor

import (
	"context"
	"sort"
	"time"
)

// Refusal says why the governor refused a background admission. Admitted (the
// empty value) means the lease was granted.
type Refusal string

const (
	// Admitted means the lease was granted.
	Admitted Refusal = ""
	// RefusedPlayback means a realtime transcode is active.
	RefusedPlayback Refusal = "playback"
	// RefusedScan means a library scan is running; sweeps wait for it.
	RefusedScan Refusal = "scan"
	// RefusedBudget means every background-CPU budget slot is in use.
	RefusedBudget Refusal = "budget"
	// RefusedTurn means a slot is free but background jobs refused earlier
	// are owed it first (CORE-4040).
	RefusedTurn Refusal = "turn"
)

// DefaultMaxSweepHold is how long a sweep lease may keep a budget slot while
// other background jobs wait, before the governor reaps it. Sweeps checkpoint
// per batch and already tolerate scan preemption, so a reap costs at most the
// batch in flight.
const DefaultMaxSweepHold = time.Hour

// waiterTTL forgets a refused job that has not asked again for this long, so a
// cancelled or completed job cannot hold the head of the line. It is several
// times the 30 s retry delay background jobs re-queue with.
const waiterTTL = 2 * time.Minute

// waiter is a keyed job refused admission. since is its first refusal in the
// current wait; seen its latest; sweep whether it asked through BeginSweep,
// which a running scan also refuses.
type waiter struct {
	since, seen time.Time
	reason      Refusal
	sweep       bool
}

// BeginGenerationFor is BeginGeneration for a named job. A non-empty key takes
// part in admission fairness: when a budget slot frees up, the jobs refused
// longest ago get it first, so a job that releases its slot and asks again at
// once cannot keep it from jobs that have been waiting (CORE-4040). The refusal
// names the reason when no lease is granted.
func (g *Governor) BeginGenerationFor(parent context.Context, key string) (*GenerationLease, Refusal) {
	return g.beginBudgeted(parent, key, false)
}

// BeginSweepFor is BeginSweep for a named job, with the same fairness and
// refusal reasons as BeginGenerationFor plus RefusedScan.
func (g *Governor) BeginSweepFor(parent context.Context, key string) (*GenerationLease, Refusal) {
	return g.beginBudgeted(parent, key, true)
}

func (g *Governor) beginBudgeted(parent context.Context, key string, sweep bool) (*GenerationLease, Refusal) {
	g.mu.Lock()
	now := g.now()
	g.pruneWaitersLocked(now)
	reaped := g.reapLocked(now)
	refusal := Admitted
	switch {
	case g.activeTranscodes != 0:
		refusal = RefusedPlayback
	case sweep && g.activeScans != 0:
		refusal = RefusedScan
	case g.activeGeneration >= g.budget:
		refusal = RefusedBudget
	case g.behindLocked(key):
		refusal = RefusedTurn
	}
	var lease *GenerationLease
	if refusal == Admitted {
		lease, _ = g.beginLocked(parent, true)
		lease.key = key
		lease.sweep = sweep
		g.activeGeneration++
		delete(g.waiters, key)
	} else if key != "" {
		w, ok := g.waiters[key]
		if !ok {
			w.since = now
		}
		w.seen, w.reason, w.sweep = now, refusal, sweep
		g.waiters[key] = w
	}
	g.mu.Unlock()
	for _, l := range reaped {
		l.cancel(ErrHoldExpired)
	}
	if len(reaped) > 0 && refusal != Admitted {
		g.slotFreed()
	}
	return lease, refusal
}

// behindLocked reports whether key must leave the free slots to jobs refused
// before it. Unkeyed callers bypass fairness. A waiting sweep does not count
// while a scan runs, since it could not take the slot anyway.
func (g *Governor) behindLocked(key string) bool {
	if key == "" {
		return false
	}
	free := g.budget - g.activeGeneration
	mine, waiting := g.waiters[key]
	ahead := 0
	for k, w := range g.waiters {
		if k == key || (w.sweep && g.activeScans != 0) {
			continue
		}
		if !waiting || w.since.Before(mine.since) || (w.since.Equal(mine.since) && k < key) {
			ahead++
		}
	}
	return ahead >= free
}

func (g *Governor) pruneWaitersLocked(now time.Time) {
	for k, w := range g.waiters {
		if now.Sub(w.seen) > waiterTTL {
			delete(g.waiters, k)
		}
	}
}

// reapLocked takes back the budget slot of every sweep held past maxHold while
// another eligible job waits, and returns those leases for the caller to
// cancel outside the lock. Release on a reaped lease is a no-op, because the
// lease is already gone from g.generations.
func (g *Governor) reapLocked(now time.Time) []*GenerationLease {
	if g.maxHold < 0 || !g.anyEligibleWaiterLocked() {
		return nil
	}
	var reaped []*GenerationLease
	for id, lease := range g.generations {
		if !lease.sweep || now.Sub(lease.acquiredAt) <= g.maxHold {
			continue
		}
		delete(g.generations, id)
		if g.activeGeneration--; g.activeGeneration < 0 {
			g.activeGeneration = 0
		}
		g.reaped++
		reaped = append(reaped, lease)
	}
	return reaped
}

func (g *Governor) anyEligibleWaiterLocked() bool {
	for _, w := range g.waiters {
		if !w.sweep || g.activeScans == 0 {
			return true
		}
	}
	return false
}

func (g *Governor) forgetOldestTranscodeLocked() {
	var oldestID int64
	var oldest time.Time
	for id, since := range g.transcodes {
		if oldestID == 0 || since.Before(oldest) {
			oldestID, oldest = id, since
		}
	}
	if oldestID != 0 {
		delete(g.transcodes, oldestID)
	}
}

// LeaseInfo describes one held background lease.
type LeaseInfo struct {
	Key   string
	Kind  string // generation, sweep, scan or preemptible
	Since time.Time
}

// WaiterInfo describes one keyed job waiting for admission.
type WaiterInfo struct {
	Key    string
	Reason Refusal
	Since  time.Time
}

// Snapshot is a read-only view of admission state for operators.
type Snapshot struct {
	ActiveTranscodes     int
	OldestTranscodeSince time.Time
	ActiveGeneration     int
	ActiveScans          int
	Budget               int
	MaxSweepHold         time.Duration
	// Reaped counts sweep leases reaped for holding past MaxSweepHold since
	// the process started.
	Reaped  int
	Leases  []LeaseInfo
	Waiters []WaiterInfo
}

// Snapshot reports the governor's live admission state: held leases with
// their age, and the jobs waiting with their reason, both oldest first.
func (g *Governor) Snapshot() Snapshot {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.pruneWaitersLocked(g.now())
	snap := Snapshot{
		ActiveTranscodes: g.activeTranscodes,
		ActiveGeneration: g.activeGeneration,
		ActiveScans:      g.activeScans,
		Budget:           g.budget,
		MaxSweepHold:     g.maxHold,
		Reaped:           g.reaped,
	}
	for _, since := range g.transcodes {
		if snap.OldestTranscodeSince.IsZero() || since.Before(snap.OldestTranscodeSince) {
			snap.OldestTranscodeSince = since
		}
	}
	for _, lease := range g.generations {
		kind := "preemptible"
		switch {
		case lease.scan:
			kind = "scan"
		case lease.sweep:
			kind = "sweep"
		case lease.budgeted:
			kind = "generation"
		}
		snap.Leases = append(snap.Leases, LeaseInfo{Key: lease.key, Kind: kind, Since: lease.acquiredAt})
	}
	for key, w := range g.waiters {
		snap.Waiters = append(snap.Waiters, WaiterInfo{Key: key, Reason: w.reason, Since: w.since})
	}
	sort.Slice(snap.Leases, func(i, j int) bool { return snap.Leases[i].Since.Before(snap.Leases[j].Since) })
	sort.Slice(snap.Waiters, func(i, j int) bool {
		if !snap.Waiters[i].Since.Equal(snap.Waiters[j].Since) {
			return snap.Waiters[i].Since.Before(snap.Waiters[j].Since)
		}
		return snap.Waiters[i].Key < snap.Waiters[j].Key
	})
	return snap
}
