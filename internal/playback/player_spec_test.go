package playback

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/playerspec"
	"github.com/beamfall/core/internal/store"
)

var playerSpecCaps = CapabilityProfile{Containers: []string{"mp4"}, DirectCodecs: []string{"h264"}}

func TestInfoAlwaysCarriesAPlayerSpec(t *testing.T) {
	service, scope := newTestServiceWithMediaFile(t, "session-revealed", "media-alpha")
	for _, mediaID := range []string{"media-alpha", "media-unknown"} {
		resp, err := service.Info(context.Background(), scope, InfoRequest{MediaID: mediaID, CapabilityProfile: playerSpecCaps})
		if err != nil {
			t.Fatalf("Info(%s): %v", mediaID, err)
		}
		spec := resp.PlayerSpec
		if spec.SchemaVersion != playerspec.SchemaVersion || spec.Ref.PresetsVersion != playerspec.PresetsVersion {
			t.Fatalf("Info(%s) player spec = %+v", mediaID, spec.Ref)
		}
		if spec.Ref.Digest != playerspec.Digest(spec) {
			t.Fatalf("Info(%s) digest does not match the spec", mediaID)
		}
		if !slices.Contains(spec.Transport.Primary, playerspec.ControlPlayPause) {
			t.Fatalf("Info(%s) primary = %v", mediaID, spec.Transport.Primary)
		}
		raw, err := json.Marshal(resp)
		if err != nil {
			t.Fatal(err)
		}
		var wire map[string]json.RawMessage
		if err := json.Unmarshal(raw, &wire); err != nil {
			t.Fatal(err)
		}
		if string(wire["playerSpec"]) == "null" || wire["playerSpec"] == nil {
			t.Fatalf("Info(%s) wire playerSpec is null", mediaID)
		}
	}
}

