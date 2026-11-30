package artwork

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

var (
	testJPEG = []byte{0xFF, 0xD8, 0xFF, 0xE0, 'l', 'o', 'c', 'a', 'l'}
	testPNG  = []byte("\x89PNG\r\n\x1a\nlocal-png")
	testWEBP = []byte("RIFF\x00\x00\x00\x00WEBPVP8 local")
)

func writeSidecar(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func readSlot(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path) // #nosec G304 -- path is a slot file under this test's t.TempDir().
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestImportLocalArtworkLocksSlotAgainstScrapes(t *testing.T) {
	ctx := context.Background()
	svc := NewService(storetest.Open(t), &fakeGrabber{}, t.TempDir())
	sidecar := writeSidecar(t, t.TempDir(), "poster.jpg", testJPEG)

	changed, err := svc.ImportLocalArtwork(ctx, "media-alpha", SlotPoster, filepath.Dir(sidecar), sidecar)
	if err != nil || !changed {
		t.Fatalf("ImportLocalArtwork = %v, %v; want true, nil", changed, err)
	}
	if got := readSlot(t, svc.PosterPath("media-alpha")); got != string(testJPEG) {
		t.Fatalf("poster = %q, want sidecar bytes", got)
	}
	if !svc.IsArtworkLocked("media-alpha", SlotPoster) {
		t.Fatal("local import did not lock the slot")
	}
	info, err := os.Stat(lockMarkerPath(svc.PosterPath("media-alpha")))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("lock marker mode = %v, want 0600", info.Mode().Perm())
	}

	err = svc.ImportArtwork(ctx, "media-alpha", SlotPoster, []byte("scraped"))
	var locked *SlotLockedError
	if !errors.As(err, &locked) || !errors.Is(err, ErrSlotLocked) || locked.Source != SourceLocal || locked.Slot != SlotPoster {
		t.Fatalf("scrape import error = %v, want SlotLockedError from local", err)
	}
	if got := readSlot(t, svc.PosterPath("media-alpha")); got != string(testJPEG) {
		t.Fatalf("scrape replaced locked poster with %q", got)
	}
	// Other slots stay open to scrapes.
	if err := svc.ImportArtwork(ctx, "media-alpha", SlotBackdrop, []byte("scraped")); err != nil {
		t.Fatalf("unlocked slot import error = %v", err)
	}
}

func TestImportLocalArtworkIsNoOpUntilSidecarChanges(t *testing.T) {
	ctx := context.Background()
	svc := NewService(storetest.Open(t), &fakeGrabber{}, t.TempDir())
	sidecar := writeSidecar(t, t.TempDir(), "poster.jpg", testJPEG)
	if _, err := svc.ImportLocalArtwork(ctx, "media-alpha", SlotPoster, filepath.Dir(sidecar), sidecar); err != nil {
		t.Fatal(err)
	}
	changed, err := svc.ImportLocalArtwork(ctx, "media-alpha", SlotPoster, filepath.Dir(sidecar), sidecar)
	if err != nil || changed {
		t.Fatalf("unchanged sidecar re-import = %v, %v; want false, nil", changed, err)
	}

	writeSidecar(t, filepath.Dir(sidecar), "poster.jpg", testPNG)
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(sidecar, later, later); err != nil {
		t.Fatal(err)
	}
	changed, err = svc.ImportLocalArtwork(ctx, "media-alpha", SlotPoster, filepath.Dir(sidecar), sidecar)
	if err != nil || !changed {
		t.Fatalf("edited sidecar re-import = %v, %v; want true, nil", changed, err)
	}
	if got := readSlot(t, svc.PosterPath("media-alpha")); got != string(testPNG) {
		t.Fatalf("poster = %q, want edited sidecar bytes", got)
	}
}

