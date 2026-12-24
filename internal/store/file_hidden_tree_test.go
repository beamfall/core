package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/beamfall/plugin-sdk"
)

func mkdirAt(t *testing.T, path string) {
	t.Helper()
	writeScopeOK(t, os.MkdirAll(path, 0o750))
}

// The name of a folder is often the title of what it holds, so no reader names
// one that hidden Media is, was or has a copy in, nor anything else inside it.
func TestFoldersOfHiddenMediaAreNotNamed(t *testing.T) {
	spec := tagWriteSpec("mp4", "©nam")
	spec.HygieneRules = &sdk.DiskHygieneSpec{JunkGlobs: []string{"*.tmp"}, FlagUnmatchedSidecars: true}
	for name, shape := range map[string]struct {
		secret  string
		folders []string // Paths the caller may ask for directly.
		empty   string   // One of them, that an unrestricted audit reports.
		arrange func(t *testing.T, f hiddenFixture)
	}{
		"folders without media in a hidden one": {"Kept", []string{"Kept", "Kept/Empty", "Kept/Extras", "Kept/Extras/Deep"}, "Kept/Empty",
			func(t *testing.T, f hiddenFixture) {
				writeAt(t, f.path("Kept/Extras/junk.tmp"), "text")
				writeAt(t, f.path("Kept/Extras/stray.srt"), "text")
				writeAt(t, f.path("Kept/Extras/Deep/stray.srt"), "text")
				mkdirAt(t, f.path("Kept/Empty"))
			}},
		"the folder of a trashed file": {"Kept", []string{"Kept"}, "Kept",
			func(t *testing.T, f hiddenFixture) {
				_, err := f.st.DeleteManagedPath(t.Context(), undoScopeLibrary, f.path("Kept/two.mp4"), everyLibrary, time.Now())
				writeScopeOK(t, err)
			}},
		"the folder of a trashed file in a deleted folder": {"Kept", []string{"Kept", "Kept/Empty"}, "Kept/Empty",
			func(t *testing.T, f hiddenFixture) {
				execWriteScopeSQL(t, f.st, `UPDATE media_file SET path = ?, missing_at_ms = 1 WHERE media_id = ?`, f.path("Kept/Season/two.mp4"), f.hidden)
				mkdirAt(t, f.path("Kept/Empty"))
			}},
		"the folder of a copy": {"Copies", []string{"Copies", "Copies/Empty"}, "Copies/Empty",
			func(t *testing.T, f hiddenFixture) {
				writeAt(t, f.path("Copies/two.mp4"), "Two bytes")
				writeAt(t, f.path("Copies/junk.tmp"), "text")
				mkdirAt(t, f.path("Copies/Empty"))
				execWriteScopeSQL(t, f.st, `INSERT INTO media_file_copy(path, content_fingerprint, last_seen_at_ms)
					SELECT ?, content_fingerprint, 1 FROM media_file WHERE media_id = ?`, f.path("Copies/two.mp4"), f.hidden)
			}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newHiddenFixture(t, ".mp4", nil)
			_, err := f.st.SetLibraryFileManagementPolicy(t.Context(), undoScopeLibrary, FileManagementPolicy{
				TagWritebackMode: TagWritebackManualOnly, CustomTemplate: "New/{title}.{ext}"}, everyLibrary, time.Now())
			writeScopeOK(t, err)
			mkdirAt(t, f.path("Seen/Empty"))
			mkdirAt(t, f.path("Fresh"))
			shape.arrange(t, f)
			writeScopeOK(t, f.st.RefreshLibraryHealthCache(t.Context(), time.Now()))

			// Every reader of the whole Library, as text.
			readers := map[string]func(filter LibraryFilter) (any, error){
				"audit": func(filter LibraryFilter) (any, error) {
					return f.st.AuditLibraryDiskHygiene(t.Context(), undoScopeLibrary, spec, filter)
				},
				"folder browser": func(filter LibraryFilter) (any, error) {
					return f.st.FolderTree(t.Context(), undoScopeLibrary, "", 3, filter)
				},
				"folder browser from the root": func(filter LibraryFilter) (any, error) {
					return f.st.FolderTree(t.Context(), undoScopeLibrary, f.root, 3, filter)
				},
				"manager tree": func(filter LibraryFilter) (any, error) {
					return f.st.MediaManagerFolderTree(t.Context(), undoScopeLibrary, "", 3, filter)
				},
				"manager tree from the root": func(filter LibraryFilter) (any, error) {
					return f.st.MediaManagerFolderTree(t.Context(), undoScopeLibrary, f.root, 3, filter)
				},
			}
			for _, mode := range []string{"all", "unmatched", "missing-artwork", "tag-drift", "non-standard-paths", "duplicates", "trash"} {
				readers["manager list "+mode] = func(filter LibraryFilter) (any, error) {
					return f.st.MediaManagerItems(t.Context(), filter, MediaManagerItemQuery{LibraryID: undoScopeLibrary, Filter: mode})
				}
			}
			readers["trash"] = func(filter LibraryFilter) (any, error) { return f.st.TrashedMediaList(t.Context(), filter) }
			readers["library folder"] = func(filter LibraryFilter) (any, error) {
				return f.st.LibraryFolder(t.Context(), filter, LibraryFolderQuery{LibraryID: undoScopeLibrary})
			}
			readers["health"] = func(filter LibraryFilter) (any, error) {
				return f.st.LibraryHealthIssues(t.Context(), filter, writeScopePlugin, "", "", IssueUnmatched, 50, 0)
			}
			for reader, read := range readers {
				got, err := read(f.filter)
				writeScopeOK(t, err)
				text, err := json.Marshal(got)
				writeScopeOK(t, err)
				if strings.Contains(string(text), shape.secret) || strings.Contains(string(text), string(f.hidden)) {
					t.Errorf("%s names a hidden folder: %s", reader, text)
				}
				all, err := read(everyLibrary)
				writeScopeOK(t, err)
				if text, _ = json.Marshal(all); (strings.Contains(reader, "tree") || strings.Contains(reader, "browser")) && !strings.Contains(string(text), shape.secret) {
					t.Errorf("%s hides a folder from an unrestricted caller: %s", reader, text)
				}
			}

			// The audit counts only what it lists, and keeps the caller's own.
			emptyDirs := func(filter LibraryFilter) []string {
				report, err := f.st.AuditLibraryDiskHygiene(t.Context(), undoScopeLibrary, spec, filter)
				writeScopeOK(t, err)
				var dirs []string
				total := 0
				for _, finding := range report.Findings {
					if finding.Category == HygieneEmptyDirs {
						dirs = append(dirs, strings.TrimPrefix(finding.Path, f.root+"/"))
					}
				}
				for _, count := range report.Counts {
					total += count
				}
				if total != len(report.Findings) {
					t.Errorf("the audit counts %v, lists %d", report.Counts, len(report.Findings))
				}
				return dirs
			}
			if dirs := emptyDirs(f.filter); !slices.Equal(dirs, []string{"Fresh", "Seen/Empty"}) {
				t.Errorf("empty folders = %v", dirs)
			}
			if dirs := emptyDirs(everyLibrary); !slices.Contains(dirs, shape.empty) {
				t.Errorf("an unrestricted audit has empty folders %v", dirs)
			}

			// Asked for directly, such a folder answers as one that does not exist.
			title := "Name"
			direct := map[string]func(path string, filter LibraryFilter) error{
				"folder browser": func(path string, filter LibraryFilter) error {
					_, err := f.st.FolderTree(t.Context(), undoScopeLibrary, path, 1, filter)
					return err
				},
				"manager tree": func(path string, filter LibraryFilter) error {
					_, err := f.st.MediaManagerFolderTree(t.Context(), undoScopeLibrary, path, 1, filter)
					return err
				},
				"manager list": func(path string, filter LibraryFilter) error {
					_, err := f.st.MediaManagerItems(t.Context(), filter, MediaManagerItemQuery{LibraryID: undoScopeLibrary, FolderPath: path})
					return err
				},
				"details": func(path string, filter LibraryFilter) error {
					_, err := f.st.FolderMetadata(t.Context(), undoScopeLibrary, path, filter)
					return err
				},
				"set details": func(path string, filter LibraryFilter) error {
					_, err := f.st.SetFolderMetadata(t.Context(), undoScopeLibrary, path, FolderMetadataPatch{Title: &title}, filter, time.Now())
					return err
				},
				"set cover": func(path string, filter LibraryFilter) error {
					_, err := f.st.SetFolderCoverImage(t.Context(), undoScopeLibrary, path, []byte("image"), filter, time.Now())
					return err
				},
			}
			for call, ask := range direct {
				for _, folder := range shape.folders {
					if err := ask(f.path(folder), f.filter); err == nil {
						t.Errorf("%s answers for %s", call, folder)
					}
				}
				if call == "set cover" {
					continue // The bytes are no image.
				}
				for _, folder := range []string{"Seen", "Seen/Empty", "Fresh"} {
					writeScopeOK(t, ask(f.path(folder), f.filter))
				}
				for _, folder := range shape.folders {
					writeScopeOK(t, ask(f.path(folder), everyLibrary))
				}
			}
		})
	}
}

