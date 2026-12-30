package graph

import (
	"maps"
	"reflect"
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
	t.Parallel()
	h := &Handler{}
	for _, sortKey := range sdk.GridSortKeys() {
		options := h.layoutSourceOptions(gridSourceSettings{sort: manifest.SortKeySpec{SortKey: sortKey}})
		if options.SortKey != sortKey {
			t.Errorf("sort key %q reached the store as %q", sortKey, options.SortKey)
		}
	}
}

func TestLayoutSectionSourceOptions(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := t.Context()
	progressChoices := []string{"any", "not-started", "in-progress", "finished"}
	byAuthor := sdk.SortKeySpec{SortKey: "person-relation", SortCreditRole: "author"}
	byNarrator := sdk.SortKeySpec{SortKey: "person-relation", SortCreditRole: "narrator"}
	bundle := plugin.Bundle{
		ID: "layout-fixture", Version: "0.1.0", DisplayName: plugin.L("Entries"), MediaLabel: plugin.L("Entry"),
		MediaFields: []plugin.FieldSpec{{Name: "selection", Type: "text", Label: plugin.L("Selection"), Filterable: true}},
		CreditRoles: []plugin.CreditRoleSpec{{ID: "author", Label: plugin.L("Author")}, {ID: "narrator", Label: plugin.L("Narrator")}},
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
				Kind: "entity-items", EntityKind: "contributor", CreditRole: "author",
			}},
			{ID: "working", Kind: "grid", Title: plugin.L("Working"), ProgressFilter: "in-progress",
				SortKey: "person-relation", SortCreditRole: "author", Source: plugin.SourceSpec{Kind: "all-items"}},
			{ID: "ordered", Kind: "grid", Title: plugin.L("Ordered"),
				SortKey: "ordered-container-position", Source: plugin.SourceSpec{Kind: "all-items"}},
			{ID: "all", Kind: "grid", Title: plugin.L("All"), Source: plugin.SourceSpec{Kind: "all-items"}},
			{ID: "selectable", Kind: "grid", Title: plugin.L("Selectable"), Source: plugin.SourceSpec{Kind: "all-items"},
				ProgressFilterOptions: progressChoices, DefaultProgressFilter: "in-progress",
				SortKeyOptions: []sdk.SortKeySpec{byAuthor, byNarrator}, DefaultSortKey: &byAuthor},
			{ID: "filtered", Kind: "grid", Title: plugin.L("Filtered"), Source: plugin.SourceSpec{
				Kind: "all-items", FieldFilters: map[string]any{"selection": "included"},
				EntityFilter: &plugin.EntityFilter{Kind: "group", Name: "Selection"},
			}, ProgressFilterOptions: progressChoices, DefaultProgressFilter: "any"},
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
		{ID: "selection", LibraryID: library.ID, Kind: "group", Title: "Selection"},
	} {
		if err := st.UpsertEntity(ctx, entity); err != nil {
			t.Fatal(err)
		}
	}
	one, two, zero := 1, 2, 0
	for _, relation := range []store.EntityRelation{
		{FromEntityID: "credit-a", Name: "credit", ToMediaID: mainItems["c"], Attributes: map[string]string{"role": "narrator, author"}},
		{FromEntityID: "credit-a", Name: "credit", ToMediaID: mainItems["e"], Attributes: map[string]string{"role": "author"}},
		{FromEntityID: "credit-z", Name: "credit", ToMediaID: mainItems["a"], Attributes: map[string]string{"role": "author"}},
		{FromEntityID: "credit-z", Name: "credit", ToMediaID: mainItems["c"], Attributes: map[string]string{"role": "author"}},
		{FromEntityID: "credit-guest", Name: "credit", ToMediaID: mainItems["b"], Attributes: map[string]string{"role": "narrator"}},
		{FromEntityID: "credit-empty", Name: "credit", ToMediaID: mainItems["d"], Attributes: map[string]string{"role": "co-author"}},
		{FromEntityID: "credit-trash", Name: "credit", ToMediaID: mainItems["trashed"], Attributes: map[string]string{"role": "author"}},
		{FromEntityID: "credit-other", Name: "credit", ToMediaID: mainItems["other"], Attributes: map[string]string{"role": "author"}},
		{FromEntityID: "order-parent", Name: "holds", ToMediaID: mainItems["a"], SortOrder: &two},
		{FromEntityID: "order-parent", Name: "holds", ToMediaID: mainItems["b"], SortOrder: &one},
		{FromEntityID: "order-parent", Name: "holds", ToMediaID: mainItems["c"]},
		{FromEntityID: "unordered-parent", Name: "holds", ToMediaID: mainItems["d"], SortOrder: &zero},
		{FromEntityID: "selection", Name: "holds", ToMediaID: mainItems["b"]},
		{FromEntityID: "selection", Name: "holds", ToMediaID: mainItems["c"]},
		{FromEntityID: "selection", Name: "holds", ToMediaID: mainItems["e"]},
	} {
		if err := st.UpsertEntityRelation(ctx, relation); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.UpsertMediaFields(ctx, mainItems["c"], []store.MediaField{{Name: "ordinal", Type: store.EntityFieldNumber, Number: 3}}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b", "c"} {
		if err := st.UpsertMediaFields(ctx, mainItems[name], []store.MediaField{{Name: "selection", Type: store.EntityFieldText, Text: "included"}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"a", "b", "c", "e"} {
		summary := "Shared catalogue keyword"
		if err := st.UpdateMediaMetadata(ctx, mainItems[name], store.MediaMetadata{Summary: &summary}); err != nil {
			t.Fatal(err)
		}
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
	if len(sections) != 6 || sections[0].Source.CreditRole != "author" || sections[1].ProgressFilter != "in-progress" ||
		sections[1].SortKey != "person-relation" || sections[1].SortCreditRole != "author" || sections[2].SortKey != "ordered-container-position" ||
		sections[3].SortKey != "" || sections[3].ProgressFilter != "" || sections[3].Source.CreditRole != "" {
		t.Fatalf("section declarations = %+v", sections)
	}
	t.Run("grid choice declaration on the wire", func(t *testing.T) {
		reply := postHomeStudioJSON(t, h, `query { navigationManifest { layouts { id sections {
			id progressFilterOptions defaultProgressFilter sortKeyOptions { sortKey sortCreditRole } defaultSortKey { sortKey sortCreditRole }
		} } } }`, nil)
		if errs, _ := reply["errors"].([]any); len(errs) > 0 {
			t.Fatal(errs)
		}
		layouts := reply["data"].(map[string]any)["navigationManifest"].(map[string]any)["layouts"].([]any)
		for _, raw := range layouts {
			layout := raw.(map[string]any)
			if layout["id"] != "layout-layout-fixture" {
				continue
			}
			grids := layout["sections"].([]any)
			wantAuthor := map[string]any{"sortKey": "person-relation", "sortCreditRole": "author"}
			wantNarrator := map[string]any{"sortKey": "person-relation", "sortCreditRole": "narrator"}
			grid := grids[4].(map[string]any)
			if grid["id"] != "selectable" || grid["defaultProgressFilter"] != "in-progress" ||
				!reflect.DeepEqual(grid["progressFilterOptions"], []any{"any", "not-started", "in-progress", "finished"}) ||
				!reflect.DeepEqual(grid["defaultSortKey"], wantAuthor) ||
				!reflect.DeepEqual(grid["sortKeyOptions"], []any{wantAuthor, wantNarrator}) {
				t.Fatalf("selectable grid = %v", grid)
			}
			fixed := grids[1].(map[string]any)
			for _, field := range []string{"progressFilterOptions", "defaultProgressFilter", "sortKeyOptions", "defaultSortKey"} {
				if fixed[field] != nil {
					t.Errorf("fixed grid contains %s = %v", field, fixed[field])
				}
			}
			return
		}
		t.Fatal("fixture layout missing from Navigation Manifest")
	})

	// Read each page through the HTTP GraphQL binding, using its manifest echo.
	const sourceQuery = `query($kind: String, $entityKind: String, $creditRole: String, $progressFilter: String, $sortKey: String, $sortCreditRole: String, $libraryID: String, $entityID: String, $layoutID: String, $sectionID: String, $query: String, $offset: Int) {
		sourceItems(kind: $kind, entityKind: $entityKind, creditRole: $creditRole, progressFilter: $progressFilter, sortKey: $sortKey, sortCreditRole: $sortCreditRole, libraryID: $libraryID, entityID: $entityID, layoutID: $layoutID, sectionID: $sectionID, query: $query, offset: $offset, limit: 1) { id }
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
	inProgress := append(slices.Clone(gammas), mainItems["a"])
	allByAuthor := append(slices.Clone(inProgress), mainItems["b"], mainItems["d"])
	gridVars := func(sectionID string, choices map[string]any) map[string]any {
		vars := map[string]any{"libraryID": library.ID, "layoutID": "layout-layout-fixture", "sectionID": sectionID}
		maps.Copy(vars, choices)
		return vars
	}
	t.Run("selectable defaults and progress choices", func(t *testing.T) {
		for _, tc := range []struct {
			choice string
			want   []store.MediaID
		}{
			{"", inProgress},
			{"any", allByAuthor},
			{"not-started", []store.MediaID{mainItems["d"]}},
			{"in-progress", inProgress},
			{"finished", []store.MediaID{mainItems["b"]}},
		} {
			vars := gridVars("selectable", nil)
			if tc.choice != "" {
				vars["progressFilter"] = tc.choice
			}
			checkPages(t, vars, tc.want)
		}
	})
	t.Run("selectable person sort keys", func(t *testing.T) {
		checkPages(t, gridVars("selectable", map[string]any{
			"progressFilter": "any", "sortKey": "person-relation", "sortCreditRole": "author",
		}), allByAuthor)
		checkPages(t, gridVars("selectable", map[string]any{
			"progressFilter": "any", "sortKey": "person-relation", "sortCreditRole": "narrator",
		}), []store.MediaID{mainItems["b"], mainItems["c"], mainItems["a"], mainItems["d"], mainItems["e"]})
	})
	t.Run("section search pages the selected results", func(t *testing.T) {
		checkPages(t, gridVars("selectable", map[string]any{"query": "Gamma", "progressFilter": "any"}), gammas)
	})
	t.Run("section search applies declared predicates and progress before paging", func(t *testing.T) {
		checkPages(t, gridVars("filtered", map[string]any{"query": "Gamma"}), []store.MediaID{mainItems["c"]})
		checkPages(t, gridVars("filtered", map[string]any{"query": "keyword"}), []store.MediaID{mainItems["b"], mainItems["c"]})
		checkPages(t, gridVars("filtered", map[string]any{"query": "keyword", "progressFilter": "in-progress"}), []store.MediaID{mainItems["c"]})
		checkPages(t, gridVars("filtered", map[string]any{"query": "keyword", "progressFilter": "finished"}), []store.MediaID{mainItems["b"]})
		checkPages(t, map[string]any{"kind": "all-items", "libraryID": library.ID, "query": "Gamma"}, gammas)
	})
	t.Run("batched grid choices stay on their field", func(t *testing.T) {
		const query = `query($libraryID: String, $progressFilter: String) {
			initial: sourceItems(libraryID: $libraryID, layoutID: "layout-layout-fixture", sectionID: "selectable", limit: 1) { id }
			chosen: sourceItems(libraryID: $libraryID, layoutID: "layout-layout-fixture", sectionID: "selectable", progressFilter: $progressFilter, limit: 1) { id }
		}`
		reply := postHomeStudioJSON(t, h, query, map[string]any{"libraryID": library.ID, "progressFilter": "finished"})
		if errs, _ := reply["errors"].([]any); len(errs) > 0 {
			t.Fatal(errs)
		}
		data := reply["data"].(map[string]any)
		for alias, want := range map[string]store.MediaID{"initial": inProgress[0], "chosen": mainItems["b"]} {
			rows := data[alias].([]any)
			if len(rows) != 1 || rows[0].(map[string]any)["id"] != string(want) {
				t.Errorf("%s = %v, want %s", alias, rows, want)
			}
		}
	})
	t.Run("fixed grid uses fixed settings", func(t *testing.T) {
		checkPages(t, gridVars("working", nil), inProgress)
		checkPages(t, gridVars("working", map[string]any{
			"progressFilter": "in-progress", "sortKey": "person-relation", "sortCreditRole": "author",
		}), inProgress)
	})
	t.Run("invalid section requests return typed errors", func(t *testing.T) {
		for _, tc := range []struct {
			section string
			args    map[string]any
			code    ErrorCode
		}{
			{"selectable", map[string]any{"progressFilter": "started"}, ErrorCodeInvalid},
			{"selectable", map[string]any{"progressFilter": ""}, ErrorCodeInvalid},
			{"selectable", map[string]any{"sortKey": "title"}, ErrorCodeInvalid},
			{"selectable", map[string]any{"sortKey": "person-relation"}, ErrorCodeInvalid},
			{"selectable", map[string]any{"sortCreditRole": "narrator"}, ErrorCodeInvalid},
			{"selectable", map[string]any{"sortKey": "person-relation", "sortCreditRole": "other"}, ErrorCodeInvalid},
			{"selectable", map[string]any{"kind": "favorites"}, ErrorCodeInvalid},
			{"selectable", map[string]any{"layoutID": nil}, ErrorCodeInvalid},
			{"selectable", map[string]any{"libraryID": other.ID}, ErrorCodeNotFound},
			{"working", map[string]any{"progressFilter": "any"}, ErrorCodeInvalid},
			{"working", map[string]any{"sortKey": "person-relation", "sortCreditRole": "narrator"}, ErrorCodeInvalid},
			{"all", map[string]any{"progressFilter": "finished"}, ErrorCodeInvalid},
		} {
			reply := postHomeStudioJSON(t, h, sourceQuery, gridVars(tc.section, tc.args))
			errs, _ := reply["errors"].([]any)
			if len(errs) != 1 || wireErrorCode(t, errs[0].(map[string]any)) != string(tc.code) {
				t.Errorf("section %q with %v = %v, want %s", tc.section, tc.args, reply, tc.code)
			}
		}
	})
	t.Run("credit role", func(t *testing.T) {
		checkPages(t, map[string]any{"kind": "entity-items", "entityKind": "contributor", "creditRole": sections[0].Source.CreditRole},
			[]store.MediaID{"credit-a", "credit-z"})
	})
	t.Run("person relation and progress", func(t *testing.T) {
		checkPages(t, map[string]any{"kind": "all-items", "libraryID": library.ID, "progressFilter": sections[1].ProgressFilter,
			"sortKey": sections[1].SortKey, "sortCreditRole": sections[1].SortCreditRole},
			inProgress)
		checkPages(t, map[string]any{"kind": "all-items", "libraryID": library.ID, "sortKey": sections[1].SortKey, "sortCreditRole": sections[1].SortCreditRole},
			allByAuthor)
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
		checkPages(t, gridVars("selectable", map[string]any{"progressFilter": "any"}), allByAuthor)
		checkPages(t, map[string]any{"kind": "all-items", "libraryID": library.ID, "progressFilter": "any"},
			append([]store.MediaID{mainItems["a"], mainItems["b"], mainItems["d"]}, gammas...))
		checkPages(t, map[string]any{"kind": "all-items", "libraryID": library.ID},
			append([]store.MediaID{mainItems["a"], mainItems["d"]}, gammas...))
	})

}