func TestManualArtworkBypassesLocalLock(t *testing.T) {
	ctx := context.Background()
	svc := NewService(storetest.Open(t), &fakeGrabber{}, t.TempDir())
	sidecar := writeSidecar(t, t.TempDir(), "poster.jpg", testJPEG)
	if _, err := svc.ImportLocalArtwork(ctx, "media-alpha", SlotPoster, filepath.Dir(sidecar), sidecar); err != nil {
		t.Fatal(err)
	}
	if err := svc.ImportManualArtwork(ctx, "media-alpha", SlotPoster, []byte("picked")); err != nil {
		t.Fatalf("ImportManualArtwork = %v", err)
	}
	if got := readSlot(t, svc.PosterPath("media-alpha")); got != "picked" {
		t.Fatalf("poster = %q, want manual pick", got)
	}
	// An unchanged sidecar does not take the slot back from a manual pick.
	if changed, err := svc.ImportLocalArtwork(ctx, "media-alpha", SlotPoster, filepath.Dir(sidecar), sidecar); err != nil || changed {
		t.Fatalf("unchanged sidecar after manual pick = %v, %v; want false, nil", changed, err)
	}
	if got := readSlot(t, svc.PosterPath("media-alpha")); got != "picked" {
		t.Fatalf("poster = %q, want manual pick kept", got)
	}
}

