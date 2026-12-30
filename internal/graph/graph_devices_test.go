package graph

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// Device administration, graph tests. The seed enrolls two devices —
// device-tv (TV, viewer) and device-mac (Manager, manager). authorizeManager
// requests come from device-mac, so that is the "current" device in the list.

func TestDevicesQueryListsEnrolledDevicesWithCurrentFlag(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	openManagerAdminSession(t, st)

	data, errs := post(t, handler,
		`{"query":"query { devices { deviceID name role revoked current } }"}`,
		authorizeManager)
	if len(errs) != 0 {
		t.Fatalf("devices errors = %#v", errs)
	}
	var got []DeviceInfo
	if err := json.Unmarshal(data["devices"], &got); err != nil {
		t.Fatalf("decode devices: %v", err)
	}
	// The seed enrolls device-tv (viewer), device-mac (manager), and
	// device-revoked (viewer, already revoked).
	if len(got) != 3 {
		t.Fatalf("devices = %d, want 3 (seeded device-tv + device-mac + device-revoked)", len(got))
	}
	byID := map[string]DeviceInfo{}
	for _, d := range got {
		byID[d.DeviceID] = d
	}
	mac, ok := byID["device-mac"]
	if !ok {
		t.Fatal("device-mac missing from list")
	}
	if !mac.Current {
		t.Error("device-mac (the requesting device) must be marked current")
	}
	if mac.Role != "manager" {
		t.Errorf("device-mac role = %q, want manager", mac.Role)
	}
	tv, ok := byID["device-tv"]
	if !ok {
		t.Fatal("device-tv missing from list")
	}
	if tv.Current {
		t.Error("device-tv must NOT be marked current")
	}
	if tv.Role != "viewer" {
		t.Errorf("device-tv role = %q, want viewer", tv.Role)
	}
	revoked, ok := byID["device-revoked"]
	if !ok {
		t.Fatal("device-revoked missing from list")
	}
	if !revoked.Revoked {
		t.Error("device-revoked must be marked revoked")
	}
}

func TestDevicesQueryNeverSerializesSecretHash(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	openManagerAdminSession(t, st)

	data, errs := post(t, handler,
		`{"query":"query { devices { deviceID name role revoked current } }"}`,
		authorizeManager)
	if len(errs) != 0 {
		t.Fatalf("devices errors = %#v", errs)
	}
	// The device secret hash is a credential — it must never appear on the wire.
	if strings.Contains(strings.ToLower(string(data["devices"])), "secret") ||
		strings.Contains(string(data["devices"]), "Hash") {
		t.Errorf("devices payload leaked a secret/hash field: %s", data["devices"])
	}
}

func TestDevicesQueryRequiresAdminSession(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	// No openManagerAdminSession: a manager without an open Admin Session must be
	// refused, like every other Console operation.

	_, errs := post(t, handler,
		`{"query":"query { devices { deviceID } }"}`,
		authorizeManager)
	if len(errs) == 0 {
		t.Fatal("devices without an Admin Session must error")
	}
}

