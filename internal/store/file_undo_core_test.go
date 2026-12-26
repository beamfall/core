package store

import (
	"path/filepath"
	"testing"
	"time"
)

func updatedEvents(t *testing.T, st *Store, id MediaID) int {
	t.Helper()
	var n int
	writeScopeOK(t, st.eventsW.QueryRowContext(t.Context(),
		`SELECT count(*) FROM event_outbox WHERE kind = ? AND aggregate_id = ?`, MediaEventUpdated, id).Scan(&n))
	return n
}

func coreOf(t *testing.T, st *Store, id MediaID) [3]any {
	t.Helper()
	media, err := st.Media(t.Context(), id, everyLibrary)
	writeScopeOK(t, err)
	return [3]any{media.Title, media.Year, media.Summary}
}

// Undo puts back what a batch changed of the title, year and summary, and keeps
// an edit made since to one it left alone.
func TestUndoRestoresOnlyTheCoreFieldsABatchChanged(t *testing.T) {
	title, summary, year := "Later", "Written later", 1999
	later := MediaMetadata{Summary: &summary, Year: &year}
	batches := map[string]func(*testing.T, *Store, MediaID) string{
		"parse filenames": func(t *testing.T, st *Store, _ MediaID) string {
			got, err := st.ParseFilenamesApply(t.Context(), undoScopeLibrary, nil, "{title}", false, nil, everyLibrary, time.Now())
			writeScopeOK(t, err)
			return got.BatchID
		},
		"read tags": func(t *testing.T, st *Store, _ MediaID) string {
			req := FilePlanRequest{LibraryID: undoScopeLibrary, Kind: FilePlanReadTags}
			spec := tagWriteSpec("id3v2", "TIT2")
			batch, err := applyPlan(st, req, spec, previewPlan(t, st, req, spec))
			writeScopeOK(t, err)
			return batch.ID
		},
	}
	for name, apply := range batches {
		t.Run(name, func(t *testing.T) {
			st, root := namingLibrary(t)
			path := filepath.Join(root, "disk.mp3")
			id := importFileOnDisk(t, st, undoScopeLibrary, path, "Old", "")
			writeTagsFile(t, path, map[string]string{"TIT2": "disk"})
			batch := apply(t, st, id)
			if got := coreOf(t, st, id)[0]; got != "disk" {
				t.Fatalf("title after the batch = %v", got)
			}
			writeScopeOK(t, st.UpdateMediaMetadata(t.Context(), id, later))
			before := updatedEvents(t, st, id)
			undoPlan(t, st, BulkOpBatch{ID: batch})
			if got, want := coreOf(t, st, id), ([3]any{"Old", year, summary}); got != want {
				t.Errorf("after the undo = %v, want %v", got, want)
			}
			if got := updatedEvents(t, st, id); got <= before {
				t.Error("the undo announced no change")
			}
		})
	}

	// A batch that changed only another field leaves the title edited since.
	t.Run("extra field only", func(t *testing.T) {
		st, root := namingLibrary(t)
		path := filepath.Join(root, "disk.mp3")
		id := importFileOnDisk(t, st, undoScopeLibrary, path, "Old", "")
		writeTagsFile(t, path, map[string]string{"TCOM": "calm"})
		batch := readBack(t, st, nil)
		writeScopeOK(t, st.UpdateMediaMetadata(t.Context(), id, MediaMetadata{Title: &title}))
		undoPlan(t, st, batch)
		if got := coreOf(t, st, id)[0]; got != title {
			t.Errorf("title after the undo = %v, want %q", got, title)
		}
	})

	// An older journal does not tell what the batch wrote.
	t.Run("older journal", func(t *testing.T) {
		st, root := namingLibrary(t)
		id := importFileOnDisk(t, st, undoScopeLibrary, filepath.Join(root, "disk.mp4"), "Old", "")
		batch := batches["parse filenames"](t, st, id)
		execWriteScopeSQL(t, st, `UPDATE op_batch_path_item SET prior_state = json_remove(prior_state, '$.changed') WHERE batch_id = ?`, batch)
		writeScopeOK(t, st.UpdateMediaMetadata(t.Context(), id, MediaMetadata{Title: &title}))
		left := undoPlan(t, st, BulkOpBatch{ID: batch})
		if got := coreOf(t, st, id)[0]; got != title || left[string(id)] != undoCoreReason {
			t.Errorf("title after the undo = %v, reported %v", got, left)
		}
	})
}

// An item whose field is locked keeps its later value when the batch that wrote
// the field elsewhere is undone.
func TestUndoParseFilenamesLeavesLockedFields(t *testing.T) {
	st, root := namingLibrary(t)
	locked := importFileOnDisk(t, st, undoScopeLibrary, filepath.Join(root, "low one.mp4"), "One", "")
	other := importFileOnDisk(t, st, undoScopeLibrary, filepath.Join(root, "high two.mp4"), "Two", "")
	execWriteScopeSQL(t, st, `INSERT OR REPLACE INTO media_field_provenance(media_id, field, source) VALUES (?, 'mood', ?), (?, 'title', ?)`,
		locked, MutationSourceManual, locked, MutationSourceManual)
	got, err := st.ParseFilenamesApply(t.Context(), undoScopeLibrary, nil, "{mood} {title}", false, nil, everyLibrary, time.Now())
	writeScopeOK(t, err)
	if len(got.Changed) != 1 || got.Changed[0] != other {
		t.Errorf("changed = %v, want only %s", got.Changed, other)
	}
	later := MediaField{Name: "mood", Type: EntityFieldText, Text: "later"}
	writeScopeOK(t, st.SetMediaFields(t.Context(), locked, []MediaField{later}))
	undoPlan(t, st, BulkOpBatch{ID: got.BatchID})
	if mood := fieldsOf(t, st, locked)["mood"]; mood != later {
		t.Errorf("mood after the undo = %+v, want %+v", mood, later)
	}
}

