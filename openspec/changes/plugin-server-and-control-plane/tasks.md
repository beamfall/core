## 1. Architecture & Self-Hostable Plugin Server

- [x] 1.1 Allow `"pluginserver": {}` in `internal/conformance/arch_test.go` and document it in `docs/architecture/ARCHITECTURE.md`
- [x] 1.2 Implement `internal/pluginserver/server.go` and `-race` tests in `internal/pluginserver/server_test.go`
- [x] 1.3 Add `beamfall plugin-server` CLI subcommand in `cmd/beamfall/plugin_server.go`, `cmd/beamfall/plugin_server_test.go`, and `cmd/beamfall/main.go`

## 2. Multi-Registry Catalog & Revocation Consumers

- [x] 2.1 Extend `internal/plugin/catalog.go` with `NewCatalogConsumerForURL`, `URL()`, and `CheckAll(ctx)`
- [x] 2.2 Implement `internal/plugin/revocations.go` (`ParseAndVerifyRevocationList`, `RevocationConsumer`)
- [x] 2.3 Add tests in `internal/plugin/catalog_test.go` and `internal/plugin/revocations_test.go`

## 3. Console Integration Worker Control Plane

- [x] 3.1 Add localized worker control-plane strings across all 5 locales in `internal/web/app/src/strings/plugins.ts` and refresh `strings.test.ts` digests
- [x] 3.2 Add on-demand Advanced `PluginWorkerPanel` in `internal/web/app/src/areas/console/sections/Plugins.tsx`
- [x] 3.3 Add tests in `internal/web/app/src/areas/console/sections/Plugins.test.tsx`

## 4. Verification

- [ ] 4.1 Verify CI `gate`, `web-app`, `race`, `race-promoted`, and `gate-aggregate` pass with zero failure annotations
