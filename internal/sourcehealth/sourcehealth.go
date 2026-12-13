// Package sourcehealth tracks reachability and exponential retry backoff for
// media sources (library root paths, plugin IDs or remote servers) (CORE-4556).
// It is a concurrency-safe leaf with no store or wire coupling; callers record
// outcomes and consult retry gating or status snapshots.
package sourcehealth

import (
	"sync"
	"time"
)

const (
	// DefaultBaseBackoff is the retry delay after a source's first failure.
	DefaultBaseBackoff = 30 * time.Second
	// DefaultMaxBackoff caps the exponential retry delay.
	DefaultMaxBackoff = 30 * time.Minute
)

// Options configures a Tracker. The zero value uses time.Now and the default
// exponential backoff (30s base, 30m cap).
type Options struct {
	// Now returns the current time. Nil means time.Now; tests pass a fake clock.
	Now func() time.Time
	// BaseBackoff is the retry delay after the first failure. Non-positive
	// values default to DefaultBaseBackoff (30s).
	BaseBackoff time.Duration
	// MaxBackoff caps the retry delay. Non-positive values default to
	// DefaultMaxBackoff (30m). Values below BaseBackoff are clamped to BaseBackoff.
	MaxBackoff time.Duration
}

// Status is a point-in-time snapshot of one source's health and retry window.
type Status struct {
	Known               bool
	Healthy             bool
	LastSuccess         time.Time
	FailingSince        time.Time
	ConsecutiveFailures int
	NextRetry           time.Time
}

// Tracker maintains per-source health and exponential retry backoff state.
// All methods are safe for concurrent use.
type Tracker struct {
	mu          sync.Mutex
	now         func() time.Time
	baseBackoff time.Duration
	maxBackoff  time.Duration
	entries     map[string]Status
}

// NewTracker constructs a Tracker with the supplied options.
func NewTracker(opts Options) *Tracker {
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	base := opts.BaseBackoff
	if base <= 0 {
		base = DefaultBaseBackoff
	}
	maxBackoff := opts.MaxBackoff
	if maxBackoff <= 0 {
		maxBackoff = DefaultMaxBackoff
	}
	if maxBackoff < base {
		maxBackoff = base
	}
	return &Tracker{
		now:         nowFn,
		baseBackoff: base,
		maxBackoff:  maxBackoff,
		entries:     make(map[string]Status),
	}
}

// Record records a reachability outcome for id. A success marks the source
// healthy, updates LastSuccess and clears failure and backoff state. A failure
// increments ConsecutiveFailures, stamps FailingSince on the first failure of
// the failing run and schedules NextRetry with exponential backoff.
func (t *Tracker) Record(id string, ok bool) {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := t.now()
	entry := t.entries[id]
	entry.Known = true
	if ok {
		entry.Healthy = true
		entry.LastSuccess = now
		entry.FailingSince = time.Time{}
		entry.ConsecutiveFailures = 0
		entry.NextRetry = time.Time{}
		t.entries[id] = entry
		return
	}

	if entry.ConsecutiveFailures == 0 {
		entry.FailingSince = now
	}
	entry.Healthy = false
	entry.ConsecutiveFailures++
	entry.NextRetry = now.Add(t.backoff(entry.ConsecutiveFailures))
	t.entries[id] = entry
}

// Status returns the current health snapshot for id. For an unknown source,
// Known is false and all other fields are zero.
func (t *Tracker) Status(id string) Status {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.entries[id]
}

// ShouldRetry reports whether the caller should attempt to contact id now.
// It returns true when id is unknown, healthy, or now >= NextRetry.
func (t *Tracker) ShouldRetry(id string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	entry, ok := t.entries[id]
	if !ok || entry.Healthy {
		return true
	}
	return !t.now().Before(entry.NextRetry)
}

// Forget removes all tracked state for id.
func (t *Tracker) Forget(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.entries, id)
}

func (t *Tracker) backoff(failures int) time.Duration {
	if failures <= 1 {
		return t.baseBackoff
	}
	delay := t.baseBackoff
	for i := 1; i < failures; i++ {
		if delay >= t.maxBackoff || delay > t.maxBackoff/2 {
			return t.maxBackoff
		}
		delay *= 2
	}
	return delay
}