func TestReleaseLocalArtworkKeepsArt(t *testing.T) {
	ctx := t.Context()
	svc := NewService(storetest.Open(t), &fakeGrabber{}, t.TempDir())
	sidecar := writeSidecar(t, t.TempDir(), "fanart.webp", testWEBP)
	if _, err := svc.ImportLocalArtwork(ctx, "media-alpha", SlotBackdrop, filepath.Dir(sidecar), sidecar); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	// A stale release, from a caller that looked before the import, keeps the
	// lock.
	if err := svc.ReleaseLocalArtwork(ctx, "media-alpha", SlotBackdrop, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if !svc.IsArtworkLocked("media-alpha", SlotBackdrop) {
		t.Fatal("stale release unlocked a slot a newer import locked")
	}
	if err := os.Remove(sidecar); err != nil {
		t.Fatal(err)
	}
	// A scan that sees the sidecar has disappeared removes its lock.
	if err := svc.ReleaseLocalArtwork(ctx, "media-alpha", SlotBackdrop, time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if svc.IsArtworkLocked("media-alpha", SlotBackdrop) {
		t.Fatal("release left the lock in place")
	}
	if got := readSlot(t, svc.ArtworkPath("media-alpha", SlotBackdrop)); got != string(testWEBP) {
		t.Fatalf("backdrop = %q, want art kept after release", got)
	}
	if err := svc.ImportArtwork(ctx, "media-alpha", SlotBackdrop, []byte("scraped")); err != nil {
		t.Fatalf("scrape after release = %v", err)
	}
	// Releasing a slot that was never locked is a no-op.
	if err := svc.ReleaseLocalArtwork(ctx, "media-alpha", SlotThumb, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func TestReleaseRemovedPosterInsideMediaArtworkMutation(t *testing.T) {
	ctx := t.Context()
	svc := NewService(storetest.Open(t), &fakeGrabber{}, t.TempDir())
	const id = store.MediaID("media-alpha")
	sidecar := writeSidecar(t, t.TempDir(), "poster.jpg", testJPEG)
	if changed, err := svc.ImportLocalArtwork(ctx, id, SlotPoster, filepath.Dir(sidecar), sidecar); err != nil || !changed {
		t.Fatalf("import sidecar = %v, %v", changed, err)
	}
	if err := os.Remove(sidecar); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := svc.WithMediaArtworkMutation(ctx, id, func(ctx context.Context) error {
		return svc.ReleaseLocalArtwork(ctx, id, SlotPoster, time.Now().Add(time.Second))
	}); err != nil {
		t.Fatalf("release removed sidecar under directory lock: %v", err)
	}
	if svc.IsArtworkLocked(id, SlotPoster) || readSlot(t, svc.PosterPath(id)) != string(testJPEG) {
		t.Fatal("release should remove the lock and leave the poster")
	}
}

func TestImportLocalArtworkRejectsUnsafeSidecars(t *testing.T) {
	ctx := context.Background()
	svc := NewService(storetest.Open(t), &fakeGrabber{}, t.TempDir())
	dir := t.TempDir()
	target := writeSidecar(t, t.TempDir(), "elsewhere.jpg", testJPEG)
	link := filepath.Join(dir, "poster.jpg")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	notImage := writeSidecar(t, dir, "cover.jpg", []byte("<html>not an image</html>"))
	empty := writeSidecar(t, dir, "thumb.jpg", nil)
	for name, path := range map[string]string{"symlink": link, "not an image": notImage, "empty": empty, "relative": "poster.jpg"} {
		if changed, err := svc.ImportLocalArtwork(ctx, "media-alpha", SlotPoster, dir, path); err == nil || changed {
			t.Fatalf("%s sidecar import = %v, %v; want refusal", name, changed, err)
		}
	}
	if svc.HasPoster("media-alpha") || svc.IsArtworkLocked("media-alpha", SlotPoster) {
		t.Fatal("refused sidecar wrote artwork or a lock")
	}
}

func TestImportLocalArtworkWritesNothingForProtectedLibrary(t *testing.T) {
	ctx := context.Background()
	for name, configure := range map[string]func(*Service, store.LibraryID){
		"sealed":    func(s *Service, id store.LibraryID) { s.SetSealed(func(l store.LibraryID) bool { return l == id }) },
		"encrypted": func(s *Service, id store.LibraryID) { s.SetEncrypted(func(l store.LibraryID) bool { return l == id }) },
	} {
		t.Run(name, func(t *testing.T) {
			st := storetest.Open(t)
			svc := NewService(st, &fakeGrabber{}, t.TempDir())
			libraryID, err := st.MediaLibraryID(ctx, "media-alpha")
			if err != nil {
				t.Fatal(err)
			}
			configure(svc, libraryID)
			sidecar := writeSidecar(t, t.TempDir(), "poster.jpg", testJPEG)
			changed, err := svc.ImportLocalArtwork(ctx, "media-alpha", SlotPoster, filepath.Dir(sidecar), sidecar)
			if err != nil || changed {
				t.Fatalf("ImportLocalArtwork = %v, %v; want false, nil", changed, err)
			}
			if _, err := os.Stat(filepath.Dir(svc.PosterPath("media-alpha"))); !os.IsNotExist(err) {
				t.Fatalf("artwork directory exists for a %s Library: %v", name, err)
			}
		})
	}
}

func TestGeneratePosterKeepsLocalPoster(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	setPrimaryFile(t, st, "media-alpha")
	grabber := &fakeGrabber{embedded: true}
	svc := NewService(st, grabber, t.TempDir())
	sidecar := writeSidecar(t, t.TempDir(), "poster.jpg", testJPEG)
	if _, err := svc.ImportLocalArtwork(ctx, "media-alpha", SlotPoster, filepath.Dir(sidecar), sidecar); err != nil {
		t.Fatal(err)
	}
	if err := svc.GeneratePoster(ctx, "media-alpha"); err != nil {
		t.Fatal(err)
	}
	if found, err := svc.ImportEmbeddedPoster(ctx, "media-alpha"); err != nil || found {
		t.Fatalf("ImportEmbeddedPoster = %v, %v; want false, nil", found, err)
	}
	if len(grabber.calls) != 0 || len(grabber.embeddedCalls) != 0 {
		t.Fatalf("grabs = %v, embedded = %v; want none for a local poster", grabber.calls, grabber.embeddedCalls)
	}
	if got := readSlot(t, svc.PosterPath("media-alpha")); got != string(testJPEG) || svc.IsGeneratedArtwork("media-alpha", SlotPoster) {
		t.Fatalf("poster = %q generated=%v, want local bytes", got, svc.IsGeneratedArtwork("media-alpha", SlotPoster))
	}
}

// A sidecar lock marker that outlived its poster (a later write replaced the
// bytes) no longer speaks for the slot, so an embedded refresh fails closed
// instead of overwriting the poster and dropping the marker.
func TestRefreshEmbeddedPosterKeepsPosterUnderStaleSidecarLock(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	setPrimaryFile(t, st, "media-alpha")
	grabber := &fakeGrabber{embedded: true}
	svc := NewService(st, grabber, t.TempDir())
	sidecar := writeSidecar(t, t.TempDir(), "poster.jpg", testJPEG)
	if _, err := svc.ImportLocalArtwork(ctx, "media-alpha", SlotPoster, filepath.Dir(sidecar), sidecar); err != nil {
		t.Fatal(err)
	}
	dst := svc.PosterPath("media-alpha")
	if err := os.WriteFile(dst, []byte("later pick"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := svc.RefreshEmbeddedPoster(ctx, "media-alpha", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := readSlot(t, dst); got != "later pick" || len(grabber.embeddedCalls) != 0 || !regularFileExists(lockMarkerPath(dst)) {
		t.Fatalf("poster = %q, embedded = %v; want the later pick kept under its marker", got, grabber.embeddedCalls)
	}
}

// stripSlotLockDigest rewrites dst's lock marker as a pre-digest marker.
func stripSlotLockDigest(t *testing.T, dst string) {
	t.Helper()
	lock, ok := readSlotLock(dst)
	if !ok || lock.Digest == "" {
		t.Fatalf("marker = %+v, %v; want a digest-bound marker", lock, ok)
	}
	lock.Digest = ""
	if err := writeSlotLock(dst, lock); err != nil {
		t.Fatal(err)
	}
}

// A pre-digest marker whose sidecar was removed no longer locks the poster:
// the embedded refresh replaces the obsolete sidecar poster.
func TestRefreshEmbeddedPosterReplacesRemovedLegacySidecar(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	setPrimaryFile(t, st, "media-alpha")
	grabber := &fakeGrabber{embedded: true}
	svc := NewService(st, grabber, t.TempDir())
	sidecar := writeSidecar(t, t.TempDir(), "poster.jpg", testJPEG)
	if _, err := svc.ImportLocalArtwork(ctx, "media-alpha", SlotPoster, filepath.Dir(sidecar), sidecar); err != nil {
		t.Fatal(err)
	}
	dst := svc.PosterPath("media-alpha")
	stripSlotLockDigest(t, dst)
	if err := os.Remove(sidecar); err != nil {
		t.Fatal(err)
	}
	if err := svc.RefreshEmbeddedPoster(ctx, "media-alpha", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := readSlot(t, dst); got == string(testJPEG) || len(grabber.embeddedCalls) != 1 || regularFileExists(lockMarkerPath(dst)) {
		t.Fatalf("poster = %q, embedded = %v; want the embedded poster and no marker", got, grabber.embeddedCalls)
	}
}

// RefreshEmbeddedPoster only reads the marker. A pre-digest marker whose
// sidecar still exists, or cannot be checked, keeps the poster and is never
// rewritten. A pending marker from an interrupted import is released only if
// it predates the discovery pass.
func TestRefreshEmbeddedPosterMarkerRules(t *testing.T) {
	before, after := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	for _, tc := range []struct {
		name     string
		marker   func(t *testing.T, dst, sidecar string)
		observed time.Time
		replace  bool
	}{
		{"legacy sidecar present", func(t *testing.T, dst, _ string) { stripSlotLockDigest(t, dst) }, after, false},
		{"legacy sidecar unreadable", func(t *testing.T, dst, sidecar string) {
			stripSlotLockDigest(t, dst)
			dir := filepath.Dir(sidecar)
			if err := os.Chmod(dir, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) // #nosec G302 -- restores a test directory.
		}, after, false},
		{"pending after discovery", pendingSlotLockMarker, before, false},
		{"pending before discovery", pendingSlotLockMarker, after, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			st := storetest.Open(t)
			setPrimaryFile(t, st, "media-alpha")
			grabber := &fakeGrabber{embedded: true}
			svc := NewService(st, grabber, t.TempDir())
			sidecar := writeSidecar(t, t.TempDir(), "poster.jpg", testJPEG)
			if _, err := svc.ImportLocalArtwork(ctx, "media-alpha", SlotPoster, filepath.Dir(sidecar), sidecar); err != nil {
				t.Fatal(err)
			}
			dst := svc.PosterPath("media-alpha")
			tc.marker(t, dst, sidecar)
			marker, err := os.ReadFile(lockMarkerPath(dst))
			if err != nil {
				t.Fatal(err)
			}
			if err := svc.RefreshEmbeddedPoster(ctx, "media-alpha", tc.observed); err != nil {
				t.Fatal(err)
			}
			got := readSlot(t, dst)
			if tc.replace {
				if got == string(testJPEG) || len(grabber.embeddedCalls) != 1 || regularFileExists(lockMarkerPath(dst)) {
					t.Fatalf("poster = %q, embedded = %v; want the embedded poster and no marker", got, grabber.embeddedCalls)
				}
				return
			}
			kept, err := os.ReadFile(lockMarkerPath(dst))
			if got != string(testJPEG) || len(grabber.embeddedCalls) != 0 || err != nil || string(kept) != string(marker) {
				t.Fatalf("poster = %q, embedded = %v, marker = %q, %v; want the poster and marker unchanged", got, grabber.embeddedCalls, kept, err)
			}
		})
	}
}

// pendingSlotLockMarker rewrites dst's marker as the one an interrupted
// import leaves before publishing.
func pendingSlotLockMarker(t *testing.T, dst, sidecar string) {
	t.Helper()
	if err := writeSlotLock(dst, slotLock{Source: SourceLocal, Path: sidecar}); err != nil {
		t.Fatal(err)
	}
}

// Only a missing path means a pre-digest marker's sidecar is gone.
func TestLegacySidecarGoneOnlyForMissingPath(t *testing.T) {
	dir := t.TempDir()
	file := writeSidecar(t, dir, "poster.jpg", testJPEG)
	locked := filepath.Join(dir, "locked")
	if err := os.Mkdir(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) }) // #nosec G302 -- restores a test directory.
	for path, want := range map[string]bool{
		file:                                false,
		filepath.Join(dir, "missing.jpg"):   true,
		filepath.Join(file, "child.jpg"):    true,
		filepath.Join(locked, "poster.jpg"): false,
	} {
		if got := legacySidecarGone(slotLock{Source: SourceLocal, Path: path, Size: 9}); got != want {
			t.Errorf("legacySidecarGone(%s) = %v, want %v", path, got, want)
		}
	}
	if legacySidecarGone(slotLock{Source: SourceLocal, Path: filepath.Join(dir, "missing.jpg")}) {
		t.Error("a pending marker was treated as a removed legacy sidecar")
	}
}

func TestEntityLocalArtworkLocksEntityPoster(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	if err := st.UpsertEntity(ctx, store.Entity{ID: "entity-group", LibraryID: "library-local", Kind: "gizmo", Title: "Group"}); err != nil {
		t.Fatal(err)
	}
	svc := NewService(st, &fakeGrabber{}, t.TempDir())
	sidecar := writeSidecar(t, t.TempDir(), "season01-poster.jpg", testJPEG)
	if changed, err := svc.ImportEntityLocalArtwork(ctx, "entity-group", SlotPoster, filepath.Dir(sidecar), sidecar); err != nil || !changed {
		t.Fatalf("ImportEntityLocalArtwork = %v, %v; want true, nil", changed, err)
	}
	if err := svc.ImportEntityPoster(ctx, "entity-group", []byte("scraped")); !errors.Is(err, ErrSlotLocked) {
		t.Fatalf("entity scrape error = %v, want ErrSlotLocked", err)
	}
	if got := readSlot(t, svc.EntityPosterPath("entity-group")); got != string(testJPEG) {
		t.Fatalf("entity poster = %q, want sidecar bytes", got)
	}
	if err := os.Remove(sidecar); err != nil {
		t.Fatal(err)
	}
	if err := svc.ReleaseEntityLocalArtwork(ctx, "entity-group", SlotPoster, time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := svc.ImportEntityPoster(ctx, "entity-group", []byte("scraped")); err != nil {
		t.Fatalf("entity scrape after release = %v", err)
	}
	sidecar = writeSidecar(t, filepath.Dir(sidecar), "season01-poster.jpg", testJPEG)

	svc.SetSealed(func(store.LibraryID) bool { return true })
	if changed, err := svc.ImportEntityLocalArtwork(ctx, "entity-group", SlotPoster, filepath.Dir(sidecar), sidecar); err != nil || changed {
		t.Fatalf("sealed entity import = %v, %v; want false, nil", changed, err)
	}
	if svc.IsEntityArtworkLocked("entity-group", SlotPoster) {
		t.Fatal("sealed entity import wrote a lock")
	}
	if err := svc.ImportEntityPoster(ctx, "entity-group", []byte("sealed scrape")); err != nil {
		t.Fatalf("sealed entity scrape = %v, want nil no-op", err)
	}
	if got := readSlot(t, svc.EntityPosterPath("entity-group")); got != "scraped" {
		t.Fatalf("sealed entity poster = %q, want the earlier scrape untouched", got)
	}
	svc.SetSealed(func(store.LibraryID) bool { return false })
	if changed, err := svc.ImportEntityLocalArtwork(ctx, "entity-missing", SlotPoster, filepath.Dir(sidecar), sidecar); err != nil || changed {
		t.Fatalf("unresolvable entity import = %v, %v; want fail-closed false, nil", changed, err)
	}
}

func TestImportLocalArtworkStaysInsideLibraryRoot(t *testing.T) {
	ctx := context.Background()
	svc := NewService(storetest.Open(t), &fakeGrabber{}, t.TempDir())
	root := t.TempDir()
	outside := t.TempDir()
	escaped := writeSidecar(t, outside, "fanart.jpg", testJPEG)
	if err := os.Symlink(outside, filepath.Join(root, "extrafanart")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	for name, path := range map[string]string{
		"directory symlink": filepath.Join(root, "extrafanart", "fanart.jpg"),
		"outside the root":  escaped,
		"dot-dot":           filepath.Join(root, "..", filepath.Base(outside), "fanart.jpg"),
	} {
		if changed, err := svc.ImportLocalArtwork(ctx, "media-alpha", SlotBackdrop, root, path); err == nil || changed {
			t.Fatalf("%s import = %v, %v; want refusal", name, changed, err)
		}
	}
	if svc.IsArtworkLocked("media-alpha", SlotBackdrop) {
		t.Fatal("refused sidecar wrote a lock")
	}
}

// An operator-locked slot is not overwritten by an edited sidecar; the
// sidecar comes back only after the operator reverts the slot.
func TestEditedSidecarSkipsOperatorLockedSlot(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	library, err := st.CreateLibrary(ctx, "Library", true, "demo", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: library.ID, Path: "/srv/demo/item.mkv", Title: "Item",
		Container: "mkv", Codec: "h264", ContentFingerprint: "fp-sidecar-lock",
	})
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(st, &fakeGrabber{}, t.TempDir())
	sidecar := writeSidecar(t, t.TempDir(), "poster.jpg", testJPEG)
	if _, err := svc.ImportLocalArtwork(ctx, media.ID, SlotPoster, filepath.Dir(sidecar), sidecar); err != nil {
		t.Fatal(err)
	}
	if err := svc.ImportManualArtwork(ctx, media.ID, SlotPoster, []byte("picked")); err != nil {
		t.Fatal(err)
	}
	all := store.LibraryFilter{Revealed: true, AllLibraries: true}
	if _, err := st.SetMediaFieldLock(ctx, media.ID, store.ArtworkLockField(SlotPoster), true, all); err != nil {
		t.Fatal(err)
	}

	writeSidecar(t, filepath.Dir(sidecar), "poster.jpg", testPNG)
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(sidecar, later, later); err != nil {
		t.Fatal(err)
	}
	if changed, err := svc.ImportLocalArtwork(ctx, media.ID, SlotPoster, filepath.Dir(sidecar), sidecar); err != nil || changed {
		t.Fatalf("edited sidecar on locked slot = %v, %v; want false, nil", changed, err)
	}
	if got := readSlot(t, svc.PosterPath(media.ID)); got != "picked" {
		t.Fatalf("poster = %q, want the operator's pick kept", got)
	}

	if _, err := st.SetMediaFieldLock(ctx, media.ID, store.ArtworkLockField(SlotPoster), false, all); err != nil {
		t.Fatal(err)
	}
	if changed, err := svc.ImportLocalArtwork(ctx, media.ID, SlotPoster, filepath.Dir(sidecar), sidecar); err != nil || !changed {
		t.Fatalf("edited sidecar after unlock = %v, %v; want true, nil", changed, err)
	}
	if got := readSlot(t, svc.PosterPath(media.ID)); got != string(testPNG) {
		t.Fatalf("poster = %q, want edited sidecar bytes", got)
	}
}

// Reverting a manual pick re-imports the slot's sidecar at once; with no
// sidecar the slot is emptied for the next refresh to fill.
func TestRevertManualArtwork(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	libraryDir := t.TempDir()
	library, err := st.CreateLibrary(ctx, "Library", true, "demo", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, library.ID, []string{libraryDir}); err != nil {
		t.Fatal(err)
	}
	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: library.ID, Path: filepath.Join(libraryDir, "item.mkv"), Title: "Item",
		Container: "mkv", Codec: "h264", ContentFingerprint: "fp-revert",
	})
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(st, &fakeGrabber{}, t.TempDir())
	sidecar := writeSidecar(t, libraryDir, "poster.jpg", testJPEG)
	if _, err := svc.ImportLocalArtwork(ctx, media.ID, SlotPoster, libraryDir, sidecar); err != nil {
		t.Fatal(err)
	}
	if err := svc.ImportManualArtwork(ctx, media.ID, SlotPoster, []byte("picked")); err != nil {
		t.Fatal(err)
	}
	if err := svc.RevertManualArtwork(ctx, media.ID, SlotPoster); err != nil {
		t.Fatal(err)
	}
	if got := readSlot(t, svc.PosterPath(media.ID)); got != string(testJPEG) {
		t.Fatalf("poster after revert = %q, want the sidecar back", got)
	}

	if err := svc.ImportManualArtwork(ctx, media.ID, SlotBackdrop, []byte("picked")); err != nil {
		t.Fatal(err)
	}
	if err := svc.RevertManualArtwork(ctx, media.ID, SlotBackdrop); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(svc.ArtworkPath(media.ID, SlotBackdrop)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("backdrop after revert stat = %v, want removed", err)
	}
	if svc.IsArtworkLocked(media.ID, SlotBackdrop) {
		t.Fatal("backdrop still locked after revert")
	}
}

func TestImportLocalPosterClearsProviderImportedThumbForAudioOnly(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	libraryDir := t.TempDir()
	library, err := st.CreateLibrary(ctx, "Music", false, "music", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, library.ID, []string{libraryDir}); err != nil {
		t.Fatal(err)
	}
	audio, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: library.ID, Path: filepath.Join(libraryDir, "01.mp3"), Title: "Track",
		Container: "mp3", Codec: "mp3", Class: store.MediaClassAudio, ContentFingerprint: "fp-audio",
	})
	if err != nil {
		t.Fatal(err)
	}
	manualAudio, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: library.ID, Path: filepath.Join(libraryDir, "02.mp3"), Title: "Manual",
		Container: "mp3", Codec: "mp3", Class: store.MediaClassAudio, ContentFingerprint: "fp-manual",
	})
	if err != nil {
		t.Fatal(err)
	}
	video, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: library.ID, Path: filepath.Join(libraryDir, "clip.mkv"), Title: "Clip",
		Container: "mkv", Codec: "h264", Class: store.MediaClassVideo, ContentFingerprint: "fp-video",
	})
	if err != nil {
		t.Fatal(err)
	}
	cover := writeSidecar(t, libraryDir, "cover.jpg", testJPEG)
	svc := NewService(st, &fakeGrabber{}, t.TempDir())
	for _, id := range []store.MediaID{audio.ID, manualAudio.ID, video.ID} {
		if err := svc.ImportArtwork(ctx, id, SlotThumb, []byte("caa-thumb")); err != nil {
			t.Fatal(err)
		}
		if id == manualAudio.ID {
			if _, err := st.SetMediaFieldLock(ctx, manualAudio.ID, store.ArtworkLockField(SlotThumb), true, store.LibraryFilter{Revealed: true, AllLibraries: true}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := svc.ImportLocalArtwork(ctx, id, SlotPoster, libraryDir, cover); err != nil {
			t.Fatal(err)
		}
	}
	if svc.HasArtwork(audio.ID, SlotThumb) {
		t.Fatal("stale provider thumb survived local poster import on audio track")
	}
	if !svc.HasArtwork(manualAudio.ID, SlotThumb) {
		t.Fatal("manual thumb was unexpectedly removed")
	}
	if !svc.HasArtwork(video.ID, SlotThumb) {
		t.Fatal("video thumb was unexpectedly removed")
	}
}

func TestClearImportedAudioThumbRechecksManualLockUnderLockAndRunsInSweep(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	library, err := st.CreateLibrary(ctx, "Music", false, "music", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	racingPath := filepath.Join(dir, "01.mp3")
	upgradedPath := filepath.Join(dir, "02.mp3")
	for _, p := range []string{racingPath, upgradedPath} {
		if err := os.WriteFile(p, []byte("audio"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	racing, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: library.ID, Path: racingPath, Title: "Racing",
		Container: "mp3", Codec: "mp3", Class: store.MediaClassAudio, ContentFingerprint: "fp-racing",
	})
	if err != nil {
		t.Fatal(err)
	}
	upgraded, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: library.ID, Path: upgradedPath, Title: "Upgraded",
		Container: "mp3", Codec: "mp3", Class: store.MediaClassAudio, ContentFingerprint: "fp-upgraded",
	})
	if err != nil {
		t.Fatal(err)
	}

	svc := NewService(st, &perPathEmbeddedGrabber{embeddedPaths: map[string]bool{upgradedPath: true}}, t.TempDir())
	if err := svc.ImportArtwork(ctx, racing.ID, SlotThumb, testJPEG); err != nil {
		t.Fatal(err)
	}
	unlock, err := svc.lockDerivative(ctx, filepath.Dir(svc.ArtworkPath(racing.ID, SlotThumb)))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.ClearImportedAudioThumb(ctx, racing.ID)
	}()
	// Wait until ClearImportedAudioThumb is parked on lockDerivative, then set
	// the manual lock before releasing the directory lock.
	time.Sleep(25 * time.Millisecond)
	if _, err := st.SetMediaFieldLock(ctx, racing.ID, store.ArtworkLockField(SlotThumb), true, store.LibraryFilter{Revealed: true, AllLibraries: true}); err != nil {
		unlock()
		t.Fatal(err)
	}
	unlock()
	<-done
	if !svc.HasArtwork(racing.ID, SlotThumb) {
		t.Fatal("ClearImportedAudioThumb deleted a thumb locked manually while waiting for the directory lock")
	}

	// Simulate an existing library that already had an embedded poster and a
	// prior CAA thumb on disk: the sweep clears the stale CAA thumb so thumb
	// resolves to poster.
	if found, err := svc.ImportEmbeddedPoster(ctx, upgraded.ID); err != nil || !found {
		t.Fatalf("ImportEmbeddedPoster = (%v, %v)", found, err)
	}
	if err := svc.ImportArtwork(ctx, upgraded.ID, SlotThumb, testJPEG); err != nil {
		t.Fatal(err)
	}
	if !svc.HasArtwork(upgraded.ID, SlotThumb) {
		t.Fatal("pre-existing CAA thumb missing before sweep")
	}
	if job, err := NewSweepJob(time.Unix(200, 0).UTC()); err != nil {
		t.Fatal(err)
	} else if _, err := st.EnqueueJob(ctx, job); err != nil {
		t.Fatal(err)
	}
	registry := jobs.NewRegistry(st, "worker")
	registry.Register(SweepJobKind, SweepHandler(svc))
	if _, err := registry.RunOne(ctx, nil, time.Unix(200, 0).UTC()); err != nil {
		t.Fatal(err)
	}
	if svc.HasArtwork(upgraded.ID, SlotThumb) {
		t.Fatal("sweep left stale CAA thumb on upgraded audio track with embedded poster")
	}
	if got, ok := svc.ResolveSlot(upgraded.ID, SlotThumb); !ok || got != SlotPoster {
		t.Fatalf("ResolveSlot(thumb) = (%q, %v), want (%q, true)", got, ok, SlotPoster)
	}

	// Simulate the pinArtworkCandidate window where ImportManualArtwork has
	// published bytes before SetMediaFieldLock commits: ClearImportedAudioThumb
	// must still preserve the manual pick until RevertManualArtwork.
	if err := svc.ImportManualArtwork(ctx, upgraded.ID, SlotThumb, []byte("pinned-thumb")); err != nil {
		t.Fatal(err)
	}
	svc.ClearImportedAudioThumb(ctx, upgraded.ID)
	if got := readSlot(t, svc.ArtworkPath(upgraded.ID, SlotThumb)); got != "pinned-thumb" {
		t.Fatalf("thumb after cleanup = %q, want pinned-thumb preserved before DB lock commits", got)
	}
	if err := svc.RevertManualArtwork(ctx, upgraded.ID, SlotThumb); err != nil {
		t.Fatal(err)
	}
	if svc.HasArtwork(upgraded.ID, SlotThumb) {
		t.Fatal("manual thumb survived RevertManualArtwork")
	}
}
