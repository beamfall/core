//go:build !windows

package lanorigin

import (
	"os"
	"testing"
)

func assertPrivatePath(t *testing.T, path string, directory bool) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	want := os.FileMode(0o600)
	if directory {
		want = 0o700
	}
	if info.Mode().Perm() != want {
		t.Fatalf("%q mode = %v, want %v", path, info.Mode().Perm(), want)
	}
}

func secureTestPath(t *testing.T, _ *EncryptedStore, _ string) {
	t.Helper()
}
