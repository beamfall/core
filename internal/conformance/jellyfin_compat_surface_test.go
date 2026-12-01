//go:build !beamfall_appstore

package conformance

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/compat"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// jellyfinCompatRoute is one request shape on the Jellyfin compatibility
// surface (ADR-0171). The exact route table is pinned inside compat by
// TestJellyfinRouteInventory; this list mirrors it plus every parameter route,
// so the sweep below covers the whole served surface.
type jellyfinCompatRoute struct {
	method string
	path   string
}

// jellyfinCompatCredentialedRoutes are the compat routes that read or change
// server state. Each must refuse a caller without a valid integration
// credential (GCR-029-A).
var jellyfinCompatCredentialedRoutes = []jellyfinCompatRoute{
	{http.MethodGet, "System/Info"},
	{http.MethodGet, "System/Configuration"},
	{http.MethodGet, "Items"},
	{http.MethodGet, "Items/Latest"},
	{http.MethodGet, "Items/Counts"},
	{http.MethodGet, "Sessions"},
	{http.MethodGet, "Users"},
	{http.MethodPost, "Auth/Keys"},
	{http.MethodGet, "Auth/Keys"},
	{http.MethodPost, "Notifications/Admin"},
	{http.MethodGet, "Library/MediaFolders"},
	{http.MethodPost, "Library/Media/Updated"},
	{http.MethodPost, "Library/Refresh"},
	{http.MethodPost, "mediabrowser/Notifications/Admin"},
	{http.MethodGet, "mediabrowser/Library/MediaFolders"},
	{http.MethodPost, "mediabrowser/Library/Media/Updated"},
	{http.MethodPost, "mediabrowser/Library/Refresh"},
	// Parameter routes.
	{http.MethodGet, "Users/{user}"},
	{http.MethodGet, "Users/{user}/Images/Primary"},
	{http.MethodGet, "Shows/00000000000000000000000000000000/Seasons"},
	{http.MethodGet, "Shows/00000000000000000000000000000000/Episodes"},
}

// jellyfinCompatPlaybackRoutes are Jellyfin playback, streaming, download and
// playback-reporting endpoints. The compat surface serves Seerr/Radarr/Sonarr
// /Lidarr-class integrations only, never a playback client (ADR-0171,
// GCR-029-B), so even a signed-in integration must not reach any of them.
var jellyfinCompatPlaybackRoutes = []jellyfinCompatRoute{
	{http.MethodGet, "Videos/{item}/stream"},
	{http.MethodGet, "Videos/{item}/stream.mkv"},
	{http.MethodGet, "Videos/{item}/master.m3u8"},
	{http.MethodGet, "Videos/{item}/main.m3u8"},
	{http.MethodGet, "Videos/{item}/{item}/Subtitles/0/Stream.srt"},
	{http.MethodGet, "Audio/{item}/stream"},
	{http.MethodGet, "Audio/{item}/universal"},
	{http.MethodGet, "Items/{item}/PlaybackInfo"},
	{http.MethodPost, "Items/{item}/PlaybackInfo"},
	{http.MethodGet, "Items/{item}/Download"},
	{http.MethodGet, "Items/{item}/File"},
	{http.MethodPost, "Sessions/Playing"},
	{http.MethodPost, "Sessions/Playing/Progress"},
	{http.MethodPost, "Sessions/Playing/Stopped"},
	{http.MethodPost, "Users/{user}/PlayedItems/{item}"},
	{http.MethodPost, "UserPlayedItems/{item}"},
	{http.MethodGet, "LiveTv/Channels"},
	{http.MethodGet, "Playlists/{item}/Items"},
	{http.MethodGet, "socket"},
}

// compatFallThrough marks a request the compat surface declined to serve and
// handed on to the core router.
const compatFallThrough = http.StatusTeapot

type jellyfinCompatSurface struct {
	handler *compat.Handler
	token   string // a valid read-scoped integration session
	userID  string // the opted-in profile's compat user ID
}

func newJellyfinCompatSurface(t *testing.T) jellyfinCompatSurface {
	t.Helper()
	st := storetest.Open(t)
	on := true
	if _, err := st.UpdateProfileSettings(t.Context(), "profile-default", store.ProfileSettings{IntegrationSignIn: &on}); err != nil {
		t.Fatal(err)
	}
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(compatFallThrough) })
	handler, err := compat.New(compat.Config{
		Enabled: true, AllowedCIDRs: []string{"127.0.0.0/8"}, ServerID: "conformance", ServerName: "Home Server",
		Store: st, Eligible: st.JellyfinCompatEligibleLibraries, Sealed: func(store.LibraryID) bool { return false },
		EnqueueRefresh: func(context.Context, auth.Scope, []string) {},
	}, auth.NewServiceWithClock(st, time.Now), next)
	if err != nil {
		t.Fatal(err)
	}
	s := jellyfinCompatSurface{handler: handler}
	s.token = s.signIn(t)
	s.userID = s.firstUserID(t)
	return s
}

