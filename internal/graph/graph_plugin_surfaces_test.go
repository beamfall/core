package graph

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/manifest"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/pluginsurface"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	sdk "github.com/beamfall/plugin-sdk"
)

type fakePluginSurfaceService struct {
	surfaces      []pluginsurface.SurfaceDescriptor
	lastQuery     pluginsurface.QueryRequest
	lastQueryPlug string
	lastAction    pluginsurface.ActionRequest
	lastActPlug   string
}

func (f *fakePluginSurfaceService) PluginSurfaces(_ context.Context, placement, _ string, includeAdmin bool) ([]pluginsurface.SurfaceDescriptor, error) {
	var out []pluginsurface.SurfaceDescriptor
	for _, s := range f.surfaces {
		if placement != "" && s.Placement != placement {
			continue
		}
		if s.AdminOnly && !includeAdmin {
			continue
		}
		out = append(out, s)
	}
	return out, nil
}

func (f *fakePluginSurfaceService) QueryPluginSurface(_ context.Context, pluginID string, req pluginsurface.QueryRequest, allowAdmin bool) (pluginsurface.QueryResponse, error) {
	for _, s := range f.surfaces {
		if s.PluginID == pluginID && s.SurfaceID == req.SurfaceID && s.AdminOnly && !allowAdmin {
			return pluginsurface.QueryResponse{}, clientError("forbidden")
		}
	}
	f.lastQueryPlug = pluginID
	f.lastQuery = req
	return pluginsurface.QueryResponse{
		Title: "External Discovery",
		Items: []pluginsurface.SurfaceItem{{
			ID:         "item-1",
			Title:      "Result One",
			BadgeLabel: "Open",
			BadgeTone:  pluginsurface.BadgeToneNeutral,
		}},
	}, nil
}

func (f *fakePluginSurfaceService) InvokePluginSurfaceAction(_ context.Context, pluginID string, req pluginsurface.ActionRequest, allowAdmin bool) (pluginsurface.ActionResponse, error) {
	for _, s := range f.surfaces {
		if s.PluginID == pluginID && s.SurfaceID == req.SurfaceID && s.AdminOnly && !allowAdmin {
			return pluginsurface.ActionResponse{}, clientError("forbidden")
		}
	}
	f.lastActPlug = pluginID
	f.lastAction = req
	return pluginsurface.ActionResponse{
		OK:      true,
		Message: "Completed",
		Refresh: true,
	}, nil
}

func makeTestSurfaceBundle(id, sensitivity string) plugin.Bundle {
	return plugin.Bundle{
		ID:               plugin.ID(id),
		Version:          "1.0.0",
		SDKFloor:         "0.4.7",
		SDKCeiling:       sdk.Version,
		DisplayName:      plugin.L(id),
		MediaLabel:       plugin.L(id),
		StoreSensitivity: sensitivity,
		Layouts: []plugin.LayoutSpec{{
			ID:       "home",
			Role:     "browse",
			Sections: []plugin.SectionSpec{{ID: "all", Kind: "grid", Title: plugin.L("All"), Source: plugin.SourceSpec{Kind: "all-items"}}},
		}},
	}
}

