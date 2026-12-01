package graph

// Graph-layer auth tests for the ADR-0113 access flow.
//
// These tests cover the cross-profile rejection paths that were previously
// untested at the graph dispatch layer:
//   - requestAccess: only a managed Profile may raise a request — an adult is
//     rejected (adults use the Reveal path, not the access-request gate).
//   - resolveAccessRequest: only an adult Profile may resolve — a managed
//     Profile (even the original requester) is refused.
//   - accessGrantsForProfile: a managed Profile querying ANOTHER managed
//     Profile's grants is told "not found" — the surface is not a
//     cross-Profile existence oracle.
//   - revokeAccessGrant: only an adult Profile may revoke.
//
// Tests are non-vacuous: each assertion targets the exact error message
// produced by the corresponding profile-kind guard in graph_access.go, so
// the test would fail if the guard were removed or weakened.

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/beamfall/core/internal/push"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// accessPost submits a JSON body and returns the decoded graph response.
// Named distinctly to avoid collision with graphPost in graph_bulkedit_test.go.
func accessPost(t *testing.T, h *Handler, body string, auth func(*http.Request)) response {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/graphql", bytes.NewReader([]byte(body)))
	auth(req)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("HTTP status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	var resp response
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return resp
}

// firstAccessError returns the first graph error message, or "" if none.
func firstAccessError(resp response) string {
	if len(resp.Errors) == 0 {
		return ""
	}
	return resp.Errors[0].Message
}

// TestRequestAccessRejectsAdultProfile verifies that an adult Profile
// attempting requestAccess is rejected with the "only a managed profile"
// error. Adults have the Reveal path and never need an access request.
// Without this guard an adult could create spurious
// pending requests that appear in the adult inbox and pollute audit logs.
// The test fails if the managed-kind check in requestAccess is removed.
func TestRequestAccessRejectsAdultProfile(t *testing.T) {
	handler := newTestHandler(t)
	resp := accessPost(t, handler,
		`{"query":"mutation { requestAccess { id } }","variables":{"mediaID":"media-alpha"}}`,
		authorizeViewer, // session-default → profile-default (adult)
	)
	got := firstAccessError(resp)
	if got != "only a managed profile can request access to a locked item" {
		t.Fatalf("error = %q, want adult-rejection message", got)
	}
}

// TestResolveAccessRequestAdultSucceeds verifies the positive resolve path:
// an adult Profile can grant a pending access request.
// Without a working positive resolve path, the family-supervision flow
// cannot approve managed-Profile access even if the guard is correct.
func TestResolveAccessRequestAdultSucceeds(t *testing.T) {
	st := storetest.Open(t)
	// Create a pending request as the managed Profile.
	created, err := st.CreateAccessRequest(t.Context(), store.AccessRequestInput{
		ProfileID: "profile-managed",
		MediaID:   "media-alpha",
	})
	if err != nil {
		t.Fatalf("CreateAccessRequest: %v", err)
	}
	handler := newTestHandlerWithStore(st)
	body, _ := json.Marshal(map[string]any{
		"query":     `mutation { resolveAccessRequest { id status verdict } }`,
		"variables": map[string]any{"id": created.ID, "verdict": "granted"},
	})
	resp := accessPost(t, handler, string(body),
		authorizeViewer, // session-default → profile-default (adult) — valid resolver
	)
	if len(resp.Errors) != 0 {
		t.Fatalf("errors = %#v, want none for valid adult resolveAccessRequest", resp.Errors)
	}
}

// TestResolveAccessRequestRejectsManagedProfile verifies that a managed
// Profile attempting to resolve an access request (approve or deny) is
// refused with the "only an adult profile" error (ADR-0113 §2.2 —
// "first-responder-wins, any adult Profile is a valid responder; a managed
// Profile may not self-approve"). Without this check the family-supervision
// invariant breaks: a child could self-grant access.
func TestResolveAccessRequestRejectsManagedProfile(t *testing.T) {
	st := storetest.Open(t)
	// First create a pending access request from the managed Profile.
	created, err := st.CreateAccessRequest(t.Context(), store.AccessRequestInput{
		ProfileID: "profile-managed",
		MediaID:   "media-alpha",
	})
	if err != nil {
		t.Fatalf("CreateAccessRequest: %v", err)
	}
	handler := newTestHandlerWithStore(st)
	body, _ := json.Marshal(map[string]any{
		"query":     `mutation { resolveAccessRequest { id status verdict } }`,
		"variables": map[string]any{"id": created.ID, "verdict": "granted"},
	})
	resp := accessPost(t, handler, string(body),
		authorizeManaged, // session-managed → profile-managed (managed)
	)
	got := firstAccessError(resp)
	if got != "only an adult profile can resolve an access request" {
		t.Fatalf("error = %q, want adult-only-resolve message", got)
	}
}

// TestAccessGrantsForProfileRejectsCrossProfileManagedCaller verifies that a
// managed Profile cannot enumerate another managed Profile's access grants
// (ADR-0113 §2.3 cross-profile oracle prevention). The response is
// "access grants not found" — the surface deliberately makes cross-Profile
// reads look like a missing resource, not an authorization error, to avoid
// confirming whether another Profile has grants at all.
// The test fails if the caller-identity check in accessGrantsForProfile is removed.
func TestAccessGrantsForProfileRejectsCrossProfileManagedCaller(t *testing.T) {
	st := storetest.Open(t)

	// Create a second managed profile that the first managed caller will attempt to probe.
	secondManaged, err := st.CreateProfile(t.Context(), "Other Managed", store.ProfileManaged, store.LibraryFilter{AllLibraries: false})
	if err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}

	handler := newTestHandlerWithStore(st)
	body, _ := json.Marshal(map[string]any{
		"query":     `query { accessGrantsForProfile { profileID mediaID } }`,
		"variables": map[string]any{"profileID": string(secondManaged.ID)},
	})
	resp := accessPost(t, handler, string(body),
		authorizeManaged, // profile-managed trying to read secondManaged's grants
	)
	got := firstAccessError(resp)
	if got != "access grants not found" {
		t.Fatalf("error = %q, want cross-profile-oracle-prevention message", got)
	}
}

