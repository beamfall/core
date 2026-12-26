package store

import (
	"context"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/beamfall/plugin-sdk"
)

var everyLibrary = LibraryFilter{AllLibraries: true}

func addLibrary(t *testing.T, st *Store, name string, roots ...string) LibraryID {
	t.Helper()
	for _, root := range roots {
		if err := os.MkdirAll(root, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	lib, err := st.CreateLibraryWithRoots(context.Background(), name, true, "", "profile-default", roots, "")
	if err != nil {
		t.Fatal(err)
	}
	return lib.ID
}

func importParts(t *testing.T, st *Store, title string, paths ...string) MediaID {
	t.Helper()
	var parts []ImportMediaFilePart
	for i, path := range paths {
		writeAt(t, path, title+" part "+filepath.Base(path))
		parts = append(parts, ImportMediaFilePart{SourceOrdinal: i + 1, File: ImportMediaFile{
			LibraryID: "library-local", Path: path, Title: title, Container: "mp4", Codec: "h264",
			Class: MediaClassVideo, ContentFingerprint: HashMediaFilePath(path), OSHash: path}})
	}
	media, _, err := st.ImportMediaFileParts(context.Background(), parts)
	if err != nil {
		t.Fatal(err)
	}
	return media.ID
}

// undoPlan undoes batch and returns why each file it left stayed, by name.
func undoPlan(t *testing.T, st *Store, batch BulkOpBatch) map[string]string {
	t.Helper()
	undone, err := st.UndoBatch(context.Background(), batch.ID, everyLibrary, time.Unix(1700000060, 0))
	if err != nil {
		t.Fatalf("undo: %v", err)
	}
	left := map[string]string{}
	for _, problem := range undone.NotRestored {
		left[filepath.Base(problem.Path)] = problem.Reason
	}
	return left
}

func catalogPaths(t *testing.T, st *Store) []string {
	t.Helper()
	files, err := st.MediaFilesForLibrary(context.Background(), "library-local")
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, file := range files {
		if file.MissingAt.IsZero() {
			paths = append(paths, file.Path)
		}
	}
	slices.Sort(paths)
	return paths
}

// tree maps every file under root to its content, the trash included.
func tree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	if err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			out[strings.TrimPrefix(path, root+"/")], err = os.Readlink(path)
			return err
		}
		raw, err := os.ReadFile(path) //nolint:gosec // the test walks its own temporary folder.
		out[strings.TrimPrefix(path, root+"/")] = string(raw)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// A name never places a file outside the Library root it lies in: not in a
// Library nested below it, not in the trash, not through a link (CORE-5042).
func TestOrganizeStaysInItsRoot(t *testing.T) {
	for _, tc := range []struct {
		name, title, template, reason string
		prepare                       func(t *testing.T, st *Store, root, outside string)
	}{
		{"nested library", "A", "Inner/{title}.{ext}", "another Library", func(t *testing.T, st *Store, root, _ string) {
			addLibrary(t, st, "Inner", filepath.Join(root, "Inner"))
			writeAt(t, filepath.Join(root, "Inner", "A.mp4"), "theirs")
		}},
		{"nested library below", "A", "Inner/Deep/{title}.{ext}", "another Library", func(t *testing.T, st *Store, root, _ string) {
			addLibrary(t, st, "Inner", filepath.Join(root, "Inner"))
		}},
		{"nested library through a link", "A", "Out/{title}.{ext}", "another Library", func(t *testing.T, st *Store, root, _ string) {
			addLibrary(t, st, "Inner", filepath.Join(root, "Inner"))
			if err := os.Symlink(filepath.Join(root, "Inner"), filepath.Join(root, "Out")); err != nil {
				t.Fatal(err)
			}
		}},
		{"nested library offline", "A", "Inner/{title}.{ext}", "another Library", func(t *testing.T, st *Store, root, _ string) {
			addLibrary(t, st, "Inner", filepath.Join(root, "Inner"))
			if err := os.Remove(filepath.Join(root, "Inner")); err != nil {
				t.Fatal(err)
			}
		}},
		{"trash", managedFileTrashDir, "{title}/{title}.{ext}", "trash", nil},
		{"trash in another case", ".Beamfall-Trash", "{title}/a.{ext}", "trash", nil},
		{"link out of the root", "A", "Out/{title}.{ext}", "outside", func(t *testing.T, _ *Store, root, outside string) {
			writeAt(t, filepath.Join(outside, "A.mp4"), "theirs")
			if err := os.Symlink(outside, filepath.Join(root, "Out")); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, root := namingLibrary(t)
			outside, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			importFileOnDisk(t, st, "library-local", filepath.Join(root, "in", "x.mp4"), tc.title, "a")
			importFileOnDisk(t, st, "library-local", filepath.Join(root, "in", "y.mp4"), tc.title, "b")
			if tc.prepare != nil {
				tc.prepare(t, st, root, outside)
			}
			before, beforeOut := tree(t, root), tree(t, outside)
			req := organizeRequest(tc.template, OrganizeCollisionTrashExisting)
			plan := previewPlan(t, st, req, companionSpec())
			if len(plan.Actions) != 2 {
				t.Fatalf("plan = %+v, want both files listed", plan.Actions)
			}
			for _, act := range plan.Actions {
				if !act.Conflict || act.TrashExisting || !strings.Contains(act.ConflictMsg, tc.reason) {
					t.Errorf("%s -> %s: conflict %v %q, trash %v; want it refused for %q", act.SourcePath, act.TargetPath, act.Conflict, act.ConflictMsg, act.TrashExisting, tc.reason)
				}
			}
			if _, err := applyPlan(st, req, companionSpec(), plan); err == nil {
				t.Error("apply ran a plan with refused rows")
			}
			_, _ = st.OrganizeApplyWithOptions(context.Background(), "library-local",
				OrganizeOptions{Template: tc.template, CollisionPolicy: OrganizeCollisionTrashExisting}, everyLibrary, time.Unix(1700000000, 0))
			if got := tree(t, root); !maps.Equal(got, before) {
				t.Errorf("files = %q, want %q", got, before)
			}
			if got := tree(t, outside); !maps.Equal(got, beforeOut) {
				t.Errorf("outside files = %q, want %q", got, beforeOut)
			}
		})
	}
}

// Rename, move and trash refuse to act on a Library nested in this one, and on
// a folder that holds one.
func TestFilePlanLeavesANestedLibraryAlone(t *testing.T) {
	st, root := namingLibrary(t)
	addLibrary(t, st, "Inner", filepath.Join(root, "Group", "Inner"))
	theirs := filepath.Join(root, "Group", "Inner", "A.mp4")
	writeAt(t, theirs, "theirs")
	writeAt(t, filepath.Join(root, "mine.mp4"), "mine")
	if err := os.Mkdir(filepath.Join(root, "Dest"), 0o750); err != nil {
		t.Fatal(err)
	}
	before := tree(t, root)
	group := filepath.Join(root, "Group")
	for name, req := range map[string]FilePlanRequest{
		"rename file":   {Kind: FilePlanRename, Renames: []ManagedPathRename{{Path: theirs, Name: "B.mp4"}}},
		"rename folder": {Kind: FilePlanRename, Renames: []ManagedPathRename{{Path: group, Name: "Other"}}},
		"rename root":   {Kind: FilePlanRename, Renames: []ManagedPathRename{{Path: filepath.Dir(theirs), Name: "Other"}}},
		"trash file":    {Kind: FilePlanTrash, Paths: []string{theirs}},
		"trash folder":  {Kind: FilePlanTrash, Paths: []string{group}},
		"move out":      {Kind: FilePlanMove, Paths: []string{theirs}, DestinationFolder: filepath.Join(root, "Dest")},
		"move folder":   {Kind: FilePlanMove, Paths: []string{group}, DestinationFolder: filepath.Join(root, "Dest")},
		"move in":       {Kind: FilePlanMove, Paths: []string{filepath.Join(root, "mine.mp4")}, DestinationFolder: filepath.Dir(theirs)},
	} {
		t.Run(name, func(t *testing.T) {
			req.LibraryID = "library-local"
			plan, err := st.FilePlanPreview(context.Background(), req, nil, everyLibrary)
			if err == nil {
				t.Errorf("plan = %+v, want it refused", plan.Actions)
			} else if !strings.Contains(err.Error(), "ibrary") {
				t.Errorf("refused with %q", err)
			}
		})
	}
	if _, err := st.DeleteManagedPath(context.Background(), "library-local", group, everyLibrary, time.Unix(1700000000, 0)); err == nil {
		t.Error("delete took a folder that holds another Library")
	}
	if _, err := st.RenameManagedPath(context.Background(), "library-local", group, "Other", everyLibrary); err == nil {
		t.Error("rename took a folder that holds another Library")
	}
	if got := tree(t, root); !maps.Equal(got, before) {
		t.Errorf("files = %q, want %q", got, before)
	}
}

// A root saved through a link is the root it links to. Files under it stay
// there, whichever way the plan spells it (CORE-5042).
func TestOrganizeKnowsALinkedRoot(t *testing.T) {
	st, first := namingLibrary(t)
	real, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(filepath.Dir(first), "zz-link")
	if err := os.Symlink(real, linked); err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(context.Background(), "library-local", []string{first, linked}); err != nil {
		t.Fatal(err)
	}
	importFileOnDisk(t, st, "library-local", filepath.Join(linked, "Named.mp4"), "Named", "a")
	importFileOnDisk(t, st, "library-local", filepath.Join(linked, "x.mp4"), "Other", "b")
	writeAt(t, filepath.Join(real, "Other.mp4"), "in the way")
	req := organizeRequest("{title}.{ext}", OrganizeCollisionTrashExisting)
	plan := previewPlan(t, st, req, nil)
	if len(plan.Actions) != 1 || plan.Actions[0].TargetPath != filepath.Join(linked, "Other.mp4") || plan.Actions[0].Conflict {
		t.Fatalf("plan = %+v, want only x.mp4 renamed in its own root", plan.Actions)
	}
	batch, err := applyPlan(st, req, nil, plan)
	if err != nil {
		t.Fatal(err)
	}
	if got := filesByName(t, real); !maps.Equal(got, map[string]string{"Named.mp4": "Named bytes", "Other.mp4": "Other bytes"}) || len(tree(t, first)) != 0 {
		t.Errorf("files = %q, first root %q", got, tree(t, first))
	}
	if left := undoPlan(t, st, batch); len(left) != 0 {
		t.Errorf("undo left %v", left)
	}
	if got := filesByName(t, real); !maps.Equal(got, map[string]string{"Named.mp4": "Named bytes", "Other.mp4": "in the way", "x.mp4": "Other bytes"}) {
		t.Errorf("after undo files = %q", got)
	}

	for _, target := range []string{linked, real} { // either spelling names the root
		req.Organize.TargetRoot, req.Organize.KeepCurrentRoot = target, false
		if plan := previewPlan(t, st, req, nil); len(plan.Actions) != 1 || plan.Actions[0].TargetPath != filepath.Join(linked, "Other.mp4") {
			t.Errorf("target root %s: plan = %+v", target, plan.Actions)
		}
	}
	// A file whose root cannot be told stays where it is.
	if err := st.SetLibraryRoots(context.Background(), "library-local", []string{first}); err != nil {
		t.Fatal(err)
	}
	req.Organize.TargetRoot, req.Organize.KeepCurrentRoot = "", true
	for _, act := range previewPlan(t, st, req, nil).Actions {
		if act.Op != fileOpSkip || act.ConflictMsg == "" {
			t.Errorf("planned %+v for a file outside every root", act)
		}
	}
}

// Rename, move and trash keep the catalog right under a root saved through a
// link, and take the file's companions.
func TestFilePlanUnderALinkedRoot(t *testing.T) {
	for _, kind := range []FilePlanKind{FilePlanRename, FilePlanMove, FilePlanTrash} {
		for _, viaFolder := range []bool{false, true} {
			t.Run(string(kind)+map[bool]string{true: " folder"}[viaFolder], func(t *testing.T) {
				st, _ := namingLibrary(t)
				real, err := filepath.EvalSymlinks(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				linked := filepath.Join(filepath.Dir(real), "zz-link")
				if err := os.Symlink(real, linked); err != nil {
					t.Fatal(err)
				}
				if err := st.SetLibraryRoots(context.Background(), "library-local", []string{linked}); err != nil {
					t.Fatal(err)
				}
				source := filepath.Join(linked, "in", "a.mp4")
				importFileOnDisk(t, st, "library-local", source, "A", "a")
				writeAt(t, filepath.Join(linked, "in", "a.srt"), "words")
				if err := os.Mkdir(filepath.Join(linked, "Dest"), 0o750); err != nil {
					t.Fatal(err)
				}
				path, name, moved := source, "b.mp4", map[FilePlanKind]string{FilePlanRename: "in/b.mp4", FilePlanMove: "Dest/a.mp4"}[kind]
				if viaFolder {
					path, name, moved = filepath.Join(linked, "in"), "on", map[FilePlanKind]string{FilePlanRename: "on/a.mp4", FilePlanMove: "Dest/in/a.mp4"}[kind]
				}
				req := FilePlanRequest{LibraryID: "library-local", Kind: kind, Paths: []string{path},
					Renames: []ManagedPathRename{{Path: path, Name: name}}, DestinationFolder: filepath.Join(linked, "Dest")}
				before := tree(t, real)
				batch, err := applyPlan(st, req, nil, previewPlan(t, st, req, nil))
				if err != nil {
					t.Fatal(err)
				}
				var want []string
				if moved != "" {
					want = []string{filepath.Join(linked, moved)}
				}
				if got := catalogPaths(t, st); !slices.Equal(got, want) {
					t.Errorf("cataloged at %q, want %q", got, want)
				}
				if got := filesByName(t, real); got["in/a.srt"] != "" {
					t.Errorf("the companion stayed: %q", got)
				}
				if left := undoPlan(t, st, batch); len(left) != 0 {
					t.Errorf("undo left %v", left)
				}
				if got := tree(t, real); !maps.Equal(got, before) {
					t.Errorf("after undo files = %q, want %q", got, before)
				}
				if got := catalogPaths(t, st); !slices.Equal(got, []string{source}) {
					t.Errorf("after undo cataloged at %q", got)
				}
			})
		}
	}
}

// Undo restores what is still there and names the rest (CORE-5042).
func TestUndoRestoresWhatIsLeft(t *testing.T) {
	spec := companionSpec()
	organized := func(t *testing.T) (*Store, string, BulkOpBatch) {
		st, root := namingLibrary(t)
		for _, name := range []string{"a", "b"} {
			importFileOnDisk(t, st, "library-local", filepath.Join(root, "in", name+".mp4"), "New "+name, name)
			writeAt(t, filepath.Join(root, "in", name+".srt"), name+" words")
		}
		writeAt(t, filepath.Join(root, "New b.mp4"), "replaced")
		req := organizeRequest("{title}.{ext}", OrganizeCollisionTrashExisting)
		batch, err := applyPlan(st, req, spec, previewPlan(t, st, req, spec))
		if err != nil {
			t.Fatal(err)
		}
		return st, root, batch
	}
	whole := map[string]string{"in/a.mp4": "New a bytes", "in/a.srt": "a words", "in/b.mp4": "New b bytes", "in/b.srt": "b words", "New b.mp4": "replaced"}
	without := func(names ...string) map[string]string {
		out := maps.Clone(whole)
		for _, name := range names {
			delete(out, name)
		}
		return out
	}
	for _, tc := range []struct {
		name   string
		change func(root string) error
		want   map[string]string
		left   []string
	}{
		{"nothing missing", func(string) error { return nil }, whole, nil},
		{"file missing", func(root string) error { return os.Remove(filepath.Join(root, "New a.mp4")) }, without("in/a.mp4"), []string{"a.mp4"}},      //nolint:gosec // G703: a path under the test's own TempDir
		{"companion missing", func(root string) error { return os.Remove(filepath.Join(root, "New a.srt")) }, without("in/a.srt"), []string{"a.srt"}}, //nolint:gosec // G703: a path under the test's own TempDir
		{"old name taken", func(root string) error {
			return os.WriteFile(filepath.Join(root, "in", "a.srt"), []byte("other"), 0o600) //nolint:gosec // G703: a path under the test's own TempDir
		}, map[string]string{"in/a.mp4": "New a bytes", "New a.srt": "a words", "in/a.srt": "other", "in/b.mp4": "New b bytes", "in/b.srt": "b words", "New b.mp4": "replaced"}, []string{"a.srt"}},
		{"replaced file missing", func(root string) error {
			entries, err := filepath.Glob(filepath.Join(managedTrashRoot(root), "*", managedTrashEntryName))
			if err != nil || len(entries) != 1 {
				return fs.ErrInvalid
			}
			return os.Remove(entries[0])
		}, without("New b.mp4"), []string{"New b.mp4"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, root, batch := organized(t)
			if err := tc.change(root); err != nil {
				t.Fatal(err)
			}
			left := undoPlan(t, st, batch)
			if got := slices.Sorted(maps.Keys(left)); !slices.Equal(got, tc.left) {
				t.Errorf("reported %q, want %q", left, tc.left)
			}
			for name, reason := range left {
				if reason == "" {
					t.Errorf("no reason for %s", name)
				}
			}
			if got := filesByName(t, root); !maps.Equal(got, tc.want) {
				t.Errorf("files = %q, want %q", got, tc.want)
			}
		})
	}
	t.Run("everything missing", func(t *testing.T) {
		st, root, batch := organized(t)
		if err := os.Rename(root, root+"-gone"); err != nil {
			t.Fatal(err)
		}
		if _, err := st.UndoBatch(context.Background(), batch.ID, everyLibrary, time.Unix(1700000060, 0)); err == nil {
			t.Error("the undo was used up while the Library root was away")
		}
		if err := os.Rename(root+"-gone", root); err != nil {
			t.Fatal(err)
		}
		if left := undoPlan(t, st, batch); len(left) != 0 || !maps.Equal(filesByName(t, root), whole) {
			t.Errorf("after the root came back: left %v, files %q", left, filesByName(t, root))
		}
	})
	t.Run("original folder links out", func(t *testing.T) {
		st, root, batch := organized(t)
		outside := t.TempDir()
		if err := os.RemoveAll(filepath.Join(root, "in")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(root, "in")); err != nil {
			t.Fatal(err)
		}
		left := undoPlan(t, st, batch)
		if !strings.Contains(left["a.mp4"], "outside") || !strings.Contains(left["b.mp4"], "outside") || left["b.srt"] == "" {
			t.Errorf("undo reported %q, want what could not go back", left)
		}
		if got, want := catalogPaths(t, st), []string{filepath.Join(root, "New a.mp4"), filepath.Join(root, "New b.mp4")}; !slices.Equal(got, want) {
			t.Errorf("cataloged at %q, want %q", got, want)
		}
		if got := tree(t, outside); len(got) != 0 {
			t.Errorf("undo wrote outside the root: %q", got)
		}
	})
}

// A companion whose text named the file is put back as it was, or reported.
func TestUndoReportsACompanionItCannotRewrite(t *testing.T) {
	spec := &sdk.FileManagementSpec{StorageBacked: true, CompanionSidecars: []sdk.CompanionSidecarSpec{
		{Kind: "cue", MatchMode: "stem-exact", Extensions: []string{"cue"}, RenameWithMedia: true, RewritePaths: true}}}
	st, root := namingLibrary(t)
	importFileOnDisk(t, st, "library-local", filepath.Join(root, "a.mp4"), "New", "a")
	const cue = "FILE \"a.mp4\" WAVE\n"
	writeAt(t, filepath.Join(root, "a.cue"), cue)
	req := organizeRequest("{title}.{ext}", OrganizeCollisionFail)
	batch, err := applyPlan(st, req, spec, previewPlan(t, st, req, spec))
	if err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(root, "New.cue")
	if raw, err := os.ReadFile(moved); err != nil || !strings.Contains(string(raw), "New.mp4") { //nolint:gosec // the test's own file.
		t.Fatalf("cue = %q, %v; want it rewritten", raw, err)
	}
	if err := os.Remove(moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "New.mp4"), moved); err != nil { // cannot be written in place
		t.Fatal(err)
	}
	left := undoPlan(t, st, batch)
	if left["a.cue"] == "" {
		t.Errorf("undo reported %v, want a.cue", left)
	}
}

// A list that moves with its file keeps every entry for another file, and undo
// puts back the text it had.
func TestMovedListKeepsOtherEntries(t *testing.T) {
	spec := &sdk.FileManagementSpec{StorageBacked: true, CompanionSidecars: []sdk.CompanionSidecarSpec{
		{Kind: "list", MatchMode: "stem-exact", Extensions: []string{"m3u"}, RenameWithMedia: true, RewritePaths: true}}}
	st, root := namingLibrary(t)
	media := filepath.Join(root, "Old", "a.mp4")
	importFileOnDisk(t, st, "library-local", media, "New", "a")
	list := filepath.Join(root, "Old", "a.m3u")
	const others = "../Other/a.mp4\nhttp://example.com/a.mp4\r\n/elsewhere/a.mp4\n"
	before := others + "../Old/a.mp4\n" + media + "\na.mp4\n"
	writeAt(t, list, before)
	req := organizeRequest("{title}/{title}.{ext}", OrganizeCollisionFail)
	batch, err := applyPlan(st, req, spec, previewPlan(t, st, req, spec))
	if err != nil {
		t.Fatal(err)
	}
	want := others + "New.mp4\n" + filepath.Join(root, "New", "New.mp4") + "\nNew.mp4\n"
	if got, err := os.ReadFile(filepath.Join(root, "New", "New.m3u")); err != nil || string(got) != want { //nolint:gosec // the test's own file.
		t.Errorf("list = %q, %v; want %q", got, err, want)
	}
	if left := undoPlan(t, st, batch); len(left) != 0 {
		t.Errorf("undo left %v", left)
	}
	if got, err := os.ReadFile(list); err != nil || string(got) != before { //nolint:gosec // the test's own file.
		t.Errorf("after undo the list = %q, %v; want %q", got, err, before)
	}
}

// Files that share a companion list it once, and it stays while one of them
// does (CORE-5042).
func TestTrashSharedCompanion(t *testing.T) {
	for _, tc := range []struct {
		name    string
		trash   []string
		exclude string
		want    []string
	}{
		{"both parts", []string{"a.mp4", "b.mp4"}, "", nil},
		{"same part twice", []string{"a.mp4", "a.mp4"}, "", []string{"b.mp4", "group.nfo"}},
		{"one part", []string{"a.mp4"}, "", []string{"b.mp4", "group.nfo"}},
		{"second part left out", []string{"a.mp4", "b.mp4"}, "b.mp4", []string{"b.mp4", "group.nfo"}},
		{"first part left out", []string{"a.mp4", "b.mp4"}, "a.mp4", []string{"a.mp4", "a.srt", "group.nfo"}},
		{"companion asked for too", []string{"a.srt", "a.mp4", "b.mp4", "group.nfo"}, "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := companionSpec()
			st, root := namingLibrary(t)
			importParts(t, st, "Whole", filepath.Join(root, "in", "a.mp4"), filepath.Join(root, "in", "b.mp4"))
			writeAt(t, filepath.Join(root, "in", "group.nfo"), "shared")
			writeAt(t, filepath.Join(root, "in", "a.srt"), "words")
			before := tree(t, root)
			req := FilePlanRequest{LibraryID: "library-local", Kind: FilePlanTrash}
			for _, name := range tc.trash {
				req.Paths = append(req.Paths, filepath.Join(root, "in", name))
			}
			plan := previewPlan(t, st, req, spec)
			for i, act := range plan.Actions {
				if filepath.Base(act.SourcePath) == tc.exclude {
					req.ExcludedIndices = append(req.ExcludedIndices, i)
				}
			}
			batch, err := applyPlan(st, req, spec, plan)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for name := range filesByName(t, root) {
				got = append(got, filepath.Base(name))
			}
			if slices.Sort(got); !slices.Equal(got, tc.want) {
				t.Errorf("kept %q, want %q", got, tc.want)
			}
			if left := undoPlan(t, st, batch); len(left) != 0 || !maps.Equal(tree(t, root), before) {
				t.Errorf("undo left %v, files %q", left, tree(t, root))
			}
		})
	}
}

