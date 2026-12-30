package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestRestoreManagedPathAfterAnEdit: a file whose bytes were edited in place
// keeps its old row, missing, at the same path. Restoring the file from the
// trash brings back the row the deletion hid, not the superseded one, and not
// a file that was already gone when its folder was deleted.
func TestRestoreManagedPathAfterAnEdit(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"file", "folder"} {
		t.Run(kind, func(t *testing.T) {
			st := openSeeded(t)
			ctx := t.Context()
			filter := LibraryFilter{AllLibraries: true}
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
				t.Fatal(err)
			}
			folder := filepath.Join(root, "films")
			if err := os.Mkdir(folder, 0o750); err != nil {
				t.Fatal(err)
			}
			path, gone := filepath.Join(folder, "harbor.mkv"), filepath.Join(folder, "gone.mkv")
			if err := os.WriteFile(path, []byte("edited"), 0o600); err != nil {
				t.Fatal(err)
			}
			original := versionImport("library-local", path, "Night Harbor")
			edited := original
			edited.ContentFingerprint = HashMediaFilePath(path + "#edited")
			lost := versionImport("library-local", gone, "Gone")
			for _, file := range []ImportMediaFile{original, edited, lost} {
				if _, _, err := st.ImportMediaFile(ctx, file); err != nil {
					t.Fatal(err)
				}
			}
			if err := st.MarkMediaFileMissing(ctx, "library-local", gone); err != nil {
				t.Fatal(err)
			}
			target := path
			if kind == "folder" {
				target = folder
			}
			now := time.Now().Add(time.Hour)
			trash, err := st.DeleteManagedPath(ctx, "library-local", target, filter, now)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.RestoreManagedPath(ctx, "library-local", trash.TrashID, filter, now.Add(time.Minute)); err != nil {
				t.Fatalf("RestoreManagedPath: %v", err)
			}
			rows, err := st.catalogR.QueryContext(ctx, `
				SELECT content_fingerprint FROM media_file WHERE path IN (?, ?) AND missing_at_ms IS NULL
			`, path, gone)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var live []string
			for rows.Next() {
				var fingerprint string
				if err := rows.Scan(&fingerprint); err != nil {
					t.Fatal(err)
				}
				live = append(live, fingerprint)
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			if len(live) != 1 || live[0] != edited.ContentFingerprint {
				t.Fatalf("live files = %q, want only the edited one %q", live, edited.ContentFingerprint)
			}
		})
	}
}