// What a caller may see of a folder decides, wherever the hidden file is.
func TestHiddenTreeInheritsWithinItsRoot(t *testing.T) {
	f := newHiddenFixture(t, ".mp4", nil)
	first, second := f.path("A"), f.path("B")
	for _, dir := range []string{"A/Season/Subs", "B/New", "A/Both/Subs"} {
		mkdirAt(t, f.path(dir))
	}
	writeScopeOK(t, f.st.SetLibraryRoots(t.Context(), undoScopeLibrary, []string{first, second}))
	place := func(id MediaID, path string, missing any) {
		t.Helper()
		execWriteScopeSQL(t, f.st, `UPDATE media_file SET path = ?, missing_at_ms = ? WHERE media_id = ?`, path, missing, id)
	}
	check := func(want map[string]bool) {
		t.Helper()
		library, _, err := f.st.healthLibraryLocked(t.Context(), undoScopeLibrary, f.filter)
		writeScopeOK(t, err)
		tree, err := f.st.hiddenTreeLocked(t.Context(), library, f.filter)
		writeScopeOK(t, err)
		for path, hidden := range want {
			if got := tree.folder(filepath.Join(f.root, path)); got != hidden {
				t.Errorf("folder %s hidden = %v, want %v", path, got, hidden)
			}
		}
	}
	// A root with hidden Media alone says nothing of another root.
	place(f.shown, f.path("C/one.mp4"), nil)
	place(f.hidden, f.path("A/Season/two.mp4"), nil)
	check(map[string]bool{"A/Season/Subs": true, "A/Both": true, "B/New": false})
	// A file the caller sees shows the folder and what is in it.
	place(f.shown, f.path("A/Both/one.mp4"), nil)
	check(map[string]bool{"A/Season/Subs": true, "A/Both": false, "A/Both/Subs": false, "B/New": false})
	// One that is missing shows only a folder that never held a hidden one.
	place(f.shown, f.path("A/Both/one.mp4"), 1)
	check(map[string]bool{"A/Season": true, "A/Both/Subs": false})
	place(f.shown, f.path("A/Season/one.mp4"), 1)
	check(map[string]bool{"A/Season": true})
	// A visible file that took the place of a hidden one stays listed.
	place(f.hidden, f.path("A/Season/one.mp4"), 1)
	place(f.shown, f.path("A/Season/one.mp4"), nil)
	check(map[string]bool{"A/Season": false})
}

