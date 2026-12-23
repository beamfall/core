package wasmrt

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/beamfall/core/internal/plugin"
	sdk "github.com/beamfall/plugin-sdk"
)

func TestConcurrentFailuresAfterSuccess(t *testing.T) {
	cb := newCircuitBreakerRegistry(2, time.Minute, nil)
	const id = "overlap"
	a, b, c := cb.allow(id), cb.allow(id), cb.allow(id)
	cb.recordResult(id, a, true, nil)
	cb.recordResult(id, b, true, ErrExecutionTimeout)
	cb.recordResult(id, c, true, ErrExecutionTimeout)
	if cb.state(id) != circuitOpen {
		t.Fatal("concurrent failures ignored")
	}
}

func TestCircuitBreakerTransitions(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	cb := newCircuitBreakerRegistry(3, 10*time.Second, func() time.Time { return now })
	pluginA := sdk.ID("plugin-a")
	pluginB := sdk.ID("plugin-b")

	// Failures below threshold keep the circuit closed; success resets the streak.
	for i := 0; i < 2; i++ {
		tok := cb.allow(pluginA)
		if !tok.allowed {
			t.Fatalf("expected allow=true before threshold at step %d", i)
		}
		cb.recordResult(pluginA, tok, true, errors.New("boom"))
	}
	if cb.state(pluginA) != circuitClosed {
		t.Fatalf("state = %v, want circuitClosed", cb.state(pluginA))
	}
	tok := cb.allow(pluginA)
	if !tok.allowed {
		t.Fatal("expected allow=true before reset success")
	}
	cb.recordResult(pluginA, tok, true, nil)

	// Three consecutive failures (including ErrExecutionTimeout) trip the breaker open.
	errs := []error{errors.New("fail-1"), ErrExecutionTimeout, errors.New("fail-3")}
	for i, err := range errs {
		tok := cb.allow(pluginA)
		if !tok.allowed {
			t.Fatalf("expected allow=true at failure %d", i)
		}
		cb.recordResult(pluginA, tok, true, err)
	}
	if cb.state(pluginA) != circuitOpen {
		t.Fatalf("state = %v, want circuitOpen", cb.state(pluginA))
	}
	if cb.allow(pluginA).allowed {
		t.Fatal("expected allow=false while circuit is open before cooldown")
	}

	// Other plugins remain unaffected.
	if !cb.allow(pluginB).allowed {
		t.Fatal("expected pluginB to remain closed when pluginA trips")
	}

	// After cooldown, one half-open probe is admitted; concurrent callers are rejected.
	now = now.Add(10 * time.Second)
	probeTok := cb.allow(pluginA)
	if !probeTok.allowed {
		t.Fatal("expected half-open probe to be admitted after cooldown")
	}
	if cb.state(pluginA) != circuitHalfOpen {
		t.Fatalf("state = %v, want circuitHalfOpen", cb.state(pluginA))
	}
	if cb.allow(pluginA).allowed {
		t.Fatal("expected second concurrent caller to be rejected while probe is in flight")
	}

	// Failed probe re-opens the circuit and restarts cooldown.
	cb.recordResult(pluginA, probeTok, true, ErrExecutionTimeout)
	if cb.state(pluginA) != circuitOpen {
		t.Fatalf("state = %v, want circuitOpen after failed probe", cb.state(pluginA))
	}
	now = now.Add(5 * time.Second)
	if cb.allow(pluginA).allowed {
		t.Fatal("expected allow=false before new cooldown elapses")
	}

	// After cooldown again, a succeeding probe closes the circuit and resets failures.
	now = now.Add(5 * time.Second)
	probeTok2 := cb.allow(pluginA)
	if !probeTok2.allowed {
		t.Fatal("expected half-open probe after second cooldown")
	}
	cb.recordResult(pluginA, probeTok2, true, nil)
	if cb.state(pluginA) != circuitClosed {
		t.Fatalf("state = %v, want circuitClosed after successful probe", cb.state(pluginA))
	}
	if !cb.allow(pluginA).allowed {
		t.Fatal("expected allow=true after circuit closed")
	}
}

func TestCircuitBreakerIgnoresCallerCancellation(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	cb := newCircuitBreakerRegistry(2, 5*time.Second, func() time.Time { return now })
	id := sdk.ID("plugin-cancel")

	// Caller cancellation must not trip the circuit.
	for i := 0; i < 4; i++ {
		tok := cb.allow(id)
		if !tok.allowed {
			t.Fatalf("expected allow=true at step %d", i)
		}
		cb.recordResult(id, tok, true, context.Canceled)
	}
	if cb.state(id) != circuitClosed {
		t.Fatalf("state = %v, want circuitClosed after context.Canceled", cb.state(id))
	}

	// Trip with real failures, enter half-open, then cancel the probe: probe slot is released.
	cb.recordResult(id, cb.allow(id), true, errors.New("fail-1"))
	cb.recordResult(id, cb.allow(id), true, errors.New("fail-2"))
	if cb.state(id) != circuitOpen {
		t.Fatalf("state = %v, want circuitOpen", cb.state(id))
	}

	now = now.Add(5 * time.Second)
	probeTok := cb.allow(id)
	if !probeTok.allowed {
		t.Fatal("expected half-open probe")
	}
	cb.recordResult(id, probeTok, true, context.Canceled)
	if !cb.allow(id).allowed {
		t.Fatal("expected another half-open probe after caller-cancelled probe")
	}
}

