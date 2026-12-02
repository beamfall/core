//go:build unix

package artwork

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	"golang.org/x/sys/unix"
)

func TestArtworkServingReadsRetainedJournalWithoutHoldingCatalogWriter(t *testing.T) {
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	svc := NewService(st, nil, dataDir)
	ctx := t.Context()
	const id = store.MediaID("media-alpha")
	const owner = store.LibraryID("library-local")
	const source = "https://img.example.test/pinned.jpg"
	if err := st.ApplyArtworkCandidate(ctx, store.ArtworkCandidateApply{
		WriteFilter: store.LibraryFilter{AllLibraries: true, Revealed: true},
		MediaID:     id, Slot: SlotPoster, SourceURL: source,
		Activity: store.ActivityEntry{LibraryID: owner},
		WithPublication: func(ctx context.Context, apply func(store.ArtworkFilePublication) error) error {
			return svc.WithArtworkPublication(ctx, id, owner, SlotPoster, source, []byte("pinned"), true, apply)
		},
	}); err != nil {
		t.Fatal(err)
	}
	path := artworkSelectionPath(filepath.Dir(svc.PosterPath(id)), SlotPoster, owner) + appliedSelectionSuffix
	raw, err := os.ReadFile(path) // #nosec G304 -- journal is inside the test directory.
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() {
		served <- svc.WithArtworkDerivative(ctx, id, id, owner, false, SlotPoster, BucketOriginal, func(_, _ string) error { return nil })
	}()

	// Opening the write end proves the request reached the journal read.
	// Keep the read blocked until the unrelated catalog write has finished.
	type pipeWriter struct {
		file *os.File
		err  error
	}
	opened := make(chan pipeWriter, 1)
	go func() {
		file, err := os.OpenFile(path, os.O_WRONLY, 0) // #nosec G304 -- pipe is inside the test directory.
		opened <- pipeWriter{file: file, err: err}
	}()
	var writer pipeWriter
	select {
	case writer = <-opened:
		if writer.err != nil {
			t.Fatal(writer.err)
		}
	case <-time.After(5 * time.Second):
		// Unblock the opener even if the request never reaches the pipe.
		fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK, 0)
		if err == nil {
			if writer := <-opened; writer.file != nil {
				_ = writer.file.Close()
			}
			_ = unix.Close(fd)
		}
		t.Fatal("artwork serving did not read the retained journal")
	}
	writeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	writeErr := st.UpsertArtworkCandidate(writeCtx, id, SlotPoster, "https://img.example.test/alternate.jpg", "", "")
	_, err = writer.file.Write(raw)
	if err := errors.Join(err, writer.file.Close()); err != nil {
		t.Fatal(err)
	}
	if err := <-served; err != nil {
		t.Fatal(err)
	}
	if writeErr != nil {
		t.Fatalf("unrelated catalog write while the journal read was blocked: %v", writeErr)
	}
}