func (f hiddenFixture) tree(t *testing.T) hiddenTree {
	t.Helper()
	library, _, err := f.st.healthLibraryLocked(t.Context(), undoScopeLibrary, f.filter)
	writeScopeOK(t, err)
	tree, err := f.st.hiddenTreeLocked(t.Context(), library, f.filter)
	writeScopeOK(t, err)
	return tree
}

// Where names that differ in letter case or Unicode form are two folders, a
// visible one does not show the hidden one beside it.
func TestHiddenTreeKeepsFoldersApart(t *testing.T) {
	for name, names := range map[string][2]string{"case": {"Secret", "secret"}, "unicode form": {composed, decomposed}} {
		t.Run(name, func(t *testing.T) {
			f := newHiddenFixture(t, ".mp4", nil)
			hidden, shown := names[0], names[1]
			mkdirAt(t, f.path(hidden+"/Sub"))
			if _, err := os.Lstat(f.path(shown)); err == nil {
				t.Skip("the volume takes both names for one folder")
			}
			mkdirAt(t, f.path(shown+"/Sub"))
			for id, dir := range map[MediaID]string{f.hidden: hidden, f.shown: shown} {
				writeAt(t, f.path(dir+"/"+dir+".mp4"), "text")
				execWriteScopeSQL(t, f.st, `UPDATE media_file SET path = ? WHERE media_id = ?`, f.path(dir+"/"+dir+".mp4"), id)
			}
			tree := f.tree(t)
			for path, want := range map[string]bool{hidden: true, hidden + "/Sub": true, shown: false, shown + "/Sub": false} {
				if got := tree.folder(f.path(path)); got != want {
					t.Errorf("folder %s hidden = %v, want %v", path, got, want)
				}
			}
			entry, err := f.st.FolderTree(t.Context(), undoScopeLibrary, f.root, 3, f.filter)
			writeScopeOK(t, err)
			node, err := f.st.MediaManagerFolderTree(t.Context(), undoScopeLibrary, f.root, 3, f.filter)
			writeScopeOK(t, err)
			for browser, answer := range map[string]any{"folder browser": entry, "manager tree": node} {
				text, err := json.Marshal(answer)
				writeScopeOK(t, err)
				if strings.Contains(string(text), "/"+hidden) || !strings.Contains(string(text), "/"+shown) {
					t.Errorf("%s: %s", browser, text)
				}
			}

			// Two files of one folder, too.
			for id, file := range map[MediaID]string{f.hidden: hidden, f.shown: shown} {
				writeAt(t, f.path("Both/"+file+".mp4"), "text")
				execWriteScopeSQL(t, f.st, `UPDATE media_file SET path = ? WHERE media_id = ?`, f.path("Both/"+file+".mp4"), id)
			}
			tree = f.tree(t)
			if !tree.file(f.path("Both/"+hidden+".mp4")) || tree.file(f.path("Both/"+shown+".mp4")) {
				t.Error("one of two files decides for the other")
			}
		})
	}
}

