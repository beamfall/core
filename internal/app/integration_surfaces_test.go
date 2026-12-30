package app

import (
	"errors"
	"testing"
	"time"

	"github.com/beamfall/core/internal/integrationhost"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/pluginsurface"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func surfaceWorker(st *store.Store, id string, specs ...plugin.ViewerSurfaceSpec) *integrationManager {
	w := &integrationManager{st: st, pluginID: id}
	if specs != nil {
		w.hasManifest = true
		w.manifest.ViewerSurfaces = specs
	}
	return w
}

func TestIntegrationManagerPluginSurfacesFiltersAndSorts(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := storetest.Open(t)

	var nilMgr *integrationManager
	if got, err := nilMgr.PluginSurfaces(ctx, "", "en", true); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("nil manager surfaces = %v, %v", got, err)
	}
	if got := (&integrationManager{}).allWorkers(); got != nil {
		t.Fatalf("unnamed single manager workers = %v", got)
	}

	alpha := surfaceWorker(st, "alpha",
		plugin.ViewerSurfaceSpec{
			ID: "browse", Placement: "sidebar", Title: plugin.L("<b>Browse</b>"), NavLabel: plugin.L("Nav"),
			Description: plugin.L("Desc"), SearchPlaceholder: plugin.L("Find"), Searchable: true,
		},
		plugin.ViewerSurfaceSpec{ID: "admin", Placement: "sidebar", Title: plugin.L("Admin"), AdminOnly: true},
		plugin.ViewerSurfaceSpec{ID: "detail", Placement: "media-detail", Title: plugin.L("Detail")},
	)
	alpha.supervisor = integrationhost.NewSupervisor("alpha", integrationhost.Artifact{}, nil, nil, nil)
	beta := surfaceWorker(st, "beta", plugin.ViewerSurfaceSpec{ID: "b1", Placement: "sidebar", Title: plugin.L("Beta")})
	inactive := surfaceWorker(st, "inactive", plugin.ViewerSurfaceSpec{ID: "x", Placement: "sidebar", Title: plugin.L("X")})
	if err := st.SetPluginActivation(ctx, "inactive", false, time.Now()); err != nil {
		t.Fatal(err)
	}
	fleet := &integrationManager{st: st, workers: map[string]*integrationManager{
		"beta":       beta,
		"alpha":      alpha,
		"inactive":   inactive,
		"nomanifest": surfaceWorker(st, "nomanifest"),
		"nil":        nil,
	}}

	all, err := fleet.PluginSurfaces(ctx, "", "en", true)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, d := range all {
		ids = append(ids, d.PluginID+"/"+d.SurfaceID)
	}
	want := []string{"alpha/browse", "alpha/admin", "alpha/detail", "beta/b1"}
	if len(ids) != len(want) {
		t.Fatalf("surfaces = %v, want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("surfaces = %v, want %v", ids, want)
		}
	}
	browse := all[0]
	if browse.Title != "Browse" || browse.NavLabel != "Nav" || browse.Description != "Desc" ||
		browse.SearchPlaceholder != "Find" || !browse.Searchable || browse.Healthy {
		t.Fatalf("browse descriptor = %+v (markup must be stripped, unconnected supervisor unhealthy)", browse)
	}

	viewer, err := fleet.PluginSurfaces(ctx, "sidebar", "en", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(viewer) != 2 || viewer[0].SurfaceID != "browse" || viewer[1].SurfaceID != "b1" {
		t.Fatalf("viewer sidebar surfaces = %+v", viewer)
	}

	single := surfaceWorker(st, "solo", plugin.ViewerSurfaceSpec{ID: "s", Placement: "sidebar", Title: plugin.L("Solo")})
	got, err := single.PluginSurfaces(ctx, "", "en", false)
	if err != nil || len(got) != 1 || got[0].PluginID != "solo" {
		t.Fatalf("single-worker surfaces = %+v, %v", got, err)
	}
}

func TestIntegrationManagerSurfaceAuthorization(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := storetest.Open(t)
	specs := []plugin.ViewerSurfaceSpec{
		{ID: "open", Placement: "sidebar", Title: plugin.L("Open")},
		{ID: "admin", Placement: "sidebar", Title: plugin.L("Admin"), AdminOnly: true},
	}
	worker := surfaceWorker(st, "alpha", specs...)
	fleet := &integrationManager{st: st, workers: map[string]*integrationManager{
		"alpha":      worker,
		"nomanifest": surfaceWorker(st, "nomanifest"),
		"inactive":   surfaceWorker(st, "inactive", specs...),
	}}
	if err := st.SetPluginActivation(ctx, "inactive", false, time.Now()); err != nil {
		t.Fatal(err)
	}

	var nilMgr *integrationManager
	if nilMgr.workerByID("alpha") != nil {
		t.Fatal("nil manager resolved a worker")
	}
	if _, err := nilMgr.QueryPluginSurface(ctx, "alpha", pluginsurface.QueryRequest{SurfaceID: "open"}, true); !errors.Is(err, integrationhost.ErrSurfaceUnavailable) {
		t.Fatalf("nil manager query = %v", err)
	}

	cases := []struct {
		name       string
		pluginID   string
		surfaceID  string
		allowAdmin bool
		want       error
	}{
		{"unknown worker", "missing", "open", true, integrationhost.ErrSurfaceUnavailable},
		{"no manifest", "nomanifest", "open", true, integrationhost.ErrSurfaceUnavailable},
		{"deactivated", "inactive", "open", true, integrationhost.ErrPluginDeactivated},
		{"undeclared surface", "alpha", "ghost", true, integrationhost.ErrSurfaceUnavailable},
		{"admin surface for viewer", "alpha", "admin", false, integrationhost.ErrPermissionDenied},
		{"no supervisor", "alpha", "open", false, integrationhost.ErrSurfaceUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := fleet.QueryPluginSurface(ctx, tc.pluginID, pluginsurface.QueryRequest{SurfaceID: tc.surfaceID}, tc.allowAdmin); !errors.Is(err, tc.want) {
				t.Fatalf("QueryPluginSurface = %v, want %v", err, tc.want)
			}
			if _, err := fleet.InvokePluginSurfaceAction(ctx, tc.pluginID, pluginsurface.ActionRequest{SurfaceID: tc.surfaceID}, tc.allowAdmin); !errors.Is(err, tc.want) {
				t.Fatalf("InvokePluginSurfaceAction = %v, want %v", err, tc.want)
			}
		})
	}

	// A supervisor that never connected is still unavailable, even for admins.
	worker.supervisor = integrationhost.NewSupervisor("alpha", integrationhost.Artifact{}, nil, nil, nil)
	if _, err := fleet.QueryPluginSurface(ctx, "alpha", pluginsurface.QueryRequest{SurfaceID: "admin"}, true); !errors.Is(err, integrationhost.ErrSurfaceUnavailable) {
		t.Fatalf("disconnected supervisor query = %v", err)
	}

	// Single-worker mode resolves only its own plugin ID.
	if worker.workerByID("alpha") != worker || worker.workerByID("beta") != nil {
		t.Fatal("single-worker lookup mismatch")
	}
}
