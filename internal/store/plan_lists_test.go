package store

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/tagwrite"
	music "github.com/beamfall/plugin-music"
	sdk "github.com/beamfall/plugin-sdk"
)

func listSpec(goesWithFile bool) *sdk.FileManagementSpec {
	return &sdk.FileManagementSpec{StorageBacked: true, CompanionSidecars: []sdk.CompanionSidecarSpec{
		{Kind: "list", MatchMode: "stem-exact", Extensions: []string{"m3u", "cue"}, RenameWithMedia: goesWithFile, RewritePaths: true}}}
}

// listedAlbum is a folder with a, b and c.mp3 and the list a.m3u.
func listedAlbum(t *testing.T, list string) (*Store, string) {
	t.Helper()
	st, root := namingLibrary(t)
	dir := filepath.Join(root, "Album")
	for _, name := range []string{"a", "b", "c"} {
		importFileOnDisk(t, st, "library-local", filepath.Join(dir, name+".mp3"), name, name)
	}
	writeAt(t, filepath.Join(dir, "a.m3u"), list)
	return st, dir
}

func renames(dir string, names ...string) FilePlanRequest {
	req := FilePlanRequest{LibraryID: "library-local", Kind: FilePlanRename}
	for pair := range slices.Chunk(names, 2) {
		req.Renames = append(req.Renames, ManagedPathRename{Path: filepath.Join(dir, pair[0]), Name: pair[len(pair)-1]})
	}
	return req
}

func mustApply(t *testing.T, st *Store, req FilePlanRequest, spec *sdk.FileManagementSpec) BulkOpBatch {
	t.Helper()
	batch, err := applyPlan(st, req, spec, previewPlan(t, st, req, spec))
	if err != nil {
		t.Fatal(err)
	}
	return batch
}

func wantText(t *testing.T, path, want string) {
	t.Helper()
	if got, err := os.ReadFile(path); err != nil || string(got) != want { //nolint:gosec // the test's own file.
		t.Errorf("%s = %q, %v; want %q", filepath.Base(path), got, err, want)
	}
}

const albumList = "#EXTM3U\r\na.mp3\r\n./b.mp3\nc.mp3\n../Else/b.mp3\n"

// A list follows every file of a plan, wherever it ends up itself, and undo
// puts back each byte (CORE-5150).
func TestListsFollowEveryFileOfAPlan(t *testing.T) {
	album := []string{"a.mp3", "x.mp3", "b.mp3", "y.mp3", "c.mp3", "z.mp3"}
	const renamed = "#EXTM3U\r\nx.mp3\r\n./y.mp3\nz.mp3\n../Else/b.mp3\n"
	musicSpec := music.Bundle().FileManagement
	for _, tc := range []struct {
		name  string
		spec  *sdk.FileManagementSpec
		names []string
		skip  []int
		list  string // where the list is afterwards
		want  string
		shown []string // the companions of each row
	}{
		{"list goes with a file", listSpec(true), album, nil, "x.m3u", renamed, []string{"a.m3u", "", ""}},
		{"list stays", listSpec(false), album, nil, "a.m3u", renamed, []string{"a.m3u", "", ""}},
		{"real rules", musicSpec, album, nil, "", renamed, nil},
		{"its own file stays", listSpec(true), album[2:], nil, "a.m3u", "#EXTM3U\r\na.mp3\r\n./y.mp3\nz.mp3\n../Else/b.mp3\n", []string{"a.m3u", ""}},
		{"row left out", listSpec(true), album, []int{1}, "x.m3u", "#EXTM3U\r\nx.mp3\r\n./b.mp3\nz.mp3\n../Else/b.mp3\n", []string{"a.m3u", "", ""}},
		{"row of the list left out", listSpec(true), album, []int{0}, "a.m3u", "#EXTM3U\r\na.mp3\r\n./y.mp3\nz.mp3\n../Else/b.mp3\n", []string{"a.m3u", "", ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, dir := listedAlbum(t, albumList)
			before := filesByName(t, dir)
			req := renames(dir, tc.names...)
			plan := previewPlan(t, st, req, tc.spec)
			if tc.shown != nil {
				var shown []string
				for _, act := range plan.Actions {
					var names []string
					for _, path := range act.Companions {
						names = append(names, filepath.Base(path))
					}
					shown = append(shown, strings.Join(names, " "))
				}
				if !slices.Equal(shown, tc.shown) {
					t.Errorf("the plan shows companions %q, want %q", shown, tc.shown)
				}
			}
			req.ExcludedIndices = tc.skip
			batch, err := applyPlan(st, req, tc.spec, plan)
			if err != nil {
				t.Fatal(err)
			}
			if tc.list == "" {
				for name, text := range filesByName(t, dir) {
					if strings.HasSuffix(name, ".m3u") && text != tc.want {
						t.Errorf("%s = %q, want %q", name, text, tc.want)
					}
				}
			} else {
				wantText(t, filepath.Join(dir, tc.list), tc.want)
			}
			if left := undoPlan(t, st, batch); len(left) != 0 || !maps.Equal(filesByName(t, dir), before) {
				t.Errorf("undo left %v and %q, want %q", left, filesByName(t, dir), before)
			}
		})
	}
}

