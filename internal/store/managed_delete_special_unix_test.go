//go:build unix

package store_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// CORE-4770: restore brings back only regular files and folders, so delete
// refuses a FIFO instead of trashing it beyond recovery.
func TestDeleteManagedPathRefusesSpecialFile(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	root := t.TempDir()
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(root, "pipe")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	_, err := st.DeleteManagedPath(ctx, "library-local", fifo, store.LibraryFilter{AllLibraries: true}, time.Unix(1700000000, 0))
	var validation store.ValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("delete of a FIFO = %v; want a validation error", err)
	}
	if info, err := os.Lstat(fifo); err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		t.Fatalf("refused delete moved the FIFO: %v, %v", info, err)
	}
}
