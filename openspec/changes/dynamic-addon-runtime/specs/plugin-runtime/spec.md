## ADDED Requirements

### Requirement: Scoped Plugin Config Resolution and Live Propagation

Core SHALL resolve plugin configuration in precedence order `default < server < library < profile`, validate writes against `sdk.ValidateConfigFieldValue` and scope rules, persist scoped overrides under `plugin.<id>.lib.<libID>.<key>` and `plugin.<id>.prof.<profID>.<key>`, and notify subscribers on `plugin.ConfigChangeBus`.

#### Scenario: Library scope override resolves and clears cleanly

- **WHEN** an operator sets a `library`-scoped plugin config key and later clears that override
- **THEN** `pluginConfig` returns the library value while set and falls back to `server` or `default` when cleared

### Requirement: Sandboxed `.bfp` and `wazero` WASM Plugin Runtime

Core SHALL admit strict `.bfp` ZIP archives carrying verified SHA-256 `plugin.wasm` modules, isolate execution inside `wazero` WASI instances with zero filesystem mounts, environment variables, or network access, enforce operation allowlists and wall-clock/memory/output limits, and dispatch parser, scorer, action, and webhook calls from `internal/app`.

#### Scenario: Tampered WASM or timeout fails closed

- **WHEN** a `.bfp` `plugin.wasm` digest fails verification or a WASM call exceeds its timeout
- **THEN** admission or invocation rejects the call without leaking host state

### Requirement: Core-Only Mode and Additive Surface Manifest Forwarding

When `--core-only` or `BEAMFALL_CORE_ONLY=true` is enabled, `beamfall` SHALL boot without compiled first-party bundles or hooks and load only dynamic inventory addons. `internal/manifest` SHALL forward additive `SectionSpec` hints and `LibrarySummary.Surfaces` when present.

#### Scenario: Server boots in Core-Only mode

- **WHEN** `startServer` runs with `CoreOnly: true`
- **THEN** `app.New` receives `nil` compiled bundles and empty `app.Hooks` without panicking

### Requirement: Non-Official Plugin Server Support

`pluginserver` SHALL accept third-party plugin IDs when explicitly configured (`AllowThirdParty: true` / `--allow-third-party` / `BEAMFALL_PLUGIN_SERVER_ALLOW_THIRD_PARTY`), and `AddonManager` SHALL support non-official plugin servers with pinned registry keys (including `/keys.json` discovery).

#### Scenario: Author keys and unsigned confirmation

- **WHEN** an operator installs from a non-official plugin server
- **THEN** `AddonManager` accepts optional community `AuthorKeys`
- **AND** requires explicit operator confirmation (`AllowUnsigned` or per-install `Confirm`) for unsigned artifacts whose SHA-256 matches the verified catalog

#### Scenario: Operator keys never grant first-party trust

- **WHEN** operator-supplied keys are configured
- **THEN** they never grant `ProvenanceFirstParty` or override release-bundled trust roots

#### Scenario: Community-signed and confirmed unsigned addons install from non-official servers without acquiring first-party provenance

- **WHEN** an operator adds a non-official plugin server (`AllowThirdParty: true`) and installs either a community-signed plugin using pinned `AuthorKeys` or an unsigned plugin with explicit confirmation
- **THEN** the plugin installs cleanly as `Third-Party` / `Trusted` or `Sideloaded` / `Unsigned`, while tampered or unconfirmed unsigned artifacts fail closed and `First-Party` provenance remains unreachable

### Requirement: Signed-Official-Only Mobile Surface Enforcement

`plugin.Registry.IsOfficialSigned(id)` SHALL return `true` only for compiled first-party builtins or dynamically installed plugins with verified `ProvenanceFirstParty` + `PluginTrusted`, and `manifest.LibrarySummary` SHALL emit additive `pluginProvenance`, `pluginTrustState`, and `officialSigned` fields for bound libraries.

#### Scenario: Mobile surfaces admit only signed official plugins

- **WHEN** a mobile surface evaluates libraries
- **THEN** it allows only unbound libraries and non-store-sensitive signed official plugins, falling back to the compiled official ID allowlist when older servers omit standing fields
- **AND** suppresses non-official, third-party, unsigned, and sideloaded libraries, navigation nodes, and detail layouts

#### Scenario: Non-official or unsigned addon renders on server/web but is suppressed on mobile surfaces

- **WHEN** a library is bound to a non-official third-party or unsigned dynamic plugin
- **THEN** `LibrarySummary.OfficialSigned` is `false` and mobile surface policies exclude that library, its navigation entries, and its layouts while continuing to admit signed official non-sensitive libraries

