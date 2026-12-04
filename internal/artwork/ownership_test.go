package artwork

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

type artworkOwnerTransition struct {
	fakeGrabber
	move func()
}

func (s *artworkOwnerTransition) FrameArtwork(context.Context, string, float64, int) ([]byte, error) {
	s.move()
	return []byte("frame"), nil
}

func (s *artworkOwnerTransition) EmbeddedArtwork(context.Context, string, int) ([]byte, error) {
	if s.embedded {
		s.move()
		return []byte("embedded"), nil
	}
	return nil, nil
}

func (s *artworkOwnerTransition) ScaleArtwork(context.Context, string, int, bool) ([]byte, error) {
	s.move()
	return []byte("scaled"), nil
}

func (s *artworkOwnerTransition) NormalizeArtwork(_ context.Context, data []byte, _ int, _ bool) ([]byte, error) {
	s.move()
	return data, nil
}

func TestArtworkSourcePublicationKeepsItsAuthorizedOwner(t *testing.T) {
	for _, path := range []string{"sidecar", "embedded", "frame", "image", "image-buckets"} {
		t.Run(path, func(t *testing.T) {
			dataDir := storetest.MigratedDataDir(t)
			st := storetest.OpenAt(t, dataDir)
			id := store.MediaID("media-alpha")
			src := ""
			if path == "image" || path == "image-buckets" {
				id, src = importImageFile(t, st, "still", "jpg")
			} else {
				src = setPrimaryFile(t, st, id)
			}
			calls := 0
			tools := &artworkOwnerTransition{move: func() {
				calls++
				if calls == 1 {
					storetest.MoveMediaToLibrary(t, dataDir, id, "library-archive")
				}
			}}
			tools.embedded = path == "embedded"
			svc := NewService(st, tools, dataDir)
			ctx := store.WithArtworkOwner(t.Context(), "library-local")

			var err error
			switch path {
			case "sidecar":
				sidecar := filepath.Join(filepath.Dir(src), "poster.jpg")
				if err := os.WriteFile(sidecar, []byte{0xff, 0xd8, 0xff, 0xe0, 1}, 0o600); err != nil {
					t.Fatal(err)
				}
				_, err = svc.ImportLocalArtwork(ctx, id, SlotPoster, filepath.Dir(src), sidecar)
			case "embedded":
				_, err = svc.ImportEmbeddedPoster(ctx, id)
			case "image-buckets":
				err = svc.DeriveImage(ctx, id, src, store.HashMediaFilePath(src))
			default:
				err = svc.GeneratePoster(ctx, id)
			}
			if calls == 0 || !errors.Is(err, store.ValidationError("media not found")) {
				t.Fatalf("staged calls=%d, err=%v; want owner check to reject publication", calls, err)
			}
			if _, err := os.Stat(filepath.Dir(svc.PosterPath(id))); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("artwork directory stat = %v, want no file or marker", err)
			}
			if _, err := os.Stat(filepath.Join(svc.dir, ".imports")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("legacy staging directory stat = %v, want absent", err)
			}
		})
	}
}

func TestArtworkRevertRejectsTheOldOwner(t *testing.T) {
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	svc := NewService(st, nil, dataDir)
	const id = store.MediaID("media-alpha")
	if err := svc.ImportManualArtwork(t.Context(), id, SlotPoster, []byte("picked")); err != nil {
		t.Fatal(err)
	}
	storetest.MoveMediaToLibrary(t, dataDir, id, "library-archive")
	ctx := store.WithArtworkOwner(t.Context(), "library-local")
	if err := svc.RevertManualArtwork(ctx, id, SlotPoster); !errors.Is(err, store.ValidationError("media not found")) {
		t.Fatalf("revert = %v, want owner mismatch", err)
	}
	if got, err := os.ReadFile(svc.PosterPath(id)); err != nil || string(got) != "picked" {
		t.Fatalf("poster = %q, %v", got, err)
	}
}

