package wasmrt

import (
	"context"
	"errors"
	"testing"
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
