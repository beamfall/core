## ADDED Requirements

### Requirement: Unified plugin registry and promoted Integration Host mutation seams

`internal/app` SHALL pass the full `plugins` registry to `pluginConfigWithDefaults` and
`buildIntegrationManager` while keeping `autoIdentifier` and `identifyService` on
`executablePlugins`.

#### Scenario: Integration Host mutation seams are wired under causation containment

- **WHEN** `integrationHostDeps` is built
- **THEN** it wires `Deps.Jobs`, `Deps.Ingest`, and `Deps.FileMut` alongside `Causation: cap`
- **AND** `Host.EnqueueJob` (bounded payload and valid plugin job kind), `Host.RequestIngest` (visible library roots only, unrevealed), and `Host.RequestFileMutation` (allowlisted `op`, traversal/NUL rejection, visible media only, queued as `plugin.file_mutation`) operate under ADR-0125 causation containment

#### Scenario: Promoted mutation seams fail closed without a causation token

- **WHEN** a granted worker invokes `Host.EnqueueJob`, `Host.RequestIngest`, or
  `Host.RequestFileMutation` without a valid server-issued causation token
- **THEN** the Host rejects the call before enqueueing any job or reading store state

### Requirement: Pluggable subtitle search and lyrics resolution

`internal/subtitlesearch` SHALL provide `ProviderRegistry` and `LooksLikeSubtitle` (SRT, WebVTT,
ASS/SSA), and `internal/config` SHALL validate `--subtitle-search-providers` against
`RegisterSubtitleProvider` / `SubtitleSearchProviderRegistered`. `internal/lyrics` SHALL expose
`Provider` and `Resolver`, wired into `internal/graph` (`SetLyricsProviders`) and fed from
`app.Hooks.LyricsProviders`, including the active `karaoke.Parser.TimedLyrics` adapter.

#### Scenario: Custom subtitle provider and karaoke lyrics adapter resolve through Core seams

- **WHEN** an operator registers a custom subtitle provider slug and a plugin contributes a
  `lyrics.Provider` (such as `TimedLyrics`)
- **THEN** config validation admits the provider and `mediaLyrics` returns synced lines from the
  contributed provider before falling back to built-in resolvers

### Requirement: Pluggable webhook formatters, push backends, analyzers, ingest, and AI label-map jobs

`internal/webhook` SHALL support custom `Formatter` implementations registered via
`FormatterRegistry` while binding request delivery to the endpoint's validated URL and enforcing
no direct writer authority, and `internal/app/push.go` SHALL accept additional `PushBackendHook`
transports while preserving minimized `push.Payload`.

#### Scenario: Analyzer, ingest and embedding contributions are gated on active bundles

- **WHEN** a plugin contributes to `internal/skipdetect`, `internal/genassets`, or `internal/app`
- **THEN** they accept pluggable `SegmentDetector`, `ImageAnalyzer`, `SonicAnalyzer`, `PostScanHook`, `DownloadSourceHook`, and `EmbeddingProviderHook` contributions gated on active plugin bundles

#### Scenario: Governed label-map job is registered

- **WHEN** the app registers jobs
- **THEN** it registers the governed `ai.label_map` job executing `LabelInferenceRunner` into `ApplyLabelMaps`

#### Scenario: Governed ai.label_map job promotes matching tags for active plugins only

- **WHEN** `LabelMapHandler` runs for a visible unrevealed Media item and an active plugin bundle
- **THEN** it invokes the configured `LabelInferenceRunner` and applies surviving labels via
  `ApplyLabelMaps`, failing closed on inactive bundles or restricted Media
