package qbittorrent

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/beamfall/core/internal/store"
)

// parentSwapFixture lays out an approved downloads root holding
// downloads/Pack/movie.mkv and an outside directory holding a different file
// with the same relative name. swap replaces downloads/Pack with a symlink to
// the outside directory, as a process with write access to the download
// folder could between the containment check and the open (CORE-4948).
func parentSwapFixture(t *testing.T) (tmp, payload, secret string, swap func()) {
	t.Helper()
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	payload = filepath.Join(tmp, "downloads", "Pack", "movie.mkv")
	writePayload(t, payload)
	secret = filepath.Join(tmp, "outside", "Pack", "movie.mkv")
	writePayload(t, secret)
	swap = func() {
		pack := filepath.Dir(payload)
		if err := os.Rename(pack, filepath.Join(tmp, "aside")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Dir(secret), pack); err != nil {
			t.Fatal(err)
		}
	}
	return tmp, payload, secret, swap
}

// pinnedGuard builds a guard over the given resolved roots, its approved
// roots pinned, closed when the test ends.
func pinnedGuard(t *testing.T, approved, library []string) rootGuard {
	t.Helper()
	guard := newRootGuard(approved, library, func(root string, err error) {
		t.Fatalf("pin %s: %v", root, err)
	})
	t.Cleanup(guard.close)
	return guard
}

// assertAdmittedIs fails unless admitted is the file at want.
func assertAdmittedIs(t *testing.T, admitted *admittedFile, want string) {
	t.Helper()
	info, err := os.Lstat(want)
	if err != nil {
		t.Fatal(err)
	}
	if admitted == nil || !os.SameFile(admitted.identity(), info) {
		t.Fatalf("admitted %v, want the file now at %s", admitted.identity(), want)
	}
}

// swapAfterConfined runs swap once, at the point between admission's
// containment check and its open.
func swapAfterConfined(t *testing.T, swap func()) {
	t.Helper()
	afterAdmissionConfined = func() {
		afterAdmissionConfined = nil
		swap()
	}
	t.Cleanup(func() { afterAdmissionConfined = nil })
}

func TestAdmitFileRefusesParentSwappedToOutsideSymlink(t *testing.T) {
	tmp, payload, secret, swap := parentSwapFixture(t)
	guard := pinnedGuard(t, []string{filepath.Join(tmp, "downloads")}, []string{filepath.Join(tmp, "library")})
	swapAfterConfined(t, swap)

	if admitted := guard.admitFile(payload); admitted != nil {
		_ = admitted.Close()
		t.Fatal("admitted a file reached through a parent swapped for an outside symlink")
	}
	// The payload path now names the outside file; only the open beneath the
	// pinned root handle stands between it and admission.
	got, err := os.Stat(payload)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.Stat(secret)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(got, want) {
		t.Fatal("fixture: the payload path does not lead to the outside file after the swap")
	}
}

func TestAdmitFileAdmitsUnswappedPayload(t *testing.T) {
	tmp, payload, _, _ := parentSwapFixture(t)
	guard := pinnedGuard(t, []string{filepath.Join(tmp, "downloads")}, nil)
	admitted := guard.admitFile(payload)
	if admitted == nil {
		t.Fatal("refused a regular payload beneath the approved root")
	}
	_ = admitted.Close()
}

func TestAdmitFileRefusesRootContainingLibrary(t *testing.T) {
	tmp, payload, _, _ := parentSwapFixture(t)
	guard := pinnedGuard(t, []string{filepath.Join(tmp, "downloads")}, []string{filepath.Join(tmp, "downloads", "library")})
	if admitted := guard.admitFile(payload); admitted != nil {
		_ = admitted.Close()
		t.Fatal("admitted a payload beneath an approved root that contains a Library root")
	}
}

// TestIngestRefusesParentSwappedToOutsideSymlink drives the swap through a
// whole ingest pass: nothing is fingerprinted, linked or copied.
func TestIngestRefusesParentSwappedToOutsideSymlink(t *testing.T) {
	tmp, payload, _, swap := parentSwapFixture(t)
	libRoot := filepath.Join(tmp, "library")
	src := &fakeSource{items: []Item{{
		ID: "parent-swap", ReleaseName: "Pack", Category: "films", ContentPath: filepath.Dir(payload),
		Files: []ItemFile{{RelPath: "movie.mkv", Size: 7}},
	}}}
	cat := &fakeCatalog{roots: map[store.LibraryID][]string{"lib-films": {libRoot}}, fingerprints: map[string]store.MediaID{}}
	scan := &fakeScan{}
	ing, _ := refusalIngestor(t, src, cat, scan, map[string]store.LibraryID{"films": "lib-films"}, filepath.Join(tmp, "downloads"))
	swapAfterConfined(t, swap)

	result, err := ing.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.Imported != 0 {
		t.Fatalf("imported through a swapped parent: %+v", result)
	}
	assertNothingLanded(t, libRoot, scan)
}

// TestAdmitFileUsesNestedRootClearOfLibrary: an outer approved root that
// contains a Library root is skipped, but a nested approved root clear of
// every Library still admits the payload beneath it.
func TestAdmitFileUsesNestedRootClearOfLibrary(t *testing.T) {
	tmp, payload, _, _ := parentSwapFixture(t)
	guard := pinnedGuard(t, []string{tmp, filepath.Join(tmp, "downloads")}, []string{filepath.Join(tmp, "library")})
	admitted := guard.admitFile(payload)
	if admitted == nil {
		t.Fatal("refused a payload beneath a nested approved root clear of every Library")
	}
	_ = admitted.Close()
}

