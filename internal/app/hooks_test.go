package app

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/apptest/plugintest"
	"github.com/beamfall/core/internal/config"
	"github.com/beamfall/core/internal/genassets"
	"github.com/beamfall/core/internal/lyrics"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/skipdetect"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/webhook"
	scrobble "github.com/beamfall/plugin-sdk/scrobble"
)

func TestNewRejectsMultipleHooksBeforeStoreInitialization(t *testing.T) {
	t.Parallel()
	dataDir := filepath.Join(t.TempDir(), "not-created")
	cfg := config.Default()
	cfg.DataDir = dataDir
	if _, err := New(t.Context(), cfg, nil, nil, Hooks{}, Hooks{}); err == nil || !strings.Contains(err.Error(), "at most one Hooks") {
		t.Fatalf("New error = %v, want Hooks cardinality error", err)
	}
	if _, err := os.Stat(dataDir); !os.IsNotExist(err) {
		t.Fatalf("invalid Hooks initialized data dir: %v", err)
	}
}

type countingEnrichmentProvider struct{}

func (countingEnrichmentProvider) Available() bool           { return false }
func (countingEnrichmentProvider) Kind() store.EmbeddingKind { return "test" }
func (countingEnrichmentProvider) EmbedQuery(context.Context, string) ([]float32, error) {
	return nil, nil
}
func (countingEnrichmentProvider) EmbedDocument(context.Context, string) ([]float32, error) {
	return nil, nil
}

func TestNewConstructsEnrichmentProviderOnce(t *testing.T) {
	t.Parallel()
	calls := 0
	hooks := Hooks{EnrichmentProvider: func(bool) EnrichmentProvider {
		calls++
		return countingEnrichmentProvider{}
	}}
	app, err := New(t.Context(), testConfig(t), nil, nil, hooks)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if calls != 1 {
		t.Fatalf("enrichment provider constructions = %d, want 1", calls)
	}
}

type hookScrobbleAdapter struct{ service scrobble.Service }

func (a hookScrobbleAdapter) Service() scrobble.Service                     { return a.service }
func (hookScrobbleAdapter) Class() scrobble.MediaClass                      { return "video" }
func (hookScrobbleAdapter) IdentitySchemes() []string                       { return []string{"test"} }
func (hookScrobbleAdapter) DeclaredEndpoints() []string                     { return nil }
func (hookScrobbleAdapter) Submit(context.Context, scrobble.Scrobble) error { return nil }