// Another spelling of a hidden folder or file is hidden too where it reaches
// the same one, and where the disk cannot tell.
func TestHiddenTreeHidesOtherSpellings(t *testing.T) {
	for name, names := range map[string][2]string{"case": {"Secret", "secret"}, "unicode form": {composed, decomposed}} {
		for _, gone := range []bool{false, true} {
			title := name + " on disk"
			if gone {
				title = name + " gone"
			}
			t.Run(title, func(t *testing.T) {
				f := newHiddenFixture(t, ".mp4", nil)
				path := f.path(names[0] + "/" + names[0] + ".mp4")
				if !gone {
					needFolding(t, f.root, name == "case", name != "case")
					writeAt(t, path, "text")
				}
				execWriteScopeSQL(t, f.st, `UPDATE media_file SET path = ? WHERE media_id = ?`, path, f.hidden)
				tree := f.tree(t)
				for _, dir := range names {
					if !tree.folder(f.path(dir)) || !tree.folder(f.path(dir+"/Sub")) {
						t.Errorf("folder %s is not hidden", dir)
					}
					for _, file := range names {
						if !tree.file(f.path(dir + "/" + file + ".mp4")) {
							t.Errorf("file %s/%s.mp4 is not hidden", dir, file)
						}
					}
				}
			})
		}
	}
}

