package libencrypt

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestOperationCipherEncryptFileSealsInPlace covers the provisioning-time
// artwork seal (CORE-3761): the candidate cipher replaces a plaintext file
// with ciphertext at the same path, and the committed key decrypts it.
func TestOperationCipherEncryptFileSealsInPlace(t *testing.T) {
	m, _ := newTestManager()
	dir := t.TempDir()
	path := filepath.Join(dir, "poster.jpg")
	plain := []byte("poster plaintext bytes")
	if err := os.WriteFile(path, plain, 0o600); err != nil {
		t.Fatal(err)
	}
	obj := GeneratedAssetObjectContext(testLib, "artwork/media/m1/poster", "original")
	if _, err := m.ProvisionPrepared(testLib, UnsealModeAuto, "", ProvisionHooks{Prepare: func(c OperationCipher) error {
		if err := c.EncryptFile("other-library", path, path, obj); !errors.Is(err, ErrSecretOwnership) {
			t.Fatalf("foreign library EncryptFile = %v, want ErrSecretOwnership", err)
		}
		foreign := obj
		foreign.LibraryID = "other-library"
		if err := c.EncryptFile(testLib, path, path, foreign); !errors.Is(err, ErrSecretOwnership) {
			t.Fatalf("foreign object EncryptFile = %v, want ErrSecretOwnership", err)
		}
		return c.EncryptFile(testLib, path, path, obj)
	}}); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path) // #nosec G304 -- test-owned path under t.TempDir().
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := HasObjectHeader(f)
	_ = f.Close()
	if err != nil || !sealed {
		t.Fatalf("sealed file header = %v, %v; want ciphertext", sealed, err)
	}
	if leftovers, _ := filepath.Glob(filepath.Join(dir, "*.tmp")); len(leftovers) != 0 {
		t.Fatalf("temp files left behind: %v", leftovers)
	}
	out := filepath.Join(dir, "out")
	if err := m.DecryptFile(testLib, path, out, obj); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(out) // #nosec G304 -- test-owned path under t.TempDir().
	if !bytes.Equal(got, plain) {
		t.Fatalf("decrypted = %q, want %q", got, plain)
	}
}