func TestRevokeAllDevicesRevokesOthersNotSelf(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	term := &fakeTerminator{live: map[store.SessionID]int{
		"session-default": 1, "session-lounge": 1, "session-manager": 1, "session-managed": 1, "session-revoked": 1,
	}}
	handler.SetTranscodeTerminator(term)
	openManagerAdminSession(t, st)

	for _, fixture := range []struct {
		device  store.Device
		session store.Session
	}{
		{
			device:  store.Device{ID: "device-lounge", Name: "Lounge", Role: store.DeviceRoleViewer, SecretHash: store.HashDeviceSecret("lounge-secret")},
			session: store.Session{ExpiresAt: store.SeedSessionExpiry, ID: "session-lounge", DeviceID: "device-lounge", ProfileID: "profile-default"},
		},
		{
			device:  store.Device{ID: "device-empty", Name: "Empty", Role: store.DeviceRoleViewer, SecretHash: store.HashDeviceSecret("empty-secret")},
			session: store.Session{ExpiresAt: store.SeedSessionExpiry, ID: "session-empty", DeviceID: "device-empty", ProfileID: "profile-default"},
		},
	} {
		if err := st.EnrollDevice(t.Context(), fixture.device, fixture.session); err != nil {
			t.Fatal(err)
		}
	}

	// Three eligible devices are interleaved with the current and already-revoked
	// devices. device-empty has no active playback; session-default has two
	// grant rows and must still be terminated once.
	recordActive(t, st, "session-default", "profile-default", "device-tv", "media-hls", "media-alpha", false)
	recordActive(t, st, "session-lounge", "profile-default", "device-lounge", "media-hls", "media-alpha", false)
	recordActive(t, st, "session-default", "profile-default", "device-tv", "media-direct", "media-archive", false)
	recordActive(t, st, "session-manager", "profile-default", "device-mac", "media-hls", "media-alpha", false)
	recordActive(t, st, "session-managed", "profile-managed", "device-tv", "media-hls", "media-alpha", false)
	recordActive(t, st, "session-revoked", "profile-default", "device-revoked", "media-hls", "media-alpha", false)

	data, errs := post(t, handler,
		`{"query":"mutation { revokeAllDevices { revokedCount transcodesAborted } }"}`,
		authorizeManager)
	if len(errs) != 0 {
		t.Fatalf("revokeAllDevices errors = %#v", errs)
	}
	var got RevokeAllDevicesResult
	if err := json.Unmarshal(data["revokeAllDevices"], &got); err != nil {
		t.Fatalf("decode revokeAllDevices: %v", err)
	}
	if got.RevokedCount != 3 {
		t.Errorf("revokedCount = %d, want 3", got.RevokedCount)
	}
	if got.TranscodesAborted != 4 {
		t.Errorf("transcodesAborted = %d, want 4", got.TranscodesAborted)
	}
	// The already-revoked device still gets playback cleanup.
	wantCalls := []store.SessionID{"session-lounge", "session-revoked", "session-default", "session-managed"}
	if !slices.Equal(term.aborted, wantCalls) {
		t.Fatalf("aborted sessions = %v, want %v", term.aborted, wantCalls)
	}

	// device-mac (self) must remain unrevoked; device-tv must be revoked.
	mac, err := st.Device(t.Context(), "device-mac")
	if err != nil {
		t.Fatalf("Device(device-mac): %v", err)
	}
	if mac.Revoked {
		t.Error("device-mac (the requesting device) must NOT be revoked by revoke-all")
	}
	tv, err := st.Device(t.Context(), "device-tv")
	if err != nil {
		t.Fatalf("Device(device-tv): %v", err)
	}
	if !tv.Revoked {
		t.Error("device-tv must be revoked by revoke-all")
	}
	revoked, err := st.Device(t.Context(), "device-revoked")
	if err != nil {
		t.Fatalf("Device(device-revoked): %v", err)
	}
	if !revoked.Revoked {
		t.Error("device-revoked must remain revoked")
	}

	var auditTargets []string
	for _, entry := range allActivity(t, st) {
		if entry.Action == store.ActivityDeviceRevoke {
			auditTargets = append(auditTargets, entry.TargetID)
		}
	}
	wantAuditTargets := []string{"device-tv", "device-lounge", "device-empty"}
	if len(auditTargets) != len(wantAuditTargets) {
		t.Fatalf("revoke audit targets = %v, want %v", auditTargets, wantAuditTargets)
	}
	for i := range wantAuditTargets {
		if auditTargets[i] != wantAuditTargets[i] {
			t.Fatalf("revoke audit targets = %v, want %v", auditTargets, wantAuditTargets)
		}
	}
}