// A file that moves away on its own is found by the list it leaves behind.
func TestListThatStaysFollowsFilesToAnotherFolder(t *testing.T) {
	st, dir := listedAlbum(t, albumList)
	if err := os.Mkdir(filepath.Join(filepath.Dir(dir), "Dest"), 0o750); err != nil {
		t.Fatal(err)
	}
	req := FilePlanRequest{LibraryID: "library-local", Kind: FilePlanMove, DestinationFolder: filepath.Join(filepath.Dir(dir), "Dest"), Paths: []string{filepath.Join(dir, "b.mp3")}}
	batch := mustApply(t, st, req, listSpec(true))
	wantText(t, filepath.Join(dir, "a.m3u"), "#EXTM3U\r\na.mp3\r\n../Dest/b.mp3\nc.mp3\n../Else/b.mp3\n")
	if left := undoPlan(t, st, batch); len(left) != 0 {
		t.Errorf("undo left %v", left)
	}
	wantText(t, filepath.Join(dir, "a.m3u"), albumList)
}

// A plan that fails after the lists were written leaves nothing changed.
func TestFailedPlanPutsListsBack(t *testing.T) {
	st, dir := listedAlbum(t, albumList)
	before := filesByName(t, dir)
	if _, err := st.catalogW.Exec(`CREATE TRIGGER fail_journal BEFORE INSERT ON op_batch_item WHEN NEW.seq = 2 BEGIN SELECT RAISE(ABORT, 'no'); END`); err != nil {
		t.Fatal(err)
	}
	for _, goesWithFile := range []bool{true, false} {
		req := renames(dir, "a.mp3", "x.mp3", "b.mp3", "y.mp3", "c.mp3", "z.mp3")
		if _, err := applyPlan(st, req, listSpec(goesWithFile), previewPlan(t, st, req, listSpec(goesWithFile))); err == nil {
			t.Fatal("the plan did not fail")
		}
		if got := filesByName(t, dir); !maps.Equal(got, before) {
			t.Errorf("after the failure: %q, want %q", got, before)
		}
	}
}

// An undo that cannot put every file back leaves a list that names each where
// it is, and never drops what was written to the list since.
func TestUndoKeepsListsRight(t *testing.T) {
	names := []string{"a.mp3", "x.mp3", "b.mp3", "y.mp3", "c.mp3", "z.mp3"}
	const partly = "#EXTM3U\r\na.mp3\r\n./y.mp3\nc.mp3\n../Else/b.mp3\n"
	for _, goesWithFile := range []bool{true, false} {
		t.Run(map[bool]string{true: "moved", false: "in place"}[goesWithFile], func(t *testing.T) {
			spec, now := listSpec(goesWithFile), "a.m3u"
			if goesWithFile {
				now = "x.m3u"
			}
			t.Run("one file stays", func(t *testing.T) {
				st, dir := listedAlbum(t, albumList)
				batch := mustApply(t, st, renames(dir, names...), spec)
				writeAt(t, filepath.Join(dir, "b.mp3"), "another file")
				if left := undoPlan(t, st, batch); left["b.mp3"] == "" || len(left) != 1 {
					t.Errorf("undo left %v, want b.mp3", left)
				}
				wantText(t, filepath.Join(dir, "a.m3u"), partly)
			})
			t.Run("the file of the list stays", func(t *testing.T) {
				st, dir := listedAlbum(t, albumList)
				batch := mustApply(t, st, renames(dir, names...), spec)
				writeAt(t, filepath.Join(dir, "a.mp3"), "another file")
				undoPlan(t, st, batch)
				wantText(t, filepath.Join(dir, now), "#EXTM3U\r\nx.mp3\r\n./b.mp3\nc.mp3\n../Else/b.mp3\n")
			})
			t.Run("the list changed", func(t *testing.T) {
				st, dir := listedAlbum(t, albumList)
				batch := mustApply(t, st, renames(dir, names...), spec)
				text, err := os.ReadFile(filepath.Join(dir, now)) //nolint:gosec // the test's own file.
				if err != nil {
					t.Fatal(err)
				}
				writeAt(t, filepath.Join(dir, now), string(text)+"mine.mp3\n")
				if left := undoPlan(t, st, batch); len(left) != 0 {
					t.Errorf("undo left %v", left)
				}
				wantText(t, filepath.Join(dir, "a.m3u"), albumList+"mine.mp3\n")
			})
			t.Run("older batch first", func(t *testing.T) {
				st, dir := listedAlbum(t, albumList)
				first := mustApply(t, st, renames(dir, "b.mp3", "y.mp3"), spec)
				second := mustApply(t, st, renames(dir, "c.mp3", "z.mp3"), spec)
				undoPlan(t, st, first)
				wantText(t, filepath.Join(dir, "a.m3u"), "#EXTM3U\r\na.mp3\r\n./b.mp3\nz.mp3\n../Else/b.mp3\n")
				undoPlan(t, st, second)
				wantText(t, filepath.Join(dir, "a.m3u"), albumList)
			})
		})
	}
}

