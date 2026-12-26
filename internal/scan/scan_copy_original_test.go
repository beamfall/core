package scan

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/beamfall/core/internal/store"
)

// wantRow checks the path that the only row of the Media at one of paths has.
func (f *driveFixture) wantRow(mediaID store.MediaID, path string) {
	f.t.Helper()
	files, err := f.st.MediaFilesForLibrary(context.Background(), f.req.LibraryID)
	if err != nil {
		f.t.Fatal(err)
	}
	var got []string
	for _, file := range files {
		if file.MediaID == mediaID {
			got = append(got, file.Path)
		}
	}
	if len(got) != 1 || got[0] != path {
		f.t.Fatalf("rows of Media %s = %q, want %q", mediaID, got, path)
	}
}

func (f *driveFixture) writeBytes(name, body string) {
	f.t.Helper()
	writeScanFile(f.t, f.root, name, []byte(body))
}

// rowOf returns the Media of the row at path.
func (f *driveFixture) rowOf(path string) store.MediaID {
	f.t.Helper()
	stored, err := f.st.MediaFileFingerprintInLibrary(f.t.Context(), f.req.LibraryID, path)
	if err != nil || !stored.OK || stored.FromCopy {
		f.t.Fatalf("row at %s = %+v, %v", path, stored, err)
	}
	return stored.MediaID
}

// importOutside catalogs a file outside the Library's folders, as the podcast
// archive does.
func (f *driveFixture) importOutside(name, body string) (string, store.MediaID) {
	f.t.Helper()
	dir, err := filepath.EvalSymlinks(f.t.TempDir())
	if err != nil {
		f.t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		f.t.Fatal(err)
	}
	fingerprint, err := store.SampleMediaFileContentChecked(f.t.Context(), path, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	media, _, err := f.st.ImportMediaFile(f.t.Context(), store.ImportMediaFile{
		LibraryID: f.req.LibraryID, Title: "Archive", Path: path, Class: store.MediaClassVideo,
		Container: "mkv", Codec: "h264", ContentFingerprint: fingerprint,
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return path, media.ID
}

// TestUnchangedCopyTakesOverForOriginalOutsideRoots: an archive outside the
// Library roots owns the row. No missing pass reaches it, so once it is gone
// the rescan moves the row to the unchanged copy (CORE-2775).
func TestUnchangedCopyTakesOverForOriginalOutsideRoots(t *testing.T) {
	f := newManagedFixture(t)
	original, mediaID := f.importOutside("archive.mkv", "copied bytes")
	f.writeBytes("copy.mkv", "copied bytes")
	f.scan()
	f.scan()
	f.wantRow(mediaID, original)

	if err := os.Remove(original); err != nil {
		t.Fatal(err)
	}
	f.scan()
	f.wantRow(mediaID, f.path("copy.mkv"))
}

// TestUnchangedCopyTakesOverForOriginalInsideRoot is the same for originals the
// scan covers, also when the ratio guard skips the missing pass.
func TestUnchangedCopyTakesOverForOriginalInsideRoot(t *testing.T) {
	for _, files := range []int{1, 24} {
		t.Run(fmt.Sprintf("files=%d", files), func(t *testing.T) {
			f := newManagedFixture(t)
			f.write("Lantern.mkv")
			for i := range files {
				f.writeBytes(fmt.Sprintf("a/%d.mkv", i), fmt.Sprintf("copied bytes %d", i))
			}
			f.scan()
			ids := make([]store.MediaID, files)
			for i := range files {
				ids[i] = f.rowOf(f.path(fmt.Sprintf("a/%d.mkv", i)))
				f.writeBytes(fmt.Sprintf("b/%d.mkv", i), fmt.Sprintf("copied bytes %d", i))
			}
			f.scan()
			f.remove("a")
			f.scan()
			for i := range files {
				f.wantRow(ids[i], f.path(fmt.Sprintf("b/%d.mkv", i)))
			}
		})
	}
}

// TestUnchangedCopyStandsInForAbsentDrive: while the original's drive is away
// its Media plays from the copy, and both files are listed once it is back
// (CORE-2775, CORE-5048).
func TestUnchangedCopyStandsInForAbsentDrive(t *testing.T) {
	f := newManagedFixture(t)
	f.mount("nas", fakeDrive{device: 7001, filesystem: drive})
	f.write("nas/Harbor.mkv", "nas/Quarry.mkv", "disk/Lantern.mkv")
	f.scan()
	mediaID := f.rowOf(f.path("nas/Harbor.mkv"))
	f.writeBytes("disk/copy.mkv", "bytes of nas/Harbor.mkv")
	f.scan()
	f.wantRow(mediaID, f.path("nas/Harbor.mkv"))

	f.unmount("nas")
	f.scan()
	f.wantRow(mediaID, f.path("disk/copy.mkv"))
	f.wantPresent("disk/Lantern.mkv", "disk/copy.mkv", "nas/Quarry.mkv")

	f.remount("nas", fakeDrive{device: 7001, filesystem: drive})
	f.scan()
	f.wantRow(mediaID, f.path("disk/copy.mkv"))
	if got := f.copies(); !slices.Equal(got, []string{"nas/Harbor.mkv"}) {
		t.Fatalf("copies after the drive returned = %q, want nas/Harbor.mkv", got)
	}
}

// TestCopyLeavesRowToOriginalItCannotSee: an original behind a folder without
// access is not gone, so neither a known copy nor a new one takes its row.
func TestCopyLeavesRowToOriginalItCannotSee(t *testing.T) {
	for _, outside := range []bool{true, false} {
		t.Run(fmt.Sprintf("outside=%t", outside), func(t *testing.T) {
			f := newManagedFixture(t)
			f.write("Lantern.mkv")
			original, mediaID := f.path("shut/original.mkv"), store.MediaID("")
			if outside {
				original, mediaID = f.importOutside("original.mkv", "copied bytes")
			} else {
				f.writeBytes("shut/original.mkv", "copied bytes")
				f.scan()
				mediaID = f.rowOf(original)
			}
			f.writeBytes("known.mkv", "copied bytes")
			f.scan()
			f.wantRow(mediaID, original)

			shut, err := filepath.Rel(f.root, filepath.Dir(original))
			if err != nil {
				t.Fatal(err)
			}
			f.chmod(shut, 0)
			f.scan()
			f.wantRow(mediaID, original)
			f.writeBytes("new.mkv", "copied bytes")
			f.scan()
			f.wantRow(mediaID, original)

			f.chmod(shut, 0o700)
			if err := os.Remove(original); err != nil {
				t.Fatal(err)
			}
			f.scan()
			f.wantRow(mediaID, f.path("known.mkv"))
		})
	}
}
