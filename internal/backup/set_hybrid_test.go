package backup

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDirectorySealerRequiresHybridForEncryptedLibraries(t *testing.T) {
	ctx := t.Context()
	key := mintTestKey(t)
	root := t.TempDir()
	legacy := legacyPublicKey(t, key)
	if _, err := StorePublicWrapKey(root, legacy); err != nil {
		t.Fatal(err)
	}
	sealer := NewDirectorySealer(root)
	source := t.TempDir()
	dir := filepath.Join(source, "encrypted-library", "one")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "encrypted_library.db.libencrypt"), []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(root, "historical.bbk")
	if err := SealDirectory(ctx, legacy, source, old); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(root, "new.bbk")
	if _, err := sealer.SealDirectory(ctx, source, dest); err == nil || !strings.Contains(err.Error(), "upgrade-key") {
		t.Fatalf("legacy write: %v", err)
	}
	if _, err := os.Stat(dest); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("legacy set published")
	}
	if _, err := UpgradePublicWrapKey(root, key); err != nil {
		t.Fatal(err)
	}
	if _, err := sealer.SealDirectory(ctx, source, dest); err != nil {
		t.Fatal(err)
	}
	dirRoot, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer dirRoot.Close()
	data, err := dirRoot.ReadFile("new.bbk")
	if err != nil {
		t.Fatal(err)
	}
	info, err := VerifyEnvelopeStructure(bytes.NewReader(data))
	if err != nil || info.Version != 4 {
		t.Fatalf("hybrid issuance: %v %v", info.Version, err)
	}
	for _, path := range []string{old, dest} {
		if _, err := OpenDirectory(ctx, key, path, filepath.Join(t.TempDir(), "recovered")); err != nil {
			t.Fatal(err)
		}
	}
}
