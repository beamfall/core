package artwork

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// undoJournals lists the undo records a Media's artwork directory holds.
func undoJournals(t *testing.T, svc *Service, id store.MediaID) []string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(svc.dir, string(id), pinUndoPrefix+"*"+pinUndoSuffix))
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// TestKeepUploadedCandidateSettlesItsUndoRecord: a keep that completes leaves
// the original and no undo record.
func TestKeepUploadedCandidateSettlesItsUndoRecord(t *testing.T) {
	svc := NewService(storetest.Open(t), &fakeGrabber{}, t.TempDir())
	data := []byte("settled upload")
	if err := svc.KeepUploadedCandidate(context.Background(), "media-alpha", data); err != nil {
		t.Fatal(err)
	}
	if got := undoJournals(t, svc, "media-alpha"); len(got) != 0 {
		t.Fatalf("settled keep left undo records %v", got)
	}
	if _, err := svc.UploadedCandidate("media-alpha", UploadedSourceURL(data)); err != nil {
		t.Fatalf("original missing after keep: %v", err)
	}
}

// TestRecoverUploadUndoRestartBoundaries drives each restart point of an
// interrupted keep: before the original's rename, and after it with and without
// a candidate row that names the original.
func TestRecoverUploadUndoRestartBoundaries(t *testing.T) {
	const media = store.MediaID("media-alpha")
	data := []byte("interrupted upload")
	sourceURL := UploadedSourceURL(data)
	candidate := store.ArtworkCandidateID(media, SlotPoster, sourceURL)
	cases := []struct {
		name         string
		writeOrig    bool
		live         []string
		wantOriginal bool
		wantRemoved  int
	}{
		{"before rename", false, nil, false, 0},
		{"after rename, failed upload leaves no orphan", true, nil, false, 1},
		{"after rename, candidate names the original", true, []string{candidate}, true, 0},
		{"after rename, candidate of another slot", true, []string{store.ArtworkCandidateID(media, SlotBackdrop, sourceURL)}, true, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := NewService(storetest.Open(t), &fakeGrabber{}, t.TempDir())
			dst := svc.uploadedCandidatePath(media, sourceURL)
			if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
				t.Fatal(err)
			}
			fence, found, err := svc.store.ReadArtworkFence(context.Background(), media, KnownSlots)
			if err != nil || !found {
				t.Fatalf("ReadArtworkFence found=%v err=%v", found, err)
			}
			if _, err := writePinUndo(filepath.Join(svc.dir, string(media)), sourceURL, fence); err != nil {
				t.Fatal(err)
			}
			if tc.writeOrig {
				if err := writeAtomicFile(dst, data); err != nil {
					t.Fatal(err)
				}
			}
			removed, err := svc.RecoverUploadUndo(context.Background(), tc.live)
			if err != nil {
				t.Fatalf("RecoverUploadUndo: %v", err)
			}
			if removed != tc.wantRemoved {
				t.Fatalf("removed = %d, want %d", removed, tc.wantRemoved)
			}
			_, statErr := os.Stat(dst)
			if (statErr == nil) != tc.wantOriginal {
				t.Fatalf("original present = %v, want %v", statErr == nil, tc.wantOriginal)
			}
			if got := undoJournals(t, svc, media); len(got) != 0 {
				t.Fatalf("recovery left undo records %v", got)
			}
		})
	}
}

// TestRecoverUploadUndoKeepsOriginalOnUnreadableRecord: a record that cannot be
// parsed is neither acted on nor deleted.
func TestRecoverUploadUndoKeepsOriginalOnUnreadableRecord(t *testing.T) {
	svc := NewService(storetest.Open(t), &fakeGrabber{}, t.TempDir())
	dir := filepath.Join(svc.dir, "media-alpha")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(dir, pinUndoPrefix+"x"+pinUndoSuffix)
	if err := os.WriteFile(bad, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RecoverUploadUndo(context.Background(), nil); err == nil {
		t.Fatal("RecoverUploadUndo accepted an unreadable record")
	}
	if _, err := os.Stat(bad); err != nil {
		t.Fatalf("unreadable record was deleted: %v", err)
	}
}

// TestRecoverUploadUndoFencesRollback: a record whose Media or slot revision no
// longer matches keeps the original (a recreated Media or a moved slot is not
// rolled back) but is still unlinked.
func TestRecoverUploadUndoFencesRollback(t *testing.T) {
	const media = store.MediaID("media-alpha")
	data := []byte("fenced upload")
	sourceURL := UploadedSourceURL(data)
	cases := map[string]func(*store.ArtworkFence){
		"recreated media":       func(f *store.ArtworkFence) { f.MediaSeq++ },
		"changed slot revision": func(f *store.ArtworkFence) { f.SlotRevisions[SlotPoster] = "other|manual|" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			svc := NewService(storetest.Open(t), &fakeGrabber{}, t.TempDir())
			fence, found, err := svc.store.ReadArtworkFence(context.Background(), media, KnownSlots)
			if err != nil || !found {
				t.Fatalf("ReadArtworkFence found=%v err=%v", found, err)
			}
			mutate(&fence)
			dst := svc.uploadedCandidatePath(media, sourceURL)
			if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
				t.Fatal(err)
			}
			if _, err := writePinUndo(filepath.Join(svc.dir, string(media)), sourceURL, fence); err != nil {
				t.Fatal(err)
			}
			if err := writeAtomicFile(dst, data); err != nil {
				t.Fatal(err)
			}
			removed, err := svc.RecoverUploadUndo(context.Background(), nil)
			if err != nil || removed != 0 {
				t.Fatalf("RecoverUploadUndo removed=%d err=%v, want 0 nil", removed, err)
			}
			if _, err := os.Stat(dst); err != nil {
				t.Fatalf("fenced recovery removed the original: %v", err)
			}
			if got := undoJournals(t, svc, media); len(got) != 0 {
				t.Fatalf("recovery left undo records %v", got)
			}
		})
	}
}

// TestRecoverUploadUndoPurgesProtectedLibrary: a Media that is now in a
// protected Library has the recorded original purged, not kept.
func TestRecoverUploadUndoPurgesProtectedLibrary(t *testing.T) {
	const media = store.MediaID("media-alpha")
	data := []byte("protected upload")
	sourceURL := UploadedSourceURL(data)
	svc := NewService(storetest.Open(t), &fakeGrabber{}, t.TempDir())
	fence, _, err := svc.store.ReadArtworkFence(context.Background(), media, KnownSlots)
	if err != nil {
		t.Fatal(err)
	}
	dst := svc.uploadedCandidatePath(media, sourceURL)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := writePinUndo(filepath.Join(svc.dir, string(media)), sourceURL, fence); err != nil {
		t.Fatal(err)
	}
	if err := writeAtomicFile(dst, data); err != nil {
		t.Fatal(err)
	}
	svc.sealed = func(store.LibraryID) bool { return true }
	live := []string{store.ArtworkCandidateID(media, SlotPoster, sourceURL)}
	removed, err := svc.RecoverUploadUndo(context.Background(), live)
	if err != nil || removed != 1 {
		t.Fatalf("RecoverUploadUndo removed=%d err=%v, want 1 nil", removed, err)
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatalf("protected original still present: %v", err)
	}
}
