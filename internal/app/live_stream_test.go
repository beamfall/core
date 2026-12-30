package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/livesource"
	"github.com/beamfall/core/internal/playback"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/proxytee"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	"github.com/beamfall/core/internal/streamtoken"
)

type runtimeLiveProvider struct {
	lineup  []plugin.LiveSource
	resolve func(context.Context, string) (plugin.LiveOrigin, error)
}

func (p runtimeLiveProvider) Lineup(context.Context) ([]plugin.LiveSource, error) {
	return append([]plugin.LiveSource(nil), p.lineup...), nil
}

func (runtimeLiveProvider) Schedule(context.Context, plugin.ScheduleWindow) ([]plugin.ScheduleSlot, error) {
	return nil, nil
}

func (p runtimeLiveProvider) Resolve(ctx context.Context, locator string) (plugin.LiveOrigin, error) {
	return p.resolve(ctx, locator)
}

func liveRuntimeAuthorizeViewer(req *http.Request) {
	req.Header.Set("X-Beamfall-Session", "session-default")
	req.Header.Set("X-Beamfall-Device", "device-tv")
	req.Header.Set("X-Beamfall-Device-Secret", "dev-tv-secret")
}

func liveRuntimeAuthorizeManager(req *http.Request) {
	req.Header.Set("X-Beamfall-Session", "session-manager")
	req.Header.Set("X-Beamfall-Device", "device-mac")
	req.Header.Set("X-Beamfall-Device-Secret", "dev-manager-secret")
}

func liveRuntimeTSPacket(canary string) string {
	packet := bytes.Repeat([]byte{0xff}, 188)
	// One payload-only MPEG-TS packet on PID 0x0100, continuity counter zero.
	copy(packet[:4], []byte{0x47, 0x01, 0x00, 0x10})
	copy(packet[4:], []byte(canary))
	return string(packet)
}

func livePlaybackRequest(t *testing.T, app *App, mediaID store.MediaID, authorize func(*http.Request)) (*httptest.ResponseRecorder, playback.InfoResponse) {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"mediaID": string(mediaID),
		"capabilityProfile": map[string]any{
			"client":       "core-3775-test",
			"containers":   []string{"mp4", "mpegts"},
			"directCodecs": []string{"h264", "aac"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/playback-info", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	if authorize != nil {
		authorize(req)
	}
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	var info playback.InfoResponse
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil {
			t.Fatalf("decode playback response: %v: %s", err, rec.Body.String())
		}
	}
	return rec, info
}

