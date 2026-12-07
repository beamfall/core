# Maximize Core Pluggability

Tracking: Phase 2B (maximize Core modularity and plugin-driven seams).

## Why

Several Core subsystems currently hard-code single implementations or leave verified Integration Host mutation seams dormant (`Jobs`, `Ingest`, `FileMut`), while `internal/app` still splits registry configuration/worker discovery across `executablePlugins` and `plugins`. Promoting every remaining Core seam behind narrow consumer-side interfaces and `app.Hooks` makes Core maximally modular without weakening Reveal isolation, SSRF confinement, payload minimization, or ADR-0125 causation containment.

## What Changes

- Unify `internal/app` scraper default config (`pluginConfigWithDefaults`) and `buildIntegrationManager` on the full post-override `plugins` registry while keeping `autoIdentifier` and `identifyService` pinned to `executablePlugins`.
- Wire `Deps.Jobs`, `Deps.Ingest`, and `Deps.FileMut` in `internal/app/integration_worker.go` behind `CausationCap` containment (validated plugin job enqueue, unrevealed library ingest scan trigger, and allowlisted audited file-mutation enqueue).
- Make subtitle search (`internal/subtitlesearch`, `internal/config`, `internal/app`) and lyrics (`internal/lyrics`, `internal/graph`, `cmd/beamfall` karaoke `TimedLyrics` adapter) registry/provider-driven.
- Make webhook formatting (`internal/webhook`, `internal/graph`, `internal/app`) and push backends (`internal/app/push.go`) extensible via `FormatterRegistry` and `PushBackendHook` while preserving URL binding and push payload minimization.
- Make skip detectors (`internal/skipdetect`), image analyzers and sonic analyzers (`internal/genassets`), post-scan hooks, download sources (`qbittorrent.Source`), and semantic embedding providers pluggable via `app.Hooks`, and register the governed `ai.label_map` job driving `LocalInferenceRuntime` into `ApplyLabelMaps`.

## Non-goals

- Direct plugin filesystem write access bypassing managed file operations (`io.Writer` / `*os.File` on exported plugin seams).
- Bypassing `CausationCap`, unrevealed `LibraryFilter` containment, or SSRF egress approval on any promoted hook.
