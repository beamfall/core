package wasmrt

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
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
	// A direct action and a surface action access the same plugin state.
	wait, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if _, err := h.RunAction(wait, "first", "state-list", nil); !errors.Is(err, ErrExecutionTimeout) {
		t.Fatalf("waiting action: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatal("second guest started before first returned")
	}
	if _, err := h.RunAction(ctx, "other", "state-list", nil); err != nil {
		t.Fatalf("independent plugin: %v", err)
	}
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	if _, err := h.RunAction(ctx, "first", "state-list", nil); err != nil {
		t.Fatalf("subsequent action: %v", err)
	}
}
