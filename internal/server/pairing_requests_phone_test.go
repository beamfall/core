package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/beamfall/core/internal/pairing"
	"github.com/beamfall/core/internal/store"
)

// CORE-3710: a phone approves a TV sign-in code through the same pairing
// request endpoints the web Console uses. The phone authenticates with its
// device headers, so CSRF does not apply; the guard that matters is the
// Admin Session step-up, which must be open, unexpired and held by an adult
// owner profile.

const phoneAdminPassword = "correct horse battery"

// wantPhoneDecisionsRefused checks that list, approve and deny all refuse and
// that the TV's request is still pending afterwards.
func wantPhoneDecisionsRefused(t *testing.T, srv *Server, req pairing.DeviceRequestResponse, why string) {
	t.Helper()
	wantDevicePairingStatus(t, devicePairingCall(t, srv, http.MethodGet, "/api/pairing-requests", "", authorizeManager), http.StatusForbidden, why+": list")
	wantDevicePairingStatus(t, devicePairingCall(t, srv, http.MethodPost, "/api/pairing-requests/approve", codeBody(req.Code), authorizeManager), http.StatusForbidden, why+": approve")
	wantDevicePairingStatus(t, devicePairingCall(t, srv, http.MethodPost, "/api/pairing-requests/deny", codeBody(req.Code), authorizeManager), http.StatusForbidden, why+": deny")
	poll := devicePairingCall(t, srv, http.MethodPost, "/api/pairing-requests/poll", secretBody(req.RequestSecret), nil)
	wantDevicePairingStatus(t, poll, http.StatusOK, why+": poll")
	if got := decodeDevicePairing[pairing.DevicePollResponse](t, poll); got.Status != pairing.DeviceRequestPending || got.Enrollment != nil {
		t.Fatalf("%s: poll = %+v, want still pending", why, got)
	}
}

// verifyPhoneAdminSession opens the Admin Session the way the phone apps do:
// the verifyAdminSession mutation over device-header auth, with no CSRF header.
func verifyPhoneAdminSession(t *testing.T, srv *Server) {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"query":     `mutation V($password: String!){ verifyAdminSession(password:$password){ active } }`,
		"variables": map[string]string{"password": phoneAdminPassword},
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/graphql", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	authorizeManager(req)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("verifyAdminSession status = %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Data struct {
			VerifyAdminSession struct {
				Active bool `json:"active"`
			} `json:"verifyAdminSession"`
		} `json:"data"`
		Errors []json.RawMessage `json:"errors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode verifyAdminSession %s: %v", rec.Body.String(), err)
	}
	if len(out.Errors) != 0 || !out.Data.VerifyAdminSession.Active {
		t.Fatalf("verifyAdminSession = %s, want an open Admin Session", rec.Body.String())
	}
}

func TestDevicePairingPhoneApprovalNeedsAFreshAdminSession(t *testing.T) {
	// Not parallel: admin password checks share two process-wide slots.
	srv, st := newTestServerWithStore(t)
	ctx := context.Background()
	if err := st.SetAdminPassword(ctx, phoneAdminPassword, time.Unix(0, 0).UTC()); err != nil {
		t.Fatalf("SetAdminPassword: %v", err)
	}
	req := requestDevicePairingOverHTTP(t, srv, "Living Room TV")

	// The owner's phone has never opened an Admin Session.
	if err := st.SetSessionAdminUntil(ctx, "session-manager", time.Time{}); err != nil {
		t.Fatalf("clear admin window: %v", err)
	}
	wantPhoneDecisionsRefused(t, srv, req, "no admin session")

	// The window ended a second ago. (The test clock sits at the Unix epoch,
	// which the store reads back as "never opened", so expire it just before.)
	if err := st.SetSessionAdminUntil(ctx, "session-manager", time.Unix(0, 0).UTC().Add(-time.Second)); err != nil {
		t.Fatalf("expire admin window: %v", err)
	}
	wantPhoneDecisionsRefused(t, srv, req, "expired admin session")

	// After the step-up, the phone approves with header auth alone.
	verifyPhoneAdminSession(t, srv)
	approve := devicePairingCall(t, srv, http.MethodPost, "/api/pairing-requests/approve", codeBody(req.Code), authorizeManager)
	wantDevicePairingStatus(t, approve, http.StatusOK, "approve after step-up")
	poll := devicePairingCall(t, srv, http.MethodPost, "/api/pairing-requests/poll", secretBody(req.RequestSecret), nil)
	wantDevicePairingStatus(t, poll, http.StatusOK, "poll after approval")
	if got := decodeDevicePairing[pairing.DevicePollResponse](t, poll); got.Status != pairing.DeviceRequestApproved || got.Enrollment == nil {
		t.Fatalf("poll after approval = %+v, want the enrollment", got)
	}
}

func TestDevicePairingPhoneDenyAfterStepUp(t *testing.T) {
	// Not parallel: admin password checks share two process-wide slots.
	srv, st := newTestServerWithStore(t)
	ctx := context.Background()
	if err := st.SetAdminPassword(ctx, phoneAdminPassword, time.Unix(0, 0).UTC()); err != nil {
		t.Fatalf("SetAdminPassword: %v", err)
	}
	if err := st.SetSessionAdminUntil(ctx, "session-manager", time.Time{}); err != nil {
		t.Fatalf("clear admin window: %v", err)
	}
	req := requestDevicePairingOverHTTP(t, srv, "Bedroom TV")
	verifyPhoneAdminSession(t, srv)
	wantDevicePairingStatus(t, devicePairingCall(t, srv, http.MethodPost, "/api/pairing-requests/deny", codeBody(req.Code), authorizeManager), http.StatusOK, "deny after step-up")
	poll := devicePairingCall(t, srv, http.MethodPost, "/api/pairing-requests/poll", secretBody(req.RequestSecret), nil)
	wantDevicePairingStatus(t, poll, http.StatusOK, "poll after deny")
	if got := decodeDevicePairing[pairing.DevicePollResponse](t, poll); got.Status != pairing.DeviceRequestDenied || got.Enrollment != nil {
		t.Fatalf("poll after deny = %+v, want denied without an enrollment", got)
	}
}

// A managed profile on the owner's phone may not approve, even when the
// session still holds an unexpired admin window from the owner.
func TestDevicePairingPhoneManagedProfileCannotApprove(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	ctx := context.Background()
	child, err := st.CreateProfile(ctx, "Kid", store.ProfileManaged, store.LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	if err := st.SetSessionProfile(ctx, "session-manager", child.ID); err != nil {
		t.Fatalf("SetSessionProfile: %v", err)
	}
	if err := st.SetSessionAdminUntil(ctx, "session-manager", time.Unix(0, 0).UTC().Add(time.Hour)); err != nil {
		t.Fatalf("SetSessionAdminUntil: %v", err)
	}
	req := requestDevicePairingOverHTTP(t, srv, "Den TV")
	wantPhoneDecisionsRefused(t, srv, req, "managed profile")
}
