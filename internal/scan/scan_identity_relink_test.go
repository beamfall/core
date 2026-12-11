package scan

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// TestScanRelinksMovedFileByIdentity: a file whose row was already marked
// missing, and whose Media no longer derives from its bytes, comes back
// under a new name and keeps its Media, watch state and rating instead of
// joining new Media (CORE-0701).
func TestScanRelinksMovedFileByIdentity(t *testing.T) {
	for _, workers := range []int{1, 4} {
		t.Run(fmt.Sprintf("workers=%d", workers), func(t *testing.T) {
			ctx := context.Background()
			root := t.TempDir()
			outside := t.TempDir()
			st := storetest.Open(t)
			libraryID, identifier := imageRuleLibrary(t, st, nil)
			path := writeScanFile(t, root, "Show/episode.mp4", []byte("the original episode bytes"))
			// A file that stays, so a scan without the parked file still
			// reconciles missing files.
			writeScanFile(t, root, "Show/trailer.mp4", []byte("a trailer that never moves"))
			scanImageRuleLibrary(t, st, identifier, libraryID, root, workers)
			mediaID := liveMediaAt(t, st, libraryID, path)
			if mediaID == "" {
				t.Fatal("first scan catalogued nothing")
			}
			// An in-place edit keeps the Media, so its ID no longer derives
			// from the file's current fingerprint.
			writeScanFile(t, root, "Show/episode.mp4", []byte("the re-muxed episode bytes, longer"))
			scanImageRuleLibrary(t, st, identifier, libraryID, root, workers)
			if got := liveMediaAt(t, st, libraryID, path); got != mediaID {
				t.Fatalf("in-place edit Media = %q, want %s", got, mediaID)
			}
			const profile = "profile-default"
			filter := store.LibraryFilter{AllowedIDs: []store.LibraryID{libraryID}}
			if err := st.UpsertPlaybackProgress(ctx, store.PlaybackProgress{
				ProfileID: profile, MediaID: mediaID, DurationSeconds: 100, PositionSeconds: 37,
			}, false, store.ResumePolicy{Class: store.MediaClassVideo}); err != nil {
				t.Fatal(err)
			}
			if err := st.SetItemRating(ctx, profile, store.ItemTarget{MediaID: mediaID}, 5, filter); err != nil {
				t.Fatal(err)
			}

			// The file leaves the library for a scan, so its row is missing,
			// then comes back under another name.
			parked := filepath.Join(outside, "episode.mp4")
			if err := os.Rename(path, parked); err != nil {
				t.Fatal(err)
			}
			scanImageRuleLibrary(t, st, identifier, libraryID, root, workers)
			if got := liveMediaAt(t, st, libraryID, path); got != "" {
				t.Fatalf("parked file still live as %s", got)
			}
			renamed := filepath.Join(root, "Show", "S01E01.mp4")
			if err := os.Rename(parked, renamed); err != nil {
				t.Fatal(err)
			}
			scanImageRuleLibrary(t, st, identifier, libraryID, root, workers)

			if got := liveMediaAt(t, st, libraryID, renamed); got != mediaID {
				t.Fatalf("renamed file Media = %q, want %s relinked", got, mediaID)
			}
			if progress, found, err := st.PlaybackProgressFor(ctx, profile, mediaID); err != nil || !found || progress.PositionSeconds != 37 {
				t.Fatalf("watch state = %+v, found = %t, err = %v", progress, found, err)
			}
			state, err := st.ItemStateFor(ctx, profile, store.ItemTarget{MediaID: mediaID}, filter)
			if err != nil || state.Rating != 5 {
				t.Fatalf("rating = %+v, err = %v", state, err)
			}
		})
	}
}

// TestScanRereadsSameStatReplacement: a file replaced at the same path by
// different bytes with the same size and mtime has a new inode, so the scan
// reads it instead of trusting size and mtime (CORE-0701).
func TestScanRereadsSameStatReplacement(t *testing.T) {
	for _, workers := range []int{1, 4} {
		t.Run(fmt.Sprintf("workers=%d", workers), func(t *testing.T) {
			ctx := context.Background()
			root := t.TempDir()
			st := storetest.Open(t)
			libraryID, identifier := imageRuleLibrary(t, st, nil)
			path := writeScanFile(t, root, "movie.mp4", []byte("first cut of the movie"))
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			scanImageRuleLibrary(t, st, identifier, libraryID, root, workers)
			before, err := st.MediaFileFingerprintInLibrary(ctx, libraryID, path)
			if err != nil || !before.OK {
				t.Fatalf("first scan row = %+v, err = %v", before, err)
			}

			replacement := writeScanFile(t, root, ".movie.tmp", []byte("final cut of the movie"))
			if err := os.Chtimes(replacement, info.ModTime(), info.ModTime()); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(replacement, path); err != nil {
				t.Fatal(err)
			}
			time.Sleep(2 * time.Millisecond)
			scanImageRuleLibrary(t, st, identifier, libraryID, root, workers)

			after, err := st.MediaFileFingerprintInLibrary(ctx, libraryID, path)
			if err != nil || !after.OK {
				t.Fatalf("rescan row = %+v, err = %v", after, err)
			}
			if after.ContentFingerprint == before.ContentFingerprint {
				t.Fatalf("replacement kept fingerprint %s; want the new bytes read", before.ContentFingerprint)
			}
		})
	}
}