func TestInfoFiltersPlayerSpecByDeclaredCapabilities(t *testing.T) {
	service, scope := newTestServiceWithMediaFile(t, "session-revealed", "media-alpha")
	resp, err := service.Info(context.Background(), scope, InfoRequest{
		MediaID: "media-alpha", CapabilityProfile: playerSpecCaps, RenderingCapabilities: []string{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := resp.PlayerSpec.Transport.Primary; !slices.Equal(got, []string{playerspec.ControlPlayPause}) {
		t.Fatalf("empty capability list primary = %v, want only play-pause", got)
	}
	if len(resp.PlayerSpec.Transport.Secondary) != 0 || len(resp.PlayerSpec.More) != 0 {
		t.Fatalf("empty capability list kept %v / %v", resp.PlayerSpec.Transport.Secondary, resp.PlayerSpec.More)
	}
}

func TestInfoResolvesThePluginSpecFromTheSource(t *testing.T) {
	service, scope := newTestServiceWithMediaFile(t, "session-revealed", "media-alpha")
	spec := json.RawMessage(`{"schemaVersion":1,"id":"entry","extends":"audio-long-form","skip":{"back":10,"forward":45}}`)
	var seen store.MediaID
	service.SetPlayerSpecSource(func(_ context.Context, _ auth.Scope, media store.Media) PlayerSpecLayers {
		seen = media.ID
		return PlayerSpecLayers{
			Plugin: &playerspec.Plugin{ID: "example.plugin", Version: "1.0.0", Trust: playerspec.TrustTrusted, Specs: []json.RawMessage{spec}},
			User:   playerspec.UserLayer{Skip: &playerspec.SkipOverride{Forward: intPtr(60)}},
		}
	})
	resp, err := service.Info(context.Background(), scope, InfoRequest{MediaID: "media-alpha", CapabilityProfile: playerSpecCaps, NextMediaID: "media-alpha"})
	if err != nil {
		t.Fatal(err)
	}
	if seen != "media-alpha" {
		t.Fatalf("source saw media %q", seen)
	}
	ref := resp.PlayerSpec.Ref
	if ref.PluginID != "example.plugin" || ref.SpecID != "entry" || ref.PluginVersion != "1.0.0" {
		t.Fatalf("ref = %+v", ref)
	}
	if resp.PlayerSpec.Skip != (playerspec.Skip{Back: 10, Forward: 60}) {
		t.Fatalf("skip = %+v, want plugin back 10 and user forward 60", resp.PlayerSpec.Skip)
	}
}

func TestDecisionFactsReadTheNegotiatedStream(t *testing.T) {
	facts := decisionFacts(decision{
		media:         store.Media{Class: store.MediaClassVideo},
		audioTracks:   []AudioTrack{{StreamIndex: 1}, {StreamIndex: 2, VisualImpaired: true, Selected: true}},
		captionTracks: []CaptionTrack{{ID: "c1"}},
		versions:      []VersionInfo{{ID: "a"}, {ID: "b"}},
	})
	want := playerspec.Facts{HasVideo: true, HasMultipleAudio: true, HasSubtitles: true, HasAudioDescription: true, AudioDescriptionSelected: true, HasMultipleVersions: true}
	if facts != want {
		t.Fatalf("facts = %+v, want %+v", facts, want)
	}
}

func intPtr(v int) *int { return &v }

func TestOfflinePlayerSpecOmitsTheUserLayer(t *testing.T) {
	service, scope := newTestServiceWithMediaFile(t, "session-revealed", "media-alpha")
	spec := json.RawMessage(`{"schemaVersion":1,"id":"entry","extends":"audio-long-form","skip":{"back":10,"forward":45}}`)
	service.SetPlayerSpecSource(func(context.Context, auth.Scope, store.Media) PlayerSpecLayers {
		return PlayerSpecLayers{
			Plugin: &playerspec.Plugin{ID: "example.plugin", Version: "1.0.0", Trust: playerspec.TrustBundled, Specs: []json.RawMessage{spec}},
			User:   playerspec.UserLayer{Skip: &playerspec.SkipOverride{Forward: intPtr(60)}},
		}
	})
	got := service.OfflinePlayerSpec(context.Background(), scope, store.Media{ID: "media-alpha"})
	if got.SchemaVersion != playerspec.SchemaVersion || got.PresetsVersion != playerspec.PresetsVersion {
		t.Fatalf("offline versions = %d / %q", got.SchemaVersion, got.PresetsVersion)
	}
	if got.Spec.Skip != (playerspec.Skip{Back: 10, Forward: 45}) {
		t.Fatalf("offline skip = %+v, want the plugin's 10/45 without the user override", got.Spec.Skip)
	}
	if got.Spec.Ref.Digest != playerspec.Digest(got.Spec) {
		t.Fatal("offline digest does not match the spec")
	}
}

func TestDecisionFactsTreatAComposedPictureAsVideo(t *testing.T) {
	facts := decisionFacts(decision{media: store.Media{Class: store.MediaClassAudio}, reason: "composed-picture"})
	if !facts.HasVideo {
		t.Fatal("a composed picture must resolve the video stage")
	}
}

func TestInfoSurvivesAPanickingPlayerSpecSource(t *testing.T) {
	service, scope := newTestServiceWithMediaFile(t, "session-revealed", "media-alpha")
	service.SetPlayerSpecSource(func(context.Context, auth.Scope, store.Media) PlayerSpecLayers {
		panic("source bug")
	})
	resp, err := service.Info(context.Background(), scope, InfoRequest{MediaID: "media-alpha", CapabilityProfile: playerSpecCaps})
	if err != nil {
		t.Fatal(err)
	}
	if resp.PlayerSpec.Ref.PluginID != "" || resp.PlayerSpec.Ref.Digest != playerspec.Digest(resp.PlayerSpec) {
		t.Fatalf("player spec = %+v, want the preset", resp.PlayerSpec.Ref)
	}
}

func TestResolvePlayerSpecReadsASealedLibraryAsUnknown(t *testing.T) {
	service, scope := newTestServiceWithMediaFile(t, "session-revealed", "media-alpha")
	resolve := func(mediaID string) playerspec.ResolvedPlayerSpec {
		t.Helper()
		resp, err := service.ResolvePlayerSpec(context.Background(), scope, ResolvePlayerSpecRequest{MediaID: mediaID})
		if err != nil {
			t.Fatal(err)
		}
		return resp.PlayerSpec
	}
	unknown := resolve("media-unknown")
	if visible := resolve("media-alpha"); visible.Ref == unknown.Ref {
		t.Fatalf("precondition: the visible item resolves like an unknown one (%+v)", visible.Ref)
	}
	service.SetSealed(func(store.LibraryID) bool { return true })
	if sealed := resolve("media-alpha"); sealed.Ref != unknown.Ref {
		t.Fatalf("sealed ref = %+v, want the unknown-item ref %+v", sealed.Ref, unknown.Ref)
	}
}

// TestInfoResolvesTheNextItemsOwnPlayerSpec covers CORE-3897: the next block
// carries the next item's own resolution, so a handoff to an item of another
// shape renders that item's spec, not the current one.
func TestInfoResolvesTheNextItemsOwnPlayerSpec(t *testing.T) {
	service, scope := newTestServiceWithMediaFile(t, "session-revealed", "media-alpha", "media-archive")
	spec := json.RawMessage(`{"schemaVersion":1,"id":"episode","extends":"audio-long-form"}`)
	service.SetPlayerSpecSource(func(_ context.Context, _ auth.Scope, media store.Media) PlayerSpecLayers {
		if media.ID != "media-archive" {
			return PlayerSpecLayers{}
		}
		return PlayerSpecLayers{Plugin: &playerspec.Plugin{ID: "example.plugin", Version: "1.0.0", Trust: playerspec.TrustTrusted, Specs: []json.RawMessage{spec}}}
	})
	resp, err := service.Info(context.Background(), scope, InfoRequest{MediaID: "media-alpha", NextMediaID: "media-archive", CapabilityProfile: playerSpecCaps})
	if err != nil {
		t.Fatal(err)
	}
	if resp.PlayerSpec.Ref.PluginID != "" {
		t.Fatalf("main ref = %+v, want a host preset", resp.PlayerSpec.Ref)
	}
	if resp.Next == nil || resp.Next.PlayerSpec == nil {
		t.Fatalf("next = %+v, want a next block with a player spec", resp.Next)
	}
	next := *resp.Next.PlayerSpec
	if next.Ref.PluginID != "example.plugin" || next.Ref.SpecID != "episode" {
		t.Fatalf("next ref = %+v, want the next item's plugin spec", next.Ref)
	}
	if next.Skip != (playerspec.Skip{Back: 15, Forward: 30}) || next.Ref.Digest != playerspec.Digest(next) {
		t.Fatalf("next spec skip %+v digest %s, want audio-long-form's 15/30 and a matching digest", next.Skip, next.Ref.Digest)
	}
}
