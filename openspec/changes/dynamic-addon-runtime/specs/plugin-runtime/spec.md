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
