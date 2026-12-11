package governor

import (
	"context"
	"slices"
	"strings"
	"time"
)

// Per-kind slot state (CORE-4184): what each background job kind holds, since
// when it has waited, and how often it yielded. The governor keeps it in
// memory under g.mu; the composition root saves it with SaveState and seeds a
// new process from the saved copy with Restore, so the waiting order and yield
// counts survive a restart.

// KindState is one job kind's background-slot state.
type KindState struct {
	Kind string
	// Holding counts the budget slots the kind holds now.
	Holding int
	// WaitingSince is when the kind began waiting for a slot; zero when it is
	// not waiting.
	WaitingSince time.Time
	// Yields counts the kind's refused admissions and preemptions.
	Yields int64
	// Position is the kind's 1-based place in the waiting order and Reason
	// why it was last refused; 0 and empty when it is not waiting. Neither is
	// saved: a restored waiter keeps its order, not its reason (CORE-4040).
	Position int
	Reason   Reason
}

// StateStore saves per-kind state. Save replaces every saved row.
type StateStore interface {
	SaveGovernorKindStates(ctx context.Context, states []KindState) error
}

// KindStates reports the state of every kind that holds a slot, waits for one
// or has yielded, ordered by kind.
func (g *Governor) KindStates() []KindState {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.kindStatesLocked()
}

// kindStatesLocked first drops expired waiters, so a kind whose jobs stopped
// asking does not read as waiting. The caller holds g.mu.
func (g *Governor) kindStatesLocked() []KindState {
	g.pruneLocked(g.now())
	byKind := map[string]*KindState{}
	state := func(kind string) *KindState {
		s := byKind[kind]
		if s == nil {
			s = &KindState{Kind: kind}
			byKind[kind] = s
		}
		return s
	}
	for kind, n := range g.yields {
		state(kind).Yields = n
	}
	for kind, t := range g.turns {
		if t.leases > 0 {
			state(kind).Holding = t.leases
		}
	}
	for i, w := range g.waiters {
		s := state(w.kind)
		s.WaitingSince = w.since
		s.Position = i + 1
		s.Reason = w.reason
	}
	states := make([]KindState, 0, len(byKind))
	for _, s := range byKind {
		states = append(states, *s)
	}
	slices.SortFunc(states, func(a, b KindState) int { return strings.Compare(a.Kind, b.Kind) })
	return states
}

// Restore seeds a new governor with state saved by an earlier process: yield
// counts carry over, and kinds that were waiting queue again in the order they
// began waiting, each with a fresh waiterTTL to ask again. Slots the earlier
// process held died with it, so they are reaped, not restored: Restore returns
// how many it dropped. Call it before the first admission.
func (g *Governor) Restore(states []KindState) (reaped int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	var waiting []waiter
	for _, s := range states {
		if s.Kind == "" {
			continue
		}
		if s.Yields > g.yields[s.Kind] {
			g.yields[s.Kind] = s.Yields
		}
		reaped += max(s.Holding, 0)
		if !s.WaitingSince.IsZero() && !slices.ContainsFunc(g.waiters, func(w waiter) bool { return w.kind == s.Kind }) {
			waiting = append(waiting, waiter{kind: s.Kind, since: s.WaitingSince, seen: now})
		}
	}
	slices.SortStableFunc(waiting, func(a, b waiter) int { return a.since.Compare(b.since) })
	g.waiters = append(waiting, g.waiters...)
	g.dirty = true
	return reaped
}

// SaveState writes the per-kind state to store when it changed since the last
// successful save. The store write runs outside g.mu, so admission and a
// transcode start never wait on it; a failed write is retried on the next call.
func (g *Governor) SaveState(ctx context.Context, store StateStore) error {
	g.mu.Lock()
	g.pruneLocked(g.now())
	if !g.dirty {
		g.mu.Unlock()
		return nil
	}
	states := g.kindStatesLocked()
	g.dirty = false
	g.mu.Unlock()
	if err := store.SaveGovernorKindStates(ctx, states); err != nil {
		g.mu.Lock()
		g.dirty = true
		g.mu.Unlock()
		return err
	}
	return nil
}

// countYieldsLocked counts one yield for each kind-tagged budgeted lease about
// to be preempted, once per lease. The caller holds g.mu.
func (g *Governor) countYieldsLocked(leases []*GenerationLease) {
	for _, lease := range leases {
		if lease.yielded || !lease.budgeted || lease.kind == "" {
			continue
		}
		lease.yielded = true
		g.yields[lease.kind]++
		g.dirty = true
	}
}
