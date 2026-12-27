## 1. SDK Vocabulary Alignment

- [x] 1.1 Add `config-duration`, `config-geo`, `field-duration`, and `field-geo` to `internal/plugin/rendering_capability.go`, `internal/plugin/rendering_capability_test.go`, and `contracts/rendering-capabilities/v1/vocabulary.json`
- [x] 1.2 Verify `TestRenderingCapability` passes

## 2. Composition-Root Wiring

- [x] 2.1 Implement `wasmCustomMetadataSource` and wire `identifyService.SetCustomMetadataSource`
- [x] 2.2 Implement `wasmMatchScorer` (`ContextualMatchScorer`, `BatchMatchScorer`) and wire `identifyService.SetDynamicScorerLookup` (removing `registerWASMIdentifyScorers`)
- [x] 2.3 Implement library-scoped `wasmScanParser` (`scan.DirectoryFilenameParser` via `ParseFilenameBatch`) and wire `scan.SetDynamicParserLookup`
- [x] 2.4 Wire live `"wasm-"` subtitle provider registry (`wireLiveSubtitleSearch`) and webhook formatter registry (`SetDynamicFormatters`) into `wasmHotReloader.ApplyStagedPlugins`
- [x] 2.5 Wire bounded `wasmEventQueue`, `wasmOutboxEventSource`, `NotifyLibraryScanned`, and ordered `App.Run` shutdown
- [x] 2.6 Wire `graphHandler.SetPluginSkinSource` to `activeBFPSkinEntries`
- [x] 2.7 Add integration tests in `internal/app/wasm_bridge_test.go` covering batch parser, batch scorer, custom metadata conversion, and hot-reload registry isolation

## 3. Verification

- [x] 3.1 Confirm empty diff under `tools/wire-contract/`, `internal/conformance/wire-contract-*`, and `internal/store/migrate/`
- [x] 3.2 Run `gofmt -l`, `go vet`, `golangci-lint`, focused Go tests, `go build ./cmd/beamfall`, and `openspec validate --all --strict`
