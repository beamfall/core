package store

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/tagwrite"
)

// hiddenFixture is a Library with one item the caller sees and one above the
// caller's certification ceiling.
type hiddenFixture struct {
	st            *Store
	root          string
	shown, hidden MediaID
	filter        LibraryFilter
}

func newHiddenFixture(t *testing.T, ext string, write func(path string)) hiddenFixture {
	t.Helper()
	st, root := namingLibrary(t)
	st.SetCertificationScales(map[string][]string{writeScopePlugin: {"low", "high"}})
	execWriteScopeSQL(t, st, `UPDATE library SET plugin_id = ? WHERE id = ?`, writeScopePlugin, undoScopeLibrary)
	f := hiddenFixture{st: st, root: root}
	f.shown = importFileOnDisk(t, st, undoScopeLibrary, filepath.Join(root, "Seen", "one"+ext), "One", "")
	f.hidden = importFileOnDisk(t, st, undoScopeLibrary, filepath.Join(root, "Kept", "two"+ext), "Two", "")
	if write != nil {
		write(filepath.Join(root, "Seen", "one"+ext))
		write(filepath.Join(root, "Kept", "two"+ext))
	}
	for id, level := range map[MediaID]string{f.shown: "low", f.hidden: "high"} {
		writeScopeOK(t, st.SetMediaFields(t.Context(), id, []MediaField{{Name: certificationField, Type: EntityFieldText, Text: level}}))
	}
	f.filter = LibraryFilter{AllLibraries: true, Certification: st.CertificationConstraints(
		[]ProfileCertificationCeiling{{PluginID: writeScopePlugin, Ceiling: "low"}})}
	return f
}

func (f hiddenFixture) path(name string) string { return filepath.Join(f.root, name) }

// A caller below a certification ceiling can neither read nor change what it
// hides through file management, whether the request names it or takes in the
// whole Library.
func TestFilePlansLeaveOutHiddenMedia(t *testing.T) {
	spec := tagWriteSpec("id3v2", "TIT2")
	for name, req := range map[string]FilePlanRequest{
		"organize":       organizeRequest("New/{title}.{ext}", OrganizeCollisionFail),
		"write tags":     {Kind: FilePlanWriteTags},
		"read back tags": {Kind: FilePlanReadTags},
	} {
		t.Run(name, func(t *testing.T) {
			f := newHiddenFixture(t, ".mp3", func(path string) { writeID3File(t, path, "Disk "+filepath.Base(path)) })
			f.st.AllowEmbeddedTagWritesForTest()
			_, err := f.st.SetLibraryFileManagementPolicy(t.Context(), undoScopeLibrary,
				FileManagementPolicy{TagWritebackMode: TagWritebackManualOnly}, LibraryFilter{AllLibraries: true}, time.Now())
			writeScopeOK(t, err)
			req.LibraryID = undoScopeLibrary
			for _, ids := range [][]MediaID{nil, {f.shown, f.hidden}} {
				req.MediaIDs = ids
				plan, err := f.st.FilePlanPreview(t.Context(), req, spec, f.filter)
				writeScopeOK(t, err)
				if len(plan.Actions) == 0 {
					t.Fatal("the plan has nothing for the item the caller sees")
				}
				for _, act := range plan.Actions {
					if act.MediaID == f.hidden {
						t.Fatalf("the plan names a hidden item: %+v", act)
					}
				}
			}
			before := filesByName(t, f.root)["Kept/two.mp3"]
			plan, err := f.st.FilePlanPreview(t.Context(), req, spec, f.filter)
			writeScopeOK(t, err)
			req.ExpectedPlanHash = plan.PlanHash
			_, _, err = f.st.FilePlanApply(t.Context(), req, spec, f.filter, time.Now())
			writeScopeOK(t, err)
			if after := filesByName(t, f.root)["Kept/two.mp3"]; after != before {
				t.Fatal("the plan changed the file of a hidden item")
			}
			kept, err := f.st.Media(t.Context(), f.hidden, everyLibrary)
			writeScopeOK(t, err)
			if kept.Title != "Two" {
				t.Fatalf("the plan changed a hidden item: %+v", kept)
			}
		})
	}
}

