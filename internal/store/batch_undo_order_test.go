package store

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"testing"
)

// updatesOf runs change and counts the update events it sent for each Media.
func updatesOf(t *testing.T, st *Store, change func()) map[MediaID]int {
	t.Helper()
	var last int64
	writeScopeOK(t, st.eventsW.QueryRowContext(t.Context(), `SELECT COALESCE(max(seq), 0) FROM event_outbox`).Scan(&last))
	change()
	rows, err := st.eventsW.QueryContext(t.Context(),
		`SELECT aggregate_id, count(*) FROM event_outbox WHERE seq > ? AND kind = ? GROUP BY aggregate_id`, last, MediaEventUpdated)
	writeScopeOK(t, err)
	defer rows.Close()
	counts := map[MediaID]int{}
	for rows.Next() {
		var id MediaID
		var n int
		writeScopeOK(t, rows.Scan(&id, &n))
		counts[id] = n
	}
	writeScopeOK(t, rows.Err())
	return counts
}

func filePathOf(t *testing.T, st *Store, id MediaID) (path string) {
	t.Helper()
	writeScopeOK(t, st.catalogR.QueryRowContext(t.Context(), `SELECT path FROM media_file WHERE media_id = ?`, id).Scan(&path))
	return path
}

// Clients learn once of each item in a folder that moves. A file renamed inside
// a folder that the same batch then renames is put back folder first, though the
// two are journaled apart.
func TestUndoReplaysNestedRenamesBackward(t *testing.T) {
	st, root := namingLibrary(t)
	path := filepath.Join(root, "in", "a.mp4")
	id := importFileOnDisk(t, st, undoScopeLibrary, path, "A", "")
	deep := importFileOnDisk(t, st, undoScopeLibrary, filepath.Join(root, "in", "deep", "b.mp4"), "B", "")
	importFileOnDisk(t, st, undoScopeLibrary, filepath.Join(root, "apart.mp4"), "C", "")
	before := filesByName(t, root)
	req := FilePlanRequest{LibraryID: undoScopeLibrary, Kind: FilePlanRename, Renames: []ManagedPathRename{
		{Path: path, Name: "c.mp4"},
		{Path: filepath.Join(root, "in"), Name: "out"},
	}}
	want := map[MediaID]int{id: 1, deep: 1}
	var batch BulkOpBatch
	if got := updatesOf(t, st, func() {
		var err error
		batch, err = applyPlan(st, req, nil, previewPlan(t, st, req, nil))
		writeScopeOK(t, err)
	}); !maps.Equal(got, want) {
		t.Errorf("apply sent updates %v, want %v", got, want)
	}
	if got := filePathOf(t, st, id); got != filepath.Join(root, "out", "c.mp4") {
		t.Fatalf("path = %s", got)
	}
	if got := updatesOf(t, st, func() {
		if left := undoPlan(t, st, batch); len(left) != 0 {
			t.Errorf("not restored: %v", left)
		}
	}); !maps.Equal(got, want) {
		t.Errorf("undo sent updates %v, want %v", got, want)
	}
	if after := filesByName(t, root); !maps.Equal(after, before) {
		t.Errorf("files = %v, want %v", after, before)
	}
	if got := filePathOf(t, st, id); got != path {
		t.Errorf("path = %s, want %s", got, path)
	}
}

// A delete that fails half way and cannot put a companion back keeps it in the
// trash.
func TestFailedDeleteKeepsCompanionsItCannotPutBack(t *testing.T) {
	st, root := namingLibrary(t)
	trash := filepath.Join(root, managedFileTrashDir, "trash-one")
	var moved []trashedMove
	for _, name := range []string{"film.mp4", "film.en.srt", "film.fr.srt"} {
		from, to := filepath.Join(root, name), filepath.Join(trash, name)
		writeAt(t, from, name)
		writeScopeOK(t, os.MkdirAll(trash, 0o700))
		move, err := st.prepareManagedMove(from, to)
		writeScopeOK(t, err)
		writeScopeOK(t, executeManagedMove(move, from, to))
		moved = append(moved, trashedMove{move: move, from: from, to: to})
	}
	// Another program writes one of them again meanwhile.
	writeAt(t, filepath.Join(root, "film.en.srt"), "new")
	failure := errors.New("disk full")
	if err := undoTrashing(trash, moved, failure); !errors.Is(err, failure) || err == failure { //nolint:errorlint // it must say more.
		t.Errorf("error = %v, want the failure and what it left", err)
	}
	for path, want := range map[string]string{moved[0].from: "film.mp4", moved[1].to: "film.en.srt", moved[1].from: "new", moved[2].from: "film.fr.srt"} {
		raw, err := os.ReadFile(path) //nolint:gosec // G304: files of this test's own temporary folder.
		if err != nil || string(raw) != want {
			t.Errorf("%s = %q (%v), want %q", path, raw, err, want)
		}
	}
	writeScopeOK(t, os.Remove(moved[1].from))
	if err := undoTrashing(trash, moved[1:2], failure); err != failure { //nolint:errorlint // nothing is added.
		t.Errorf("error = %v, want only the failure", err)
	}
	if _, err := os.Stat(trash); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an emptied trash folder stays: %v", err)
	}
}
