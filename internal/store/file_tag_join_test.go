package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// editedTitle returns the title a bulk edit gave the item of f, "" for none.
func editedTitle(t *testing.T, f *legacyTagsFixture) string {
	t.Helper()
	fields, err := f.st.MediaFields(t.Context(), f.id, everyLibrary)
	writeScopeOK(t, err)
	for _, field := range fields {
		if field.Name == "title" {
			return field.Text
		}
	}
	return ""
}

// joinedEdit bulk edits the title of f and writes it to the file in one batch.
func joinedEdit(t *testing.T, f *legacyTagsFixture, title string) BulkOpBatch {
	t.Helper()
	batch, err := f.st.BulkEditApply(t.Context(), []MediaID{f.id}, []MediaField{{Name: "title", Type: EntityFieldText, Text: title}}, everyLibrary, f.now)
	writeScopeOK(t, err)
	req, _ := f.preview(t, FilePlanWriteTags)
	req.JoinBatchID = batch.ID
	if joined := f.apply(t, req); joined.ID != batch.ID {
		t.Fatalf("tags were written in batch %s, want %s", joined.ID, batch.ID)
	}
	f.wantInFile(t, title)
	return batch
}

// What became of a file since a bulk edit is reported, and the catalog goes back.
func TestUndoBulkEditPastFilesItCannotRestore(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(t *testing.T, f *legacyTagsFixture)
		left   int
	}{
		"nothing": {func(*testing.T, *legacyTagsFixture) {}, 0},
		"deleted": {func(t *testing.T, f *legacyTagsFixture) {
			writeAt(t, filepath.Join(filepath.Dir(f.path), "other.txt"), "other")
			writeScopeOK(t, os.Remove(f.path))
		}, 1},
		"replaced by a link": {func(t *testing.T, f *legacyTagsFixture) {
			writeScopeOK(t, os.Rename(f.path, f.path+".old"))
			writeScopeOK(t, os.Symlink(f.path+".old", f.path))
		}, 1},
		"known as missing": {func(t *testing.T, f *legacyTagsFixture) {
			execWriteScopeSQL(t, f.st, `UPDATE media_file SET missing_at_ms = 1 WHERE media_id = ?`, f.id)
		}, 1},
		"no longer in the Library": {func(t *testing.T, f *legacyTagsFixture) {
			writeScopeOK(t, f.st.SetLibraryRoots(t.Context(), undoScopeLibrary, []string{t.TempDir()}))
		}, 1},
		"Library purged": {func(t *testing.T, f *legacyTagsFixture) {
			execWriteScopeSQL(t, f.st, `UPDATE op_batch_path_item SET prior_state = json_set(prior_state, '$.libraryId', 'purged')`)
		}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			f := newLegacyTags(t, legacyTagFiles[1], "Old title", legacyTitle)
			batch := joinedEdit(t, &f, "New title")
			tc.change(t, &f)
			undone := f.undo(t, batch)
			if len(undone.NotRestored) != tc.left || undone.Affected != 1 {
				t.Errorf("undone = %+v, want one item and %d files left", undone, tc.left)
			}
			if got := editedTitle(t, &f); got != "" {
				t.Errorf("edited title = %q, want none", got)
			}
		})
	}
}

// An undo waits for a drive that is away. Its root is then missing or an empty
// mount point.
func TestUndoTagWritesWaitsForTheDrive(t *testing.T) {
	for name, joined := range map[string]bool{"bulk edit": true, "tags alone": false} {
		for state, empty := range map[string]bool{"missing": false, "empty": true} {
			t.Run(name+" "+state, func(t *testing.T) {
				f := newLegacyTags(t, legacyTagFiles[1], "Old title", legacyTitle)
				var batch BulkOpBatch
				if joined {
					batch = joinedEdit(t, &f, "New title")
				} else {
					req, _ := f.preview(t, FilePlanWriteTags)
					batch = f.apply(t, req)
				}
				root := filepath.Dir(f.path)
				away := filepath.Join(t.TempDir(), "away")
				writeScopeOK(t, os.Rename(root, away))
				if empty {
					writeAt(t, filepath.Join(root, ".DS_Store"), "")
				}
				if _, err := f.st.UndoBatch(t.Context(), batch.ID, everyLibrary, f.now); err == nil || err.Error() != driveAwayError(root).Error() {
					t.Fatalf("undo = %v, want %v", err, driveAwayError(root))
				}
				if got := editedTitle(t, &f); joined && got != "New title" {
					t.Errorf("edited title = %q, want the new one", got)
				}
				writeScopeOK(t, os.RemoveAll(root))
				writeScopeOK(t, os.Rename(away, root))
				if undone := f.undo(t, batch); len(undone.NotRestored) != 0 {
					t.Errorf("not restored = %+v, want nothing", undone.NotRestored)
				}
				f.wantInFile(t, legacyTitle)
			})
		}
	}
}