// TestLiveReadV1EndToEndProxiesOrigin is the activation proof required by the
// CORE-243 policy. It uses the production composition from normalized catalog
// row to provider Resolve, hardened origin fetch and a live tuner session
// (ADR-0244 D4), and proves nothing about the origin reaches the wire, logs
// or disk.
func TestLiveReadV1EndToEndProxiesOrigin(t *testing.T) {
	const (
		feature     = "live-read-v1"
		pluginID    = "live-provider-canary"
		locator     = "opaque-live-locator-canary"
		headerValue = "Bearer live-origin-header-canary"
		originPath  = "/live-origin-path-canary"
	)
	body := liveRuntimeTSPacket("LIVE-ORIGIN-BYTES-NOT-ARCHIVED")

	var logs lockedBuffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	previousDefault := slog.Default()
	slog.SetDefault(logger)
	t.Cleanup(func() { slog.SetDefault(previousDefault) })

	previousScrape := newScrapeEngine
	newScrapeEngine = func(opts ...scrape.Option) *scrape.Engine {
		return scrape.New(append([]scrape.Option{scrape.WithInsecureLoopback()}, opts...)...)
	}
	t.Cleanup(func() { newScrapeEngine = previousScrape })

	var (
		originMu      sync.Mutex
		originHeaders []string
	)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originMu.Lock()
		originHeaders = append(originHeaders, r.Header.Get("Authorization"))
		originMu.Unlock()
		if r.URL.Path != originPath {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "video/mp2t")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(origin.Close)
	originURL := origin.URL + originPath + "?opaque=origin-query-canary"

	var (
		resolveMu        sync.Mutex
		resolvedLocators []string
	)
	provider := runtimeLiveProvider{resolve: func(_ context.Context, got string) (plugin.LiveOrigin, error) {
		resolveMu.Lock()
		resolvedLocators = append(resolvedLocators, got)
		resolveMu.Unlock()
		return plugin.LiveOrigin{
			URL:     originURL,
			Headers: []plugin.OriginHeader{{Name: "Authorization", Value: headerValue}},
		}, nil
	}}
	bundle := testBundle(pluginID)
	bundle.FeatureEligibility = append(bundle.FeatureEligibility, plugin.FeatureLiveSource)
	cfg := migratedTestConfig(t)
	cfg.SeedDevelopmentData = true
	beamfall, err := New(t.Context(), cfg, logger, []plugin.Bundle{bundle}, Hooks{
		LiveSourceProviders: map[string]LiveSourceProviderFactory{
			pluginID: func(store.LibraryID) (plugin.LiveSourceProvider, error) { return provider, nil },
		},
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = beamfall.Close() })

	library, err := beamfall.store.CreateLibrary(t.Context(), "Live", false, pluginID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	window := livesource.RollingWindow(time.Now().UTC())
	if _, err := beamfall.store.ReplaceLiveLineup(t.Context(), library.ID, []livesource.Source{{
		Key: "source-one", Title: "One", Locator: locator, MaxTunes: 2,
	}}, nil, window); err != nil {
		t.Fatal(err)
	}
	sources, err := beamfall.store.LiveSources(t.Context(), store.LibraryFilter{AllLibraries: true}, library.ID)
	if err != nil || len(sources) != 1 {
		t.Fatalf("live sources = %+v, %v", sources, err)
	}
	mediaID := sources[0].MediaID

	// The feature follows the wired composition: a live-source provider, the
	// live tuner and its route, and FFmpeg resolving on PATH (CORE-4128).
	_, ffmpegErr := exec.LookPath("ffmpeg")
	if got := liveRuntimeHealthAdvertises(t, beamfall, feature); got != (ffmpegErr == nil) {
		t.Fatalf("/health advertises %s = %v, want %v (ffmpeg on PATH: %v)", feature, got, ffmpegErr == nil, ffmpegErr == nil)
	}
	libraries := liveRuntimeLiveLibraries(t, beamfall, liveRuntimeAuthorizeViewer)
	if !strings.Contains(libraries, `"id":"`+string(library.ID)+`"`) || !strings.Contains(libraries, `"title":"Live"`) {
		t.Fatalf("liveLibraries = %s, want the Live Library", libraries)
	}
	for _, secret := range []string{pluginID, locator, "pluginID", "plugin"} {
		if strings.Contains(libraries, secret) {
			t.Fatalf("liveLibraries leaked %q: %s", secret, libraries)
		}
	}

	for role, authorize := range map[string]func(*http.Request){
		"viewer":  liveRuntimeAuthorizeViewer,
		"manager": liveRuntimeAuthorizeManager,
	} {
		t.Run(role, func(t *testing.T) {
			rec, info := livePlaybackRequest(t, beamfall, mediaID, authorize)
			if rec.Code != http.StatusOK || len(info.Streams) != 1 ||
				(info.Decision != playback.DecisionTranscode && info.Decision != playback.DecisionDirectStream) {
				t.Fatalf("playback = %d %s / %+v", rec.Code, rec.Body.String(), info)
			}
			// Live plays through the live tuner (ADR-0244 D4: shared session,
			// no tee), never the proxy passthrough.
			stream := info.Streams[0]
			if !strings.HasPrefix(stream.URL, "/api/media/live/"+stream.Token+"/") || !strings.HasSuffix(stream.URL, "/index.m3u8") {
				t.Fatalf("live URL = %q", stream.URL)
			}
			for _, wire := range []string{rec.Body.String(), stream.Token} {
				if strings.Contains(wire, originURL) {
					t.Fatalf("origin URL reached client: %s", wire)
				}
				if strings.Contains(wire, locator) {
					t.Fatalf("locator reached client: %s", wire)
				}
				for _, secret := range []string{pluginID, headerValue, "origin-query-canary"} {
					if strings.Contains(wire, secret) {
						t.Fatalf("wire leaked %q: %s", secret, wire)
					}
				}
			}
			if parts := strings.Split(stream.Token, "."); len(parts) != 0 {
				if raw, decodeErr := base64.RawURLEncoding.DecodeString(parts[0]); decodeErr == nil {
					for _, secret := range []string{pluginID, locator, originURL, headerValue} {
						if strings.Contains(string(raw), secret) {
							t.Fatalf("decoded token leaked %q: %s", secret, raw)
						}
					}
				}
			}
		})
	}

	unauth, _ := livePlaybackRequest(t, beamfall, mediaID, nil)
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated playback = %d, want 401", unauth.Code)
	}
	resolveMu.Lock()
	gotLocators := append([]string(nil), resolvedLocators...)
	resolveMu.Unlock()
	// The first play tunes; a later one joins the shared session, or tunes
	// again if the short origin already ended. Every tune resolves the one
	// locator and sends the origin header exactly once.
	if len(gotLocators) == 0 {
		t.Fatal("provider never resolved the locator")
	}
	for _, got := range gotLocators {
		if got != locator {
			t.Fatalf("provider locators = %q", gotLocators)
		}
	}
	originMu.Lock()
	gotHeaders := append([]string(nil), originHeaders...)
	originMu.Unlock()
	if len(gotHeaders) != len(gotLocators) {
		t.Fatalf("origin requests = %d, tunes = %d", len(gotHeaders), len(gotLocators))
	}
	for _, got := range gotHeaders {
		if got != headerValue {
			t.Fatalf("origin Authorization headers = %q", gotHeaders)
		}
	}

	for _, secret := range []string{originURL, headerValue, body} {
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("logs leaked %q: %s", secret, logs.String())
		}
	}
	dataRoot, err := os.OpenRoot(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dataRoot.Close() })
	var persistedFiles []string
	if err := fs.WalkDir(dataRoot.FS(), ".", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() {
			return walkErr
		}
		persistedFiles = append(persistedFiles, path)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, relative := range persistedFiles {
		file, err := dataRoot.Open(relative)
		if err != nil {
			t.Fatal(err)
		}
		raw, readErr := io.ReadAll(file)
		closeErr := file.Close()
		if readErr != nil || closeErr != nil {
			t.Fatal(errors.Join(readErr, closeErr))
		}
		for _, forbidden := range []string{originURL, headerValue, body} {
			if bytes.Contains(raw, []byte(forbidden)) {
				t.Fatalf("persisted file %s contains %q", relative, forbidden)
			}
		}
	}
}