func TestFilePlansRefuseHiddenPaths(t *testing.T) {
	f := newHiddenFixture(t, ".mp4", nil)
	hidden, folder := f.path("Kept/two.mp4"), f.path("Kept")
	writeAt(t, f.path("Dest/readme.txt"), "x")
	before := filesByName(t, f.root)
	for name, req := range map[string]FilePlanRequest{
		"rename file":   {Kind: FilePlanRename, Renames: []ManagedPathRename{{Path: hidden, Name: "x.mp4"}}},
		"rename folder": {Kind: FilePlanRename, Renames: []ManagedPathRename{{Path: folder, Name: "X"}}},
		"trash file":    {Kind: FilePlanTrash, Paths: []string{hidden}},
		"trash folder":  {Kind: FilePlanTrash, Paths: []string{folder}},
		"move file":     {Kind: FilePlanMove, Paths: []string{hidden}, DestinationFolder: f.path("Dest")},
		"move folder":   {Kind: FilePlanMove, Paths: []string{folder}, DestinationFolder: f.path("Dest")},
	} {
		t.Run(name, func(t *testing.T) {
			req.LibraryID = undoScopeLibrary
			if _, err := f.st.FilePlanPreview(t.Context(), req, nil, f.filter); !errors.Is(err, errPlaneMediaNotFound) {
				t.Fatalf("preview = %v, want %v", err, errPlaneMediaNotFound)
			}
			// A hash made by someone who sees the item does not help.
			req.ExpectedPlanHash = previewPlan(t, f.st, req, nil).PlanHash
			if _, _, err := f.st.FilePlanApply(t.Context(), req, nil, f.filter, time.Now()); !errors.Is(err, errPlaneMediaNotFound) {
				t.Fatalf("apply = %v, want %v", err, errPlaneMediaNotFound)
			}
		})
	}
	ctx, now := t.Context(), time.Now()
	for name, change := range map[string]func() error{
		"rename": func() error {
			_, err := f.st.RenameManagedPath(ctx, undoScopeLibrary, folder, "X", f.filter)
			return err
		},
		"batch rename": func() error {
			_, err := f.st.BatchRenameManagedPaths(ctx, undoScopeLibrary, []ManagedPathRename{{Path: hidden, Name: "x.mp4"}}, f.filter, now)
			return err
		},
		"move": func() error {
			_, err := f.st.MoveManagedPath(ctx, undoScopeLibrary, hidden, f.path("Dest"), f.filter)
			return err
		},
		"move media preview": func() error {
			_, err := f.st.PreviewManagedMediaMove(ctx, undoScopeLibrary, []string{folder}, "", f.path("Dest"), f.filter)
			return err
		},
		"move media": func() error {
			_, err := f.st.ExecuteManagedMediaMove(ctx, undoScopeLibrary, []string{folder}, "", f.path("Dest"), f.filter, now)
			return err
		},
		"delete": func() error {
			_, err := f.st.DeleteManagedPath(ctx, undoScopeLibrary, hidden, f.filter, now)
			return err
		},
	} {
		if err := change(); !errors.Is(err, errPlaneMediaNotFound) {
			t.Errorf("%s = %v, want %v", name, err, errPlaneMediaNotFound)
		}
	}
	if after := filesByName(t, f.root); !maps.Equal(after, before) {
		t.Fatalf("files = %v, want %v", after, before)
	}
}

