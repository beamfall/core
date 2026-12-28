package store

import (
	"context"
	"fmt"
	"testing"
)

func TestSearchPartitionWindowsBoundAndServeEveryVisiblePlane(t *testing.T) {
	t.Parallel()
	for _, partitions := range []int{1, 2, 3, 64, fuzzySearchScanLimit - 1, fuzzySearchScanLimit} {
		partitions := partitions
		t.Run(fmt.Sprint(partitions), func(t *testing.T) {
			t.Parallel()
			if err := validateSearchPartitionCount(partitions); err != nil {
				t.Fatal(err)
			}
			total, smallest, largest := 0, fuzzySearchScanLimit, 0
			for partition := range partitions {
				window := searchPartitionWindow(fuzzySearchScanLimit, partitions, partition)
				if window <= 0 {
					t.Fatalf("partition %d window = %d, want positive", partition, window)
				}
				total += window
				smallest = min(smallest, window)
				largest = max(largest, window)
			}
			if total != fuzzySearchScanLimit {
				t.Fatalf("aggregate window = %d, want %d", total, fuzzySearchScanLimit)
			}
			if largest-smallest > 1 {
				t.Fatalf("partition windows differ by %d, want at most 1", largest-smallest)
			}
		})
	}
	if err := validateSearchPartitionCount(fuzzySearchScanLimit + 1); err == nil {
		t.Fatal("search admitted more visible catalog planes than the global work budget")
	}
}

func BenchmarkSearchPartitionWindowsMaximumCatalog(b *testing.B) {
	for b.Loop() {
		total := 0
		for partition := range fuzzySearchScanLimit {
			total += searchPartitionWindow(fuzzySearchScanLimit, fuzzySearchScanLimit, partition)
		}
		if total != fuzzySearchScanLimit {
			b.Fatal(total)
		}
	}
}

// visibleAndRestricted mirrors SearchEntities' own library-visibility setup
// so a test can call the unexported fuzzySearchEntitiesLocked directly (its
// exported signature stays frozen — HANDSHAKE-0063-FILTERS-1 only threads a
// filter parameter into the internal call, not into SearchEntities itself).
func visibleAndRestricted(t *testing.T, st *Store, filter LibraryFilter) ([]LibraryID, map[LibraryID]bool) {
	t.Helper()
	libraries, err := loadLibraries(context.Background(), st.catalogR)
	if err != nil {
		t.Fatal(err)
	}
	var visible []LibraryID
	restricted := map[LibraryID]bool{}
	for _, library := range libraries {
		if library.IsRestricted {
			restricted[library.ID] = true
		}
		if libraryVisible(library, filter) {
			visible = append(visible, library.ID)
		}
	}
	return visible, restricted
}

