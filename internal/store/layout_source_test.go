package store

import (
	"context"
	"database/sql"
	"slices"
	"testing"
	"time"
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

	if err := st.UpsertMediaFields(ctx, plainID, []MediaField{
		{Name: certificationField, Type: EntityFieldText, Text: "allowed"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertMediaFields(ctx, protectedID, []MediaField{
		{Name: certificationField, Type: EntityFieldText, Text: "blocked"},
	}); err != nil {
		t.Fatal(err)
	}
	filter.Certification = []CertificationConstraint{{PluginID: pluginID, Allowed: []string{"allowed"}, Locked: true}}
	grid.Offset = 0
	check(grid, protectedID)
	filter.PlaybackGate = true
	check(grid, plainID)
	filter.PlaybackGate, filter.Certification = false, nil

	// A mute on the protected entity removes its Media before either page.
	if err := st.SetMute(ctx, grid.ProfileID, MuteKindEntity, "Ada", false, true); err != nil {
		t.Fatal(err)
	}
	// A cursor must leave the catalog pool available for relation lookups
	// even when every ordinary read connection is accounted for.
	st.catalogR.SetMaxOpenConns(1)
	st.encryptedDBs[protected.ID].reader.SetMaxOpenConns(1)
	muteCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ctx = muteCtx
	grid.Offset = 0
	check(grid, plainID)
	grid.Offset = 1
	check(grid)
	grid.Limit, grid.Offset = 0, 0

	if err := st.SealEncryptedLibraryDB(ctx, protected.ID, cipher); err != nil {
		t.Fatal(err)
	}
	check(people, "Zed")
	check(grid, plainID)
}

func TestLayoutGridScalarSortsBeforePaging(t *testing.T) {
	ctx := t.Context()
	st, err := Open(ctx, migratedDataDir(t), Options{SeedDevelopmentData: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	const profile = ProfileID("profile-default")
	lib, err := st.CreateLibrary(ctx, "Grid", false, "", profile)
	if err != nil {
		t.Fatal(err)
	}
	filter := LibraryFilter{AllowedIDs: []LibraryID{lib.ID}}
	var ids []MediaID
	for _, item := range []struct {
		title                         string
		year, duration, rating, plays int
		score                         float64
		releaseYear, playYear         int
	}{
		{"A", 2010, 200, 8, 0, 8, 0, 0},
		{"B", 2020, 100, 6, 5, 9, 1990, 2022},
		{"C", 2000, 300, 10, 3, 7, 2005, 2023},
	} {
		in := encryptedImport(lib.ID, "sha256:layout-sort-"+item.title, "/layout/"+item.title+".mkv")
		in.Title, in.Year, in.DurationSecondsHint = item.title, item.year, item.duration
		media, _, err := st.ImportMediaFile(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, media.ID)
		fields := []MediaField{{Name: audienceScoreField, Type: EntityFieldNumber, Number: item.score}}
		if item.releaseYear != 0 {
			fields = append(fields, MediaField{Name: releaseDateField, Type: EntityFieldDate, Date: time.Date(item.releaseYear, 1, 1, 0, 0, 0, 0, time.UTC)})
		}
		if err := st.UpsertMediaFields(ctx, media.ID, fields); err != nil {
			t.Fatal(err)
		}
		if err := st.SetItemRating(ctx, profile, ItemTarget{MediaID: media.ID}, item.rating, filter); err != nil {
			t.Fatal(err)
		}
		if item.playYear != 0 {
			if err := st.ApplyImportedPlays(ctx, profile, media.ID, item.plays, time.Date(item.playYear, 1, 1, 0, 0, 0, 0, time.UTC), EngagementProvenance{}); err != nil {
				t.Fatal(err)
			}
		} else if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{
			ProfileID: profile, MediaID: media.ID, PositionSeconds: 20, DurationSeconds: item.duration,
		}, false, ResumePolicy{Class: MediaClassVideo}); err != nil {
			t.Fatal(err)
		}
	}
	for sortKey, order := range map[string][]int{
		"title":           {0, 1, 2},
		"year":            {2, 0, 1},
		"added":           {2, 1, 0},
		"duration":        {1, 0, 2},
		"last-watched":    {0, 2, 1},
		"random":          {1, 2, 0},
		"rating":          {2, 0, 1},
		"release-date":    {1, 2, 0},
		"audience-score":  {1, 0, 2},
		"plays":           {1, 2, 0},
		"recently-added":  {2, 1, 0},
		"recently-played": {2, 1, 0},
	} {
		t.Run(sortKey, func(t *testing.T) {
			for offset, index := range order {
				items, err := st.SourceItems(ctx, filter, SourceQuery{
					Kind: "all-items", ProfileID: profile, Seed: "layout-0", Limit: 1, Offset: offset,
					Layout: LayoutSourceOptions{SortKey: sortKey},
				})
				if err != nil || len(items) != 1 || items[0].ID != ids[index] {
					t.Fatalf("offset %d: got %v, err %v, want %s", offset, items, err, ids[index])
				}
			}
		})
	}
}

func TestLayoutCursorMergeStopsAtFilteredPage(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var heads layoutCursorHeap
	// The invalid tail rows fail Scan if the merge drains a cursor or reads
	// the page's last cursor ahead unnecessarily.
	for _, statement := range []string{
		`SELECT 'a', 'media', 'Z', 'public', 1, '', 'z', 0, 0, 'a', 0
		 UNION ALL SELECT 'c', 'media', 'X', 'public', 1, '', 'x', 0, 0, 'c', 0
		 UNION ALL SELECT 'e', 'media', 'V', 'public', 'unread', '', 'v', 0, 0, 'e', 0`,
		`SELECT 'b', 'media', 'Y', 'protected', 1, '', 'y', 0, 0, 'b', 0
		 UNION ALL SELECT 'd', 'media', 'W', 'protected', 1, '', 'w', 0, 0, 'd', 0
		 UNION ALL SELECT 'f', 'media', 'U', 'protected', 'unread', '', 'u', 0, 0, 'f', 0`,
	} {
		rows, err := db.QueryContext(t.Context(), statement)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		if err := heads.advance(&layoutSourceCursor{rows: rows, ranked: true}); err != nil {
			t.Fatal(err)
		}
	}
	var merged []MediaID
	page, err := heads.page(func(items []SourceItem) ([]SourceItem, error) {
		for _, item := range items {
			merged = append(merged, item.ID)
		}
		return slices.DeleteFunc(items, func(item SourceItem) bool { return item.ID == "a" }), nil
	}, 1, 1)
	if err != nil || !slices.Equal(merged, []MediaID{"a", "b", "c"}) || len(page) != 1 || page[0].ID != "c" {
		t.Fatalf("merged %v, page %v, err %v", merged, page, err)
	}
}
