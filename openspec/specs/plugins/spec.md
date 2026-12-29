# plugins Specification

## Purpose

Define how Core integrates native plugins with rendering, library-scoped metadata, scanning, event delivery, and skins while respecting profile access and plugin lifecycle changes.

## Requirements

### Requirement: Rendering capability vocabulary covers plugin-sdk v0.7.15 field types

`internal/plugin/rendering_capability.go` and `contracts/rendering-capabilities/v1/vocabulary.json`
SHALL include the closed discriminator IDs `config-duration`, `config-geo`, `field-duration`, and
`field-geo`, and `UsedRenderingCapabilities` SHALL derive them from matching `Bundle` field types.

#### Scenario: Mechanically derived vocabulary matches closed discriminators

- **WHEN** `TestRenderingCapabilityVocabularyCoversClosedDiscriminators` and
  `TestRenderingCapabilityTier1ArtifactPinsCore` run
- **THEN** the runtime vocabulary, derived `Bundle` usage set, and Tier-1 JSON artifact match
  identically

### Requirement: Composition root wires dynamic library-scoped WASM plugin seams

`internal/app` SHALL wire `wasmCustomMetadataSource`, `wasmDynamicScorerLookup`, and
`wasmDynamicParserLookup` so metadata search/fetch, batch candidate scoring, and flat-directory
batch filename parsing invoke the WASM host with `libraryID` scoping and fail closed to existing
fallbacks on error.

#### Scenario: Batch parser and scorer propagate libraryID in a single host call

- **WHEN** `wasmScanParser.ParseDirectory` or `wasmMatchScorer.ScoreBatch` runs for multiple items
- **THEN** the host receives `parse_filename_batch` or `score_candidate_batch` once with the
  item's `libraryID` propagated via `wasmrt.WithLibraryID` and the explicit `libraryID` argument

#### Scenario: Custom metadata fetch validates and converts typed fields

- **WHEN** `wasmCustomMetadataSource.FetchMetadata` receives `CatalogMetadataField` entries
- **THEN** `text`, `url`, `number`, `flag`, and valid `date` values convert to `store.MediaField`
- **AND** invalid date fields and unsupported field types are skipped without failing the fetch

### Requirement: Hot reload updates WASM subtitle and webhook registries without disturbing built-ins

`wasmHotReloader.ApplyStagedPlugins` SHALL replace dynamic subtitle providers and webhook
formatters under the `"wasm-"` prefix via `subtitlesearch.Service.SetDynamicProviders` and
`webhook.Manager.SetDynamicFormatters`.

#### Scenario: Enabling and disabling a WASM addon preserves built-in providers

- **WHEN** a `.bfp` addon declaring `subtitle` and `webhook` is applied or deactivated
- **THEN** its `"wasm-"` entries appear or disappear immediately
- **AND** built-in subtitle providers and non-`wasm-` webhook formatters remain untouched

### Requirement: Bounded WASM event queue and .bfp skin source are wired in App

`internal/app` SHALL route `watchedObservers`, outbox events, and library scan completion
notifications through `wasmEventQueue` and `wasmOutboxEventSource` with bounded shutdown drain
(cancel event source, wait for exit, stop queue with deadline), and SHALL wire
`graph.Handler.SetPluginSkinSource` to `activeBFPSkinEntries` (ADR-0231 Schema v3).

#### Scenario: App shutdown drains event queue after event source exits

- **WHEN** `App.Run` shuts down
- **THEN** `eventsCtx` cancels, `wasmOutboxEventSource.Run` exits before `wasmEventQueue.Stop` runs,
  and all worker goroutines finish within the bounded deadline
