package wasmrt

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/beamfall/core/internal/plugin"
	sdk "github.com/beamfall/plugin-sdk"
)

func TestAdmitPerPluginCapDoesNotStarveGlobalCap(t *testing.T) {
	h := &Host{
		opts: HostOptions{
			MaxConcurrentCalls:          4,
			MaxPerPluginConcurrentCalls: 2,
		},
		sem:        make(chan struct{}, 4),
		stateUsers: make(map[sdk.ID]chan struct{}),
		pluginSems: make(map[sdk.ID]chan struct{}),
	}

	ctx := t.Context()
	r1, err := h.admit(ctx, "plugin-a", false, false)
	if err != nil {
		t.Fatal(err)
	}
	defer r1()
	r2, err := h.admit(ctx, "plugin-a", false, false)
	if err != nil {
		t.Fatal(err)
	}
	defer r2()

	// Third concurrent call for plugin-a must block on per-plugin cap without holding a global slot.
	waitCtx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := h.admit(waitCtx, "plugin-a", false, false); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("3rd call for plugin-a err = %v, want DeadlineExceeded", err)
	}

	// plugin-b can still acquire the remaining 2 global slots.
	rb1, err := h.admit(ctx, "plugin-b", false, false)
	if err != nil {
		t.Fatalf("plugin-b slot 1: %v", err)
	}
	defer rb1()
	rb2, err := h.admit(ctx, "plugin-b", false, false)
	if err != nil {
		t.Fatalf("plugin-b slot 2: %v", err)
	}
	defer rb2()
}

// admitTestHost is a Host with only the admission state admit uses.
func admitTestHost(global, perPlugin int) *Host {
	return &Host{
		opts:       HostOptions{MaxConcurrentCalls: global, MaxPerPluginConcurrentCalls: perPlugin},
		sem:        make(chan struct{}, global),
		stateUsers: make(map[sdk.ID]chan struct{}),
		pluginSems: make(map[sdk.ID]chan struct{}),
	}
}

// A top-level call of a child waits for a global slot that only running
// parents can free, and those parents are invoking that same child.
func TestAdmitNestedChildDoesNotWaitOnQueuedTopLevelCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := admitTestHost(2, 1)
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		mustAdmit := func(id sdk.ID, nested bool) func() {
			t.Helper()
			release, err := h.admit(ctx, id, false, nested)
			if err != nil {
				t.Fatalf("admit(%s, nested=%v): %v", id, nested, err)
			}
			return release
		}
		queue := func(id sdk.ID) <-chan func() {
			admitted := make(chan func(), 1)
			go func() {
				// A failed admission closes admitted, so receiving gives nil.
				defer close(admitted)
				if release, err := h.admit(ctx, id, false, false); err == nil {
					admitted <- release
				}
			}()
			synctest.Wait()
			return admitted
		}

		// A second child call queues behind the running one, then a parent fills
		// the pool and a second parent queues for a global slot.
		firstChild := mustAdmit("child", false)
		secondChild := queue("child")
		firstParent := mustAdmit("parent-a", false)
		secondParent := queue("parent-b")

		// The child's plugin slot passes to the queued child call, and the
		// global slot to the queued parent.
		firstChild()
		synctest.Wait()
		if len(secondParent) != 1 || len(secondChild) != 0 {
			t.Fatalf("parent admitted = %d, child admitted = %d; want the parent only", len(secondParent), len(secondChild))
		}
		otherParent := <-secondParent

		// Both parents now invoke the child from within their own slots.
		mustAdmit("child", true)()
		mustAdmit("child", true)()
		firstParent()
		otherParent()
		release := <-secondChild
		if release == nil {
			t.Fatal("queued child call was never admitted")
		}
		release()
		if len(h.sem) != 0 || len(h.pluginSem("child")) != 0 || len(h.pluginSem("parent-a")) != 0 || len(h.pluginSem("parent-b")) != 0 {
			t.Fatal("admission leaked slots")
		}
	})
}

// Two plugins at their per-plugin cap that extend each other must not wait on
// each other's plugin slots.
func TestAdmitMutualExtensionsDoNotWaitOnEachOther(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := admitTestHost(2, 1)
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		for _, id := range []sdk.ID{"plugin-a", "plugin-b"} {
			release, err := h.admit(ctx, id, false, false)
			if err != nil {
				t.Fatal(err)
			}
			defer release()
		}
		for _, id := range []sdk.ID{"plugin-a", "plugin-b"} {
			release, err := h.admit(ctx, id, false, true)
			if err != nil {
				t.Fatalf("nested admit(%s): %v", id, err)
			}
			release()
		}
	})
}

func TestExtensionCallTimeoutHonorsSlotUpToCeiling(t *testing.T) {
	h := &Host{
		opts: HostOptions{
			Timeout:            15 * time.Second,
			MaxConcurrentCalls: 4,
		},
	}

	// Simulate InvokeExtension setting 30s (within MaxExtensionTimeoutSeconds=60s).
	hardCeiling := time.Duration(plugin.MaxExtensionTimeoutSeconds) * time.Second
	slotTimeout := min(30*time.Second, hardCeiling)
	ctx := withExtensionCallTimeout(t.Context(), slotTimeout)
	got, ok := extensionCallTimeoutFromContext(ctx)
	if !ok || got != 30*time.Second {
		t.Fatalf("extensionCallTimeoutFromContext = (%v, %v), want 30s, true", got, ok)
	}

	// Exceeding hardCeiling (e.g. 90s) is clamped to MaxExtensionTimeoutSeconds (60s).
	clamped := min(90*time.Second, hardCeiling)
	if clamped != 60*time.Second {
		t.Fatalf("clamped timeout = %v, want 60s", clamped)
	}
	_ = h
}

func TestTelemetryTracksRollingHealthAndSurfaceHealthy(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	h := &Host{
		telemetry: newTelemetryStore(),
		modules: map[sdk.ID]loadedModule{
			"surf-addon": {
				caps: map[string]bool{"surface": true},
				manifest: plugin.BFPManifest{
					PluginID: "surf-addon",
					ViewerSurfaces: []plugin.ViewerSurfaceSpec{{
						ID:        "panel",
						Placement: plugin.ViewerSurfacePlacementWorkflow,
						Title:     plugin.L("Panel"),
					}},
				},
			},
		},
	}
	rec := h.telemetry.getOrCreate("surf-addon")
	rec.now = func() time.Time { return now }

	// Initially healthy.
	if surfs := h.SurfaceDescriptors("", "", true); len(surfs) != 1 || !surfs[0].Healthy {
		t.Fatalf("initial SurfaceDescriptors = %+v, want Healthy=true", surfs)
	}

	// 3 consecutive errors trip health backoff.
	for range 3 {
		rec.recordInvocation(10*time.Millisecond, errors.New("boom"))
	}
	if surfs := h.SurfaceDescriptors("", "", true); len(surfs) != 1 || surfs[0].Healthy {
		t.Fatalf("post-failure SurfaceDescriptors = %+v, want Healthy=false", surfs)
	}
	if diag, ok := h.Diagnostics("surf-addon"); !ok || diag.Healthy {
		t.Fatalf("post-failure Diagnostics = (%+v, %v), want Healthy=false", diag, ok)
	}

	// Successful call restores health immediately.
	rec.recordInvocation(5*time.Millisecond, nil)
	if surfs := h.SurfaceDescriptors("", "", true); len(surfs) != 1 || !surfs[0].Healthy {
		t.Fatalf("recovered SurfaceDescriptors = %+v, want Healthy=true", surfs)
	}
}
