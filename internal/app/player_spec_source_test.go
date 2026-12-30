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
	"time"

	sdk "github.com/beamfall/plugin-sdk"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/playback"
	"github.com/beamfall/core/internal/playerspec"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
)

// spokenBundle is a compiled-in fixture plugin shaped like a long-form audio
// plugin: a container kind holding Media by a "one" relation, a credit kind
// linked by a "many" relation, and one declared Player Spec. A fixture,
// because internal/app never imports external plugin modules; cmd/beamfall
// composes them and pins their declared specs (player_spec_bundles_test.go).
func spokenBundle() plugin.Bundle {
	bundle := testBundle("spoken")
	bundle.MediaClasses = []string{"audio"}
	bundle.EntityKinds = []plugin.EntityKind{
		{
			Name: "series", Archetype: "container", OrderedChildren: true,
			Relations: []plugin.RelationSpec{{Name: "series-item", ToKind: plugin.MediaKindName, Cardinality: "one"}},
		},
		{
			Name: "speaker", Archetype: "person",
			Relations: []plugin.RelationSpec{{Name: "credit", ToKind: plugin.MediaKindName, Cardinality: "many"}},
		},
	}
	bundle.PlayerSpecs = []sdk.PlayerSpec{{
		SchemaVersion:        sdk.PlayerSpecSchemaVersion,
		ID:                   "listen",
		Extends:              "audio-long-form",
		Inputs:               &sdk.PlayerSpecInputs{Horizontal: "skip-interval-scrubber"},
		RequiredCapabilities: []string{},
	}}
	return bundle
}

