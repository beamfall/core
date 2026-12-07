# Composable Plugin Extensions

Tracking: Phase 2A (composable plugin ecosystem — plugins hosting bounded sub-plugins).

## Why

First- and third-party Integration Workers need to declare typed, bounded extension slots
(`extensionPoints`) that child plugins can implement (`extends`), without weakening process
isolation, Reveal boundaries, high-risk permission approval, or ADR-0125 causation containment.

## What Changes

- Extend `internal/plugin.PackageManifest` with `ExtensionPointSpec`, `ExtensionBindingSpec`,
  `ExtensionResourceSpec`, `ExtensionPoints`, and `Extends`, plus fail-closed `ValidatePackageManifest`
  and `ValidatePackageExtensions` checks (depth-1 composition, semver range, interface validity,
  permission/resource ceilings, cycle/self-extension rejection, and child slot caps).
- Add `ActivityPluginExtensionInvoke` and `ActivityPluginExtensionBind` audit constants in
  `internal/store/activity.go`.
- Extend `internal/integrationhost` with Core-brokered `"extensions-v1"` capability negotiation,
  `extension-list` / `extension-invoke` / `handle-extension` / `extension-result` UDS RPC,
  `Host.ListExtensions` and `Host.InvokeExtension` with causation admission and pre-dispatch
  audit, `LocalExtensionBroker` (depth-1, cycle guard, slot caps, payload/timeout/concurrency
  limits), and `AttenuatedGrantSource` (intersecting declared/approved permissions and Reveal
  `store.LibraryFilter` across parent and child).
- Wire extension validation, `LocalExtensionBroker`, `Deps.Extensions`, and child
  `AttenuatedGrantSource` into `internal/app/integration_worker.go` and
  `internal/app/integration_worker_lifecycle.go`.

## Non-goals

- Multi-level nesting beyond depth 1 (parents hosting parents or children hosting sub-plugins).
- Direct plugin-to-plugin IPC bypassing the Core Integration Host API socket.
