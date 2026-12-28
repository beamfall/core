# Native Plugin Audit Stack (CORE-5167)

Tracking: CORE-5167 (native plugin ecosystem audit stack: Lanes A, B, and C integrated in core).

## Why

The native `.bfp` / WASM plugin architecture (ADR-0231, ADR-0241) requires end-to-end
composition-root wiring across `internal/app`, `internal/plugin`, `internal/identify`,
`internal/scan`, `internal/subtitlesearch`, `internal/webhook`, and `internal/graph` so that
hot-reloaded addons, custom metadata providers, batch parsers/scorers, Reveal-filtered lifecycle
events, and `.bfp` skin packs operate without restarts, wire-contract changes, or schema migrations.

## What Changes

- Repin `plugin-sdk` to `v0.7.15` and align the closed rendering-capability vocabulary
  (`internal/plugin/rendering_capability.go` and `contracts/rendering-capabilities/v1/vocabulary.json`)
  with `config-duration`, `config-geo`, `field-duration`, and `field-geo`.
- Wire `wasmCustomMetadataSource` onto `identify.Service.SetCustomMetadataSource` with
  library-scoped context and typed `store.MediaField` conversion (including date parsing and
  validation).
- Wire dynamic library-scoped batch scorer (`wasmMatchScorer` implementing
  `identify.ContextualMatchScorer` and `identify.BatchMatchScorer`) via
  `identify.Service.SetDynamicScorerLookup`, replacing boot-time `registerWASMIdentifyScorers`.
- Wire dynamic library-scoped batch parser (`wasmScanParser` implementing
  `scan.DirectoryFilenameParser` via `ParseFilenameBatch` with bounded timeouts and fallback on
  empty/error) via `scan.SetDynamicParserLookup`.
- Wire live hot-reload registries for subtitle providers (`wireLiveSubtitleSearch` with `"wasm-"`
  prefix) and webhook formatters (`webhook.Manager.SetDynamicFormatters` with `"wasm-"` prefix)
  inside `wasmHotReloader.ApplyStagedPlugins` without disturbing built-in/static providers.
- Wire the bounded `wasmEventQueue` and `wasmOutboxEventSource` for all 7 `AllowedBFPEvents`
  (including `NotifyLibraryScanned` on scan completion), replacing raw `wasmEventDispatcher` in
  `watchedObservers` with deterministic shutdown ordering (`cancel -> events exit -> bounded drain`).
- Wire `graph.Handler.SetPluginSkinSource` to `activeBFPSkinEntries` for ADR-0231 Schema v3 `.bfp`
  skin packs.

## Non-goals

- Zero Jellyfin format support or compatibility plugin additions.
- Zero wire-contract changes (`tools/wire-contract/`, `internal/conformance/wire-contract-*`).
- Zero database schema or migration changes (`internal/store/migrate/`).
