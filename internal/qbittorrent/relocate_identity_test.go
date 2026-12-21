package qbittorrent

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
)

// admitPinned admits path as the containment guard would, without the root
// check, held open (on unix) until the test ends.
func admitPinned(t *testing.T, path string) *admittedFile {
	t.Helper()
	dir, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	admitted := openAdmission(dir, filepath.Base(path))
	current, err := os.Lstat(path)
	if admitted == nil || err != nil || !sameAdmitted(admitted.identity(), current) {
		t.Fatalf("openAdmission(%s) refused an unchanged file", path)
	}
	t.Cleanup(func() { _ = admitted.Close() })
	return admitted
}

// swapFixture admits a payload under downloads/, then replaces the admitted
// leaf with swap(src, secret) before relocation, as a process with write
// access to the download folder could between the guard and the open
// (CORE-4900).
func swapFixture(t *testing.T, swap func(src, secret string)) (src, dst string, admitted *admittedFile) {
	t.Helper()
	tmp := t.TempDir()
	src = filepath.Join(tmp, "downloads", "movie.mkv")
	writePayload(t, src)
	secret := filepath.Join(tmp, "outside", "secret.mkv")
	if err := os.MkdirAll(filepath.Dir(secret), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secret, []byte("SECRET!"), 0o600); err != nil {
		t.Fatal(err)
	}
	admitted = admitPinned(t, src)
	// Move the admitted file aside rather than deleting it, so its inode
	// cannot be reused by the replacement and satisfy os.SameFile.
	if err := os.Rename(src, filepath.Join(tmp, "admitted-original.mkv")); err != nil {
		t.Fatal(err)
	}
	swap(src, secret)
	return src, filepath.Join(tmp, "incoming", "movie.mkv"), admitted
}

func symlinkSwap(t *testing.T) func(src, secret string) {
	return func(src, secret string) {
		if err := os.Symlink(secret, src); err != nil {
			t.Fatal(err)
		}
	}
}

func copySwap(t *testing.T) func(src, secret string) {
	return func(src, secret string) {
		data, err := os.ReadFile(secret) // #nosec G304 -- under t.TempDir().
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(src, data, 0o600); err != nil { //nolint:gosec // src is under t.TempDir()
			t.Fatal(err)
		}
	}
}

func assertNothingWritten(t *testing.T, dst string) {
	t.Helper()
	for _, path := range []string{dst, dst + ".partial"} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s exists after a refused relocation (err=%v)", path, err)
		}
	}
}

func TestRelocateRefusesSourceSwappedAfterAdmission(t *testing.T) {
	for name, swap := range map[string]func(*testing.T) func(string, string){
		"symlink to outside file": symlinkSwap,
		"different regular file":  copySwap,
	} {
		t.Run(name, func(t *testing.T) {
			src, dst, admitted := swapFixture(t, swap(t))
			mode, err := relocateFile(src, dst, admitted)
			if !errors.Is(err, errSourceChanged) {
				t.Fatalf("relocateFile = %q, %v; want errSourceChanged", mode, err)
			}
			assertNothingWritten(t, dst)
		})
	}
}

// The cross-filesystem copy path cannot be forced in a temp dir, so exercise
// copyFile directly: it must refuse before writing any byte.
func TestCopyFileRefusesSourceSwappedAfterAdmission(t *testing.T) {
	for name, swap := range map[string]func(*testing.T) func(string, string){
		"symlink to outside file": symlinkSwap,
		"different regular file":  copySwap,
	} {
		t.Run(name, func(t *testing.T) {
			src, dst, admitted := swapFixture(t, swap(t))
			if err := copyFile(src, dst, admitted); !errors.Is(err, errSourceChanged) {
				t.Fatalf("copyFile = %v; want errSourceChanged", err)
			}
			assertNothingWritten(t, dst)
		})
	}
}

// TestRelocateRefusesReplacementOfDeletedSource reproduces the inode-reuse
// swap: the admitted file is deleted, not moved aside, and a file with the
// same size and modification time is created at its path. Filesystems such as
// ext4 hand a freed inode number straight to the next file, so
// without the pin the replacement could pass os.SameFile and every other
// identity check. The pin keeps the admitted inode allocated, so the
// replacement always has another number and nothing is linked or copied
// (CORE-4900).
func TestRelocateRefusesReplacementOfDeletedSource(t *testing.T) {
	for name, relocate := range map[string]func(src, dst string, admitted *admittedFile) error{
		"relocate": func(src, dst string, admitted *admittedFile) error {
			_, err := relocateFile(src, dst, admitted)
			return err
		},
		"copy": copyFile,
	} {
		t.Run(name, func(t *testing.T) {
			tmp := t.TempDir()
			src := filepath.Join(tmp, "downloads", "movie.mkv")
			writePayload(t, src)
			dst := filepath.Join(tmp, "incoming", "movie.mkv")
			admitted := admitPinned(t, src)
			if err := os.Remove(src); err != nil {
				t.Fatal(err)
			}
			// Most filesystems never reuse an inode number this quickly,
			// so assert the pin itself: the unlinked inode is still open.
			if runtime.GOOS != "windows" {
				pinned, ok := admitted.pin.(*os.File)
				if !ok || pinned == nil {
					t.Fatal("admitted file is not held open through relocation")
				}
				if _, err := pinned.Stat(); err != nil {
					t.Fatalf("pinned handle lost after unlink: %v", err)
				}
			}
			replacement := bytes.Repeat([]byte{'S'}, int(admitted.info.Size()))
			if err := os.WriteFile(src, replacement, 0o600); err != nil { //nolint:gosec // src is under t.TempDir()
				t.Fatal(err)
			}
			mtime := admitted.info.ModTime()
			if err := os.Chtimes(src, mtime, mtime); err != nil {
				t.Fatal(err)
			}
			replaced, err := os.Lstat(src)
			if err != nil {
				t.Fatal(err)
			}
			if os.SameFile(replaced, admitted.info) {
				if holdAdmittedOpen {
					t.Fatal("replacement reused the pinned inode")
				}
				t.Skip("file ID reused where admitted files are not held open")
			}
			if err := relocate(src, dst, admitted); !errors.Is(err, errSourceChanged) {
				t.Fatalf("%s = %v; want errSourceChanged", name, err)
			}
			assertNothingWritten(t, dst)
		})
	}
}

