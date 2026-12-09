package conformance

import (
	"encoding/json"
	"testing"

	podcasts "github.com/beamfall/plugin-podcasts"

	"github.com/beamfall/core/internal/playerspec"
)

// TestPodcastEpisodeResolvesToAudioLongForm pins the pinned Podcasts
// release's declared episode spec to the audio-long-form preset: resolving it
// must give the same player a library pin of that preset gives, so moving
// podcasts onto a plugin-declared spec changes nothing a listener sees
// (ADR-0246 §4.4, CORE-3871).
func TestPodcastEpisodeResolvesToAudioLongForm(t *testing.T) {
	b := podcasts.Bundle()
	if len(b.PlayerSpecs) == 0 {
		t.Fatalf("plugin-podcasts %s declares no Player Spec", b.Version)
	}
	if len(b.MediaClasses) == 0 {
		t.Fatalf("plugin-podcasts %s declares no media class", b.Version)
	}
	declared := &playerspec.Plugin{
		ID:             string(b.ID),
		Version:        string(b.Version),
		Trust:          playerspec.TrustBundled,
		ActionsAllowed: true,
		MediaClasses:   b.MediaClasses,
	}
	for _, k := range b.EntityKinds {
		declared.EntityKinds = append(declared.EntityKinds, k.Name)
	}
	for _, a := range b.Actions {
		declared.Actions = append(declared.Actions, a.ID)
	}
	for _, s := range b.PlayerSpecs {
		raw, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		declared.Specs = append(declared.Specs, raw)
	}
	bare := *declared
	bare.Specs = nil

	facts := playerspec.Facts{HasChapters: true}
	in := playerspec.Input{Plugin: declared, EntityKind: "episode", MediaClass: b.MediaClasses[0], Facts: facts}
	got := playerspec.Resolve(in)
	if got.Fallback || len(got.Diagnostics) != 0 {
		t.Fatalf("declared spec: fallback=%v diagnostics=%v", got.Fallback, got.Diagnostics)
	}
	pinned := in
	pinned.Plugin = &bare
	pinned.Library = playerspec.LibraryLayer{Pin: &playerspec.LibraryPin{Preset: "audio-long-form"}}
	want := playerspec.Resolve(pinned)
	if want.Fallback || len(want.Diagnostics) != 0 {
		t.Fatalf("preset pin: fallback=%v diagnostics=%v", want.Fallback, want.Diagnostics)
	}

	// The ref names the declaring spec, so it differs by design; everything
	// the player renders must match.
	cmp := got.Spec
	cmp.Ref = want.Spec.Ref
	gotJSON, err := json.Marshal(cmp)
	if err != nil {
		t.Fatal(err)
	}
	wantJSON, err := json.Marshal(want.Spec)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("plugin-podcasts %s episode spec differs from the audio-long-form preset:\n got %s\nwant %s", b.Version, gotJSON, wantJSON)
	}
}
