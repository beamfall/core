package store

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/tagwrite"
	sdk "github.com/beamfall/plugin-sdk"
)

// tagsOffLibrary holds one real file, and an .nfo beside it when sidecar is set.
func tagsOffLibrary(t *testing.T, name string, sidecar bool) (st *Store, path string, req FilePlanRequest, spec *sdk.FileManagementSpec) {
	t.Helper()
	st, root := namingLibrary(t)
	_, err := st.SetLibraryFileManagementPolicy(t.Context(), undoScopeLibrary,
		FileManagementPolicy{TagWritebackMode: TagWritebackManualOnly, SidecarWritebackEnabled: true}, everyLibrary, time.Unix(1700000000, 0))
	writeScopeOK(t, err)
	path = filepath.Join(root, name)
	id := importFileOnDisk(t, st, undoScopeLibrary, path, "Catalog title", "")
	data, err := os.ReadFile(filepath.Join("testdata", "tags-off", name)) //nolint:gosec // a fixture of this repository.
	writeScopeOK(t, err)
	writeAt(t, path, string(data))
	if sidecar {
		writeAt(t, filepath.Join(root, "film.nfo"), "<movie><title>Old</title></movie>")
	}
	spec = &sdk.FileManagementSpec{StorageBacked: true,
		CompanionSidecars: []sdk.CompanionSidecarSpec{{Kind: "metadata", MatchMode: "stem-exact", Extensions: []string{"nfo"}, RenameWithMedia: true}},
		TagWriteback: &sdk.TagWritebackSpec{Formats: []string{"id3v2", "mp4", "mkv", "nfo-sidecar"}, FieldMappings: []sdk.TagFieldMappingSpec{{
			Source: "title", Writable: true,
			FormatKeys: map[string]string{"id3v2": "TIT2", "mp4": "©nam", "mkv": "TITLE", "nfo-sidecar": "title"},
		}}},
	}
	return st, path, FilePlanRequest{LibraryID: undoScopeLibrary, Kind: FilePlanWriteTags, MediaIDs: []MediaID{id}}, spec
}

func TestTagWritesLeaveMediaFilesAlone(t *testing.T) {
	for _, name := range []string{"film.mp3", "film.mp4", "film.mkv"} {
		t.Run(name, func(t *testing.T) {
			st, path, req, spec := tagsOffLibrary(t, name, false)
			root := filepath.Dir(path)
			before := filesByName(t, root)
			unchanged := func() {
				t.Helper()
				if got := filesByName(t, root); len(got) != len(before) || got[name] != before[name] {
					t.Fatalf("%s changed", name)
				}
			}
			if _, err := st.FilePlanPreview(t.Context(), req, spec, everyLibrary); !errors.Is(err, ErrEmbeddedTagWritesOff) {
				t.Fatalf("preview = %v", err)
			}
			// A plan made while the writes were on is refused as well.
			st.AllowEmbeddedTagWritesForTest()
			plan := previewPlan(t, st, req, spec)
			if len(plan.Actions) != 1 {
				t.Fatalf("plan with the writes on = %+v", plan.Actions)
			}
			st.embeddedTagWrites.Store(false)
			if _, err := applyPlan(st, req, spec, plan); !errors.Is(err, ErrEmbeddedTagWritesOff) {
				t.Fatalf("apply = %v", err)
			}
			unchanged()
			// So is the write itself, whatever plan led to it.
			dir, err := os.OpenRoot(root)
			writeScopeOK(t, err)
			defer dir.Close()
			if _, err := st.writeFileTags(t.Context(), path, path, tagwrite.TagWriteRequest{
				Root: dir, RelPath: name, Tags: map[string][]string{"TITLE": {"New"}, "TIT2": {"New"}, "©nam": {"New"}},
			}); !errors.Is(err, ErrEmbeddedTagWritesOff) {
				t.Fatalf("write = %v", err)
			}
			unchanged()
			report, err := st.AuditLibraryDiskHygiene(t.Context(), undoScopeLibrary, spec, everyLibrary)
			writeScopeOK(t, err)
			for _, finding := range report.Findings {
				if finding.Category == HygieneTagDrift {
					t.Fatalf("drift nobody can fix: %+v", finding)
				}
			}

			// The file beside it is still written, and undone.
			st, path, req, spec = tagsOffLibrary(t, name, true)
			root = filepath.Dir(path)
			before = filesByName(t, root)
			plan = previewPlan(t, st, req, spec)
			if len(plan.Actions) != 1 || plan.Actions[0].TargetPath != filepath.Join(root, "film.nfo") {
				t.Fatalf("plan = %+v", plan.Actions)
			}
			batch, err := applyPlan(st, req, spec, plan)
			writeScopeOK(t, err)
			unchanged()
			assertFileContent(t, filepath.Join(root, "film.nfo"), "<movie>\n  <title>Catalog title</title></movie>")
			if left := undoPlan(t, st, batch); len(left) != 0 {
				t.Fatalf("left = %v", left)
			}
			unchanged()
			assertFileContent(t, filepath.Join(root, "film.nfo"), before["film.nfo"])
		})
	}
}

