package scan

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// TestScanKeepsByteIdenticalCopiesInEachFolder: the same bytes in two folders
// are one Media whose recorded path stays put across rescans, folder browse
// lists the Media in both folders, and removing the recorded copy leaves the
// Media playing from the other (CORE-2775).
func TestScanKeepsByteIdenticalCopiesInEachFolder(t *testing.T) {
	for _, workers := range []int{1, 4} {
		t.Run(fmt.Sprintf("workers=%d", workers), func(t *testing.T) {
			ctx := context.Background()
			root := t.TempDir()
			st := storetest.Open(t)
			libraryID, identifier := imageRuleLibrary(t, st, nil)
			if err := st.SetLibraryRoots(ctx, libraryID, []string{root}); err != nil {
				t.Fatal(err)
			}
			song := []byte("the same song bytes kept in two folders")
			first := writeScanFile(t, root, "Adele/21/song.mp4", song)
			second := writeScanFile(t, root, "Various Artists/Liked songs/song.mp4", song)
			// A file that stays, so the missing pass runs once a copy goes.
			writeScanFile(t, root, "Other/keep.mp4", []byte("a file that never moves"))

			scanImageRuleLibrary(t, st, identifier, libraryID, root, workers)
			recorded, mediaID := copyRow(t, st, libraryID, first, second)
			scanImageRuleLibrary(t, st, identifier, libraryID, root, workers)
			if again, againID := copyRow(t, st, libraryID, first, second); again != recorded || againID != mediaID {
				t.Fatalf("rescan moved the row to %s (%s), want %s (%s)", again, againID, recorded, mediaID)
			}
			for _, path := range []string{first, second} {
				if !folderLists(t, st, libraryID, filepath.Dir(path), mediaID) {
					t.Fatalf("folder %s does not list Media %s", filepath.Dir(path), mediaID)
				}
			}

			other := first
			if recorded == first {
				other = second
			}
			if err := os.Remove(recorded); err != nil {
				t.Fatal(err)
			}
			scanImageRuleLibrary(t, st, identifier, libraryID, root, workers)
			if got := liveMediaAt(t, st, libraryID, other); got != mediaID {
				t.Fatalf("remaining copy %s backs %q, want Media %s", other, got, mediaID)
			}
			if folderLists(t, st, libraryID, filepath.Dir(recorded), mediaID) {
				t.Fatalf("folder of the removed copy still lists Media %s", mediaID)
			}
		})
	}
}

// TestScanRescanDoesNotRehashRecordedCopies: rescans of an unchanged library
// hit the fast path for paths recorded in media_file_copy as well as the
// primary media_file row, without re-hashing any file, and keep the copy row
// alive across the end-of-scan missing pass (CORE-4297).
func TestScanRescanDoesNotRehashRecordedCopies(t *testing.T) {
	for _, workers := range []int{1, 4} {
		t.Run(fmt.Sprintf("workers=%d", workers), func(t *testing.T) {
			ctx := context.Background()
			root := t.TempDir()
			st := storetest.Open(t)
			libraryID, identifier := imageRuleLibrary(t, st, nil)
			if err := st.SetLibraryRoots(ctx, libraryID, []string{root}); err != nil {
				t.Fatal(err)
			}
			song := []byte("the same song bytes kept in two folders")
			first := writeScanFile(t, root, "Adele/21/song.mp4", song)
			second := writeScanFile(t, root, "Various Artists/Liked songs/song.mp4", song)
			writeScanFile(t, root, "Other/keep.mp4", []byte("a file that stays unchanged"))

			scanImageRuleLibrary(t, st, identifier, libraryID, root, workers)
			recorded, mediaID := copyRow(t, st, libraryID, first, second)

			hashes := countHashesAtomic(t)
			scanImageRuleLibrary(t, st, identifier, libraryID, root, workers)
			if got := hashes.Load(); got != 0 {
				t.Fatalf("rescan hashed %d file(s), want 0", got)
			}
			if again, againID := copyRow(t, st, libraryID, first, second); again != recorded || againID != mediaID {
				t.Fatalf("rescan moved the row to %s (%s), want %s (%s)", again, againID, recorded, mediaID)
			}
			for _, path := range []string{first, second} {
				if !folderLists(t, st, libraryID, filepath.Dir(path), mediaID) {
					t.Fatalf("folder %s does not list Media %s after rescan", filepath.Dir(path), mediaID)
				}
			}
		})
	}
}

// copyRow returns the one live row holding either path, and its Media.
func copyRow(t *testing.T, st *store.Store, libraryID store.LibraryID, paths ...string) (string, store.MediaID) {
	t.Helper()
	files, err := st.MediaFilesForLibrary(context.Background(), libraryID)
	if err != nil {
		t.Fatal(err)
	}
	var found []store.MediaFile
	for _, file := range files {
		if slices.Contains(paths, file.Path) {
			found = append(found, file)
		}
	}
	if len(found) != 1 {
		t.Fatalf("live rows for %v = %+v, want exactly one", paths, found)
	}
	return found[0].Path, found[0].MediaID
}

func folderLists(t *testing.T, st *store.Store, libraryID store.LibraryID, dir string, mediaID store.MediaID) bool {
	t.Helper()
	result, err := st.LibraryFolder(context.Background(), store.LibraryFilter{AllowedIDs: []store.LibraryID{libraryID}},
		store.LibraryFolderQuery{LibraryID: libraryID, Path: dir})
	if err != nil {
		t.Fatal(err)
	}
	return slices.ContainsFunc(result.Items, func(item store.SourceItem) bool { return item.ID == mediaID })
}
