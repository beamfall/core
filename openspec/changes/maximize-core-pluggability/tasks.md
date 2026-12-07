## 1. Unified Registry & Promoted Integration Host Seams

- [x] 1.1 Unify `pluginConfigWithDefaults` and `buildIntegrationManager` on `plugins` while keeping `autoIdentifier` and `identifyService` on `executablePlugins`
- [x] 1.2 Implement `integrationJobEnqueuer`, `integrationIngestRequester`, and `integrationFileMutationRequester` in `internal/app/integration_worker.go` and update `integration_worker_test.go`

## 2. Pluggable Subtitle Search & Lyrics

- [x] 2.1 Add `ProviderRegistry`, `ProviderRegistration`, `ProviderFactory`, and `LooksLikeSubtitle` in `internal/subtitlesearch` + dynamic `RegisterSubtitleProvider` in `internal/config`
- [x] 2.2 Wire custom subtitle providers in `internal/app/subtitle_search.go` and add unit tests
- [x] 2.3 Add `lyrics.Provider` / `lyrics.Resolver`, `graph.Handler.SetLyricsProviders`, and `karaoke.Parser.TimedLyrics` adapter in `cmd/beamfall/hooks_shared.go`

## 3. Pluggable Webhooks & Push

- [x] 3.1 Add `RenderedRequest`, `Formatter`, and `FormatterRegistry` in `internal/webhook` (no direct writers, URL-bound) and expose custom formats in `internal/graph/graph_webhooks.go`
- [x] 3.2 Wire `WebhookFormatterHook` and `PushBackendHook` into `internal/app/webhooks.go` and `internal/app/push.go` with tests

## 4. Pluggable Analyzers, Scan/Download/Embedding Hooks, & AI Label Map Job

- [x] 4.1 Add `SegmentDetector` / `AddSegmentDetectors` in `internal/skipdetect` and `ImageAnalyzer` / `SetImageAnalyzer` in `internal/genassets`
- [x] 4.2 Add new hook structs/fields to `internal/app/hooks.go` and wire them cleanly in `internal/app/app.go` and `internal/app/skipdetect_jobs.go` with tests
- [x] 4.3 Implement governed `ai.label_map` job (`LabelMapHandler` + `LabelInferenceRunner` + `LocalInferenceRuntime`) in `internal/app/labelmap.go` and register in `app.go`

## 5. Audit & CI Verification

- [ ] 5.1 Run static audits (`gofmt`, unused imports, vocab/literal/hooks/writer conformance) and pass CI (`gate`, `race`, `race-promoted`, `gate-aggregate`) with zero failure annotations
