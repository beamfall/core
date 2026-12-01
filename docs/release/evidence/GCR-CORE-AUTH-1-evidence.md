# GCR-CORE-AUTH-1 (CORE-0684) member ledger

Scores every member of the consolidated GCR core auth and route-surface batch against its archived
Do/Verify line. Most members were already built on `main`; this change adds the Jellyfin-compat
surface sweep (`internal/conformance/jellyfin_compat_surface_test.go`) and this ledger.

- Base: `a766b5fa8` (origin/main, 2026-12-01)
- Run: 2026-12-01 UTC, darwin/arm64, `GOWORK` unset, `GOTOOLCHAIN=local`

| Command | rc | Result |
|---|---|---|
| `go test ./internal/conformance/` | 0 | ok |
| `go test ./internal/conformance/ -run TestJellyfinCompatSurface -v` | 0 | 2 PASS |
| `go test -tags beamfall_appstore ./internal/conformance/ -run TestAppStoreForcesCompatRoutesOff` | 0 | PASS |
| `go test ./internal/compat/` | 0 | ok |
| `go test ./internal/server/ -run 'TestEveryMountedRouteIsClassified\|TestAccessClassPolicy\|TestScopedKeySurfaceSplit\|TestV1RouteSetIsPinned\|TestV1RequiresMatchingScope\|Audit\|AuthRefusal'` | 0 | ok |
| `go test ./internal/graph/ -run 'TestPrivilegedGraphQL\|TestMutationRequest'` | 0 | ok |
| `go test ./internal/nodehost/ -run 'Pin\|Mismatch'` | 0 | ok |
| `gofmt -l internal/conformance/`; `golangci-lint run ./internal/conformance/...` | 0 | clean; 0 issues |

The new sweep was checked against a planted defect: removing the credential check from
`GET System/Configuration` turned `TestJellyfinCompatSurfaceRefusesAnonymousAccess` red (200 for
both the anonymous and the forged credential); the defect was reverted.

## Members

| Member | Verify | Status | Evidence |
|---|---|---|---|
| GCR-012-A route registry | `[auto]` unclassified-route test | Met (pre-existing) | `internal/server/route_class.go`; `TestEveryMountedRouteIsClassified` |
| GCR-012-B per-class auth, CORS, CSRF | `[auto]` per-class policy tests | Met (pre-existing) | `internal/server/access_policy.go`, `ServeHTTP` preflight and policy; `TestAccessClassPolicyConsistency`, `TestAccessClassPolicyMatrix`, `TestScopedKeySurfaceSplit` |
| GCR-012-C admin/automation audit | `[auto]` audit-logging test | Met (pre-existing) | Admin GraphQL operations: `TestPrivilegedGraphQLOperationAuditsSuccess`/`...Refusal`/`...BatchAuditsEachOutcome`/`...ReadFailsClosedWhenAuditUnavailable`. Admin HTTP: artwork create runs `BeginAuditedCommand`; pairing approve/deny and code minting append activity (`internal/pairing/activity_test.go`, `device_request_test.go`). Refusals: `internal/server/auth_audit_test.go`. No route carries `AccessAdminAutomation` today. |
| GCR-012-D promotion rule | `[manual]` documented; `[auto]` `/v1` pinned | Met (pre-existing) | `docs/api/route-classes.md#private--public-promotion-rule`; `TestV1RouteSetIsPinned` |
| GCR-029-A compat auth scoping | `[auto]` compat-surface auth test | Met (this change) | `TestJellyfinCompatSurfaceRefusesAnonymousAccess`: every credentialed exact and parameter route returns 401 to no credential and to a forged one, with no profile data; public info and wrong-PIN sign-in leak nothing. Scope-level refusals: `TestJellyfinCatalogRequiresReadScope`, `TestJellyfinSessionsAndCountsRequireReadScope`. |
| GCR-029-B endpoint allowlist | `[auto]` allowlist conformance | Met (this change plus pre-existing) | Exact inventory: `TestJellyfinRouteInventory`. No playback: `TestJellyfinCompatSurfaceServesNoPlayback` (19 stream, HLS, download, PlaybackInfo, playback-reporting, LiveTv, playlist and socket shapes fall through even when signed in). |
| GCR-029-C App Store firewall | `[auto]` firewall test | Met (pre-existing) | `internal/compat/appstore.go`; `TestAppStoreForcesCompatRoutesOff`, `TestAppStoreSuppressesCapabilityControlAPI` (`beamfall_appstore` tag) |
| GCR-021-B pinning enforcement | `[auto]` pinning-rejection test | Met in clients (pre-existing) | Clients enforce the LAN-enrollment SPKI pin: beamfall-apple `SPKIPinRepairTests.testMismatchedSPKIRejectedFailsClosed`; beamfall-android `PinnedHttpTest.pinnedHttpsRejectsWrongServerKey`. Core: `TestEnrollPinsOnLANButNotRemote`, `TestServerSPKIPinMatchesServedLeaf`, nodehost `TestAuthenticateMainFailsClosedWithoutPin`. |
| GCR-037-C VDP and warrant canary | `[manual]` VDP reachable; canary committed | Partly met | VDP intake is live in `SECURITY.md` (security@beamfall.com and GitHub private advisories). It deliberately states no response SLA, and no warrant canary exists. Both are owner/legal statements an agent cannot author. |
| GCR-007-A beta-min vs GA scope | `[manual]` decision approved | Not met | Owner product decision; needs `docs/governance/evidence/gcr-007-managed-profile.md`. |
| GCR-016-C de/es/pt and fr-CA review | `[manual]` review sign-off | Not met | Human native/professional review; GCR-016-C-SIGNOFF is to be recorded here once done. |

## Not covered here

- The compat sweep mirrors the compat route table by hand because that table is unexported. A new
  compat route fails `TestJellyfinRouteInventory`; whoever adds it must add it to the sweep too.
- `make gate` and Gate B were not run (focused checks only).