// playerSpecItem boots the app with the fixture plugin compiled in and
// imports one audio item into a Library that plugin owns.
func playerSpecItem(t *testing.T, hooks ...Hooks) (*App, store.MediaID) {
	t.Helper()
	ctx := t.Context()
	cfg := migratedTestConfig(t)
	cfg.SeedDevelopmentData = true
	beamfall, err := New(ctx, cfg, nil, []plugin.Bundle{spokenBundle()}, hooks...)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() {
		if err := beamfall.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	library, err := beamfall.store.CreateLibrary(ctx, "Spoken", false, "spoken", "profile-default")
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}
	path := filepath.Join(t.TempDir(), "item.mp3")
	if err := os.WriteFile(path, []byte("item-audio-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	media, _, err := beamfall.store.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: library.ID, Path: path, Title: "Item", Container: "mp3", Codec: "mp3",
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

// TestPlaybackInfoResolvesThePluginSpec covers CORE-3884's first criterion:
// with a plugin compiled in, its item resolves through POST
// /api/playback-info to the plugin's own spec with a stable digest.
func TestPlaybackInfoResolvesThePluginSpec(t *testing.T) {
	t.Parallel()
	beamfall, mediaID := playerSpecItem(t)
	first := playerSpecFromPlaybackInfo(t, beamfall, mediaID)
	if first.Ref.PluginID != "spoken" || first.Ref.SpecID != "listen" || first.Ref.PluginVersion == "" {
		t.Fatalf("ref = %+v, want the plugin's listen spec", first.Ref)
	}
	if first.Skip.Back != 15 || first.Skip.Forward != 30 {
		t.Fatalf("skip = %+v, want the audio-long-form 15/30 it extends", first.Skip)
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
	revoked, err := plugin.NewInventoryRegistry([]plugin.Bundle{spokenBundle()}, nil, map[plugin.ID]plugin.PluginStanding{
		"spoken": {Provenance: plugin.ProvenanceThirdParty, TrustState: plugin.PluginRevoked},
	})
	if err != nil {
		t.Fatalf("NewInventoryRegistry: %v", err)
	}
	prev := newPlayerSpecSource
	newPlayerSpecSource = func(st playerSpecPluginStore, _ *plugin.Registry) playback.PlayerSpecSource {
		return prev(st, revoked)
	}
	t.Cleanup(func() { newPlayerSpecSource = prev })

	beamfall, mediaID := playerSpecItem(t)
	spec := playerSpecFromPlaybackInfo(t, beamfall, mediaID)
	if spec.Ref.PluginID != "" || spec.Ref.SpecID == "" || spec.Ref.SpecID == "listen" || spec.Inputs.Horizontal == "skip-interval-scrubber" {
		t.Fatalf("ref = %+v inputs %+v, want a stream-shape preset", spec.Ref, spec.Inputs)
	}
}

// TestOfflinePackManifestCarriesThePluginSpec covers CORE-3884's
// second criterion: a pack built with manifestPlayerSpec resolves through the
// same source, so its manifest names the plugin's spec without a user layer.
func TestOfflinePackManifestCarriesThePluginSpec(t *testing.T) {
	t.Parallel()
	beamfall, mediaID := playerSpecItem(t, Hooks{OfflinePackAttestationVerifier: acceptingAttestation{}})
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
	if got.PluginID != "spoken" || got.SpecID != want.Ref.SpecID || got.PluginVersion != want.Ref.PluginVersion {
		t.Fatalf("offline ref = %+v, want the plugin's spec %+v", got, want.Ref)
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

func (f fakePlayerSpecStore) LibraryPlaybackOverride(context.Context, store.LibraryID) (store.LibraryPlaybackOverride, bool, error) {
	return store.LibraryPlaybackOverride{}, false, f.err
}

func (f fakePlayerSpecStore) PlayerSpecOverrides(context.Context, store.ProfileID) ([]store.PlayerSpecOverride, error) {
	return nil, f.err
}

func (f fakePlayerSpecStore) ClientPrefs(context.Context, store.ProfileID) ([]store.ClientPref, error) {
	return nil, f.err
}

func (f fakePlayerSpecStore) Profile(_ context.Context, id store.ProfileID) (store.Profile, error) {
	return store.Profile{ID: id, Kind: store.ProfileAdult}, f.err
}

func (f fakePlayerSpecStore) ActiveGrantOriginatorForSession(context.Context, store.SessionID, store.MediaID, time.Time) (store.ProfileID, bool) {
	return "", false
}

// TestPlayerSpecSourceLayers pins the layer mapping: a compiled-in plugin is
// Bundled with its declared vocabulary and specs, the entity kind comes from
// the container holding the Media by a "one" relation (credits do not count),
// and a store failure leaves only the media class.
func TestPlayerSpecSourceLayers(t *testing.T) {
	t.Parallel()
	builtin, err := plugin.NewBuiltinRegistry([]plugin.Bundle{spokenBundle()})
	if err != nil {
		t.Fatal(err)
	}
	media := store.Media{ID: "media-item", LibraryID: "library-spoken", Class: store.MediaClassAudio}
	st := fakePlayerSpecStore{pluginID: "spoken", links: []store.EntityLink{
		{EntityID: "speaker-one", Kind: "speaker", Relation: "credit"},
		{EntityID: "series-one", Kind: "series", Relation: "series-item"},
	}}
	layers := newPlayerSpecSource(st, builtin)(t.Context(), auth.Scope{}, media)
	if layers.Plugin == nil || layers.Plugin.ID != "spoken" || layers.Plugin.Trust != playerspec.TrustBundled || !layers.Plugin.ActionsAllowed {
		t.Fatalf("plugin = %+v, want the Bundled plugin with actions", layers.Plugin)
	}
	if len(layers.Plugin.Specs) != 1 || len(layers.Plugin.EntityKinds) == 0 || len(layers.Plugin.MediaClasses) == 0 {
		t.Fatalf("plugin = %+v, want its declared spec and vocabulary", layers.Plugin)
	}
	if layers.EntityKind != "series" || layers.MediaClass != "audio" {
		t.Fatalf("kind/class = %q/%q, want series/audio", layers.EntityKind, layers.MediaClass)
	}

	st.err = errors.New("store closed")
	layers = newPlayerSpecSource(st, builtin)(t.Context(), auth.Scope{}, media)
	if layers.Plugin != nil || layers.EntityKind != "" || layers.MediaClass != "audio" {
		t.Fatalf("layers on store error = %+v, want only the media class", layers)
	}
}
