package store

import (
	"log/slog"
	"os"
	"path/filepath"
	"testing"
)

func TestCopyFile0600CleansTempWhenRenameFails(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source")
	if err := os.WriteFile(source, []byte("encrypted backup"), 0o600); err != nil {
		t.Fatal(err)
	}

	// A non-empty directory cannot be replaced by the staged regular file, so
	// the final rename fails after the complete copy and fsync.
	destination := filepath.Join(dir, "occupied")
	if err := os.Mkdir(destination, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(destination, "keep"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := copyFile0600(source, destination); err == nil {
		t.Fatal("copyFile0600 replaced a non-empty directory")
	}

	partials, err := filepath.Glob(filepath.Join(dir, ".encrypted-library-backup-*.tmp"))
	if err != nil {
		t.Fatal(err)
	}
	if len(partials) != 0 {
		t.Fatalf("failed copy left private staging files: %v", partials)
	}
	if data, err := os.ReadFile(filepath.Join(destination, "keep")); err != nil || string(data) != "keep" { //nolint:gosec // test-owned path beneath t.TempDir.
		t.Fatalf("destination changed after refused rename: data=%q err=%v", data, err)
	}
}

func TestBackupEncryptedLibraryCiphertextPublishesPrivateCopy(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "encrypted_library"+encryptedLibraryDBCipherExt)
	want := []byte("ciphertext fixture")
	if err := os.WriteFile(source, want, 0o600); err != nil {
		t.Fatal(err)
	}
	backupDir := filepath.Join(dir, "backups")
	if err := backupEncryptedLibraryCiphertext(t.Context(), slog.New(slog.DiscardHandler), source, "encrypted-library", backupDir); err != nil {
		t.Fatal(err)
	}

	backups, err := filepath.Glob(filepath.Join(backupDir, "*-encrypted-library"+encryptedLibraryDBCipherExt))
	if err != nil {
		t.Fatal(err)
	}
	if len(backups) != 1 {
		t.Fatalf("backup files = %v, want one", backups)
	}
	got, err := os.ReadFile(backups[0]) //nolint:gosec // exact path returned by a test-owned Glob.
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("backup = %q, want %q", got, want)
	}
	info, err := os.Stat(backups[0])
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("backup mode = %#o, want 0600", info.Mode().Perm())
	}

	// No staging file is part of a successful, directory-synced publication.
	partials, err := filepath.Glob(filepath.Join(backupDir, ".encrypted-library-backup-*.tmp"))
	if err != nil {
		t.Fatal(err)
	}
	if len(partials) != 0 {
		t.Fatalf("successful backup left staging files: %v", partials)
	}
}
