## 1. Specification

- [x] 1.1 Commit `dynamic-addon-runtime` proposal and delta spec in `core`.

## 2. Wave 3B — Scoped Config & Live Reload

- [x] 2.1 Re-export new SDK config/surface contracts and implement `internal/plugin/config_resolver.go` + `ConfigChangeBus`.
- [x] 2.2 Implement scoped persistence in `internal/store/console_config.go`, GraphQL `pluginConfig` + scoped `setPluginConfig`, and Web Console scoped/conditional config controls.

## 3. Wave 4 — `.bfp` Packaging, `wazero` Runtime & CLI

- [x] 3.1 Implement `.bfp` packaging/validation (`internal/plugin/bfp.go`) and integrate into `Inventory`, `AddonManager`, and GraphQL sideload decoding.
- [x] 3.2 Implement sandboxed `wazero` WASI runtime (`internal/plugin/wasmrt`) with E2E compiled-WASM + `.bfp` + `pluginserver` and security isolation tests.
- [x] 3.3 Wire `wasmrt.Host` hooks into `internal/app` and add `beamfall plugin pack` / `export-builtin` commands.

## 4. Wave 5 — Core-Only Kernel & Surface Forwarding

- [x] 4.1 Add `Config.CoreOnly` (`--core-only` / `BEAMFALL_CORE_ONLY`), guard empty-plugin boot in `internal/app`, and forward `SectionSpec` hints & `Surfaces` in `internal/manifest`.

## 5. Wave 6 — Non-Official Plugin Servers & Mobile Signed-Official-Only Enforcement

- [x] 5.1 Add `AllowThirdParty` to `internal/pluginserver` and `--allow-third-party` / `BEAMFALL_PLUGIN_SERVER_ALLOW_THIRD_PARTY` to `beamfall plugin-server`.
- [x] 5.2 Add non-official registry support (`AuthorKeys`, `AllowUnsigned`, `CatalogInstallOptions.Confirm`, `IsOfficialRegistry`, `FetchRegistryKeys`) with strict first-party anti-spoofing to `internal/plugin/manager.go`, CLI, Admin GraphQL, and Web Console.
- [x] 5.3 Add `Registry.IsOfficialSigned`, emit `PluginProvenance` / `PluginTrustState` / `OfficialSigned` on `manifest.LibrarySummary`, and enforce signed-official-only plugins on Apple (`apple-ui`, `apple`) and Android (`android-ui`) mobile surfaces.
