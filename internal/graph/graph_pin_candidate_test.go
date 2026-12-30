package graph

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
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

// artworkScopeChanges are the live-scope and Library changes CORE-3748
// requires a pin to recheck after its unlocked normalization.
var artworkScopeChanges = map[string]struct {
	setup  func(context.Context, *store.Store) error
	change func(context.Context, *store.Store, auth.Scope) error
	want   error
	// hidesRecord: an encrypted Library's plaintext Unmatched Record is
	// unreadable by design, so the reservation cannot be read back.
	hidesRecord bool
}{
	"revoked": {
		change: func(ctx context.Context, st *store.Store, scope auth.Scope) error {
			return st.RevokeDevice(ctx, scope.DeviceID)
		},
		want: store.ErrDeviceRevoked,
	},
	"manager demoted": {
		change: func(ctx context.Context, st *store.Store, scope auth.Scope) error {
			_, err := st.SetDeviceRole(ctx, scope.DeviceID, store.DeviceRoleViewer)
			return err
		},
	},
	"reveal lost": {
		setup: revealRestrictedLibrary,
		change: func(ctx context.Context, st *store.Store, _ auth.Scope) error {
			return st.SetSessionRevealed(ctx, "session-manager", false)
		},
	},
	"profile no longer adult": {
		setup: revealRestrictedLibrary,
		change: func(ctx context.Context, st *store.Store, scope auth.Scope) error {
			kind := store.ProfileManaged
			_, err := st.UpdateProfileSettings(ctx, scope.ProfileID, store.ProfileSettings{Kind: &kind})
			return err
		},
	},
	"library encrypted": {
		change: func(ctx context.Context, st *store.Store, _ auth.Scope) error {
			return st.SetLibraryBacking(ctx, "library-local", false, true)
		},
		hidesRecord: true,
	},
}

func revealRestrictedLibrary(ctx context.Context, st *store.Store) error {
	if err := st.UpdateLibraryRestricted(ctx, "library-local", true); err != nil {
		return err
	}
	return st.SetSessionRevealed(ctx, "session-manager", true)
}

// runBounded runs a change from inside normalization. A change that waits on
// a lock the pin holds fails the test instead of hanging it.
func runBounded(ctx context.Context, change func(context.Context) error) error {
	done := make(chan error, 1)
	go func() { done <- change(context.WithoutCancel(ctx)) }()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		return errors.New("change blocked: normalization ran under a lock")
	}
}

// A pin, unmatched upload or multipart upload whose scope or Library changes
// while it normalizes is refused and leaves files and catalog unchanged
// (CORE-2794, CORE-3748).
func TestRefusedArtworkPinPreservesImageAndMarkers(t *testing.T) {
	// Not parallel: it has a wall-clock limit that a loaded machine can miss.
	for _, operation := range []string{"candidate", "upload", "multipart"} {
		for changeName, change := range artworkScopeChanges {
			t.Run(operation+"/"+changeName, func(t *testing.T) {
				testRefusedArtworkPinPreservesImageAndMarkers(t, operation, change.setup, change.change, change.want, change.hidesRecord)
			})
		}
	}
}

func testRefusedArtworkPinPreservesImageAndMarkers(t *testing.T, operation string, setup func(context.Context, *store.Store) error, change func(context.Context, *store.Store, auth.Scope) error, want error, hidesRecord bool) {
	{
		{
			handler, st := newIdentifyTestHandler(t)
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			if setup != nil {
				if err := setup(ctx, st); err != nil {
					t.Fatal(err)
				}
			}
			scope := artworkManagerScope(t, handler)
			// The change can narrow the caller's own scope; read back wide.
			auditFilter := store.LibraryFilter{AllLibraries: true, Revealed: true}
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
				return runBounded(ctx, func(ctx context.Context) error { return change(ctx, st, scope) })
			}}, dir)
			handler.SetArtworkCandidateServices(&fakeArtworkCandidateFetcher{data: next}, importer)
			switch operation {
			case "candidate":
				_, err = handler.pinArtworkCandidate(ctx, scope, request{Variables: map[string]any{
					"mediaID": string(mediaID), "slot": slot, "candidateID": store.ArtworkCandidateID(mediaID, slot, nextSource),
				}})
			case "multipart":
				// The route in internal/server prepares at request time
				// and applies afterwards.
				var apply store.ArtworkCandidateApply
				apply, err = handler.PrepareUploadedArtwork(ctx, scope, mediaID, slot, next)
				if err == nil {
					err = st.ApplyArtworkCandidate(ctx, apply)
				}
			default:
				_, err = handler.CreateMediaFromUnmatchedArtwork(ctx, scope, recordID, "library-local", title, 0, next)
				record, readErr := st.UnmatchedRecordByID(ctx, recordID, auditFilter)
				if hidesRecord && errors.Is(readErr, store.ErrUnmatchedRecordNotFound) {
					break
				}
				if readErr != nil || record.Resolved() || record.MediaID != mediaID {
					t.Fatalf("upload reservation after refusal = %+v, %v", record, readErr)
				}
			}
			if !scaled || err == nil || (want != nil && !errors.Is(err, want)) || strings.Contains(err.Error(), "change blocked") {
				t.Fatalf("scaled=%t, mutation error = %v, want refusal %v", scaled, err, want)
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
			candidates, err := st.ArtworkCandidates(ctx, mediaID, slot, auditFilter)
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
		}
	}
}

