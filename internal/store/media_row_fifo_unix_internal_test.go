//go:build unix

package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestMediaRowComparisonDoesNotWaitOnFIFO(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	fifo := filepath.Join(dir, "Pipe.mkv")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("no FIFO here: %v", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	type result struct {
		matches bool
		err     error
	}
	done := make(chan result, 1)
	go func() {
		matches, err := mediaRowMatchesFile(context.Background(), root, "Pipe.mkv", managedMediaRow{path: fifo, fingerprint: "sample1:x"})
		done <- result{matches, err}
	}()
	select {
	case got := <-done:
		if got.matches || !errors.Is(got.err, errManagedPathIdentity) {
			t.Fatalf("comparison with a FIFO = %v, %v; want false, %v", got.matches, got.err, errManagedPathIdentity)
		}
	case <-time.After(10 * time.Second):
		// A writer lets the waiting open finish, so the goroutine ends.
		if writer, err := os.OpenFile(fifo, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil { //nolint:gosec // G304: a FIFO in this test's own temporary directory
			_ = writer.Close()
		}
		t.Fatal("the comparison waits for a writer on the FIFO")
	}
}
