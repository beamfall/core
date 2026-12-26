package server

import "strings"

// AccessClass is the access-control classification of a mounted HTTP route
// (GCR-012-A, ADR-0040 §2 / ADR-0060). It is orthogonal to the Reveal
// SurfaceClass (which governs what content a surface may leak): AccessClass
// records WHO a route is for and therefore which credential gate it sits
// behind. Every mounted route MUST resolve to exactly one non-empty class.
// routeAccessClass returns AccessClassUnclassified for any (method, pattern) not
// deliberately classified here, and TestEveryMountedRouteIsClassified fails on
// it — so a new route cannot ship without a reviewed classification, and a
// private route cannot be promoted to the public /v1 line by accident.
// Promotion to /v1 requires explicit Beamfall project-operator approval; see
// docs/api/route-classes.md#private--public-promotion-rule.
type AccessClass string

const (
	// AccessClassUnclassified is the zero value: a route nobody has classified.
	// It is never a legitimate steady state — the completeness test rejects it.
	AccessClassUnclassified AccessClass = ""

	// AccessPublicV1 is the ADR-0040 /v1/ stable developer contract: reachable
	// only by a scoped developer key, per-route scope-gated. This is the single
	// deliberately-public API line.
	AccessPublicV1 AccessClass = "public-v1"

	// AccessPrivateUI is the first-party Core UI surface (/api and /web)
	// consumed by the session/device-authenticated web app. Not a public
	// contract; shape may change with the client.
	AccessPrivateUI AccessClass = "private-ui"

	// AccessAdminAutomation is the admin/automation surface authorized by an
	// admin API token. Beamfall Core currently layers admin authorization onto
	// the private-UI surface via scope rather than dedicated admin-only route
	// paths, so no route carries this class today; the class exists so that any
	// future dedicated admin/automation route is classified (and audited)
	// deliberately rather than defaulting into private-UI.
	AccessAdminAutomation AccessClass = "admin-automation"

	// AccessInternalOnly is the unauthenticated ops / bootstrap / loopback
	// surface: liveness and metrics probes, the AGPL source offer, the
	// pre-enrollment first-run probe, the published moderation and security
	// contacts, the root redirect, and the loopback-only test-fault control.
	// These expose no library content and resolve no session.
	AccessInternalOnly AccessClass = "internal-only"
)

type accessPolicy struct {
	requireCredential         bool
	allowCrossOrigin          bool
	allowTokenByteCrossOrigin bool
	requireCookieCSRF         bool
	// noStore marks every response no-store. Public /v1 responses depend on
	// a header credential that shared caches do not key on, so they must
	// never be stored.
	noStore bool
}

// accessPolicies is the transport policy selected by a route's AccessClass.
// Handlers still validate credential contents, scopes, roles, and route-local
// bootstrap tokens; this layer rejects anonymous class access, unsafe origins,
// and cookie mutations before dispatch.
var accessPolicies = map[AccessClass]accessPolicy{
	AccessPublicV1: {
		requireCredential: true,
		allowCrossOrigin:  true,
		noStore:           true,
	},
	AccessPrivateUI: {
		allowTokenByteCrossOrigin: true,
		requireCookieCSRF:         true,
	},
	AccessAdminAutomation: {
		requireCredential: true,
	},
	AccessInternalOnly: {},
}

