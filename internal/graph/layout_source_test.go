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
	sdk "github.com/beamfall/plugin-sdk"
)

func TestLayoutResolverPassesSDKSortKeys(t *testing.T) {
	h := &Handler{}
	for _, sortKey := range sdk.GridSortKeys() {
		options := h.layoutSourceOptions(request{Variables: map[string]any{"sortKey": sortKey}}, "")
		if options.SortKey != sortKey {
			t.Errorf("sort key %q reached the store as %q", sortKey, options.SortKey)
		}
	}
}

func TestLayoutSectionSourceOptions(t *testing.T) {
	st := storetest.Open(t)
	ctx := t.Context()
	bundle := plugin.Bundle{
		ID: "layout-fixture", Version: "0.1.0", DisplayName: plugin.L("Entries"), MediaLabel: plugin.L("Entry"),
		CreditRoles: []plugin.CreditRoleSpec{{ID: "lead", Label: plugin.L("Lead")}, {ID: "guest", Label: plugin.L("Guest")}},
		EntityKinds: []plugin.EntityKind{
			{Name: "contributor", Archetype: "person", Relations: []plugin.RelationSpec{{
				Name: "credit", ToKind: plugin.MediaKindName, Attributes: []string{"role"},
			}}},
			{Name: "holder", Archetype: "container", OrderedChildren: true, OrderingSourceField: "ordinal",
				Fields:    []plugin.FieldSpec{{Name: "ordinal", Type: "number"}},
				Relations: []plugin.RelationSpec{{Name: "holds", ToKind: plugin.MediaKindName}}},
			{Name: "group", Archetype: "container", Relations: []plugin.RelationSpec{{Name: "holds", ToKind: plugin.MediaKindName}}},
		},
		Layouts: []plugin.LayoutSpec{{ID: "home", Role: "browse", Sections: []plugin.SectionSpec{
			{ID: "credits", Kind: "shelf", Title: plugin.L("Credits"), Source: plugin.SourceSpec{
				Kind: "entity-items", EntityKind: "contributor", CreditRole: "lead",
			}},
			{ID: "working", Kind: "grid", Title: plugin.L("Working"), ProgressFilter: "in-progress",
				SortKey: "person-relation", SortCreditRole: "lead", Source: plugin.SourceSpec{Kind: "all-items"}},
			{ID: "ordered", Kind: "grid", Title: plugin.L("Ordered"),
				SortKey: "ordered-container-position", Source: plugin.SourceSpec{Kind: "all-items"}},
			{ID: "all", Kind: "grid", Title: plugin.L("All"), Source: plugin.SourceSpec{Kind: "all-items"}},
		}}},
	}
	registry, err := newTestPluginRegistry([]plugin.Bundle{bundle})
	if err != nil {
		t.Fatal(err)
	}
	svc := manifest.NewService(st, time.Now, registry)
	h := NewHandler(svc, auth.NewService(st), st, registry)
	library, err := st.CreateLibrary(ctx, "Entries", false, string(bundle.ID), "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateLibrary(ctx, "Other", false, "", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	mainItems := map[string]store.MediaID{}
	for _, fixture := range []struct {
		name, title string
		library     store.LibraryID
	}{
		{"a", "Alpha", library.ID}, {"b", "Beta", library.ID}, {"c", "Gamma", library.ID},
		{"d", "Delta", library.ID}, {"trashed", "Gone", library.ID}, {"other", "Elsewhere", other.ID},
		{"e", "Gamma", library.ID},
	} {
		media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
			LibraryID: fixture.library, Path: "/fixture/" + fixture.name + ".mp4", Title: fixture.title,
			Container: "mp4", Codec: "h264", ContentFingerprint: "layout-" + fixture.name,
		})
		if err != nil {
			t.Fatal(err)
		}
		mainItems[fixture.name] = media.ID
	}
	for _, entity := range []store.Entity{
		{ID: "credit-a", LibraryID: library.ID, Kind: "contributor", Title: "Ada"},
		{ID: "credit-z", LibraryID: library.ID, Kind: "contributor", Title: "Zed"},
		{ID: "credit-guest", LibraryID: library.ID, Kind: "contributor", Title: "Aaron"},
		{ID: "credit-empty", LibraryID: library.ID, Kind: "contributor", Title: "Bea"},
		{ID: "credit-trash", LibraryID: library.ID, Kind: "contributor", Title: "A"},
		{ID: "credit-other", LibraryID: other.ID, Kind: "contributor", Title: "Abby"},
		{ID: "order-parent", LibraryID: library.ID, Kind: "holder", Title: "Holder"},
		{ID: "unordered-parent", LibraryID: library.ID, Kind: "group", Title: "Unordered"},
	} {
		if err := st.UpsertEntity(ctx, entity); err != nil {
			t.Fatal(err)
		}
	}
	one, two, zero := 1, 2, 0
	for _, relation := range []store.EntityRelation{
		{FromEntityID: "credit-a", Name: "credit", ToMediaID: mainItems["c"], Attributes: map[string]string{"role": "guest, lead"}},
		{FromEntityID: "credit-a", Name: "credit", ToMediaID: mainItems["e"], Attributes: map[string]string{"role": "lead"}},
		{FromEntityID: "credit-z", Name: "credit", ToMediaID: mainItems["a"], Attributes: map[string]string{"role": "lead"}},
		{FromEntityID: "credit-z", Name: "credit", ToMediaID: mainItems["c"], Attributes: map[string]string{"role": "lead"}},
		{FromEntityID: "credit-guest", Name: "credit", ToMediaID: mainItems["b"], Attributes: map[string]string{"role": "guest"}},
		{FromEntityID: "credit-empty", Name: "credit", ToMediaID: mainItems["d"], Attributes: map[string]string{"role": "co-lead"}},
		{FromEntityID: "credit-trash", Name: "credit", ToMediaID: mainItems["trashed"], Attributes: map[string]string{"role": "lead"}},
		{FromEntityID: "credit-other", Name: "credit", ToMediaID: mainItems["other"], Attributes: map[string]string{"role": "lead"}},
		{FromEntityID: "order-parent", Name: "holds", ToMediaID: mainItems["a"], SortOrder: &two},
		{FromEntityID: "order-parent", Name: "holds", ToMediaID: mainItems["b"], SortOrder: &one},
		{FromEntityID: "order-parent", Name: "holds", ToMediaID: mainItems["c"]},
		{FromEntityID: "unordered-parent", Name: "holds", ToMediaID: mainItems["d"], SortOrder: &zero},
	} {
		if err := st.UpsertEntityRelation(ctx, relation); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.UpsertMediaFields(ctx, mainItems["c"], []store.MediaField{{Name: "ordinal", Type: store.EntityFieldNumber, Number: 3}}); err != nil {
		t.Fatal(err)
	}
	if err := st.TrashMedia(ctx, mainItems["trashed"], store.LibraryFilter{AllLibraries: true}); err != nil {
		t.Fatal(err)
	}
	for _, progress := range []store.PlaybackProgress{
		{ProfileID: "profile-default", MediaID: mainItems["a"], PositionSeconds: 25, DurationSeconds: 100},
		{ProfileID: "profile-default", MediaID: mainItems["b"], PositionSeconds: 100, DurationSeconds: 100, Watched: true},
		{ProfileID: "profile-default", MediaID: mainItems["c"], PositionSeconds: 50, DurationSeconds: 100},
		{ProfileID: "profile-default", MediaID: mainItems["d"], PositionSeconds: 40, DurationSeconds: 100, ChannelContext: true},
		{ProfileID: "profile-default", MediaID: mainItems["e"], PositionSeconds: 75, DurationSeconds: 100},
	} {
		if err := st.UpsertPlaybackProgress(ctx, progress, progress.Watched, store.ResumePolicy{Class: store.MediaClassVideo}); err != nil {
			t.Fatal(err)
		}
	}

	scope := auth.Scope{ProfileID: "profile-default", AllLibraries: true}
	document, err := svc.Document(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	var sections []manifest.Section
	for _, layout := range document.Layouts {
		if layout.ID == "layout-layout-fixture" {
			sections = layout.Sections
		}
	}
	if len(sections) != 4 || sections[0].Source.CreditRole != "lead" || sections[1].ProgressFilter != "in-progress" ||
		sections[1].SortKey != "person-relation" || sections[1].SortCreditRole != "lead" || sections[2].SortKey != "ordered-container-position" ||
		sections[3].SortKey != "" || sections[3].ProgressFilter != "" || sections[3].Source.CreditRole != "" {
		t.Fatalf("section declarations = %+v", sections)
	}

	// Read each page through the HTTP GraphQL binding, using its manifest echo.
	const sourceQuery = `query($kind: String, $entityKind: String, $creditRole: String, $progressFilter: String, $sortKey: String, $sortCreditRole: String, $libraryID: String, $entityID: String, $offset: Int) {
		sourceItems(kind: $kind, entityKind: $entityKind, creditRole: $creditRole, progressFilter: $progressFilter, sortKey: $sortKey, sortCreditRole: $sortCreditRole, libraryID: $libraryID, entityID: $entityID, offset: $offset, limit: 1) { id }
	}`
	checkPages := func(t *testing.T, vars map[string]any, want []store.MediaID) {
		t.Helper()
		for offset := range len(want) + 1 {
			vars["offset"] = offset
			reply := postHomeStudioJSON(t, h, sourceQuery, vars)
			if errs, _ := reply["errors"].([]any); len(errs) > 0 {
				t.Fatalf("page %d: %v", offset, errs)
			}
			rows := reply["data"].(map[string]any)["sourceItems"].([]any)
			if offset == len(want) {
				if len(rows) != 0 {
					t.Fatalf("expected empty final page, got %v", rows)
				}
			} else if len(rows) != 1 || rows[0].(map[string]any)["id"] != string(want[offset]) {
				t.Fatalf("page %d = %v, want %s", offset, rows, want[offset])
			}
		}
	}
	gammas := []store.MediaID{mainItems["c"], mainItems["e"]}
	slices.Sort(gammas)
	t.Run("credit role", func(t *testing.T) {
		checkPages(t, map[string]any{"kind": "entity-items", "entityKind": "contributor", "creditRole": sections[0].Source.CreditRole},
			[]store.MediaID{"credit-a", "credit-z"})
	})
	t.Run("person relation and progress", func(t *testing.T) {
		checkPages(t, map[string]any{"kind": "all-items", "libraryID": library.ID, "progressFilter": sections[1].ProgressFilter,
			"sortKey": sections[1].SortKey, "sortCreditRole": sections[1].SortCreditRole},
			append(slices.Clone(gammas), mainItems["a"]))
		checkPages(t, map[string]any{"kind": "all-items", "libraryID": library.ID, "sortKey": sections[1].SortKey, "sortCreditRole": sections[1].SortCreditRole},
			append(slices.Clone(gammas), mainItems["a"], mainItems["b"], mainItems["d"]))
	})
	t.Run("progress states", func(t *testing.T) {
		checkPages(t, map[string]any{"kind": "all-items", "libraryID": library.ID, "progressFilter": "finished"}, []store.MediaID{mainItems["b"]})
		checkPages(t, map[string]any{"kind": "all-items", "libraryID": library.ID, "progressFilter": "not-started"}, []store.MediaID{mainItems["d"]})
		items, err := h.sourceItems(ctx, auth.Scope{ProfileID: "other-profile", AllLibraries: true}, request{Variables: map[string]any{
			"kind": "all-items", "libraryID": string(library.ID), "progressFilter": "finished",
		}})
		if err != nil || len(items) != 0 {
			t.Fatalf("other Profile's finished items = %v, error %v", items, err)
		}
	})
	t.Run("ordered position", func(t *testing.T) {
		checkPages(t, map[string]any{"kind": "all-items", "libraryID": library.ID, "sortKey": sections[2].SortKey},
			[]store.MediaID{mainItems["b"], mainItems["a"], mainItems["c"], mainItems["d"], mainItems["e"]})
	})
	t.Run("ordinary container progress", func(t *testing.T) {
		checkPages(t, map[string]any{"kind": "entity-items", "libraryID": library.ID, "entityKind": "holder", "progressFilter": "in-progress"},
			[]store.MediaID{"order-parent"})
	})
	t.Run("ordered position stays within the requested parent", func(t *testing.T) {
		if err := st.UpsertEntity(ctx, store.Entity{ID: "another-parent", LibraryID: library.ID, Kind: "holder", Title: "Another"}); err != nil {
			t.Fatal(err)
		}
		if err := st.UpsertEntityRelation(ctx, store.EntityRelation{
			FromEntityID: "another-parent", Name: "holds", ToMediaID: mainItems["a"], SortOrder: &zero,
		}); err != nil {
			t.Fatal(err)
		}
		checkPages(t, map[string]any{"kind": "entity-media", "entityID": "order-parent", "libraryID": library.ID, "sortKey": sections[2].SortKey},
			[]store.MediaID{mainItems["b"], mainItems["a"], mainItems["c"]})
	})
	t.Run("fallback", func(t *testing.T) {
		checkPages(t, map[string]any{"kind": "all-items", "libraryID": library.ID},
			append([]store.MediaID{mainItems["a"], mainItems["b"], mainItems["d"]}, gammas...))
		checkPages(t, map[string]any{"kind": "entity-items", "libraryID": library.ID, "entityKind": "contributor"},
			[]store.MediaID{"credit-trash", "credit-guest", "credit-a", "credit-empty", "credit-z"})
	})
	t.Run("explicit progress overrides hide watched", func(t *testing.T) {
		if err := st.SetClientPref(ctx, "profile-default", store.ProfileHideWatchedPrefKey, "on", time.Now()); err != nil {
			t.Fatal(err)
		}
		checkPages(t, map[string]any{"kind": "all-items", "libraryID": library.ID, "progressFilter": "finished"}, []store.MediaID{mainItems["b"]})
		checkPages(t, map[string]any{"kind": "all-items", "libraryID": library.ID},
			append([]store.MediaID{mainItems["a"], mainItems["d"]}, gammas...))
	})

}
