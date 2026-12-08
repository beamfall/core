## ADDED Requirements

### Requirement: Self-hostable HTTP plugin server enforces cryptographic verification and confinement

`internal/pluginserver.Server` SHALL serve `/catalog-index.v2.json`, `/revocations.json`,
`/keys.json`, `/artifacts/<ref>`, `/artifacts/<ref>.sig.json`, `/healthz`, and `/readyz` over
`GET` and `HEAD` only, and SHALL reject requests carrying query strings with `400`.

#### Scenario: Catalogs and revocations are cryptographically verified

- **WHEN** the server loads or reloads its catalog and revocation list
- **THEN** it verifies Schema 2 catalogs against trusted Ed25519 registry keys via `catalogindex.ParseAndVerify`
- **AND** verifies signed monotonic revocation lists
- **AND** rejects sequence/version rollbacks and same-sequence equivocation on reload while preserving the last valid snapshot

#### Scenario: Artifact reads are confined and digest-checked

- **WHEN** the server serves an artifact
- **THEN** it confines the read under `os.OpenRoot`
- **AND** verifies the served artifact's SHA-256 digest against the catalog before sending bytes

#### Scenario: Tampered artifact fails closed before serving bytes

- **WHEN** an artifact file on disk does not match the catalog entry's `artifact_sha256`
- **THEN** `GET /artifacts/<ref>` returns HTTP `500` without serving the tampered bytes

#### Scenario: Reload rejects rollback and preserves last valid snapshot

- **WHEN** `Reload()` encounters a lower catalog sequence or equivocating payload for the same sequence
- **THEN** `Reload()` returns an error and concurrent readers continue receiving the prior valid snapshot

### Requirement: Multi-registry catalog and revocation consumers enforce monotonicity offline

`internal/plugin.CatalogConsumer` SHALL support arbitrary validated `http`/`https` registry URLs
without query or fragment components via `NewCatalogConsumerForURL` and return all verified entries
via `CheckAll`, while `internal/plugin.RevocationConsumer` SHALL verify signed revocation lists
against `PluginTrustRoots.Registries`, reject duplicate JSON keys and version rollbacks, and retain
the last valid cached revocation list on offline or invalid fetches.

#### Scenario: Revocation version rollback keeps cached list

- **WHEN** a registry serves a validly signed revocation list with a version lower than the cached list
- **THEN** `RevocationConsumer.Check` returns `ErrRevocationRollback` alongside the cached list marked `Stale: true`

### Requirement: Console exposes Integration Worker control plane under Advanced

The Console `Plugins` section SHALL provide an on-demand Advanced panel per plugin wired to
`pluginWorker`, `approvePluginPermission`, `setPluginUpdateSource`, and `runPluginLifecycleAction`
(`apply-update` and confirmed `disable`), without issuing additional GraphQL queries when a card's
Details panel is first opened.

#### Scenario: Disabling an Integration Worker requires operator confirmation

- **WHEN** an operator triggers the worker disable control in the Console
- **THEN** the action routes through a confirmation dialog before invoking `runPluginLifecycleAction` with `action: "disable"`