// send issues one request from an allowlisted loopback client. token "" sends
// no credential; any other value is sent the way current Seerr sends it.
func (s jellyfinCompatSurface) send(t *testing.T, method, path, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	path = strings.NewReplacer("{user}", s.userID, "{item}", "00000000000000000000000000000000").Replace(path)
	req := httptest.NewRequestWithContext(t.Context(), method, compat.Prefix+path, strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", `MediaBrowser Client="Seerr", Device="Seerr", DeviceId="conformance", Version="1", Token="`+token+`"`)
	}
	rec := httptest.NewRecorder()
	s.handler.ServeHTTP(rec, req)
	return rec
}

func (s jellyfinCompatSurface) signIn(t *testing.T) string {
	t.Helper()
	rec := s.send(t, http.MethodPost, "Users/AuthenticateByName", "", `{"Username":"Default","Pw":"2468"}`)
	var body struct{ AccessToken string }
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &body) != nil || body.AccessToken == "" {
		t.Fatalf("integration sign-in returned %d without a bearer", rec.Code)
	}
	return body.AccessToken
}

// firstUserID reads the opted-in profile through an authenticated Users call.
// It is also the sweep's positive control: a signed-in integration can read
// what an anonymous caller is refused.
func (s jellyfinCompatSurface) firstUserID(t *testing.T) string {
	t.Helper()
	rec := s.send(t, http.MethodGet, "Users", s.token, "")
	var users []struct{ ID, Name string }
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &users) != nil || len(users) == 0 || users[0].ID == "" {
		t.Fatalf("signed-in GET Users returned %d %q, want the opted-in profile", rec.Code, rec.Body.String())
	}
	return users[0].ID
}

// TestJellyfinCompatSurfaceRefusesAnonymousAccess is the GCR-029-A
// compat-surface auth test: from an allowlisted client, every credentialed
// route refuses a request with no credential or a forged one, and no refusal
// or public route leaks the profile a signed-in integration can see.
func TestJellyfinCompatSurfaceRefusesAnonymousAccess(t *testing.T) {
	s := newJellyfinCompatSurface(t)
	leaks := func(rec *httptest.ResponseRecorder) bool {
		body := rec.Body.String()
		return strings.Contains(body, s.userID) || strings.Contains(body, `"Default"`)
	}
	for _, route := range jellyfinCompatCredentialedRoutes {
		for _, token := range []string{"", "forged-integration-token"} {
			rec := s.send(t, route.method, route.path, token, "{}")
			if rec.Code != http.StatusUnauthorized || leaks(rec) {
				t.Errorf("%s %s with credential=%q returned %d %q, want 401 without profile data",
					route.method, route.path, token, rec.Code, rec.Body.String())
			}
		}
	}
	if rec := s.send(t, http.MethodGet, "System/Info/Public", "", ""); rec.Code != http.StatusOK || leaks(rec) {
		t.Errorf("GET System/Info/Public returned %d %q, want 200 without profile data", rec.Code, rec.Body.String())
	}
	if rec := s.send(t, http.MethodPost, "Users/AuthenticateByName", "", `{"Username":"Default","Pw":"0000"}`); rec.Code != http.StatusUnauthorized || leaks(rec) {
		t.Errorf("wrong-PIN sign-in returned %d %q, want 401 without profile data", rec.Code, rec.Body.String())
	}
	if rec := s.send(t, http.MethodPost, "Sessions/Logout", "", ""); rec.Code/100 == 2 || leaks(rec) {
		t.Errorf("anonymous POST Sessions/Logout returned %d, want a refusal", rec.Code)
	}
}

// TestJellyfinCompatSurfaceServesNoPlayback is the GCR-029-B endpoint-allowlist
// conformance: a signed-in integration that asks for any playback, stream,
// download or playback-reporting endpoint is not served by the compat surface;
// the request falls through to the core router unanswered.
func TestJellyfinCompatSurfaceServesNoPlayback(t *testing.T) {
	s := newJellyfinCompatSurface(t)
	for _, route := range jellyfinCompatPlaybackRoutes {
		for _, token := range []string{s.token, ""} {
			if rec := s.send(t, route.method, route.path, token, "{}"); rec.Code != compatFallThrough {
				t.Errorf("%s %s (signed in=%v) was answered by the compat surface with %d, want fall-through",
					route.method, route.path, token != "", rec.Code)
			}
		}
	}
}