func TestKnownInactiveScrobbleServiceIsIgnoredWithoutMaskingUnknown(t *testing.T) {
	t.Parallel()
	cfg := migratedTestConfig(t)
	st, err := store.Open(t.Context(), cfg.DataDir, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	registry := map[scrobble.Service]scrobble.AdapterFactory{
		"active": func(scrobble.Doer, scrobble.AdapterConfig, scrobble.SecretSource) (scrobble.Adapter, error) {
			return hookScrobbleAdapter{service: "active"}, nil
		},
		"inactive": func(scrobble.Doer, scrobble.AdapterConfig, scrobble.SecretSource) (scrobble.Adapter, error) {
			return inactiveScrobbleAdapter{service: "inactive"}, nil
		},
	}
	configPath := filepath.Join(cfg.DataDir, "scrobble-adapters.json")
	if err := os.WriteFile(configPath, []byte(`{"adapters":[{"service":"active"},{"service":"inactive"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	dispatcher, err := buildScrobbleDispatcherWithRegistryAndInactive(cfg, st, nil, newScrobbleHTTPClient(), registry, map[scrobble.Service]bool{"inactive": true})
	if err != nil {
		t.Fatal(err)
	}
	descriptors := dispatcher.AdapterDescriptors()
	if len(descriptors) != 1 || descriptors[0].Service != "active" {
		t.Fatalf("adapter descriptors = %+v, want only active", descriptors)
	}
	if err := os.WriteFile(configPath, []byte(`{"adapters":[{"service":"unknown"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := buildScrobbleDispatcherWithRegistryAndInactive(cfg, st, nil, newScrobbleHTTPClient(), registry, map[scrobble.Service]bool{"inactive": true}); err == nil || !strings.Contains(err.Error(), "unknown service") {
		t.Fatalf("unknown service error = %v", err)
	}
}

func TestHookPluginActiveChecksRegistry(t *testing.T) {
	t.Parallel()
	bundle := plugintest.Compatible(plugin.Bundle{
		ID:          "active-plug",
		Version:     "1.0.0",
		DisplayName: plugin.L("Active"),
		MediaLabel:  plugin.L("Item"),
		Layouts:     []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
	})
	registry, err := plugin.NewBuiltinRegistry([]plugin.Bundle{bundle})
	if err != nil {
		t.Fatal(err)
	}
	if !hookPluginActive(registry, "") {
		t.Fatal("empty pluginID should be active")
	}
	if !hookPluginActive(registry, "active-plug") {
		t.Fatal("active bundle reported inactive")
	}
	if hookPluginActive(registry, "inactive-plug") {
		t.Fatal("inactive pluginID reported active")
	}
	if !hookPluginActive(nil, "") || hookPluginActive(nil, "active-plug") {
		t.Fatal("nil registry gating incorrect")
	}
}

type hookStubWebhookFormatter struct{ format webhook.Format }

func (f hookStubWebhookFormatter) Format() webhook.Format { return f.format }
func (hookStubWebhookFormatter) Render(webhook.Endpoint, webhook.Notification) (webhook.RenderedRequest, error) {
	return webhook.RenderedRequest{Body: []byte(`{}`)}, nil
}

type hookStubLyricsProvider struct{}

func (hookStubLyricsProvider) ResolveLyrics(context.Context, string, string) (lyrics.Document, string, bool) {
	return lyrics.Document{}, "", false
}

type hookStubImageAnalyzer struct{}

func (hookStubImageAnalyzer) AnalyzeImage(context.Context, string) (genassets.ImageEnrich, error) {
	return genassets.ImageEnrich{Version: 1, Flat: true}, nil
}

type hookStubSonicAnalyzer struct{}

func (hookStubSonicAnalyzer) Kind() store.EmbeddingKind { return "sonic-test" }
func (hookStubSonicAnalyzer) Analyze(context.Context, []float32, int, int) ([]float32, error) {
	return []float32{0.5}, nil
}

type hookStubSkipDetector struct{}

func (hookStubSkipDetector) Method() string { return "custom-skip" }
func (hookStubSkipDetector) Detect(context.Context, store.Media, string) ([]skipdetect.SegmentProposal, error) {
	return nil, nil
}

func TestAppNewWiresPluggableHooks(t *testing.T) {
	t.Parallel()
	imageCalls := 0
	sonicCalls := 0
	inactiveEmbedCalls := 0

	hooks := Hooks{
		WebhookFormatters: []WebhookFormatterHook{{Formatter: hookStubWebhookFormatter{format: "custom-fmt"}}},
		LyricsProviders:   []LyricsProviderHook{{Provider: hookStubLyricsProvider{}}},
		ImageAnalyzers: []ImageAnalyzerHook{{New: func(config.Config, *slog.Logger) (genassets.ImageAnalyzer, error) {
			imageCalls++
			return hookStubImageAnalyzer{}, nil
		}}},
		SonicAnalyzers: []SonicAnalyzerHook{{New: func(config.Config, *slog.Logger) (genassets.SonicAnalyzer, error) {
			sonicCalls++
			return hookStubSonicAnalyzer{}, nil
		}}},
		SkipDetectors: []SkipDetectorHook{{Detector: hookStubSkipDetector{}}},
		EmbeddingProviders: []EmbeddingProviderHook{{
			PluginID: "unloaded-plugin",
			New: func(bool) EnrichmentProvider {
				inactiveEmbedCalls++
				return countingEnrichmentProvider{}
			},
		}},
		PostScanHooks: []PostScanHook{{Run: func(context.Context, *store.Store, store.Job, *slog.Logger) error {
			return nil
		}}},
	}

	app, err := New(t.Context(), migratedTestConfig(t), nil, nil, hooks)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	if imageCalls != 1 {
		t.Fatalf("imageCalls = %d, want 1", imageCalls)
	}
	if sonicCalls != 1 {
		t.Fatalf("sonicCalls = %d, want 1", sonicCalls)
	}
	if inactiveEmbedCalls != 0 {
		t.Fatalf("inactiveEmbedCalls = %d, want 0", inactiveEmbedCalls)
	}
	if !slices.Contains(app.webhook.Formats(), webhook.Format("custom-fmt")) {
		t.Fatalf("webhook formats = %v, want custom-fmt", app.webhook.Formats())
	}
}
