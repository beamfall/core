package store

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// testStillRule mirrors the scan's rule over a small format set: one
// processed still is the default Version and a sensor file is "raw".
func testStillRule(paths []string) ([]string, bool) {
	labels := make([]string, len(paths))
	processed, sensor := 0, 0
	for i, path := range paths {
		switch strings.ToLower(filepath.Ext(path)) {
		case ".jpg", ".heic":
			processed++
		case ".cr2", ".dng":
			sensor++
			labels[i] = "raw-" + strings.ToLower(filepath.Ext(path))[1:]
		default:
			return nil, false
		}
	}
	if processed != 1 || sensor == 0 {
		return nil, false
	}
	if sensor == 1 {
		for i := range labels {
			if labels[i] != "" {
				labels[i] = "raw"
			}
		}
	}
	return labels, true
}

func groupStillsOnce(t *testing.T, st *Store) []StillVersionGroup {
	t.Helper()
	grouped, err := st.GroupStillVersions(context.Background(), "library-local", testStillRule, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return grouped
}

func stillImport(t *testing.T, st *Store, path string) MediaID {
	t.Helper()
	id, _ := motionImport(t, st, path, MediaClassImage, 0, "")
	return id
}

func mediaContainer(t *testing.T, st *Store, id MediaID) string {
	t.Helper()
	var container string
	if err := st.catalogR.QueryRowContext(context.Background(), `SELECT container FROM media WHERE id = ?`, id).Scan(&container); err != nil {
		t.Fatal(err)
	}
	return container
}

// TestGroupStillVersionsEitherOrder: a processed still and its sensor file
// become one Media whose default Version is the processed still, whichever
// was catalogued first; the emptied Media stays a non-restorable tombstone,
// and a second pass changes nothing.
func TestGroupStillVersionsEitherOrder(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		files []string
	}{
		{"jpeg first", []string{"IMG_0001.JPG", "IMG_0001.CR2"}},
		{"raw first", []string{"IMG_0001.CR2", "IMG_0001.JPG"}},
		{"heic", []string{"IMG_0002.DNG", "img_0002.heic"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := openSeeded(t)
			ctx := context.Background()
			root := t.TempDir()
			ids := map[string]MediaID{}
			for _, name := range tc.files {
				ids[name] = stillImport(t, st, filepath.Join(root, name))
			}
			processed, sensor := tc.files[0], tc.files[1]
			if strings.HasSuffix(strings.ToLower(processed), ".cr2") || strings.HasSuffix(strings.ToLower(processed), ".dng") {
				processed, sensor = sensor, processed
			}
			grouped := groupStillsOnce(t, st)
			if len(grouped) != 1 || grouped[0].Survivor != ids[processed] || len(grouped[0].Merged) != 1 || grouped[0].Merged[0] != ids[sensor] {
				t.Fatalf("grouped = %+v, want %s surviving %s", grouped, ids[processed], ids[sensor])
			}
			if got := versionLabels(t, st, ids[processed]); len(got) != 2 || got[processed] != "" || got[sensor] != "raw" {
				t.Fatalf("labels = %v", got)
			}
			if got, want := mediaContainer(t, st, ids[processed]), strings.ToLower(filepath.Ext(processed))[1:]; got != want {
				t.Fatalf("container = %q, want %q", got, want)
			}
			if !mediaTrashed(t, st, ids[sensor]) {
				t.Fatal("emptied sensor Media not trashed")
			}
			all := LibraryFilter{Revealed: true, AllLibraries: true}
			if err := st.RestoreMedia(ctx, ids[sensor], all); !errors.Is(err, ErrRestoreMergedVersion) {
				t.Fatalf("restoring the emptied Media: err = %v, want ErrRestoreMergedVersion", err)
			}
			if again := groupStillsOnce(t, st); len(again) != 0 {
				t.Fatalf("second pass grouped %+v", again)
			}
		})
	}
}

