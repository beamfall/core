# Tasks (Silo parity W2 wiring)

## 1. Watch Party join codes GraphQL

- [x] 1.1 Implement `WatchPartyJoinCodeResult`, `RevokeWatchPartyJoinCodeResult`, `issueWatchPartyJoinCode`, `joinWatchPartyByCode`, and `revokeWatchPartyJoinCode` in `internal/graph/graph_watchparty.go`
- [x] 1.2 Register mutations across `graph_dispatch.go`, `graph.go`, `nested_schema.go`, `graph_arguments.go`, and `registry_test.go`
- [x] 1.3 Add GraphQL lifecycle, expiry, rotation, revocation, and Reveal intersection tests in `internal/graph/watchparty_code_test.go`

## 2. OIDC configuration, store links, and HTTP routes

- [x] 2.1 Add `OIDCConfig`, env vars, flags, URL validation, and tests in `internal/config`
- [x] 2.2 Implement `oidc.subject.*` store links, `EnrollOIDCSignInDevice`, privacy delete cleanup, and unit tests in `internal/store`
- [x] 2.3 Allow `oidc` dependency on `server` in `internal/conformance/arch_test.go`
- [x] 2.4 Implement `OIDCController`, `/api/web/oidc/{status,start,callback,links}` handlers, route classification, compat exemptions, management contracts, `app.go` wiring, and handler tests

## 3. Contract publication & CI verification

- [x] 3.1 Update schema manifests, nested schemas, management manifests, field inventory, wire contract `v3.21.0`, SHA-256 checksums, and `contracts/registry.json`
- [ ] 3.2 Verify CI `gate` and `race` workflows pass and merge PRs
