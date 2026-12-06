# Wire Watch Party join codes GraphQL and OIDC SSO server routes

Tracking: Silo-parity wiring wave W2 (GraphQL join codes, OIDC configuration/store links/HTTP routes, and client wire contract v3.21.0).

## Why

The Watch Party join-code foundation (`internal/conductor`) and OIDC verification primitives
(`internal/oidc`) are merged, but clients and operators cannot reach them over `/api/graphql`,
CLI/environment configuration, persistent profile subject links, or `/api/web/oidc/*` routes yet.

## What Changes

- Expose Watch Party join-code GraphQL mutations in `internal/graph`:
  - `issueWatchPartyJoinCode(partyID, ttlSeconds)`
  - `joinWatchPartyByCode(code, clockOffsetMS, renderLatencyMS)` (with Reveal intersection and
    live roster broadcast)
  - `revokeWatchPartyJoinCode(partyID)`
- Add `Config.OIDC` (`BEAMFALL_OIDC_*`, `-oidc-*`, strict HTTPS enforcement with explicit
  loopback opt-in) in `internal/config` without importing `internal/oidc`.
- Add zero-migration OIDC subject-to-profile persistence (`oidc.subject.<subjectKey>` in
  `server_config`), owner-role-aware `EnrollOIDCSignInDevice` (with zero `AdminUntil`), and erasure
  cleanup during `DeleteProfileFootprint` in `internal/store`.
- Add `OIDCController` and `/api/web/oidc/{status,start,callback,links}` web routes in
  `internal/server` (PKCE S256 state cookie binding, CSRF + plain-HTTP/LAN checks, manager Admin
  Session enforcement on link mutations), wire `app.New` in `internal/app`, allow `"oidc"` on
  `"server"` in `internal/conformance/arch_test.go`, and publish wire contract `v3.21.0`.

## Non-goals

- New web UI components or SQL schema migrations.
- Automatic Admin Session opening from an OIDC callback without explicit password promotion.
