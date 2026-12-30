//go:build !windows

package store

import (
	"os"
	"path/filepath"
	"testing"
)

func assertPrivateFileProtection(t testing.TB, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		t.Fatalf("private file mode = %v, want regular 0600", info.Mode())
	}
}

func TestPublishPrivateFileRefusesCrossDirectoryMove(t *testing.T) {
	t.Parallel()
	sourceDir := t.TempDir()
	destinationDir := t.TempDir()
	source := filepath.Join(sourceDir, "source")
	destination := filepath.Join(destinationDir, "destination")
	if err := os.WriteFile(source, []byte("source"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, []byte("destination"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := publishPrivateFile(source, destination); err == nil {
		t.Fatal("cross-directory private publication succeeded")
	}
	sourceRoot, err := os.OpenRoot(sourceDir)
	if err != nil {
		t.Fatal(err)
	}
	defer sourceRoot.Close()
	destinationRoot, err := os.OpenRoot(destinationDir)
	if err != nil {
		t.Fatal(err)
	}
	defer destinationRoot.Close()
	if got, err := sourceRoot.ReadFile("source"); err != nil || string(got) != "source" {
		t.Fatalf("source after refusal = %q, %v", got, err)
	}
	if got, err := destinationRoot.ReadFile("destination"); err != nil || string(got) != "destination" {
		t.Fatalf("destination after refusal = %q, %v", got, err)
	}
}
