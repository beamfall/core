# Watch Party short shareable join codes

Tracking: Silo-parity wave S3 (Watch Party short invite/join codes).

## Why

Silo exposes short shareable room codes for Watch Parties instead of requiring explicit
per-profile invite handshakes or full internal party IDs. Beamfall Core's `internal/conductor`
already handles Watch Party lifecycle, NTP anchors, lead authority, and Reveal gating, so adding
short TTL-bounded codes unlocks fast household and LAN/tailnet party joining while preserving Core's
security invariants.

## What Changes

- Add ephemeral `joinCodeHash [32]byte`, `hasJoinCode bool`, and `joinCodeExpiresAt time.Time`
  fields to `conductor.Group`, plus `joinCodes map[[32]byte]string` index on `Registry`.
- Implement `internal/conductor/party_code.go`:
  - `JoinCodeLength = 6` over unambiguous alphabet `23456789ABCDEFGHJKLMNPQRSTUVWXYZ` (32 chars).
  - `DefaultJoinCodeTTL = 15m`, `MaxJoinCodeTTL = 1h` (clamped).
  - `NormalizeJoinCode`, `Registry.IssueJoinCode` (host-only, Watch Party only, auto-rotates prior
    code), `Registry.RevokeJoinCode`, `Registry.LookupJoinCode`, and `Registry.JoinByCode`
    (enforcing active expiry and the Watch Party Reveal intersection rule via `canReveal`).
- Clear group join codes atomically under `r.mu -> g.mu` whenever a group dissolves, ends via
  `EndParty`, leaves via `Leave`/`leaveParty`, or is reaped in `reapAbandoned`.
- Add unit and `-race` tests in `internal/conductor/party_code_test.go`.

## Non-goals

- HTTP/GraphQL Watch Party code endpoints and web copy-link UI belong in the server/web slice.
- No persisted storage or schema migration: join codes stay strictly ephemeral alongside Watch
  Party state.
