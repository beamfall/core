package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func layoutQueryPlan(t *testing.T, db *sql.DB, statement string, args ...any) string {
	t.Helper()
	// #nosec G202 -- generated catalog SQL uses bound values.
	rows, err := db.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+statement, args...)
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
	return strings.Join(steps, "\n")
}

func TestLayoutTitleMergeUsesIndexAcrossLibraries(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	second, err := st.CreateLibrary(ctx, "Second", false, "", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	ids := []LibraryID{"library-local", second.ID}
	slices.Sort(ids)
	query := SourceQuery{Kind: "all-items", Layout: LayoutSourceOptions{ProgressFilter: "not-started"}}
	filter := LibraryFilter{AllowedIDs: ids}
	libraries, err := st.layoutSourceLibrariesLocked(ctx, filter, query.Layout)
	if err != nil {
		t.Fatal(err)
	}
	statement, args, err := st.layoutTitleSelection(query, filter, false, ids, libraries)
	if err != nil {
		t.Fatal(err)
	}
	plan := layoutQueryPlan(t, st.catalogR, statement, args...)
	if strings.Count(plan, "media_library_title_nocase_idx") != len(ids) || strings.Contains(plan, "USE TEMP B-TREE FOR ORDER BY") {
		t.Fatalf("multi-library title cursor does not merge index streams:\n%s", plan)
	}
}

func TestLayoutTitleMergeFollowsNocaseOnNUL(t *testing.T) {
	t.Parallel()
	// Two cursors stay open at once, so they need a shared database.
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "titles.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	titles := []string{"a\x00z", "A\x00b", "a\x00bb", "a", "ab", "a\x00", "B", "a\x01"}
	if _, err := db.ExecContext(t.Context(), `CREATE TABLE items (id TEXT, kind TEXT, title TEXT, library_id TEXT, duration_seconds INTEGER, members TEXT)`); err != nil {
		t.Fatal(err)
	}
	for i, title := range titles {
		if _, err := db.ExecContext(t.Context(), `INSERT INTO items VALUES (?, 'media', ?, ?, 0, '')`,
			string(rune('0'+i)), title, []string{"one", "two"}[i%2]); err != nil {
			t.Fatal(err)
		}
	}
	collect := func(rows *sql.Rows) []MediaID {
		t.Helper()
		defer rows.Close()
		var ids []MediaID
		for rows.Next() {
			var id MediaID
			var discard any
			if err := rows.Scan(&id, &discard, &discard, &discard, &discard, &discard, &discard); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return ids
	}
	rows, err := db.QueryContext(t.Context(), orderLayoutTitleSelection("SELECT * FROM items"))
	if err != nil {
		t.Fatal(err)
	}
	want := collect(rows)
	var heads layoutCursorHeap
	for _, library := range []string{"one", "two"} {
		rows, err := db.QueryContext(t.Context(), orderLayoutTitleSelection("SELECT * FROM items WHERE library_id = ?"), library)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		if err := heads.advance(&layoutSourceCursor{rows: rows}); err != nil {
			t.Fatal(err)
		}
	}
	page, err := heads.page(func(items []SourceItem) ([]SourceItem, error) { return items, nil }, 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	var got []MediaID
	for _, item := range page {
		got = append(got, item.ID)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("heap merge %q, SQLite NOCASE order %q", got, want)
	}
}

const layoutRatedCount = 1200

// seedLayoutRated rates layoutRatedCount catalog Media, titled in reverse.
func seedLayoutRated(tb testing.TB, st *Store, profile ProfileID, library LibraryID) {
	tb.Helper()
	ctx := context.Background()
	const count = layoutRatedCount
	if _, err := st.catalogW.ExecContext(ctx, `
		WITH RECURSIVE sequence(i) AS (
			SELECT 1 UNION ALL SELECT i + 1 FROM sequence WHERE i < ?
		)
		INSERT INTO media (id, library_id, title, duration_seconds, container, codec)
		SELECT printf('layout-rated-%04d', i), ?, printf('Title %04d', ? - i), 100, 'mkv', 'h264'
		FROM sequence
	`, count, library, count); err != nil {
		tb.Fatal(err)
	}
	if _, err := st.eventsW.ExecContext(ctx, `
		WITH RECURSIVE sequence(i) AS (
			SELECT 1 UNION ALL SELECT i + 1 FROM sequence WHERE i < ?
		)
		INSERT INTO item_rating (profile_id, target_kind, target_id, rating, rated_at_ms)
		SELECT ?, 'media', printf('layout-rated-%04d', i), 5, i FROM sequence
	`, count, profile); err != nil {
		tb.Fatal(err)
	}
}

func TestLayoutProfileItemsScalarSortWalksStoredRowsOnce(t *testing.T) {
	st := openSeeded(t)
	ctx := t.Context()
	const profile = ProfileID("layout-rated")
	const library = LibraryID("library-local")
	const count = layoutRatedCount
	seedLayoutRated(t, st, profile, library)
	installCountingCatalogReader(t, st)
	filter := LibraryFilter{AllowedIDs: []LibraryID{library}}
	query := SourceQuery{Kind: "rated", ProfileID: profile}

	restrictedQueryCount.Store(0)
	native, err := st.sourceItemsForKind(ctx, filter, query, -1, 0)
	if err != nil || len(native) != count {
		t.Fatalf("native rated len = %d, err %v", len(native), err)
	}
	walk := restrictedQueryCount.Load()
	query.Layout.SortKey = "title"
	restrictedQueryCount.Store(0)
	page, err := st.layoutSourceItemsLocked(ctx, filter, query, 1, 1)
	if err != nil || len(page) != 1 || page[0].ID != "layout-rated-1199" {
		t.Fatalf("scalar rated page = %v, err %v", page, err)
	}
	// One stored-order walk, its per-window visibility rechecks and the
	// library and sort-key lookups. Paging by visible offset rereads windows.
	if got := restrictedQueryCount.Load(); got > 2*walk+4 {
		t.Fatalf("scalar rated sort executed %d catalog queries, one walk is %d", got, walk)
	}
	t.Logf("native walk %d catalog queries, scalar sort %d", walk, restrictedQueryCount.Load())
}

func BenchmarkLayoutRatedScalarSortPage(b *testing.B) {
	st, err := OpenOwner(context.Background(), migratedDataDir(b), Options{SeedDevelopmentData: true})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = st.Close() })
	const profile = ProfileID("layout-rated")
	const library = LibraryID("library-local")
	seedLayoutRated(b, st, profile, library)
	filter := LibraryFilter{AllowedIDs: []LibraryID{library}}
	query := SourceQuery{Kind: "rated", ProfileID: profile, Layout: LayoutSourceOptions{SortKey: "title"}}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := st.layoutSourceItemsLocked(context.Background(), filter, query, 1, 1); err != nil {
			b.Fatal(err)
		}
	}
}
