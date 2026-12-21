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
	guard := rootGuard{
		approved: []string{filepath.Join(tmp, "downloads")},
		library:  []string{filepath.Join(tmp, "library")},
	}
	swapAfterConfined(t, swap)

	if admitted := guard.admitFile(payload); admitted != nil {
		_ = admitted.Close()
		t.Fatal("admitted a file reached through a parent swapped for an outside symlink")
	}
	// The payload path now names the outside file, so stillAt alone cannot
	// tell. TestOpenAdmissionRefusesParentSwappedToOutsideSymlink proves the
	// root-handle open refuses it without the post-open re-confinement.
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
	guard := rootGuard{approved: []string{filepath.Join(tmp, "downloads")}}
	admitted := guard.admitFile(payload)
	if admitted == nil {
		t.Fatal("refused a regular payload beneath the approved root")
	}
	_ = admitted.Close()
}

func TestAdmitFileRefusesRootContainingLibrary(t *testing.T) {
	tmp, payload, _, _ := parentSwapFixture(t)
	guard := rootGuard{
		approved: []string{filepath.Join(tmp, "downloads")},
		library:  []string{filepath.Join(tmp, "downloads", "library")},
	}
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
	guard := rootGuard{
		approved: []string{tmp, filepath.Join(tmp, "downloads")},
		library:  []string{filepath.Join(tmp, "library")},
	}
	admitted := guard.admitFile(payload)
	if admitted == nil {
		t.Fatal("refused a payload beneath a nested approved root clear of every Library")
	}
	_ = admitted.Close()
}

// TestAdmitFileRefusesApprovedRootSwappedToOutsideSymlink swaps the approved
// root itself, so the root handle opens the outside directory; the
// re-confinement after the open refuses it.
func TestAdmitFileRefusesApprovedRootSwappedToOutsideSymlink(t *testing.T) {
	tmp, payload, _, _ := parentSwapFixture(t)
	downloads := filepath.Join(tmp, "downloads")
	guard := rootGuard{approved: []string{downloads}}
	swapAfterConfined(t, func() {
		if err := os.Rename(downloads, filepath.Join(tmp, "aside")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(tmp, "outside"), downloads); err != nil {
			t.Fatal(err)
		}
	})
	if admitted := guard.admitFile(payload); admitted != nil {
		_ = admitted.Close()
		t.Fatal("admitted a file reached through an approved root swapped for an outside symlink")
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
	swap()
	if admitted := openAdmission(downloads, rel); admitted != nil {
		_ = admitted.Close()
		t.Fatal("opened a file through a parent swapped for an outside symlink")
	}
}