// TestLiveReadWithoutProviderIsNotAdvertised composes a live-source bundle
// with no provider factory, the App Store build's shape: /health never
// advertises live-read-v1 and liveLibraries lists nothing, even for a
// Library with a normalized lineup (CORE-4128).
func TestLiveReadWithoutProviderIsNotAdvertised(t *testing.T) {
	t.Parallel()
	const pluginID = "live-provider-absent"
	bundle := testBundle(pluginID)
	bundle.FeatureEligibility = append(bundle.FeatureEligibility, plugin.FeatureLiveSource)
	cfg := migratedTestConfig(t)
	cfg.SeedDevelopmentData = true
	beamfall, err := New(t.Context(), cfg, slog.New(slog.DiscardHandler), []plugin.Bundle{bundle}, Hooks{})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = beamfall.Close() })
	library, err := beamfall.store.CreateLibrary(t.Context(), "Live", false, pluginID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := beamfall.store.ReplaceLiveLineup(t.Context(), library.ID, []livesource.Source{{
		Key: "source-one", Title: "One", Locator: "absent/one", MaxTunes: 1,
	}}, nil, livesource.RollingWindow(time.Now().UTC())); err != nil {
		t.Fatal(err)
	}
	if liveRuntimeHealthAdvertises(t, beamfall, "live-read-v1") {
		t.Fatal("/health advertises live-read-v1 with no live-source provider")
	}
	if got := liveRuntimeLiveLibraries(t, beamfall, liveRuntimeAuthorizeViewer); got != `[]` {
		t.Fatalf("liveLibraries = %s, want [] with no live-source provider", got)
	}
}

