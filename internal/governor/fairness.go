package governor

import (
	"slices"
	"time"
)

// Fair admission between background job kinds (CORE-4040).
//
// The background-CPU budget is usually one slot, and a sweep yields at each
// batch boundary and re-claims within milliseconds, while a refused job waits
// for its retry delay. Without a handoff rule the incumbent took the slot back
// every time and the other kinds waited for days.
//
// A kind refused a slot joins a FIFO queue of waiting kinds. A free slot goes
// to the oldest waiter: a kind further back, or one not waiting, is refused
// and queued. The holder of a turn may keep re-claiming between batches for
// turnQuantum, so a handoff costs at most one retry delay per quantum instead
// of one per batch. Once its quantum is spent and another kind waits, the
// holder's next claim is refused and it queues behind that kind. So a waiting
// kind gets the slot within turnQuantum plus one batch and one retry delay for
// each kind ahead of it.

const (
	// turnQuantum is how long a kind may keep re-claiming the slot while other
	// kinds wait.
	turnQuantum = 5 * time.Minute
	// waiterTTL drops a waiter that stopped asking, such as a cancelled job, so
	// it cannot hold a free slot reserved. It must exceed the job retry delay
	// for refused admission (30 s in the composition root) with room for a busy
	// job runner.
	waiterTTL = 2 * time.Minute
)

// Reason says why the governor refused a background admission (CORE-4040).
type Reason string

const (
	// ReasonTranscode: a realtime transcode is active and preempts background
	// work.
	ReasonTranscode Reason = "transcode"
	// ReasonScan: a library scan is active and sweeps wait for it.
	ReasonScan Reason = "scan"
	// ReasonBudget: every background-CPU budget slot is held.
	ReasonBudget Reason = "budget"
	// ReasonTurn: a slot is free but reserved for a kind that waited longer.
	ReasonTurn Reason = "turn"
)

// waiter is a job kind refused a budget slot, in arrival order. since is when
// it began waiting, seen when it last asked and reason why it was last
// refused.
type waiter struct {
	kind   string
	since  time.Time
	seen   time.Time
	reason Reason
}

// Refusal explains a refused background admission for logging: why, which
// kinds hold budget slots, and which kinds wait, oldest first.
type Refusal struct {
	Reason Reason
	// Holders lists the kinds holding a budget slot, sorted.
	Holders []string
	// Waiting lists the waiting kinds in the order they will be served.
	Waiting []string
	// Position is the kind's 1-based place in Waiting; 0 when it is not
	// queued, such as a scan or an unkeyed admission.
	Position int
}

// Refusal explains why kind was last refused a slot. A queued kind reports
// the reason recorded at its refusal; any other admission (a scan, or one
// that skipped fair admission) reports what blocks background work now.
func (g *Governor) Refusal(kind string) Refusal {
	g.mu.Lock()
	defer g.mu.Unlock()
	var r Refusal
	for k, t := range g.turns {
		if t.leases > 0 {
			r.Holders = append(r.Holders, k)
		}
	}
	slices.Sort(r.Holders)
	for i, w := range g.waiters {
		r.Waiting = append(r.Waiting, w.kind)
		if kind != "" && w.kind == kind {
			r.Position = i + 1
			r.Reason = w.reason
		}
	}
	if r.Reason == "" {
		switch {
		case g.activeTranscodes != 0:
			r.Reason = ReasonTranscode
		case g.activeScans != 0:
			r.Reason = ReasonScan
		default:
			r.Reason = ReasonBudget
		}
	}
	return r
}

// blockerLocked reports what refuses a background admission regardless of the
// budget: an active transcode, or for a sweep an active scan. Empty means
// nothing does. The caller holds g.mu.
func (g *Governor) blockerLocked(sweep bool) Reason {
	switch {
	case g.activeTranscodes != 0:
		return ReasonTranscode
	case sweep && g.activeScans != 0:
		return ReasonScan
	}
	return ""
}

// turn is a kind's current spell with the slot: when it began, how many
// leases the kind holds, and when the last one was released.
type turn struct {
	start    time.Time
	leases   int
	released time.Time
}

// takeSlotLocked reports whether kind may take a budget slot now and, when it
// may not, queues it with the reason. blocked, from blockerLocked, is what
// refuses the admission regardless of the budget. An empty kind skips fair
// admission. The caller holds g.mu and registers the lease on true.
func (g *Governor) takeSlotLocked(kind string, blocked Reason) bool {
	free := blocked == "" && g.activeGeneration < g.budget
	if kind == "" {
		return free
	}
	now := g.now()
	g.pruneLocked(now)
	reason := blocked
	if reason == "" && !free {
		reason = ReasonBudget
	}
	if reason == "" && g.mustWaitLocked(kind, now) {
		reason = ReasonTurn
	}
	if reason != "" {
		g.enqueueLocked(kind, now, reason)
		return false
	}
	g.dequeueLocked(kind)
	t := g.turns[kind]
	if t == nil {
		t = &turn{start: now}
		g.turns[kind] = t
	}
	t.leases++
	g.dirty = true
	return true
}

// mustWaitLocked reports whether kind must leave a free slot to an earlier
// waiter: true when the waiters ahead of it fill every free slot and kind is
// not within the quantum of its own turn.
func (g *Governor) mustWaitLocked(kind string, now time.Time) bool {
	ahead := len(g.waiters)
	for i, w := range g.waiters {
		if w.kind == kind {
			ahead = i
			break
		}
	}
	if ahead < g.budget-g.activeGeneration {
		return false
	}
	t := g.turns[kind]
	return t == nil || now.Sub(t.start) >= turnQuantum
}

// enqueueLocked records a refusal: kind yields once more and joins the back of
// the queue or, when already queued, keeps its place. A kind holding no lease
// loses its turn, so its next admission starts a new quantum.
func (g *Governor) enqueueLocked(kind string, now time.Time, reason Reason) {
	g.yields[kind]++
	g.dirty = true
	if t := g.turns[kind]; t != nil && t.leases == 0 {
		delete(g.turns, kind)
	}
	for i := range g.waiters {
		if g.waiters[i].kind == kind {
			g.waiters[i].seen = now
			g.waiters[i].reason = reason
			return
		}
	}
	g.waiters = append(g.waiters, waiter{kind: kind, since: now, seen: now, reason: reason})
}

func (g *Governor) dequeueLocked(kind string) {
	for i, w := range g.waiters {
		if w.kind == kind {
			g.waiters = append(g.waiters[:i], g.waiters[i+1:]...)
			g.dirty = true
			return
		}
	}
}

// pruneLocked drops waiters that stopped asking and turns of kinds that went
// idle, both after waiterTTL.
func (g *Governor) pruneLocked(now time.Time) {
	kept := g.waiters[:0]
	for _, w := range g.waiters {
		if now.Sub(w.seen) <= waiterTTL {
			kept = append(kept, w)
		}
	}
	if len(kept) != len(g.waiters) {
		g.dirty = true
	}
	g.waiters = kept
	for kind, t := range g.turns {
		if t.leases == 0 && now.Sub(t.released) > waiterTTL {
			delete(g.turns, kind)
		}
	}
}

// endLeaseLocked records that a lease admitted for kind was released. The
// caller holds g.mu.
func (g *Governor) endLeaseLocked(kind string) {
	t := g.turns[kind]
	if kind == "" || t == nil {
		return
	}
	if t.leases--; t.leases <= 0 {
		t.leases = 0
		t.released = g.now()
	}
	g.dirty = true
}
