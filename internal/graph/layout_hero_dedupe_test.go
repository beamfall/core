package graph

import (
	"slices"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/manifest"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// TestHeroSectionSkipsShelfItems pins CORE-0219: an addressed hero Section
// leaves out items its layout's shelves render and backfills from its own
// Source, so a title in both most-played and continue-watching renders once.
func TestHeroSectionSkipsShelfItems(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := t.Context()
	bundle := plugin.Bundle{
		ID: "hero-fixture", Version: "0.1.0", DisplayName: plugin.L("Films"), MediaLabel: plugin.L("Film"),
		Layouts: []plugin.LayoutSpec{{ID: "home", Role: "browse", Sections: []plugin.SectionSpec{
			{ID: "home-hero", Kind: "hero", Title: plugin.L("Most Played"), ArtworkSlot: "backdrop",
				Source: plugin.SourceSpec{Kind: "most-played"}},
			{ID: "continue-watching", Kind: "shelf", Title: plugin.L("Continue Watching"),
				Source: plugin.SourceSpec{Kind: "continue-watching"}},
			{ID: "recently-added", Kind: "shelf", Title: plugin.L("Recently Added"), Limit: 1,
				Source: plugin.SourceSpec{Kind: "recently-added"}},
			{ID: "all", Kind: "grid", Title: plugin.L("All"), Source: plugin.SourceSpec{Kind: "all-items"}},
		}}},
	}
	registry, err := newTestPluginRegistry([]plugin.Bundle{bundle})
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandler(manifest.NewService(st, time.Now, registry), auth.NewService(st), st, registry)
	library, err := st.CreateLibrary(ctx, "Films", false, string(bundle.ID), "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]store.MediaID{}
	for _, name := range []string{"a", "b", "c", "d", "e"} {
		media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
			LibraryID: library.ID, Path: "/hero/" + name + ".mp4", Title: "Film " + name,
			Container: "mp4", Codec: "h264", ContentFingerprint: "hero-" + name,
		})
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = media.ID
	}
	// Most played: a (5), b (4), c (3), d (2), e (1).
	for i, name := range []string{"a", "b", "c", "d", "e"} {
		if err := st.ApplyImportedPlays(ctx, "profile-default", ids[name], 5-i, time.Unix(1_700_000_000, 0),
			store.EngagementProvenance{}); err != nil {
			t.Fatal(err)
		}
	}
	// a is also part-watched, so it sits on continue-watching.
	if err := st.UpsertPlaybackProgress(ctx, store.PlaybackProgress{
		ProfileID: "profile-default", MediaID: ids["a"], PositionSeconds: 30, DurationSeconds: 600,
	}, false, store.ResumePolicy{Class: store.MediaClassVideo}); err != nil {
		t.Fatal(err)
	}

	scope := auth.Scope{ProfileID: "profile-default", AllLibraries: true}
	read := func(vars map[string]any) []string {
		t.Helper()
		items, err := h.sourceItems(ctx, scope, request{Variables: vars})
		if err != nil {
			t.Fatal(err)
		}
		out := make([]string, len(items))
		for i, item := range items {
			out[i] = item.ID
		}
		return out
	}
	libraryID := string(library.ID)
	continueWatching := read(map[string]any{"libraryID": libraryID, "kind": "continue-watching"})
	recentlyAdded := read(map[string]any{"libraryID": libraryID, "kind": "recently-added", "limit": 1})
	if !slices.Contains(continueWatching, string(ids["a"])) || len(recentlyAdded) != 1 {
		t.Fatalf("fixture shelves: continue-watching %v, recently-added %v", continueWatching, recentlyAdded)
	}
	if mostPlayed := read(map[string]any{"libraryID": libraryID, "kind": "most-played", "limit": 2}); !slices.Contains(mostPlayed, string(ids["a"])) {
		t.Fatalf("unaddressed most-played = %v, want it to lead with %s", mostPlayed, ids["a"])
	}
	hero := func(limit, offset int) []string {
		return read(map[string]any{"libraryID": libraryID, "layoutID": "layout-hero-fixture", "sectionID": "home-hero",
			"kind": "most-played", "limit": limit, "offset": offset})
	}
	var want []string
	for _, name := range []string{"a", "b", "c", "d", "e"} {
		id := string(ids[name])
		if !slices.Contains(continueWatching, id) && !slices.Contains(recentlyAdded, id) {
			want = append(want, id)
		}
	}
	if len(want) != 3 {
		t.Fatalf("fixture leaves %v for the hero, want 3 items", want)
	}
	if got := hero(2, 0); !slices.Equal(got, want[:2]) {
		t.Errorf("hero page 1 = %v, want %v (shelf items dropped, backfilled in most-played order)", got, want[:2])
	}
	if got := hero(2, 2); !slices.Equal(got, want[2:]) {
		t.Errorf("hero page 2 = %v, want %v", got, want[2:])
	}
	if got := hero(50, 0); !slices.Equal(got, want) {
		t.Errorf("hero = %v, want %v", got, want)
	}
}
