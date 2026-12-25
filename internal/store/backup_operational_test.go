package store

import (
	"os"
	"path/filepath"
	"testing"
)

// TestOperationalSnapshotKeepsFilesAfterOneVanishes: a file removed between
// the directory listing and its copy must not drop the files listed after it.
func TestOperationalSnapshotKeepsFilesAfterOneVanishes(t *testing.T) {
	dataDir, partialDir := t.TempDir(), t.TempDir()
	secrets := filepath.Join(dataDir, "secrets")
	if err := os.MkdirAll(secrets, 0o750); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a-first", "b-vanishes", "c-last"} {
		if err := os.WriteFile(filepath.Join(secrets, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	listed := operationalFileListed
	t.Cleanup(func() { operationalFileListed = listed })
	operationalFileListed = func(rel string) {
		if rel == filepath.Join("secrets", "b-vanishes") {
			if err := os.Remove(filepath.Join(dataDir, rel)); err != nil {
				t.Error(err)
			}
		}
	}

	files, err := snapshotOperationalFiles(dataDir, partialDir, partialDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"secrets/a-first", "secrets/c-last"} {
		if _, ok := files[name]; !ok {
			t.Errorf("snapshot is missing %s", name)
		}
	}
	if _, ok := files["secrets/b-vanishes"]; ok {
		t.Error("the removed file is listed in the snapshot")
	}
}