func liveRuntimeHealthAdvertises(t *testing.T, app *App, feature string) bool {
	t.Helper()
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	var health struct {
		Features []string `json:"features"`
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("/health = %d %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &health); err != nil {
		t.Fatalf("decode /health: %v: %s", err, rec.Body.String())
	}
	return slices.Contains(health.Features, feature)
}

// liveRuntimeLiveLibraries returns the raw liveLibraries JSON a session reads.
func liveRuntimeLiveLibraries(t *testing.T, app *App, authorize func(*http.Request)) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/graphql", strings.NewReader(`{"query":"{ liveLibraries { id title } }"}`))
	req.Header.Set("Content-Type", "application/json")
	authorize(req)
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	var resp struct {
		Data struct {
			LiveLibraries json.RawMessage `json:"liveLibraries"`
		} `json:"data"`
		Errors []json.RawMessage `json:"errors"`
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("liveLibraries = %d %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || len(resp.Errors) != 0 {
		t.Fatalf("liveLibraries = %s (%v)", rec.Body.String(), err)
	}
	return string(resp.Data.LiveLibraries)
}

type liveRegistrarFixture struct {
	registrar liveStreamRegistrar
	store     *store.Store
	tee       *proxytee.Service
	libraryID store.LibraryID
	mediaID   store.MediaID
}

func newLiveRegistrarFixture(t *testing.T, restricted bool, resolve func(context.Context, string) (plugin.LiveOrigin, error)) liveRegistrarFixture {
	t.Helper()
	ctx := t.Context()
	st := storetest.Open(t)
	bundle := testBundle("live-runtime-fixture")
	bundle.FeatureEligibility = append(bundle.FeatureEligibility, plugin.FeatureLiveSource)
	registry, err := plugin.NewRegistry([]plugin.Bundle{bundle})
	if err != nil {
		t.Fatal(err)
	}
	provider := runtimeLiveProvider{resolve: resolve}
	providers := liveGuideProviders{
		st: st, registry: registry,
		factories: map[string]LiveSourceProviderFactory{
			"live-runtime-fixture": func(store.LibraryID) (plugin.LiveSourceProvider, error) { return provider, nil },
		},
	}
	library, err := st.CreateLibrary(ctx, "Live Fixture", restricted, "live-runtime-fixture", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ReplaceLiveLineup(ctx, library.ID, []livesource.Source{{
		Key: "one", Title: "One", Locator: "fixture/one", MaxTunes: 1,
	}}, nil, livesource.RollingWindow(time.Now().UTC())); err != nil {
		t.Fatal(err)
	}
	sources, err := st.LiveSources(ctx, store.LibraryFilter{AllLibraries: true, Revealed: true}, library.ID)
	if err != nil || len(sources) != 1 {
		t.Fatalf("sources = %+v, %v", sources, err)
	}
	tokens := streamtoken.NewService([]byte("test-live-runtime-token-key"), time.Now)
	tee, err := proxytee.New(st, auth.NewService(st), tokens, scrape.New(), filepath.Join(t.TempDir(), "proxy-archive"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tee.Close() })
	return liveRegistrarFixture{
		registrar: liveStreamRegistrar{providers: providers, tee: tee},
		store:     st, tee: tee, libraryID: library.ID, mediaID: sources[0].MediaID,
	}
}

func TestLiveReadV1HiddenLibraryAndLockedChildNeverResolve(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		restricted bool
		filter     func(liveRegistrarFixture) store.LibraryFilter
		prepare    func(*testing.T, liveRegistrarFixture)
	}{
		{
			name: "hidden library", restricted: true,
			filter: func(f liveRegistrarFixture) store.LibraryFilter {
				return store.LibraryFilter{AllowedIDs: []store.LibraryID{f.libraryID}, PlaybackGate: true}
			},
		},
		{
			name: "locked child",
			prepare: func(t *testing.T, f liveRegistrarFixture) {
				if err := f.store.SetMediaFields(t.Context(), f.mediaID, []store.MediaField{{
					Name: "certification", Type: store.EntityFieldText, Text: "high",
				}}); err != nil {
					t.Fatal(err)
				}
			},
			filter: func(f liveRegistrarFixture) store.LibraryFilter {
				return store.LibraryFilter{
					AllowedIDs: []store.LibraryID{f.libraryID}, PlaybackGate: true,
					Certification: []store.CertificationConstraint{{
						PluginID: "live-runtime-fixture", Allowed: []string{"low"}, Locked: true,
					}},
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			f := newLiveRegistrarFixture(t, tc.restricted, func(context.Context, string) (plugin.LiveOrigin, error) {
				calls++
				return plugin.LiveOrigin{URL: "https://origin.example.test/live"}, nil
			})
			// Establish an authorized registration first. The hostile hidden or
			// locked request below must neither resolve again nor retire it.
			if _, err := f.registrar.RegisterLiveStream(t.Context(), playback.LiveStreamRequest{
				MediaID: f.mediaID, LibraryID: f.libraryID,
				Filter: store.LibraryFilter{AllLibraries: true, Revealed: true, PlaybackGate: true},
			}); err != nil || !f.tee.Registered(f.mediaID) {
				t.Fatalf("authorized registration = %v, registered=%v", err, f.tee.Registered(f.mediaID))
			}
			if tc.prepare != nil {
				tc.prepare(t, f)
			}
			_, err := f.registrar.RegisterLiveStream(t.Context(), playback.LiveStreamRequest{
				MediaID: f.mediaID, LibraryID: f.libraryID, Filter: tc.filter(f),
			})
			if !errors.Is(err, store.ErrLiveSourceNotFound) {
				t.Fatalf("registration error = %v, want hidden not found", err)
			}
			if calls != 1 || !f.tee.Registered(f.mediaID) {
				t.Fatalf("hidden source resolved %d times, registered=%v", calls, f.tee.Registered(f.mediaID))
			}
		})
	}
}

func TestLiveReadV1UnknownSourceIsProviderNeutral(t *testing.T) {
	t.Parallel()
	const secret = "provider-locator-origin-secret.example"
	f := newLiveRegistrarFixture(t, false, func(context.Context, string) (plugin.LiveOrigin, error) {
		return plugin.LiveOrigin{}, errors.New(secret)
	})
	_, err := f.registrar.RegisterLiveStream(t.Context(), playback.LiveStreamRequest{
		MediaID: f.mediaID, LibraryID: f.libraryID,
		Filter: store.LibraryFilter{AllowedIDs: []store.LibraryID{f.libraryID}, PlaybackGate: true},
	})
	if !errors.Is(err, errLiveStreamUnavailable) || strings.Contains(err.Error(), secret) || f.tee.Registered(f.mediaID) {
		t.Fatalf("unknown source = %v, registered=%v", err, f.tee.Registered(f.mediaID))
	}
}

func TestLiveReadV1CancellationReachesProvider(t *testing.T) {
	t.Parallel()
	entered := make(chan struct{})
	f := newLiveRegistrarFixture(t, false, func(ctx context.Context, _ string) (plugin.LiveOrigin, error) {
		close(entered)
		<-ctx.Done()
		return plugin.LiveOrigin{}, ctx.Err()
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := f.registrar.RegisterLiveStream(ctx, playback.LiveStreamRequest{
			MediaID: f.mediaID, LibraryID: f.libraryID,
			Filter: store.LibraryFilter{AllowedIDs: []store.LibraryID{f.libraryID}, PlaybackGate: true},
		})
		done <- err
	}()
	<-entered
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled resolve = %v", err)
	}
}