func slotLocked(t *testing.T, st *store.Store, mediaID store.MediaID, slot string) bool {
	t.Helper()
	locks, err := st.MediaFieldLocks(context.Background(), mediaID, store.LibraryFilter{AllLibraries: true, Revealed: true})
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
	t.Parallel()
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
	// Not parallel: it has a wall-clock limit that a loaded machine can miss.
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
	t.Parallel()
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
	t.Parallel()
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

// A local sidecar locks its slot against scrapes, but an operator's manual
// pick, a pinned candidate or an upload, overrides it and replaces the art,
// while an automatic scrape is still refused (CORE-1489).
func TestManualArtworkPickOverridesSidecarLock(t *testing.T) {
	t.Parallel()
	picked := func(t *testing.T) []byte {
		t.Helper()
		img := image.NewRGBA(image.Rect(0, 0, 20, 30))
		img.Set(5, 6, color.RGBA{G: 180, A: 255})
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	for _, tc := range []struct {
		name string
		pick func(t *testing.T, handler *Handler, st *store.Store, data []byte)
	}{
		{"pin", func(t *testing.T, handler *Handler, st *store.Store, _ []byte) {
			const sourceURL = "https://img.example.test/manual.png"
			if err := st.UpsertArtworkCandidate(t.Context(), "media-alpha", artwork.SlotPoster, sourceURL, "demo", "lookup"); err != nil {
				t.Fatal(err)
			}
			info, err := pinCandidateForTest(t, handler, "media-alpha", artwork.SlotPoster, store.ArtworkCandidateID("media-alpha", artwork.SlotPoster, sourceURL))
			if err != nil || !info.Applied {
				t.Fatalf("pin = %#v, %v; want applied", info, err)
			}
		}},
		{"upload", func(t *testing.T, handler *Handler, st *store.Store, data []byte) {
			apply, err := handler.PrepareUploadedArtwork(t.Context(), artworkManagerScope(t, handler), "media-alpha", artwork.SlotPoster, data)
			if err != nil {
				t.Fatal(err)
			}
			if err := st.ApplyArtworkCandidate(t.Context(), apply); err != nil {
				t.Fatalf("upload onto a sidecar-locked slot = %v, want applied", err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler, st := newIdentifyTestHandler(t)
			ctx := t.Context()
			data := picked(t)
			svc := artwork.NewService(st, nil, t.TempDir())
			handler.SetArtworkCandidateServices(&fakeArtworkCandidateFetcher{data: data}, svc)
			root := t.TempDir()
			sidecar := filepath.Join(root, "poster.png")
			if err := os.WriteFile(sidecar, testPNG(t), 0o600); err != nil {
				t.Fatal(err)
			}
			if changed, err := svc.ImportLocalArtwork(ctx, "media-alpha", artwork.SlotPoster, root, sidecar); err != nil || !changed {
				t.Fatalf("ImportLocalArtwork = %v, %v; want true, nil", changed, err)
			}
			path := svc.ArtworkPath("media-alpha", artwork.SlotPoster)
			local, err := os.ReadFile(path) // #nosec G304 -- artwork path beneath t.TempDir.
			if err != nil {
				t.Fatal(err)
			}
			if err := svc.ImportArtwork(ctx, "media-alpha", artwork.SlotPoster, data); !errors.Is(err, artwork.ErrSlotLocked) {
				t.Fatalf("scrape onto sidecar-locked slot = %v, want ErrSlotLocked", err)
			}

			tc.pick(t, handler, st, data)

			got, err := os.ReadFile(path) // #nosec G304 -- artwork path beneath t.TempDir.
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Equal(got, local) {
				t.Fatal("manual pick left the sidecar art in place")
			}
			if !slotLocked(t, st, "media-alpha", artwork.SlotPoster) {
				t.Error("manual pick did not lock the slot")
			}
			// An automatic scrape still cannot replace the operator's pick.
			_ = svc.ImportArtwork(ctx, "media-alpha", artwork.SlotPoster, testPNG(t))
			if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, got) { // #nosec G304 -- artwork path beneath t.TempDir.
				t.Fatalf("scrape replaced the manual pick: err=%v", err)
			}
		})
	}
}
