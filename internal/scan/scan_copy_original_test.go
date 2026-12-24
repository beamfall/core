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

// TestUnchangedCopyTakesOverForOriginalOutsideRoots: an archive outside the
// Library roots owns the row. No missing pass reaches it, so once it is gone
// the rescan moves the row to the unchanged copy (CORE-2775).
func TestUnchangedCopyTakesOverForOriginalOutsideRoots(t *testing.T) {
	f := newManagedFixture(t)
	outside, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	original := filepath.Join(outside, "archive.mkv")
	body := []byte("the bytes of an archived episode")
	if err := os.WriteFile(original, body, 0o600); err != nil {
		t.Fatal(err)
	}
	fingerprint, err := store.SampleMediaFileContentChecked(t.Context(), original, nil)
	if err != nil {
		t.Fatal(err)
	}
	media, _, err := f.st.ImportMediaFile(t.Context(), store.ImportMediaFile{
		LibraryID: f.req.LibraryID, Title: "Archive", Path: original, Class: store.MediaClassVideo,
		Container: "mkv", Codec: "h264", ContentFingerprint: fingerprint,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.writeBytes("copy.mkv", string(body))
	f.scan()
	f.scan()
	f.wantRow(media.ID, original)

	if err := os.Remove(original); err != nil {
		t.Fatal(err)
	}
	f.scan()
	f.wantRow(media.ID, f.path("copy.mkv"))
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