// Asked for by name, what the caller may not see answers exactly as what does
// not exist, whatever the call.
func TestHiddenPathsAnswerAsAbsentOnes(t *testing.T) {
	f := newHiddenFixture(t, ".mp4", nil)
	third := importFileOnDisk(t, f.st, undoScopeLibrary, f.path("Seen/three.mp4"), "Three", "")
	writeScopeOK(t, f.st.SetMediaFields(t.Context(), third, []MediaField{{Name: certificationField, Type: EntityFieldText, Text: "high"}}))
	writeAt(t, f.path("Seen/three.srt"), "text")
	writeAt(t, f.path("Kept/Extras/stray.srt"), "text")
	mkdirAt(t, f.path("Kept/Empty"))
	mkdirAt(t, f.path("Dest"))
	writeScopeOK(t, os.Symlink(t.TempDir(), f.path("Kept/link")))
	other := filepath.Join(t.TempDir(), "import.mp4")
	writeAt(t, other, "text")

	title := "Name"
	ctx, now := t.Context(), time.Now()
	plan := func(req FilePlanRequest) error {
		req.LibraryID = undoScopeLibrary
		_, err := f.st.FilePlanPreview(ctx, req, nil, f.filter)
		return err
	}
	calls := map[string]func(path string) error{
		"folder browser": func(path string) error {
			_, err := f.st.FolderTree(ctx, undoScopeLibrary, path, 1, f.filter)
			return err
		},
		"manager tree": func(path string) error {
			_, err := f.st.MediaManagerFolderTree(ctx, undoScopeLibrary, path, 1, f.filter)
			return err
		},
		"manager list": func(path string) error {
			_, err := f.st.MediaManagerItems(ctx, f.filter, MediaManagerItemQuery{LibraryID: undoScopeLibrary, FolderPath: path})
			return err
		},
		"details": func(path string) error {
			_, err := f.st.FolderMetadata(ctx, undoScopeLibrary, path, f.filter)
			return err
		},
		"set details": func(path string) error {
			_, err := f.st.SetFolderMetadata(ctx, undoScopeLibrary, path, FolderMetadataPatch{Title: &title}, f.filter, now)
			return err
		},
		"new folder": func(path string) error {
			_, err := f.st.CreateManagedFolder(ctx, undoScopeLibrary, path, "New", f.filter)
			return err
		},
		"rename": func(path string) error {
			_, err := f.st.RenameManagedPath(ctx, undoScopeLibrary, path, "New", f.filter)
			return err
		},
		"batch rename": func(path string) error {
			_, err := f.st.BatchRenameManagedPaths(ctx, undoScopeLibrary, []ManagedPathRename{{Path: path, Name: "New"}}, f.filter, now)
			return err
		},
		"move path": func(path string) error {
			_, err := f.st.MoveManagedPath(ctx, undoScopeLibrary, path, f.path("Dest"), f.filter)
			return err
		},
		"move path into": func(path string) error {
			_, err := f.st.MoveManagedPath(ctx, undoScopeLibrary, f.path("Seen/one.mp4"), path, f.filter)
			return err
		},
		"delete": func(path string) error {
			_, err := f.st.DeleteManagedPath(ctx, undoScopeLibrary, path, f.filter, now)
			return err
		},
		"import into": func(path string) error {
			token, err := f.st.RegisterImportSource("session", other)
			writeScopeOK(t, err)
			_, err = f.st.ImportManagedFile(ctx, "session", undoScopeLibrary, token, path, "mp4", "h264", MediaClassVideo, f.filter)
			return err
		},
		"import from": func(path string) error {
			token, err := f.st.RegisterImportSource("session", path)
			writeScopeOK(t, err)
			_, err = f.st.ImportManagedFile(ctx, "session", undoScopeLibrary, token, f.path("Dest"), "mp4", "h264", MediaClassVideo, f.filter)
			return err
		},
		"conversion": func(path string) error {
			_, _, _, err := f.st.ResolveManagedMediaFile(ctx, undoScopeLibrary, path, f.filter)
			return err
		},
		"move preview": func(path string) error {
			_, err := f.st.PreviewManagedMediaMove(ctx, undoScopeLibrary, []string{path}, "", f.path("Dest"), f.filter)
			return err
		},
		"move preview into": func(path string) error {
			_, err := f.st.PreviewManagedMediaMove(ctx, undoScopeLibrary, []string{f.path("Seen/one.mp4")}, "", path, f.filter)
			return err
		},
		"rename plan": func(path string) error {
			return plan(FilePlanRequest{Kind: FilePlanRename, Renames: []ManagedPathRename{{Path: path, Name: filepath.Base(path)}}})
		},
		"trash plan": func(path string) error { return plan(FilePlanRequest{Kind: FilePlanTrash, Paths: []string{path}}) },
		"move plan": func(path string) error {
			return plan(FilePlanRequest{Kind: FilePlanMove, Paths: []string{path}, DestinationFolder: f.path("Dest")})
		},
		"move plan into": func(path string) error {
			return plan(FilePlanRequest{Kind: FilePlanMove, Paths: []string{f.path("Seen/one.mp4")}, DestinationFolder: path})
		},
	}
	for call, ask := range calls {
		absent := ask(f.path("Nope"))
		if absent == nil || strings.Contains(absent.Error(), f.root) {
			t.Errorf("%s: an absent folder answers %v", call, absent)
			continue
		}
		for _, path := range []string{
			"Nope/Empty", "Seen/nope.mp4", "Seen/one.mp4/x", "Kept", "Kept/Empty", "Kept/Extras/stray.srt", "Kept/two.mp4",
			"Kept/two.mp4/x", "Kept/nope", "Kept/link", "Kept/link/x", "Seen/three.mp4", "Seen/three.mp4/x", "Seen/three.srt",
		} {
			if err := ask(f.path(path)); err == nil || err.Error() != absent.Error() {
				t.Errorf("%s: %s answers %v, an absent folder %v", call, path, err, absent)
			}
		}
	}
	for _, path := range []string{"Seen/one.mp4", "Seen/three.srt", "Kept/Empty", "Kept/Extras/stray.srt"} {
		if _, err := os.Stat(f.path(path)); err != nil {
			t.Error(err)
		}
	}
}
