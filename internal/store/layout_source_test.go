package store

import (
	"slices"
	"testing"
)

func TestLayoutSourceOptionsUseProtectedCatalog(t *testing.T) {
	ctx := t.Context()
	st, err := Open(ctx, migratedDataDir(t), Options{SeedDevelopmentData: true, EnableEncryptedLibraryDBLifecycle: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	const pluginID = "layout-fixture"
	plain, err := st.CreateLibrary(ctx, "Plain", false, pluginID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	protected, err := st.CreateLibrary(ctx, "Protected", false, pluginID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	cipher := copyEncryptedLibraryDBCipher{}
	if err := st.SetLibraryBacking(ctx, protected.ID, false, true); err != nil {
		t.Fatal(err)
	}
	if err := st.UnsealEncryptedLibraryDB(ctx, protected.ID, cipher); err != nil {
		t.Fatal(err)
	}

	createCredit := func(library LibraryID, title, person string) MediaID {
		t.Helper()
		input := encryptedImport(library, "sha256:layout-"+title, "/layout/"+title+".mkv")
		input.Title = title
		media, _, err := st.ImportMediaFile(ctx, input)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.UpsertEntity(ctx, Entity{ID: EntityID(person), Kind: "contributor", Title: person, LibraryID: library}); err != nil {
			t.Fatal(err)
		}
		if err := st.UpsertEntityRelation(ctx, EntityRelation{
			FromEntityID: EntityID(person), ToMediaID: media.ID, Name: "credit", Attributes: map[string]string{"role": "lead"},
		}); err != nil {
			t.Fatal(err)
		}
		return media.ID
	}
	plainID := createCredit(plain.ID, "Alpha", "Zed")
	protectedID := createCredit(protected.ID, "Zeta", "Ada")
	filter := LibraryFilter{AllowedIDs: []LibraryID{plain.ID, protected.ID}}
	plugins := map[string]LayoutSourcePlugin{
		pluginID: {
			CreditRelations: []string{"credit"},
			SortRelations:   []LayoutSortRelation{{Kind: "contributor", Name: "credit", TargetKind: "media", CreditRole: "lead"}},
		},
	}
	people := SourceQuery{Kind: "entity-items", EntityKind: "contributor", Layout: LayoutSourceOptions{CreditRole: "lead", Plugins: plugins}}
	grid := SourceQuery{Kind: "all-items", ProfileID: "profile-default",
		Layout: LayoutSourceOptions{ProgressFilter: "not-started", SortKey: LayoutSortPersonRelation, Plugins: plugins}}
	check := func(query SourceQuery, want ...MediaID) {
		t.Helper()
		items, err := st.SourceItems(ctx, filter, query)
		if err != nil {
			t.Fatal(err)
		}
		var got []MediaID
		for _, item := range items {
			got = append(got, item.ID)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("%s IDs = %v, want %v", query.Kind, got, want)
		}
	}
	check(people, "Ada", "Zed")
	check(grid, protectedID, plainID)
	grid.Limit, grid.Offset = 1, 1
	check(grid, plainID)
	grid.Limit, grid.Offset = 0, 0

	if err := st.SealEncryptedLibraryDB(ctx, protected.ID, cipher); err != nil {
		t.Fatal(err)
	}
	check(people, "Zed")
	check(grid, plainID)
}