// TestSameAdmittedRefusesChangedSizeOrTime covers the second line of defence:
// an inode that matches but whose size or modification time changed since
// admission is not the admitted file.
func TestSameAdmittedRefusesChangedSizeOrTime(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "movie.mkv")
	writePayload(t, src)
	admitted := admitPinned(t, src)
	current, err := os.Lstat(src)
	if err != nil || !sameAdmitted(admitted.info, current) {
		t.Fatalf("unchanged file refused (err=%v)", err)
	}
	later := admitted.info.ModTime().Add(time.Hour)
	if err := os.Chtimes(src, later, later); err != nil {
		t.Fatal(err)
	}
	if current, err = os.Lstat(src); err != nil || sameAdmitted(admitted.info, current) {
		t.Fatalf("file with a new modification time admitted (err=%v)", err)
	}
	if err := os.Truncate(src, admitted.info.Size()+1); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(src, admitted.info.ModTime(), admitted.info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if current, err = os.Lstat(src); err != nil || sameAdmitted(admitted.info, current) {
		t.Fatalf("file with a new size admitted (err=%v)", err)
	}
}

// Without an admitted identity there is nothing to prove, so nothing moves.
func TestRelocateRequiresAdmittedIdentity(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "downloads", "movie.mkv")
	writePayload(t, src)
	dst := filepath.Join(tmp, "incoming", "movie.mkv")
	if _, err := relocateFile(src, dst, nil); !errors.Is(err, errSourceChanged) {
		t.Fatalf("relocateFile(nil admitted) = %v; want errSourceChanged", err)
	}
	assertNothingWritten(t, dst)
}

// TestIngestRefusesPayloadSwappedAfterAdmission drives the whole import: the
// admitted leaf becomes a symlink to a file outside the approved download
// root after the containment gate and fingerprint, and before relocation. The
// import records a relocate error and nothing reaches the Incoming Folder.
func TestIngestRefusesPayloadSwappedAfterAdmission(t *testing.T) {
	tmp := t.TempDir()
	downloads := filepath.Join(tmp, "downloads")
	download := filepath.Join(downloads, "movie.mkv")
	writePayload(t, download)
	secret := filepath.Join(tmp, "outside", "secret.mkv")
	writePayload(t, secret)
	libRoot := filepath.Join(tmp, "library")
	swapped := false
	cat := &fakeCatalog{
		roots: map[store.LibraryID][]string{"lib-films": {libRoot}},
		onLookup: func() {
			if err := os.Rename(download, filepath.Join(tmp, "admitted-original.mkv")); err != nil {
				t.Fatal(err)
			}
			symlinkSwap(t)(download, secret)
			swapped = true
		},
	}
	src := &fakeSource{items: []Item{{ID: "hash-swap", Category: "films", ContentPath: download}}}
	scan := &fakeScan{}
	ing, ledger := newTestIngestor(t, src, cat, scan, map[string]store.LibraryID{"films": "lib-films"}, downloads)
	result, err := ing.Run(t.Context())
	if err != nil || !swapped || result.Errors != 1 || result.Imported != 0 {
		t.Fatalf("Run = %+v, %v, swapped = %t, want one relocate error", result, err, swapped)
	}
	if feed := ledger.Status(); len(feed) != 1 || feed[0].Outcome != OutcomeError || feed[0].Detail != "relocate failed" {
		t.Fatalf("ledger = %+v, want relocate failure", feed)
	}
	if len(scan.scans) != 0 {
		t.Fatalf("refused payload armed a scan: %v", scan.scans)
	}
	err = filepath.WalkDir(filepath.Join(libRoot, IncomingFolderName), func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			t.Errorf("refused payload left %s in the Incoming Folder", path)
		}
		return nil
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

// TestRelocateHardlinksNameAtLengthLimit keeps the staged hardlink usable for
// a media filename at the common 255-byte name limit: the staging name must
// not grow with the filename.
func TestRelocateHardlinksNameAtLengthLimit(t *testing.T) {
	tmp := t.TempDir()
	name := strings.Repeat("a", 251) + ".mkv"
	src := filepath.Join(tmp, "downloads", name)
	writePayload(t, src)
	dst := filepath.Join(tmp, "incoming", name)
	mode, err := relocateFile(src, dst, admitPinned(t, src))
	if err != nil || mode != RelocateHardlink {
		t.Fatalf("relocateFile = %q, %v, want hardlink", mode, err)
	}
	entries, err := os.ReadDir(filepath.Dir(dst))
	if err != nil || len(entries) != 1 {
		t.Fatalf("incoming holds %v, %v, want only the media file", entries, err)
	}
}
