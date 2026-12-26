package store

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/beamfall/plugin-sdk"
)

// companionFixture is a hiddenFixture with files beside both items. In Kept is a
// second item the caller sees, whose name is longer, and in Both the two items
// have one name.
func companionFixture(t *testing.T) hiddenFixture {
	t.Helper()
	f := newHiddenFixture(t, ".mp4", nil)
	f.st.SetFileManagementResolver(func(string) FileManagementPlugin {
		return FileManagementPlugin{Spec: &sdk.FileManagementSpec{StorageBacked: true, CompanionSidecars: []sdk.CompanionSidecarSpec{
			{Kind: "artwork", MatchMode: "folder-fixed", FixedNames: []string{"poster.jpg"}},
		}}}
	})
	for name, level := range map[string]string{"Kept/two.more.mp4": "low", "Both/both.mp4": "low", "Both/both.mkv": "high"} {
		id := importFileOnDisk(t, f.st, undoScopeLibrary, f.path(name), name, "")
		writeScopeOK(t, f.st.SetMediaFields(t.Context(), id, []MediaField{{Name: certificationField, Type: EntityFieldText, Text: level}}))
	}
	for _, name := range []string{
		"Seen/one.srt", "Seen/poster.jpg", "Kept/two.srt", "Kept/two.en.srt", "Kept/two.nfo", "Kept/two-poster.jpg", "Kept/poster.jpg",
		"Kept/two.more.srt", "Kept/notes.txt", "Both/both.srt", "Dest/readme.txt",
	} {
		writeAt(t, f.path(name), name)
	}
	return f
}

// fileChanges are the ways to change the file at path.
func (f hiddenFixture) fileChanges(ctx context.Context, path string) map[string]func() error {
	plan := func(req FilePlanRequest) func() error {
		return func() error {
			req.LibraryID = undoScopeLibrary
			_, err := f.st.FilePlanPreview(ctx, req, nil, f.filter)
			return err
		}
	}
	dest := f.path("Dest")
	return map[string]func() error{
		"rename plan": plan(FilePlanRequest{Kind: FilePlanRename, Renames: []ManagedPathRename{{Path: path, Name: "x.dat"}}}),
		"trash plan":  plan(FilePlanRequest{Kind: FilePlanTrash, Paths: []string{path}}),
		"move plan":   plan(FilePlanRequest{Kind: FilePlanMove, Paths: []string{path}, DestinationFolder: dest}),
		"rename": func() error {
			_, err := f.st.RenameManagedPath(ctx, undoScopeLibrary, path, "x.dat", f.filter)
			return err
		},
		"move": func() error {
			_, err := f.st.MoveManagedPath(ctx, undoScopeLibrary, path, dest, f.filter)
			return err
		},
		"move media": func() error {
			_, err := f.st.ExecuteManagedMediaMove(ctx, undoScopeLibrary, []string{path}, "", dest, f.filter, time.Now())
			return err
		},
		"delete": func() error {
			_, err := f.st.DeleteManagedPath(ctx, undoScopeLibrary, path, f.filter, time.Now())
			return err
		},
	}
}

// The files that belong to a hidden item are as far from the caller as it is,
// also when an item the caller sees has them too.
func TestHiddenCompanionsAreRefused(t *testing.T) {
	f := companionFixture(t)
	before := filesByName(t, f.root)
	for _, name := range []string{
		"Kept/two.srt", "Kept/two.en.srt", "Kept/two.nfo", "Kept/two-poster.jpg", "Kept/poster.jpg", "Kept/TWO.srt", "Both/both.srt",
	} {
		if _, err := os.Lstat(f.path(name)); err != nil {
			continue // This volume tells letter case apart.
		}
		for kind, change := range f.fileChanges(t.Context(), f.path(name)) {
			if err := change(); !errors.Is(err, errPlaneMediaNotFound) {
				t.Errorf("%s of %s = %v, want %v", kind, name, err, errPlaneMediaNotFound)
			}
		}
	}
	if after := filesByName(t, f.root); !maps.Equal(after, before) {
		t.Fatalf("files = %v, want %v", after, before)
	}
	// Those of an item the caller sees, and those of none, are still theirs.
	for _, name := range []string{"Seen/one.srt", "Seen/poster.jpg", "Kept/two.more.srt", "Kept/notes.txt"} {
		if _, err := f.st.DeleteManagedPath(t.Context(), undoScopeLibrary, f.path(name), f.filter, time.Now()); err != nil {
			t.Errorf("delete %s = %v", name, err)
		}
	}
}

