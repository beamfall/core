## 1. Package Manifest Extension Contracts

- [x] 1.1 Add `ExtensionPointSpec`, `ExtensionBindingSpec`, `ExtensionResourceSpec`, and extension bounds to `internal/plugin/package.go`
- [x] 1.2 Extend `ValidatePackageManifest` and implement `ValidatePackageExtensions` with unit tests in `internal/plugin/package_test.go`

## 2. Activity Audit & Integration Host Composable Runtime

- [x] 2.1 Add `ActivityPluginExtensionInvoke` and `ActivityPluginExtensionBind` to `internal/store/activity.go`
- [x] 2.2 Implement `CapabilityExtensionsV1`, `ExtensionBroker`, `LocalExtensionBroker`, `AttenuatedGrantSource`, UDS RPC (`extension-list`, `extension-invoke`, `handle-extension`, `extension-result`), `Supervisor.HandleExtension`, and `Host.{ListExtensions,InvokeExtension}` in `internal/integrationhost/`
- [x] 2.3 Add end-to-end UDS, attenuation, depth-1, cycle, cap, causation, and audit tests in `internal/integrationhost/extensions_test.go`

## 3. Composition Root Wiring & Verification

- [x] 3.1 Wire extension validation, `LocalExtensionBroker`, and `AttenuatedGrantSource` into `internal/app/integration_worker.go` and `internal/app/integration_worker_lifecycle.go` with tests in `internal/app/integration_worker_test.go`
- [ ] 3.2 Verify CI `gate`, `race`, `race-promoted`, and `gate-aggregate` pass with zero failure annotations