func TestUndoTrashAnnouncesTheMedia(t *testing.T) {
	st, root := namingLibrary(t)
	path := filepath.Join(root, "Folder", "one.mp4")
	id := importFileOnDisk(t, st, undoScopeLibrary, path, "One", "")
	for _, target := range []string{path, filepath.Dir(path)} {
		req := FilePlanRequest{LibraryID: undoScopeLibrary, Kind: FilePlanTrash, Paths: []string{target}}
		batch, err := applyPlan(st, req, nil, previewPlan(t, st, req, nil))
		writeScopeOK(t, err)
		before := updatedEvents(t, st, id)
		undoPlan(t, st, batch)
		if got := updatedEvents(t, st, id); got != before+1 {
			t.Errorf("undoing the trash of %s sent %d events, want 1", target, got-before)
		}
	}
}

// Clients learn of a file change the same way whether it is made directly or
// planned, and once for each item.
func TestFileChangesAnnounceTheMedia(t *testing.T) {
	run := func(req FilePlanRequest) func(*testing.T, *Store, string) {
		return func(t *testing.T, st *Store, root string) {
			req.LibraryID = undoScopeLibrary
			req.Paths = nil
			switch req.Kind {
			case FilePlanRename:
				req.Renames = []ManagedPathRename{{Path: filepath.Join(root, "Folder", "one.mp4"), Name: "two.mp4"}}
			default:
				req.Paths = []string{filepath.Join(root, "Folder", "one.mp4")}
				req.DestinationFolder = map[bool]string{true: filepath.Join(root, "Dest")}[req.Kind == FilePlanMove]
			}
			_, err := applyPlan(st, req, nil, previewPlan(t, st, req, nil))
			writeScopeOK(t, err)
		}
	}
	for name, change := range map[string]func(*testing.T, *Store, string){
		"rename plan": run(FilePlanRequest{Kind: FilePlanRename}),
		"move plan":   run(FilePlanRequest{Kind: FilePlanMove}),
		"trash plan":  run(FilePlanRequest{Kind: FilePlanTrash}),
		"rename": func(t *testing.T, st *Store, root string) {
			_, err := st.RenameManagedPath(t.Context(), undoScopeLibrary, filepath.Join(root, "Folder", "one.mp4"), "two.mp4", everyLibrary)
			writeScopeOK(t, err)
		},
		"rename folder": func(t *testing.T, st *Store, root string) {
			_, err := st.RenameManagedPath(t.Context(), undoScopeLibrary, filepath.Join(root, "Folder"), "Renamed", everyLibrary)
			writeScopeOK(t, err)
		},
		"move": func(t *testing.T, st *Store, root string) {
			_, err := st.MoveManagedPath(t.Context(), undoScopeLibrary, filepath.Join(root, "Folder", "one.mp4"), filepath.Join(root, "Dest"), everyLibrary)
			writeScopeOK(t, err)
		},
		"delete": func(t *testing.T, st *Store, root string) {
			_, err := st.DeleteManagedPath(t.Context(), undoScopeLibrary, filepath.Join(root, "Folder", "one.mp4"), everyLibrary, time.Now())
			writeScopeOK(t, err)
		},
		"delete folder": func(t *testing.T, st *Store, root string) {
			_, err := st.DeleteManagedPath(t.Context(), undoScopeLibrary, filepath.Join(root, "Folder"), everyLibrary, time.Now())
			writeScopeOK(t, err)
		},
	} {
		t.Run(name, func(t *testing.T) {
			st, root := namingLibrary(t)
			writeAt(t, filepath.Join(root, "Dest", "notes.txt"), "notes")
			id := importFileOnDisk(t, st, undoScopeLibrary, filepath.Join(root, "Folder", "one.mp4"), "One", "")
			before := updatedEvents(t, st, id)
			change(t, st, root)
			if got := updatedEvents(t, st, id); got != before+1 {
				t.Errorf("sent %d events, want 1", got-before)
			}
		})
	}
	t.Run("restore", func(t *testing.T) {
		st, root := namingLibrary(t)
		path := filepath.Join(root, "one.mp4")
		id := importFileOnDisk(t, st, undoScopeLibrary, path, "One", "")
		trash, err := st.DeleteManagedPath(t.Context(), undoScopeLibrary, path, everyLibrary, time.Now())
		writeScopeOK(t, err)
		before := updatedEvents(t, st, id)
		_, err = st.RestoreManagedPath(t.Context(), undoScopeLibrary, trash.TrashID, everyLibrary, time.Now())
		writeScopeOK(t, err)
		if got := updatedEvents(t, st, id); got != before+1 {
			t.Errorf("sent %d events, want 1", got-before)
		}
	})
}