func TestCircuitBreakerIgnoresStaleEpochResults(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	cb := newCircuitBreakerRegistry(2, 10*time.Second, func() time.Time { return now })
	id := sdk.ID("plugin-epoch")

	// Admit a slow call while closed, then trip the breaker with two concurrent failures.
	slowTok := cb.allow(id)
	if !slowTok.allowed {
		t.Fatal("expected slow call to be admitted")
	}
	cb.recordResult(id, cb.allow(id), true, errors.New("fail-1"))
	cb.recordResult(id, cb.allow(id), true, errors.New("fail-2"))
	if cb.state(id) != circuitOpen {
		t.Fatalf("state = %v, want circuitOpen", cb.state(id))
	}

	// Late success from the pre-open epoch must NOT close the breaker.
	cb.recordResult(id, slowTok, true, nil)
	if cb.state(id) != circuitOpen {
		t.Fatalf("state after stale success = %v, want circuitOpen", cb.state(id))
	}
	if cb.allow(id).allowed {
		t.Fatal("breaker should remain open during cooldown after stale success")
	}

	// Advance past cooldown and admit a half-open probe.
	now = now.Add(10 * time.Second)
	probeTok := cb.allow(id)
	if !probeTok.allowed {
		t.Fatal("expected half-open probe after cooldown")
	}

	// Late cancellation from the pre-open epoch must NOT release the active probe slot.
	cb.recordResult(id, slowTok, true, context.Canceled)
	if cb.allow(id).allowed {
		t.Fatal("stale cancellation must not release active half-open probe slot")
	}

	// Completing the actual probe closes the breaker.
	cb.recordResult(id, probeTok, true, nil)
	if cb.state(id) != circuitClosed {
		t.Fatalf("state after real probe success = %v, want circuitClosed", cb.state(id))
	}
}

func TestHostInvokeCircuitBreaker(t *testing.T) {
	ctx := context.Background()
	wasmBytes := compileSamplePluginWASM(t)

	host, err := NewHost(ctx, HostOptions{
		Timeout:                 1 * time.Second,
		CircuitBreakerThreshold: 2,
		CircuitBreakerCooldown:  40 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewHost: %v", err)
	}
	defer func() { _ = host.Close(context.Background()) }()

	manifestA := plugin.BFPManifest{
		ABIVersion:   plugin.BFPABIVersion,
		PluginID:     "cb-plugin-a",
		Runtime:      plugin.BFPRuntimeWasmWASIV1,
		Capabilities: []string{"action", "parser"},
	}
	manifestB := plugin.BFPManifest{
		ABIVersion:   plugin.BFPABIVersion,
		PluginID:     "cb-plugin-b",
		Runtime:      plugin.BFPRuntimeWasmWASIV1,
		Capabilities: []string{"action"},
	}
	if err := host.LoadModule(ctx, "cb-plugin-a", manifestA, wasmBytes); err != nil {
		t.Fatalf("LoadModule A: %v", err)
	}
	if err := host.LoadModule(ctx, "cb-plugin-b", manifestB, wasmBytes); err != nil {
		t.Fatalf("LoadModule B: %v", err)
	}

	// Two consecutive timeouts/failures trip cb-plugin-a's circuit breaker.
	for i := 0; i < 2; i++ {
		_, err := host.RunAction(ctx, "cb-plugin-a", "spin-timeout", nil)
		if !errors.Is(err, ErrExecutionTimeout) {
			t.Fatalf("call %d RunAction(spin-timeout) err = %v, want ErrExecutionTimeout", i+1, err)
		}
	}

	// Subsequent call to cb-plugin-a fails fast with ErrCircuitOpen.
	if _, err := host.RunAction(ctx, "cb-plugin-a", "echo", map[string]string{"k": "v"}); !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("open circuit RunAction(echo) err = %v, want ErrCircuitOpen", err)
	}

	// cb-plugin-b is isolated and continues to succeed.
	if resp, err := host.RunAction(ctx, "cb-plugin-b", "echo", map[string]string{"k": "v"}); err != nil {
		t.Fatalf("cb-plugin-b RunAction(echo) = (%+v, %v), want nil err", resp, err)
	}

	// After cooldown, a half-open probe succeeds and closes the circuit.
	time.Sleep(55 * time.Millisecond)
	if resp, err := host.RunAction(ctx, "cb-plugin-a", "echo", map[string]string{"k": "v"}); err != nil {
		t.Fatalf("half-open probe RunAction(echo) = (%+v, %v), want nil err", resp, err)
	}
	if resp, err := host.RunAction(ctx, "cb-plugin-a", "echo", map[string]string{"k": "v"}); err != nil {
		t.Fatalf("post-recovery RunAction(echo) = (%+v, %v), want nil err", resp, err)
	}
}
