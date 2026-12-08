# Dynamic Addon Scoped Config, `.bfp`/`wazero` WASM Runtime & Core-Only Mode

Status: in-progress.

## Why

With dynamic catalog/sideload inventory management in place (Cycle 1), modularizing Beamfall Core into a domain-agnostic kernel requires:
1. **Scoped configuration & live reload (Wave 3B)**: plugins need `server`, `library`, and `profile` configuration overrides with precedence resolution, schema validation (`min`/`max`/`pattern`/`maxLength`/`visibleWhen`), live `ConfigChangeBus` propagation, GraphQL read/write support, and rich Web Console controls.
2. **Packaged `.bfp` addons & sandboxed `wazero` WASM execution (Wave 4)**: dynamic plugins need to ship pure-data bundles alongside optional sandboxes of compiled Go WASI modules executing filename parsing, match scoring, synchronous actions, and custom webhook formatting with strict memory, timeout, and output budgets and zero host OS/FS/network exposure.
3. **Core-only kernel boot & additive declarative surfaces (Wave 5)**: operators must be able to boot Core with zero compiled first-party domain plugins (`--core-only` / `BEAMFALL_CORE_ONLY`), forward `SectionSpec` presentation hints and `Surfaces` on `manifest.LibrarySummary`, and export compiled bundles as standalone JSON/BFP addons.
4. **Non-official plugin servers & mobile signed-official-only enforcement (Wave 6)**: self-hosted `beamfall plugin-server` and `AddonManager` must support third-party/community plugin servers (including `/keys.json` discovery, community author keys, and explicitly confirmed unsigned installs), while `manifest.LibrarySummary` emits loader-owned plugin standing (`pluginProvenance`, `pluginTrustState`, `officialSigned`) so mobile surfaces allow only verified signed official plugins.

## What Changes

- Re-export new `plugin-sdk` config & surface types/helpers in `internal/plugin/aliases.go` and implement `internal/plugin/config_resolver.go` + `ConfigChangeBus`.
- Add scoped plugin config persistence (`server`, `library`, `profile`) in `internal/store/console_config.go` with zero SQL schema migrations, plus `pluginConfig` and scoped `setPluginConfig` GraphQL resolvers and Web Console UI.
- Implement deterministic ZIP `.bfp` archive packaging/verification in `internal/plugin/bfp.go`, integrate `.bfp` into `Inventory`/`AddonManager` (`ActiveWASMModules()`), build `internal/plugin/wasmrt` (`wazero` WASI sandbox), wire WASM hooks into `internal/app`, and add `beamfall plugin pack` and `beamfall plugin export-builtin` CLI commands.
- Add `Config.CoreOnly` (`--core-only` / `BEAMFALL_CORE_ONLY`), guard empty-plugin server boot in `internal/app/app.go`, and forward `SectionSpec` hints & `Surfaces` on `internal/manifest/manifest.go`.
- Support non-official plugin servers (`pluginserver` `AllowThirdParty`, `AddonManager` `AuthorKeys` / `AllowUnsigned` / `Confirm` / `/keys.json` discovery with strict first-party anti-spoofing, CLI flags, GraphQL fields, Web Console badges & confirmation) and emit `LibrarySummary` standing (`PluginProvenance`, `PluginTrustState`, `OfficialSigned`) enforced on Apple & Android mobile surfaces.

## Non-goals

- Breaking any existing wire contract or compiled-plugin default when `--core-only` is unset.
- Editing applied SQL migrations or hand-editing conformance goldens.

## Acceptance evidence

- Offline tests pass with `-race` for `internal/config`, `internal/plugin`, `internal/plugin/wasmrt` (including compiled `wasip1/wasm` + `.bfp` + `pluginserver` E2E for official and non-official IDs and hostile timeout/tamper tests), `internal/pluginserver`, and `internal/producer`.
- Offline Go AST/vocab/App Store/destructive-audit verification and web parity/ceiling/i18n verification pass.
- Apple (`OfficialPluginRegistryTests`, `MobileLiveTVTests`) and Android (`StoreSurfacePolicyTest`) tests updated for signed-official-only mobile enforcement.

## Rollback

Revert the commits on `feat/dynamic-addon-system` in `core`, `apple-ui`, `apple`, and `android-ui`.