func TestArtworkSelectionRecoversOnlyCommittedPublication(t *testing.T) {
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	svc := NewService(st, nil, dataDir)
	ctx := t.Context()
	const id = store.MediaID("media-alpha")
	const owner = store.LibraryID("library-local")
	const source = "https://img.example.test/picked.jpg"
	if err := svc.ImportArtwork(ctx, id, SlotPoster, []byte("previous")); err != nil {
		t.Fatal(err)
	}
	stop := errors.New("stop after catalog commit")
	err := st.ApplyArtworkCandidate(ctx, store.ArtworkCandidateApply{
		WriteFilter: store.LibraryFilter{AllLibraries: true, Revealed: true},
		MediaID:     id, Slot: SlotPoster, SourceURL: source,
		Activity: store.ActivityEntry{LibraryID: owner},
		WithPublication: func(ctx context.Context, apply func(store.ArtworkFilePublication) error) error {
			return svc.WithArtworkPublication(ctx, id, owner, SlotPoster, source, []byte("selected"), true, func(pub store.ArtworkFilePublication) error {
				pub.Finish = func() error { return stop }
				return apply(pub)
			})
		},
	})
	if !errors.Is(err, stop) {
		t.Fatalf("interrupted publication = %v, want the commit boundary", err)
	}
	candidateID := store.ArtworkCandidateID(id, SlotPoster, source)
	if candidate, err := st.ArtworkCandidate(ctx, candidateID, store.LibraryFilter{AllLibraries: true}); err != nil || !candidate.Applied {
		t.Fatalf("candidate before reopen = %+v, %v", candidate, err)
	}
	if got, err := os.ReadFile(svc.PosterPath(id)); err != nil || string(got) != "previous" {
		t.Fatalf("active poster before reopen = %q, %v", got, err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := storetest.OpenAt(t, dataDir)
	recovered := NewService(reopened, nil, dataDir)
	if err := recovered.RecoverArtworkPublications(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(recovered.PosterPath(id)); err != nil || string(got) != "selected" {
		t.Fatalf("active poster after reopen = %q, %v", got, err)
	}
	if !regularFileExists(manualMarkerPath(recovered.PosterPath(id))) {
		t.Fatal("manual marker was not recovered")
	}

	// A staged replacement without a committed candidate must leave the
	// current file untouched on the next recovery pass.
	err = recovered.WithArtworkPublication(ctx, id, owner, SlotPoster, source+"?aborted", []byte("uncommitted"), true, func(pub store.ArtworkFilePublication) error {
		_, err := pub.Stage()
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := recovered.RecoverArtworkPublications(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(recovered.PosterPath(id)); err != nil || string(got) != "selected" {
		t.Fatalf("active poster after abort recovery = %q, %v", got, err)
	}
}

// The same provider URL can serve new bytes. A re-pin must publish them,
// and a re-pin staged but never committed must not reach the active file
// just because the catalog already selects that candidate.
func TestArtworkRepinOfChangedBytesNeedsItsOwnCommit(t *testing.T) {
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	svc := NewService(st, nil, dataDir)
	const id = store.MediaID("media-alpha")
	const owner = store.LibraryID("library-local")
	const source = "https://img.example.test/same-url.jpg"
	ctx := store.WithArtworkOwner(t.Context(), owner)
	pin := func(svc *Service, st *store.Store, data string) {
		t.Helper()
		if err := st.ApplyArtworkCandidate(ctx, store.ArtworkCandidateApply{
			WriteFilter: store.LibraryFilter{AllLibraries: true, Revealed: true},
			MediaID:     id, Slot: SlotPoster, SourceURL: source,
			Activity: store.ActivityEntry{LibraryID: owner},
			WithPublication: func(ctx context.Context, apply func(store.ArtworkFilePublication) error) error {
				return svc.WithArtworkPublication(ctx, id, owner, SlotPoster, source, []byte(data), true, apply)
			},
		}); err != nil {
			t.Fatal(err)
		}
	}
	pin(svc, st, "first")
	// Stop after staging the changed bytes, before any catalog commit.
	err := svc.WithArtworkPublication(ctx, id, owner, SlotPoster, source, []byte("uncommitted"), true, func(pub store.ArtworkFilePublication) error {
		if !pub.NeedsWrite {
			t.Error("changed bytes at the same URL were taken as already published")
		}
		_, err := pub.Stage()
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = storetest.OpenAt(t, dataDir)
	svc = NewService(st, nil, dataDir)
	if err := svc.RecoverArtworkPublications(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(svc.PosterPath(id)); err != nil || string(got) != "first" {
		t.Fatalf("active poster after uncommitted re-pin = %q, %v", got, err)
	}
	pin(svc, st, "second")
	if got, err := os.ReadFile(svc.PosterPath(id)); err != nil || string(got) != "second" {
		t.Fatalf("active poster after re-pin = %q, %v", got, err)
	}
}

func TestArtworkRevertRecoversTheCommittedClear(t *testing.T) {
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	svc := NewService(st, nil, dataDir)
	const id = store.MediaID("media-alpha")
	const owner = store.LibraryID("library-local")
	const source = "https://img.example.test/restore.jpg"
	ctx := store.WithArtworkOwner(t.Context(), owner)
	apply := store.ArtworkCandidateApply{
		WriteFilter: store.LibraryFilter{AllLibraries: true, Revealed: true},
		MediaID:     id, Slot: SlotPoster, SourceURL: source,
		Activity: store.ActivityEntry{LibraryID: owner},
		WithPublication: func(ctx context.Context, apply func(store.ArtworkFilePublication) error) error {
			return svc.WithArtworkPublication(ctx, id, owner, SlotPoster, source, []byte("manual"), true, apply)
		},
	}
	if err := st.ApplyArtworkCandidate(ctx, apply); err != nil {
		t.Fatal(err)
	}
	// Stop between the catalog commit and the file operation.
	journal := artworkSelectionPath(filepath.Dir(svc.PosterPath(id)), SlotPoster, owner)
	if _, err := st.RevertArtworkFieldLock(ctx, id, SlotPoster, store.LibraryFilter{AllLibraries: true}, func() (string, error) {
		return "revert-committed", writeArtworkSelection(journal, artworkSelection{Publication: "revert-committed", Revert: true})
	}); err != nil {
		t.Fatal(err)
	}
	if candidate, err := st.ArtworkCandidate(ctx, store.ArtworkCandidateID(id, SlotPoster, source), store.LibraryFilter{AllLibraries: true}); err != nil || candidate.Applied {
		t.Fatalf("candidate after clear = %+v, %v", candidate, err)
	}
	if !svc.HasPoster(id) {
		t.Fatal("fixture did not stop between the metadata and file operations")
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = storetest.OpenAt(t, dataDir)
	svc = NewService(st, nil, dataDir)
	if err := svc.RecoverArtworkPublications(ctx); err != nil {
		t.Fatal(err)
	}
	if svc.HasPoster(id) {
		t.Fatal("recovery did not remove the reverted poster")
	}
}

// A revert the write filter refuses must leave no journal behind: the next
// lock acquisition would otherwise replay it and delete unpinned artwork.
func TestArtworkRevertRefusedLeavesNoJournal(t *testing.T) {
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	svc := NewService(st, nil, dataDir)
	const id = store.MediaID("media-alpha")
	const owner = store.LibraryID("library-local")
	ctx := store.WithArtworkOwner(t.Context(), owner)
	poster := svc.PosterPath(id)
	if err := os.MkdirAll(filepath.Dir(poster), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(poster, []byte("provider"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := svc.WithArtworkRevert(ctx, id, owner, SlotPoster, func(ctx context.Context, journal func() (string, error)) error {
		_, err := st.RevertArtworkFieldLock(ctx, id, SlotPoster, store.LibraryFilter{}, journal)
		return err
	})
	if err == nil {
		t.Fatal("revert without a write grant succeeded")
	}
	journal := artworkSelectionPath(filepath.Dir(poster), SlotPoster, owner)
	if _, err := os.Stat(journal); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused revert journal stat = %v, want not exist", err)
	}
	if err := svc.WithMediaArtworkMutation(ctx, id, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(svc.PosterPath(id)); err != nil || string(got) != "provider" {
		t.Fatalf("active poster after refused revert = %q, %v", got, err)
	}
}

// A revert journal written before a commit the session check refused names
// an identity the catalog never recorded. Recovery must keep the provider
// poster even though the slot has no applied candidate or lock.
func TestArtworkRevertJournalWithoutCommittedIdentityKeepsPoster(t *testing.T) {
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	svc := NewService(st, nil, dataDir)
	const id = store.MediaID("media-alpha")
	const owner = store.LibraryID("library-local")
	ctx := store.WithArtworkOwner(t.Context(), owner)
	poster := svc.PosterPath(id)
	if err := os.MkdirAll(filepath.Dir(poster), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(poster, []byte("provider"), 0o600); err != nil {
		t.Fatal(err)
	}
	journal := artworkSelectionPath(filepath.Dir(poster), SlotPoster, owner)
	if err := writeArtworkSelection(journal, artworkSelection{Publication: "rolled-back", Revert: true}); err != nil {
		t.Fatal(err)
	}
	if err := svc.WithMediaArtworkMutation(ctx, id, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(svc.PosterPath(id)); err != nil || string(got) != "provider" {
		t.Fatalf("active poster after uncommitted revert = %q, %v", got, err)
	}
	if _, err := os.Stat(journal); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("uncommitted revert journal stat = %v, want discarded", err)
	}
}

func TestArtworkSelectionDefersTrashedLibraryUntilRestore(t *testing.T) {
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	svc := NewService(st, nil, dataDir)
	ctx := t.Context()
	const id = store.MediaID("media-alpha")
	const owner = store.LibraryID("library-local")
	const source = "https://img.example.test/trashed.jpg"
	stop := errors.New("stop after catalog commit")
	err := st.ApplyArtworkCandidate(ctx, store.ArtworkCandidateApply{
		WriteFilter: store.LibraryFilter{AllLibraries: true, Revealed: true},
		MediaID:     id, Slot: SlotPoster, SourceURL: source,
		Activity: store.ActivityEntry{LibraryID: owner},
		WithPublication: func(ctx context.Context, apply func(store.ArtworkFilePublication) error) error {
			return svc.WithArtworkPublication(ctx, id, owner, SlotPoster, source, []byte("selected"), true, func(pub store.ArtworkFilePublication) error {
				pub.Finish = func() error { return stop }
				return apply(pub)
			})
		},
	})
	if !errors.Is(err, stop) || svc.HasPoster(id) {
		t.Fatalf("fixture did not interrupt publication after the catalog commit: %v", err)
	}
	if err := st.DeleteLibrary(ctx, owner); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = storetest.OpenAt(t, dataDir)
	svc = NewService(st, nil, dataDir)
	if err := svc.RecoverArtworkPublications(ctx); err != nil {
		t.Fatalf("startup with trashed Library: %v", err)
	}
	if svc.HasPoster(id) {
		t.Fatal("published poster while Library was trashed")
	}
	if err := st.RestoreLibrary(ctx, owner); err != nil {
		t.Fatal(err)
	}
	if err := svc.WithArtworkDerivative(ctx, id, id, owner, false, SlotPoster, BucketOriginal, func(_ string, path string) error {
		got, err := os.ReadFile(path) // #nosec G304 -- artwork fixture path is inside the test directory.
		if err != nil || string(got) != "selected" {
			t.Fatalf("poster after restore = %q, %v", got, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestArtworkSweepRestoresManualSelectionAfterEviction(t *testing.T) {
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	ctx := t.Context()
	const id = store.MediaID("media-alpha")
	const owner = store.LibraryID("library-local")
	const source = "https://img.example.test/pinned.jpg"
	setPrimaryFile(t, st, id)
	svc := NewService(st, &fakeGrabber{}, dataDir)
	apply := store.ArtworkCandidateApply{
		WriteFilter: store.LibraryFilter{AllLibraries: true, Revealed: true},
		MediaID:     id, Slot: SlotPoster, SourceURL: source,
		Activity: store.ActivityEntry{LibraryID: owner},
		WithPublication: func(ctx context.Context, apply func(store.ArtworkFilePublication) error) error {
			return svc.WithArtworkPublication(ctx, id, owner, SlotPoster, source, []byte("pinned"), true, apply)
		},
	}
	if err := st.ApplyArtworkCandidate(ctx, apply); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(svc.PosterPath(id)); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = storetest.OpenAt(t, dataDir)
	grabber := &fakeGrabber{}
	svc = NewService(st, grabber, dataDir)
	// A fallback left by an earlier sweep must not make the next sweep
	// skip recovery of the selected poster.
	if err := writeAtomicFile(svc.PosterPath(id), []byte("fallback")); err != nil {
		t.Fatal(err)
	}
	if err := writeAtomicFile(generatedMarkerPath(svc.PosterPath(id)), nil); err != nil {
		t.Fatal(err)
	}
	runSelectedArtworkSweep(t, st, svc, id)
	if svc.IsGeneratedArtwork(id, SlotPoster) || len(grabber.calls) != 0 {
		t.Fatal("sweep generated a fallback for the selected candidate")
	}
	assertSelectedPoster(t, svc, id, owner, "pinned")
}

func TestArtworkSweepRestoresLegacyUploadedPoster(t *testing.T) {
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	ctx := t.Context()
	const id = store.MediaID("media-alpha")
	const owner = store.LibraryID("library-local")
	original := []byte("original upload")
	const normalized = "scaled jpeg"
	svc := NewService(st, &fakeScaler{}, dataDir)
	if err := svc.KeepUploadedCandidate(ctx, id, original); err != nil {
		t.Fatal(err)
	}
	// Use the catalog and file path from before the publication journal.
	sourceURL := UploadedSourceURL(original)
	if err := st.ApplyArtworkCandidate(ctx, store.ArtworkCandidateApply{
		WriteFilter: store.LibraryFilter{AllLibraries: true, Revealed: true},
		MediaID:     id, Slot: SlotPoster, SourceURL: sourceURL,
		Activity: store.ActivityEntry{LibraryID: owner},
		WithPublication: storetest.StagedPublication(func() (func() error, error) {
			return func() error { return nil }, svc.ImportManualArtwork(ctx, id, SlotPoster, original)
		}),
	}); err != nil {
		t.Fatal(err)
	}
	candidate, err := st.ArtworkCandidate(ctx, store.ArtworkCandidateID(id, SlotPoster, sourceURL), store.LibraryFilter{AllLibraries: true})
	if err != nil || !candidate.Applied {
		t.Fatalf("legacy candidate = %+v, %v", candidate, err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(svc.PosterPath(id)), selectionDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("legacy fixture journal stat = %v, want no journal", err)
	}
	if got := readSlot(t, svc.PosterPath(id)); got != normalized {
		t.Fatalf("legacy poster before eviction = %q, want %q", got, normalized)
	}
	if err := os.Remove(svc.PosterPath(id)); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = storetest.OpenAt(t, dataDir)
	grabber := &fakeScaler{}
	svc = NewService(st, grabber, dataDir)
	runSelectedArtworkSweep(t, st, svc, id)
	if svc.IsGeneratedArtwork(id, SlotPoster) || len(grabber.calls) != 0 {
		t.Fatal("sweep generated a fallback for the legacy upload")
	}
	assertSelectedPoster(t, svc, id, owner, normalized)
}

func TestArtworkStartupRepairsStaleSelectedPoster(t *testing.T) {
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	ctx := t.Context()
	const id = store.MediaID("media-alpha")
	const owner = store.LibraryID("library-local")
	const source = "https://img.example.test/pinned.jpg"
	svc := NewService(st, nil, dataDir)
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
	dst := svc.PosterPath(id)
	stale := []byte("wrong!")
	if err := writeAtomicFile(dst, stale); err != nil {
		t.Fatal(err)
	}
	// Even a marker that agrees with the active file and candidate ID
	// cannot vouch for a digest different from the retained publication.
	marker := fmt.Sprintf("%s:%x", store.ArtworkCandidateID(id, SlotPoster, source), sha256.Sum256(stale))
	if err := writeAtomicFile(selectionMarkerPath(dst), []byte(marker)); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = storetest.OpenAt(t, dataDir)
	svc = NewService(st, nil, dataDir)
	if err := svc.RecoverArtworkPublications(ctx); err != nil {
		t.Fatal(err)
	}
	assertSelectedPoster(t, svc, id, owner, "pinned")
}

func TestArtworkStartupRepairsUnmarkedLegacyUploadedPoster(t *testing.T) {
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	ctx := t.Context()
	const id = store.MediaID("media-alpha")
	const owner = store.LibraryID("library-local")
	original := []byte("original upload")
	source := UploadedSourceURL(original)
	svc := NewService(st, &fakeScaler{}, dataDir)
	if err := svc.KeepUploadedCandidate(ctx, id, original); err != nil {
		t.Fatal(err)
	}
	if err := st.ApplyArtworkCandidate(ctx, store.ArtworkCandidateApply{
		WriteFilter: store.LibraryFilter{AllLibraries: true, Revealed: true},
		MediaID:     id, Slot: SlotPoster, SourceURL: source,
		Activity: store.ActivityEntry{LibraryID: owner},
		WithPublication: storetest.StagedPublication(func() (func() error, error) {
			return func() error { return nil }, svc.ImportManualArtwork(ctx, id, SlotPoster, original)
		}),
	}); err != nil {
		t.Fatal(err)
	}
	dst := svc.PosterPath(id)
	if got := readSlot(t, dst); got != "scaled jpeg" {
		t.Fatalf("legacy poster before fallback = %q", got)
	}
	path := artworkSelectionPath(filepath.Dir(dst), SlotPoster, owner) + appliedSelectionSuffix
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("legacy retained record stat = %v, want absent", err)
	}
	if err := removeProvenanceMarkers(dst); err != nil {
		t.Fatal(err)
	}
	if err := writeAtomicFile(dst, []byte("interrupted fallback")); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = storetest.OpenAt(t, dataDir)
	svc = NewService(st, &fakeScaler{}, dataDir)
	if err := svc.RecoverArtworkPublications(ctx); err != nil {
		t.Fatal(err)
	}
	assertSelectedPoster(t, svc, id, owner, "scaled jpeg")
	// A later cache eviction must restore from the retained normalized bytes.
	if err := os.Remove(svc.uploadedCandidatePath(id, source)); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(dst); err != nil {
		t.Fatal(err)
	}
	if err := svc.RecoverArtworkPublications(ctx); err != nil {
		t.Fatal(err)
	}
	assertSelectedPoster(t, svc, id, owner, "scaled jpeg")
}

func TestArtworkStartupRepairsLegacyUploadWithUncommittedReplacement(t *testing.T) {
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	ctx := t.Context()
	const id = store.MediaID("media-alpha")
	const owner = store.LibraryID("library-local")
	original := []byte("committed upload")
	replacement := []byte("uncommitted upload")
	source := UploadedSourceURL(original)
	svc := NewService(st, nil, dataDir)
	for _, upload := range [][]byte{original, replacement} {
		if err := svc.KeepUploadedCandidate(ctx, id, upload); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.ApplyArtworkCandidate(ctx, store.ArtworkCandidateApply{
		WriteFilter: store.LibraryFilter{AllLibraries: true, Revealed: true},
		MediaID:     id, Slot: SlotPoster, SourceURL: source,
		Activity: store.ActivityEntry{LibraryID: owner},
		WithPublication: storetest.StagedPublication(func() (func() error, error) {
			return func() error { return nil }, svc.ImportManualArtwork(ctx, id, SlotPoster, original)
		}),
	}); err != nil {
		t.Fatal(err)
	}
	// The replacement reached the active file and both legacy markers before
	// the process stopped. The catalog still selects the first upload.
	dst := svc.PosterPath(id)
	if err := writeAtomicFile(dst, replacement); err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{manualMarkerPath(dst), importedMarkerPath(dst)} {
		if err := writeAtomicFile(marker, nil); err != nil {
			t.Fatal(err)
		}
	}
	if got := readSlot(t, dst); got != string(replacement) ||
		!regularFileExists(manualMarkerPath(dst)) || !regularFileExists(importedMarkerPath(dst)) {
		t.Fatalf("interrupted legacy publication did not write the poster and its markers: %q", got)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dst), selectionDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("legacy fixture journal stat = %v, want no journal", err)
	}
	candidate, err := st.ArtworkCandidate(ctx, store.ArtworkCandidateID(id, SlotPoster, source), store.LibraryFilter{AllLibraries: true})
	if err != nil || !candidate.Applied {
		t.Fatalf("committed candidate = %+v, %v", candidate, err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	svc = NewService(storetest.OpenAt(t, dataDir), nil, dataDir)
	if err := svc.RecoverArtworkPublications(ctx); err != nil {
		t.Fatal(err)
	}
	assertSelectedPoster(t, svc, id, owner, string(original))
}

func TestArtworkRecoveryRejectsLegacyReplacementAfterUploadDirectoryEviction(t *testing.T) {
	ctx := t.Context()
	const id = store.MediaID("media-alpha")
	const owner = store.LibraryID("library-local")
	st := storetest.Open(t)
	svc := NewService(st, nil, t.TempDir())
	legacyUploadPin(t, st, svc, id, owner, []byte("committed upload"))
	dst := svc.PosterPath(id)
	if err := writeAtomicFile(dst, []byte("uncommitted replacement")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(filepath.Dir(dst), uploadedCandidateDir)); err != nil {
		t.Fatal(err)
	}
	if got := readSlot(t, dst); got != "uncommitted replacement" || !regularFileExists(manualMarkerPath(dst)) || !regularFileExists(importedMarkerPath(dst)) {
		t.Fatalf("legacy fixture active poster and markers = %q, want the uncommitted replacement with markers", got)
	}
	err := svc.WithArtworkDerivative(ctx, id, id, owner, false, SlotPoster, BucketOriginal, func(_, _ string) error {
		t.Fatal("uncommitted replacement reached artwork serving")
		return nil
	})
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("serving after eviction = %v, want no poster", err)
	}
	if svc.HasPoster(id) {
		t.Fatal("uncommitted replacement is still available for inheritance")
	}
	if err := svc.FinishLibraryArtworkPublications(ctx, owner, []store.MediaID{id}); !errors.Is(err, ErrUploadedCandidateMissing) {
		t.Fatalf("encryption preflight = %v, want deferred repair of committed upload", err)
	}
	if err := st.TrashMedia(ctx, id, store.LibraryFilter{AllLibraries: true}); err != nil {
		t.Fatal(err)
	}
	if err := svc.FinishLibraryArtworkPublications(ctx, owner, []store.MediaID{id}); !errors.Is(err, ErrUploadedCandidateMissing) {
		t.Fatalf("encryption preflight for trashed Media = %v, want deferred repair", err)
	}
}

func TestArtworkRecoveryPreservesLegacyPosterWithCorruptOriginal(t *testing.T) {
	ctx := t.Context()
	const id = store.MediaID("media-alpha")
	const owner = store.LibraryID("library-local")
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	svc := NewService(st, &fakeScaler{}, dataDir)
	original := []byte("committed upload")
	legacyUploadPin(t, st, svc, id, owner, original)
	dst := svc.PosterPath(id)
	want := readSlot(t, dst)
	if err := writeAtomicFile(svc.uploadedCandidatePath(id, UploadedSourceURL(original)), []byte("corrupt upload")); err != nil {
		t.Fatal(err)
	}
	if err := svc.RecoverArtworkPublications(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("active poster after deferred repair = %v, want absent", err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	svc = NewService(storetest.OpenAt(t, dataDir), &fakeScaler{}, dataDir)
	if err := svc.RecoverArtworkPublications(ctx); err != nil {
		t.Fatal(err)
	}
	retained, err := filepath.Glob(filepath.Join(filepath.Dir(dst), selectionDir, unverifiedPosterPrefix+"*", filepath.Base(dst)))
	if err != nil || len(retained) != 1 {
		t.Fatalf("retained posters after restart = %v, %v, want one", retained, err)
	}
	if got := readSlot(t, retained[0]); got != want {
		t.Fatalf("retained poster = %q, want %q", got, want)
	}
	info, err := os.Stat(filepath.Dir(retained[0]))
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("retained poster directory = %v, %v, want owner-only access", info, err)
	}
	if err := svc.KeepUploadedCandidate(ctx, id, original); err != nil {
		t.Fatal(err)
	}
	if err := svc.RecoverArtworkPublications(ctx); err != nil {
		t.Fatal(err)
	}
	assertSelectedPoster(t, svc, id, owner, want)
	if _, err := os.Stat(retained[0]); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("retained poster after repair = %v, want absent", err)
	}
}

func TestArtworkRecoveryPreservesAppliedLegacyPosterAfterUnlockAndRestart(t *testing.T) {
	ctx := t.Context()
	const id = store.MediaID("media-alpha")
	const owner = store.LibraryID("library-local")
	filter := store.LibraryFilter{AllLibraries: true}
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	svc := NewService(st, &fakeScaler{}, dataDir)
	original := []byte("committed upload")
	legacyUploadPin(t, st, svc, id, owner, original)
	dst := svc.PosterPath(id)
	want := readSlot(t, dst)
	source := UploadedSourceURL(original)
	if err := os.Remove(svc.uploadedCandidatePath(id, source)); err != nil {
		t.Fatal(err)
	}
	if err := svc.FinishLibraryArtworkPublications(ctx, owner, []store.MediaID{id}); !errors.Is(err, ErrUploadedCandidateMissing) {
		t.Fatalf("initial repair = %v, want deferred repair", err)
	}
	held, err := filepath.Glob(filepath.Join(filepath.Dir(dst), selectionDir, unverifiedPosterPrefix+"*", filepath.Base(dst)))
	if err != nil || len(held) != 1 {
		t.Fatalf("held posters before unlock = %v, %v, want one", held, err)
	}
	if err := svc.WithMediaArtworkMutation(ctx, id, func(ctx context.Context) error {
		_, err := st.SetMediaFieldLock(ctx, id, store.ArtworkLockField(SlotPoster), false, filter)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = storetest.OpenAt(t, dataDir)
	svc = NewService(st, &fakeScaler{}, dataDir)
	candidate, err := st.ArtworkCandidate(ctx, store.ArtworkCandidateID(id, SlotPoster, source), filter)
	if err != nil || !candidate.Applied {
		t.Fatalf("candidate after unlock and restart = %+v, %v, want applied", candidate, err)
	}
	if manual, err := st.ArtworkSlotManual(ctx, id, SlotPoster); err != nil || manual {
		t.Fatalf("manual lock after restart = %v, %v, want unlocked", manual, err)
	}
	if err := svc.RecoverArtworkPublications(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(held[0]); err != nil || string(got) != want {
		t.Fatalf("held poster after restart = %q, %v, want %q", got, err, want)
	}
	if svc.HasPoster(id) {
		t.Fatal("held poster is available for inheritance")
	}
	if err := svc.KeepUploadedCandidate(ctx, id, original); err != nil {
		t.Fatal(err)
	}
	if err := svc.RecoverArtworkPublications(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(held[0]); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("held poster after repair = %v, want absent", err)
	}
	// After repair the journal is sufficient even if both caches are evicted.
	for _, path := range []string{dst, svc.uploadedCandidatePath(id, source)} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.RecoverArtworkPublications(ctx); err != nil {
		t.Fatal(err)
	}
	assertSelectedPoster(t, svc, id, owner, want)
}

func legacyUploadPin(t *testing.T, st *store.Store, svc *Service, id store.MediaID, owner store.LibraryID, original []byte) {
	t.Helper()
	ctx := t.Context()
	if err := svc.KeepUploadedCandidate(ctx, id, original); err != nil {
		t.Fatal(err)
	}
	if err := st.ApplyArtworkCandidate(ctx, store.ArtworkCandidateApply{
		WriteFilter: store.LibraryFilter{AllLibraries: true, Revealed: true},
		MediaID:     id, Slot: SlotPoster, SourceURL: UploadedSourceURL(original),
		Activity: store.ActivityEntry{LibraryID: owner},
		WithPublication: storetest.StagedPublication(func() (func() error, error) {
			return func() error { return nil }, svc.ImportManualArtwork(ctx, id, SlotPoster, original)
		}),
	}); err != nil {
		t.Fatal(err)
	}
}

func runSelectedArtworkSweep(t *testing.T, st *store.Store, svc *Service, id store.MediaID) {
	t.Helper()
	ctx := t.Context()
	now := time.Now().UTC()
	job, err := NewSelectedSweepJob([]store.MediaID{id}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.EnqueueJob(ctx, job); err != nil {
		t.Fatal(err)
	}
	registry := jobs.NewRegistry(st, "worker")
	registry.Register(SweepJobKind, SweepHandler(svc))
	executed, err := registry.RunOne(ctx, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	finished, err := st.Job(ctx, executed.ID)
	if err != nil || finished.Status != store.JobStatusCompleted {
		t.Fatalf("sweep status = %+v, %v", finished, err)
	}
}

func assertSelectedPoster(t *testing.T, svc *Service, id store.MediaID, owner store.LibraryID, want string) {
	t.Helper()
	// Inheritance reads the active file directly. Check before invoking
	// the serving path, which also has its own recovery step.
	if got := readSlot(t, svc.PosterPath(id)); got != want {
		t.Fatalf("active poster = %q, want %q", got, want)
	}
	if err := svc.WithArtworkDerivative(t.Context(), id, id, owner, false, SlotPoster, BucketOriginal, func(_ string, path string) error {
		if got := readSlot(t, path); got != want {
			t.Fatalf("served poster = %q, want %q", got, want)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestArtworkUploadAbortCannotRestoreOverProviderWrite(t *testing.T) {
	st := storetest.Open(t)
	svc := NewService(st, nil, t.TempDir())
	ctx := t.Context()
	const id = store.MediaID("media-alpha")
	const owner = store.LibraryID("library-local")
	upload := []byte("upload")
	source := UploadedSourceURL(upload)
	if err := svc.ImportArtwork(ctx, id, SlotPoster, []byte("previous")); err != nil {
		t.Fatal(err)
	}
	injected := errors.New("reject staged upload")
	staged := make(chan struct{})
	allowAbort := make(chan struct{})
	uploadDone := make(chan error, 1)
	go func() {
		uploadDone <- st.ApplyArtworkCandidate(ctx, store.ArtworkCandidateApply{
			WriteFilter: store.LibraryFilter{AllLibraries: true, Revealed: true},
			MediaID:     id, Slot: SlotPoster, SourceURL: source,
			Activity: store.ActivityEntry{LibraryID: owner},
			WithPublication: func(ctx context.Context, apply func(store.ArtworkFilePublication) error) error {
				return svc.WithArtworkPublication(ctx, id, owner, SlotPoster, source, upload, false, func(pub store.ArtworkFilePublication) error {
					stage := pub.Stage
					pub.Stage = func() (func() error, error) {
						abort, err := stage()
						close(staged)
						<-allowAbort
						return abort, errors.Join(err, injected)
					}
					return apply(pub)
				})
			},
		})
	}()
	<-staged
	providerDone := make(chan error, 1)
	go func() { providerDone <- svc.ImportArtwork(ctx, id, SlotPoster, []byte("provider")) }()
	close(allowAbort)
	if err := <-uploadDone; !errors.Is(err, injected) {
		t.Fatalf("upload result = %v, want staging failure", err)
	}
	if err := <-providerDone; err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(svc.PosterPath(id)); err != nil || string(got) != "provider" {
		t.Fatalf("poster after abort and import = %q, %v", got, err)
	}
}

func TestArtworkPinRejectsMoveBetweenStagingAndCandidateCommit(t *testing.T) {
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	svc := NewService(st, nil, dataDir)
	ctx := t.Context()
	const id = store.MediaID("media-alpha")
	const owner = store.LibraryID("library-local")
	const source = "https://img.example.test/pin.jpg"
	if err := svc.ImportArtwork(ctx, id, SlotPoster, []byte("previous")); err != nil {
		t.Fatal(err)
	}
	staged := false
	err := st.ApplyArtworkCandidate(ctx, store.ArtworkCandidateApply{
		WriteFilter: store.LibraryFilter{AllLibraries: true, Revealed: true},
		MediaID:     id, Slot: SlotPoster, SourceURL: source,
		Activity: store.ActivityEntry{LibraryID: owner},
		WithPublication: func(ctx context.Context, apply func(store.ArtworkFilePublication) error) error {
			return svc.WithArtworkPublication(ctx, id, owner, SlotPoster, source, []byte("pin"), true, func(pub store.ArtworkFilePublication) error {
				stage := pub.Stage
				pub.Stage = func() (func() error, error) {
					abort, err := stage()
					if err == nil {
						staged = true
						storetest.MoveMediaToLibrary(t, dataDir, id, "library-archive")
					}
					return abort, err
				}
				return apply(pub)
			})
		},
	})
	if !staged || !errors.Is(err, store.ValidationError("media not found")) {
		t.Fatalf("pin staged=%t err=%v, want rejection after moving", staged, err)
	}
	if got, err := os.ReadFile(svc.PosterPath(id)); err != nil || string(got) != "previous" {
		t.Fatalf("poster after rejected pin = %q, %v", got, err)
	}
}

func TestHoldUnverifiedPosterKeepsFirstCopyAndSkipsGeneratedFallbacks(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "artwork-[x]")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "poster.jpg")
	if err := writeAtomicFile(dst, []byte("first")); err != nil {
		t.Fatal(err)
	}
	if err := holdUnverifiedPoster(dst); err != nil {
		t.Fatal(err)
	}
	// Later sweeps regenerate a fallback and ask to hold it again.
	for i := range 3 {
		if err := writeAtomicFile(dst, []byte("generated")); err != nil {
			t.Fatal(err)
		}
		if i%2 == 0 {
			if err := writeAtomicFile(generatedMarkerPath(dst), nil); err != nil {
				t.Fatal(err)
			}
		} else if err := os.Remove(generatedMarkerPath(dst)); err != nil {
			t.Fatal(err)
		}
		if err := holdUnverifiedPoster(dst); err != nil {
			t.Fatal(err)
		}
	}
	journal := filepath.Join(dir, selectionDir)
	held, err := os.ReadDir(journal)
	if err != nil || len(held) != 1 || readSlot(t, filepath.Join(journal, held[0].Name(), filepath.Base(dst))) != "first" {
		t.Fatalf("held copies = %v, %v, want only the first", held, err)
	}
	if got := readSlot(t, dst); got != "generated" {
		t.Fatalf("active poster = %q, want the fallback left in place", got)
	}
}

// A sidecar lock left from before a manual upload pin is stale: the pin
// keeps its retained copy and comes back after eviction.
// A sidecar lock marker that survived a later manual upload no longer names
// the active poster, so it never outranks the upload's journal: an evicted or
// overwritten poster is republished from the upload.
func TestArtworkStaleSidecarLockKeepsManualUploadJournal(t *testing.T) {
	for _, damage := range []string{"evicted", "overwritten", "pre-digest marker"} {
		t.Run(damage, func(t *testing.T) {
			staleSidecarLockKeepsUploadJournal(t, damage != "overwritten", damage == "pre-digest marker")
		})
	}
}

// A pre-digest marker older than the applied upload must not bind unrelated
// active bytes: recovery holds the journal, and a re-import binds nothing
// because the poster is not the sidecar's image.
func staleLegacyMarkerLeavesUploadJournal(t *testing.T, svc *Service, sidecar, journal string, settle func()) {
	t.Helper()
	dst := svc.PosterPath("media-alpha")
	stripSlotLockDigest(t, dst)
	if err := os.WriteFile(dst, []byte("unrelated bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	settle()
	if changed, err := svc.ImportLocalArtwork(t.Context(), "media-alpha", SlotPoster, filepath.Dir(sidecar), sidecar); err != nil || changed {
		t.Fatalf("re-import = %v, %v; want false, nil", changed, err)
	}
	settle()
	if !regularFileExists(journal) {
		t.Fatal("pre-digest marker discarded the manual upload journal")
	}
	if lock, _ := readSlotLock(dst); lock.Digest != "" {
		t.Fatal("pre-digest marker was bound to bytes that are not the sidecar's")
	}
}

func staleSidecarLockKeepsUploadJournal(t *testing.T, evict, legacy bool) {
	const id = store.MediaID("media-alpha")
	const owner = store.LibraryID("library-local")
	ctx := store.WithArtworkOwner(t.Context(), owner)
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	svc := NewService(st, &fakeScaler{}, dataDir)
	sidecar := writeSidecar(t, t.TempDir(), "poster.jpg", testJPEG)
	if changed, err := svc.ImportLocalArtwork(ctx, id, SlotPoster, filepath.Dir(sidecar), sidecar); err != nil || !changed {
		t.Fatalf("ImportLocalArtwork = %v, %v; want true, nil", changed, err)
	}
	original := []byte("manual upload")
	if err := svc.KeepUploadedCandidate(ctx, id, original); err != nil {
		t.Fatal(err)
	}
	source := UploadedSourceURL(original)
	if err := st.ApplyArtworkCandidate(ctx, store.ArtworkCandidateApply{
		WriteFilter: store.LibraryFilter{AllLibraries: true, Revealed: true},
		MediaID:     id, Slot: SlotPoster, SourceURL: source,
		Activity: store.ActivityEntry{LibraryID: owner},
		WithPublication: func(ctx context.Context, apply func(store.ArtworkFilePublication) error) error {
			return svc.WithArtworkPublication(ctx, id, owner, SlotPoster, source, original, true, apply)
		},
	}); err != nil {
		t.Fatal(err)
	}
	dst := svc.PosterPath(id)
	journal := artworkSelectionPath(filepath.Dir(dst), SlotPoster, owner) + appliedSelectionSuffix
	if !regularFileExists(lockMarkerPath(dst)) || !regularFileExists(journal) {
		t.Fatal("fixture lacks the stale sidecar lock or the applied journal")
	}
	settle := func() {
		t.Helper()
		if err := svc.WithMediaArtworkMutation(ctx, id, func(context.Context) error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	settle()
	if !regularFileExists(journal) {
		t.Fatal("stale sidecar lock discarded the manual upload journal")
	}
	if legacy {
		staleLegacyMarkerLeavesUploadJournal(t, svc, sidecar, journal, settle)
	}
	if evict {
		if err := os.Remove(dst); err != nil {
			t.Fatal(err)
		}
	} else if err := os.WriteFile(dst, []byte("unrelated bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	settle()
	if !hasArtworkSelection(dst, store.ArtworkCandidateID(id, SlotPoster, source), "") {
		t.Fatal("damaged manual upload was not republished")
	}
}

func TestArtworkSidecarSupersedesAppliedUploadAfterUnlock(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(map[bool]string{false: "digest", true: "pre-digest marker"}[legacy], func(t *testing.T) {
			sidecarSupersedesAppliedUpload(t, legacy)
		})
	}
}

// A pre-digest marker still names a sidecar that exists. Reads hold the
// upload's journal without writing; a re-import of that sidecar binds the
// marker to the active poster's digest, and it then beats the older upload.
func sidecarSupersedesAppliedUpload(t *testing.T, legacy bool) {
	ctx := t.Context()
	const id = store.MediaID("media-alpha")
	const owner = store.LibraryID("library-local")
	filter := store.LibraryFilter{AllLibraries: true}
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	svc := NewService(st, &fakeScaler{}, dataDir)
	legacyUploadPin(t, st, svc, id, owner, []byte("committed upload"))
	if err := svc.WithMediaArtworkMutation(ctx, id, func(ctx context.Context) error {
		_, err := st.SetMediaFieldLock(ctx, id, store.ArtworkLockField(SlotPoster), false, filter)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	sidecar := writeSidecar(t, t.TempDir(), "poster.jpg", testJPEG)
	changed, err := svc.ImportLocalArtwork(ctx, id, SlotPoster, filepath.Dir(sidecar), sidecar)
	if err != nil || !changed {
		t.Fatalf("ImportLocalArtwork = %v, %v; want true, nil", changed, err)
	}
	if legacy {
		stripSlotLockDigest(t, svc.PosterPath(id))
		marker, err := os.ReadFile(lockMarkerPath(svc.PosterPath(id)))
		if err != nil {
			t.Fatal(err)
		}
		if err := svc.WithArtworkDerivative(ctx, id, id, owner, false, SlotPoster, BucketOriginal, func(_, _ string) error {
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if after, err := os.ReadFile(lockMarkerPath(svc.PosterPath(id))); err != nil || string(after) != string(marker) {
			t.Fatalf("read rewrote the pre-digest marker: %q, %v", after, err)
		}
		if changed, err := svc.ImportLocalArtwork(ctx, id, SlotPoster, filepath.Dir(sidecar), sidecar); err != nil || changed {
			t.Fatalf("re-import = %v, %v; want false, nil", changed, err)
		}
	}
	check := func(stage string, svc *Service) {
		t.Helper()
		// Serving runs recovery, which must not republish the upload.
		if err := svc.WithArtworkDerivative(ctx, id, id, owner, false, SlotPoster, BucketOriginal, func(_, _ string) error {
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		// Republishing the upload would restore its selection marker.
		dst := svc.PosterPath(id)
		if regularFileExists(selectionMarkerPath(dst)) || !regularFileExists(lockMarkerPath(dst)) {
			t.Fatalf("%s: upload was republished over the sidecar", stage)
		}
		if lock, _ := readSlotLock(dst); lock.Digest == "" {
			t.Fatalf("%s: sidecar marker was not bound to the poster digest", stage)
		}
	}
	check("read", svc)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = storetest.OpenAt(t, dataDir)
	svc = NewService(st, &fakeScaler{}, dataDir)
	if err := svc.RecoverArtworkPublications(ctx); err != nil {
		t.Fatal(err)
	}
	check("restart", svc)
}

// versionedScaler normalizes to version+input, so a changed version models
// an FFmpeg upgrade that re-encodes the same sidecar to different bytes.
type versionedScaler struct {
	fakeGrabber
	version string
	calls   int
}

func (f *versionedScaler) ScaleArtwork(context.Context, string, int, bool) ([]byte, error) {
	return []byte(f.version + "scaled"), nil
}

func (f *versionedScaler) NormalizeArtwork(_ context.Context, data []byte, _ int, _ bool) ([]byte, error) {
	f.calls++
	return append([]byte(f.version), data...), nil
}

// legacySidecarOverJournaledUpload applies an upload with a retained
// journal, unlocks the slot, imports a sidecar over it under normalizer v1
// and strips the marker's digest. It returns the service, sidecar, scaler
// and the upload's normalized bytes.
func legacySidecarOverJournaledUpload(t *testing.T, id store.MediaID, owner store.LibraryID) (*store.Store, *Service, string, *versionedScaler, []byte) {
	t.Helper()
	ctx := store.WithArtworkOwner(t.Context(), owner)
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	setPrimaryFile(t, st, id)
	scaler := &versionedScaler{fakeGrabber: fakeGrabber{embedded: true}, version: "v1:"}
	svc := NewService(st, scaler, dataDir)
	original := []byte("committed upload")
	if err := svc.KeepUploadedCandidate(ctx, id, original); err != nil {
		t.Fatal(err)
	}
	source := UploadedSourceURL(original)
	if err := st.ApplyArtworkCandidate(ctx, store.ArtworkCandidateApply{
		WriteFilter: store.LibraryFilter{AllLibraries: true, Revealed: true},
		MediaID:     id, Slot: SlotPoster, SourceURL: source,
		Activity: store.ActivityEntry{LibraryID: owner},
		WithPublication: func(ctx context.Context, apply func(store.ArtworkFilePublication) error) error {
			return svc.WithArtworkPublication(ctx, id, owner, SlotPoster, source, original, true, apply)
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.WithMediaArtworkMutation(ctx, id, func(ctx context.Context) error {
		_, err := st.SetMediaFieldLock(ctx, id, store.ArtworkLockField(SlotPoster), false, store.LibraryFilter{AllLibraries: true})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	sidecar := writeSidecar(t, t.TempDir(), "poster.jpg", testJPEG)
	if changed, err := svc.ImportLocalArtwork(ctx, id, SlotPoster, filepath.Dir(sidecar), sidecar); err != nil || !changed {
		t.Fatalf("ImportLocalArtwork = %v, %v; want true, nil", changed, err)
	}
	dst := svc.PosterPath(id)
	stripSlotLockDigest(t, dst)
	journal := artworkSelectionPath(filepath.Dir(dst), SlotPoster, owner) + appliedSelectionSuffix
	if !regularFileExists(journal) {
		t.Fatal("fixture: the applied upload's journal is gone before the re-import")
	}
	return st, svc, sidecar, scaler, append([]byte("v1:"), original...)
}

// reimportUnchangedSidecar re-imports sidecar three times and fails if any
// pass after the first re-normalizes it.
func reimportUnchangedSidecar(t *testing.T, svc *Service, scaler *versionedScaler, id store.MediaID, sidecar string) {
	t.Helper()
	for pass := range 3 {
		scaler.calls = 0
		if changed, err := svc.ImportLocalArtwork(t.Context(), id, SlotPoster, filepath.Dir(sidecar), sidecar); err != nil || changed {
			t.Fatalf("pass %d: re-import = %v, %v; want false, nil", pass, changed, err)
		}
		if pass > 0 && scaler.calls != 0 {
			t.Fatalf("pass %d re-normalized the unchanged sidecar %d times", pass, scaler.calls)
		}
	}
}

// A pre-digest marker over a poster that a pick holds is retired on the
// first re-import (CORE-3764): the poster is exactly the applied upload's
// journaled bytes, so the marker records the sidecar's digest, later passes
// skip the unchanged sidecar, and the upload keeps the slot.
func TestArtworkLegacyMarkerRetiredUnderJournaledUpload(t *testing.T) {
	const id = store.MediaID("media-alpha")
	const owner = store.LibraryID("library-local")
	_, svc, sidecar, scaler, upload := legacySidecarOverJournaledUpload(t, id, owner)
	dst := svc.PosterPath(id)
	if err := os.WriteFile(dst, upload, 0o600); err != nil {
		t.Fatal(err)
	}
	reimportUnchangedSidecar(t, svc, scaler, id, sidecar)
	sidecarDigest := artworkDigest(append([]byte("v1:"), testJPEG...))
	if lock, ok := readSlotLock(dst); !ok || lock.Digest != sidecarDigest {
		t.Fatalf("legacy marker = %+v, %v; want retired to the sidecar's digest", lock, ok)
	}
	if err := svc.WithArtworkDerivative(t.Context(), id, id, owner, false, SlotPoster, BucketOriginal, func(_, _ string) error {
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	candidate := store.ArtworkCandidateID(id, SlotPoster, UploadedSourceURL([]byte("committed upload")))
	if got := readSlot(t, dst); got != string(upload) || !hasArtworkSelection(dst, candidate, "") {
		t.Fatalf("poster = %q; want the applied upload to keep the slot", got)
	}
}

// After an FFmpeg upgrade the unchanged sidecar normalizes to other bytes
// than the poster it produced. With no pick holding the poster, the
// pre-digest marker binds to the active poster (CORE-3764): the applied
// upload's journal is not republished over the operator's sidecar, and
// removing the sidecar still releases the lock.
func TestArtworkLegacyMarkerBindsAcrossNormalizerDrift(t *testing.T) {
	const id = store.MediaID("media-alpha")
	const owner = store.LibraryID("library-local")
	_, svc, sidecar, scaler, _ := legacySidecarOverJournaledUpload(t, id, owner)
	dst := svc.PosterPath(id)
	sidecarPoster := readSlot(t, dst)
	scaler.version = "v2:"
	reimportUnchangedSidecar(t, svc, scaler, id, sidecar)
	if lock, ok := readSlotLock(dst); !ok || lock.Digest != artworkDigest([]byte(sidecarPoster)) {
		t.Fatalf("legacy marker = %+v, %v; want bound to the active poster", lock, ok)
	}
	if sidecarState(dst) != sidecarActive {
		t.Fatal("bound marker does not verify the active poster")
	}
	if err := svc.WithArtworkDerivative(t.Context(), id, id, owner, false, SlotPoster, BucketOriginal, func(_, _ string) error {
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := readSlot(t, dst); got != sidecarPoster {
		t.Fatalf("poster = %q; want the sidecar's poster %q kept", got, sidecarPoster)
	}
	if err := os.Remove(sidecar); err != nil {
		t.Fatal(err)
	}
	if err := svc.RefreshEmbeddedPoster(t.Context(), id, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if regularFileExists(lockMarkerPath(dst)) || len(scaler.embeddedCalls) != 1 {
		t.Fatalf("lock kept after the sidecar was removed (embedded calls %v)", scaler.embeddedCalls)
	}
}

// A manual marker is positive evidence that a pick holds the poster, even
// when no journal has its bytes: the pre-digest marker retires to the
// sidecar's digest instead of binding over the pick (CORE-3764).
func TestArtworkLegacyMarkerRetiredUnderManualMarker(t *testing.T) {
	const id = store.MediaID("media-alpha")
	const owner = store.LibraryID("library-local")
	_, svc, sidecar, scaler, _ := legacySidecarOverJournaledUpload(t, id, owner)
	dst := svc.PosterPath(id)
	if err := os.WriteFile(dst, []byte("operator pick"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeAtomicFile(manualMarkerPath(dst), nil); err != nil {
		t.Fatal(err)
	}
	scaler.version = "v2:"
	reimportUnchangedSidecar(t, svc, scaler, id, sidecar)
	if lock, ok := readSlotLock(dst); !ok || lock.Digest != artworkDigest(append([]byte("v2:"), testJPEG...)) {
		t.Fatalf("legacy marker = %+v, %v; want retired to the sidecar's digest", lock, ok)
	}
	if sidecarState(dst) != sidecarNone {
		t.Fatal("retired marker still speaks for the picked poster")
	}
}

// Unreadable journals are no proof that nothing holds the poster: binding
// fails and leaves the marker unbound, so recovery keeps holding the
// upload's journal (CORE-3764). Discovery runs recovery first, which reads
// the same journals, so bind is exercised directly.
func TestArtworkLegacyMarkerStaysUnboundWhenJournalsUnreadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads mode-0 files")
	}
	const id = store.MediaID("media-alpha")
	const owner = store.LibraryID("library-local")
	for _, tc := range []struct {
		name       string
		unreadable func(dst string) string
	}{
		{"directory", func(dst string) string { return filepath.Join(filepath.Dir(dst), selectionDir) }},
		{"journal", func(dst string) string {
			return artworkSelectionPath(filepath.Dir(dst), SlotPoster, owner) + appliedSelectionSuffix
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, svc, _, _, _ := legacySidecarOverJournaledUpload(t, id, owner)
			dst := svc.PosterPath(id)
			want, ok := readSlotLock(dst)
			if !ok || want.Digest != "" {
				t.Fatalf("fixture marker = %+v, %v; want pre-digest", want, ok)
			}
			path := tc.unreadable(dst)
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(path, info.Mode().Perm()) })
			drifted := artworkDigest(append([]byte("v2:"), testJPEG...))
			if err := bindSlotLockDigest(dst, SlotPoster, want, drifted); !errors.Is(err, fs.ErrPermission) {
				t.Fatalf("bind = %v; want the journal read error", err)
			}
			if lock, ok := readSlotLock(dst); !ok || lock.Digest != "" {
				t.Fatalf("legacy marker = %+v, %v; want it left unbound", lock, ok)
			}
		})
	}
}

// Re-locking the slot after a sidecar replaced an unlocked upload pins the
// sidecar. The lock must not be read as evidence for the older upload.
func TestArtworkRelockedSidecarKeepsReplacedUploadOut(t *testing.T) {
	for _, journaled := range []bool{false, true} {
		t.Run(map[bool]string{false: "legacy", true: "journaled"}[journaled], func(t *testing.T) {
			const id = store.MediaID("media-alpha")
			const owner = store.LibraryID("library-local")
			ctx := store.WithArtworkOwner(t.Context(), owner)
			filter := store.LibraryFilter{AllLibraries: true}
			dataDir := storetest.MigratedDataDir(t)
			st := storetest.OpenAt(t, dataDir)
			svc := NewService(st, &fakeScaler{}, dataDir)
			original := []byte("replaced upload")
			if !journaled {
				legacyUploadPin(t, st, svc, id, owner, original)
			} else {
				if err := svc.KeepUploadedCandidate(ctx, id, original); err != nil {
					t.Fatal(err)
				}
				source := UploadedSourceURL(original)
				if err := st.ApplyArtworkCandidate(ctx, store.ArtworkCandidateApply{
					WriteFilter: store.LibraryFilter{AllLibraries: true, Revealed: true},
					MediaID:     id, Slot: SlotPoster, SourceURL: source,
					Activity: store.ActivityEntry{LibraryID: owner},
					WithPublication: func(ctx context.Context, apply func(store.ArtworkFilePublication) error) error {
						return svc.WithArtworkPublication(ctx, id, owner, SlotPoster, source, original, true, apply)
					},
				}); err != nil {
					t.Fatal(err)
				}
			}
			if err := svc.WithMediaArtworkMutation(ctx, id, func(ctx context.Context) error {
				_, err := st.SetMediaFieldLock(ctx, id, store.ArtworkLockField(SlotPoster), false, filter)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			sidecar := writeSidecar(t, t.TempDir(), "poster.jpg", testJPEG)
			if changed, err := svc.ImportLocalArtwork(ctx, id, SlotPoster, filepath.Dir(sidecar), sidecar); err != nil || !changed {
				t.Fatalf("ImportLocalArtwork = %v, %v; want true, nil", changed, err)
			}
			// Lock the sidecar without the artwork lock, so no recovery runs
			// between the import and the re-lock.
			if _, err := st.SetMediaFieldLock(ctx, id, store.ArtworkLockField(SlotPoster), true, filter); err != nil {
				t.Fatal(err)
			}
			if err := svc.WithMediaArtworkMutation(ctx, id, func(context.Context) error { return nil }); err != nil {
				t.Fatal(err)
			}
			dst := svc.PosterPath(id)
			if regularFileExists(selectionMarkerPath(dst)) || !regularFileExists(lockMarkerPath(dst)) {
				t.Fatal("re-locking the sidecar republished the upload it replaced")
			}
		})
	}
}

type revokeOnNormalize struct {
	scalerFunc
	revoke func()
}

func (r revokeOnNormalize) NormalizeArtwork(_ context.Context, data []byte, _ int, _ bool) ([]byte, error) {
	r.revoke()
	return data, nil
}

// A scope revoked while the upload normalizes must not stage durable bytes:
// the journal write re-resolves the scope under its own guard.
func TestArtworkUploadRevokedDuringNormalizationStagesNothing(t *testing.T) {
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	ctx := t.Context()
	svc := NewService(st, revokeOnNormalize{revoke: func() {
		if err := st.RevokeDevice(ctx, "device-mac"); err != nil {
			t.Error(err)
		}
	}}, dataDir)
	const id = store.MediaID("media-alpha")
	const owner = store.LibraryID("library-local")
	const source = "beamfall-upload://sha256/revoked"
	journal := artworkSelectionPath(filepath.Dir(svc.PosterPath(id)), SlotPoster, owner)
	staged := false
	err := st.ApplyArtworkCandidate(ctx, store.ArtworkCandidateApply{
		WriteFilter: store.LibraryFilter{AllLibraries: true}.
			WithWriteScope("profile-default", "session-manager", store.LibraryWriteManager),
		MediaID: id, Slot: SlotPoster, SourceURL: source,
		Activity: store.ActivityEntry{LibraryID: owner},
		WithPublication: func(ctx context.Context, apply func(store.ArtworkFilePublication) error) error {
			return svc.WithArtworkPublication(ctx, id, owner, SlotPoster, source, []byte("revoked"), true, func(pub store.ArtworkFilePublication) error {
				stage := pub.Stage
				pub.Stage = func() (func() error, error) {
					abort, err := stage()
					staged = regularFileExists(journal)
					return abort, err
				}
				return apply(pub)
			})
		},
	})
	if err == nil || staged {
		t.Fatalf("revoked upload = %v, staged journal %v", err, staged)
	}
}
