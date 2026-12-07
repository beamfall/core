## 1. Specification

- [x] 1.1 Commit `dynamic-addon-foundation` proposal and delta spec before implementation.

## 2. Wave 1B — Core Runtime & Hardening

- [x] 2.1 Sync `PermPublishArtifact`, `methodPublishArtifact`, `PublishArtifact`, and `Inputs` on `RunActionWithInputs`.
- [x] 2.2 Switch declarative consumers in `internal/app` to `plugins` (keeping hooks on `executablePlugins`) and fix `newScrobbleMetadataResolver`.
- [x] 2.3 Decouple Integration Workers from Domain Bundles, support `url` downloads, expose `outboundOrigins` + `setPluginOutboundOrigin`, wire all 7 lifecycle actions, and register `plugin.file_mutation` + `plugin:` job handlers.
- [x] 2.4 Validate `pluginID` unconditionally in `createLibrary`, harden `PurgePluginData` + `PurgePluginOperationalState` + secret/inventory cleanup, and expose `StoreSensitivity` on `manifest.LibrarySummary`.

## 3. Wave 2 — Dynamic Addon Manager, CLI, GraphQL & Web Console

- [x] 3.1 Extend `Inventory` with `history.json` rollback and `StageRemove`/`StageRollback`; extend `CatalogConsumer` / `RevocationConsumer` with `CachedOnly()` and `VerifyOptions`.
- [x] 3.2 Implement `internal/plugin/manager.go` (`AddonManager`) and live `pluginserver` E2E tests in `internal/plugin/manager_test.go`.
- [x] 3.3 Implement `cmd/beamfall/plugin_cmd.go` (`beamfall plugin ...`) and register in `cmd/beamfall/main.go`.
- [x] 3.4 Implement `internal/graph/graph_plugin_catalog.go` (registered across all 7 sites + App Store suppression) and Web Console catalog UI + fixes with 5-locale strings and exact `strings.test.ts` hashes.