// TestAccessGrantsForProfileAllowsManagedCallerOwnProfile verifies the
// positive path: a managed Profile CAN read its own access grants (the
// "which items do I have access to?" surface). Without this a managed user
// can never see their own parental grants.
func TestAccessGrantsForProfileAllowsManagedCallerOwnProfile(t *testing.T) {
	handler := newTestHandler(t)
	body, _ := json.Marshal(map[string]any{
		"query":     `query { accessGrantsForProfile { profileID mediaID } }`,
		"variables": map[string]any{"profileID": "profile-managed"},
	})
	resp := accessPost(t, handler, string(body),
		authorizeManaged, // profile-managed reading its own grants → allowed
	)
	if len(resp.Errors) != 0 {
		t.Fatalf("errors = %#v, want no errors for own-profile grant read", resp.Errors)
	}
}

// TestRevokeAccessGrantRejectsManagedProfile verifies that a managed Profile
// cannot revoke an access grant. Only adults may revoke.
// Removing the adult-kind guard in revokeAccessGrant would let a managed
// Profile revoke its own grants, bypassing family-supervision control.
func TestRevokeAccessGrantRejectsManagedProfile(t *testing.T) {
	handler := newTestHandler(t)
	body, _ := json.Marshal(map[string]any{
		"query":     `mutation { revokeAccessGrant { profileID mediaID } }`,
		"variables": map[string]any{"profileID": "profile-managed", "mediaID": "media-alpha"},
	})
	resp := accessPost(t, handler, string(body),
		authorizeManaged, // session-managed → profile-managed (managed)
	)
	got := firstAccessError(resp)
	if got != "only an adult profile can revoke an access grant" {
		t.Fatalf("error = %q, want adult-only-revoke message", got)
	}
}

