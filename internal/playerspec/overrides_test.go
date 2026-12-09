package playerspec

import (
	"encoding/json"
	"testing"
)

func intp(v int) *int           { return &v }
func floatp(v float64) *float64 { return &v }
func boolp(v bool) *bool        { return &v }

// podcastPlugin declares one long-form audio spec, "listen", extending
// audio-long-form (skip 15/30).
func podcastPlugin() *Plugin {
	return &Plugin{
		ID: "spoken", Version: "1.0.0", Trust: TrustBundled, ActionsAllowed: true,
		MediaClasses: []string{"audio"},
		Specs: []json.RawMessage{json.RawMessage(
			`{"schemaVersion":1,"id":"listen","extends":"audio-long-form","requiredCapabilities":[]}`)},
	}
}

func podcastInput() Input {
	return Input{Plugin: podcastPlugin(), MediaClass: "audio", Policy: Policy{AutoplayAllowed: true}}
}

func filmInput() Input {
	return Input{Policy: Policy{AutoplayAllowed: true}, Facts: Facts{HasVideo: true}}
}

func mustResolve(t *testing.T, in Input) ResolvedPlayerSpec {
	t.Helper()
	result := Resolve(in)
	if result.Fallback {
		t.Fatalf("resolution fell back: %+v", result.Diagnostics)
	}
	return result.Spec
}

// TestUserOverrideAppliesOnlyToItsSpec covers CORE-3876 criterion (b) at the
// resolver: "podcasts skip 10/45" is stored against the podcast spec, so it
// shapes that spec and leaves a film's preset alone.
func TestUserOverrideAppliesOnlyToItsSpec(t *testing.T) {
	overrides := map[SpecKey]UserLayer{
		{PluginID: "spoken", SpecID: "listen"}: {Skip: &SkipOverride{Back: intp(10), Forward: intp(45)}},
	}
	podcast := podcastInput()
	before := mustResolve(t, podcast)
	podcast.UserOverrides = overrides
	after := mustResolve(t, podcast)
	if before.Skip.Back != 15 || before.Skip.Forward != 30 {
		t.Fatalf("podcast skip before = %+v, want 15/30", before.Skip)
	}
	if after.Skip.Back != 10 || after.Skip.Forward != 45 {
		t.Fatalf("podcast skip after = %+v, want 10/45", after.Skip)
	}
	if after.Ref.Key() != (SpecKey{PluginID: "spoken", SpecID: "listen"}) || after.Ref.Digest == before.Ref.Digest {
		t.Fatalf("ref = %+v, want the listen spec with a new digest", after.Ref)
	}

	film := filmInput()
	filmBefore := mustResolve(t, film)
	film.UserOverrides = overrides
	if filmAfter := mustResolve(t, film); filmAfter.Ref != filmBefore.Ref || filmAfter.Skip != filmBefore.Skip {
		t.Fatalf("film = %+v %+v, want it unchanged from %+v %+v", filmAfter.Ref, filmAfter.Skip, filmBefore.Ref, filmBefore.Skip)
	}

	offline := podcastInput()
	offline.UserOverrides, offline.OmitUserLayer = overrides, true
	if spec := mustResolve(t, offline); spec.Ref.Digest != before.Ref.Digest {
		t.Fatalf("offline digest = %q, want the override-free %q", spec.Ref.Digest, before.Ref.Digest)
	}
}

// TestPresetOverrideKeyAndLibraryPin pins the key a host preset resolution
// uses (no plugin id, the preset name) and that a Library preset pin drops the
// plugin layer while the user layer for the pinned preset still applies.
func TestPresetOverrideKeyAndLibraryPin(t *testing.T) {
	in := podcastInput()
	in.Library = LibraryLayer{Pin: &LibraryPin{Preset: PresetAudioTrack}}
	in.UserOverrides = map[SpecKey]UserLayer{
		{PluginID: "spoken", SpecID: "listen"}: {Skip: &SkipOverride{Back: intp(45)}},
		{SpecID: PresetAudioTrack}:             {Skip: &SkipOverride{Forward: intp(60)}, SpeedDefault: floatp(1.25)},
	}
	spec := mustResolve(t, in)
	if spec.Ref.Key() != (SpecKey{SpecID: PresetAudioTrack}) || spec.Ref.PluginID != "" {
		t.Fatalf("ref = %+v, want the pinned audio-track preset", spec.Ref)
	}
	if spec.Skip.Back != 10 || spec.Skip.Forward != 60 || spec.PlaybackOptions.Speed.Default != 1.25 {
		t.Fatalf("skip %+v speed %v, want the preset's 10 back, the user's 60 forward and 1.25x", spec.Skip, spec.PlaybackOptions.Speed.Default)
	}
}

