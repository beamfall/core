# Dynamic Addon Architecture & Core Runtime Decoupling

Status: in-progress.

## Why

Beamfall's server binary (`core`) currently links domain plugins at compile time and splits
bundle/worker capabilities across inconsistently wired paths:

1. Declarative consumers in `internal/app` still read `executablePlugins` instead of the unified
   `plugins` registry (blocking dynamically staged bundles from supplying identification rules,
   subscription containers/documents, label maps, scrobble selectors, or compat mappings), while
   compiled Go hooks must stay strictly bound to `executablePlugins`.
2. `internal/integrationhost` lacks `PermPublishArtifact` in its host permission/protocol tables, and
   Integration Workers are coupled to `plugins.IDs()`, lack HTTP download support for `url` update
   sources, omit `outboundOrigins` and `signingKey`/`signature` controls, only advertise 3 of 7
   lifecycle actions, and enqueue `plugin.file_mutation` / `plugin:<id>:*` jobs with no handlers.
3. `PurgePluginData` ignores encrypted library planes (risking partial purges against sealed
   libraries) and skips `media_field_*` / `media_field_provenance` and operational plugin state
   (`plugin_grant`, `plugin_update_source`, `integration_worker`, `server_config`, secrets, and
   inventory entries); `createLibrary` only validates `pluginID` when `familyScope != ""`.
4. `manifest.LibrarySummary` does not carry `storeSensitivity` for client store-policy enforcement.
5. Operators need a complete catalog consumer, offline-safe `AddonManager` with rollback history,
   `beamfall plugin ...` CLI, GraphQL admin endpoints (suppressed on `beamfall_appstore`), and Web
   Console UI to browse registries, install/sideload addons, and upgrade/rollback/remove them.

## What Changes

- **Wave 1B (Core Runtime & Cleanup)**:
  - Sync `PermPublishArtifact` and `methodPublishArtifact` in `internal/integrationhost`.
  - Unify declarative bundle consumers onto `plugins` (preserving `executablePlugins` for compiled
    Go hooks) and fix `newScrobbleMetadataResolver` to read bundle `ScrobbleMatch` declarations.
  - Decouple `buildIntegrationManager` / `knownWorkerPlugin` from Domain Bundles, support SSRF-safe
    HTTPS/loopback downloads for `url` update sources, expose `outboundOrigins` +
    `setPluginOutboundOrigin`, wire all 7 lifecycle actions (`check-update`, `stage-update`,
    `apply-update`, `restart-worker`, `disable`, `test-connection`, `run-action` with validated
    `inputs`), and register job handlers for `PluginFileMutationJobKind` and prefix `"plugin:"`.
  - Always validate `pluginID` in `createLibrary`.
  - Make `PurgePluginData` fail closed on sealed encrypted libraries, purge `media_field_*` +
    `media_field_provenance`, add `PurgePluginOperationalState`, clear secrets, and stage removal
    of installed inventory addons on uninstall.
  - Expose `StoreSensitivity` on `manifest.LibrarySummary`.
- **Wave 2 (Catalog Manager, CLI, GraphQL & Web Console)**:
  - Extend `internal/plugin.Inventory` with `history.json` rollback history (`StageRemove`,
    `StageRollback`) while keeping `last-good.json`/`staged.json` at `schema_version: 1`.
  - Extend `CatalogConsumer` / `RevocationConsumer` with `CachedOnly()` (zero HTTP) and
    third-party opt-in options, and add `internal/plugin.AddonManager` + live `pluginserver` tests.
  - Add `cmd/beamfall/plugin_cmd.go` (`beamfall plugin ...`).
  - Add `internal/graph/graph_plugin_catalog.go` (and `beamfall_appstore` firewall suppression) for
    registry management, catalog browsing, catalog install, sideloading, removal, and rollback.
  - Fix Core Web Console `Plugins.tsx` and add the 5-locale (`en/fr/de/es/pt`) Addon Catalog/Registry
    UI.

## Rollback

Revert commits on `feat/dynamic-addon-system` in `core`.
