package store

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestOperationalSnapshotKeepsFilesAfterOneVanishes: a file removed between
// the directory listing and its copy must not drop the files listed after it.
func TestOperationalSnapshotKeepsFilesAfterOneVanishes(t *testing.T) {
	dataDir, partialDir := t.TempDir(), t.TempDir()
	secrets := filepath.Join(dataDir, "secrets")
	if err := os.MkdirAll(secrets, 0o750); err != nil {
		t.Fatal(err)
	}
	// Copying and hashing the first file leaves time to remove the second.
	for name, size := range map[string]int{"a-first": 64 << 20, "b-vanishes": 1, "c-last": 1} {
		if err := os.WriteFile(filepath.Join(secrets, name), bytes.Repeat([]byte("x"), size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	removed := make(chan error, 1)
	go func() {
		// The copy's directory appears once the listing has been read.
		copyDir := filepath.Join(partialDir, "operational", "secrets")
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
			if _, err := os.Stat(copyDir); err == nil {
				break
			}
			time.Sleep(time.Millisecond)
		}
		removed <- os.Remove(filepath.Join(secrets, "b-vanishes"))
	}()
	files, err := snapshotOperationalFiles(dataDir, partialDir, partialDir)
	if removeErr := <-removed; removeErr != nil {
		t.Fatal(removeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"secrets/a-first", "secrets/c-last"} {
		if _, ok := files[name]; !ok {
			t.Errorf("snapshot is missing %s", name)
		}
	}
	if _, ok := files["secrets/b-vanishes"]; ok {
		t.Error("the file was copied before it was removed; the test proved nothing")
	}
}
