package app

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	podcasts "github.com/beamfall/plugin-podcasts"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/playback"
	"github.com/beamfall/core/internal/playerspec"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
)

// playerSpecEpisode boots the app with the podcasts plugin compiled in and
// imports one audio episode into a podcasts Library.
func playerSpecEpisode(t *testing.T, hooks ...Hooks) (*App, store.MediaID) {
	t.Helper()
	ctx := t.Context()
	cfg := testConfig(t)
	cfg.SeedDevelopmentData = true
	beamfall, err := New(ctx, cfg, nil, []plugin.Bundle{podcasts.Bundle()}, hooks...)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() {
		if err := beamfall.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	library, err := beamfall.store.CreateLibrary(ctx, "Podcasts", false, "podcasts", "profile-default")
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}
	path := filepath.Join(t.TempDir(), "episode.mp3")
	if err := os.WriteFile(path, []byte("episode-audio-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	media, _, err := beamfall.store.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: library.ID, Path: path, Title: "Episode", Container: "mp3", Codec: "mp3",
		Class: store.MediaClassAudio, ContentFingerprint: "fp-core-3884", DurationSecondsHint: 1800,
	})
	if err != nil {
		t.Fatalf("ImportMediaFile: %v", err)
	}
	return beamfall, media.ID
}

func authorizePlayerSpecManager(req *http.Request) {
	req.Header.Set("X-Beamfall-Session", "session-manager")
	req.Header.Set("X-Beamfall-Device", "device-mac")
	req.Header.Set("X-Beamfall-Device-Secret", "dev-manager-secret")
}

