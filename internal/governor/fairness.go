package governor

import "time"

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

// waiter is a job kind refused a budget slot, in arrival order. since is when
// it began waiting and seen when it last asked.
type waiter struct {
	kind  string
	since time.Time
	seen  time.Time
}

// turn is a kind's current spell with the slot: when it began, how many
// leases the kind holds, and when the last one was released.
type turn struct {
	start    time.Time
	leases   int
	released time.Time
}

// takeSlotLocked reports whether kind may take a budget slot now and, when it
// may not, queues it. blocked is true when playback or a scan refuses the
// admission regardless of the budget. An empty kind skips fair admission. The
// caller holds g.mu and registers the lease on true.
func (g *Governor) takeSlotLocked(kind string, blocked bool) bool {
	free := !blocked && g.activeGeneration < g.budget
	if kind == "" {
		return free
	}
	now := g.now()
	g.pruneLocked(now)
	if !free || g.mustWaitLocked(kind, now) {
		g.enqueueLocked(kind, now)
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
func (g *Governor) enqueueLocked(kind string, now time.Time) {
	g.yields[kind]++
	g.dirty = true
	if t := g.turns[kind]; t != nil && t.leases == 0 {
		delete(g.turns, kind)
	}
	for i := range g.waiters {
		if g.waiters[i].kind == kind {
			g.waiters[i].seen = now
			return
		}
	}
	g.waiters = append(g.waiters, waiter{kind: kind, since: now, seen: now})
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