// A list that cannot hold a new name stays as it is, and the plan says so. The
// files are renamed all the same (CORE-5150).
func TestPlanReportsAListItCannotRewrite(t *testing.T) {
	const legacy = "#EXTINF:1,\xe9t\xe9\na.mp3\nb.mp3\nc.mp3\n"
	st, dir := listedAlbum(t, legacy)
	req := renames(dir, "b.mp3", "th\u00e9.mp3", "c.mp3", "z.mp3")
	plan := previewPlan(t, st, req, listSpec(true))
	last := plan.Actions[len(plan.Actions)-1]
	if len(plan.Actions) != 3 || last.Op != fileOpSkip || last.SourcePath != filepath.Join(dir, "a.m3u") || last.ConflictMsg != listStaleReason+"b.mp3" || plan.HasConflicts {
		t.Fatalf("plan = %+v, want a row for the list", plan.Actions)
	}
	batch, err := applyPlan(st, req, listSpec(true), plan)
	if err != nil {
		t.Fatal(err)
	}
	wantText(t, filepath.Join(dir, "a.m3u"), "#EXTINF:1,\xe9t\xe9\na.mp3\nb.mp3\nz.mp3\n")
	if left := undoPlan(t, st, batch); len(left) != 0 {
		t.Errorf("undo left %v", left)
	}
	wantText(t, filepath.Join(dir, "a.m3u"), legacy)
}

// A list that stays in place cannot stop a rename, and one that goes along can.
func TestListThatCannotBeWritten(t *testing.T) {
	st, dir := listedAlbum(t, albumList)
	other, err := os.Lstat(filepath.Join(dir, "b.mp3"))
	if err != nil {
		t.Fatal(err)
	}
	list := filepath.Join(dir, "a.m3u")
	plan := FilePlan{LibraryID: "library-local", lists: []planList{{path: list, info: other}}}
	moved := newMovedFiles()
	moved.add(filepath.Join(dir, "b.mp3"), filepath.Join(dir, "y.mp3"), false, nil)
	var journal tagwrite.Journal
	rewrites, left, err := rewriteListsLocked(context.Background(), st.catalogR, plan, "library-local", moved, &journal)
	if err != nil || len(rewrites) != 0 || len(left) != 1 || !left[0].Skipped || !strings.HasPrefix(left[0].Error, listUnwritReason) {
		t.Errorf("got %v, %+v, %v; want the list reported", rewrites, left, err)
	}
	moved.files[list] = filepath.Join(dir, "gone.m3u")
	if _, _, err := rewriteListsLocked(context.Background(), st.catalogR, plan, "library-local", moved, &journal); err == nil {
		t.Error("a list that moved and cannot be written did not stop the plan")
	}
	wantText(t, list, albumList)
}

// Names that files of one plan pass on are a conflict, so no list can mix them up.
func TestRenameOntoAFileOfThePlanIsAConflict(t *testing.T) {
	st, dir := listedAlbum(t, albumList)
	for _, names := range [][]string{{"a.mp3", "b.mp3", "b.mp3", "a.mp3"}, {"b.mp3", "d.mp3", "a.mp3", "b.mp3"}} {
		if plan := previewPlan(t, st, renames(dir, names...), listSpec(true)); !plan.HasConflicts {
			t.Errorf("%q made no conflict: %+v", names, plan.Actions)
		}
	}
}
