# CORE-4232 (GCR-012-A/B, child of CORE-0684): route inventory and per-class policy proof

| Criterion | Status | Evidence |
|---|---|---|
| Every mounted route classified | Met (pre-existing) | `internal/server/route_class.go`; `TestEveryMountedRouteIsClassified` |
| Per-class auth, CORS and CSRF on every route | Met (this change) | `internal/server/route_policy_sweep_test.go`: `TestEveryMountedRouteEnforcesItsAccessPolicy` drives each mounted route through `ServeHTTP`. Each request must resolve to its own registration's class. public-v1 refuses anonymous callers (401) and admits a credentialed foreign origin with `*` and `no-store`. private-ui and internal-only refuse a foreign origin (403, no CORS header), except the signed-token byte GETs pinned in `tokenByteCrossOriginRoutes`. private-ui refuses a cookie mutation without the CSRF header and admits it with one. Foreign preflights on `/api` and `/v1` follow the class. The sweep fails if it covers no route of a populated class. |
| Wrong-tier credentials and anonymous access on every route | Met (follow-up on stack-11) | `TestEveryMountedRouteRefusesWrongTierCredentials` dispatches every mounted route. Each /v1 route, driven by its `v1RouteContracts` entry, refuses an admin API token (403, or 401 on upload-grant routes), a party guest token (401), a scoped key lacking the route's scope (403), and a scoped key on device-only and upload-grant routes. A private-ui route refuses an anonymous request unless it is pinned in `anonymousServedPrivateRoutes` (GraphQL, compat handshake, `/web/`, OIDC status). On private-ui and internal-only routes, neither a scoped developer key nor a party guest token is served where an anonymous request is refused. The only exception is a key holding the scope pinned in `scopedKeyServedPrivateRoutes` (`/api/events`: `events-subscribe`). Both pin lists must name mounted private-ui routes. |
| Representative matrix | Met (pre-existing) | `TestAccessClassPolicyConsistency`, `TestAccessClassPolicyMatrix`, `TestScopedKeySurfaceSplit` |

The sweep refuses only before dispatch, so no handler runs; admitted cases are checked at the
policy layer. Planted defects (reverted): turning off private-ui `requireCookieCSRF` failed the
sweep on every private-ui mutation, and widening `tokenByteGETPath` to `/api/manifest` failed
it on that route.

Checks (wsl-lanes, `GOWORK=off`): `go test -race -short ./internal/server -run
'TestEveryMountedRouteEnforcesItsAccessPolicy|TestEveryMountedRouteIsClassified|TestAccessClassPolicy'`;
`gofmt -l`; `golangci-lint run --new-from-rev b8caafd6b` (stack-10): 0 issues. No gate run.

## Wrong-tier follow-up

The compatibility gate refuses scoped keys on non-exempt private routes before any handler runs,
because a key has no distribution class to hand-shake with. The wrong-tier sweep seeds a servable
decision for each key it mints, so it proves the handler layer as well. It found one gap: `GET
/api/manifest` served the navigation manifest (library names and layouts) to any scoped key,
including one without `read-catalog`. The compat gate was the only barrier. The fix
(`manifestDocument` refuses scoped keys with 403, like sibling UI handlers) is its own commit.
Planted defects (reverted): removing that guard fails the sweep on `/api/manifest`, and dropping
the `events-subscribe` check in `/api/events` fails it on that route.