// TestGroupStillVersionsKeepsAuthoredSensorMedia: a sensor file catalogued
// first and favourited keeps its MediaID; it is relabelled "raw" and the
// processed still joins it as the default Version, whose facts the Media row
// then carries.
func TestGroupStillVersionsKeepsAuthoredSensorMedia(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	root := t.TempDir()
	all := LibraryFilter{Revealed: true, AllLibraries: true}
	sensor := stillImport(t, st, filepath.Join(root, "IMG_0003.CR2"))
	if err := st.SetMediaFavorite(ctx, "profile-default", sensor, true, all); err != nil {
		t.Fatal(err)
	}
	processed := stillImport(t, st, filepath.Join(root, "IMG_0003.JPG"))
	grouped := groupStillsOnce(t, st)
	if len(grouped) != 1 || grouped[0].Survivor != sensor || grouped[0].Merged[0] != processed {
		t.Fatalf("grouped = %+v, want the favourited %s to survive", grouped, sensor)
	}
	if got := versionLabels(t, st, sensor); got["IMG_0003.JPG"] != "" || got["IMG_0003.CR2"] != "raw" {
		t.Fatalf("labels = %v", got)
	}
	if got := mediaContainer(t, st, sensor); got != "jpg" {
		t.Fatalf("container = %q, want the default Version's jpg", got)
	}
	st.mu.RLock()
	authored, err := st.mediaUserAuthoredLocked(ctx, sensor)
	st.mu.RUnlock()
	if err != nil || !authored {
		t.Fatalf("favourite lost: authored = %v, err %v", authored, err)
	}
	files, err := st.MediaFilesForMedia(ctx, sensor, all)
	if err != nil || len(files) == 0 || filepath.Base(files[0].Path) != "IMG_0003.JPG" {
		t.Fatalf("primary file = %+v, err %v; want the JPEG", files, err)
	}
}

// TestGroupStillVersionsFailsClosed: collisions, several authored members,
// other directories, edited copies, bursts and clips stay separate Media.
func TestGroupStillVersionsFailsClosed(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	root := t.TempDir()
	all := LibraryFilter{Revealed: true, AllLibraries: true}
	// Two processed stills on one stem.
	stillImport(t, st, filepath.Join(root, "collide", "IMG_1.JPG"))
	stillImport(t, st, filepath.Join(root, "collide", "IMG_1.HEIC"))
	stillImport(t, st, filepath.Join(root, "collide", "IMG_1.CR2"))
	// Two sensor files and no processed still.
	stillImport(t, st, filepath.Join(root, "sensor", "IMG_2.CR2"))
	stillImport(t, st, filepath.Join(root, "sensor", "IMG_2.DNG"))
	// The same name in other directories.
	stillImport(t, st, filepath.Join(root, "left", "IMG_3.JPG"))
	stillImport(t, st, filepath.Join(root, "right", "IMG_3.CR2"))
	// Both members carry user state.
	for _, name := range []string{"IMG_4.JPG", "IMG_4.CR2"} {
		id := stillImport(t, st, filepath.Join(root, "fav", name))
		if err := st.SetMediaFavorite(ctx, "profile-default", id, true, all); err != nil {
			t.Fatal(err)
		}
	}
	// An edited copy, a burst and a clip sharing the stem stay apart; only
	// the exact stem pair groups.
	pairJPEG := stillImport(t, st, filepath.Join(root, "edit", "IMG_5.JPG"))
	stillImport(t, st, filepath.Join(root, "edit", "IMG_5.CR2"))
	edited := stillImport(t, st, filepath.Join(root, "edit", "IMG_5 (edited).JPG"))
	burst := stillImport(t, st, filepath.Join(root, "edit", "IMG_6.JPG"))
	clip, _ := motionImport(t, st, filepath.Join(root, "edit", "IMG_5.MP4"), MediaClassVideo, 30, "")

	grouped := groupStillsOnce(t, st)
	if len(grouped) != 1 || grouped[0].Survivor != pairJPEG {
		t.Fatalf("grouped = %+v, want only the edit/IMG_5 pair", grouped)
	}
	for _, id := range []MediaID{edited, burst, clip} {
		if mediaTrashed(t, st, id) || len(versionLabels(t, st, id)) != 1 {
			t.Fatalf("%s did not stay a standalone Media", id)
		}
	}
}

