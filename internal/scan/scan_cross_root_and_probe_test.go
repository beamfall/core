package scan

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestOpenRegularScanFileInRootsAllowsConfiguredRootsAndRefusesOutside(t *testing.T) {
	rootA := t.TempDir()
	rootB := t.TempDir()
	outside := t.TempDir()

	fileA := writeScanFile(t, rootA, "a.mp4", []byte("alpha"))
	fileB := writeScanFile(t, rootB, "b.mp4", []byte("beta"))
	fileOut := writeScanFile(t, outside, "secret.mp4", []byte("outside"))
	escapeLink := filepath.Join(rootB, "escape.mp4")
	if err := os.Symlink(fileOut, escapeLink); err != nil {
		t.Fatal(err)
	}

	roots := []string{rootA, rootB}
	for _, allowed := range []string{fileA, fileB} {
		f, err := openRegularScanFileInRoots(roots, nil, allowed)
		if err != nil {
			t.Fatalf("openRegularScanFileInRoots(%s) failed: %v", allowed, err)
		}
		_ = f.Close()
	}
	for _, denied := range []string{fileOut, escapeLink} {
		f, err := openRegularScanFileInRoots(roots, nil, denied)
		if f != nil {
			_ = f.Close()
		}
		if err == nil {
			t.Fatalf("openRegularScanFileInRoots(%s) succeeded, want refusal", denied)
		}
	}
}

func TestMergeVerifiedCopiesAcrossLibraryRoots(t *testing.T) {
	t.Run("merges across configured roots", func(t *testing.T) {
		ctx := t.Context()
		rootA, rootB := t.TempDir(), t.TempDir()
		dir := storetest.MigratedDataDir(t)
		st, err := store.Open(ctx, dir, store.Options{SeedDevelopmentData: true, TrashDisabled: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })

		const libraryID = "library-local"
		if err := st.SetLibraryRoots(ctx, libraryID, []string{rootA, rootB}); err != nil {
			t.Fatal(err)
		}

		data := []byte("identical cross-root copy bytes")
		legacyPath := writeScanFile(t, rootB, "Legacy Title.mp4", data)
		samplePath := writeScanFile(t, rootA, "Complete Title.mp4", data)
		// recordMtime=false forces mergeVerifiedCopies to hash legacyPath across
		// rootB while scanning rootA.
		seedLegacyCopyWithStat(t, st, libraryID, legacyPath, false)

		prober := fakeProber{probe: ffmpeg.Probe{Container: "mp4", AudioCodec: "aac", DurationSeconds: 145}}
		if _, err := Scan(ctx, st, prober, nil, nil, nil, nil, Request{LibraryID: libraryID, Root: rootA}); err != nil {
			t.Fatal(err)
		}
		sampleFile := copyAtPath(t, st, libraryID, samplePath)
		if !strings.HasPrefix(sampleFile.ContentFingerprint, "sample1:") {
			t.Fatalf("expected sampled fingerprint, got %q", sampleFile.ContentFingerprint)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		st = storetest.OpenAt(t, dir)
		t.Cleanup(func() { _ = st.Close() })
		scanCopyRoot(t, st, libraryID, rootA)

		legacyAfter := copyAtPath(t, st, libraryID, legacyPath)
		if legacyAfter.MediaID != sampleFile.MediaID {
			t.Fatalf("cross-root copy stayed separate: legacy media=%s, sample media=%s", legacyAfter.MediaID, sampleFile.MediaID)
		}
	})

	t.Run("refuses outside root copy", func(t *testing.T) {
		ctx := t.Context()
		rootA, outside := t.TempDir(), t.TempDir()
		dir := storetest.MigratedDataDir(t)
		st, err := store.Open(ctx, dir, store.Options{SeedDevelopmentData: true, TrashDisabled: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })

		const libraryID = "library-local"
		if err := st.SetLibraryRoots(ctx, libraryID, []string{rootA}); err != nil {
			t.Fatal(err)
		}

		data := []byte("identical outside-root copy bytes")
		outsidePath := writeScanFile(t, outside, "Outside Copy.mp4", data)
		samplePath := writeScanFile(t, rootA, "Complete Title.mp4", data)
		outsideLegacy, _ := seedLegacyCopyWithStat(t, st, libraryID, outsidePath, false)

		prober := fakeProber{probe: ffmpeg.Probe{Container: "mp4", AudioCodec: "aac", DurationSeconds: 145}}
		if _, err := Scan(ctx, st, prober, nil, nil, nil, nil, Request{LibraryID: libraryID, Root: rootA}); err != nil {
			t.Fatal(err)
		}
		sampleFile := copyAtPath(t, st, libraryID, samplePath)
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		st = storetest.OpenAt(t, dir)
		t.Cleanup(func() { _ = st.Close() })
		scanCopyRoot(t, st, libraryID, rootA)

		outsideAfter := copyAtPath(t, st, libraryID, outsidePath)
		if outsideAfter.MediaID != outsideLegacy || outsideAfter.MediaID == sampleFile.MediaID {
			t.Fatalf("outside-root copy unexpectedly merged: got %s, want %s", outsideAfter.MediaID, outsideLegacy)
		}
	})
}

func TestProbeSiblingsAndHydrateUnchangedRefuseSwappedSymlink(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	outside := t.TempDir()
	_ = writeScanFile(t, outside, "secret.mp4", []byte("outside media"))

	swappedDir := filepath.Join(root, "shows")
	if err := os.Symlink(outside, swappedDir); err != nil {
		t.Fatal(err)
	}
	escaped := filepath.Join(swappedDir, "secret.mp4")

	prober := &pathProber{probes: map[string]ffmpeg.Probe{escaped: {HasVideo: true, Container: "mp4"}}}
	s := &scanWalkState{
		ctx:              ctx,
		st:               storetest.Open(t),
		req:              Request{LibraryID: "library-local", Root: root},
		approvedDirs:     newApprovedScanDirs(),
		prober:           prober,
		metadataHydrator: &fakeMetadataHydrator{},
		workBudget:       make(chan struct{}, 2),
	}

	_ = s.probeSiblings([]string{escaped})
	if len(prober.calls) != 0 {
		t.Fatalf("probeSiblings probed swapped symlink %v, want none", prober.calls)
	}

	media := store.Media{ID: "media-1", Class: store.MediaClassVideo}
	if err := s.hydrateUnchanged(media, escaped, "fp", probeOutcome{}, true); err != nil {
		t.Fatalf("hydrateUnchanged: %v", err)
	}
	if len(prober.calls) != 0 {
		t.Fatalf("hydrateUnchanged probed swapped symlink %v, want none", prober.calls)
	}
}

// The probe of a changed Version anchor reads a file the walk has not reached,
// so it checks the approved roots itself.
func TestChangedAnchorProbeRefusesSwappedSymlink(t *testing.T) {
	ctx := t.Context()
	root, outside := t.TempDir(), t.TempDir()
	dir := filepath.Join(root, "shows")
	path := writeScanFile(t, dir, "Anchor.mp4", []byte("anchor bytes"))
	st := storetest.Open(t)
	const libraryID = "library-local"
	if err := st.SetLibraryRoots(ctx, libraryID, []string{t.TempDir(), root}); err != nil {
		t.Fatal(err)
	}
	probe := ffmpeg.Probe{Container: "mp4", AudioCodec: "aac", DurationSeconds: 145}
	if _, err := Scan(ctx, st, fakeProber{probe: probe}, nil, nil, nil, nil, Request{LibraryID: libraryID, Root: root}); err != nil {
		t.Fatal(err)
	}
	stored := copyAtPath(t, st, libraryID, path)
	prober := &pathProber{probes: map[string]ffmpeg.Probe{path: probe}}
	s := &scanWalkState{
		ctx:          ctx,
		st:           st,
		req:          Request{LibraryID: libraryID, Root: t.TempDir()},
		approvedDirs: newApprovedScanDirs(),
		parser:       tagTitleParser{},
		prober:       prober,
		workBudget:   make(chan struct{}, 1),
	}
	anchor := versionAnchor{seedPath: path, mediaID: stored.MediaID, fingerprint: stored.ContentFingerprint}

	if _, err := s.matchesChangedAnchor(anchor, "key"); err != nil || len(prober.calls) != 1 {
		t.Fatalf("anchor below another Library root: err = %v, probes = %v; want one probe", err, prober.calls)
	}
	if err := os.Rename(dir, filepath.Join(outside, "shows")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "shows"), dir); err != nil {
		t.Fatal(err)
	}
	if _, err := s.matchesChangedAnchor(anchor, "key"); err != nil || len(prober.calls) != 1 {
		t.Fatalf("anchor behind a swapped folder: err = %v, probes = %v; want no further probe", err, prober.calls)
	}
}

