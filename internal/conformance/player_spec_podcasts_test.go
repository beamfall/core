package conformance

import (
	"encoding/json"
	"testing"

	podcasts "github.com/beamfall/plugin-podcasts"

	"github.com/beamfall/core/internal/playerspec"
)

// TestPodcastEpisodeResolvesToAudioLongForm pins the pinned Podcasts
// release's declared episode spec to the audio-long-form preset plus one
// override: left/right on the focused scrubber skip by the preset's intervals
// (skip-interval-scrubber) and Down opens the queue. Everything else must match
// a library pin of that preset, so moving podcasts onto a plugin-declared spec
// changes nothing else a listener sees (ADR-0246 §4.4, CORE-3871, CORE-3872).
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

	if h := got.Spec.Inputs.Horizontal; h != "skip-interval-scrubber" {
		t.Fatalf("plugin-podcasts %s episode inputs.horizontal = %q, want skip-interval-scrubber", b.Version, h)
	}
	if v := got.Spec.Inputs.Vertical; v != "queue" {
		t.Fatalf("plugin-podcasts %s episode inputs.vertical = %q, want queue", b.Version, v)
	}

	// The ref names the declaring spec, so it differs by design, and the
	// horizontal input and trim silence are the declared overrides; everything
	// else the player renders must match.
	if !got.Spec.PlaybackOptions.TrimSilence.Offered {
		t.Fatalf("plugin-podcasts %s episode does not offer trim silence", b.Version)
	}
	cmp := got.Spec
	cmp.Ref = want.Spec.Ref
	cmp.Inputs.Horizontal = want.Spec.Inputs.Horizontal
	cmp.PlaybackOptions.TrimSilence = want.Spec.PlaybackOptions.TrimSilence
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