// A file replaced after the preview was never in it.
func TestFilePlanStopsWhenAFileChanged(t *testing.T) {
	for _, kind := range []FilePlanKind{FilePlanOrganize, FilePlanRename, FilePlanMove, FilePlanTrash} {
		t.Run(string(kind), func(t *testing.T) {
			st, root := namingLibrary(t)
			path := filepath.Join(root, "in", "a.mp4")
			importFileOnDisk(t, st, "library-local", path, "New", "a")
			importFileOnDisk(t, st, "library-local", filepath.Join(root, "in", "c.mp4"), "c", "c")
			if err := os.Mkdir(filepath.Join(root, "Dest"), 0o750); err != nil {
				t.Fatal(err)
			}
			req := FilePlanRequest{LibraryID: "library-local", Kind: kind, Paths: []string{path},
				Renames: []ManagedPathRename{{Path: path, Name: "b.mp4"}}, DestinationFolder: filepath.Join(root, "Dest"),
				Organize: &OrganizeOptions{Template: "{title}.{ext}"}}
			plan := previewPlan(t, st, req, nil)
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			writeAt(t, path, "another file")
			if _, err := applyPlan(st, req, nil, plan); err == nil {
				t.Error("applied to a file the preview did not list")
			}
			if got := filesByName(t, root)["in/a.mp4"]; got != "another file" {
				t.Errorf("in/a.mp4 = %q", got)
			}
		})
	}
}

