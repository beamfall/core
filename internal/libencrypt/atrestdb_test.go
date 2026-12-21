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
