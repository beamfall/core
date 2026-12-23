package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/capabilities"
	"github.com/beamfall/core/internal/store"
)

// routeWildcard matches a ServeMux path wildcard: {name}, {name...} or {$}.
var routeWildcard = regexp.MustCompile(`\{[^}]*\}`)

// concreteRoutePath fills a mounted pattern's wildcards so a request routes to
// that pattern: {$} (exact match) becomes empty and each named wildcard a
// fixed segment.
func concreteRoutePath(pattern string) string {
	return routeWildcard.ReplaceAllStringFunc(pattern, func(w string) string {
		if w == "{$}" {
			return ""
		}
		return "sweep"
	})
}

// tokenByteCrossOriginRoutes pins the private-ui routes a foreign origin may
// read (tokenByteGETPath): signed-token byte streams only. Widening the
// exception changes this list in review.
var tokenByteCrossOriginRoutes = map[string]bool{
	"GET /api/media/direct/":            true,
	"GET /api/media/artwork-candidate/": true,
	"GET /api/media/hls/":               true,
	"GET /api/media/assets/":            true,
	"GET /api/media/subtitle/":          true,
	"GET /api/media/sidecar/":           true,
	"GET /api/media/proxy/":             true,
	"GET /api/media/live/":              true,
	"GET /api/pack/manifest/":           true,
	"GET /api/pack/content/":            true,
	"GET /api/pack/status/":             true,
}

