# Evidence: CORE-0691 (`AUDITFIX-WIRE-COORDINATED-RELEASE`) — Nested-Kind and Recursive Input Metadata

- **Ticket:** `CORE-0691` (`AUDITFIX-WIRE-COORDINATED-RELEASE`)
- **Branch / Base:** `claude/core-0691` on `origin/main` (`a214f76e4`) + cherry-picked `WireShaper` slice (`cbeb47d8c`)
- **Plan:** `docs/plans/plan-AUDITFIX-WIRE-COORDINATED-RELEASE.md`
- **Wire Version Decision:** Additive minor bump from `3.49.0` to **`3.50.0`** (`internal/conformance/wire-contract-v3.50.0.json`, pinned in `contracts/registry.json` and `internal/conformance/wire-contract-artifacts.sha256`).

## 1. Core Changes Verified

1. **`internal/graphshape/shape.go` & `internal/graphshape/shape_test.go`**
   - Hardened `Shape(nil)` handling, non-struct `WireShaper` support, and pointer-unwrapped `WireShaper` cycle guards.
   - Preserved `Open` when a `WireShaper` also implements `json.Marshaler` (`PluginInfo`) while keeping non-marshaling `WireShaper`s closed.
   - Added cycle detection for recursive named slice/map types (`type R []R`, `type M map[string]M`) without triggering premature recursion on unnamed slices (`PathPickerInfo.entries[].children[]`).
   - Added `Nullable` propagation on `Elem` for nilable slice/map elements (`[]*T`, `[][]T`, `map[string]map[...]`, `map[string][]T`).
   - Implemented `encoding/json` breadth-first embedded-struct field dominance (eliminating duplicate `mediaClass` and `year` fields on `searchresult.items` from embedded `SourceItem`, and guarding against embedded pointer cycles).
2. **`internal/graph/nested_schema.go`, `internal/graph/graph_arguments.go`, `internal/graph/declared_shape.go`, `internal/graph/nested_schema_test.go`, `internal/graph/declared_shape_test.go`, `internal/graph/graph_arguments_reads_test.go`**
   - Added `Recursive` and `RecursiveUp` (`json:"-"`) to `NestedArgument`, extended `checkArgumentNodes` to validate argument kinds, sorted `Prefixes`/`Enum`, and recursive ancestor targets.
   - Published recursive `SmartRuleGroup` input schemas (`conditions[].group` with `recursive: true`) for `savehomeconfig`, `savedefaulthometemplate`, and `previewhomeshelf` in `fieldArguments` and wired `fieldArgumentRegistry` to them.
   - Added `case "map":` and recursive ancestor resolution to `validateDeclaredInput` in `internal/graph/declared_shape.go` so `map`-valued inputs (`sourceItems.fieldFilters`) and recursive `SmartRuleGroup` inputs fail closed with `INVALID` on undeclared keys.
   - Corrected `transitiongroup.slideItems` in `fieldArgumentRegistry` from `object` to `list` of `string`, added nested metadata for `setnavoverride`, and tightened `TestFieldArgumentRegistryCoversResolverReads` to assert `reflect.DeepEqual` against `fieldArguments`.
3. **`tools/wire-contract/contract/compatibility_test.go` & `internal/conformance/wire_contract_compat_test.go`**
   - Added `TestGeneratorDeterminism` verifying byte-identical JSON output across repeated `Build("")`, `Build("3.50.0")`, and `BuildFieldInventory()` calls.
   - Added `TestCompatibilityMatrixNestedAndRecursiveMetadata` and `TestWireContractCompatibilityMatrixWithPublishedHistory` verifying `3.48.0`/`3.49.0 -> 3.50.0` additive compatibility and fail-closed major-bump rejection for breaking kind/recursive/field/enum changes.
4. **Generated Goldens, Published Artifact & Registry**
   - Regenerated `internal/conformance/testdata/nested-schema.json`, `internal/conformance/testdata/nested-schema-appstore.json`, `internal/conformance/testdata/wire-contract-appstore.json`, `tools/wire-contract/testdata/wire-contract.json`, and `tools/wire-contract/testdata/field-inventory.json` via `make regen-wire-goldens`.
   - Published `internal/conformance/wire-contract-v3.50.0.json` via `make publish-wire-contract VERSION=3.50.0`, recorded SHA-256 `c02859db5b60229d7212e4dea79c59304beaa14f6015d0bd79998081d5e2f4dc` in `internal/conformance/wire-contract-artifacts.sha256`, and updated `contracts/registry.json` (`client-core-wire` -> `3.50.0`).

## 2. Commands Run and Results

| Command | Result |
|---|---|
| `gofmt -l internal/graphshape internal/graph tools/wire-contract internal/conformance` | Pass (no output, exit 0) |
| `go vet ./internal/graphshape/... ./internal/graph/... ./tools/wire-contract/... ./internal/conformance/...` | Pass (exit 0) |
| `python3 script/check-contract-registry.py` | Pass (`contract registry ok: 19 boundaries`) |
| `go test -count=1 ./internal/graphshape/... ./tools/wire-contract/...` | Pass (`graphshape` 0.159s; `wire-contract` 0.256s; `artifactsign` 0.106s; `sign-artifact` 0.110s; `contract` 0.321s) |
| `go test -count=1 ./internal/graph/...` | Pass (53.788s) |
| `go test -count=1 ./internal/conformance -run 'TestNestedSchema\|TestWireContract\|TestFieldInventory\|TestSchemaManifest'` | Pass (1.044s) |
| `go test -count=1 -tags beamfall_appstore ./internal/conformance -run 'TestNestedSchema\|TestWireContract\|TestFieldInventory\|TestSchemaManifest'` | Pass (0.834s) |

## 3. Remaining Cross-Repo Consumer Re-Vendor Steps

Core changes and `3.50.0` artifacts are complete in this worktree. Before or alongside landing to `main` under the coordinated release window:

1. **`beamfall-apple` / `beamfall-apple-ui` (`apple-ui-wire-contract-pin`):** Copy `tools/wire-contract/testdata/wire-contract.json` to `Tests/BeamfallKitTests/Resources/wire-contract.json`, update its `client-core-wire` pin to `3.50.0`, and run `WireContractConformanceTests.testLiveCoreContractMatchesPin`.
2. **`beamfall-android` / `beamfall-android-ui`:** Refresh vendored wire-contract artifacts / pin to `3.50.0` and run the Android wire-contract conformance suite.
3. **`beamfall-web` & `beamfall-windows`:** Update `client-core-wire` pins to `3.50.0` and run their contract/type conformance checks (embedded web corpus already passes `TestWebClientDocumentsUseOnlyDeclaredShape` in Core).
4. **Workspace contract registry (`BEAMFALL_WORKSPACE_ROOT/contracts/registry.json`):** Update `client-core-wire` active version and consumer `pinnedVersion` records to `3.50.0`, then run `script/consumer-pin-freshness.py --all` and `script/crossrepo-conformance.sh` at the workspace level.