// TestGroupStillVersionsMissingPartKeepsValidMedia: when the processed still
// goes missing the sensor Version still serves the Media, and when the sensor
// file goes missing the processed still does.
func TestGroupStillVersionsMissingPartKeepsValidMedia(t *testing.T) {
	t.Parallel()
	for _, gone := range []string{"IMG_7.JPG", "IMG_7.CR2"} {
		t.Run(gone, func(t *testing.T) {
			st := openSeeded(t)
			ctx := context.Background()
			root := t.TempDir()
			id := stillImport(t, st, filepath.Join(root, "IMG_7.JPG"))
			stillImport(t, st, filepath.Join(root, "IMG_7.CR2"))
			if len(groupStillsOnce(t, st)) != 1 {
				t.Fatal("pair did not group")
			}
			if err := st.MarkMediaFileMissing(ctx, "library-local", filepath.Join(root, gone)); err != nil {
				t.Fatal(err)
			}
			files, err := st.MediaFilesForMedia(ctx, id, LibraryFilter{Revealed: true, AllLibraries: true})
			if err != nil || len(files) != 1 || filepath.Base(files[0].Path) == gone {
				t.Fatalf("available files = %+v, err %v", files, err)
			}
			if mediaTrashed(t, st, id) {
				t.Fatal("Media trashed")
			}
			if again := groupStillsOnce(t, st); len(again) != 0 {
				t.Fatalf("pass after a missing part grouped %+v", again)
			}
		})
	}
}

// TestGroupedStillTakesMotionPartOnDefaultVersion: a Live Photo with a sensor
// file keeps its motion Part on the default Version alone, whichever pass ran
// first.
func TestGroupedStillTakesMotionPartOnDefaultVersion(t *testing.T) {
	t.Parallel()
	for _, groupFirst := range []bool{true, false} {
		st := openSeeded(t)
		root := t.TempDir()
		still := stillImport(t, st, filepath.Join(root, "IMG_8.HEIC"))
		motionImport(t, st, filepath.Join(root, "IMG_8.MOV"), MediaClassVideo, 3, "")
		if groupFirst {
			stillImport(t, st, filepath.Join(root, "IMG_8.DNG"))
			if len(groupStillsOnce(t, st)) != 1 || len(pairOnce(t, st)) != 1 {
				t.Fatal("group then pair did not both apply")
			}
		} else {
			if len(pairOnce(t, st)) != 1 {
				t.Fatal("pair did not apply")
			}
			stillImport(t, st, filepath.Join(root, "IMG_8.DNG"))
			if len(groupStillsOnce(t, st)) != 1 {
				t.Fatal("group after pairing did not apply")
			}
		}
		files, err := st.MediaFilesForMedia(context.Background(), still, LibraryFilter{Revealed: true, AllLibraries: true})
		if err != nil || len(files) != 3 {
			t.Fatalf("files = %+v, err %v", files, err)
		}
		for _, f := range files {
			want := map[string]string{"IMG_8.HEIC": "", "IMG_8.MOV": "", "IMG_8.DNG": "raw"}[filepath.Base(f.Path)]
			if f.VersionLabel != want || (f.PartRole == PartRoleMotion) != strings.HasSuffix(f.Path, ".MOV") {
				t.Fatalf("groupFirst=%v file %+v", groupFirst, f)
			}
		}
		if len(groupStillsOnce(t, st)) != 0 || len(pairOnce(t, st)) != 0 {
			t.Fatal("second passes changed something")
		}
	}
}