// TestEveryMountedRouteEnforcesItsAccessPolicy is the GCR-012-B proof across
// the whole route table, not one sample per class (TestAccessClassPolicyMatrix):
// every mounted route is driven through ServeHTTP and must show its class's
// auth, CORS and CSRF policy. Every refusal asserted here happens before the
// handler runs, so no route's handler is dispatched; the cases the policy
// admits are checked at the policy layer for the same reason.
func TestEveryMountedRouteEnforcesItsAccessPolicy(t *testing.T) {
	srv := newTestServer(t)
	const host, foreign = "beamfall.test", "https://evil.test"

	serve := func(req *http.Request) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}
	wantRefusal := func(t *testing.T, what string, rec *httptest.ResponseRecorder, status int, message string) {
		t.Helper()
		if rec.Code != status || !strings.Contains(rec.Body.String(), message) {
			t.Errorf("%s: got %d %s, want %d %q", what, rec.Code, strings.TrimSpace(rec.Body.String()), status, message)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Errorf("%s: refused response carries Access-Control-Allow-Origin %q", what, got)
		}
	}
	// admitted runs the class policy without dispatching the handler.
	admitted := func(req *http.Request, class AccessClass) (*httptest.ResponseRecorder, bool) {
		rec := httptest.NewRecorder()
		return rec, applyAccessPolicy(rec, req, class)
	}

	counts := map[AccessClass]int{}
	seen := map[string]bool{}
	for _, route := range srv.Routes() {
		key := route.Method + " " + route.Pattern
		path := concreteRoutePath(route.Pattern)
		class := route.RouteAccessClass()
		seen[key] = true
		t.Run(key, func(t *testing.T) {
			probe := httptest.NewRequest(route.Method, path, nil)
			got, ok := srv.requestAccessClass(probe, route.Method)
			if !ok || got != class {
				t.Fatalf("request %s %s resolves to class %q (matched=%v), want %q from its own registration", route.Method, path, got, ok, class)
			}
			counts[class]++

			cross := httptest.NewRequest(route.Method, path, nil)
			cross.Host = host
			cross.Header.Set("Origin", foreign)

			switch class {
			case AccessPublicV1:
				wantRefusal(t, "anonymous", serve(httptest.NewRequest(route.Method, path, nil)), http.StatusUnauthorized, "required credential missing")
				cross.Header.Set("Authorization", "Bearer bfk_invalid")
				rec, ok := admitted(cross, class)
				if !ok || rec.Header().Get("Access-Control-Allow-Origin") != "*" {
					t.Errorf("credentialed cross-origin request: admitted=%v allow-origin=%q, want admitted with *", ok, rec.Header().Get("Access-Control-Allow-Origin"))
				}
				if rec.Header().Get("Cache-Control") != "no-store" {
					t.Errorf("public-v1 response is storable: Cache-Control %q", rec.Header().Get("Cache-Control"))
				}

			case AccessPrivateUI:
				if tokenByteGETPath(cross) != tokenByteCrossOriginRoutes[key] {
					t.Errorf("token-byte cross-origin exception = %v, want %v (tokenByteCrossOriginRoutes)", tokenByteGETPath(cross), tokenByteCrossOriginRoutes[key])
				}
				if tokenByteCrossOriginRoutes[key] {
					// Signed-token byte routes are the one deliberate
					// cross-origin read on the private surface.
					if rec, ok := admitted(cross, class); !ok || rec.Header().Get("Access-Control-Allow-Origin") != "*" {
						t.Errorf("token-byte GET from a foreign origin: admitted=%v allow-origin=%q, want admitted with *", ok, rec.Header().Get("Access-Control-Allow-Origin"))
					}
				} else {
					wantRefusal(t, "foreign origin", serve(cross), http.StatusForbidden, "origin not allowed")
				}
				if route.Method != http.MethodGet && route.Method != http.MethodHead {
					mutation := httptest.NewRequest(route.Method, path, nil)
					addViewerCookies(mutation)
					wantRefusal(t, "cookie mutation without CSRF header", serve(mutation), http.StatusForbidden, "missing CSRF header")
					mutation.Header.Set(auth.CSRFHeader, "1")
					if _, ok := admitted(mutation, class); !ok {
						t.Error("cookie mutation with the CSRF header is refused by the policy layer")
					}
				}

			case AccessAdminAutomation:
				// No route carries this class today; one that does must
				// demand a credential and stay same-origin.
				wantRefusal(t, "anonymous", serve(httptest.NewRequest(route.Method, path, nil)), http.StatusUnauthorized, "required credential missing")
				cross.Header.Set("Authorization", "Bearer admin-token")
				wantRefusal(t, "foreign origin", serve(cross), http.StatusForbidden, "origin not allowed")

			case AccessInternalOnly:
				wantRefusal(t, "foreign origin", serve(cross), http.StatusForbidden, "origin not allowed")

			default:
				t.Fatalf("route has no access policy class (%q)", class)
			}

			if apiPath(path) {
				preflight := httptest.NewRequest(http.MethodOptions, path, nil)
				preflight.Host = host
				preflight.Header.Set("Origin", foreign)
				preflight.Header.Set("Access-Control-Request-Method", route.Method)
				rec := serve(preflight)
				if class == AccessPublicV1 {
					if rec.Code != http.StatusNoContent || rec.Header().Get("Access-Control-Allow-Origin") != "*" {
						t.Errorf("foreign preflight: got %d allow-origin %q, want 204 with *", rec.Code, rec.Header().Get("Access-Control-Allow-Origin"))
					}
				} else {
					wantRefusal(t, "foreign preflight", rec, http.StatusForbidden, "origin not allowed")
				}
			}
		})
	}
	for key := range tokenByteCrossOriginRoutes {
		if !seen[key] {
			t.Errorf("tokenByteCrossOriginRoutes lists %s, which is not mounted", key)
		}
	}
	// A sweep that reached no route of a class proves nothing about it.
	for _, class := range []AccessClass{AccessPublicV1, AccessPrivateUI, AccessInternalOnly} {
		if counts[class] == 0 {
			t.Errorf("sweep covered no %s route", class)
		}
	}
}

// anonymousServedPrivateRoutes pins the private-ui routes that serve an
// anonymous request (status below 400). Every other private-ui route must
// refuse one. Adding a route here makes it reachable without a credential, so
// it changes in review.
var anonymousServedPrivateRoutes = map[string]string{
	"POST /api/graphql":          "each operation authorizes in its resolver; an anonymous caller gets only an error document",
	"POST /api/compat/handshake": "pre-credential compatibility bootstrap",
	"GET /web/":                  "embedded web bundle",
	"GET /api/web/oidc/status":   "pre-subject OIDC discovery",
}

// scopedKeyServedPrivateRoutes pins the private-ui routes a scoped developer
// key may use, each with the API scope it must hold.
var scopedKeyServedPrivateRoutes = map[string]store.APIScope{
	"GET /api/events": store.ScopeEventsSubscribe,
}

