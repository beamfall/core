package main

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/beamfall/core/internal/playerspec"
	"github.com/beamfall/core/internal/plugin"
)

// TestFirstPartyPlayerSpecsResolve pins the compiled-in plugins' declared
// Player Specs (ADR-0246, CORE-3884): every bundle that declares specs
// resolves to its own spec as a Bundled plugin, without a fallback. Podcasts
// keep the 15/30 skip pair they inherit; audiobook declares 30/30 and a
// transport row with chapter buttons (CORE-3929). internal/app reads these
// through the registry this package composes.
func TestFirstPartyPlayerSpecsResolve(t *testing.T) {
	wantSkip := map[plugin.ID][2]int{"podcasts": {15, 30}, "audiobook": {30, 30}}
	wantPrimary := map[plugin.ID][]string{
		"audiobook": {"previous-chapter", "skip-back", "play-pause", "skip-forward", "next-chapter"},
	}
	declared := map[plugin.ID]bool{}
	for _, bundle := range firstPartyBundles() {
		if len(bundle.PlayerSpecs) == 0 {
			continue
		}
		declared[bundle.ID] = true
		in := playerspec.Input{Plugin: &playerspec.Plugin{
			ID: string(bundle.ID), Version: bundle.Version, Trust: playerspec.TrustBundled,
			ActionsAllowed: true, MediaClasses: bundle.MediaClasses,
		}}
		for _, kind := range bundle.EntityKinds {
			in.Plugin.EntityKinds = append(in.Plugin.EntityKinds, kind.Name)
		}
		for _, action := range bundle.Actions {
			in.Plugin.Actions = append(in.Plugin.Actions, action.ID)
		}
		for _, spec := range bundle.PlayerSpecs {
			raw, err := json.Marshal(spec)
			if err != nil {
				t.Fatalf("%s: marshal spec %q: %v", bundle.ID, spec.ID, err)
			}
			in.Plugin.Specs = append(in.Plugin.Specs, raw)
		}
		if len(bundle.MediaClasses) > 0 {
			in.MediaClass = bundle.MediaClasses[0]
		}
		got := playerspec.Resolve(in)
		if got.Fallback || got.Spec.Ref.PluginID != string(bundle.ID) || got.Spec.Ref.SpecID != bundle.PlayerSpecs[0].ID {
			t.Errorf("%s: ref = %+v fallback %v diagnostics %+v, want its spec %q",
				bundle.ID, got.Spec.Ref, got.Fallback, got.Diagnostics, bundle.PlayerSpecs[0].ID)
			continue
		}
		if want, ok := wantSkip[bundle.ID]; ok && (got.Spec.Skip.Back != want[0] || got.Spec.Skip.Forward != want[1]) {
			t.Errorf("%s: skip = %+v, want %d/%d", bundle.ID, got.Spec.Skip, want[0], want[1])
		}
		if want, ok := wantPrimary[bundle.ID]; ok && !slices.Equal(got.Spec.Transport.Primary, want) {
			t.Errorf("%s: primary = %v, want %v", bundle.ID, got.Spec.Transport.Primary, want)
		}
		if bundle.ID == "audiobook" && got.Spec.Inputs.NextPrevious != "chapter" {
			t.Errorf("audiobook: next/previous = %q, want chapter", got.Spec.Inputs.NextPrevious)
		}
	}
	for id := range wantSkip {
		if !declared[id] {
			t.Errorf("%s declares no Player Spec; its skip pair now comes from it", id)
		}
	}
}