// A companion that a hidden item has too stays when the other item goes.
func TestSharedCompanionStaysWithTheHiddenItem(t *testing.T) {
	run := func(req FilePlanRequest) func(f hiddenFixture) error {
		return func(f hiddenFixture) error {
			req.LibraryID = undoScopeLibrary
			for i := range req.Renames {
				req.Renames[i].Path = f.path(req.Renames[i].Path)
			}
			for i := range req.Paths {
				req.Paths[i] = f.path(req.Paths[i])
			}
			if req.DestinationFolder != "" {
				req.DestinationFolder = f.path(req.DestinationFolder)
			}
			plan, err := f.st.FilePlanPreview(context.Background(), req, nil, f.filter)
			if err != nil {
				return err
			}
			for _, action := range plan.Actions {
				if slices.Contains(action.Companions, f.path("Both/both.srt")) {
					return fmt.Errorf("the preview takes %v", action.Companions)
				}
			}
			req.ExpectedPlanHash = plan.PlanHash
			_, _, err = f.st.FilePlanApply(context.Background(), req, nil, f.filter, time.Now())
			return err
		}
	}
	for name, change := range map[string]func(f hiddenFixture) error{
		"rename plan": run(FilePlanRequest{Kind: FilePlanRename, Renames: []ManagedPathRename{{Path: "Both/both.mp4", Name: "x.mp4"}}}),
		"trash plan":  run(FilePlanRequest{Kind: FilePlanTrash, Paths: []string{"Both/both.mp4"}}),
		"organize":    run(organizeRequest("New/{title}.{ext}", OrganizeCollisionFail)),
		"move plan":   run(FilePlanRequest{Kind: FilePlanMove, Paths: []string{"Both/both.mp4"}, DestinationFolder: "Dest"}),
		"move": func(f hiddenFixture) error {
			paths, dest := []string{f.path("Both/both.mp4")}, f.path("Dest")
			preview, err := f.st.PreviewManagedMediaMove(context.Background(), undoScopeLibrary, paths, "", dest, f.filter)
			if err == nil && preview.SidecarCount != 0 {
				return fmt.Errorf("preview = %+v, want no sidecar", preview)
			}
			if err != nil {
				return err
			}
			_, err = f.st.ExecuteManagedMediaMove(context.Background(), undoScopeLibrary, paths, "", dest, f.filter, time.Now())
			return err
		},
		"rename": func(f hiddenFixture) error {
			_, err := f.st.RenameManagedPath(context.Background(), undoScopeLibrary, f.path("Both/both.mp4"), "x.mp4", f.filter)
			return err
		},
		"move path": func(f hiddenFixture) error {
			_, err := f.st.MoveManagedPath(context.Background(), undoScopeLibrary, f.path("Both/both.mp4"), f.path("Dest"), f.filter)
			return err
		},
		"batch rename": func(f hiddenFixture) error {
			_, err := f.st.BatchRenameManagedPaths(context.Background(), undoScopeLibrary,
				[]ManagedPathRename{{Path: f.path("Both/both.mp4"), Name: "x.mp4"}}, f.filter, time.Now())
			return err
		},
		"delete": func(f hiddenFixture) error {
			_, err := f.st.DeleteManagedPath(context.Background(), undoScopeLibrary, f.path("Both/both.mp4"), f.filter, time.Now())
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := companionFixture(t)
			writeScopeOK(t, change(f))
			files := filesByName(t, f.root)
			if _, ok := files["Both/both.mp4"]; ok {
				t.Fatal("the item the caller sees did not go")
			}
			if files["Both/both.srt"] == "" || files["Both/both.mkv"] == "" {
				t.Fatalf("files = %v, want the hidden item and its captions in place", files)
			}
		})
	}
}

// A restriction also covers what was trashed before it, by the entry's ID or by
// the batch that trashed it.
func TestRestoreRefusesHiddenMedia(t *testing.T) {
	for _, name := range []string{"Kept/two.mp4", "Kept", "Kept/two.srt", "Both/both.srt"} {
		t.Run(name, func(t *testing.T) {
			f := companionFixture(t)
			all, ctx := filesByName(t, f.root), t.Context()
			trash, err := f.st.DeleteManagedPath(ctx, undoScopeLibrary, f.path(name), everyLibrary, time.Now())
			writeScopeOK(t, err)
			_, err = f.st.RestoreManagedPath(ctx, undoScopeLibrary, trash.TrashID, f.filter, time.Now())
			_, unknown := f.st.RestoreManagedPath(ctx, undoScopeLibrary, strings.Repeat("0", managedTrashIDLen), f.filter, time.Now())
			if !errors.Is(err, errManagedTrashEntryNotFound) || !errors.Is(unknown, err) {
				t.Errorf("restore = %v, want %v as for an unknown one", err, unknown)
			}
			_, err = f.st.RestoreManagedPath(ctx, undoScopeLibrary, trash.TrashID, everyLibrary, time.Now())
			writeScopeOK(t, err)

			req := FilePlanRequest{LibraryID: undoScopeLibrary, Kind: FilePlanTrash, Paths: []string{f.path(name)}}
			batch, err := applyPlan(f.st, req, nil, previewPlan(t, f.st, req, nil))
			writeScopeOK(t, err)
			if _, err := f.st.UndoBatch(ctx, batch.ID, f.filter, time.Now()); !errors.Is(err, errUndoTargetHidden) {
				t.Errorf("undo = %v, want %v", err, errUndoTargetHidden)
			}
			undoPlan(t, f.st, batch)
			if after := filesByName(t, f.root); !maps.Equal(after, all) {
				t.Errorf("files = %v, want %v", after, all)
			}
		})
	}
	f := companionFixture(t)
	trash, err := f.st.DeleteManagedPath(t.Context(), undoScopeLibrary, f.path("Seen/one.mp4"), f.filter, time.Now())
	writeScopeOK(t, err)
	_, err = f.st.RestoreManagedPath(t.Context(), undoScopeLibrary, trash.TrashID, f.filter, time.Now())
	writeScopeOK(t, err)
}

