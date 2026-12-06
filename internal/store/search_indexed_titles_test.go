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
