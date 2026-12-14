# Plan: CORE-0691 (`AUDITFIX-WIRE-COORDINATED-RELEASE`) — Nested-Kind and Recursive Input Metadata in a Coordinated Wire Release

- **Ticket:** `CORE-0691` (`AUDITFIX-WIRE-COORDINATED-RELEASE`)
- **Wire Version Transition:** `client-core-wire` `3.49.0` -> `3.50.0` (additive minor release)
- **Producer Artifact:** `internal/conformance/wire-contract-v3.50.0.json`
- **Registry Pin:** `contracts/registry.json` (`client-core-wire`: `version = "3.50.0"`, `activeArtifactVersion = "3.50.0"`, `artifact = "internal/conformance/wire-contract-v3.50.0.json"`)

## 1. Problem Statement

Audit of the nested result shape reflection (`internal/graphshape`), nested schema / recursive input declarations (`internal/graph/nested_schema.go`, `internal/graph/entity_filters_schema.go`, `internal/graph/graph_arguments.go`), strict request validation (`internal/graph/declared_shape.go`), and wire-contract tooling (`tools/wire-contract`) surfaced the following gaps:

1. **Marshaled-only fields & `WireShaper` (`cbeb47d8c` + reflection edge cases):**
   - `PluginInfo` (`plugins`) emits `libraryDefaults` via `MarshalJSON` for restricted plugins; `graphshape.WireShaper` publishes `pluginInfoJSON` so `nested-schema*.json` and `wire-contract*.json` expose `plugins.libraryDefaults { Icon, Restricted }`.
   - `internal/graphshape/shape.go` needed edge-case hardening for `Shape(nil)`, non-struct `WireShaper`s, double-pointer `WireShape()` returns, recursive named slices/maps, embedded struct pointer cycles, `encoding/json` field-shadowing dominance (fixing duplicate `mediaClass` and `year` emitted on `searchresult.items` from embedded `SourceItem`), and `Elem.Nullable` propagation for nilable slice/map elements (`[]*T`, `[][]T`, `map[string]map[...]`, `map[string][]T`) without breaking unnamed slice recursion (`PathPickerInfo.entries[].children[]`).
2. **Recursive and `map` input metadata & strict request validation:**
   - `internal/graph/declared_shape.go` (`validateDeclaredInput`) lacked a `case "map":` branch, allowing undeclared nested keys inside `map`-valued inputs such as `sourceItems(fieldFilters: {score: {gte: 1, bogus: 2}})` to bypass strict validation.
   - `NestedArgument` lacked `Recursive` / `RecursiveUp` metadata, so recursive input objects (`SmartRuleGroup` -> `conditions[]` -> `group` -> `SmartRuleGroup`) in `saveHomeConfig`, `saveDefaultHomeTemplate`, and `previewHomeShelf` were left as untyped `object` leaves instead of publishing and enforcing their recursive input structure.
   - `fieldArgumentRegistry` in `internal/graph/graph_arguments.go` misclassified `transitionGroup.slideItems` as `object` instead of `list` of `string`, and left `setNavOverride` (`hiddenNodeIDs`, `layoutSectionOverrides`, `nodeLabelOverrides`, `nodeOrder`) without element/field metadata.
   - `TestFieldArgumentRegistryCoversResolverReads` only checked `Kind` and `Optional` rather than full `NestedArgument` equality against `fieldArguments`.
3. **Artifact freshness & compatibility:**
   - `cbeb47d8c` intentionally deferred golden regeneration and contract publication; live outputs diverged from `wire-contract-v3.49.0.json`, requiring regeneration of `nested-schema*.json`, `wire-contract.json`, `wire-contract-appstore.json`, `field-inventory.json`, and an additive minor publication `wire-contract-v3.50.0.json`.

## 2. Inventory of Affected Queries, Mutations, and Inputs

### Wire-contract (`NestedSchema()` / `wire-contract-v3.50.0.json`) changes vs `3.49.0`

| Field | Kind | Exact Metadata Correction | Compatibility |
|---|---|---|---|
| `plugins` | query (`[]PluginInfo`) | Adds `libraryDefaults` (`Icon`, `Restricted`) via `WireShaper`; sets `mediaClassLabels.elem.nullable = true` | Additive minor |
| `searchresult` | query (`SearchResultResponse`) | Deduplicates shadowed `mediaClass` and `year` on `items` / `items.elem` to match `encoding/json` | Additive minor |
| `savehomeconfig` | mutation (`HomeConfigInfo`) | Publishes `config` argument schema including recursive `SmartRuleGroup` (`conditions[].group` with `recursive: true`) | Additive minor |
| `savedefaulthometemplate` | mutation (`HomeConfigInfo`) | Publishes `config` argument schema including recursive `SmartRuleGroup` (`conditions[].group` with `recursive: true`) | Additive minor |
| `previewhomeshelf` | query (`HomeShelfPreviewInfo`) | Publishes `shelf` argument schema including recursive `SmartRuleGroup` (`conditions[].group` with `recursive: true`) + `limit` | Additive minor |
| `libraryitems` | query (`LibraryItemsResponse`) | Sets `facets.groupings[].browseLabels.elem.nullable = true` (nilable `LocaleString` map element) | Additive minor |
| `manifest`, `navigationmanifest` | query (`NavigationManifestResponse`) | Sets `elem.nullable = true` on `LocaleString` map elements inside `filterOptions` / labels | Additive minor |
| `navoverride`, `navoverridehistory`, `resetnavoverride`, `restorenavoverride`, `setnavoverride` | query/mutation (`NavOverrideInfo`) | Sets `nodeLabelOverrides.elem.nullable = true` (`map[string]map[string]string`) | Additive minor |