// Undoing a batch changes the same files the batch did.
func TestUndoRefusesHiddenPaths(t *testing.T) {
	for name, req := range map[string]FilePlanRequest{
		"trash":         {Kind: FilePlanTrash, Paths: []string{"Kept/two.mp3"}},
		"trash folder":  {Kind: FilePlanTrash, Paths: []string{"Kept"}},
		"rename folder": {Kind: FilePlanRename, Renames: []ManagedPathRename{{Path: "Kept", Name: "X"}}},
		"write tags":    {Kind: FilePlanWriteTags},
		"read tags":     {Kind: FilePlanReadTags},
	} {
		t.Run(name, func(t *testing.T) {
			f := newHiddenFixture(t, ".mp3", func(path string) { writeID3File(t, path, "Disk "+filepath.Base(path)) })
			f.st.AllowEmbeddedTagWritesForTest()
			_, err := f.st.SetLibraryFileManagementPolicy(t.Context(), undoScopeLibrary,
				FileManagementPolicy{TagWritebackMode: TagWritebackManualOnly}, everyLibrary, time.Now())
			writeScopeOK(t, err)
			req.LibraryID = undoScopeLibrary
			for i, path := range req.Paths {
				req.Paths[i] = f.path(path)
			}
			for i := range req.Renames {
				req.Renames[i].Path = f.path(req.Renames[i].Path)
			}
			spec := tagWriteSpec("id3v2", "TIT2")
			batch, err := applyPlan(f.st, req, spec, previewPlan(t, f.st, req, spec))
			writeScopeOK(t, err)
			before := filesByName(t, f.root)
			if _, err := f.st.UndoBatch(t.Context(), batch.ID, f.filter, time.Now()); !errors.Is(err, errUndoTargetHidden) {
				t.Errorf("undo = %v, want %v", err, errUndoTargetHidden)
			}
			if after := filesByName(t, f.root); !maps.Equal(after, before) {
				t.Errorf("files = %v, want %v", after, before)
			}
			if left := undoPlan(t, f.st, batch); len(left) != 0 {
				t.Errorf("not restored for who sees the item: %v", left)
			}
		})
	}
}

// The file of a hidden item is never trashed to make room for another.
func TestOrganizeKeepsAHiddenFileInItsWay(t *testing.T) {
	f := newHiddenFixture(t, ".mp4", nil)
	req := organizeRequest("Kept/two.{ext}", OrganizeCollisionTrashExisting)
	plan, err := f.st.FilePlanPreview(t.Context(), req, nil, f.filter)
	writeScopeOK(t, err)
	if len(plan.Actions) != 1 || !plan.Actions[0].Conflict || plan.Actions[0].TrashExisting {
		t.Fatalf("plan = %+v, want one conflict", plan.Actions)
	}
}

func TestParseFilenamesLeavesOutHiddenMedia(t *testing.T) {
	f := newHiddenFixture(t, ".mp4", nil)
	ids := []MediaID{f.shown, f.hidden}
	preview, err := f.st.ParseFilenamesPreview(t.Context(), undoScopeLibrary, ids, "{title}", f.filter)
	writeScopeOK(t, err)
	if len(preview.Rows) != 1 || preview.Rows[0].MediaID != f.shown {
		t.Fatalf("rows = %+v, want only the item the caller sees", preview.Rows)
	}
	_, err = f.st.ParseFilenamesApply(t.Context(), undoScopeLibrary, ids, "{title}", true, nil, f.filter, time.Now())
	writeScopeOK(t, err)
	for id, want := range map[MediaID]string{f.shown: "one", f.hidden: "Two"} {
		media, err := f.st.Media(t.Context(), id, LibraryFilter{AllLibraries: true})
		writeScopeOK(t, err)
		if media.Title != want {
			t.Errorf("title of %s = %q, want %q", id, media.Title, want)
		}
	}
}

func writeID3File(t *testing.T, path, title string) {
	t.Helper()
	data, err := tagwrite.WriteID3(append([]byte{0xff, 0xfb, 0x90, 0}, make([]byte, 400)...), ".mp3",
		map[string][]string{"TIT2": {title}}, nil, tagwrite.WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	writeScopeOK(t, os.WriteFile(path, data, 0o600))
}
