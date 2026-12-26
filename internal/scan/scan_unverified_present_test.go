package scan

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// TestRescanKeepsUnverifiedFilesPresent: a rescan that cannot read a
// subdirectory or a file, or finds a file still being written, keeps those
// catalogued files present with their Media, watch state and rating, and
// still marks a file that is really gone missing (CORE-0701).
func TestRescanKeepsUnverifiedFilesPresent(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	// The file goes on being written, so waiting does not settle it.
	sleep := settleSleep
	settleSleep = func(context.Context, time.Duration) error { return nil }
	t.Cleanup(func() { settleSleep = sleep })
	for _, workers := range []int{1, 4} {
		t.Run(fmt.Sprintf("workers=%d", workers), func(t *testing.T) {
			ctx := context.Background()
			root := t.TempDir()
			st := storetest.Open(t)
			libraryID, identifier := imageRuleLibrary(t, st, nil)
			lockedDir := filepath.Join(root, "locked")
			inLocked := writeScanFile(t, root, "locked/inside.mp4", []byte("inside the locked folder"))
			unreadable := writeScanFile(t, root, "unreadable.mp4", []byte("a file the scan cannot open"))
			writing := writeScanFile(t, root, "writing.mp4", []byte("a file being rewritten"))
			removed := writeScanFile(t, root, "removed.mp4", []byte("a file that is deleted"))
			kept := writeScanFile(t, root, "kept.mp4", []byte("an ordinary file"))
			scanImageRuleLibrary(t, st, identifier, libraryID, root, workers)
			all := []string{kept, inLocked, removed, unreadable, writing}
			slices.Sort(all)
			if got := libraryFilePaths(t, st, libraryID); !slices.Equal(got, all) {
				t.Fatalf("seeded live files = %v, want %v", got, all)
			}

			filter := store.LibraryFilter{AllowedIDs: []store.LibraryID{libraryID}}
			const profile = "profile-default"
			mediaOf := map[string]store.MediaID{}
			for _, path := range []string{inLocked, unreadable, writing} {
				mediaID := liveMediaAt(t, st, libraryID, path)
				if mediaID == "" {
					t.Fatalf("no live row for %s", path)
				}
				mediaOf[path] = mediaID
				if err := st.UpsertPlaybackProgress(ctx, store.PlaybackProgress{
					ProfileID: profile, MediaID: mediaID, DurationSeconds: 100, PositionSeconds: 41,
				}, false, store.ResumePolicy{Class: store.MediaClassVideo}); err != nil {
					t.Fatal(err)
				}
				if err := st.SetItemRating(ctx, profile, store.ItemTarget{MediaID: mediaID}, 4, filter); err != nil {
					t.Fatal(err)
				}
			}

			// The folder cannot be listed, the file cannot be opened and has a
			// new mtime so the scan must read it, and the other file was just
			// written to.
			if err := os.Chmod(lockedDir, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(lockedDir, 0o700) }) // #nosec G302 -- restore the test dir's search bit.
			older := time.Now().Add(-2 * time.Hour)
			if err := os.Chtimes(unreadable, older, older); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(unreadable, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(unreadable, 0o600) })
			if err := os.WriteFile(writing, []byte("a file being rewritten, longer now"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(removed); err != nil {
				t.Fatal(err)
			}
			time.Sleep(2 * time.Millisecond)

			result, err := ScanWithWorkerGovernor(ctx, st, nil, nil, nil, nil, identifier, nil, nil, fixedGovernor(workers), Request{LibraryID: libraryID, Root: root})
			if err != nil || result.FilesMissing != 1 {
				t.Fatalf("rescan FilesMissing = %d, err = %v; want only the deleted file missing", result.FilesMissing, err)
			}
			want := []string{kept, inLocked, unreadable, writing}
			slices.Sort(want)
			if got := libraryFilePaths(t, st, libraryID); !slices.Equal(got, want) {
				t.Fatalf("live files after rescan = %v, want %v", got, want)
			}
			for path, mediaID := range mediaOf {
				if got := liveMediaAt(t, st, libraryID, path); got != mediaID {
					t.Fatalf("%s Media = %q, want %s kept", path, got, mediaID)
				}
				if progress, found, err := st.PlaybackProgressFor(ctx, profile, mediaID); err != nil || !found || progress.PositionSeconds != 41 {
					t.Fatalf("%s watch state = %+v, found = %t, err = %v", path, progress, found, err)
				}
				state, err := st.ItemStateFor(ctx, profile, store.ItemTarget{MediaID: mediaID}, filter)
				if err != nil || state.Rating != 4 {
					t.Fatalf("%s rating = %+v, err = %v", path, state, err)
				}
			}

			// Once the folder really is gone, the next scan reconciles it.
			if err := os.Chmod(lockedDir, 0o700); err != nil { // #nosec G302 -- restore the test dir's search bit.
				t.Fatal(err)
			}
			if err := os.RemoveAll(lockedDir); err != nil {
				t.Fatal(err)
			}
			time.Sleep(2 * time.Millisecond)
			result, err = ScanWithWorkerGovernor(ctx, st, nil, nil, nil, nil, identifier, nil, nil, fixedGovernor(workers), Request{LibraryID: libraryID, Root: root})
			if err != nil || result.FilesMissing != 1 {
				t.Fatalf("final scan FilesMissing = %d, err = %v; want the removed folder's file", result.FilesMissing, err)
			}
			if got := libraryFilePaths(t, st, libraryID); slices.Contains(got, inLocked) {
				t.Fatalf("live files after the folder was removed = %v, want %q gone", got, inLocked)
			}
		})
	}
}

func liveMediaAt(t *testing.T, st *store.Store, libraryID store.LibraryID, path string) store.MediaID {
	t.Helper()
	files, err := st.MediaFilesForLibrary(context.Background(), libraryID)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if file.Path == path {
			return file.MediaID
		}
	}
	return ""
}
