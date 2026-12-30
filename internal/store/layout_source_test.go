package store

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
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
		input.Summary = "Shared summary"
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
			t.Fatalf("%s query %q IDs = %v, want %v", query.Kind, query.Query, got, want)
		}
	}
	check(people, "Ada", "Zed")
	check(grid, protectedID, plainID)
	if err := st.ReplaceMediaFieldSearchPolicies(ctx, []MediaFieldSearchPolicy{{
		PluginID: pluginID, Field: "note", Type: EntityFieldText, Searchable: true,
	}}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []MediaID{plainID, protectedID} {
		if err := st.UpsertMediaFields(ctx, id, []MediaField{{Name: "note", Type: EntityFieldText, Text: "Shared annotation"}}); err != nil {
			t.Fatal(err)
		}
	}
	search := SourceQuery{Kind: "all-items", SectionAddressed: true, EntityFilter: &EntityFilter{Kind: "contributor", Name: "Ada"},
		FieldFilters: map[string]any{"note": "Shared annotation"}}
	for _, keyword := range []string{"Zeta", "summary", "annotation"} {
		search.Query = keyword
		check(search, protectedID)
	}
	search.EntityKind = "contributor"
	check(search)
	search.EntityKind = ""
	search.SectionAddressed = false
	check(search, plainID, protectedID)
	search.SectionAddressed = true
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
	check(search)
}

func TestLayoutGridScalarSortsBeforePaging(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var heads layoutCursorHeap
	// The streams interleave on the relation key. Batches start at the
	// requested window and double after rejections. Reading past the batch
	// that fills the page encounters an invalid row.
	for start, library := range []string{"public", "protected"} {
		rows, err := db.QueryContext(t.Context(), `
			WITH RECURSIVE sequence(i) AS (
				SELECT ? UNION ALL SELECT i + 2 FROM sequence WHERE i < 1012
			)
			SELECT printf('%04d', i), 'media', 'Title', ?,
			       CASE WHEN i >= 1012 THEN 'unread' ELSE 1 END, '', 'title', 0, 0, '', i
			FROM sequence
		`, start, library)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		if err := heads.advance(&layoutSourceCursor{rows: rows, ranked: true}); err != nil {
			t.Fatal(err)
		}
	}
	var merged int
	var sizes []int
	page, err := heads.page(func(items []SourceItem) ([]SourceItem, error) {
		sizes = append(sizes, len(items))
		for _, item := range items {
			if want := MediaID(fmt.Sprintf("%04d", merged)); item.ID != want {
				t.Fatalf("merged %q, want %q", item.ID, want)
			}
			merged++
		}
		return slices.DeleteFunc(items, func(item SourceItem) bool {
			return item.ID != "0501" && item.ID < "0997"
		}), nil
	}, 1, 1)
	if err != nil || !slices.Equal(sizes, []int{2, 4, 8, 16, 32, 64, 128, 256, 500}) || len(page) != 1 || page[0].ID != "0997" {
		t.Fatalf("batch sizes %v, page %v, err %v", sizes, page, err)
	}
}

