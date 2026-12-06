# Keyed opaque Live Source identity

Ticket: CORE-245.

## Why

Core currently projects a provider's Live Source key into a public Media ID with an unkeyed hash.
Some provider keys have small, enumerable input spaces, so a party that sees the Media ID can test
candidate device and source values offline. A second public hash does not increase their entropy or
hide the provider input.

LAN connector activation must remain dormant until the Core trust boundary turns provider keys
into server-scoped opaque identities whose public values do not provide that equality oracle.

## What Changes

- Core creates a random server identity scope in the catalog and a separate 256-bit Live Source
  identity key in the owner-only `secrets/` store on first Live Source ingest. The secret material
  is versioned, atomically written, included in encrypted Backup Sets, and never logged or exposed
  through an API. A constant-size keyed catalog verifier detects a substituted protected key
  without scanning aliases or provider inputs.
- A domain-separated HMAC binds the server scope, Library ID, plugin/provider ID, source-key schema
  version, and opaque provider key. The keyed value becomes the projected Media ID for a new Live
  Source and an internal versioned alias binds later key generations to the same Media.
- A missing key may be provisioned only before any keyed identity alias exists. Missing, malformed,
  weak, insecurely stored, wrong-scope, duplicate-version, or unsupported material otherwise fails
  ingest closed with a fixed redacted diagnostic; there is no public-hash fallback.
- Rotation admits exactly one previous generation. Ingest dual-reads the active and previous
  aliases, and a durable cursor makes migration cost proportional to the requested batch rather
  than catalog size. The cursor continues for the newer generation after rollback, so roll-forward
  remains possible. Migration never changes canonical Media IDs, so progress, grants, references,
  and caches stay attached. Retirement is refused until every Live Source has the active alias,
  then transactionally stages old-alias removal before destroying the previous key.
- Backup/restore preserves both the catalog server scope and the protected key file. Restoring only
  one side fails the scope or missing-material check rather than minting a new identity.
- Connector activation remains unchanged and dormant; this change hardens only the generic Core
  storage boundary.

## Non-goals

- Enabling any LAN tuner or other connector.
- Interpreting provider keys, locators, or domain vocabulary in Core.
- Rotating the server's TLS identity or any unrelated key family.
- Re-identifying the pre-activation, unkeyed development foundation. A database that contains Live
  Sources without keyed aliases is refused rather than silently carrying the equality oracle
  forward; it must be reset before connector activation.

## Failure modes

- Randomness, secure-directory creation, atomic key publication, or alias persistence failure
  aborts the ingest before lineup state changes.
- An alias collision, version collision, or scope mismatch aborts the transaction and reports only
  a fixed identity-material diagnostic.
- Rotation remains recoverable while the previous key is present. After retirement, rollback to
  that generation is deliberately impossible; the encrypted Backup Set is the recovery boundary.

## Acceptance evidence

- Focused Store tests cover hostile candidate enumeration, cross-server/library/plugin
  unlinkability, repeat ingest, concurrent first use, protected storage, backup/restore, malformed
  material and redaction, bounded rotation migration, rollback, and retirement without orphaning
  dependent rows.
- `go test -race ./internal/store`, `go vet ./internal/store`, affected gates, security checks, and
  the full repository gate pass before review.

## Rollback

Before key retirement, invoke the Store rollback operation to make the previous generation active
again; aliases make that a metadata-only switch and canonical Media IDs do not change. Code rollback
requires restoring a verified pre-change Backup Set, because migration files are append-only and a
newer catalog must never be opened by an older binary.