func TestRevokeAllDevicesResolvesSessionsAfterEachRevoke(t *testing.T) {
	// Not parallel: it has a wall-clock limit that a loaded machine can miss.
	ctx := t.Context()
	st := storetest.Open(t)
	h := newTestHandlerWithStore(st)
	term := &fakeTerminator{live: make(map[store.SessionID]int)}
	h.SetTranscodeTerminator(term)
	enrollRevokeAllDevice(t, st, "device-first", "A", "session-first")
	admin, err := h.auth.Scope(ctx, "session-manager")
	if err != nil {
		t.Fatal(err)
	}

	atAudit := make(chan struct{})
	auditRelease := make(chan struct{})
	releaseAudit := sync.OnceFunc(func() { close(auditRelease) })
	h.mutationAuditAppend = func(ctx context.Context, entry store.ActivityEntry) error {
		if entry.Action == store.ActivityDeviceRevoke && entry.TargetID == "device-first" {
			close(atAudit)
			<-auditRelease
		}
		return st.AppendActivity(ctx, entry)
	}
	done := make(chan struct{})
	var result RevokeAllDevicesResult
	var revokeErr error
	go func() {
		defer close(done)
		result, revokeErr = h.revokeAllDevices(ctx, admin)
	}()
	defer func() {
		releaseAudit()
		<-done
	}()
	select {
	case <-atAudit:
	case <-done:
		t.Fatalf("revokeAllDevices returned before the first audit: %+v, %v", result, revokeErr)
	case <-time.After(5 * time.Second):
		t.Fatal("first revoke did not reach its audit")
	}
	first, err := st.Device(ctx, "device-first")
	if err != nil || !first.Revoked {
		t.Fatalf("first device was not durably revoked at its audit: %+v, %v", first.Revoked, err)
	}
	const renewedID store.SessionID = "session-renewed"
	renewed, err := st.RenewDeviceSession(ctx, "device-tv", renewedID, store.SeedSessionExpiry.Add(24*time.Hour))
	if err != nil || renewed.ID != renewedID {
		t.Fatalf("renewal while first audit was blocked = %q, %v", renewed.ID, err)
	}
	// Simulate playback under the new session with no live ledger entry. The
	// fake has no device fallback, so playback sees only explicitly supplied IDs.
	term.live[renewedID] = 1
	releaseAudit()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("revokeAllDevices did not finish after releasing the audit")
	}
	if want := (RevokeAllDevicesResult{RevokedCount: 2, TranscodesAborted: 1}); revokeErr != nil || result != want {
		t.Fatalf("revokeAllDevices = %+v, %v, want %+v", result, revokeErr, want)
	}
	if !slices.Equal(term.aborted, []store.SessionID{renewedID}) {
		t.Fatalf("aborted session IDs = %v, want [%s]", term.aborted, renewedID)
	}
}