// TestFuzzySearchEntitiesFiltersInsideScanBeforeLimit is the blocker
// regression this ticket exists for: internal/store/search_quality.go:275's
// ranked-scan query caps its candidate window at fuzzySearchScanLimit (5000)
// rows in title order. The three "target" entities below carry the matching
// genre filter but sort AFTER all 5001 filler entities, so a page-then-filter
// implementation — scan the unfiltered first 5000 title-ordered rows, THEN
// check genre in Go — would find zero of them (they never entered the scan
// window) and under-return. Predicating genre=scifi INSIDE the SQL query, via
// entityFilterJoins, narrows the candidate set before the LIMIT is ever
// applied, so all three targets return regardless of their title position.
func TestFuzzySearchEntitiesFiltersInsideScanBeforeLimit(t *testing.T) {
	ctx := context.Background()
	st := openSeeded(t)
	if err := st.RegisterEntityKindPolicies(ctx, []EntityKindPolicy{{Kind: "widget", FullTextSearchable: true}}); err != nil {
		t.Fatal(err)
	}
	if err := st.RegisterEntityFieldIndexes(ctx, []EntityFieldIndex{
		{Kind: "widget", Field: "summary", Type: EntityFieldText, Searchable: true},
		{Kind: "widget", Field: "genre", Type: EntityFieldText, Filterable: true},
	}); err != nil {
		t.Fatal(err)
	}

	tx, err := st.catalogW.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for i := 0; i <= fuzzySearchScanLimit; i++ {
		id := EntityID(fmt.Sprintf("entity-scale-%05d", i))
		title := fmt.Sprintf("A%05d", i) // sorts before every target title below
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO entity(id, library_id, kind, title) VALUES (?, 'library-local', 'widget', ?)`,
			id, title); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO entity_fts(entity_id, title, fields) VALUES (?, ?, 'Boundcommon Marker')`,
			id, title); err != nil {
			t.Fatal(err)
		}
	}
	targets := []EntityID{"entity-target-1", "entity-target-2", "entity-target-3"}
	for _, id := range targets {
		title := "Zzyzx " + string(id) // sorts after every filler title above
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO entity(id, library_id, kind, title) VALUES (?, 'library-local', 'widget', ?)`,
			id, title); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO entity_fts(entity_id, title, fields) VALUES (?, ?, 'Boundcommon Marker')`,
			id, title); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO entity_field_text(entity_id, kind, field, field_type, value) VALUES (?, 'widget', 'genre', 'text', 'scifi')`,
			id); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	visible, restricted := visibleAndRestricted(t, st, LibraryFilter{AllLibraries: true})
	filters := []EntityField{{Name: "genre", Type: EntityFieldText, Text: "scifi"}}

	st.mu.RLock()
	filtered, err := st.fuzzySearchEntitiesLocked(ctx, visible, restricted, nil, nil, "boundcommon", 10, "widget", filters)
	st.mu.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	got := map[EntityID]bool{}
	for _, item := range filtered {
		got[EntityID(item.ID)] = true
	}
	if len(filtered) != len(targets) {
		t.Fatalf("filtered scan = %d items (want %d) — a page-then-filter implementation under-returns here: %v",
			len(filtered), len(targets), sourceItemIDs(filtered))
	}
	for _, id := range targets {
		if !got[id] {
			t.Fatalf("filtered scan missing %s beyond the %d-row scan window: %v", id, fuzzySearchScanLimit, sourceItemIDs(filtered))
		}
	}
}

// TestFuzzySearchEntitiesFilterPreservesRankOrder proves filtering narrows
// the candidate set without disturbing the fuzzy-match order the unfiltered
// scan would have produced: the filtered survivors appear in the same
// relative order they hold in the unfiltered ranked scan.
func TestFuzzySearchEntitiesFilterPreservesRankOrder(t *testing.T) {
	ctx := context.Background()
	st := openSeeded(t)
	registerWidgetIndexes(t, st)
	if err := st.RegisterEntityFieldIndexes(ctx, []EntityFieldIndex{
		{Kind: "widget", Field: "genre", Type: EntityFieldText, Filterable: true},
		{Kind: "gadget", Field: "genre", Type: EntityFieldText, Filterable: true},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.RegisterEntityKindPolicies(ctx, []EntityKindPolicy{
		{Kind: "gadget", FullTextSearchable: true},
	}); err != nil {
		t.Fatal(err)
	}

	seed := []struct {
		id    EntityID
		title string
		genre string
	}{
		{"entity-beacon-exact", "Beacon", "scifi"},
		{"entity-beacon-close", "Beacony", "drama"},
		{"entity-beacon-fuzzy", "Beakon", "scifi"},
		{"entity-beacon-other", "Beaconish", "scifi"},
	}
	for _, s := range seed {
		entity := widgetEntity(s.id, "library-local")
		entity.Title = s.title
		entity.Fields = []EntityField{{Name: "genre", Type: EntityFieldText, Text: s.genre}}
		if err := st.UpsertEntity(ctx, entity); err != nil {
			t.Fatal(err)
		}
	}
	otherKind := Entity{
		ID:        "entity-beacon-gadget",
		LibraryID: "library-local",
		Kind:      "gadget",
		Title:     "Beacon Gadget",
		Fields:    []EntityField{{Name: "genre", Type: EntityFieldText, Text: "scifi"}},
	}
	if err := st.UpsertEntity(ctx, otherKind); err != nil {
		t.Fatal(err)
	}

	filter := LibraryFilter{AllLibraries: true}

	// The unfiltered baseline is the actual exported SearchEntities call (the
	// order the criterion names), not just its internal helper.
	unfiltered, err := st.SearchEntities(ctx, filter, "beacon", 10)
	if err != nil {
		t.Fatal(err)
	}
	unfilteredOrder := map[EntityID]int{}
	for i, item := range unfiltered {
		unfilteredOrder[EntityID(item.ID)] = i
	}

	visible, restricted := visibleAndRestricted(t, st, filter)
	st.mu.RLock()
	filtered, err := st.fuzzySearchEntitiesLocked(ctx, visible, restricted, nil, nil, "beacon", 10, "widget",
		[]EntityField{{Name: "genre", Type: EntityFieldText, Text: "scifi"}})
	st.mu.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	if len(filtered) != 3 {
		t.Fatalf("filtered scifi hits = %v, want 3 (entity-beacon-close excluded)", sourceItemIDs(filtered))
	}
	last := -1
	for _, item := range filtered {
		pos, ok := unfilteredOrder[EntityID(item.ID)]
		if !ok {
			t.Fatalf("filtered item %s absent from the unfiltered scan", item.ID)
		}
		if EntityID(item.ID) == otherKind.ID {
			t.Fatalf("gadget-kind entity leaked into widget-kind filtered scan")
		}
		if EntityID(item.ID) == "entity-beacon-close" {
			t.Fatalf("drama-genre entity-beacon-close leaked into the scifi-filtered scan")
		}
		if pos <= last {
			t.Fatalf("filtered order %v does not preserve unfiltered rank order %v", sourceItemIDs(filtered), sourceItemIDs(unfiltered))
		}
		last = pos
	}
}

// TestFuzzySearchEntitiesFilterHonoursRevealForBothScans proves a
// restricted-Library entity stays absent from the ranked scan under an
// unrevealed filter whether or not a kind filter is also applied — filtering
// narrows the visible set further, it never widens it back open.
func TestFuzzySearchEntitiesFilterHonoursRevealForBothScans(t *testing.T) {
	ctx := context.Background()
	st := openSeeded(t)
	registerWidgetIndexes(t, st)
	if err := st.RegisterEntityFieldIndexes(ctx, []EntityFieldIndex{
		{Kind: "widget", Field: "genre", Type: EntityFieldText, Filterable: true},
	}); err != nil {
		t.Fatal(err)
	}

	hiddenEntity := widgetEntity("entity-hidden-scifi", "library-archive")
	hiddenEntity.Title = "Confidential Beacon"
	hiddenEntity.Fields = []EntityField{{Name: "genre", Type: EntityFieldText, Text: "scifi"}}
	if err := st.UpsertEntity(ctx, hiddenEntity); err != nil {
		t.Fatal(err)
	}
	openEntity := widgetEntity("entity-open-scifi", "library-local")
	openEntity.Title = "Public Beacon"
	openEntity.Fields = []EntityField{{Name: "genre", Type: EntityFieldText, Text: "scifi"}}
	if err := st.UpsertEntity(ctx, openEntity); err != nil {
		t.Fatal(err)
	}

	unrevealed := LibraryFilter{AllLibraries: true}
	filters := []EntityField{{Name: "genre", Type: EntityFieldText, Text: "scifi"}}

	// The unfiltered baseline goes through the actual exported SearchEntities
	// entrypoint, not just the internal helper.
	unfiltered, err := st.SearchEntities(ctx, unrevealed, "beacon", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(unfiltered) != 1 || unfiltered[0].ID != "entity-open-scifi" {
		t.Fatalf("unfiltered unrevealed scan = %v, want only entity-open-scifi", sourceItemIDs(unfiltered))
	}

	visible, restricted := visibleAndRestricted(t, st, unrevealed)

	st.mu.RLock()
	filtered, err := st.fuzzySearchEntitiesLocked(ctx, visible, restricted, nil, nil, "beacon", 10, "widget", filters)
	st.mu.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	if len(filtered) != 1 || filtered[0].ID != "entity-open-scifi" {
		t.Fatalf("filtered unrevealed scan = %v, want only entity-open-scifi (hidden entity must stay absent)", sourceItemIDs(filtered))
	}
}

// TestFuzzySearchEntitiesFilterRejectsUnregisteredField proves an
// unregistered/non-Filterable field errors rather than silently falling back
// to an unfiltered scan.
func TestFuzzySearchEntitiesFilterRejectsUnregisteredField(t *testing.T) {
	ctx := context.Background()
	st := openSeeded(t)
	registerWidgetIndexes(t, st) // color: Filterable; summary: Searchable, not Filterable

	visible, restricted := visibleAndRestricted(t, st, LibraryFilter{AllLibraries: true})
	cases := []EntityField{
		{Name: "never-registered", Type: EntityFieldText, Text: "x"},
		{Name: "summary", Type: EntityFieldText, Text: "x"}, // searchable, not filterable
		{Name: "color", Type: EntityFieldNumber, Number: 1}, // type mismatch
	}
	for i, field := range cases {
		st.mu.RLock()
		_, err := st.fuzzySearchEntitiesLocked(ctx, visible, restricted, nil, nil, "anything", 10, "widget", []EntityField{field})
		st.mu.RUnlock()
		if err == nil {
			t.Fatalf("case %d: invalid filter %#v accepted instead of erroring", i, field)
		}
	}
}

// Exact title and indexed entity-field matches must remain reachable after the
// alphabetical fuzzy window fills. The title lookup must still honor Reveal.
func TestIndexedSearchBeyondFuzzyWindow(t *testing.T) {
	ctx := context.Background()
	st := openSeeded(t)
	statements := []string{
		`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<5001)
		 INSERT INTO media(id, library_id, title, duration_seconds, container, codec, media_class)
		 SELECT printf('media-window-%05d', i), 'library-local', printf('Alpha %05d', i), 60, 'mkv', 'h264', 'video' FROM n`,
		`INSERT INTO media(id, library_id, title, duration_seconds, container, codec, media_class) VALUES
		 ('media-late-search', 'library-local', 'Zyglotron Expedition', 60, 'mkv', 'h264', 'video'),
		 ('media-hidden-late-search', 'library-archive', 'Hidden Zyglotron', 60, 'mkv', 'h264', 'video')`,
		`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<5001)
		 INSERT INTO entity(id, library_id, kind, title)
		 SELECT printf('entity-window-%05d', i), 'library-local', 'widget', printf('Alpha %05d', i) FROM n`,
		`INSERT INTO entity(id, library_id, kind, title)
		 VALUES ('entity-late-search', 'library-local', 'widget', 'Zebra Expedition')`,
		`INSERT INTO entity_fts(entity_id, title, fields)
		 SELECT id, title, CASE WHEN id = 'entity-late-search' THEN 'Zyglotron' ELSE '' END
		 FROM entity WHERE id GLOB 'entity-window-*' OR id = 'entity-late-search'`,
	}
	for _, statement := range statements {
		if _, err := st.catalogW.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	filter := LibraryFilter{AllLibraries: true}
	check := func(label string, items []SourceItem, err error, want MediaID) {
		t.Helper()
		if err != nil || len(items) != 1 || items[0].ID != want {
			t.Fatalf("%s: %v, err %v, want %s", label, sourceItemIDs(items), err, want)
		}
	}
	items, err := st.SearchMedia(ctx, filter, "zyglotr", 20)
	check("keyword", items, err, "media-late-search")
	items, err = st.SourceItems(ctx, filter, SourceQuery{Kind: "all-items", Query: "zyglotr"})
	check("archive", items, err, "media-late-search")
	items, err = st.SearchEntities(ctx, filter, "zyglotr", 20)
	check("entity field", items, err, "entity-late-search")
	filter.Revealed = true
	items, err = st.SearchMedia(ctx, filter, "zyglotr", 20)
	if err != nil || len(items) != 2 {
		t.Fatalf("revealed keyword search: %v, err %v, want two matches", sourceItemIDs(items), err)
	}
}

func TestSearchEntitiesUsesUnsealedCatalogAndReveal(t *testing.T) {
	ctx := t.Context()
	st, err := Open(ctx, migratedDataDir(t), Options{SeedDevelopmentData: true, EnableEncryptedLibraryDBLifecycle: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	const libraryID LibraryID = "library-archive"
	cipher := copyEncryptedLibraryDBCipher{}
	if err := st.SetLibraryBacking(ctx, libraryID, false, true); err != nil {
		t.Fatal(err)
	}
	if err := st.UnsealEncryptedLibraryDB(ctx, libraryID, cipher); err != nil {
		t.Fatal(err)
	}
	upsertRelatedEntity(t, st, "entity-encrypted-search", libraryID, "widget", "Zyglotron Studio")
	if err := st.SealEncryptedLibraryDB(ctx, libraryID, cipher); err != nil {
		t.Fatal(err)
	}
	if err := st.RegisterEntityKindPolicies(ctx, []EntityKindPolicy{{Kind: "widget", FullTextSearchable: true}}); err != nil {
		t.Fatal(err)
	}
	if err := st.UnsealEncryptedLibraryDB(ctx, libraryID, cipher); err != nil {
		t.Fatal(err)
	}
	for _, revealed := range []bool{false, true} {
		items, err := st.SearchEntities(ctx, LibraryFilter{AllLibraries: true, Revealed: revealed}, "zyglotr", 50)
		want := 0
		if revealed {
			want = 1
		}
		if err != nil || len(items) != want || want == 1 && (items[0].ID != "entity-encrypted-search" || !items[0].Restricted) {
			t.Fatalf("search with Reveal=%v: %+v, %v", revealed, items, err)
		}
	}
	if err := st.SealEncryptedLibraryDB(ctx, libraryID, cipher); err != nil {
		t.Fatal(err)
	}
	items, err := st.SearchEntities(ctx, LibraryFilter{AllLibraries: true, Revealed: true}, "zyglotr", 50)
	if err != nil || len(items) != 0 {
		t.Fatalf("search after sealing: %+v, %v", items, err)
	}
}

func TestSearchSkipsFuzzyFullScanWhenFTSSatisfiesLimit(t *testing.T) {
	ctx := context.Background()
	st := openSeeded(t)
	registerWidgetIndexes(t, st)

	tx, err := st.catalogW.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for i := range 10 {
		mediaID := MediaID(fmt.Sprintf("media-fts-exact-%02d", i))
		title := fmt.Sprintf("Beacon Exact %02d", i)
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO media(id, library_id, title, duration_seconds, container, codec, media_class) VALUES (?, 'library-local', ?, 60, 'mkv', 'h264', 'video')`,
			mediaID, title); err != nil {
			t.Fatal(err)
		}
		entityID := EntityID(fmt.Sprintf("entity-fts-exact-%02d", i))
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO entity(id, library_id, kind, title) VALUES (?, 'library-local', 'widget', ?)`,
			entityID, title); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO entity_fts(entity_id, title, fields) VALUES (?, ?, '')`,
			entityID, title); err != nil {
			t.Fatal(err)
		}
	}
	// Typo-only candidates that only the unindexed fallback scan can match.
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO media(id, library_id, title, duration_seconds, container, codec, media_class) VALUES ('media-fuzzy-only', 'library-local', 'Beakon', 60, 'mkv', 'h264', 'video')`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO entity(id, library_id, kind, title) VALUES ('entity-fuzzy-only', 'library-local', 'widget', 'Beakon')`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO entity_fts(entity_id, title, fields) VALUES ('entity-fuzzy-only', 'Beakon', '')`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	filter := LibraryFilter{AllLibraries: true}

	// When FTS5 satisfies limit=5, the unindexed scan is skipped cleanly.
	mediaHits, err := st.SearchMedia(ctx, filter, "beacon", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(mediaHits) != 5 || sourceItemsContain(mediaHits, "media-fuzzy-only") {
		t.Fatalf("SearchMedia(limit=5) = %v, want 5 FTS hits without fuzzy scan", sourceItemIDs(mediaHits))
	}
	archiveHits, err := st.SourceItems(ctx, filter, SourceQuery{Kind: "all-items", Query: "beacon", Limit: 5, Offset: 0})
	if err != nil {
		t.Fatal(err)
	}
	if len(archiveHits) != 5 || sourceItemsContain(archiveHits, "media-fuzzy-only") {
		t.Fatalf("archive search(limit=5) = %v, want 5 FTS hits without fuzzy scan", sourceItemIDs(archiveHits))
	}
	entityHits, err := st.SearchEntities(ctx, filter, "beacon", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(entityHits) != 5 || sourceItemsContain(entityHits, "entity-fuzzy-only") {
		t.Fatalf("SearchEntities(limit=5) = %v, want 5 FTS hits without unindexed scan", sourceItemIDs(entityHits))
	}

	// When FTS5 has fewer than limit hits (10 < 15), the fallback scan runs.
	mediaAll, err := st.SearchMedia(ctx, filter, "beacon", 15)
	if err != nil {
		t.Fatal(err)
	}
	if len(mediaAll) != 11 || !sourceItemsContain(mediaAll, "media-fuzzy-only") {
		t.Fatalf("SearchMedia(limit=15) = %v, want 11 hits including fuzzy fallback", sourceItemIDs(mediaAll))
	}
	entityAll, err := st.SearchEntities(ctx, filter, "beacon", 15)
	if err != nil {
		t.Fatal(err)
	}
	if len(entityAll) != 11 || !sourceItemsContain(entityAll, "entity-fuzzy-only") {
		t.Fatalf("SearchEntities(limit=15) = %v, want 11 hits including unindexed fallback", sourceItemIDs(entityAll))
	}
}

func TestGlobalPersonSearchIgnoresBiographyTypos(t *testing.T) {
	st := openSeeded(t)
	ctx := t.Context()
	if err := st.RegisterEntityKindPolicies(ctx, []EntityKindPolicy{{Kind: "person", FullTextSearchable: true}}); err != nil {
		t.Fatal(err)
	}
	if err := st.RegisterEntityFieldIndexes(ctx, []EntityFieldIndex{{Kind: "person", Field: "biography", Type: EntityFieldText, Searchable: true}}); err != nil {
		t.Fatal(err)
	}
	for _, e := range []Entity{
		{ID: "steve", Kind: "person", LibraryID: "library-local", Title: "Steve Carell"},
		{ID: "amy", Kind: "person", LibraryID: "library-local", Title: "Amy Adams", Fields: []EntityField{{Name: "biography", Type: EntityFieldText, Text: "Steven discussed her career."}}},
	} {
		if err := st.UpsertEntity(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{"Steve Carell", "Steve Carrel"} {
		rows, err := st.SearchBrowsableEntities(ctx, LibraryFilter{AllLibraries: true}, q, 50, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 1 || rows[0].ID != "steve" {
			t.Fatalf("search %q returned %v", q, sourceItemIDs(rows))
		}
	}
}
