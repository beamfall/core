# CORE-4232 (GCR-012-A/B, child of CORE-0684): route inventory and per-class policy proof

| Criterion | Status | Evidence |
|---|---|---|
| Every mounted route classified | Met (pre-existing) | `internal/server/route_class.go`; `TestEveryMountedRouteIsClassified` |
| Per-class auth, CORS and CSRF on every route | Met (this change) | `internal/server/route_policy_sweep_test.go`: `TestEveryMountedRouteEnforcesItsAccessPolicy` drives each mounted route through `ServeHTTP`. Each request must resolve to its own registration's class. public-v1 refuses anonymous callers (401) and admits a credentialed foreign origin with `*` and `no-store`. private-ui and internal-only refuse a foreign origin (403, no CORS header), except the signed-token byte GETs pinned in `tokenByteCrossOriginRoutes`. private-ui refuses a cookie mutation without the CSRF header and admits it with one. Foreign preflights on `/api` and `/v1` follow the class. The sweep fails if it covers no route of a populated class. |
| Representative matrix | Met (pre-existing) | `TestAccessClassPolicyConsistency`, `TestAccessClassPolicyMatrix`, `TestScopedKeySurfaceSplit` |

The sweep refuses only before dispatch, so no handler runs; admitted cases are checked at the
policy layer. Planted defects (reverted): turning off private-ui `requireCookieCSRF` failed the
sweep on every private-ui mutation, and widening `tokenByteGETPath` to `/api/manifest` failed
it on that route.

Checks (wsl-lanes, `GOWORK=off`): `go test -race -short ./internal/server -run
'TestEveryMountedRouteEnforcesItsAccessPolicy|TestEveryMountedRouteIsClassified|TestAccessClassPolicy'`;
`gofmt -l`; `golangci-lint run --new-from-rev b8caafd6b` (stack-10): 0 issues. No gate run.