// KeepCurrentRoot wins over a target root, given with the request or stored in
// the policy of the Library.
func TestOrganizeKeepsTheCurrentRoot(t *testing.T) {
	st, first := namingLibrary(t)
	second, err := filepath.EvalSymlinks(t.TempDir())
	writeScopeOK(t, err)
	writeScopeOK(t, st.SetLibraryRoots(t.Context(), undoScopeLibrary, []string{first, second}))
	importFileOnDisk(t, st, undoScopeLibrary, filepath.Join(second, "a.mp4"), "Named", "")
	for _, keep := range []bool{true, false} {
		want := map[bool]string{true: second, false: first}[keep]
		req := organizeRequest("New/{title}.{ext}", OrganizeCollisionFail)
		req.LibraryID = undoScopeLibrary
		req.Organize.TargetRoot, req.Organize.KeepCurrentRoot = first, keep
		_, err := st.SetLibraryFileManagementPolicy(t.Context(), undoScopeLibrary,
			FileManagementPolicy{CustomTemplate: "New/{title}.{ext}", TargetRoot: first, KeepCurrentRoot: keep}, everyLibrary, time.Now())
		writeScopeOK(t, err)
		stored := FilePlanRequest{LibraryID: undoScopeLibrary, Kind: FilePlanOrganize}
		for name, req := range map[string]FilePlanRequest{"request": req, "policy": stored} {
			plan := previewPlan(t, st, req, nil)
			if len(plan.Actions) != 1 || plan.Actions[0].TargetPath != filepath.Join(want, "New", "Named.mp4") {
				t.Errorf("%s, keep %v: plan = %+v, want the file in %s", name, keep, plan.Actions, want)
			}
		}
	}
	// A request to keep the root is not overruled by the policy.
	plan := previewPlan(t, st, FilePlanRequest{LibraryID: undoScopeLibrary, Kind: FilePlanOrganize, Organize: &OrganizeOptions{KeepCurrentRoot: true}}, nil)
	if len(plan.Actions) != 1 || plan.Actions[0].TargetPath != filepath.Join(second, "New", "Named.mp4") {
		t.Errorf("plan = %+v, want the file kept in its root", plan.Actions)
	}
}
