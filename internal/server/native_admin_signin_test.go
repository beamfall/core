package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/capabilities"
	"github.com/beamfall/core/internal/pairing"
	"github.com/beamfall/core/internal/store"
)

// postNativeAdminSignIn posts to the device-facing admin-password sign-in
// (CORE-2540) the way a native client does: no CSRF header, no cookies.
func postNativeAdminSignIn(srv *Server, remoteAddr, host, body string) *httptest.ResponseRecorder {
	req := newJSONRequest(http.MethodPost, "/api/admin-signin", strings.NewReader(body))
	req.RemoteAddr = remoteAddr
	req.Host = host
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func activityCount(t *testing.T, st *store.Store, action string) int {
	t.Helper()
	entries, err := st.ActivityEntries(context.Background(), store.ActivityQuery{Limit: 100})
	if err != nil {
		t.Fatalf("ActivityEntries: %v", err)
	}
	n := 0
	for _, entry := range entries {
		if entry.Action == action {
			n++
		}
	}
	return n
}

func TestNativeAdminSignInEnrollsManagerDevice(t *testing.T) {
	// Not parallel: admin password checks share two process-wide slots.
	srv, st := newAdminSignInServer(t, "correct horse")
	rec := postNativeAdminSignIn(srv, "192.168.4.20:51000", lanHost, `{"password":"correct horse","deviceName":"Living Room TV","distributionClass":"appStore"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("native admin sign-in status = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	if cookies := rec.Result().Cookies(); len(cookies) != 0 {
		t.Fatalf("native admin sign-in set cookies: %v", cookies)
	}
	var resp pairing.EnrollResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode sign-in body: %v (%s)", err, rec.Body.String())
	}
	if resp.DeviceID == "" || resp.DeviceSecret == "" || resp.SessionID == "" || resp.SessionExpiresAt == "" {
		t.Fatalf("sign-in body lacks enrollment credentials: %s", rec.Body.String())
	}
	if resp.ProfileID != "profile-default" || resp.DeviceRole != string(store.DeviceRoleManager) {
		t.Fatalf("sign-in body = %+v, want the owner Profile and a manager device", resp)
	}
	ctx := context.Background()
	device, err := st.VerifyDeviceSecret(ctx, store.DeviceID(resp.DeviceID), resp.DeviceSecret)
	if err != nil || device.Role != store.DeviceRoleManager || device.Name != "Living Room TV" || device.DistributionClass != store.DeviceDistributionAppStore {
		t.Fatalf("signed-in device = %+v, %v", device, err)
	}
	session, err := st.Session(ctx, store.SessionID(resp.SessionID))
	if err != nil || session.DeviceID != device.ID || session.ProfileID != "profile-default" {
		t.Fatalf("signed-in session = %+v, %v", session, err)
	}
	if got := activityCount(t, st, store.ActivityAdminLogin); got != 1 {
		t.Fatalf("admin.login activity entries = %d, want 1", got)
	}
}

func TestNativeAdminSignInRefusals(t *testing.T) {
	// Not parallel: admin password checks share two process-wide slots.
	tests := []struct {
		name     string
		password string // stored admin password; empty means none set
		strict   bool
		addr     string
		host     string
		body     string
		want     int
		wantBody string
	}{
		{name: "wrong password", password: "correct horse", addr: "192.168.4.20:51000", host: lanHost, body: `{"password":"battery staple","deviceName":"TV"}`, want: http.StatusUnauthorized, wantBody: "sign-in failed"},
		{name: "no password set", addr: "192.168.4.20:51000", host: lanHost, body: `{"password":"anything","deviceName":"TV"}`, want: http.StatusUnauthorized, wantBody: "sign-in failed"},
		{name: "strict mode refuses the right password", password: "correct horse", strict: true, addr: "192.168.4.20:51000", host: lanHost, body: `{"password":"correct horse","deviceName":"TV"}`, want: http.StatusUnauthorized, wantBody: "sign-in failed"},
		{name: "public plain HTTP", password: "correct horse", addr: "203.0.113.5:4000", host: lanHost, body: `{"password":"correct horse","deviceName":"TV"}`, want: http.StatusForbidden},
		{name: "LAN source addressing a rebindable public name", password: "correct horse", addr: "192.168.4.20:51000", host: "attacker.example", body: `{"password":"correct horse","deviceName":"TV"}`, want: http.StatusForbidden},
		{name: "missing device name", password: "correct horse", addr: "192.168.4.20:51000", host: lanHost, body: `{"password":"correct horse"}`, want: http.StatusBadRequest},
		{name: "unknown distribution class", password: "correct horse", addr: "192.168.4.20:51000", host: lanHost, body: `{"password":"correct horse","deviceName":"TV","distributionClass":"sideload"}`, want: http.StatusBadRequest},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv, st := newAdminSignInServer(t, tc.password)
			if tc.strict {
				if _, err := st.SetSignInSecurityMode(context.Background(), store.SignInSecurityStrict, time.Unix(0, 0).UTC()); err != nil {
					t.Fatal(err)
				}
			}
			rec := postNativeAdminSignIn(srv, tc.addr, tc.host, tc.body)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.want, rec.Body.String())
			}
			if tc.wantBody != "" && !strings.Contains(rec.Body.String(), tc.wantBody) {
				t.Fatalf("body = %q, want %q", rec.Body.String(), tc.wantBody)
			}
			if strings.Contains(rec.Body.String(), "deviceSecret") {
				t.Fatalf("refused sign-in returned credentials: %s", rec.Body.String())
			}
			if tc.want == http.StatusUnauthorized {
				if got := activityCount(t, st, store.ActivityAdminLoginDenied); got != 1 {
					t.Fatalf("admin.login.denied activity entries = %d, want 1", got)
				}
			}
		})
	}
}

// TestNativeAdminSignInSharesWebLockout proves the device route spends the same
// admin sign-in throttle lanes as /api/web/admin-signin: failures on one lock
// the other, and the right password is refused while locked.
func TestNativeAdminSignInSharesWebLockout(t *testing.T) {
	// Not parallel: the lockout runs on the wall clock.
	srv, _ := newAdminSignInServer(t, "correct horse")
	const addr = "192.168.4.20:51000"
	for attempt := 1; attempt <= 20; attempt++ {
		var rec *httptest.ResponseRecorder
		if attempt%2 == 0 {
			rec = postAdminSignIn(srv, addr, lanHost, `{"password":"wrong","deviceName":"L"}`)
		} else {
			rec = postNativeAdminSignIn(srv, addr, lanHost, `{"password":"wrong","deviceName":"TV"}`)
		}
		switch rec.Code {
		case http.StatusUnauthorized:
			continue
		case http.StatusTooManyRequests:
			native := postNativeAdminSignIn(srv, addr, lanHost, `{"password":"correct horse","deviceName":"TV"}`)
			if native.Code != http.StatusTooManyRequests || strings.Contains(native.Body.String(), "deviceSecret") {
				t.Fatalf("native correct password while locked = %d %s, want 429", native.Code, native.Body.String())
			}
			web := postAdminSignIn(srv, addr, lanHost, `{"password":"correct horse","deviceName":"L"}`)
			if web.Code != http.StatusTooManyRequests {
				t.Fatalf("web correct password while locked = %d, want 429", web.Code)
			}
			return
		default:
			t.Fatalf("attempt %d status = %d: %s", attempt, rec.Code, rec.Body.String())
		}
	}
	t.Fatal("admin sign-in never locked repeated failures across the web and native routes")
}

// TestWebAdminSignInStillWithholdsDeviceSecret keeps the browser route's body
// free of the device secret and the SPKI pin now that the shared sign-in
// returns both for native clients.
func TestWebAdminSignInStillWithholdsDeviceSecret(t *testing.T) {
	// Not parallel: admin password checks share two process-wide slots.
	srv, _ := newAdminSignInServer(t, "correct horse")
	rec := postAdminSignIn(srv, "192.168.4.20:51000", lanHost, `{"password":"correct horse","deviceName":"Laptop"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("web admin sign-in status = %d: %s", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); strings.Contains(body, "deviceSecret") || strings.Contains(body, "serverKeyPin") || strings.Contains(body, "sessionID") {
		t.Fatalf("web sign-in body leaks credentials: %s", body)
	}
}

// TestNativeAdminSignInRefusesBrowsers keeps the device secret out of reach of
// page script: a call carrying the CSRF header, an Origin or a Sec-Fetch-Site
// header is a browser's, and is refused before the password is checked, so it
// neither returns credentials nor spends a sign-in attempt.
func TestNativeAdminSignInRefusesBrowsers(t *testing.T) {
	t.Parallel()
	for _, header := range []struct{ name, value string }{
		{auth.CSRFHeader, "1"},
		{"Origin", "http://" + lanHost},
		{"Sec-Fetch-Site", "same-origin"},
	} {
		t.Run(header.name, func(t *testing.T) {
			srv, st := newAdminSignInServer(t, "correct horse")
			req := newJSONRequest(http.MethodPost, "/api/admin-signin", strings.NewReader(`{"password":"correct horse","deviceName":"TV"}`))
			req.RemoteAddr = "192.168.4.20:51000"
			req.Host = lanHost
			req.Header.Set(header.name, header.value)
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "deviceSecret") {
				t.Fatalf("browser native sign-in = %d %s, want 403 without credentials", rec.Code, rec.Body.String())
			}
			if got := activityCount(t, st, store.ActivityAdminLogin); got != 0 {
				t.Fatalf("admin.login activity entries = %d, want 0", got)
			}
		})
	}
}

// TestNativeAdminSignInBindsTheShippedBuild covers CORE-4485: a native client
// that presents its Client Contract at admin sign-in gets the same
// device-to-build mapping as /api/enroll, and a build that does not verify
// signs in unmapped.
func TestNativeAdminSignInBindsTheShippedBuild(t *testing.T) {
	linkFirstPartyBuilds(t)
	srv, _ := newAdminSignInServer(t, "correct horse")
	contract := compatTestContract(string(capabilities.SurfaceMacOSManager))
	tampered := contract
	tampered.ArtifactHash = compatTestArtifactHash("tampered")

	signIn := func(c capabilities.ClientContract) pairing.EnrollResponse {
		t.Helper()
		body, err := json.Marshal(nativeAdminSignInRequest{
			AdminSignInRequest: pairing.AdminSignInRequest{Password: "correct horse", DeviceName: "Mac"},
			ClientContract:     &c,
		})
		if err != nil {
			t.Fatal(err)
		}
		rec := postNativeAdminSignIn(srv, "192.168.4.20:51000", lanHost, string(body))
		if rec.Code != http.StatusCreated {
			t.Fatalf("native admin sign-in status = %d, want 201: %s", rec.Code, rec.Body.String())
		}
		var resp pairing.EnrollResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		return resp
	}

	bound := signIn(contract)
	assertDeviceBuilds(t, srv, bound.DeviceID, map[store.DeviceSurface]string{store.DeviceSurface(contract.Surface): contract.BuildID})
	assertDeviceBuilds(t, srv, signIn(tampered).DeviceID, nil)
}
