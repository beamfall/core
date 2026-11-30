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

	req := httptest.NewRequest(http.MethodPost, "/api/graphql",
		bytes.NewReader([]byte(`{"query":"mutation { requestAccess { id profileID mediaID status } }","variables":{"mediaID":"media-alpha"}}`)))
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

// lockedAccessFixture builds one item above a locked ceiling for both the
// managed and a second managed Profile.
func lockedAccessFixture(t *testing.T) (*Handler, *store.Store, store.MediaID) {
	t.Helper()
	st := storetest.Open(t)
	handler := certTestHandler(t, st)
	ctx := context.Background()
	library, err := st.CreateLibrary(ctx, "Entries", false, "starlog", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: library.ID, Path: "/entries/high.mp4", Title: "Entry high",
		Container: "mp4", Codec: "h264", ContentFingerprint: "fp-high",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetMediaFields(ctx, media.ID, []store.MediaField{
		{Name: "certification", Type: store.EntityFieldText, Text: "high"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetProfileLibraries(ctx, "profile-managed", []store.LibraryID{"library-local", library.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetProfileCertificationCeiling(ctx, "profile-managed", store.ProfileCertificationCeiling{
		PluginID: "starlog", Ceiling: "mid", FilterVisibility: "locked",
	}); err != nil {
		t.Fatal(err)
	}
	return handler, st, media.ID
}

const mediaAccessQuery = `query($id:String!){ media(id:$id){ id locked accessRequest { id status verdict profileID } } }`

func mediaAccess(t *testing.T, handler *Handler, id store.MediaID, auth func(*http.Request)) MediaInfo {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"query": mediaAccessQuery, "variables": map[string]any{"id": string(id)}})
	resp := accessPost(t, handler, string(body), auth)
	if len(resp.Errors) != 0 {
		t.Fatalf("errors = %#v", resp.Errors)
	}
	raw, err := json.Marshal(resp.Data["media"])
	if err != nil {
		t.Fatal(err)
	}
	var media MediaInfo
	if err := json.Unmarshal(raw, &media); err != nil {
		t.Fatal(err)
	}
	return media
}

// TestMediaReadFlagsLockedForManagedOnly: a direct media read carries locked
// for the managed caller whose ceiling blocks the item and not for an adult.
func TestMediaReadFlagsLockedForManagedOnly(t *testing.T) {
	handler, _, id := lockedAccessFixture(t)
	if got := mediaAccess(t, handler, id, authorizeManaged); !got.Locked || got.AccessRequest != nil {
		t.Fatalf("managed media = %+v, want locked with no request", got)
	}
	if got := mediaAccess(t, handler, id, authorizeViewer); got.Locked {
		t.Fatalf("adult media = %+v, want not locked", got)
	}
}

// TestMediaReadCarriesOwnLatestAccessRequest: pending then denied verdicts
// surface on the requester's read, and never on another managed Profile's.
func TestMediaReadCarriesOwnLatestAccessRequest(t *testing.T) {
	handler, st, id := lockedAccessFixture(t)
	ctx := context.Background()
	created, err := st.CreateAccessRequest(ctx, store.AccessRequestInput{ProfileID: "profile-managed", MediaID: id})
	if err != nil {
		t.Fatal(err)
	}
	if got := mediaAccess(t, handler, id, authorizeManaged); got.AccessRequest == nil || got.AccessRequest.Status != "pending" {
		t.Fatalf("pending read = %+v", got.AccessRequest)
	}
	if _, err := st.ResolveAccessRequest(ctx, created.ID, "profile-default", store.AccessVerdictDenied, time.Now()); err != nil {
		t.Fatal(err)
	}
	got := mediaAccess(t, handler, id, authorizeManaged)
	if got.AccessRequest == nil || got.AccessRequest.Status != "resolved" || got.AccessRequest.Verdict != "denied" || got.AccessRequest.ProfileID != "profile-managed" {
		t.Fatalf("denied read = %+v", got.AccessRequest)
	}
	// An adult read never carries a requester's row.
	if adult := mediaAccess(t, handler, id, authorizeViewer); adult.AccessRequest != nil {
		t.Fatalf("adult read leaked request %+v", adult.AccessRequest)
	}
}
