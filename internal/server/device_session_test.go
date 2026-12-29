package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/pairing"
	"github.com/beamfall/core/internal/store"
)

// Session issue route (CORE-3618, C2).

const phoneSecret = "phone-secret"

type recordingTranscodeTerminator struct{ ended []store.SessionID }

func (r *recordingTranscodeTerminator) TerminateSession(id store.SessionID) int {
	r.ended = append(r.ended, id)
	return 1
}

func enrollPhone(t *testing.T, st *store.Store, deviceID, sessionID string, profileID store.ProfileID) {
	t.Helper()
	if err := st.EnrollDevice(context.Background(),
		store.Device{ID: store.DeviceID(deviceID), Name: "Phone", Role: store.DeviceRoleViewer, SecretHash: store.HashDeviceSecret(phoneSecret)},
		store.Session{ID: store.SessionID(sessionID), DeviceID: store.DeviceID(deviceID), ProfileID: profileID, ExpiresAt: time.Unix(3600, 0).UTC()},
	); err != nil {
		t.Fatal(err)
	}
}

func postIssue(srv *Server, deviceID, secret, body string) *httptest.ResponseRecorder {
	req := newJSONRequest(http.MethodPost, "/api/device/session", strings.NewReader(body))
	if deviceID != "" {
		req.Header.Set(auth.DeviceHeader, deviceID)
	}
	if secret != "" {
		req.Header.Set(auth.DeviceSecretHeader, secret)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func decodeIssue(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("issue status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func assertIssueRefusal(t *testing.T, rec *httptest.ResponseRecorder, status int, reason pairing.IssueReason) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d: %s", rec.Code, status, rec.Body.String())
	}
	var body DeviceSessionRefusal
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Reason != string(reason) || body.Code == "" || body.Error == "" {
		t.Fatalf("refusal = %+v, want reason %s", body, reason)
	}
}

func TestDeviceSessionIssueAnswersOwnerAndProtocol(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	ends := &recordingTranscodeTerminator{}
	srv.SetSessionTranscodeTerminator(ends)
	enrollPhone(t, st, "device-phone", "session-old", "profile-default")
	ctx := context.Background()

	rec := postIssue(srv, "device-phone", phoneSecret, "")
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	answer := decodeIssue(t, rec)
	profile, err := st.Profile(ctx, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	if answer["ownerID"] != string(profile.OwnerID) || profile.OwnerID == "" {
		t.Fatalf("ownerID = %v, want %q", answer["ownerID"], profile.OwnerID)
	}
	if answer["protocol"] != float64(store.DeviceSessionProtocol) || store.DeviceSessionProtocol != 3 || answer["deviceID"] != "device-phone" || answer["deviceRole"] != string(store.DeviceRoleViewer) || answer["profileID"] != "profile-default" {
		t.Fatalf("answer = %v", answer)
	}
	for _, field := range []string{"sessionID", "sessionExpiresAt", "deviceID", "deviceRole", "profileID", "ownerID", "protocol"} {
		if _, ok := answer[field]; !ok {
			t.Fatalf("answer lacks %s: %v", field, answer)
		}
	}
	if len(answer) != 7 {
		t.Fatalf("answer has extra fields: %v", answer)
	}
	sessionID, _ := answer["sessionID"].(string)
	if sessionID == "" || sessionID == "session-old" {
		t.Fatalf("sessionID = %q, want a new ID", sessionID)
	}
	if _, err := st.Session(ctx, "session-old"); err == nil {
		t.Fatal("replaced session survived the issue")
	}
	issued, err := st.Session(ctx, store.SessionID(sessionID))
	if err != nil || !issued.ProfileFixed || issued.ProfileID != "profile-default" || issued.Revealed {
		t.Fatalf("issued session = %+v, %v", issued, err)
	}
	if len(ends.ended) != 1 || ends.ended[0] != "session-old" {
		t.Fatalf("transcodes ended for %v, want [session-old]", ends.ended)
	}

	// replaces names the current session: the issue goes through again.
	again := decodeIssue(t, postIssue(srv, "device-phone", phoneSecret, `{"replaces":"`+sessionID+`"}`))
	if again["sessionID"] == sessionID {
		t.Fatalf("issue handed back the earlier session %q", sessionID)
	}
}

func TestDeviceSessionIssueRefusals(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	ctx := context.Background()
	enrollPhone(t, st, "device-phone", "session-phone", "profile-default")
	enrollPhone(t, st, "device-gone", "session-gone", "profile-default")
	if err := st.RevokeDevice(ctx, "device-gone"); err != nil {
		t.Fatal(err)
	}
	enrollPhone(t, st, "device-ended", "session-ended", "profile-default")
	if err := st.TerminateSession(ctx, "session-ended"); err != nil {
		t.Fatal(err)
	}
	locked, err := st.CreateProfile(ctx, "Locked", store.ProfileAdult, store.LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetProfileEntryPIN(ctx, locked.ID, "4242"); err != nil {
		t.Fatal(err)
	}
	enter := func(profileID, pin string) string {
		return `{"replaces":"session-phone","enter":{"profileID":"` + profileID + `","pin":"` + pin + `"}}`
	}
	tests := []struct {
		name     string
		deviceID string
		secret   string
		body     string
		status   int
		reason   pairing.IssueReason
	}{
		{"wrong secret", "device-phone", "wrong", "", http.StatusUnauthorized, pairing.IssueReasonDeviceSecretInvalid},
		{"missing credential", "", "", "", http.StatusUnauthorized, pairing.IssueReasonDeviceSecretInvalid},
		{"revoked device", "device-gone", phoneSecret, "", http.StatusUnauthorized, pairing.IssueReasonDeviceRevoked},
		{"no session", "device-ended", phoneSecret, "", http.StatusUnauthorized, pairing.IssueReasonNoDeviceSession},
		{"stale replaces", "device-phone", phoneSecret, `{"replaces":"session-other"}`, http.StatusConflict, pairing.IssueReasonSessionReplaced},
		{"empty replaces", "device-phone", phoneSecret, `{"replaces":""}`, http.StatusBadRequest, pairing.IssueReasonInvalidRequest},
		{"blank replaces", "device-phone", phoneSecret, `{"replaces":"  "}`, http.StatusBadRequest, pairing.IssueReasonInvalidRequest},
		{"null replaces", "device-phone", phoneSecret, `{"replaces":null}`, http.StatusBadRequest, pairing.IssueReasonInvalidRequest},
		{"malformed body", "device-phone", phoneSecret, `{"replaces":`, http.StatusBadRequest, pairing.IssueReasonInvalidRequest},
		{"null body", "device-phone", phoneSecret, `null`, http.StatusBadRequest, pairing.IssueReasonInvalidRequest},
		{"array body", "device-phone", phoneSecret, `[]`, http.StatusBadRequest, pairing.IssueReasonInvalidRequest},
		{"null enter", "device-phone", phoneSecret, `{"enter":null}`, http.StatusBadRequest, pairing.IssueReasonInvalidRequest},
		{"null enter with replaces", "device-phone", phoneSecret, `{"replaces":"session-phone","enter":null}`, http.StatusBadRequest, pairing.IssueReasonInvalidRequest},
		{"oversized body", "device-phone", phoneSecret, `{"replaces":"` + strings.Repeat("x", maxControlBody) + `"}`, http.StatusBadRequest, pairing.IssueReasonInvalidRequest},
		{"enter without replaces", "device-phone", phoneSecret, `{"enter":{"profileID":"` + string(locked.ID) + `"}}`, http.StatusBadRequest, pairing.IssueReasonInvalidRequest},
		{"unknown profile", "device-phone", phoneSecret, enter("profile-missing", ""), http.StatusNotFound, pairing.IssueReasonProfileNotFound},
		{"PIN required", "device-phone", phoneSecret, enter(string(locked.ID), ""), http.StatusForbidden, pairing.IssueReasonProfilePINRequired},
		{"PIN incorrect", "device-phone", phoneSecret, enter(string(locked.ID), "0000"), http.StatusForbidden, pairing.IssueReasonProfilePINIncorrect},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assertIssueRefusal(t, postIssue(srv, tc.deviceID, tc.secret, tc.body), tc.status, tc.reason)
		})
	}
	if _, err := st.Session(ctx, "session-phone"); err != nil {
		t.Fatalf("a refused issue removed the session: %v", err)
	}
	answer := decodeIssue(t, postIssue(srv, "device-phone", phoneSecret, enter(string(locked.ID), "4242")))
	if answer["profileID"] != string(locked.ID) || answer["ownerID"] != string(locked.OwnerID) {
		t.Fatalf("enter answer = %v, want Profile %s owner %s", answer, locked.ID, locked.OwnerID)
	}
}

// A request refused for a stale replaces counts no PIN attempt; refused PIN
// checks count on the switchProfile lane and end in PROFILE_PIN_THROTTLED.
func TestDeviceSessionIssueReplacesMismatchCountsNoPINAttempt(t *testing.T) {
	// Not parallel: the lockout runs on the wall clock.
	srv, st := newTestServerWithStore(t)
	ctx := context.Background()
	enrollPhone(t, st, "device-phone", "session-phone", "profile-default")
	locked, err := st.CreateProfile(ctx, "Locked", store.ProfileAdult, store.LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetProfileEntryPIN(ctx, locked.ID, "4242"); err != nil {
		t.Fatal(err)
	}
	stale := `{"replaces":"session-stale","enter":{"profileID":"` + string(locked.ID) + `","pin":"0000"}}`
	for range store.ProfileEntryBackoff.FreeAttempts + 3 {
		assertIssueRefusal(t, postIssue(srv, "device-phone", phoneSecret, stale), http.StatusConflict, pairing.IssueReasonSessionReplaced)
	}
	wrong := `{"replaces":"session-phone","enter":{"profileID":"` + string(locked.ID) + `","pin":"0000"}}`
	for range store.ProfileEntryBackoff.FreeAttempts {
		assertIssueRefusal(t, postIssue(srv, "device-phone", phoneSecret, wrong), http.StatusForbidden, pairing.IssueReasonProfilePINIncorrect)
	}
	assertIssueRefusal(t, postIssue(srv, "device-phone", phoneSecret, wrong), http.StatusTooManyRequests, pairing.IssueReasonProfilePINThrottled)
	// The replaces comparison still runs first while the lane is locked.
	assertIssueRefusal(t, postIssue(srv, "device-phone", phoneSecret, stale), http.StatusConflict, pairing.IssueReasonSessionReplaced)
}

func TestDeviceSessionReasonsCoverEveryIssueReason(t *testing.T) {
	t.Parallel()
	table := DeviceSessionReasons()
	if len(table) != len(pairing.IssueReasons()) {
		t.Fatalf("reason table has %d rows, want %d", len(table), len(pairing.IssueReasons()))
	}
	for i, reason := range pairing.IssueReasons() {
		row := table[i]
		if row.Reason != reason || row.Status == 0 || row.Code == "" || row.Error == "" {
			t.Fatalf("row %d = %+v, want a complete row for %s", i, row, reason)
		}
	}
}

// Parallel secret guesses from one source cannot exceed the source lane's
// free attempts: each reserves its failure before the secret check.
func TestDeviceSessionIssueParallelSecretGuessesStayInBudget(t *testing.T) {
	// Not parallel: the lockout runs on the wall clock.
	const freeAttempts = 5 // pairing's enrollBackoff.FreeAttempts
	srv, st := newTestServerWithStore(t)
	enrollPhone(t, st, "device-phone", "session-phone", "profile-default")
	const guesses = freeAttempts + 4
	codes := make(chan *httptest.ResponseRecorder, guesses)
	var wg sync.WaitGroup
	for range guesses {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes <- postIssue(srv, "device-phone", "wrong", "")
		}()
	}
	wg.Wait()
	close(codes)
	refused, throttled := 0, 0
	for rec := range codes {
		var body DeviceSessionRefusal
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		switch pairing.IssueReason(body.Reason) {
		case pairing.IssueReasonDeviceSecretInvalid:
			refused++
		case pairing.IssueReasonThrottled:
			throttled++
		default:
			t.Fatalf("guess answered %d %s", rec.Code, rec.Body.String())
		}
	}
	if refused != freeAttempts || throttled != guesses-freeAttempts {
		t.Fatalf("refused %d, throttled %d; want %d and %d", refused, throttled, freeAttempts, guesses-freeAttempts)
	}
	// The right secret is throttled too while the source lane is locked.
	assertIssueRefusal(t, postIssue(srv, "device-phone", phoneSecret, ""), http.StatusTooManyRequests, pairing.IssueReasonThrottled)
}
