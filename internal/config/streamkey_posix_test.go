//go:build !windows

package config

import (
	"os"
	"path/filepath"
	"testing"
)

func assertStreamKeyPrivate(t *testing.T, dataDir string) {
	t.Helper()
	info, err := os.Stat(filepath.Join(dataDir, "stream-token.key"))
	if err != nil {
		t.Fatalf("stat key file: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("key file mode = %v, want 0600", info.Mode().Perm())
	}
}