func playerSpecFromPlaybackInfo(t *testing.T, beamfall *App, mediaID store.MediaID) playerspec.ResolvedPlayerSpec {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"mediaID": string(mediaID),
		"capabilityProfile": map[string]any{
			"client":       "core-3884-test",
			"containers":   []string{"mp3"},
			"directCodecs": []string{"mp3"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/playback-info", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	authorizePlayerSpecManager(req)
	rec := httptest.NewRecorder()
	beamfall.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("playback-info HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var info playback.InfoResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	return info.PlayerSpec
}

// TestPlaybackInfoResolvesThePodcastsPluginSpec covers CORE-3884's first
// criterion: with the podcasts plugin compiled in, an episode resolves through
// POST /api/playback-info to the plugin's own spec with a stable digest.
func TestPlaybackInfoResolvesThePodcastsPluginSpec(t *testing.T) {
	beamfall, mediaID := playerSpecEpisode(t)
	first := playerSpecFromPlaybackInfo(t, beamfall, mediaID)
	if first.Ref.PluginID != "podcasts" || first.Ref.SpecID != "episode" || first.Ref.PluginVersion == "" {
		t.Fatalf("ref = %+v, want the podcasts plugin's episode spec", first.Ref)
	}
	if first.Inputs.Horizontal != "skip-interval-scrubber" {
		t.Fatalf("inputs.horizontal = %q, want the plugin's skip-interval-scrubber", first.Inputs.Horizontal)
	}
	if first.Ref.Digest == "" || first.Ref.Digest != playerspec.Digest(first) {
		t.Fatalf("digest = %q, want %q", first.Ref.Digest, playerspec.Digest(first))
	}
	if second := playerSpecFromPlaybackInfo(t, beamfall, mediaID); second.Ref != first.Ref {
		t.Fatalf("second ref = %+v, want the same %+v", second.Ref, first.Ref)
	}
}

// TestPlaybackInfoRevokedPluginFallsBackToThePreset covers the Revoked half
// of CORE-3884's first criterion (ADR-0246 §4.1): the same plugin installed
// with Revoked standing no longer shapes the player.
func TestPlaybackInfoRevokedPluginFallsBackToThePreset(t *testing.T) {
	revoked, err := plugin.NewInventoryRegistry([]plugin.Bundle{podcasts.Bundle()}, nil, map[plugin.ID]plugin.PluginStanding{
		"podcasts": {Provenance: plugin.ProvenanceThirdParty, TrustState: plugin.PluginRevoked},
	})
	if err != nil {
		t.Fatalf("NewInventoryRegistry: %v", err)
	}
	prev := newPlayerSpecSource
	newPlayerSpecSource = func(st playerSpecPluginStore, _ *plugin.Registry) playback.PlayerSpecSource {
		return prev(st, revoked)
	}
	t.Cleanup(func() { newPlayerSpecSource = prev })

	beamfall, mediaID := playerSpecEpisode(t)
	spec := playerSpecFromPlaybackInfo(t, beamfall, mediaID)
	if spec.Ref.PluginID != "" || spec.Ref.SpecID == "" || spec.Ref.SpecID == "episode" || spec.Inputs.Horizontal == "skip-interval-scrubber" {
		t.Fatalf("ref = %+v inputs %+v, want a stream-shape preset", spec.Ref, spec.Inputs)
	}
}

// TestOfflinePackManifestCarriesThePodcastsPluginSpec covers CORE-3884's
// second criterion: a pack built with manifestPlayerSpec resolves through the
// same source, so its manifest names the plugin's spec without a user layer.
func TestOfflinePackManifestCarriesThePodcastsPluginSpec(t *testing.T) {
	beamfall, mediaID := playerSpecEpisode(t, Hooks{OfflinePackAttestationVerifier: acceptingAttestation{}})
	want := playerSpecFromPlaybackInfo(t, beamfall, mediaID)

	deviceKey, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	query, err := json.Marshal(map[string]any{
		"query": "mutation { createOfflinePack { id state } }",
		"variables": map[string]any{
			"targetKind": "media", "targetRef": string(mediaID), "manifestPlayerSpec": true,
			"devicePublicKey":   base64.RawURLEncoding.EncodeToString(deviceKey.PublicKey().Bytes()),
			"deviceAttestation": base64.RawURLEncoding.EncodeToString([]byte("test-attestation")),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/graphql", bytes.NewReader(query))
	req.Header.Set("Content-Type", "application/json")
	authorizePlayerSpecManager(req)
	rec := httptest.NewRecorder()
	beamfall.Handler().ServeHTTP(rec, req)
	var out struct {
		Data struct {
			CreateOfflinePack struct {
				ID    string `json:"id"`
				State string `json:"state"`
			} `json:"createOfflinePack"`
		} `json:"data"`
		Errors []json.RawMessage `json:"errors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || len(out.Errors) != 0 || out.Data.CreateOfflinePack.ID == "" {
		t.Fatalf("createOfflinePack HTTP %d: %s (err %v)", rec.Code, rec.Body.String(), err)
	}
	pack, err := beamfall.store.OfflinePackByID(t.Context(), store.OfflinePackID(out.Data.CreateOfflinePack.ID), "profile-default")
	if err != nil {
		t.Fatalf("OfflinePackByID: %v", err)
	}
	segments := strings.Split(pack.Manifest, ".")
	if len(segments) != 3 {
		t.Fatalf("manifest has %d segments, want 3", len(segments))
	}
	payload, err := base64.RawURLEncoding.DecodeString(segments[1])
	if err != nil {
		t.Fatal(err)
	}
	var claims struct {
		Items []struct {
			PlayerSpec *playerspec.OfflineSpec `json:"player_spec"`
		} `json:"items"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		t.Fatal(err)
	}
	if len(claims.Items) != 1 || claims.Items[0].PlayerSpec == nil {
		t.Fatalf("manifest items = %s, want one item with player_spec", payload)
	}
	got := claims.Items[0].PlayerSpec.Spec.Ref
	if got.PluginID != "podcasts" || got.SpecID != want.Ref.SpecID || got.PluginVersion != want.Ref.PluginVersion {
		t.Fatalf("offline ref = %+v, want the podcasts spec %+v", got, want.Ref)
	}
}

// acceptingAttestation stands in for the platform device-key verifiers.
type acceptingAttestation struct{}

func (acceptingAttestation) VerifyDeviceKey(context.Context, string, []byte, []byte) error {
	return nil
}

type fakePlayerSpecStore struct {
	pluginID string
	links    []store.EntityLink
	err      error
}

func (f fakePlayerSpecStore) LibraryPluginID(context.Context, store.LibraryID) (string, error) {
	return f.pluginID, f.err
}

func (f fakePlayerSpecStore) MediaHolderLinks(context.Context, store.LibraryID, store.MediaID) ([]store.EntityLink, error) {
	return f.links, f.err
}

// TestPlayerSpecSourceLayers pins the layer mapping: a compiled-in plugin is
// Bundled with its declared vocabulary and specs, the entity kind comes from
// the container holding the Media by a "one" relation (credits do not count),
// and a store failure leaves only the media class.
func TestPlayerSpecSourceLayers(t *testing.T) {
	builtin, err := plugin.NewBuiltinRegistry([]plugin.Bundle{podcasts.Bundle()})
	if err != nil {
		t.Fatal(err)
	}
	media := store.Media{ID: "media-episode", LibraryID: "library-podcasts", Class: store.MediaClassAudio}
	st := fakePlayerSpecStore{pluginID: "podcasts", links: []store.EntityLink{
		{EntityID: "person-host", Kind: "person", Relation: "credit"},
		{EntityID: "show-one", Kind: "show", Relation: "episode"},
	}}
	layers := newPlayerSpecSource(st, builtin)(t.Context(), auth.Scope{}, media)
	if layers.Plugin == nil || layers.Plugin.ID != "podcasts" || layers.Plugin.Trust != playerspec.TrustBundled || !layers.Plugin.ActionsAllowed {
		t.Fatalf("plugin = %+v, want Bundled podcasts with actions", layers.Plugin)
	}
	if len(layers.Plugin.Specs) != 1 || len(layers.Plugin.EntityKinds) == 0 || len(layers.Plugin.MediaClasses) == 0 {
		t.Fatalf("plugin = %+v, want its declared spec and vocabulary", layers.Plugin)
	}
	if layers.EntityKind != "show" || layers.MediaClass != "audio" {
		t.Fatalf("kind/class = %q/%q, want show/audio", layers.EntityKind, layers.MediaClass)
	}

	st.err = errors.New("store closed")
	layers = newPlayerSpecSource(st, builtin)(t.Context(), auth.Scope{}, media)
	if layers.Plugin != nil || layers.EntityKind != "" || layers.MediaClass != "audio" {
		t.Fatalf("layers on store error = %+v, want only the media class", layers)
	}
}
