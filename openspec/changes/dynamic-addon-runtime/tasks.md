## 1. Specification

- [x] 1.1 Commit `dynamic-addon-runtime` proposal and delta spec in `core`.

## 2. Wave 3B — Scoped Config & Live Reload

- [ ] 2.1 Re-export new SDK config/surface contracts and implement `internal/plugin/config_resolver.go` + `ConfigChangeBus`.
- [ ] 2.2 Implement scoped persistence in `internal/store/console_config.go`, GraphQL `pluginConfig` + scoped `setPluginConfig`, and Web Console scoped/conditional config controls.

## 3. Wave 4 — `.bfp` Packaging, `wazero` Runtime & CLI

- [ ] 3.1 Implement `.bfp` packaging/validation (`internal/plugin/bfp.go`) and integrate into `Inventory`, `AddonManager`, and GraphQL sideload decoding.
- [ ] 3.2 Implement sandboxed `wazero` WASI runtime (`internal/plugin/wasmrt`) with E2E compiled-WASM + `.bfp` + `pluginserver` and security isolation tests.
- [ ] 3.3 Wire `wasmrt.Host` hooks into `internal/app` and add `beamfall plugin pack` / `export-builtin` commands.

## 4. Wave 5 — Core-Only Kernel & Surface Forwarding

- [ ] 4.1 Add `Config.CoreOnly` (`--core-only` / `BEAMFALL_CORE_ONLY`), guard empty-plugin boot in `internal/app`, and forward `SectionSpec` hints & `Surfaces` in `internal/manifest`.