// exactRouteClasses maps "METHOD PATTERN" to its AccessClass. Keying on
// method+pattern (not pattern alone) disambiguates routes that share a path
// under different verbs — e.g. POST /api/setup (first-party bootstrap) versus
// GET /api/setup (unauthenticated first-run probe).
var exactRouteClasses = map[string]AccessClass{
	// Internal-only: unauthenticated ops, bootstrap probe, loopback controls.
	"GET /health":                 AccessInternalOnly,
	"GET /metrics":                AccessInternalOnly,
	"GET /source":                 AccessInternalOnly,
	"GET /source/ffmpeg":          AccessInternalOnly,
	"GET /api/docs":               AccessInternalOnly,
	"GET /api/docs/openapi.json":  AccessInternalOnly,
	"GET /{$}":                    AccessInternalOnly,
	"GET /api/setup":              AccessInternalOnly,
	"GET /api/moderation/contact": AccessInternalOnly,
	"GET " + securityTxtPath:      AccessInternalOnly,
	"POST /api/test/faults":       AccessInternalOnly,

	// Private Core UI: session/device-authenticated first-party surfaces.
	// /api/graphql additionally refuses scoped developer keys inside the
	// handler (ADR-0040: their surface is exactly the /v1/ line) — see
	// internal/graph.Handler.ServeHTTP and TestScopedKeySurfaceSplit.
	"POST /api/graphql":                                 AccessPrivateUI,
	"POST /api/compat/handshake":                        AccessPrivateUI,
	"GET /api/manifest":                                 AccessPrivateUI,
	"GET " + subscriptionExportPath:                     AccessPrivateUI,
	"POST /api/playback-info":                           AccessPrivateUI,
	"POST /api/playback-prewarm":                        AccessPrivateUI,
	"GET " + serviceAdminPath:                           AccessPrivateUI,
	"POST " + serviceAdminPath:                          AccessPrivateUI,
	"GET /api/console/prewarm-config":                   AccessPrivateUI,
	"PUT /api/console/prewarm-config":                   AccessPrivateUI,
	"POST /api/preview-info":                            AccessPrivateUI,
	"POST /api/player-spec/resolve":                     AccessPrivateUI,
	"POST /api/beam/offers":                             AccessPrivateUI,
	"POST /api/beam/claims":                             AccessPrivateUI,
	"POST /api/pairing-codes":                           AccessPrivateUI,
	"POST /api/enroll":                                  AccessPrivateUI,
	"POST /api/admin-signin":                            AccessPrivateUI,
	"POST /api/party/join":                              AccessPrivateUI,
	"GET /api/party/guest":                              AccessPrivateUI,
	"GET /api/party/guest/search":                       AccessPrivateUI,
	"POST /api/party/guest/request":                     AccessPrivateUI,
	"POST /api/party/guest/cancel":                      AccessPrivateUI,
	"GET /api/guest-links":                              AccessPrivateUI,
	"POST /api/guest-links":                             AccessPrivateUI,
	"POST /api/guest-links/stop":                        AccessPrivateUI,
	"POST /api/guest/open":                              AccessPrivateUI,
	"GET /api/guest/view":                               AccessPrivateUI,
	"POST /api/guest/playback-info":                     AccessPrivateUI,
	"POST /api/guest/heartbeat":                         AccessPrivateUI,
	"GET /api/guest/artwork/":                           AccessPrivateUI,
	"POST /api/moderation/report":                       AccessPrivateUI,
	"POST /api/moderation/block":                        AccessPrivateUI,
	"GET /api/moderation/blocks":                        AccessPrivateUI,
	"GET /api/notifications/targets":                    AccessPrivateUI,
	"POST /api/notifications/send":                      AccessPrivateUI,
	"GET /api/push/notifications/{id}":                  AccessPrivateUI,
	"GET /api/media/direct/":                            AccessPrivateUI,
	"GET /api/media/artwork-candidate/":                 AccessPrivateUI,
	"GET /api/media/artwork/":                           AccessPrivateUI,
	"POST /api/media/artwork/upload":                    AccessPrivateUI,
	"POST /api/media/folder-artwork/upload":             AccessPrivateUI,
	"GET /api/media/folder-artwork/{libraryID}/{token}": AccessPrivateUI,
	"POST /api/media/uploads":                           AccessPrivateUI,
	"GET /api/media/uploads/{id}":                       AccessPrivateUI,
	"PUT /api/media/uploads/{id}":                       AccessPrivateUI,
	"DELETE /api/media/uploads/{id}":                    AccessPrivateUI,
	"POST /api/media/uploads/plan":                      AccessPrivateUI,
	"POST /api/media/uploads/proposals":                 AccessPrivateUI,
	"POST /api/media/uploads/targets":                   AccessPrivateUI,
	"POST /api/media/uploads/commit":                    AccessPrivateUI,
	"POST /api/profiles/picture":                        AccessPrivateUI,
	"DELETE /api/profiles/picture/{id}":                 AccessPrivateUI,
	"GET /api/profiles/picture/{id}":                    AccessPrivateUI,
	"GET /api/entity/artwork/":                          AccessPrivateUI,
	"GET " + remoteArtworkPattern:                       AccessPrivateUI,
	"GET /api/media/hls/":                               AccessPrivateUI,
	"GET /api/media/assets/":                            AccessPrivateUI,
	"GET /api/media/subtitle/":                          AccessPrivateUI,
	"GET /api/media/sidecar/":                           AccessPrivateUI,
	// Device upload grants (CORE-3807): minted, listed and revoked by an Admin
	// Session; the grant itself is read only by the /api/media/uploads routes.
	"POST /api/media/upload-grants":        AccessPrivateUI,
	"GET /api/media/upload-grants":         AccessPrivateUI,
	"DELETE /api/media/upload-grants/{id}": AccessPrivateUI,
	// Per-Profile subtitle preference writes. They persist
	// viewer state behind a Profile session, exactly like the moderation
	// report/block writes above, so they are private-UI rather than public-v1 or
	// admin-automation: a scoped developer key's closed vocabulary does not cover
	// a viewer's subtitle choices, and the handlers refuse one outright.
	"POST /api/media/subtitle-pin":    AccessPrivateUI,
	"POST /api/media/subtitle-offset": AccessPrivateUI,
	// Online subtitle search and download (CORE-1690): Profile-session only.
	"GET /api/media/subtitle-search":    AccessPrivateUI,
	"POST /api/media/subtitle-search":   AccessPrivateUI,
	"POST /api/media/subtitle-download": AccessPrivateUI,
	"POST /api/media/subtitle-remove":   AccessPrivateUI,
	"GET /api/media/proxy/":             AccessPrivateUI,
	"GET /api/media/live/":              AccessPrivateUI,
	"GET /api/pack/authority":           AccessPrivateUI,
	"GET /api/pack/manifest/":           AccessPrivateUI,
	"GET /api/pack/content/":            AccessPrivateUI,
	"GET /api/pack/key/":                AccessPrivateUI,
	"GET /api/pack/status/":             AccessPrivateUI,
	"GET /web/":                         AccessPrivateUI,
	"GET /api/events":                   AccessPrivateUI,
	"POST /api/group/calibrate":         AccessPrivateUI,
	"POST /api/web/enroll":              AccessPrivateUI,
	"POST /api/web/logout":              AccessPrivateUI,
	"POST /api/web/promote":             AccessPrivateUI,
	"POST /api/web/session/renew":       AccessPrivateUI,
	"POST /api/device/session":          AccessPrivateUI,
	"POST /api/web/admin-signin":        AccessPrivateUI,
	"POST /api/web/signin-security":     AccessPrivateUI,
	"POST /api/setup":                   AccessPrivateUI,
	"GET /api/web/oidc/status":          AccessPrivateUI,
	"POST /api/web/oidc/start":          AccessPrivateUI,
	"GET /api/web/oidc/callback":        AccessPrivateUI,
	"POST /api/web/oidc/links":          AccessPrivateUI,
	"DELETE /api/web/oidc/links":        AccessPrivateUI,

	// Device-initiated pairing (CORE-0316).
	"POST /api/pairing-requests":            AccessPrivateUI,
	"POST /api/pairing-requests/poll":       AccessPrivateUI,
	"POST /api/pairing-requests/regenerate": AccessPrivateUI,
	"POST /api/pairing-requests/cancel":     AccessPrivateUI,
	"GET /api/pairing-requests":             AccessPrivateUI,
	"POST /api/pairing-requests/approve":    AccessPrivateUI,
	"POST /api/pairing-requests/deny":       AccessPrivateUI,
}

// routeAccessClass classifies a mounted route. The /v1/ prefix is the single
// public developer line, so it resolves structurally; every other
// route must be the scoped multipart upload or listed in exactRouteClasses.
func routeAccessClass(method, pattern string) AccessClass {
	if strings.HasPrefix(pattern, "/v1/") {
		return AccessPublicV1
	}
	if method+" "+pattern == createMediaArtworkRouteKey {
		return AccessPrivateUI
	}
	return exactRouteClasses[method+" "+pattern]
}

// RouteAccessClass reports the AccessClass of a Route (exported for conformance
// and inventory callers).
func (r Route) RouteAccessClass() AccessClass {
	return routeAccessClass(r.Method, r.Pattern)
}