// TestUserOverridesClampAndYieldToManagedPolicy covers §4.2 steps 4 and 5:
// a user value outside the host bounds is clamped, and a managed Profile's
// autoplay rule beats the user's choice.
func TestUserOverridesClampAndYieldToManagedPolicy(t *testing.T) {
	in := podcastInput()
	in.Library = LibraryLayer{Skip: &SkipOverride{Back: intp(20)}, AutoplayNext: boolp(true)}
	in.UserOverrides = map[SpecKey]UserLayer{
		{PluginID: "spoken", SpecID: "listen"}: {
			Skip: &SkipOverride{Forward: intp(400)}, SpeedDefault: floatp(3), AutoplayNext: boolp(true),
		},
	}
	in.Policy = Policy{Managed: true}
	spec := mustResolve(t, in)
	if spec.Skip.Back != 20 || spec.Skip.Forward != maxSkip {
		t.Fatalf("skip = %+v, want the Library's 20 back and forward clamped to %d", spec.Skip, maxSkip)
	}
	if spec.PlaybackOptions.Speed.Default != maxSpeedDefault {
		t.Fatalf("speed default = %v, want clamped to %v", spec.PlaybackOptions.Speed.Default, maxSpeedDefault)
	}
	if spec.Queue.AutoplayNext {
		t.Fatal("autoplayNext = true, want the managed clamp to turn it off")
	}
}

// TestLegacySkipIntervalIsAVideoStageDefault covers CORE-3876 criterion (c)
// at the resolver: the migrated Profile skip interval shapes video-stage specs
// only, and a direction set for one spec beats it.
func TestLegacySkipIntervalIsAVideoStageDefault(t *testing.T) {
	film := filmInput()
	film.User = UserLayer{LegacySkipInterval: intp(30)}
	if spec := mustResolve(t, film); spec.Skip.Back != 30 || spec.Skip.Forward != 30 {
		t.Fatalf("film skip = %+v, want the legacy 30/30", spec.Skip)
	}
	film.UserOverrides = map[SpecKey]UserLayer{{SpecID: PresetVideo}: {Skip: &SkipOverride{Forward: intp(60)}}}
	spec := mustResolve(t, film)
	if spec.Skip.Back != 30 || spec.Skip.Forward != 60 {
		t.Fatalf("film skip = %+v, want legacy 30 back and the explicit 60 forward", spec.Skip)
	}
	if got := film.ClientUserLayer(spec); got.LegacySkipInterval != nil || got.Skip == nil || *got.Skip.Back != 30 || *got.Skip.Forward != 60 {
		t.Fatalf("client user layer = %+v, want the folded 30/60 skip", got)
	}

	podcast := podcastInput()
	podcast.User = UserLayer{LegacySkipInterval: intp(30)}
	spec = mustResolve(t, podcast)
	if spec.Skip.Back != 15 || spec.Skip.Forward != 30 {
		t.Fatalf("podcast skip = %+v, want the audio spec's own 15/30", spec.Skip)
	}
	if got := podcast.ClientUserLayer(spec); got.Skip != nil {
		t.Fatalf("client user layer skip = %+v, want none for an audio spec", got.Skip)
	}
}

// TestPerSpecAutoSkipIntroBeatsTheProfileSwitch pins consent: the All media
// switch turns intro auto-skip on, and one spec can turn it back off.
func TestPerSpecAutoSkipIntroBeatsTheProfileSwitch(t *testing.T) {
	film := filmInput()
	film.User = UserLayer{AutoSkipIntro: boolp(true)}
	if spec := mustResolve(t, film); spec.Markers.Intro != MarkerAutoSkip {
		t.Fatalf("intro = %q, want auto-skip with the Profile switch on", spec.Markers.Intro)
	}
	film.UserOverrides = map[SpecKey]UserLayer{{SpecID: PresetVideo}: {AutoSkipIntro: boolp(false)}}
	if spec := mustResolve(t, film); spec.Markers.Intro == MarkerAutoSkip {
		t.Fatalf("intro = %q, want the spec's override to keep it off", spec.Markers.Intro)
	}
}
