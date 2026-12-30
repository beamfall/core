package store

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
)

// Regression: a two-plane indexed pass historically admitted 256 candidates
// from each plane. Giving requestedWindow to the fanout as one total budget
// silently cut that to 128 each and omitted better FTS hits later in both
// planes, despite 4,488 rows of unused global budget.
func TestIndexedMediaTitlesPreservePerPlaneRecall(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, migratedDataDir(t), Options{SeedDevelopmentData: true, EnableEncryptedLibraryDBLifecycle: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	const (
		publicID    = LibraryID("library-indexed-public")
		encryptedID = LibraryID("library-indexed-encrypted")
		lateRow     = 200
	)
	for _, item := range []struct {
		id    LibraryID
		title string
	}{
		{id: publicID, title: "Indexed public"},
		{id: encryptedID, title: "Indexed encrypted"},
	} {
		if _, err := st.catalogW.ExecContext(ctx, `INSERT INTO library(id, title, is_restricted) VALUES (?, ?, 0)`, item.id, item.title); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SetLibraryBacking(ctx, encryptedID, false, true); err != nil {
		t.Fatal(err)
	}
	if err := st.UnsealEncryptedLibraryDB(ctx, encryptedID, copyEncryptedLibraryDBCipher{}); err != nil {
		t.Fatal(err)
	}
	seedIndexedRecallPlane(t, ctx, st.catalogW, publicID, "public", lateRow)
	seedIndexedRecallPlane(t, ctx, st.encryptedDBs[encryptedID].writer, encryptedID, "encrypted", lateRow)

	libraries, err := loadLibraries(ctx, st.catalogR)
	if err != nil {
		t.Fatal(err)
	}
	matcher := newSearchMatcher("needle")
	ranked, err := st.appendIndexedMediaTitlesLocked(ctx, LibraryFilter{AllowedIDs: []LibraryID{publicID, encryptedID}}, matcher, libraries, archiveSearchScope{}, false, indexedSearchWindow(1, 0), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[MediaID]bool{
		"public-200":    false,
		"encrypted-200": false,
	}
	for _, item := range ranked {
		if _, ok := want[item.item.ID]; ok {
			want[item.item.ID] = true
		}
	}
	for id, found := range want {
		if !found {
			t.Fatalf("late high-quality indexed candidate %q omitted across two planes; got %d candidates", id, len(ranked))
		}
	}
}

type indexedRecallExecer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func seedIndexedRecallPlane(t *testing.T, ctx context.Context, db indexedRecallExecer, libraryID LibraryID, prefix string, lateRow int) {
	t.Helper()
	for row := range lateRow + 1 {
		title := fmt.Sprintf("needle filler %03d", row)
		if row == lateRow {
			title = "needle"
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO media(id, library_id, title, duration_seconds, container, codec, media_class) VALUES (?, ?, ?, 60, 'mkv', 'h264', 'video')`, MediaID(fmt.Sprintf("%s-%03d", prefix, row)), libraryID, title); err != nil {
			t.Fatal(err)
		}
	}
}

func TestIndexedMediaTitlesRankByBM25BeforeWindowCut(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)

	tx, err := st.catalogW.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	// Seed >256 lower-density matches before the exact match so rowid ordering
	// would drop the exact match outside the 256-row window, while BM25 rank
	// promotes it into the top hits.
	for i := range 300 {
		title := fmt.Sprintf("cobalt filler alpha beta gamma delta %03d", i)
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO media(id, library_id, title, duration_seconds, container, codec, media_class) VALUES (?, 'library-local', ?, 60, 'mkv', 'h264', 'video')`,
			MediaID(fmt.Sprintf("media-bm25-filler-%03d", i)), title); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO media(id, library_id, title, duration_seconds, container, codec, media_class) VALUES ('media-bm25-exact', 'library-local', 'Cobalt', 60, 'mkv', 'h264', 'video')`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	hits, err := st.SearchMedia(ctx, LibraryFilter{AllLibraries: true}, "cobalt", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 5 || hits[0].ID != "media-bm25-exact" {
		t.Fatalf("SearchMedia BM25 hits = %v, want media-bm25-exact first", sourceItemIDs(hits))
	}
}