func TestLayoutCatalogTitleCursorUsesIndex(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	const library = LibraryID("library-local")
	query := SourceQuery{Kind: "all-items", Layout: LayoutSourceOptions{ProgressFilter: "not-started"}}
	filter := LibraryFilter{AllowedIDs: []LibraryID{library}}
	libraries, err := st.layoutSourceLibrariesLocked(ctx, filter, query.Layout)
	if err != nil {
		t.Fatal(err)
	}
	statement, args, err := st.layoutCatalogSelection(query, filter, false, []LibraryID{library}, libraries)
	if err != nil {
		t.Fatal(err)
	}
	// #nosec G202 -- generated catalog SQL uses bound values.
	rows, err := st.catalogR.QueryContext(ctx, "EXPLAIN QUERY PLAN "+orderLayoutTitleSelection(statement), args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var steps []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		steps = append(steps, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	plan := strings.Join(steps, "\n")
	if !strings.Contains(plan, "media_library_title_nocase_idx") || strings.Contains(plan, "USE TEMP B-TREE FOR ORDER BY") {
		t.Fatalf("title cursor does not stream in index order:\n%s", plan)
	}
}

func TestLayoutEngagementHistoryScansVisibilityOnce(t *testing.T) {
	st := openSeeded(t)
	ctx := t.Context()
	const profile = ProfileID("layout-history")
	const library = LibraryID("library-local")
	const visibleCount, historyCount = 825, 1050
	if _, err := st.catalogW.ExecContext(ctx, `
		WITH RECURSIVE sequence(i) AS (
			SELECT 1 UNION ALL SELECT i + 1 FROM sequence WHERE i < ?
		)
		INSERT INTO media (id, library_id, title, duration_seconds, container, codec)
		SELECT printf('layout-history-%04d', i), ?, printf('Title %04d', i), 100, 'mkv', 'h264'
		FROM sequence
	`, visibleCount, library); err != nil {
		t.Fatal(err)
	}
	// The newest history rows no longer exist in the catalog.
	if _, err := st.eventsW.ExecContext(ctx, `
		WITH RECURSIVE sequence(i) AS (
			SELECT 1 UNION ALL SELECT i + 1 FROM sequence WHERE i < ?
		)
		INSERT INTO playback_progress
			(profile_id, media_id, position_seconds, duration_seconds, updated_at_ms, play_count, last_played_at_ms)
		SELECT ?, printf('layout-history-%04d', i), 20, 100, i, 1, i FROM sequence
	`, historyCount, profile); err != nil {
		t.Fatal(err)
	}
	installCountingCatalogReader(t, st)
	filter := LibraryFilter{AllowedIDs: []LibraryID{library}}
	query := SourceQuery{Kind: "recently-played", ProfileID: profile}

	restrictedQueryCount.Store(0)
	native, err := st.sourceItemsForKind(ctx, filter, query, -1, 0)
	if err != nil || len(native) != visibleCount {
		t.Fatalf("native history len = %d, err %v", len(native), err)
	}
	fullScanQueries := restrictedQueryCount.Load()
	query.Layout.SortKey = "title"
	restrictedQueryCount.Store(0)
	page, err := st.layoutSourceItemsLocked(ctx, filter, query, 1, 1)
	if err != nil || len(page) != 1 || page[0].ID != "layout-history-0002" {
		t.Fatalf("scalar history page = %v, err %v", page, err)
	}
	// One library lookup and two batches of sort keys beyond the single
	// native visibility scan. Reopening history repeats catalog lookups.
	if got, want := restrictedQueryCount.Load(), fullScanQueries+3; got != want {
		t.Fatalf("scalar history executed %d catalog queries, want %d", got, want)
	}

	query.Layout = LayoutSourceOptions{ProgressFilter: "in-progress"}
	restrictedQueryCount.Store(0)
	page, err = st.layoutSourceItemsLocked(ctx, filter, query, 1, 1)
	if err != nil || len(page) != 1 || page[0].ID != "layout-history-0824" {
		t.Fatalf("source-ordered history page = %v, err %v", page, err)
	}
	earlyQueries := restrictedQueryCount.Load()
	restrictedQueryCount.Store(0)
	if _, err := st.sourceItemsForKind(ctx, filter, query, 1, 1); err != nil {
		t.Fatal(err)
	}
	if want := restrictedQueryCount.Load() + 1; earlyQueries != want {
		t.Fatalf("source-ordered history executed %d catalog queries, want %d", earlyQueries, want)
	}
}

func addLayoutMember(t *testing.T, st *Store, library LibraryID, parent EntityID, title string) MediaID {
	t.Helper()
	ctx := t.Context()
	in := encryptedImport(library, "sha256:layout-member-"+title, "/layout/"+title+".mkv")
	in.Title = title
	media, _, err := st.ImportMediaFile(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertEntityRelation(ctx, EntityRelation{
		FromEntityID: parent, ToMediaID: media.ID, Name: "holds", SortOrder: new(0),
	}); err != nil {
		t.Fatal(err)
	}
	return media.ID
}

func TestLayoutEntityEngagementSortUsesVisibleMembers(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	const profile = ProfileID("profile-default")
	const plugin = "layout-fixture"
	library, err := st.CreateLibrary(ctx, "Layout", false, plugin, profile)
	if err != nil {
		t.Fatal(err)
	}
	for _, group := range []struct {
		id    EntityID
		title string
	}{{"group-a", "A"}, {"group-b", "C"}, {"group-c", "B"}} {
		if err := st.UpsertEntity(ctx, Entity{ID: group.id, LibraryID: library.ID, Kind: "container", Title: group.title}); err != nil {
			t.Fatal(err)
		}
	}
	for _, child := range []struct {
		group         EntityID
		title         string
		plays, update int
		lastPlay      any
		muted, denied bool
	}{
		{"group-a", "a-1", 2, 10, 10, false, false},
		{"group-a", "a-2", 3, 20, 20, false, false},
		{"group-a", "a-3", 0, 70, nil, false, false},
		{"group-a", "a-muted", 100, 100, 100, true, false},
		{"group-b", "b-1", 4, 40, 40, false, false},
		{"group-b", "b-denied", 200, 200, 200, false, true},
		{"group-c", "c-1", 6, 30, 30, false, false},
	} {
		id := addLayoutMember(t, st, library.ID, child.group, child.title)
		if _, err := st.eventsW.ExecContext(ctx, `
			INSERT INTO playback_progress
				(profile_id, media_id, watched, updated_at_ms, play_count, last_played_at_ms)
			VALUES (?, ?, 1, ?, ?, ?)
		`, profile, id, child.update, child.plays, child.lastPlay); err != nil {
			t.Fatal(err)
		}
		if child.muted {
			if err := st.SetMute(ctx, profile, MuteKindMedia, string(id), false, true); err != nil {
				t.Fatal(err)
			}
		}
		if child.denied {
			if err := st.UpsertMediaFields(ctx, id, []MediaField{{Name: certificationField, Type: EntityFieldText, Text: "blocked"}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	filter := LibraryFilter{
		AllowedIDs:    []LibraryID{library.ID},
		Certification: []CertificationConstraint{{PluginID: plugin, AllowUnrated: true}},
	}
	for _, source := range []SourceQuery{
		{Kind: "entity-items", EntityKind: "container", ProfileID: profile, Limit: 1},
		{Kind: "all-items", RollUp: &ContainerRollUp{DirectRelations: []string{"holds"}}, ProfileID: profile, Limit: 1},
	} {
		t.Run(source.Kind, func(t *testing.T) {
			for _, order := range []struct {
				key string
				ids []MediaID
			}{
				{layoutSortRecentlyPlayed, []MediaID{"group-b", "group-c", "group-a"}},
				{LibraryBrowseSortLastWatched, []MediaID{"group-a", "group-b", "group-c"}},
				{LibraryBrowseSortPlays, []MediaID{"group-c", "group-a", "group-b"}},
			} {
				t.Run(order.key, func(t *testing.T) {
					for offset, id := range order.ids {
						source.Offset = offset
						source.Layout.SortKey = order.key
						items, err := st.SourceItems(ctx, filter, source)
						if err != nil || len(items) != 1 || items[0].ID != id {
							t.Fatalf("offset %d: items %v, err %v, want card %s", offset, items, err, id)
						}
					}
				})
			}
		})
	}
}

func TestLayoutEngagementRechecksNestedMembership(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := openDemoSeeded(t)
	const profile = ProfileID("profile-demo-default")
	const card = EntityID("layout-open-card")
	const part = EntityID("layout-guarded-part")
	for _, entity := range []Entity{
		{ID: card, LibraryID: "library-demo-open", Kind: "layout-fixture", Title: "Card"},
		{ID: part, LibraryID: "library-demo-guarded", Kind: "container", Title: "Part"},
	} {
		if err := st.UpsertEntity(ctx, entity); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.catalogW.ExecContext(ctx, `
		INSERT INTO entity_relation (from_entity_id, relation, to_entity_id, to_media_id, sort_order)
		VALUES (?, 'contains', ?, NULL, 1), (?, 'contains', NULL, 'media-demo-sintel', 1),
		       (?, 'part-of', ?, NULL, NULL)
	`, card, part, part, part, card); err != nil {
		t.Fatal(err)
	}
	if _, err := st.eventsW.ExecContext(ctx, `
		INSERT INTO playback_progress (profile_id, media_id, watched, updated_at_ms)
		VALUES (?, 'media-demo-sintel', 1, 10)
		ON CONFLICT (profile_id, media_id) DO UPDATE SET watched = 1
	`, profile); err != nil {
		t.Fatal(err)
	}
	for _, query := range []SourceQuery{
		{Kind: "entity-items", EntityKind: "layout-fixture"},
		{Kind: "all-items", RollUp: &ContainerRollUp{ParentRelations: []string{"part-of"}, MemberRelations: []string{"contains"}}},
	} {
		t.Run(query.Kind, func(t *testing.T) {
			query.ProfileID = profile
			query.Layout.SortKey = LibraryBrowseSortPlays
			filter := LibraryFilter{AllLibraries: true, Revealed: true}
			items, err := st.SourceItems(ctx, filter, query)
			if err != nil {
				t.Fatal(err)
			}
			index := slices.IndexFunc(items, func(item SourceItem) bool { return item.ID == MediaID(card) })
			if index < 0 {
				t.Fatalf("revealed results lack card %s", card)
			}
			items = items[index : index+1]
			if err := st.AnnotateEngagement(ctx, profile, filter, items, nil); err != nil {
				t.Fatal(err)
			}
			if got := items[0].Engagement; got == nil || got.TotalCount != 1 || !got.Completed {
				t.Fatalf("revealed card engagement = %+v, want one finished member", got)
			}
			filter.Revealed = false
			if err := st.AnnotateEngagement(ctx, profile, filter, items, nil); err != nil {
				t.Fatal(err)
			}
			if got := items[0].Engagement; got != nil {
				t.Fatalf("unrevealed card engagement = %+v, want no state through the hidden part", got)
			}
		})
	}
}

func TestLayoutEngagementPreservesLibraryScopedRollUp(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := openSeeded(t)
	const profile = ProfileID("profile-default")
	const direct = EntityID("layout-direct")
	const parent = EntityID("layout-parent")
	other, err := st.CreateLibrary(ctx, "Other", false, "layout-fixture", profile)
	if err != nil {
		t.Fatal(err)
	}
	for _, entity := range []Entity{
		{ID: direct, LibraryID: "library-local", Kind: "container", Title: "Direct"},
		{ID: parent, LibraryID: other.ID, Kind: "container", Title: "Parent"},
	} {
		if err := st.UpsertEntity(ctx, entity); err != nil {
			t.Fatal(err)
		}
	}
	child := addLayoutMember(t, st, "library-local", direct, "finished-direct")
	if err := st.UpsertEntityRelation(ctx, EntityRelation{FromEntityID: direct, Name: "part-of", ToEntityID: parent}); err != nil {
		t.Fatal(err)
	}
	filter := LibraryFilter{AllLibraries: true}
	if _, err := st.SetItemWatched(ctx, profile, ItemTarget{MediaID: child}, true, filter); err != nil {
		t.Fatal(err)
	}
	query := SourceQuery{
		Kind:      "all-items",
		LibraryID: "library-local",
		ProfileID: profile,
		RollUp: &ContainerRollUp{
			MemberRelations: []string{"holds"},
			ParentRelations: []string{"part-of"},
			DirectRelations: []string{"holds"},
		},
		Layout: LayoutSourceOptions{ProgressFilter: "finished"},
	}
	items, err := st.SourceItems(ctx, filter, query)
	if err != nil || len(items) != 1 || items[0].ID != MediaID(direct) {
		t.Fatalf("library-scoped finished cards = %v, err %v, want %s", items, err, direct)
	}
	query.LibraryID = ""
	all, err := st.SourceItems(ctx, filter, query)
	if err != nil || len(all) != 1 || all[0].ID != MediaID(parent) {
		t.Fatalf("profile-scoped finished cards = %v, err %v, want %s", all, err, parent)
	}
	if err := st.AnnotateEngagement(ctx, profile, filter, items, nil); err != nil {
		t.Fatal(err)
	}
	if got := items[0].Engagement; got == nil || !got.Completed || got.TotalCount != 1 || got.RemainingCount != 0 {
		t.Fatalf("library-scoped card engagement = %+v, want one finished direct member", got)
	}
}

func TestLayoutEntityProgressMatchesVisibleCard(t *testing.T) {
	ctx := t.Context()
	st, err := Open(ctx, migratedDataDir(t), Options{SeedDevelopmentData: true, EnableEncryptedLibraryDBLifecycle: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	const profile = ProfileID("profile-default")
	const plugin = "layout-fixture"
	const card = EntityID("group-progress")
	library, err := st.CreateLibrary(ctx, "Protected progress", false, plugin, profile)
	if err != nil {
		t.Fatal(err)
	}
	cipher := copyEncryptedLibraryDBCipher{}
	if err := st.SetLibraryBacking(ctx, library.ID, false, true); err != nil {
		t.Fatal(err)
	}
	if err := st.UnsealEncryptedLibraryDB(ctx, library.ID, cipher); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertEntity(ctx, Entity{ID: card, Kind: "container", LibraryID: library.ID, Title: "Card"}); err != nil {
		t.Fatal(err)
	}

	finished := addLayoutMember(t, st, library.ID, card, "finished")
	muted := addLayoutMember(t, st, library.ID, card, "muted")
	denied := addLayoutMember(t, st, library.ID, card, "denied")
	if _, err := st.eventsW.ExecContext(ctx, `
		INSERT INTO playback_progress (profile_id, media_id, watched, updated_at_ms) VALUES (?, ?, 1, 10)
	`, profile, finished); err != nil {
		t.Fatal(err)
	}
	if err := st.SetMute(ctx, profile, MuteKindMedia, string(muted), false, true); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertMediaFields(ctx, denied, []MediaField{{Name: certificationField, Type: EntityFieldText, Text: "blocked"}}); err != nil {
		t.Fatal(err)
	}
	trashed := addLayoutMember(t, st, library.ID, card, "trashed")
	if moved, err := setMediaTrashedAt(ctx, st.encryptedDBs[library.ID].writer, trashed, time.Now()); err != nil || !moved {
		t.Fatalf("seed trashed member: moved %t, err %v", moved, err)
	}
	filter := LibraryFilter{
		AllowedIDs:    []LibraryID{library.ID},
		Certification: []CertificationConstraint{{PluginID: plugin, AllowUnrated: true}},
	}
	query := SourceQuery{
		Kind: "entity-items", EntityKind: "container", ProfileID: profile,
	}
	var items []SourceItem
	for _, layout := range []LayoutSourceOptions{
		{SortKey: LibraryBrowseSortTitle},
		{SortKey: LibraryBrowseSortPlays},
		{ProgressFilter: "finished"},
	} {
		query.Layout = layout
		items, err = st.SourceItems(ctx, filter, query)
		if err != nil || len(items) != 1 || items[0].ID != MediaID(card) {
			t.Fatalf("layout %+v: cards = %v, err %v, want %s", layout, items, err, card)
		}
		if err := st.AnnotateEngagement(ctx, profile, filter, items, nil); err != nil {
			t.Fatal(err)
		}
		if got := items[0].Engagement; got == nil || !got.Completed || got.TotalCount != 1 || got.RemainingCount != 0 {
			t.Fatalf("layout %+v: card engagement = %+v, want one finished member", layout, got)
		}
	}

	if err := st.SealEncryptedLibraryDB(ctx, library.ID, cipher); err != nil {
		t.Fatal(err)
	}
	if err := st.AnnotateEngagement(ctx, profile, filter, items, nil); err != nil {
		t.Fatal(err)
	}
	if got := items[0].Engagement; got != nil {
		t.Fatalf("sealed card engagement = %+v, want no playback state", got)
	}
}