type spyFrameGrabber struct {
	calls int
}

func (g *spyFrameGrabber) FrameGrab(context.Context, string, float64, int, string) error {
	g.calls++
	return nil
}

func TestPHashInRootRefusesSwappedSymlink(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	_ = writeScanFile(t, outside, "secret.mp4", []byte("outside media"))

	swappedDir := filepath.Join(root, "movies")
	if err := os.Symlink(outside, swappedDir); err != nil {
		t.Fatal(err)
	}
	escaped := filepath.Join(swappedDir, "secret.mp4")

	grabber := &spyFrameGrabber{}
	_, err := pHashInRoot(t.Context(), root, newApprovedScanDirs(), grabber, escaped, 60)
	if err == nil {
		t.Fatal("pHashInRoot succeeded on swapped symlink, want refusal")
	}
	if grabber.calls != 0 {
		t.Fatalf("pHashInRoot invoked FrameGrab %d time(s) on swapped symlink, want 0", grabber.calls)
	}
}

func TestOpenVerifiedDirReportsChangedIdentity(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	infoB, err := os.Stat(dirB)
	if err != nil {
		t.Fatal(err)
	}

	// Pass dirB's FileInfo when opening dirA to simulate a directory swap
	// between Lstat/Stat and Open.
	f, _, ok, openErr := openVerifiedDir(dirA, dirA, infoB)
	if f != nil {
		_ = f.Close()
	}
	if ok || !errors.Is(openErr, errScanDirChanged) {
		t.Fatalf("openVerifiedDir(mismatched identity) = (ok=%t, err=%v), want (false, %v)", ok, openErr, errScanDirChanged)
	}

	// Verify walkScanTreeWithIgnores reports the directory open error via fn
	// instead of silently returning nil.
	unreadable := filepath.Join(t.TempDir(), "missing")
	var gotErr error
	_ = walkScanTreeWithIgnores(unreadable, false, nil, func(_ string, _ fs.DirEntry, err error) error {
		gotErr = err
		return nil
	})
	if gotErr == nil {
		t.Fatal("walkScanTreeWithIgnores did not report error for unreadable directory")
	}
}