### Runtime-only strict validation & `fieldArgumentRegistry` updates (no breaking wire shape change)

- `sourceitems` / `ambientqueue` (`fieldFilters`): `validateDeclaredInput` now enforces `case "map":` element schemas (`union` of `scalar` or `{gte, lte}`).
- `savehomeconfig`, `savedefaulthometemplate`, `previewhomeshelf`: `validateDeclaredInput` now validates recursive `SmartRuleGroup` (`group` resolved via `RecursiveUp`) and rejects undeclared nested rule keys.
- `transitiongroup`: `slideItems` corrected in `fieldArgumentRegistry` from `object` to `list` of `string`.
- `setnavoverride`: `hiddenNodeIDs`, `nodeOrder` (`list` of `string`), `layoutSectionOverrides` (`map` of `{hiddenSectionIDs, sectionOrder}`), `nodeLabelOverrides` (`map` of `map` of `string`).

## 3. Compatibility & Fail-Closed Guarantees

- **Old/New Wire Compatibility (`3.49.0` -> `3.50.0`):** Verified via `tools/wire-contract` `ValidateVersionTransition` against `wire-contract-v3.0.0.json` and `wire-contract-v3.49.0.json`. All changes are strictly additive; breaking transitions (changing `kind`, removing fields, removing `recursive: true`, or removing enum values) continue to fail minor transitions and require a major (`4.0.0`) bump.
- **Unknown Field/Argument Fail-Closed Behavior:** `validateDeclaredArguments`, `validateDeclaredInput` (including `object`, `list`, `map`, `union`, and `recursive`), and `validateDeclaredSelections` reject any undeclared argument, input field, or non-`Open`/non-`Recursive`/non-`map` nested selection with `INVALID` before dispatch, preserving existing `legacyNativeArguments` and `legacyNativeSelections` allowances (`CORE-4262`).
- **Domain Neutrality:** All additions use core platform vocabulary (`plugins.libraryDefaults`, `HomeConfig`, `SmartRuleGroup`, `SearchResultItem`) with zero domain vocabulary leakage.

## 4. Consumers & Coordinated Consumer Re-Vendor Plan

Per `contracts/registry.json` (`client-core-wire`) and `script/consumer-pin-obligations.json`, the declared consumers are:
- `beamfall-web` (embedded in this repository under `internal/web/app/` plus standalone repo if mirrored)
- `beamfall-apple` (including `beamfall-apple-ui` / `BeamfallKit`)
- `beamfall-android` (including `beamfall-android-ui`)
- `beamfall-windows`
- Workspace registry (`BEAMFALL_WORKSPACE_ROOT/contracts/registry.json`)

### Coordinated Release Steps

1. **Core (this change):**
   - Land `internal/graphshape`, `internal/graph`, `tools/wire-contract`, regenerated `internal/conformance/testdata/*` & `tools/wire-contract/testdata/*`, `internal/conformance/wire-contract-v3.50.0.json`, `internal/conformance/wire-contract-artifacts.sha256`, and `contracts/registry.json` (`3.50.0`).
2. **Consumer Re-Vendor (cross-repo, post-Core / coordinated window):**
   - `beamfall-apple` (`apple-ui-wire-contract-pin`): copy `tools/wire-contract/testdata/wire-contract.json` to `Tests/BeamfallKitTests/Resources/wire-contract.json`, update its `client-core-wire` pin in the workspace registry to `3.50.0`, and run `WireContractConformanceTests.testLiveCoreContractMatchesPin`.
   - `beamfall-android`: update vendored wire contract / pin to `3.50.0` and run its wire-contract conformance tests.
   - `beamfall-web` / `beamfall-windows`: update `client-core-wire` pin to `3.50.0` in the workspace registry and verify client corpus / conformance checks against `3.50.0`.
   - Workspace `contracts/registry.json`: update `client-core-wire` `version` / `activeArtifactVersion` and consumer `pinnedVersion` entries to `3.50.0`, then run `crossrepo-conformance.sh` and `consumer-pin-freshness.py --all`.
3. **No major bump required:** Because `3.50.0` is an additive minor transition from `3.49.0`, existing `3.x` consumers remain compatible within the `3.x` major line while re-pinning to `3.50.0`.