func TestRevokeAllDevicesContinuesAfterRepeatedLookupFailure(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := storetest.Open(t)
	h := newTestHandlerWithStore(st)
	const first store.DeviceID = "device-first"
	const second store.DeviceID = "device-second"
	const secondSession store.SessionID = "session-second"
	enrollRevokeAllDevice(t, st, first, "A", "session-first")
	enrollRevokeAllDevice(t, st, second, "B", secondSession)
	if err := st.RevokeDevice(ctx, first); err != nil {
		t.Fatal(err)
	}
	device, err := st.Device(ctx, second)
	if err != nil || device.Revoked {
		t.Fatalf("second device fixture: revoked = %t, err = %v", device.Revoked, err)
	}
	ids, err := st.DeviceTranscodeSessionIDs(ctx, second)
	if err != nil || !slices.Contains(ids, secondSession) {
		t.Fatalf("second device session fixture = %v, %v", ids, err)
	}
	admin, err := h.auth.Scope(ctx, "session-manager")
	if err != nil {
		t.Fatal(err)
	}
	term := &fakeTerminator{live: map[store.SessionID]int{secondSession: 1}}
	h.SetTranscodeTerminator(term)

	firstErr := errors.New("first session lookup failed")
	laterErr := errors.New("later session lookup failed")
	var lookedUp []store.DeviceID
	h.deviceTranscodeSessionIDs = func(ctx context.Context, id store.DeviceID) ([]store.SessionID, error) {
		lookedUp = append(lookedUp, id)
		switch id {
		case first:
			return nil, firstErr
		case "device-revoked":
			return nil, laterErr
		}
		return st.DeviceTranscodeSessionIDs(ctx, id)
	}
	for range 2 {
		lookedUp = nil
		_, revokeErr := h.revokeAllDevices(ctx, admin)
		if !errors.Is(revokeErr, firstErr) {
			t.Fatalf("revokeAllDevices error = %v, want %v", revokeErr, firstErr)
		}
		if len(lookedUp) < 2 || lookedUp[0] != first || lookedUp[1] != second {
			t.Fatalf("lookups = %v, want failing device %s followed by %s", lookedUp, first, second)
		}
		device, err := st.Device(ctx, second)
		if err != nil || !device.Revoked {
			t.Fatalf("second device after lookup failure: revoked = %t, err = %v", device.Revoked, err)
		}
		if !errors.Is(revokeErr, laterErr) {
			t.Fatalf("revokeAllDevices error = %v, want joined error containing %v", revokeErr, laterErr)
		}
	}
	if !slices.Equal(term.aborted, []store.SessionID{secondSession}) {
		t.Fatalf("aborted sessions = %v, want [%s]", term.aborted, secondSession)
	}
}

func enrollRevokeAllDevice(t *testing.T, st *store.Store, id store.DeviceID, name string, sessionID store.SessionID) {
	t.Helper()
	d := store.Device{ID: id, Name: name, Role: store.DeviceRoleViewer, SecretHash: store.HashDeviceSecret(string(id))}
	s := store.Session{ExpiresAt: store.SeedSessionExpiry, ID: sessionID, DeviceID: id, ProfileID: "profile-default"}
	if err := st.EnrollDevice(t.Context(), d, s); err != nil {
		t.Fatal(err)
	}
}

func TestListDevicesStoreReturnsEnrolledDevices(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	devices, err := st.ListDevices(t.Context())
	if err != nil {
		t.Fatalf("ListDevices: %v", err)
	}
	ids := map[store.DeviceID]bool{}
	for _, d := range devices {
		ids[d.ID] = true
	}
	if !ids["device-tv"] || !ids["device-mac"] {
		t.Errorf("ListDevices missing seeded devices, got %v", ids)
	}
}

// TestDevicesQueryMarksSignedOutDevices covers CORE-1607: a device whose last
// session was terminated (sign-out) reads signedIn=false, so Console no longer
// calls it active, while it stays unrevoked.
func TestDevicesQueryMarksSignedOutDevices(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	openManagerAdminSession(t, st)
	for _, id := range []store.SessionID{"session-default", "session-revealed", "session-managed"} {
		if err := st.TerminateSession(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}

	data, errs := post(t, handler, `{"query":"query { devices { deviceID revoked signedIn } }"}`, authorizeManager)
	if len(errs) != 0 {
		t.Fatalf("devices errors = %#v", errs)
	}
	var got []DeviceInfo
	if err := json.Unmarshal(data["devices"], &got); err != nil {
		t.Fatalf("decode devices: %v", err)
	}
	byID := map[string]DeviceInfo{}
	for _, d := range got {
		byID[d.DeviceID] = d
	}
	if tv := byID["device-tv"]; tv.SignedIn || tv.Revoked {
		t.Errorf("device-tv = %+v, want signed out and not revoked", tv)
	}
	if mac := byID["device-mac"]; !mac.SignedIn {
		t.Errorf("device-mac = %+v, want signed in", mac)
	}
}
