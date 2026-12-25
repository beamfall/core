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

// TestLiveIdentityChecksumsKeepsFilesAfterOneVanishes: a file removed between
// the directory listing and its hash must not end the walk and hide later
// identity files from restore conflict or cleanup checks.
func TestLiveIdentityChecksumsKeepsFilesAfterOneVanishes(t *testing.T) {
	for _, tc := range []struct {
		name      string
		afterInfo bool
	}{
		{name: "before entry.Info", afterInfo: false},
		{name: "after entry.Info before hash", afterInfo: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dataDir := t.TempDir()
			secrets := filepath.Join(dataDir, "secrets")
			if err := os.MkdirAll(secrets, 0o750); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{".tmp-vanishes", "master.key"} {
				if err := os.WriteFile(filepath.Join(secrets, name), []byte("secret-bytes"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			target := filepath.Join("secrets", ".tmp-vanishes")
			removeTarget := func(rel string) {
				if rel == target {
					if err := os.Remove(filepath.Join(dataDir, rel)); err != nil {
						t.Error(err)
					}
				}
			}
			if tc.afterInfo {
				prev := liveIdentityBeforeHash
				t.Cleanup(func() { liveIdentityBeforeHash = prev })
				liveIdentityBeforeHash = removeTarget
			} else {
				prev := operationalFileListed
				t.Cleanup(func() { operationalFileListed = prev })
				operationalFileListed = removeTarget
			}

			got, err := liveIdentityChecksums(dataDir)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := got["secrets/master.key"]; !ok {
				t.Fatalf("liveIdentityChecksums dropped secrets/master.key after .tmp-vanishes disappeared: %v", got)
			}
			if _, ok := got["secrets/.tmp-vanishes"]; ok {
				t.Error("vanished file appears in liveIdentityChecksums")
			}
		})
	}
}