func TestPluginSurfacesGraphGuardsAndCallerStamping(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	if err := st.EnrollDevice(t.Context(),
		store.Device{ID: "device-app-viewer", Name: "App Viewer", Role: store.DeviceRoleViewer, DistributionClass: store.DeviceDistributionAppStore, SecretHash: store.HashDeviceSecret("app-v-secret")},
		store.Session{ExpiresAt: store.SeedSessionExpiry, ID: "session-app-viewer", DeviceID: "device-app-viewer", ProfileID: "profile-default"},
	); err != nil {
		t.Fatal(err)
	}
	managedProfile, err := st.CreateProfile(t.Context(), "Managed", store.ProfileManaged, store.LibraryFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.EnrollDevice(t.Context(),
		store.Device{ID: "device-surface-managed", Name: "Managed Viewer", Role: store.DeviceRoleViewer, SecretHash: store.HashDeviceSecret("managed-secret")},
		store.Session{ExpiresAt: store.SeedSessionExpiry, ID: "session-surface-managed", DeviceID: "device-surface-managed", ProfileID: managedProfile.ID},
	); err != nil {
		t.Fatal(err)
	}

	reg, err := plugin.NewInventoryRegistry(
		[]plugin.Bundle{
			makeTestSurfaceBundle("requests", ""),
			makeTestSurfaceBundle("adult", "adult"),
			makeTestSurfaceBundle("community-host", ""),
		},
		nil,
		map[plugin.ID]plugin.PluginStanding{
			"requests":       {Provenance: plugin.ProvenanceFirstParty, TrustState: plugin.PluginTrusted},
			"adult":          {Provenance: plugin.ProvenanceFirstParty, TrustState: plugin.PluginTrusted},
			"community-host": {Provenance: plugin.ProvenanceThirdParty, TrustState: plugin.PluginTrusted},
		},
	)
	if err != nil {
		t.Fatal(err)
	}

	svc := &fakePluginSurfaceService{
		surfaces: []pluginsurface.SurfaceDescriptor{
			{PluginID: "requests", SurfaceID: "queue", Placement: "workflow", Title: "Requests", Healthy: true},
			{PluginID: "requests", SurfaceID: "admin-ops", Placement: "workflow", Title: "Admin Workflow", AdminOnly: true, Healthy: true},
			{PluginID: "adult", SurfaceID: "search", Placement: "search", Title: "Sensitive", Healthy: true},
			{PluginID: "community-host", SurfaceID: "search", Placement: "search", Title: "Community Discovery", Healthy: true},
		},
	}
	handler := NewHandler(
		manifest.NewService(st, func() time.Time { return time.Unix(0, 0).UTC() }, reg),
		auth.NewService(st),
		st,
		reg,
	)
	handler.SetPluginSurfaceService(svc)

	authorizeApp := func(r *http.Request) {
		r.Header.Set("X-Beamfall-Session", "session-app-viewer")
		r.Header.Set("X-Beamfall-Device", "device-app-viewer")
		r.Header.Set("X-Beamfall-Device-Secret", "app-v-secret")
	}
	authorizeManaged := func(r *http.Request) {
		r.Header.Set("X-Beamfall-Session", "session-surface-managed")
		r.Header.Set("X-Beamfall-Device", "device-surface-managed")
		r.Header.Set("X-Beamfall-Device-Secret", "managed-secret")
	}

	// App Store device sees ONLY official signed store-safe surfaces (here: "requests"),
	// never third-party ("community-host") or sensitive ("adult") plugins.
	data, errs := post(t, handler, `{"query":"query { pluginSurfaces { pluginID surfaceID officialSigned pluginProvenance pluginTrustState storeSensitivity } }"}`, authorizeApp)
	if len(errs) != 0 {
		t.Fatalf("app pluginSurfaces errs = %#v", errs)
	}
	var listed []pluginsurface.SurfaceDescriptor
	mustUnmarshal(t, data["pluginSurfaces"], &listed)
	if len(listed) != 1 || listed[0].PluginID != "requests" || listed[0].SurfaceID != "queue" || !listed[0].OfficialSigned {
		t.Fatalf("app store device pluginSurfaces = %+v, want only official signed requests surfaces", listed)
	}
	// App Store device CAN query the official signed store-safe plugin, and CANNOT query community or sensitive ones.
	_, errs = post(t, handler,
		`{"query":"query($pluginID:String!,$surfaceID:String!){ pluginSurfaceQuery(pluginID:$pluginID,surfaceID:$surfaceID){ title } }","variables":{"pluginID":"requests","surfaceID":"queue"}}`,
		authorizeApp)
	if len(errs) != 0 {
		t.Fatalf("app store device query on official requests failed: %#v", errs)
	}
	for _, blockedID := range []string{"community-host", "adult"} {
		_, errs = post(t, handler,
			`{"query":"query($pluginID:String!,$surfaceID:String!){ pluginSurfaceQuery(pluginID:$pluginID,surfaceID:$surfaceID){ title } }","variables":{"pluginID":"`+blockedID+`","surfaceID":"search"}}`,
			authorizeApp)
		if len(errs) == 0 {
			t.Fatalf("app store device should be refused pluginSurfaceQuery for %s", blockedID)
		}
	}

	if !isAppStoreBuild {
		// Non-owner managed profile on direct/web sees non-admin surfaces including third-party ones.
		data, errs = post(t, handler, `{"query":"query { pluginSurfaces { pluginID surfaceID } }"}`, authorizeManaged)
		if len(errs) != 0 {
			t.Fatalf("managed pluginSurfaces errs = %#v", errs)
		}
		mustUnmarshal(t, data["pluginSurfaces"], &listed)
		if len(listed) != 3 {
			t.Fatalf("managed surfaces = %+v", listed)
		}

		// Owner Manager sees all 4 surfaces (including AdminOnly) and stamps CallerContext accurately.
		openManagerAdminSession(t, st)
		data, errs = post(t, handler, `{"query":"query { pluginSurfaces { pluginID surfaceID } }"}`, authorizeManager)
		if len(errs) != 0 {
			t.Fatalf("owner pluginSurfaces errs = %#v", errs)
		}
		mustUnmarshal(t, data["pluginSurfaces"], &listed)
		if len(listed) != 4 {
			t.Fatalf("owner surfaces = %+v", listed)
		}

		_, errs = post(t, handler,
			`{"query":"query($pluginID:String!,$surfaceID:String!,$query:String){ pluginSurfaceQuery(pluginID:$pluginID,surfaceID:$surfaceID,query:$query){ title items { id title } } }","variables":{"pluginID":"community-host","surfaceID":"search","query":"horizon"}}`,
			authorizeManaged)
		if len(errs) != 0 {
			t.Fatalf("pluginSurfaceQuery errs = %#v", errs)
		}
		if svc.lastQueryPlug != "community-host" || svc.lastQuery.Caller.ProfileID != string(managedProfile.ID) || svc.lastQuery.Caller.IsOwner {
			t.Fatalf("caller stamping unexpected: plug=%q req=%+v", svc.lastQueryPlug, svc.lastQuery)
		}

		varsBytes, _ := json.Marshal(map[string]any{
			"pluginID":  "community-host",
			"surfaceID": "search",
			"actionID":  "submit",
			"payload":   map[string]any{"itemID": "1"},
			"note":      "Please keep 1080p",
		})
		_, errs = post(t, handler,
			`{"query":"mutation($pluginID:String!,$surfaceID:String!,$actionID:String!,$payload:JSON,$note:String){ invokePluginSurfaceAction(pluginID:$pluginID,surfaceID:$surfaceID,actionID:$actionID,payload:$payload,note:$note){ ok message refresh } }","variables":`+string(varsBytes)+`}`,
			authorizeManaged)
		if len(errs) != 0 {
			t.Fatalf("invokePluginSurfaceAction errs = %#v", errs)
		}
		if svc.lastAction.Caller.ProfileID != string(managedProfile.ID) || svc.lastAction.Note != "Please keep 1080p" {
			t.Fatalf("action forward unexpected: %+v", svc.lastAction)
		}
	}
}