func TestItemRestoreRefusesHiddenMedia(t *testing.T) {
	f := newHiddenFixture(t, ".mp4", nil)
	for _, id := range []MediaID{f.shown, f.hidden} {
		writeScopeOK(t, f.st.TrashMedia(t.Context(), id, everyLibrary))
	}
	if err := f.st.RestoreMedia(t.Context(), f.hidden, f.filter); err == nil || err.Error() != "media not found" {
		t.Errorf("restore of a hidden item = %v, want not found", err)
	}
	writeScopeOK(t, f.st.RestoreMedia(t.Context(), f.shown, f.filter))
	writeScopeOK(t, f.st.RestoreMedia(t.Context(), f.hidden, everyLibrary))
}

func TestConversionRefusesHiddenMedia(t *testing.T) {
	f := newHiddenFixture(t, ".mp4", nil)
	if _, _, _, err := f.st.ResolveManagedMediaFile(t.Context(), undoScopeLibrary, f.path("Kept/two.mp4"), f.filter); !errors.Is(err, errPlaneMediaNotFound) {
		t.Errorf("source = %v, want %v", err, errPlaneMediaNotFound)
	}
	_, _, id, err := f.st.ResolveManagedMediaFile(t.Context(), undoScopeLibrary, f.path("Seen/one.mp4"), f.filter)
	writeScopeOK(t, err)
	if id != f.shown {
		t.Errorf("source = %s, want %s", id, f.shown)
	}
}

// The list of batches says no more than an undo would: hidden items are not
// counted, and a batch with one cannot be undone.
func TestRecentBatchesLeaveOutHiddenItems(t *testing.T) {
	for name, tc := range map[string]struct {
		paths []string
		count int // of what the caller may know
	}{
		"both":           {[]string{"Seen/one.mp4", "Kept/two.mp4"}, 1},
		"hidden":         {[]string{"Kept/two.mp4"}, 0},
		"its companion":  {[]string{"Kept/two.srt"}, 0},
		"visible":        {[]string{"Seen/one.mp4", "Kept/notes.txt"}, 2},
		"a folder of it": {[]string{"Kept"}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			f := companionFixture(t)
			req := FilePlanRequest{LibraryID: undoScopeLibrary, Kind: FilePlanTrash}
			for _, path := range tc.paths {
				req.Paths = append(req.Paths, f.path(path))
			}
			batch, err := applyPlan(f.st, req, nil, previewPlan(t, f.st, req, nil))
			writeScopeOK(t, err)
			for _, library := range []LibraryID{undoScopeLibrary, ""} {
				all, err := f.st.RecentBatches(t.Context(), library, 10, everyLibrary)
				writeScopeOK(t, err)
				if len(all) != 1 || all[0].ItemCount != len(tc.paths) || !all[0].CanUndo {
					t.Errorf("batches for an unrestricted caller = %+v", all)
				}
				recent, err := f.st.RecentBatches(t.Context(), library, 10, f.filter)
				writeScopeOK(t, err)
				if tc.count == 0 {
					if len(recent) != 0 {
						t.Errorf("batches = %+v, want none", recent)
					}
					continue
				}
				if len(recent) != 1 || recent[0].ItemCount != tc.count || recent[0].CanUndo != (tc.count == len(tc.paths)) {
					t.Errorf("batches = %+v, want one of %d items", recent, tc.count)
				}
			}
			if _, err := f.st.UndoBatch(t.Context(), batch.ID, f.filter, time.Now()); (err == nil) != (tc.count == len(tc.paths)) {
				t.Errorf("undo = %v, unlike what the list says", err)
			}
		})
	}
}

// The items of a bulk edit count by the item, not by a file.
func TestRecentBatchesLeaveOutHiddenItemsOfABulkEdit(t *testing.T) {
	f := newHiddenFixture(t, ".mp4", nil)
	_, err := f.st.BulkEditApply(t.Context(), []MediaID{f.shown, f.hidden}, []MediaField{{Name: "title", Type: EntityFieldText, Text: "New"}}, everyLibrary, time.Now())
	writeScopeOK(t, err)
	recent, err := f.st.RecentBatches(t.Context(), undoScopeLibrary, 10, f.filter)
	writeScopeOK(t, err)
	if len(recent) != 1 || recent[0].ItemCount != 1 || recent[0].CanUndo {
		t.Errorf("batches = %+v, want one of one item that cannot be undone", recent)
	}
}
