## ADDED Requirements

### Requirement: Watch Party hosts can issue, rotate, and revoke short TTL-bounded join codes

A Watch Party host MAY issue a 6-character code from the unambiguous uppercase alphanumeric alphabet
`23456789ABCDEFGHJKLMNPQRSTUVWXYZ` with a bounded TTL (`DefaultJoinCodeTTL = 15m`, clamped to
`MaxJoinCodeTTL = 1h`). Issuing a new code SHALL invalidate the party's previous code, and the
registry SHALL store only the SHA-256 hash of active codes.

#### Scenario: Rotating a join code invalidates the previous code

- **WHEN** a host issues a second join code while an earlier code is active
- **THEN** the previous code immediately fails with `ErrInvalidJoinCode` and only the new code joins

#### Scenario: Non-host or Ambient Group cannot issue join codes

- **WHEN** a non-host session or an Ambient Group attempts to issue or revoke a join code
- **THEN** `IssueJoinCode` or `RevokeJoinCode` fails with `ErrNotHost` or `ErrNotParty`

### Requirement: Joining by code enforces expiry, Reveal policy, and cleanup on dissolution

`Registry.JoinByCode` SHALL normalize input whitespace/dashes case-insensitively, reject expired
codes with `ErrJoinCodeExpired` (and clear them), enforce the Reveal gate via `canReveal` before
admitting a member, and ensure dissolved/ended/abandoned parties purge their code hashes atomically.

#### Scenario: Session denied by Reveal cannot join via valid code

- **WHEN** `canReveal(partyContent)` returns false for a joining session
- **THEN** `JoinByCode` returns `ErrRevealDenied` without adding the member or revoking the code