// swapRoot returns out, which replaces downloads with a symlink to the
// outside directory and moves the real one aside, and back, which undoes it.
func swapRoot(t *testing.T, tmp string) (out, back func()) {
	t.Helper()
	downloads := filepath.Join(tmp, "downloads")
	aside := filepath.Join(tmp, "aside-root")
	out = func() {
		if err := os.Rename(downloads, aside); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(tmp, "outside"), downloads); err != nil {
			t.Fatal(err)
		}
	}
	back = func() {
		if err := os.Remove(downloads); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(aside, downloads); err != nil {
			t.Fatal(err)
		}
	}
	return out, back
}

// TestAdmitFileIgnoresApprovedRootSwappedToOutsideSymlink swaps the approved
// root itself after the containment check: the open goes beneath the handle
// pinned when the guard was built, so it still reaches the approved file and
// never the outside one.
func TestAdmitFileIgnoresApprovedRootSwappedToOutsideSymlink(t *testing.T) {
	tmp, payload, _, _ := parentSwapFixture(t)
	guard := pinnedGuard(t, []string{filepath.Join(tmp, "downloads")}, nil)
	out, _ := swapRoot(t, tmp)
	swapAfterConfined(t, out)

	admitted := guard.admitFile(payload)
	t.Cleanup(func() { _ = admitted.Close() })
	assertAdmittedIs(t, admitted, filepath.Join(tmp, "aside-root", "Pack", "movie.mkv"))
}

// TestAdmitFileIgnoresApprovedRootFlipFlop flips the root outside, back and
// outside again between the containment check and the open. The admitted file
// is the approved one, because admission opens beneath the handle pinned when
// the guard was built and never resolves the root by path again.
func TestAdmitFileIgnoresApprovedRootFlipFlop(t *testing.T) {
	tmp, payload, _, _ := parentSwapFixture(t)
	guard := pinnedGuard(t, []string{filepath.Join(tmp, "downloads")}, nil)
	out, back := swapRoot(t, tmp)
	swapAfterConfined(t, func() { out(); back(); out() })

	admitted := guard.admitFile(payload)
	t.Cleanup(func() { _ = admitted.Close() })
	assertAdmittedIs(t, admitted, filepath.Join(tmp, "aside-root", "Pack", "movie.mkv"))
}

// TestIngestRefusesApprovedRootFlipFlop drives the root flip-flop through a
// whole ingest pass. The admitted file is the approved one, but the payload
// path names the outside file afterwards, so fingerprinting and relocation,
// which check the file by path against the admitted identity, refuse it and
// nothing lands.
func TestIngestRefusesApprovedRootFlipFlop(t *testing.T) {
	tmp, payload, _, _ := parentSwapFixture(t)
	libRoot := filepath.Join(tmp, "library")
	src := &fakeSource{items: []Item{{
		ID: "root-flip", ReleaseName: "Pack", Category: "films", ContentPath: filepath.Dir(payload),
		Files: []ItemFile{{RelPath: "movie.mkv", Size: 7}},
	}}}
	cat := &fakeCatalog{roots: map[store.LibraryID][]string{"lib-films": {libRoot}}, fingerprints: map[string]store.MediaID{}}
	scan := &fakeScan{}
	ing, _ := refusalIngestor(t, src, cat, scan, map[string]store.LibraryID{"films": "lib-films"}, filepath.Join(tmp, "downloads"))
	out, back := swapRoot(t, tmp)
	swapAfterConfined(t, func() { out(); back(); out() })

	result, err := ing.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.Imported != 0 {
		t.Fatalf("imported through a flipped approved root: %+v", result)
	}
	assertNothingLanded(t, libRoot, scan)
}

// TestPinRootRefusesComponentSwappedDuringPin swaps the approved root, between
// its Lstat and its open, for a relative symlink to the outside directory.
// os.Root follows that link, because it stays beneath the parent handle, so
// only the identity check between the Lstat and the opened handle refuses it.
func TestPinRootRefusesComponentSwappedDuringPin(t *testing.T) {
	tmp, _, _, _ := parentSwapFixture(t)
	downloads := filepath.Join(tmp, "downloads")
	beforePinOpen = func(name string) {
		if name != "downloads" {
			return
		}
		beforePinOpen = nil
		if err := os.Rename(downloads, filepath.Join(tmp, "aside-root")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("outside", downloads); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { beforePinOpen = nil })
	if dir, err := pinRoot(downloads); err == nil {
		_ = dir.Close()
		t.Fatal("pinned an approved root swapped for an outside symlink during the pin")
	}
}

func TestPinRootRefusesSymlinkComponent(t *testing.T) {
	tmp, _, _, _ := parentSwapFixture(t)
	out, _ := swapRoot(t, tmp)
	out()
	if dir, err := pinRoot(filepath.Join(tmp, "downloads")); err == nil {
		_ = dir.Close()
		t.Fatal("pinned an approved root that is a symlink")
	}
}

// TestOpenAdmissionRefusesParentSwappedToOutsideSymlink isolates the root
// handle: with the parent already swapped for an outside symlink, the open
// beneath the approved root refuses, so a parent flipped back to a real
// directory for the later path checks cannot let the outside file through.
func TestOpenAdmissionRefusesParentSwappedToOutsideSymlink(t *testing.T) {
	tmp, payload, _, swap := parentSwapFixture(t)
	downloads := filepath.Join(tmp, "downloads")
	rel, err := filepath.Rel(downloads, payload)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.OpenRoot(downloads)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dir.Close() })
	swap()
	if admitted := openAdmission(dir, rel); admitted != nil {
		_ = admitted.Close()
		t.Fatal("opened a file through a parent swapped for an outside symlink")
	}
}
