package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestImportForgetsIdentityWhenARowChangesPath: when one of two copies is edited,
// the other takes the row over. It is another file, so the row must not keep the
// edited file's inode; a later scan would read a rename as a copy.
func TestImportForgetsIdentityWhenARowChangesPath(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	root := t.TempDir()
	first, second := filepath.Join(root, "a.mkv"), filepath.Join(root, "b.mkv")
	for _, path := range []string{first, second} {
		if err := os.WriteFile(path, []byte("the shared bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	original := versionImport("library-local", first, "Night Harbor")
	copied := original
	copied.Path = second
	edited := original
	edited.ContentFingerprint = HashMediaFilePath(first + "#edited")
	for _, imported := range []ImportMediaFile{original, copied} {
		if _, _, err := st.ImportMediaFile(ctx, imported); err != nil {
			t.Fatal(err)
		}
	}
	identity := FileIdentity{Device: 1, Inode: 42, CtimeNS: time.Now().UnixNano()}
	if err := st.RecordMediaFileIdentity(ctx, "library-local", first, original.ContentFingerprint, identity); err != nil {
		t.Fatal(err)
	}
	for _, imported := range []ImportMediaFile{edited, copied} {
		if _, _, err := st.ImportMediaFile(ctx, imported); err != nil {
			t.Fatal(err)
		}
	}
	var path string
	var inode int64
	if err := st.catalogR.QueryRowContext(ctx, `
		SELECT path, stat_inode FROM media_file WHERE content_fingerprint = ?
	`, original.ContentFingerprint).Scan(&path, &inode); err != nil {
		t.Fatal(err)
	}
	if path != second || inode != 0 {
		t.Fatalf("row = %s with inode %d, want %s with none", path, inode, second)
	}
}
