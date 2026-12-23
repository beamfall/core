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

type admissionToken struct {
	allowed bool
	epoch   uint64
	isProbe bool
}

type pluginCircuitBreaker struct {
	state               circuitState
	epoch               uint64
	consecutiveFailures int
	openedAt            time.Time
	probeInFlight       bool
}

type circuitBreakerRegistry struct {
	mu        sync.Mutex
	threshold int
	cooldown  time.Duration
	now       func() time.Time
	nextEpoch uint64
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

func (r *circuitBreakerRegistry) allocEpochLocked() uint64 {
	r.nextEpoch++
	return r.nextEpoch
}

func (r *circuitBreakerRegistry) entryLocked(pluginID sdk.ID) *pluginCircuitBreaker {
	b, ok := r.breakers[pluginID]
	if !ok {
		b = &pluginCircuitBreaker{
			state: circuitClosed,
			epoch: r.allocEpochLocked(),
		}
		r.breakers[pluginID] = b
	}
	return b
}

// allow reports whether a call to pluginID may proceed and returns an admission
// token bound to the breaker's current epoch. When an open circuit's cooldown
// has elapsed, it transitions to half-open and admits a single probe.
func (r *circuitBreakerRegistry) allow(pluginID sdk.ID) admissionToken {
	r.mu.Lock()
	defer r.mu.Unlock()

	b := r.entryLocked(pluginID)
	switch b.state {
	case circuitClosed:
		return admissionToken{allowed: true, epoch: b.epoch}
	case circuitOpen:
		if r.now().Sub(b.openedAt) >= r.cooldown {
			b.state = circuitHalfOpen
			b.probeInFlight = true
			b.epoch = r.allocEpochLocked()
			return admissionToken{allowed: true, epoch: b.epoch, isProbe: true}
		}
		return admissionToken{}
	case circuitHalfOpen:
		if b.probeInFlight {
			return admissionToken{}
		}
		b.probeInFlight = true
		b.epoch = r.allocEpochLocked()
		return admissionToken{allowed: true, epoch: b.epoch, isProbe: true}
	default:
		return admissionToken{}
	}
}

// recordResult updates the breaker for pluginID after an admitted invocation.
// Results from an earlier breaker epoch are ignored. Early host, queue, or
// caller exits before guest execution (pluginExecuted == false) and
// caller-initiated context cancellations release any in-flight half-open probe
// without counting as a plugin failure.
func (r *circuitBreakerRegistry) recordResult(pluginID sdk.ID, token admissionToken, pluginExecuted bool, err error) {
	if !token.allowed {
		return
	}
	if err == nil {
		r.recordSuccess(pluginID, token)
		return
	}
	if !pluginExecuted || (errors.Is(err, context.Canceled) && !errors.Is(err, ErrExecutionTimeout)) {
		r.releaseProbe(pluginID, token)
		return
	}
	r.recordFailure(pluginID, token)
}

func (r *circuitBreakerRegistry) recordSuccess(pluginID sdk.ID, token admissionToken) {
	r.mu.Lock()
	defer r.mu.Unlock()

	b, ok := r.breakers[pluginID]
	if !ok || b.epoch != token.epoch {
		return
	}
	if b.state != circuitClosed {
		b.epoch = r.allocEpochLocked()
	}
	b.state = circuitClosed
	b.consecutiveFailures = 0
	b.openedAt = time.Time{}
	b.probeInFlight = false
}

func (r *circuitBreakerRegistry) recordFailure(pluginID sdk.ID, token admissionToken) {
	r.mu.Lock()
	defer r.mu.Unlock()

	b, ok := r.breakers[pluginID]
	if !ok || b.epoch != token.epoch {
		return
	}
	switch b.state {
	case circuitHalfOpen:
		b.state = circuitOpen
		b.openedAt = r.now()
		b.probeInFlight = false
		b.epoch = r.allocEpochLocked()
	case circuitClosed:
		b.consecutiveFailures++
		if b.consecutiveFailures >= r.threshold {
			b.state = circuitOpen
			b.openedAt = r.now()
			b.probeInFlight = false
			b.epoch = r.allocEpochLocked()
		}
	case circuitOpen:
		b.openedAt = r.now()
		b.probeInFlight = false
		b.epoch = r.allocEpochLocked()
	}
}

func (r *circuitBreakerRegistry) releaseProbe(pluginID sdk.ID, token admissionToken) {
	r.mu.Lock()
	defer r.mu.Unlock()

	b, ok := r.breakers[pluginID]
	if !ok || b.epoch != token.epoch {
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
