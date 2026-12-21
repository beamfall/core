package qbittorrent

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/beamfall/core/internal/store"
)

// A cross-device copy that finished before the import failed leaves a
// distinct file with the same bytes at dst. The retry must take it as done,
// not fail forever on "destination already exists" (CORE-0701).
func TestRelocateRetryAcceptsFinishedCopy(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "src.mkv")
	writePayload(t, src)
	dst := filepath.Join(tmp, "out", "copied.mkv")
	if err := copyFile(src, dst, admittedInfo(t, src)); err != nil {
		t.Fatalf("copyFile: %v", err)
	}
	mode, err := relocateFile(src, dst, admittedInfo(t, src))
	if err != nil || mode != RelocateCopy {
		t.Fatalf("retry relocate = %q, %v; want copy accepted", mode, err)
	}

	// Different bytes of the same size are another file: never clobbered.
	other := filepath.Join(tmp, "out", "other.mkv")
	if err := os.WriteFile(other, []byte("PAYLOAD"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := relocateFile(src, other, admittedInfo(t, src)); err == nil {
		t.Fatal("relocate onto different content succeeded; want refusal")
	}
	if data, _ := os.ReadFile(other); string(data) != "PAYLOAD" { // #nosec G304 -- under t.TempDir().
		t.Fatalf("existing destination changed to %q", data)
	}

	// A symlink to the same bytes is not a finished copy.
	link := filepath.Join(tmp, "out", "link.mkv")
	if err := os.Symlink(dst, link); err != nil {
		t.Fatal(err)
	}
	if _, err := relocateFile(src, link, admittedInfo(t, src)); err == nil {
		t.Fatal("relocate onto a symlink succeeded; want refusal")
	}
}

// An interrupted copy leaves dst.partial behind; the next copy must replace
// it instead of failing every retry on O_EXCL (CORE-0701).
func TestCopyFileResumesAfterInterruptedCopy(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "src.mkv")
	writePayload(t, src)
	dst := filepath.Join(tmp, "out", "copied.mkv")
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst+".partial", []byte("pay"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := copyFile(src, dst, admittedInfo(t, src)); err != nil {
		t.Fatalf("copyFile with stale partial: %v", err)
	}
	if data, _ := os.ReadFile(dst); string(data) != "payload" { // #nosec G304 -- under t.TempDir().
		t.Fatalf("copied content = %q", data)
	}
	if _, err := os.Lstat(dst + ".partial"); !os.IsNotExist(err) {
		t.Fatalf("partial left behind: %v", err)
	}
}

// When the ledger cannot record an import, the pass fails and the torrent
// stays unprocessed, so the next pass retries it instead of the import being
// lost or a failure being taken as done (CORE-0701).
func TestIngestLedgerWriteFailureFailsRunAndRetries(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	tmp := t.TempDir()
	libRoot := filepath.Join(tmp, "library")
	download := filepath.Join(tmp, "downloads", "Film.mkv")
	writePayload(t, download)
	ledgerDir := filepath.Join(tmp, "state")
	if err := os.MkdirAll(ledgerDir, 0o700); err != nil {
		t.Fatal(err)
	}
	ledger, err := OpenLedger(filepath.Join(ledgerDir, "ledger.json"))
	if err != nil {
		t.Fatal(err)
	}
	src := &fakeSource{items: []Item{{ID: "hash-ledger", ReleaseName: "Film", Category: "films", ContentPath: download}}}
	cat := &fakeCatalog{roots: map[store.LibraryID][]string{"lib-films": {libRoot}}, fingerprints: map[string]store.MediaID{}}
	scan := &fakeScan{}
	ing, _ := newTestIngestorWithLedger(t, src, cat, scan, ledger, map[string]store.LibraryID{"films": "lib-films"}, filepath.Join(tmp, "downloads"))

	if err := os.Chmod(ledgerDir, 0o500); err != nil { // #nosec G302 -- read-only dir makes the ledger write fail.
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ledgerDir, 0o700) }) // #nosec G302 -- restore the test dir.
	if _, err := ing.Run(context.Background()); err == nil {
		t.Fatal("Run with an unwritable ledger succeeded; want the pass to fail")
	}
	if ledger.Processed("hash-ledger") {
		t.Fatal("torrent marked processed although the ledger write failed")
	}
	if got := len(ledger.Status()); got != 0 {
		t.Fatalf("status has %d entries after a failed write; want none", got)
	}
	if len(scan.scans) != 1 {
		t.Fatalf("scans = %v; the linked file must still be scanned", scan.scans)
	}

	if err := os.Chmod(ledgerDir, 0o700); err != nil { // #nosec G302 -- restore the test dir.
		t.Fatal(err)
	}
	result, err := ing.Run(context.Background())
	if err != nil || result.Imported != 1 {
		t.Fatalf("retry = %+v, %v; want the import recorded", result, err)
	}
	if !ledger.Processed("hash-ledger") {
		t.Fatal("torrent not processed after the retry")
	}
}
