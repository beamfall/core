package server

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/auth"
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
