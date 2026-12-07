# Self-hostable plugin server, multi-registry catalog/revocation consumer, and Console worker control plane

Tracking: Wave 2B (open-source plugin server & flexible plugin ecosystem).

## Why

Operators running Beamfall Core need to host their own signed plugin registries (for private, LAN,
or community plugin catalogs) without depending on any proprietary cloud service, point Core's
catalog and revocation consumers at any trusted registry URL, and manage installed Integration
Plugin workers (status, high-risk permission approvals, update-source pinning, updates, and
disabling) directly from the Console UI.

## What Changes

- Add leaf package `internal/pluginserver` (Go stdlib + `github.com/beamfall/plugin-sdk/catalogindex`
  only) implementing a hardened, self-hostable HTTP plugin registry server with atomic hot-reload,
  strict Schema 2 catalog verification, signed monotonic revocation list verification, rollback and
  equivocation guards, `os.OpenRoot`-confined SHA-256-verified artifact delivery, countersigned
  `.sig.json` sidecars, `ETag`/`304`, `GET`/`HEAD` method enforcement, query-string rejection, and
  `/healthz` + `/readyz` probes.
- Add `beamfall plugin-server` CLI subcommand in `cmd/beamfall` with `SIGHUP` hot-reload and
  graceful shutdown.
- Allow `"pluginserver": {}` in `internal/conformance/arch_test.go` and document it in
  `docs/architecture/ARCHITECTURE.md`.
- Extend `internal/plugin.CatalogConsumer` with `NewCatalogConsumerForURL`, `URL()`, and
  `CheckAll(ctx)` for multi-registry support while preserving `NewCatalogConsumer` and `Check`.
- Add `internal/plugin.RevocationConsumer` and `ParseAndVerifyRevocationList` matching the signed
  monotonic revocation list wire contract with atomic offline caching and rollback protection.
- Add an Advanced Integration Worker control-plane panel to Console `Plugins.tsx` wired to
  `pluginWorker`, `approvePluginPermission`, `setPluginUpdateSource`, and `runPluginLifecycleAction`,
  with localized strings across all five locales and unit tests in `Plugins.test.tsx`.

## Non-goals

- No database migrations or proprietary entitlement/billing logic.
- Composable plugin-hosted sub-plugin extension points are scoped to the follow-up Wave 2C change.
