package graph

import (
	"context"
	"errors"
	"testing"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func pinCandidateForTest(t *testing.T, handler *Handler, mediaID store.MediaID, slot, candidateID string) (ArtworkCandidateInfo, error) {
	t.Helper()
	return handler.pinArtworkCandidate(t.Context(), artworkManagerScope(t, handler), request{
		Variables: map[string]any{"mediaID": string(mediaID), "slot": slot, "candidateID": candidateID},
	})
}

func artworkManagerScope(t *testing.T, handler *Handler) auth.Scope {
	t.Helper()
	scope, err := handler.auth.Scope(t.Context(), "session-manager")
	if err != nil {
		t.Fatal(err)
	}
	return scope
}

type artworkImportFunc func(context.Context, store.MediaID, string, []byte) error

func (f artworkImportFunc) ImportArtwork(ctx context.Context, id store.MediaID, slot string, data []byte) error {
	return f(ctx, id, slot, data)
}

func TestArtworkPinRefusesFieldLockAfterDeviceRevocation(t *testing.T) {
	for _, operation := range []string{"candidate", "upload"} {
		t.Run(operation, func(t *testing.T) {
			handler, st := newIdentifyTestHandler(t)
			ctx := t.Context()
			scope := artworkManagerScope(t, handler)
			var imported store.MediaID
			handler.SetArtworkCandidateServices(&fakeArtworkCandidateFetcher{data: []byte("poster")}, artworkImportFunc(
				func(ctx context.Context, id store.MediaID, _ string, _ []byte) error {
					imported = id
					return st.RevokeDevice(ctx, scope.DeviceID)
				},
			))
			const slot = artwork.SlotPoster
			var err error
			if operation == "candidate" {
				const id store.MediaID = "media-alpha"
				const source = "https://img.example.test/poster.jpg"
				if err := st.UpsertArtworkCandidate(ctx, id, slot, source, "", ""); err != nil {
					t.Fatal(err)
				}
				_, err = handler.pinArtworkCandidate(ctx, scope, request{Variables: map[string]any{
					"mediaID": string(id), "slot": slot, "candidateID": store.ArtworkCandidateID(id, slot, source),
				}})
			} else {
				recordID := queueTestRecord(t, st, "/media/revoked-artwork.mkv")
				_, err = handler.CreateMediaFromUnmatchedArtwork(ctx, scope, recordID, "library-local", "Test Media", 0, []byte("poster"))
				record, readErr := st.UnmatchedRecordByID(ctx, recordID, scope.LibraryFilter())
				if readErr != nil || record.Resolved() || record.MediaID != imported {
					t.Fatalf("upload reservation = %+v, %v", record, readErr)
				}
			}
			if imported == "" || !errors.Is(err, store.ErrDeviceRevoked) {
				t.Fatalf("artwork import reached Media %q, mutation error = %v, want revoked device refusal", imported, err)
			}
			if slotLocked(t, st, imported, slot) {
				t.Fatal("revoked device committed the artwork lock")
			}
			candidates, err := st.ArtworkCandidates(ctx, imported, slot, scope.LibraryFilter())
			if err != nil || len(candidates) != 1 || candidates[0].Applied {
				t.Fatalf("candidates after refusal = %+v, %v", candidates, err)
			}
		})
	}
}

func slotLocked(t *testing.T, st *store.Store, mediaID store.MediaID, slot string) bool {
	t.Helper()
	locks, err := st.MediaFieldLocks(context.Background(), mediaID, store.LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, lock := range locks {
		if lock.Field == store.ArtworkLockField(slot) {
			return lock.Locked
		}
	}
	t.Fatalf("no lock field for slot %q in %#v", slot, locks)
	return false
}

// Every known slot is pinnable and lockable: a pin never changes the image
// and then fails on an unknown lock field (CORE-2905).
func TestPinArtworkCandidateLocksEveryKnownSlot(t *testing.T) {
	st := storetest.Open(t)
	ctx := context.Background()
	handler := newTestHandlerWithStore(st)
	handler.SetArtworkCandidateServices(&fakeArtworkCandidateFetcher{}, &fakeManualArtworkImporter{})
	for _, slot := range artwork.KnownSlots {
		sourceURL := "https://img.example.test/" + slot + ".jpg"
		if err := st.UpsertArtworkCandidate(ctx, "media-alpha", slot, sourceURL, "demo", "lookup"); err != nil {
			t.Fatal(err)
		}
		info, err := pinCandidateForTest(t, handler, "media-alpha", slot, store.ArtworkCandidateID("media-alpha", slot, sourceURL))
		if err != nil || !info.Applied {
			t.Fatalf("pin %s = %#v, %v", slot, info, err)
		}
		if !slotLocked(t, st, "media-alpha", slot) {
			t.Fatalf("slot %s not locked after pin", slot)
		}
	}
}

// A failed import leaves the catalog untouched: no lock, no applied flag.
// Re-pinning an uploaded candidate reads its cached bytes; the synthetic
// upload URL is never fetched, and a missing cache is a clear error.
type revertRecordingImporter struct {
	*fakeManualArtworkImporter
	reverted []string
}

func (r *revertRecordingImporter) RevertManualArtwork(_ context.Context, _ store.MediaID, slot string) error {
	r.reverted = append(r.reverted, slot)
	return nil
}

// Revert is not a plain unlock: it clears the slot's applied pick and gives
// the slot back, while an unlock keeps the picked image (CORE-2905).
func TestSetMediaFieldLockRevertGivesArtworkSlotBack(t *testing.T) {
	st := storetest.Open(t)
	ctx := context.Background()
	importer := &revertRecordingImporter{fakeManualArtworkImporter: &fakeManualArtworkImporter{}}
	handler := newTestHandlerWithStore(st)
	handler.SetArtworkCandidateServices(&fakeArtworkCandidateFetcher{}, importer)
	sourceURL := "https://img.example.test/poster.jpg"
	if err := st.UpsertArtworkCandidate(ctx, "media-alpha", artwork.SlotPoster, sourceURL, "demo", "lookup"); err != nil {
		t.Fatal(err)
	}
	candidateID := store.ArtworkCandidateID("media-alpha", artwork.SlotPoster, sourceURL)
	applied := func() bool {
		t.Helper()
		candidate, err := st.ArtworkCandidate(ctx, candidateID, store.LibraryFilter{Revealed: true, AllLibraries: true})
		if err != nil {
			t.Fatal(err)
		}
		return candidate.Applied
	}
	setLock := func(locked, revert bool) {
		t.Helper()
		vars := map[string]any{"mediaID": "media-alpha", "field": store.ArtworkLockField(artwork.SlotPoster), "locked": locked}
		if revert {
			vars["revert"] = true
		}
		if _, err := handler.setMediaFieldLock(ctx, managerScope(), request{Variables: vars}); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := pinCandidateForTest(t, handler, "media-alpha", artwork.SlotPoster, candidateID); err != nil {
		t.Fatal(err)
	}
	setLock(false, false)
	if !applied() || len(importer.reverted) != 0 {
		t.Fatalf("plain unlock: applied=%v reverted=%v; want pick kept", applied(), importer.reverted)
	}

	if _, err := pinCandidateForTest(t, handler, "media-alpha", artwork.SlotPoster, candidateID); err != nil {
		t.Fatal(err)
	}
	setLock(false, true)
	if applied() || slotLocked(t, st, "media-alpha", artwork.SlotPoster) {
		t.Fatalf("revert left the pick applied=%v or the slot locked", applied())
	}
	if len(importer.reverted) != 1 || importer.reverted[0] != artwork.SlotPoster {
		t.Fatalf("reverted = %v, want [poster]", importer.reverted)
	}

	// Revert on a non-artwork field is a plain unlock.
	vars := map[string]any{"mediaID": "media-alpha", "field": "title", "locked": false, "revert": true}
	if _, err := handler.setMediaFieldLock(ctx, managerScope(), request{Variables: vars}); err != nil {
		t.Fatal(err)
	}
	if len(importer.reverted) != 1 {
		t.Fatalf("reverted = %v, want no artwork revert for title", importer.reverted)
	}
}
