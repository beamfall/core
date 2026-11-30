package graph

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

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

type revokingArtworkScaler struct {
	beforeWrite func(context.Context) error
}

func (revokingArtworkScaler) FrameArtwork(context.Context, string, float64, int) ([]byte, error) {
	return nil, errors.New("unexpected frame grab")
}

func (s revokingArtworkScaler) NormalizeArtwork(ctx context.Context, data []byte, _ int, _ bool) ([]byte, error) {
	if err := s.beforeWrite(ctx); err != nil {
		return nil, err
	}
	return data, nil
}

func (revokingArtworkScaler) ScaleArtwork(_ context.Context, src string, _ int, _ bool) ([]byte, error) {
	return os.ReadFile(src) // #nosec G304 -- the real importer creates this test fixture path.
}

func TestRefusedArtworkPinPreservesImageAndMarkers(t *testing.T) {
	for _, operation := range []string{"candidate", "upload"} {
		t.Run(operation, func(t *testing.T) {
			handler, st := newIdentifyTestHandler(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			scope := artworkManagerScope(t, handler)
			const slot = artwork.SlotPoster
			const previousSource = "https://img.example.test/previous.jpg"
			const nextSource = "https://img.example.test/next.jpg"
			const title = "Test Artwork"
			previous := testPNG(t)
			next := append(bytes.Clone(previous), []byte("new artwork")...)
			mediaID := store.MediaID("media-alpha")
			var recordID string
			if operation == "upload" {
				recordID = queueTestRecord(t, st, "/media/revoked-artwork-upload.mkv")
				digest := sha256.Sum256(next)
				pending := errors.New("leave reservation pending")
				_, err := st.CreateManualMediaFromUnmatched(ctx, recordID, "library-local", title, 0, hex.EncodeToString(digest[:]), time.Now(),
					func(id store.MediaID) error {
						mediaID = id
						return pending
					},
				)
				if !errors.Is(err, pending) || mediaID == "media-alpha" {
					t.Fatalf("reserve upload Media = %q, %v", mediaID, err)
				}
			} else if err := st.UpsertArtworkCandidate(ctx, mediaID, slot, nextSource, "", ""); err != nil {
				t.Fatal(err)
			}
			if err := st.UpsertArtworkCandidate(ctx, mediaID, slot, previousSource, "", ""); err != nil {
				t.Fatal(err)
			}
			previousID := store.ArtworkCandidateID(mediaID, slot, previousSource)
			if err := st.MarkArtworkCandidateApplied(ctx, previousID); err != nil {
				t.Fatal(err)
			}
			if _, err := st.SetMediaFieldLock(ctx, mediaID, store.ArtworkLockField(slot), true, scope.LibraryFilter()); err != nil {
				t.Fatal(err)
			}

			dir := t.TempDir()
			seed := artwork.NewService(st, nil, dir)
			if err := seed.ImportManualArtwork(ctx, mediaID, slot, previous); err != nil {
				t.Fatal(err)
			}
			path := seed.ArtworkPath(mediaID, slot)
			// Distinct marker contents detect deletion and recreation as well as loss.
			markers := map[string][]byte{
				".lock": []byte("sidecar lock"), ".manual": []byte("manual"), ".imported": []byte("imported"),
			}
			for suffix, data := range markers {
				if err := os.WriteFile(path+suffix, data, 0o600); err != nil {
					t.Fatal(err)
				}
			}

			color, err := os.ReadFile(path + ".color") // #nosec G304 -- artwork fixture beneath t.TempDir.
			if err != nil {
				t.Fatal(err)
			}
			markers[".color"] = color

			var scaled bool
			importer := artwork.NewService(st, revokingArtworkScaler{beforeWrite: func(ctx context.Context) error {
				scaled = true
				return st.RevokeDevice(ctx, scope.DeviceID)
			}}, dir)
			handler.SetArtworkCandidateServices(&fakeArtworkCandidateFetcher{data: next}, importer)
			if operation == "candidate" {
				_, err = handler.pinArtworkCandidate(ctx, scope, request{Variables: map[string]any{
					"mediaID": string(mediaID), "slot": slot, "candidateID": store.ArtworkCandidateID(mediaID, slot, nextSource),
				}})
			} else {
				_, err = handler.CreateMediaFromUnmatchedArtwork(ctx, scope, recordID, "library-local", title, 0, next)
				record, readErr := st.UnmatchedRecordByID(ctx, recordID, scope.LibraryFilter())
				if readErr != nil || record.Resolved() || record.MediaID != mediaID {
					t.Fatalf("upload reservation after refusal = %+v, %v", record, readErr)
				}
			}
			if !scaled || !errors.Is(err, store.ErrDeviceRevoked) {
				t.Fatalf("scaled=%t, mutation error = %v, want revoked device refusal", scaled, err)
			}

			// Read the persisted slot with a fresh service, without any cached version.
			reopened := artwork.NewService(st, nil, dir)
			path = reopened.ArtworkPath(mediaID, slot)
			markers[""] = previous
			for suffix, want := range markers {
				got, err := os.ReadFile(path + suffix) // #nosec G304 -- artwork fixture beneath t.TempDir.
				if err != nil || !bytes.Equal(got, want) {
					t.Errorf("persisted artwork %q changed: %v (got %d bytes, want %d)", suffix, err, len(got), len(want))
				}
			}
			entries, err := os.ReadDir(filepath.Dir(path))
			files := entries[:0:0]
			for _, entry := range entries {
				// The durable selection journal's directory may remain, but a
				// refused pin must leave no selection record inside it.
				if entry.IsDir() && entry.Name() == ".artwork-selections" {
					journal, readErr := os.ReadDir(filepath.Join(filepath.Dir(path), entry.Name()))
					if readErr != nil || len(journal) != 0 {
						t.Errorf("selection journal after refusal = %v, %v", journal, readErr)
					}
					continue
				}
				files = append(files, entry)
			}
			if err != nil || len(files) != len(markers) {
				t.Errorf("slot directory after refusal = %v, %v", entries, err)
			}
			candidates, err := st.ArtworkCandidates(ctx, mediaID, slot, scope.LibraryFilter())
			if err != nil {
				t.Fatal(err)
			}
			wantCandidates := 2
			if operation == "upload" {
				wantCandidates = 1
			}
			if len(candidates) != wantCandidates {
				t.Errorf("candidates after refusal = %v, want %d candidates", candidates, wantCandidates)
			}
			for _, candidate := range candidates {
				if candidate.Applied != (candidate.ID == previousID) ||
					candidate.SourceURL == artwork.UploadedSourceURL(next) {
					t.Errorf("unexpected candidate after refusal: %+v", candidate)
				}
			}
			if !slotLocked(t, st, mediaID, slot) {
				t.Error("previous candidate lost its lock")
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

type movingArtworkFetcher struct {
	move func()
}

func (f movingArtworkFetcher) FetchResource(context.Context, string) ([]byte, error) {
	f.move()
	return []byte("old Library artwork"), nil
}

func TestPinArtworkCandidateRejectsLibraryMoveBeforeImport(t *testing.T) {
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	const mediaID, slot, source = "media-alpha", artwork.SlotPoster, "https://img.example.test/race.jpg"
	if err := st.UpsertArtworkCandidate(t.Context(), mediaID, slot, source, "", ""); err != nil {
		t.Fatal(err)
	}
	id := store.ArtworkCandidateID(mediaID, slot, source)
	importer := &fakeManualArtworkImporter{}
	handler := newTestHandlerWithStore(st)
	handler.SetArtworkCandidateServices(movingArtworkFetcher{move: func() {
		storetest.MoveMediaToLibrary(t, dataDir, mediaID, "library-archive")
	}}, importer)

	_, err := pinCandidateForTest(t, handler, mediaID, slot, id)
	if err != clientError("unknown artwork candidate") {
		t.Errorf("pin error = %v, want unknown artwork candidate", err)
	}
	if len(importer.imports) != 0 {
		t.Errorf("imports = %#v, want none after Library move", importer.imports)
	}
	candidate, err := st.ArtworkCandidate(t.Context(), id, store.LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil || candidate.Applied {
		t.Fatalf("candidate applied = %v, error = %v", candidate.Applied, err)
	}
}

// A multipart upload is authorized at request time but committed later. The
// prepared apply carries the caller's write scope, so a device revoked in
// between is refused at commit and nothing is published (CORE-2794).
func TestUploadedArtworkRefusesRevokedWriteScopeAtCommit(t *testing.T) {
	handler, st := newIdentifyTestHandler(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	scope := artworkManagerScope(t, handler)
	const mediaID, slot = store.MediaID("media-alpha"), artwork.SlotPoster
	data := testPNG(t)
	dir := t.TempDir()
	handler.SetArtworkCandidateServices(&fakeArtworkCandidateFetcher{}, artwork.NewService(st, nil, dir))

	apply, err := handler.PrepareUploadedArtwork(ctx, scope, mediaID, slot, data)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RevokeDevice(ctx, scope.DeviceID); err != nil {
		t.Fatal(err)
	}
	if err := st.ApplyArtworkCandidate(ctx, apply); !errors.Is(err, store.ErrDeviceRevoked) {
		t.Fatalf("apply after revocation = %v, want revoked device refusal", err)
	}
	id := store.ArtworkCandidateID(mediaID, slot, artwork.UploadedSourceURL(data))
	if candidate, err := st.ArtworkCandidate(ctx, id, store.LibraryFilter{Revealed: true, AllLibraries: true}); err == nil {
		t.Errorf("refused upload left candidate %+v", candidate)
	}
	if slotLocked(t, st, mediaID, slot) {
		t.Error("refused upload locked the slot")
	}
	if _, err := os.Stat(artwork.NewService(st, nil, dir).ArtworkPath(mediaID, slot)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("refused upload published artwork: %v", err)
	}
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

func (r *revertRecordingImporter) WithArtworkRevert(ctx context.Context, _ store.MediaID, _ store.LibraryID, slot string, clear func(context.Context, func() (string, error)) error) error {
	if err := clear(ctx, func() (string, error) { return "revert-test", nil }); err != nil {
		return err
	}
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
		if _, err := handler.setMediaFieldLock(ctx, artworkManagerScope(t, handler), request{Variables: vars}); err != nil {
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
	if _, err := handler.setMediaFieldLock(ctx, artworkManagerScope(t, handler), request{Variables: vars}); err != nil {
		t.Fatal(err)
	}
	if len(importer.reverted) != 1 {
		t.Fatalf("reverted = %v, want no artwork revert for title", importer.reverted)
	}
}