func TestTagWriteTargets(t *testing.T) {
	st := &Store{}
	for _, tc := range []struct {
		media, target string
		refused       bool
	}{
		{"/a/b.jpg", "/a/b.jpg", true},
		{"/a/b.flac", "/a/b.flac", true},
		{"/a/b.dng", "/a/b.dng", true},
		{"/a/b.nfo", "/a/b.nfo", true}, // the media itself, whatever its name
		{"/a/b.mkv", "/a/c.mp4", true},
		{"/a/b.cdg", "/a/b.cdg", true},
		{"/a/b.CR3", "/a/b.CR3", false}, // goes to b.xmp
		{"/a/b.mkv", "/a/b.nfo", false},
		{"/a/b.mp3", "/a/metadata.json", false},
	} {
		if err := st.refuseEmbeddedTagWrite(tc.media, tc.target); (err != nil) != tc.refused {
			t.Errorf("%s for %s: %v", tc.target, tc.media, err)
		}
	}
}

// An earlier test build could write into media files. Its undo would too.
func TestUndoLeavesEmbeddedTagsAsWritten(t *testing.T) {
	t.Run("tags alone", func(t *testing.T) {
		f := newLegacyTags(t, legacyTagFiles[1], "New title", legacyTitle)
		req, _ := f.preview(t, FilePlanWriteTags)
		batch := f.apply(t, req)
		f.st.embeddedTagWrites.Store(false)
		if _, err := f.st.UndoBatch(t.Context(), batch.ID, everyLibrary, f.now); !errors.Is(err, errEmbeddedTagUndoOff) {
			t.Fatalf("undo = %v", err)
		}
		f.wantInFile(t, "New title")
		f.st.AllowEmbeddedTagWritesForTest()
		f.undo(t, batch) // it stayed available
		f.wantInFile(t, legacyTitle)
	})
	t.Run("tags beside a file that is gone", func(t *testing.T) {
		f := newLegacyTags(t, legacyTagFiles[1], "New title", legacyTitle)
		gone := filepath.Join(filepath.Dir(f.path), "zgone.mp3")
		id := importFileOnDisk(t, f.st, "library-local", gone, "New title", "gone")
		data, err := os.ReadFile(f.path)
		writeScopeOK(t, err)
		data = bytes.Replace(data, []byte(legacyArtist), []byte("Someother"), 1)
		writeScopeOK(t, os.WriteFile(gone, data, 0o600)) //nolint:gosec // test temp path.
		req := FilePlanRequest{LibraryID: "library-local", Kind: FilePlanWriteTags, MediaIDs: []MediaID{f.id, id}}
		plan, err := f.st.FilePlanPreview(t.Context(), req, f.spec, everyLibrary)
		writeScopeOK(t, err)
		req.ExpectedPlanHash = plan.PlanHash
		batch := f.apply(t, req)
		if batch.Affected != 2 {
			t.Fatalf("wrote %d files", batch.Affected)
		}
		writeScopeOK(t, os.Remove(gone))
		f.st.embeddedTagWrites.Store(false)
		if undone, err := f.st.UndoBatch(t.Context(), batch.ID, everyLibrary, f.now); !errors.Is(err, errEmbeddedTagUndoOff) {
			t.Fatalf("undo = %+v, %v", undone, err)
		}
		f.st.AllowEmbeddedTagWritesForTest()
		undone := f.undo(t, batch) // it stayed available
		if undone.Affected != 1 || len(undone.NotRestored) != 1 {
			t.Errorf("undo = %+v", undone)
		}
		f.wantInFile(t, legacyTitle)
	})
	t.Run("bulk edit", func(t *testing.T) {
		f := newLegacyTags(t, legacyTagFiles[1], "Old title", legacyTitle)
		batch := joinedEdit(t, &f, "New title")
		f.st.embeddedTagWrites.Store(false)
		undone := f.undo(t, batch)
		if undone.Affected != 1 || len(undone.NotRestored) != 1 || undone.NotRestored[0].Reason != errEmbeddedTagUndoOff.Error() {
			t.Fatalf("undo = %+v", undone)
		}
		if got := editedTitle(t, &f); got != "" {
			t.Fatalf("catalog title = %q", got)
		}
		f.wantInFile(t, "New title")
	})
}
