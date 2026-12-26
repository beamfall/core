package graph

import (
	"net/http"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/manifest"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/pluginsurface"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestPluginSurfacesAdminOnlyRequiresAdminSessionOnManager(t *testing.T) {
	st := storetest.Open(t)
	if err := st.SetProfileOwner(t.Context(), "profile-default"); err != nil {
		t.Fatal(err)
	}
	if err := st.EnrollDevice(t.Context(),
		store.Device{ID: "device-owner-viewer", Name: "Owner Viewer", Role: store.DeviceRoleViewer, SecretHash: store.HashDeviceSecret("owner-viewer-secret")},
		store.Session{ExpiresAt: store.SeedSessionExpiry, ID: "session-owner-viewer", DeviceID: "device-owner-viewer", ProfileID: "profile-default"},
	); err != nil {
		t.Fatal(err)
	}
	reg, err := plugin.NewInventoryRegistry(
		[]plugin.Bundle{makeTestSurfaceBundle("requests", "")},
		nil,
		map[plugin.ID]plugin.PluginStanding{
			"requests": {Provenance: plugin.ProvenanceFirstParty, TrustState: plugin.PluginTrusted},
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	svc := &fakePluginSurfaceService{
		surfaces: []pluginsurface.SurfaceDescriptor{
			{PluginID: "requests", SurfaceID: "queue", Placement: "workflow", Title: "Requests", Healthy: true},
			{PluginID: "requests", SurfaceID: "admin-ops", Placement: "workflow", Title: "Admin Workflow", AdminOnly: true, Healthy: true},
		},
	}
	h := NewHandler(manifest.NewService(st, func() time.Time { return time.Unix(0, 0).UTC() }, reg), auth.NewService(st), st, reg)
	h.SetPluginSurfaceService(svc)

	authorizeOwnerViewer := func(r *http.Request) {
		r.Header.Set("X-Beamfall-Session", "session-owner-viewer")
		r.Header.Set("X-Beamfall-Device", "device-owner-viewer")
		r.Header.Set("X-Beamfall-Device-Secret", "owner-viewer-secret")
	}

	// Owner profile on a Viewer device must not see, query, or invoke AdminOnly surfaces,
	// and Caller.IsOwner/IsAdmin must be false when allowAdmin is false.
	data, errs := post(t, h, `{"query":"query { pluginSurfaces { surfaceID } }"}`, authorizeOwnerViewer)
	if len(errs) != 0 {
		t.Fatalf("owner viewer pluginSurfaces errs = %#v", errs)
	}
	var listed []pluginsurface.SurfaceDescriptor
	mustUnmarshal(t, data["pluginSurfaces"], &listed)
	if len(listed) != 1 || listed[0].SurfaceID != "queue" {
		t.Fatalf("owner viewer surfaces = %+v, want only non-admin queue", listed)
	}
	if _, errs := post(t, h, `{"query":"query { pluginSurfaceQuery(pluginID:\"requests\",surfaceID:\"queue\"){ title } }"}`, authorizeOwnerViewer); len(errs) != 0 {
		t.Fatalf("owner viewer non-admin pluginSurfaceQuery errs = %#v", errs)
	}
	if svc.lastQuery.Caller.IsOwner || svc.lastQuery.Caller.IsAdmin {
		t.Fatalf("owner viewer query Caller = %+v, want IsOwner=false IsAdmin=false", svc.lastQuery.Caller)
	}
	if _, errs := post(t, h, `{"query":"mutation { invokePluginSurfaceAction(pluginID:\"requests\",surfaceID:\"queue\",actionID:\"run\"){ ok } }"}`, authorizeOwnerViewer); len(errs) != 0 {
		t.Fatalf("owner viewer non-admin invokePluginSurfaceAction errs = %#v", errs)
	}
	if svc.lastAction.Caller.IsOwner || svc.lastAction.Caller.IsAdmin {
		t.Fatalf("owner viewer action Caller = %+v, want IsOwner=false IsAdmin=false", svc.lastAction.Caller)
	}
	if _, errs := post(t, h, `{"query":"query { pluginSurfaceQuery(pluginID:\"requests\",surfaceID:\"admin-ops\"){ title } }"}`, authorizeOwnerViewer); len(errs) == 0 {
		t.Fatal("owner viewer should be denied AdminOnly pluginSurfaceQuery")
	}
	if _, errs := post(t, h, `{"query":"mutation { invokePluginSurfaceAction(pluginID:\"requests\",surfaceID:\"admin-ops\",actionID:\"run\"){ ok } }"}`, authorizeOwnerViewer); len(errs) == 0 {
		t.Fatal("owner viewer should be denied AdminOnly invokePluginSurfaceAction")
	}

	// Non-elevated Manager on owner profile must also be denied AdminOnly surfaces
	// and must not stamp Caller.IsOwner/IsAdmin.
	data, errs = post(t, h, `{"query":"query { pluginSurfaces { surfaceID } }"}`, authorizeManager)
	if len(errs) != 0 {
		t.Fatalf("non-elevated manager pluginSurfaces errs = %#v", errs)
	}
	mustUnmarshal(t, data["pluginSurfaces"], &listed)
	if len(listed) != 1 || listed[0].SurfaceID != "queue" {
		t.Fatalf("non-elevated manager surfaces = %+v, want only non-admin queue", listed)
	}
	if _, errs := post(t, h, `{"query":"query { pluginSurfaceQuery(pluginID:\"requests\",surfaceID:\"queue\"){ title } }"}`, authorizeManager); len(errs) != 0 {
		t.Fatalf("non-elevated manager non-admin pluginSurfaceQuery errs = %#v", errs)
	}
	if svc.lastQuery.Caller.IsOwner || svc.lastQuery.Caller.IsAdmin {
		t.Fatalf("non-elevated manager query Caller = %+v, want IsOwner=false IsAdmin=false", svc.lastQuery.Caller)
	}
	if _, errs := post(t, h, `{"query":"mutation { invokePluginSurfaceAction(pluginID:\"requests\",surfaceID:\"queue\",actionID:\"run\"){ ok } }"}`, authorizeManager); len(errs) != 0 {
		t.Fatalf("non-elevated manager non-admin invokePluginSurfaceAction errs = %#v", errs)
	}
	if svc.lastAction.Caller.IsOwner || svc.lastAction.Caller.IsAdmin {
		t.Fatalf("non-elevated manager action Caller = %+v, want IsOwner=false IsAdmin=false", svc.lastAction.Caller)
	}

	// Elevated Admin Session on Manager device succeeds and stamps Caller.IsOwner/IsAdmin.
	openManagerAdminSession(t, st)
	data, errs = post(t, h, `{"query":"query { pluginSurfaces { surfaceID } }"}`, authorizeManager)
	if len(errs) != 0 {
		t.Fatalf("elevated manager pluginSurfaces errs = %#v", errs)
	}
	mustUnmarshal(t, data["pluginSurfaces"], &listed)
	if len(listed) != 2 {
		t.Fatalf("elevated manager surfaces = %+v, want 2 surfaces", listed)
	}
	if _, errs := post(t, h, `{"query":"query { pluginSurfaceQuery(pluginID:\"requests\",surfaceID:\"admin-ops\"){ title } }"}`, authorizeManager); len(errs) != 0 {
		t.Fatalf("elevated manager pluginSurfaceQuery errs = %#v", errs)
	}
	if !svc.lastQuery.Caller.IsOwner || !svc.lastQuery.Caller.IsAdmin {
		t.Fatalf("elevated manager query Caller = %+v, want IsOwner=true IsAdmin=true", svc.lastQuery.Caller)
	}
	if _, errs := post(t, h, `{"query":"mutation { invokePluginSurfaceAction(pluginID:\"requests\",surfaceID:\"admin-ops\",actionID:\"run\"){ ok } }"}`, authorizeManager); len(errs) != 0 {
		t.Fatalf("elevated manager invokePluginSurfaceAction errs = %#v", errs)
	}
	if !svc.lastAction.Caller.IsOwner || !svc.lastAction.Caller.IsAdmin {
		t.Fatalf("elevated manager action Caller = %+v, want IsOwner=true IsAdmin=true", svc.lastAction.Caller)
	}
}

func TestManagedProfileBlockedFromDestructiveMutationsAndCrossProfileActivityLog(t *testing.T) {
	st := storetest.Open(t)
	if err := st.SetProfileOwner(t.Context(), "profile-default"); err != nil {
		t.Fatal(err)
	}
	h := newTestHandlerWithStore(st)
	now := time.Now().UTC()
	if err := st.AppendActivity(t.Context(), store.ActivityEntry{
		OccurredAt: now,
		Action:     "test.owner.event",
		ProfileID:  "profile-default",
		DeviceID:   "device-mac",
		SessionID:  "session-manager",
		TokenID:    "tok-secret",
		APIKeyID:   "key-secret",
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSessionProfile(t.Context(), "session-manager", "profile-managed"); err != nil {
		t.Fatal(err)
	}

	// Destructive and server-mutating roleManager mutations require adult profile.
	adultGatedFields := []string{
		"trashmedia", "restoremedia", "createmanagedfolder", "restoremanagedpath", "undobatch",
		"setnavoverride", "resetnavoverride", "restorenavoverride",
		"refreshallsubscriptions", "setsubscriptionretention", "setsubscriptiondownloadpolicy",
		"associatesubscriptionentry", "seedsubscriptionfolder", "acceptsubscriptionseedfolder", "skipsubscriptionseedfolder",
		"createtag", "updatetag", "restoretag", "assigntag", "unassigntag", "bulkassigntags",
		"createsmartcollection", "updatesmartcollection", "restoresmartcollection",
		"createmarker", "updatemarker", "deletemarker", "restoremarker",
		"setretentioncandidatehold", "addmediaexternalid",
		"createmediafromunmatched", "dismissunmatched", "suppressunmatched", "resetunmatchedsuppression",
		"clearmediaordinal", "setmediaordinal",
		"linkmediarelation", "setmediarelation", "removemediarelation", "reorderparts", "upsertentityrelation",
		"fileplanapply", "parsefilenamesapply", "setfilemanagementpolicy", "setlibraryfilemanagementpolicy",
	}
	for _, field := range adultGatedFields {
		handler, ok := fieldHandlerRegistry[field]
		if !ok {
			t.Fatalf("missing fieldHandlerRegistry entry for %q", field)
		}
		if handler.roleGate&roleAdultProfile == 0 {
			t.Fatalf("fieldHandlerRegistry[%q].roleGate = %v, want roleAdultProfile set", field, handler.roleGate)
		}
	}
	for _, body := range []string{
		`{"query":"mutation { deleteManagedPath(path:\"/tmp/x\",libraryID:\"library-local\"){ trashID } }"}`,
		`{"query":"mutation { setFeedSettings(viewerFollowAllowed:true){ viewerFollowAllowed } }"}`,
		`{"query":"mutation { trashMedia(mediaID:\"media-alpha\"){ id } }"}`,
		`{"query":"mutation { restoreMedia(mediaID:\"media-alpha\"){ id } }"}`,
		`{"query":"mutation { setNavOverride(themeAccentColor:\"#FF0000\"){ themeAccentColor } }"}`,
		`{"query":"mutation { createTag(name:\"kids-test\"){ id } }"}`,
		`{"query":"mutation { createSmartCollection { id } }","variables":{"libraryID":"library-local","name":"kids-sc","sourceExpr":"{}"}}`,
		`{"query":"mutation { createMarker(mediaID:\"media-alpha\",segmentKind:\"intro\"){ id } }"}`,
		`{"query":"mutation { refreshAllSubscriptions { refreshed } }"}`,
		`{"query":"mutation { dismissUnmatched(mediaID:\"u1\") }"}`,
		`{"query":"mutation { undoBatch(batchID:\"b1\"){ batchID } }"}`,
	} {
		if _, errs := post(t, h, body, authorizeManager); len(errs) == 0 || errs[0].Message != "adult profile required" {
			t.Fatalf("managed mutation %s errs = %#v, want adult profile required", body, errs)
		}
	}

	// Managed profile cannot read owner profile's activityLog.
	data, errs := post(t, h, `{"query":"query { activityLog { id profileID action tokenID apiKeyID } }"}`, authorizeManager)
	if len(errs) != 0 {
		t.Fatalf("managed activityLog errs = %#v", errs)
	}
	var entries []ActivityEntryInfo
	mustUnmarshal(t, data["activityLog"], &entries)
	for _, e := range entries {
		if e.ProfileID == "profile-default" || e.TokenID != "" || e.APIKeyID != "" {
			t.Fatalf("managed profile saw cross-profile or token/key entry: %+v", e)
		}
	}
}
