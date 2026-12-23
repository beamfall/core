package libencrypt

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestCancelledCatalogSealRetainsWorkingAndPriorSnapshot(t *testing.T) {
	box, _ := newTestManager()
	if _, err := box.Provision(testLib, UnsealModeAuto, ""); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	original := bytes.Repeat([]byte("catalog fixture"), 12000)
	if err = root.WriteFile("working", original, 0600); err != nil {
		t.Fatal(err)
	}
	if err = root.WriteFile("prior", []byte("previous snapshot"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = box.SealPrepared(testLib, func(c OperationCipher) error {
		return c.SealDBFileContext(ctx, testLib, filepath.Join(dir, "working"), filepath.Join(dir, "prior"), LibraryDBObjectContext(testLib))
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("unexpected seal result: %v", err)
	}
	check := func() {
		t.Helper()
		for name, want := range map[string][]byte{"working": original, "prior": []byte("previous snapshot")} {
			got, e := root.ReadFile(name)
			if e != nil || !bytes.Equal(got, want) {
				t.Fatalf("changed %s after cancellation", name)
			}
		}
		entries, e := os.ReadDir(dir)
		if e != nil || len(entries) != 2 {
			t.Fatalf("staging residue: %v", e)
		}
	}
	check()
	// Cancellation after the last chunk must still prevent publication.
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	err = atomicWriteContext(ctx, filepath.Join(dir, "prior"), func(w io.Writer) error {
		if _, e := w.Write(original); e != nil {
			return e
		}
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("late cancellation: %v", err)
	}
	check()
	// A retry must replace the old file and retire plaintext only after the
	// platform-specific durability barrier succeeds.
	err = box.SealPrepared(testLib, func(c OperationCipher) error {
		return c.SealDBFileContext(t.Context(), testLib, filepath.Join(dir, "working"), filepath.Join(dir, "prior"), LibraryDBObjectContext(testLib))
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := root.Stat("working"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("working file survived successful seal: %v", err)
	}
	if err := box.AutoUnseal(testLib); err != nil {
		t.Fatal(err)
	}
	if err := box.UnsealDBFile(testLib, filepath.Join(dir, "prior"), filepath.Join(dir, "working"), LibraryDBObjectContext(testLib)); err != nil {
		t.Fatal(err)
	}
	if got, err := root.ReadFile("working"); err != nil || !bytes.Equal(got, original) {
		t.Fatal("published snapshot did not round-trip")
	}
}

func TestCancelledCatalogWipeRetiresPlaintext(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("working", bytes.Repeat([]byte("private"), 12000), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := wipeFileContext(ctx, filepath.Join(dir, "working")); !errors.Is(err, context.Canceled) {
		t.Fatalf("incomplete overwrite was not reported: %v", err)
	}
	if _, err := root.Stat("working"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("plaintext still accessible: %v", err)
	}
}

// The wipe must never run under the working name. A kill halfway through would
// leave a damaged file that startup treats as unsealed changes.
func TestSealRenamesWorkingCopyBeforeWipe(t *testing.T) {
	dir := t.TempDir()
	working := filepath.Join(dir, "working.db")
	if err := os.WriteFile(working, bytes.Repeat([]byte("private"), 12000), 0600); err != nil {
		t.Fatal(err)
	}
	// Block the renamed path, so that retirement stops before the overwrite.
	if err := os.MkdirAll(filepath.Join(working+sealedWorkingSuffix, "block"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := retireSealedWorkingFile(t.Context(), working, filepath.Join(dir, "sealed")); err == nil {
		t.Fatal("retired without the rename")
	}
	got, err := os.ReadFile(working) // #nosec G304 -- test-owned temporary path
	if err != nil || !bytes.Equal(got, bytes.Repeat([]byte("private"), 12000)) {
		t.Fatalf("working copy changed before it was renamed: %v", err)
	}
	if err := os.RemoveAll(working + sealedWorkingSuffix); err != nil {
		t.Fatal(err)
	}
	if err := retireSealedWorkingFile(t.Context(), working, filepath.Join(dir, "sealed")); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("plaintext residue: %v %v", entries, err)
	}
}

// Both seal paths must retire the working copy by renaming it first. Startup in
// internal/store looks for this exact name, so the literal is deliberate.
func TestSealPathsRenameBeforeWipe(t *testing.T) {
	box, _ := newTestManager()
	if _, err := box.Provision(testLib, UnsealModeAuto, ""); err != nil {
		t.Fatal(err)
	}
	object := LibraryDBObjectContext(testLib)
	for name, seal := range map[string]func(working, sealed string) error{
		"manager": func(working, sealed string) error {
			return box.SealDBFile(testLib, working, sealed, object)
		},
		"operation": func(working, sealed string) error {
			return box.SealPrepared(testLib, func(c OperationCipher) error {
				return c.SealDBFileContext(t.Context(), testLib, working, sealed, object)
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			working := filepath.Join(dir, "working.db")
			want := bytes.Repeat([]byte("private"), 12000)
			if err := os.WriteFile(working, want, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(working+".sealed", "block"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := seal(working, filepath.Join(dir, "ciphertext")); err == nil {
				t.Fatal("sealed without the rename")
			}
			got, err := os.ReadFile(working) // #nosec G304 -- test-owned temporary path
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("working copy changed before it was renamed: %v", err)
			}
		})
	}
}
