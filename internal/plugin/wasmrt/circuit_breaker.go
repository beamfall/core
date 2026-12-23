package wasmrt

import (
	"context"
	"errors"
	"sync"
	"time"

	sdk "github.com/beamfall/plugin-sdk"
)

const (
	defaultCircuitBreakerThreshold = 5
	defaultCircuitBreakerCooldown  = 30 * time.Second
)

// ErrCircuitOpen is returned when a plugin's circuit breaker is open or a
// half-open probe is already in flight.
var ErrCircuitOpen = errors.New("WASM plugin circuit breaker is open")

type circuitState int

const (
	circuitClosed circuitState = iota
	circuitOpen
	circuitHalfOpen
)

type pluginCircuitBreaker struct {
	state               circuitState
	consecutiveFailures int
	openedAt            time.Time
	probeInFlight       bool
}

type circuitBreakerRegistry struct {
	mu        sync.Mutex
	threshold int
	cooldown  time.Duration
	now       func() time.Time
	breakers  map[sdk.ID]*pluginCircuitBreaker
}

func newCircuitBreakerRegistry(threshold int, cooldown time.Duration, now func() time.Time) *circuitBreakerRegistry {
	if threshold <= 0 {
		threshold = defaultCircuitBreakerThreshold
	}
	if cooldown <= 0 {
		cooldown = defaultCircuitBreakerCooldown
	}
	if now == nil {
		now = time.Now
	}
	return &circuitBreakerRegistry{
		threshold: threshold,
		cooldown:  cooldown,
		now:       now,
		breakers:  make(map[sdk.ID]*pluginCircuitBreaker),
	}
}

func (r *circuitBreakerRegistry) entryLocked(pluginID sdk.ID) *pluginCircuitBreaker {
	b, ok := r.breakers[pluginID]
	if !ok {
		b = &pluginCircuitBreaker{state: circuitClosed}
		r.breakers[pluginID] = b
	}
	return b
}

// allow reports whether a call to pluginID may proceed. When an open circuit's
// cooldown has elapsed, it transitions to half-open and admits a single probe.
func (r *circuitBreakerRegistry) allow(pluginID sdk.ID) bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	b := r.entryLocked(pluginID)
	switch b.state {
	case circuitClosed:
		return true
	case circuitOpen:
		if r.now().Sub(b.openedAt) >= r.cooldown {
			b.state = circuitHalfOpen
			b.probeInFlight = true
			return true
		}
		return false
	case circuitHalfOpen:
		if b.probeInFlight {
			return false
		}
		b.probeInFlight = true
		return true
	default:
		return false
	}
}

// recordResult updates the breaker for pluginID after an admitted invocation.
// Caller-initiated context cancellations release any in-flight half-open probe
// without counting as a plugin failure.
func (r *circuitBreakerRegistry) recordResult(pluginID sdk.ID, err error) {
	if err == nil {
		r.recordSuccess(pluginID)
		return
	}
	if errors.Is(err, context.Canceled) && !errors.Is(err, ErrExecutionTimeout) {
		r.releaseProbe(pluginID)
		return
	}
	r.recordFailure(pluginID)
}

func (r *circuitBreakerRegistry) recordSuccess(pluginID sdk.ID) {
	r.mu.Lock()
	defer r.mu.Unlock()

	b := r.entryLocked(pluginID)
	b.state = circuitClosed
	b.consecutiveFailures = 0
	b.openedAt = time.Time{}
	b.probeInFlight = false
}

func (r *circuitBreakerRegistry) recordFailure(pluginID sdk.ID) {
	r.mu.Lock()
	defer r.mu.Unlock()

	b := r.entryLocked(pluginID)
	switch b.state {
	case circuitHalfOpen:
		b.state = circuitOpen
		b.openedAt = r.now()
		b.probeInFlight = false
	case circuitClosed:
		b.consecutiveFailures++
		if b.consecutiveFailures >= r.threshold {
			b.state = circuitOpen
			b.openedAt = r.now()
			b.probeInFlight = false
		}
	case circuitOpen:
		b.openedAt = r.now()
		b.probeInFlight = false
	}
}

func (r *circuitBreakerRegistry) releaseProbe(pluginID sdk.ID) {
	r.mu.Lock()
	defer r.mu.Unlock()

	b, ok := r.breakers[pluginID]
	if !ok {
		return
	}
	if b.state == circuitHalfOpen {
		b.probeInFlight = false
	}
}

func (r *circuitBreakerRegistry) reset(pluginID sdk.ID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.breakers, pluginID)
}

func (r *circuitBreakerRegistry) state(pluginID sdk.ID) circuitState {
	r.mu.Lock()
	defer r.mu.Unlock()
	b, ok := r.breakers[pluginID]
	if !ok {
		return circuitClosed
	}
	return b.state
}
