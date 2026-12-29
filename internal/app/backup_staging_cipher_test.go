package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/beamfall/core/internal/libencrypt"
	"github.com/beamfall/core/internal/store"
)

var _ store.BackupStagingCipher = appLibEncryptDBCipher{}

// TestBackupStagingCipherSealsStagedBytes proves the production adapter
// writes staged backup bytes as ciphertext bound to their identity, and
// fails closed with store.ErrBackupKeyUnavailable once the library seals.
func TestBackupStagingCipherSealsStagedBytes(t *testing.T) {
	t.Parallel()
	const libraryID = store.LibraryID("library-staging")
	manager := libencrypt.NewManagerWithParams(memSecretStore{}, libencrypt.TestArgon2Params)
	if _, err := manager.Provision(string(libraryID), libencrypt.UnsealModeAuto, ""); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	adapter := appLibEncryptDBCipher{manager: manager}
	marker := bytes.Repeat([]byte("CORE-0087-STAGED-MARKER"), 64)
	path := filepath.Join(t.TempDir(), "00000000000000000000-00000000000000001472.chunk")
	const id = "staged:backup-upload/0123456789abcdef0123456789abcdef/0-1472"
	if err := adapter.EncryptMediaObject(libraryID, bytes.NewReader(marker), path, id); err != nil {
		t.Fatalf("EncryptMediaObject: %v", err)
	}
	raw, err := os.ReadFile(path) // #nosec G304 -- test reads a file under its own t.TempDir()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("CORE-0087-STAGED-MARKER")) {
		t.Fatal("staged chunk holds plaintext")
	}
	reader, err := adapter.OpenMediaObject(context.Background(), libraryID, path, id)
	if err != nil {
		t.Fatalf("OpenMediaObject: %v", err)
	}
	got, err := io.ReadAll(reader)
	_ = reader.Close()
	if err != nil || !bytes.Equal(got, marker) {
		t.Fatalf("round trip = %d bytes, %v", len(got), err)
	}
	if _, err := adapter.OpenMediaObject(context.Background(), libraryID, path, id+"-swapped"); err == nil {
		t.Fatal("chunk opened under another identity")
	}
	manager.Seal(string(libraryID))
	err = adapter.EncryptMediaObject(libraryID, bytes.NewReader(marker), path+".2", id)
	if !errors.Is(err, store.ErrBackupKeyUnavailable) {
		t.Fatalf("sealed encrypt err = %v, want ErrBackupKeyUnavailable", err)
	}
	if _, err := adapter.OpenMediaObject(context.Background(), libraryID, path, id); !errors.Is(err, store.ErrBackupKeyUnavailable) {
		t.Fatalf("sealed open err = %v, want ErrBackupKeyUnavailable", err)
	}
}