// Undoing would make the file equal to one that became an item of its own: one
// file cannot stand for both, so it keeps the tags it has.
func TestUndoTagWritesKeepsAFileThatWouldEqualAnother(t *testing.T) {
	for name, joined := range map[string]bool{"bulk edit": true, "tags alone": false} {
		t.Run(name, func(t *testing.T) {
			write := func(f *legacyTagsFixture) BulkOpBatch {
				if joined {
					return joinedEdit(t, f, "New title")
				}
				req, _ := f.preview(t, FilePlanWriteTags)
				return f.apply(t, req)
			}
			f := newLegacyTags(t, legacyTagFiles[1], "Old title", legacyTitle)
			f.id = importSampled(t, f.st, f.path, "Old title")
			batch := write(&f)
			written, err := os.ReadFile(f.path)
			writeScopeOK(t, err)

			restored := newLegacyTags(t, legacyTagFiles[1], "Old title", legacyTitle)
			restored.undo(t, write(&restored))
			data, err := os.ReadFile(restored.path)
			writeScopeOK(t, err)
			other := filepath.Join(filepath.Dir(f.path), "other.mp3")
			writeAt(t, other, string(data))
			importSampled(t, f.st, other, "Other")

			if undone := f.undo(t, batch); len(undone.NotRestored) != 1 || undone.NotRestored[0].Reason != errSameContents.Error() {
				t.Errorf("not restored = %+v, want the file and why", undone.NotRestored)
			}
			if after, err := os.ReadFile(f.path); err != nil || string(after) != string(written) {
				t.Errorf("the refused undo changed the file (%v)", err)
			}
			if got := editedTitle(t, &f); got != "" {
				t.Errorf("edited title = %q, want none", got)
			}
			if entries, err := os.ReadDir(filepath.Dir(f.path)); err != nil || len(entries) != 2 {
				t.Errorf("folder = %v (%v), want no backups left", entries, err)
			}
		})
	}
}

// Tags join only a bulk edit that still stands, and a failed write leaves it as
// it was.
func TestTagWritesJoinOnlyAStandingBulkEdit(t *testing.T) {
	f := newLegacyTags(t, legacyTagFiles[1], "Old title", legacyTitle)
	edit := func() BulkOpBatch {
		batch, err := f.st.BulkEditApply(t.Context(), []MediaID{f.id}, []MediaField{{Name: "title", Type: EntityFieldText, Text: "New title"}}, everyLibrary, f.now)
		writeScopeOK(t, err)
		return batch
	}
	refused := func(name string, req FilePlanRequest) {
		t.Helper()
		var refusal ValidationError
		if _, _, err := f.st.FilePlanApply(t.Context(), req, f.spec, everyLibrary, f.now); !errors.As(err, &refusal) {
			t.Errorf("%s = %v, want a refusal", name, err)
		}
		f.wantInFile(t, legacyTitle)
	}
	undone := edit()
	req, _ := f.preview(t, FilePlanWriteTags)
	f.undo(t, undone)
	edit() // the catalog is as the plan saw it
	req.JoinBatchID = undone.ID
	refused("joining an undone edit", req)
	req.JoinBatchID = "no such batch"
	refused("joining an unknown batch", req)

	standing := edit()
	req, _ = f.preview(t, FilePlanWriteTags)
	req.JoinBatchID, req.ExpectedPlanHash = standing.ID, "stale"
	refused("joining with a stale plan", req)
	if left := f.undo(t, standing).NotRestored; len(left) != 0 {
		t.Errorf("not restored = %+v", left)
	}
}

// A bulk edit counts its items once, however many files it wrote.
func TestRecentBatchesCountBulkEditItemsOnce(t *testing.T) {
	f := newLegacyTags(t, legacyTagFiles[1], "Old title", legacyTitle)
	batch := joinedEdit(t, &f, "New title")
	recent, err := f.st.RecentBatches(t.Context(), undoScopeLibrary, 10, everyLibrary)
	writeScopeOK(t, err)
	if len(recent) != 1 || recent[0].ID != batch.ID || recent[0].ItemCount != 1 || !recent[0].CanUndo {
		t.Errorf("recent = %+v, want the edit with one item", recent)
	}
	if _, err := f.st.UndoBatch(t.Context(), batch.ID, LibraryFilter{}, time.Now()); err == nil {
		t.Error("a caller without the Library undid the edit")
	}
	f.wantInFile(t, "New title")
}
