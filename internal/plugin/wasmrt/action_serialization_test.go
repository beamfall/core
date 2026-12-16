package wasmrt

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/pluginsurface"
	sdk "github.com/beamfall/plugin-sdk"
)

func TestStatefulActionAdmission(t *testing.T) {
	ctx := t.Context()
	entered := make(chan struct{})
	resume := make(chan struct{})
	var calls atomic.Int32
	h, err := NewHost(ctx, HostOptions{
		MaxConcurrentCalls: 2, Timeout: 5 * time.Second,
		State: &testStateStore{data: map[string]pluginsurface.StateEntry{}},
		ConfigLookup: func(ctx context.Context, id sdk.ID, _ string) (map[string]string, error) {
			if id == "first" && calls.Add(1) == 1 {
				close(entered)
				select {
				case <-resume:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return nil, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Close(ctx) }()
	wasm := compileCapPluginWASM(t)
	for _, id := range []sdk.ID{"first", "other"} {
		manifest := plugin.BFPManifest{Runtime: plugin.BFPRuntimeWasmWASIV1, ABIVersion: plugin.BFPABIVersion, Capabilities: []string{"surface", "action", "state"}}
		if err := h.LoadModule(ctx, id, manifest, wasm); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan error, 1)
	go func() {
		var out pluginsurface.ActionResponse
		done <- h.Invoke(ctx, "first", OpSurfaceAction, "", pluginsurface.ActionRequest{ActionID: "submit"}, &out)
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("first action did not enter: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("first action stalled")
	}
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	// Even a surface query can mutate this state via hostcalls.
	for _, op := range []string{OpRunAction, OpSurfaceQuery} {
		wait, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		var out any
		err := h.Invoke(wait, "first", op, "", nil, &out)
		cancel()
		if !errors.Is(err, ErrExecutionTimeout) {
			t.Fatalf("waiting %s: %v", op, err)
		}
	}
	if calls.Load() != 1 {
		t.Fatal("second guest started before first returned")
	}
	waiting := make(chan error, 1)
	go func() { _, err := h.RunAction(ctx, "first", "state-list", nil); waiting <- err }()
	if _, err := h.RunAction(ctx, "other", "state-list", nil); err != nil {
		t.Fatalf("independent plugin: %v", err)
	}
	select {
	case err := <-waiting:
		t.Fatalf("second guest overtook first: %v", err)
	default:
	}
	release()
	if err := <-waiting; err != nil {
		t.Fatalf("live waiter: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	if _, err := h.RunAction(ctx, "first", "state-list", nil); err != nil {
		t.Fatalf("subsequent action: %v", err)
	}
}

func TestStatefulWaiterReturnsSlot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := &Host{sem: make(chan struct{}, 2), stateUsers: make(map[sdk.ID]chan struct{})}
		ctx := t.Context()
		first, err := h.admit(ctx, "first", true, false)
		if err != nil {
			t.Fatal(err)
		}
		waiter := make(chan func(), 1)
		go func() { release, _ := h.admit(ctx, "first", true, false); waiter <- release }()
		synctest.Wait()
		if len(h.sem) != 1 || len(waiter) != 0 {
			t.Fatal("blocked invocation consumed capacity or entered early")
		}
		other, err := h.admit(ctx, "other", true, false)
		if err != nil {
			t.Fatal(err)
		}
		// At capacity, a nested child still runs within its parent slot.
		child, err := h.admit(ctx, "child", true, true)
		if err != nil {
			t.Fatal(err)
		}
		child()
		other()
		first()
		release := <-waiter
		if release == nil {
			t.Fatal("waiter was not admitted")
		}
		release()
		if len(h.sem) != 0 || len(h.stateUsers) != 0 {
			t.Fatal("admission leaked resources")
		}
	})
}
