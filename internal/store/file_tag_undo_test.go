package store

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/beamfall/core/internal/tagwrite"
)

// importSampled catalogs the file at path under the fingerprint a scan gives it.
func importSampled(t *testing.T, st *Store, path, title string) MediaID {
	t.Helper()
	fp, err := SampleMediaFileContentChecked(t.Context(), path, nil)
	writeScopeOK(t, err)
	media, _, err := st.ImportMediaFile(t.Context(), ImportMediaFile{
		LibraryID: undoScopeLibrary, Path: path, Title: title, Container: "mp3", Codec: "mp3",
		Class: MediaClassVideo, ContentFingerprint: fp,
	})
	writeScopeOK(t, err)
	return media.ID
}

// copyRows maps each recorded copy to its fingerprint.
func copyRows(t *testing.T, st *Store) map[string]string {
	t.Helper()
	rows, err := st.catalogR.QueryContext(t.Context(), `SELECT path, content_fingerprint FROM media_file_copy`)
	writeScopeOK(t, err)
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var path, fp string
		writeScopeOK(t, rows.Scan(&path, &fp))
		out[path] = fp
	}
	writeScopeOK(t, rows.Err())
	return out
}

// Writing tags to one of two equal files leaves the other as it was, so the
// catalog may not say that it now holds the written bytes too.
func TestWriteTagsLeavesCopiesTheirFingerprint(t *testing.T) {
	f := newLegacyTags(t, legacyTagFiles[1], "New name", legacyTitle)
	copied := filepath.Join(filepath.Dir(f.path), "copies", "track.mp3")
	data, err := os.ReadFile(f.path)
	writeScopeOK(t, err)
	writeAt(t, copied, string(data))
	f.id = importSampled(t, f.st, f.path, "New name")
	importSampled(t, f.st, copied, "New name")
	want, err := SampleMediaFileContentChecked(t.Context(), copied, nil)
	writeScopeOK(t, err)
	if got := copyRows(t, f.st); len(got) != 1 || got[copied] != want {
		t.Fatalf("copies before = %v, want %s at %s", got, want, copied)
	}

	req, _ := f.preview(t, FilePlanWriteTags)
	batch := f.apply(t, req)
	if got := copyRows(t, f.st); len(got) != 1 || got[copied] != want {
		t.Fatalf("copies after a tag write = %v, want %s at %s", got, want, copied)
	}

	// The undo restores the tags and may lay the file out differently.
	f.undo(t, batch)
	if got := copyRows(t, f.st); len(got) != 1 || got[copied] != want {
		t.Fatalf("copies after the undo = %v, want %s at %s", got, want, copied)
	}
}

// A file that gets its earlier bytes back takes up the copies of them again.
func TestRekeyBackTakesUpCopies(t *testing.T) {
	st, root := namingLibrary(t)
	first, second := filepath.Join(root, "a.mp3"), filepath.Join(root, "b.mp3")
	writeAt(t, first, "same")
	writeAt(t, second, "same")
	id := importSampled(t, st, first, "Same")
	importSampled(t, st, second, "Same")
	was := copyRows(t, st)[second]
	rekey := func(from, to string) error {
		tx, err := st.catalogW.BeginTx(t.Context(), nil)
		writeScopeOK(t, err)
		defer tx.Rollback()
		if err := RekeyMediaFileFingerprintTx(t.Context(), tx, RekeyMediaFileFingerprintParams{OldFingerprint: from, NewFingerprint: to}); err != nil {
			return err
		}
		return tx.Commit()
	}
	writeScopeOK(t, rekey(was, "sample1:edited"))
	writeScopeOK(t, rekey("sample1:edited", was))
	stored, err := st.MediaFileFingerprintInLibrary(t.Context(), undoScopeLibrary, second)
	writeScopeOK(t, err)
	if !stored.OK || !stored.FromCopy || stored.MediaID != id || stored.ContentFingerprint != was {
		t.Fatalf("copy = %+v, want one of %s again", stored, id)
	}

	// Another live file has those bytes: one row cannot stand for both.
	third := filepath.Join(root, "c.mp3")
	writeAt(t, third, "other")
	importSampled(t, st, third, "Other")
	other, err := st.MediaFileFingerprintInLibrary(t.Context(), undoScopeLibrary, third)
	writeScopeOK(t, err)
	var refusal ValidationError
	if err := rekey(was, other.ContentFingerprint); !errors.As(err, &refusal) {
		t.Fatalf("rekey onto the bytes of another file = %v, want a refusal", err)
	}
}

// An edit from another program since the write is not the undo's to discard,
// though no scan has told the catalog of it.
func TestUndoKeepsTagsEditedSinceTheWrite(t *testing.T) {
	for _, old := range []bool{false, true} {
		f := newLegacyTags(t, legacyTagFiles[1], "New name", legacyTitle)
		req, _ := f.preview(t, FilePlanWriteTags)
		batch := f.apply(t, req)
		if old {
			execWriteScopeSQL(t, f.st, `UPDATE op_batch_path_item SET prior_state = json_remove(prior_state, '$.sidecarHash')`)
		}
		written, err := os.ReadFile(f.path)
		writeScopeOK(t, err)
		edited, err := tagwrite.WriteID3(written, ".mp3", map[string][]string{"TIT2": {"By hand"}}, nil, tagwrite.WriteOptions{})
		writeScopeOK(t, err)
		writeScopeOK(t, os.WriteFile(f.path, edited, 0o600)) //nolint:gosec // G703: this test's own temporary file.

		_, err = f.st.UndoBatch(t.Context(), batch.ID, LibraryFilter{AllLibraries: true}, f.now)
		if err == nil || err.Error() != tagChangedReason {
			t.Errorf("undo = %v, want %q", err, tagChangedReason)
		}
		if after, err := os.ReadFile(f.path); err != nil || !bytes.Equal(after, edited) {
			t.Errorf("the undo changed a file edited since (%v)", err)
		}
	}
}

// Two writes in a row are undone one after the other, last first.
func TestUndoTagWritesLastFirst(t *testing.T) {
	for _, file := range legacyTagFiles {
		t.Run(file.name, func(t *testing.T) {
			f := newLegacyTags(t, file, "A much longer first name", legacyTitle)
			var batches []BulkOpBatch
			for _, title := range []string{"A much longer first name", "Short", "In between"} {
				execWriteScopeSQL(t, f.st, `UPDATE media SET title = ? WHERE id = ?`, title, f.id)
				req, _ := f.preview(t, FilePlanWriteTags)
				batches = append(batches, f.apply(t, req))
			}
			for _, want := range []string{"Short", "A much longer first name", legacyTitle} {
				if undone := f.undo(t, batches[len(batches)-1]); len(undone.NotRestored) != 0 {
					t.Fatalf("not restored: %+v", undone.NotRestored)
				}
				batches = batches[:len(batches)-1]
				f.wantInFile(t, want, legacyArtist)
			}
		})
	}
}