// TestRequestAccessManagedProfileSucceeds verifies the happy path: a managed
// Profile can raise an access request for a media item. This is the
// "Ask a parent" entry-point. Without a working positive path,
// the managed Profile has no route to access locked content.
func TestRequestAccessManagedProfileSucceeds(t *testing.T) {
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	fixture := setupAccessRequestCeiling(t, st, handler)

	body, _ := json.Marshal(map[string]any{
		"query":     `mutation { requestAccess { id profileID mediaID status } }`,
		"variables": map[string]any{"mediaID": string(fixture.locked)},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/graphql", bytes.NewReader(body))
	authorizeManaged(req)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("HTTP status = %d, want %d", rec.Code, http.StatusOK)
	}
	var out struct {
		Data   map[string]AccessRequestInfo `json:"data"`
		Errors []graphError                 `json:"errors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode data: %v", err)
	}
	if len(out.Errors) != 0 {
		t.Fatalf("errors = %#v, want none for valid managed requestAccess", out.Errors)
	}
	info := out.Data["requestAccess"]
	if info.ProfileID != "profile-managed" {
		t.Fatalf("ProfileID = %q, want profile-managed", info.ProfileID)
	}
	if info.Status != "pending" {
		t.Fatalf("Status = %q, want pending", info.Status)
	}
}

func TestAccessRequestStorePusherMinimalPayload(t *testing.T) {
	st := storetest.Open(t)
	ctx := context.Background()
	if err := st.UpsertDevicePushToken(ctx, store.DevicePushToken{
		DeviceID: "device-mac", ProfileID: "profile-default", Platform: "fcm", Token: "adult-token",
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertDevicePushToken(ctx, store.DevicePushToken{
		DeviceID: "device-tv", ProfileID: "profile-managed", Platform: "apns", Token: "managed-token",
	}); err != nil {
		t.Fatal(err)
	}

	apns := &recordingExtBackend{}
	fcm := &recordingExtBackend{}
	dispatcher := push.NewDispatcher(map[push.PushPlatform]push.Backend{
		push.PlatformAPNs: apns,
		push.PlatformFCM:  fcm,
	})
	handler := newTestHandlerWithStore(st)
	handler.accessRequestPusher = NewAccessRequestStorePusher(st, dispatcher)
	request := store.AccessRequest{ID: "private-access-request-id", ProfileID: "profile-managed"}
	if err := handler.notifyAdultsOfAccessRequest(ctx, request); err != nil {
		t.Fatal(err)
	}
	assertRequestPush(t, st, fcm.payloads, "access_request", request.ID, request.ID)
	if len(apns.payloads) != 0 {
		t.Fatalf("managed device was pushed %d times; target map must stay per-recipient", len(apns.payloads))
	}
}

// accessRequestCeiling is a managed Profile on a "low" ceiling over one
// certified Library: locked is visible but blocked, hidden sits in a hide-mode
// Library, and playable is within the ceiling.
type accessRequestCeiling struct {
	locked, hidden, playable store.MediaID
}

func setupAccessRequestCeiling(t *testing.T, st *store.Store, h *Handler) accessRequestCeiling {
	t.Helper()
	ctx := context.Background()
	lockLib, err := st.CreateLibraryWithRoots(ctx, "Locked Library", false, "demo", "profile-default", []string{t.TempDir()}, "")
	if err != nil {
		t.Fatal(err)
	}
	hideLib, err := st.CreateLibraryWithRoots(ctx, "Hidden Library", false, "hush", "profile-default", []string{t.TempDir()}, "")
	if err != nil {
		t.Fatal(err)
	}
	media := func(lib store.LibraryID, title, cert string) store.MediaID {
		id, err := st.CreateManualMedia(ctx, store.ManualMedia{LibraryID: lib, Title: title})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SetMediaFields(ctx, id, []store.MediaField{{Name: "certification", Type: store.EntityFieldText, Text: cert}}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	out := accessRequestCeiling{
		locked:   media(lockLib.ID, "Locked Film", "high"),
		hidden:   media(hideLib.ID, "Hidden Film", "high"),
		playable: media(lockLib.ID, "Playable Film", "low"),
	}
	h.auth.SetCertificationScales(map[string][]string{"demo": {"low", "high"}, "hush": {"low", "high"}})
	if _, err := st.SetProfileLibraries(ctx, "profile-managed", []store.LibraryID{"library-local", lockLib.ID, hideLib.ID}); err != nil {
		t.Fatal(err)
	}
	for _, ceiling := range []store.ProfileCertificationCeiling{
		{PluginID: "demo", Ceiling: "low", FilterVisibility: "locked"},
		{PluginID: "hush", Ceiling: "low", FilterVisibility: "hide"},
	} {
		if _, err := st.SetProfileCertificationCeiling(ctx, "profile-managed", ceiling); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// TestRequestAccessIsNotAnExistenceOracle is CORE-3797: an unknown id, a
// hide-mode id, an id in a Library the Profile is not granted (here the
// restricted archive) and an already-playable id all answer the same error
// and write no request.
func TestRequestAccessIsNotAnExistenceOracle(t *testing.T) {
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	fixture := setupAccessRequestCeiling(t, st, handler)

	for name, id := range map[string]string{
		"unknown":   "media-does-not-exist",
		"hide-mode": string(fixture.hidden),
		"ungranted": "media-archive",
		"playable":  string(fixture.playable),
		"unrated":   "media-alpha",
	} {
		t.Run(name, func(t *testing.T) {
			body, _ := json.Marshal(map[string]any{
				"query":     `mutation { requestAccess { id } }`,
				"variables": map[string]any{"mediaID": id},
			})
			got := firstAccessError(accessPost(t, handler, string(body), authorizeManaged))
			if got != string(errMediaNotRequestable) {
				t.Fatalf("error = %q, want %q", got, errMediaNotRequestable)
			}
		})
	}
	pending, err := st.PendingAccessRequestsForProfile(context.Background(), "profile-managed", false, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("pending requests = %#v, want none written", pending)
	}
}