// TestEveryMountedRouteRefusesWrongTierCredentials completes the GCR-012-B
// sweep with the credential checks a handler makes, so unlike
// TestEveryMountedRouteEnforcesItsAccessPolicy it dispatches every route.
//
// A /v1 route refuses each credential outside its contract: an admin API
// token, a party guest token, a scoped key lacking the route's scope, and a
// scoped key on a device-only or upload-grant route. (A device Session on an
// automation route is TestV1AutomationRoutesRejectDeviceSessions.) A
// private-ui route refuses an anonymous request unless it is pinned in
// anonymousServedPrivateRoutes. On private-ui and internal-only routes a
// scoped developer key or a party guest token never gets more than an
// anonymous request gets, except a key holding the scope a route pins in
// scopedKeyServedPrivateRoutes.
//
// Today the compatibility gate refuses scoped keys on private routes before
// any handler runs, because a key has no distribution class to hand-shake
// with. The sweep seeds a servable decision for every key it mints, so it
// proves the handler layer refuses them as well.
func TestEveryMountedRouteRefusesWrongTierCredentials(t *testing.T) {
	srv, st := newTestServerWithStore(t)
	allScopes := []store.APIScope{
		store.ScopeReadCatalog, store.ScopeReadSessions, store.ScopePlaybackControl,
		store.ScopeIngest, store.ScopeBackup, store.ScopeEventsSubscribe,
	}
	// mint creates a scoped key and seeds a servable compatibility decision
	// for it, so the route's own handler decides.
	mint := func(t *testing.T, name string, scopes ...store.APIScope) string {
		t.Helper()
		raw := mintKey(t, st, name, "", scopes...)
		req := httptest.NewRequest(http.MethodGet, "/api/manifest", nil)
		req.Header.Set("Authorization", "Bearer "+raw)
		scope, err := srv.auth.ScopeFromRequest(req.Context(), req)
		if err != nil {
			t.Fatalf("scope for %s: %v", name, err)
		}
		contract := compatTestContract(string(capabilities.SurfaceDeveloperAPIClient))
		if _, _, err := srv.compat.registry.AcceptDerived(capabilities.BindingKey{
			Subject:         compatSubject(scope),
			Surface:         contract.Surface,
			AuthFingerprint: compatAuthFingerprint(scope),
			Generation:      srv.compat.snapshot().Generation,
		}, contract, capabilities.Result{Decision: "compatible"}, srv.compat.now(), time.Hour); err != nil {
			t.Fatalf("seed compatibility decision for %s: %v", name, err)
		}
		return raw
	}
	allScopesKey := mint(t, "wrong-tier-all-scopes", allScopes...)
	// These handlers must reject even a compatible key before checking
	// request payloads or looking up resources. A generic 4xx is insufficient.
	deviceOnly := map[string]string{
		"GET " + folderArtworkServePattern: "folder artwork",
		"POST /api/playback-info":          "playback",
		"POST /api/playback-prewarm":       "playback prewarm",
		"POST /api/player-spec/resolve":    "playback",
		"POST /api/preview-info":           "playback",
		"POST /api/group/calibrate":        "group calibration",
	}
	_, adminToken, err := st.CreateAPIToken(context.Background(), "wrong-tier-ops", time.Now().UTC())
	if err != nil {
		t.Fatalf("CreateAPIToken: %v", err)
	}
	// The guest prefix is refused before any lookup, so no party is needed.
	const guestToken = store.PartyGuestTokenPrefix + "wrong-tier"

	keysLacking := map[store.APIScope]string{}
	keyLacking := func(t *testing.T, scope store.APIScope) string {
		t.Helper()
		if keysLacking[scope] == "" {
			others := slices.DeleteFunc(slices.Clone(allScopes), func(s store.APIScope) bool { return s == scope })
			keysLacking[scope] = mint(t, "wrong-tier-without-"+string(scope), others...)
		}
		return keysLacking[scope]
	}
	// A stream a wrong credential opened would never end; the deadline ends
	// it so the sweep reports it as served instead of hanging.
	send := func(method, path, bearer string) *httptest.ResponseRecorder {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		req := newJSONRequest(method, path, strings.NewReader(`{}`)).WithContext(ctx)
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}
	served := func(rec *httptest.ResponseRecorder) bool { return rec.Code < http.StatusBadRequest }

	seen := map[string]bool{}
	for _, route := range srv.Routes() {
		key := route.Method + " " + route.Pattern
		path := concreteRoutePath(route.Pattern)
		class := route.RouteAccessClass()
		seen[key] = true
		t.Run(key, func(t *testing.T) {
			if class == AccessPublicV1 {
				idx := slices.IndexFunc(v1RouteContracts, func(c V1RouteContract) bool {
					return c.Method == route.Method && c.Pattern == route.Pattern
				})
				if idx < 0 {
					t.Fatal("mounted /v1 route has no entry in v1RouteContracts")
				}
				contract := v1RouteContracts[idx]
				want := func(credential, bearer string, status int) {
					t.Helper()
					if rec := send(route.Method, path, bearer); rec.Code != status {
						t.Errorf("%s: got %d %s, want %d", credential, rec.Code, strings.TrimSpace(rec.Body.String()), status)
					}
				}
				// An upload-grant route reads no Authorization header, so any
				// bearer there is a missing credential.
				grantOnly := slices.Equal(contract.Credentials, v1UploadGrant)
				wrongBearer := http.StatusForbidden
				if grantOnly {
					wrongBearer = http.StatusUnauthorized
				}
				want("admin API token", adminToken, wrongBearer)
				want("party guest token", guestToken, http.StatusUnauthorized)
				switch {
				case slices.Contains(contract.Credentials, V1CredentialScopedKey):
					want("scoped key without "+string(contract.Scope), keyLacking(t, contract.Scope), http.StatusForbidden)
				default:
					want("scoped key holding every scope", allScopesKey, wrongBearer)
				}
				return
			}

			anonymous := send(route.Method, path, "")
			if class == AccessPrivateUI && served(anonymous) && anonymousServedPrivateRoutes[key] == "" {
				t.Errorf("anonymous request served %d %s: private-ui routes refuse one unless pinned in anonymousServedPrivateRoutes",
					anonymous.Code, strings.TrimSpace(anonymous.Body.String()))
			}
			keyCredential, keyBearer := "scoped developer key holding every scope", allScopesKey
			switch scope, ok := scopedKeyServedPrivateRoutes[key]; {
			case ok:
				keyCredential, keyBearer = "scoped developer key without "+string(scope), keyLacking(t, scope)
			case key == "POST /api/compat/handshake":
				// A key's own handshake replaces its seeded decision, so it
				// gets a key no later route uses.
				keyBearer = mint(t, "wrong-tier-handshake", allScopes...)
			}
			for _, wrong := range []struct{ credential, bearer string }{
				{keyCredential, keyBearer},
				{"party guest token", guestToken},
			} {
				rec := send(route.Method, path, wrong.bearer)
				if operation, ok := deviceOnly[key]; ok && wrong.bearer == allScopesKey {
					if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), operation+" is not available to API keys") {
						t.Errorf("seeded key: got %d %s, want handler refusal", rec.Code, rec.Body.String())
					}
				}
				if served(rec) && rec.Code != anonymous.Code {
					t.Errorf("%s: served %d where an anonymous request gets %d", wrong.credential, rec.Code, anonymous.Code)
				}
			}
		})
	}
	pinned := map[string][]string{}
	for key := range deviceOnly {
		pinned["deviceOnly"] = append(pinned["deviceOnly"], key)
	}
	for key := range anonymousServedPrivateRoutes {
		pinned["anonymousServedPrivateRoutes"] = append(pinned["anonymousServedPrivateRoutes"], key)
	}
	for key := range scopedKeyServedPrivateRoutes {
		pinned["scopedKeyServedPrivateRoutes"] = append(pinned["scopedKeyServedPrivateRoutes"], key)
	}
	for list, keys := range pinned {
		for _, key := range keys {
			method, pattern, _ := strings.Cut(key, " ")
			if !seen[key] || routeAccessClass(method, pattern) != AccessPrivateUI {
				t.Errorf("%s lists %s, which is not a mounted private-ui route", list, key)
			}
		}
	}
}
