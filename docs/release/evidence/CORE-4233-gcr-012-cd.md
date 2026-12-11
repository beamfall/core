# CORE-4233 (GCR-012-C/D and GCR-016-C, child of CORE-0684): privileged route audit, promotion rule, l10n sign-off

| Criterion | Status | Evidence |
|---|---|---|
| GCR-012-C: admin/automation routes and operations emit audit records, proven by test | Met (this change) | `internal/server/route_audit.go` wraps every audited route in `Server.handle`: an `attempt` record before the handler (503 `privileged audit unavailable` and no handler run if it cannot be written) and an outcome record after it, naming the credential the handler resolved (`auth.WithResolvedScopeNote`). Audited: `adminAuditedRoutes` (admin and manager private-ui routes), any `admin-automation` route, and every `/v1` non-GET route that accepts a scoped key or upload grant. Admin GraphQL fields and the unmatched-artwork upload were already audited and are unchanged. Tests in `internal/server/route_audit_test.go`. |
| GCR-012-D: private-to-public promotion rule documented; `/v1` route set pinned | Met (pre-existing) | `docs/api/route-classes.md` "Private → public promotion rule" (Beamfall project operator approval, `v1RouteContracts`, openapi.json lockstep). The pin is `TestV1RouteSetIsPinned` against `v1PublicLine` in `internal/server/route_class_test.go`, not `v1_test.go` as the member spec says. This change adds the audit section to the same doc. |
| GCR-016-C: de/es/pt and fr-CA native/professional review sign-off | Open: owner or reviewer item | Needs a native or professional reviewer's sign-off, which a builder cannot give. Not decided here. GCR-016-C-SIGNOFF stays archived; record the sign-off in this ticket's evidence when the review is done. |

Tests (`internal/server/route_audit_test.go`):

- `TestV1AutomationMutationsAreAudited` pins the seven audited `/v1` routes.
- `TestAuditedRoutesCoverAdminRoutes` requires every management-registry route marked `(admin)` or
  with a manager authorization to be audited, every listed route to be mounted, and
  `/api/graphql` to stay per-field.
- `TestEveryAuditedRouteRecordsAttemptAndOutcome` drives each audited route through `ServeHTTP`
  and requires an attempt and an outcome record; three unaudited routes must write none.
- `TestRouteAuditNamesTheResolvedActor`: an ingest key's scan succeeds under its key id, a
  catalog key is refused under its key id, and an unknown key is refused unauthenticated.
- `TestRouteAuditFailureRefusesTheOperation`: a failing recorder gives 503 and no scan enqueued.

Planted defects (each reverted; see the ticket evidence note for the run):

- D1, wrapper removed from `handle`.
- D2, upload-grant routes dropped from the `/v1` derivation.
- D3, resolved-scope note removed from `ScopeFromRequest`.
- D4, attempt failure no longer refuses.
- D5, an admin route dropped from `adminAuditedRoutes`.
- D6 (GCR-012-D), a route dropped from the `v1PublicLine` pin.

A request the access-policy layer refuses never reaches the handler and is not audited by
this wrapper. A password sign-in resolves no scope, so its outcome is recorded unauthenticated.

No migration, wire or contract change.
