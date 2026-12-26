package store

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/beamfall/plugin-sdk"
)

// companionSpec declares artwork by name and extension apart, and a named
// folder file.
func companionSpec() *sdk.FileManagementSpec {
	return &sdk.FileManagementSpec{StorageBacked: true, CompanionSidecars: []sdk.CompanionSidecarSpec{
		{Kind: "artwork", MatchMode: "stem-suffix", Suffixes: []string{"-cover"}, Extensions: []string{"jpg"}, RenameWithMedia: true},
		{Kind: "metadata", MatchMode: "folder-fixed", FixedNames: []string{"group.nfo"}, Extensions: []string{"nfo"}},
		{Kind: "artwork", MatchMode: "folder-fixed", FixedNames: []string{"cover"}, Extensions: []string{"jpg", "png"}},
	}}
}

// needFolding skips a case that needs a volume where two spellings of a name
// are one entry, as on APFS. It looks for itself instead of asking the
// capability probe the plan relies on.
func needFolding(t *testing.T, root string, byCase, byUnicode bool) {
	t.Helper()
	folds := func(name, other string) bool {
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		defer os.Remove(path)
		_, err := os.Lstat(filepath.Join(root, other))
		return err == nil
	}
	if byCase && !folds("fold-a", "FOLD-A") || byUnicode && !folds("fold-\u00e9", "fold-e\u0301") {
		t.Skipf("the volume at %s keeps such names apart (%s)", root, runtime.GOOS)
	}
}

func writeAt(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil { //nolint:gosec // G703: tests write in their own temporary folders.
		t.Fatal(err)
	}
}

func organizeRequest(template string, policy OrganizeCollisionPolicy) FilePlanRequest {
	return FilePlanRequest{LibraryID: "library-local", Kind: FilePlanOrganize,
		Organize: &OrganizeOptions{Template: template, CollisionPolicy: policy}}
}

func previewPlan(t *testing.T, st *Store, req FilePlanRequest, spec *sdk.FileManagementSpec) FilePlan {
	t.Helper()
	plan, err := st.FilePlanPreview(context.Background(), req, spec, LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func applyPlan(st *Store, req FilePlanRequest, spec *sdk.FileManagementSpec, plan FilePlan) (BulkOpBatch, error) {
	req.ExpectedPlanHash = plan.PlanHash
	batch, _, err := st.FilePlanApply(context.Background(), req, spec, LibraryFilter{AllLibraries: true}, time.Unix(1700000000, 0))
	return batch, err
}

// filesByName maps each file below root, as its folders list it, to its content.
func filesByName(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == managedFileTrashDir {
				return filepath.SkipDir
			}
			return nil
		}
		raw, err := os.ReadFile(path) //nolint:gosec // the test walks its own temporary folder.
		out[strings.TrimPrefix(path, root+"/")] = string(raw)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

const (
	composed   = "Caf\u00e9"
	decomposed = "Cafe\u0301"
)

// One file, two spellings: a file that stays must not be trashed for another
// whose name differs only in Unicode form or case. That holds where the
// volume's behaviour cannot be observed, and in a later root whose volume
// differs from the first's; the last needs a case-sensitive folder on another
// volume, named in BEAMFALL_TEST_CASE_SENSITIVE_DIR and sorting before the
// temporary directory, since roots are read in path order (CORE-5042).
func TestOrganizeSeesOneFileUnderTwoSpellings(t *testing.T) {
	for _, tc := range []struct {
		name, kept, mover string
		byCase, byUnicode bool
		prepare           func(t *testing.T, st *Store, root string)
	}{
		{"unicode form", decomposed, composed, false, true, nil},
		{"case", "whole", "Whole", true, false, nil},
		{"unknown volume", "cafe\u0301", composed, true, true, func(t *testing.T, st *Store, _ string) {
			setManagedMutationCapabilities(t, st, MountCapabilities{CaseSensitive: CapabilityUnknown, UnicodeSensitive: CapabilityUnknown})
		}},
		{"second root", "whole", "Whole", true, false, func(t *testing.T, st *Store, root string) {
			first := os.Getenv("BEAMFALL_TEST_CASE_SENSITIVE_DIR")
			if first == "" {
				t.Skip("BEAMFALL_TEST_CASE_SENSITIVE_DIR is not set")
			}
			if err := st.SetLibraryRoots(context.Background(), "library-local", []string{first, root}); err != nil {
				t.Fatal(err)
			}
			if caps, err := st.MountCapabilities(first); err != nil || caps.CaseSensitive != CapabilitySupported {
				t.Fatalf("%s: capabilities %+v, %v; want a case-sensitive volume", first, caps, err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, root := namingLibrary(t)
			needFolding(t, root, tc.byCase, tc.byUnicode)
			if tc.prepare != nil {
				tc.prepare(t, st, root)
			}
			spec := namingSpec()
			shape := func(id MediaID, value string) {
				if err := st.SetMediaFields(context.Background(), id, []MediaField{{Name: "shape", Type: EntityFieldText, Text: value}}); err != nil {
					t.Fatal(err)
				}
			}
			shape(importFileOnDisk(t, st, "library-local", filepath.Join(root, "Singles", tc.kept+".mp4"), "Kept", "a"), "part")
			shape(importFileOnDisk(t, st, "library-local", filepath.Join(root, "in", "x.mp4"), tc.mover, "b"), "single")
			req := organizeRequest(spec.Presets[0].Template, OrganizeCollisionTrashExisting)
			req.Organize.KeepCurrentRoot = true
			plan := previewPlan(t, st, req, spec)
			if len(plan.Actions) == 0 {
				t.Error("the plan shows nothing for the file that cannot have its name")
			}
			for _, act := range plan.Actions {
				if act.TrashExisting || act.Op == "move" && !act.Conflict {
					t.Errorf("%s -> %s: trash %v, conflict %v; want a conflict", act.SourcePath, act.TargetPath, act.TrashExisting, act.Conflict)
				}
			}
		})
	}
}

// A file never collides with itself (CORE-5042).
func TestOrganizeRespellsAFileInPlace(t *testing.T) {
	for _, tc := range []struct {
		name, path, title string
		want              string // "" for an empty plan
		byCase, byUnicode bool
	}{
		{"matches after normalisation", decomposed, composed, "", false, false},
		{"case only", "whole", "Whole", "Whole", true, false},
		{"case and unicode form", "cafe\u0301", composed, composed, true, true},
	} {
		for _, policy := range []OrganizeCollisionPolicy{OrganizeCollisionFail, OrganizeCollisionSkip, OrganizeCollisionSuffix, OrganizeCollisionTrashExisting} {
			t.Run(tc.name+"/"+string(policy), func(t *testing.T) {
				st, root := namingLibrary(t)
				needFolding(t, root, tc.byCase, tc.byUnicode)
				importFileOnDisk(t, st, "library-local", filepath.Join(root, tc.path+".mp4"), tc.title, "a")
				writeAt(t, filepath.Join(root, tc.path+".srt"), "words")
				before := filesByName(t, root)
				req := organizeRequest("{title}.{ext}", policy)
				plan := previewPlan(t, st, req, nil)
				if tc.want == "" {
					if len(plan.Actions) != 0 {
						t.Fatalf("plan = %+v, want none", plan.Actions)
					}
					return
				}
				if len(plan.Actions) != 1 || plan.HasConflicts || plan.Actions[0].TargetPath != filepath.Join(root, tc.want+".mp4") {
					t.Fatalf("plan = %+v, want one rename to %q", plan.Actions, tc.want)
				}
				batch, err := applyPlan(st, req, nil, plan)
				if err != nil {
					t.Fatal(err)
				}
				want := map[string]string{tc.want + ".mp4": tc.title + " bytes", tc.want + ".srt": "words"}
				if got := filesByName(t, root); !maps.Equal(got, want) {
					t.Errorf("files = %q, want %q", got, want)
				}
				if again := previewPlan(t, st, req, nil); len(again.Actions) != 0 {
					t.Errorf("second plan = %+v, want none", again.Actions)
				}
				if _, err := st.UndoBatch(context.Background(), batch.ID, LibraryFilter{AllLibraries: true}, time.Unix(1700000060, 0)); err != nil {
					t.Fatal(err)
				}
				if got := filesByName(t, root); !maps.Equal(got, before) {
					t.Errorf("after undo files = %q, want %q", got, before)
				}
			})
		}
	}
}

// A folder already on disk keeps its spelling, so a file correctly named inside
// it is left alone and a newcomer is recorded where it really is.
func TestOrganizeAdoptsTheFolderOnDisk(t *testing.T) {
	st, root := namingLibrary(t)
	needFolding(t, root, true, false)
	importFileOnDisk(t, st, "library-local", filepath.Join(root, "big whole", "One.mp4"), "One", "a")
	importFileOnDisk(t, st, "library-local", filepath.Join(root, "in", "2.mp4"), "Two", "b")
	plan := previewPlan(t, st, organizeRequest("Big Whole/{title}.{ext}", OrganizeCollisionFail), nil)
	if len(plan.Actions) != 1 || plan.HasConflicts || plan.Actions[0].TargetPath != filepath.Join(root, "big whole", "Two.mp4") {
		t.Fatalf("plan = %+v, want only Two.mp4 into the folder as listed", plan.Actions)
	}
}

// Two names for one inode are two entries: the second is a collision, not a
// harmless rename of a file onto itself.
func TestOrganizeTreatsAHardLinkAsAnotherFile(t *testing.T) {
	for policy, wantConflict := range map[OrganizeCollisionPolicy]bool{OrganizeCollisionFail: true, OrganizeCollisionSuffix: false} {
		t.Run(string(policy), func(t *testing.T) {
			st, root := namingLibrary(t)
			source := filepath.Join(root, "x.mp4")
			importFileOnDisk(t, st, "library-local", source, "Whole", "a")
			if err := os.Link(source, filepath.Join(root, "Whole.mp4")); err != nil {
				t.Skip(err)
			}
			plan := previewPlan(t, st, organizeRequest("{title}.{ext}", policy), nil)
			if len(plan.Actions) != 1 || plan.HasConflicts != wantConflict ||
				!wantConflict && plan.Actions[0].TargetPath != filepath.Join(root, "Whole (2).mp4") {
				t.Errorf("plan = %+v", plan.Actions)
			}
		})
	}
}

// Apply moves the companions the preview listed and no others: a folder file
// shared by several items stays when the last of them leaves (CORE-5042).
func TestFilePlanMovesOnlyListedCompanions(t *testing.T) {
	st, root := namingLibrary(t)
	spec := companionSpec()
	importFileOnDisk(t, st, "library-local", filepath.Join(root, "Flat", "one.mp4"), "One", "a")
	importFileOnDisk(t, st, "library-local", filepath.Join(root, "Flat", "two.mp4"), "Two", "b")
	writeAt(t, filepath.Join(root, "Flat", "group.nfo"), "shared")
	req := organizeRequest("Flat/Set/{title}.{ext}", OrganizeCollisionFail)
	plan := previewPlan(t, st, req, spec)
	for _, act := range plan.Actions {
		if len(act.Companions) != 0 {
			t.Fatalf("preview lists %v for %s", act.Companions, act.SourcePath)
		}
	}
	if _, err := applyPlan(st, req, spec, plan); err != nil {
		t.Fatal(err)
	}
	if got := filesByName(t, root); got["Flat/group.nfo"] != "shared" || len(got) != 3 {
		t.Errorf("files = %q, want group.nfo left in Flat", got)
	}
}

// Where the plugin says fixed-name files describe a container, they are no
// companion of a lone item: moves, renames and trash leave them, a move by hand
// or by template lists them once nothing they describe is left, and a file with
// no catalog row answers for its path (CORE-5042).
func TestContainerFilesStayWhenAnItemLeaves(t *testing.T) {
	filter := LibraryFilter{AllLibraries: true}
	setup := func(t *testing.T) (*Store, string, string) {
		st, root := namingLibrary(t)
		st.SetFileManagementResolver(func(string) FileManagementPlugin {
			spec := companionSpec()
			spec.FolderUnitMode = "dedicated-media-dir"
			return FileManagementPlugin{Spec: spec,
				ParsePath: func(path, _ string) (sdk.ParsedMedia, bool) {
					return sdk.ParsedMedia{Class: strings.TrimSuffix(filepath.Base(path), ".mp4")}, true
				},
				OwnsFolderFiles: func(fields map[string]string) bool { return fields["class"] != "part" }}
		})
		source := filepath.Join(root, "Set", "part.mp4")
		id := importFileOnDisk(t, st, "library-local", source, "One", "a")
		if err := st.SetMediaFields(context.Background(), id, []MediaField{{Name: "class", Type: EntityFieldText, Text: "part"}}); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"group.nfo", "cover.jpg", "part-cover.jpg"} {
			writeAt(t, filepath.Join(root, "Set", name), name)
		}
		return st, root, source
	}
	kept := func(t *testing.T, root string) {
		t.Helper()
		files := filesByName(t, root)
		if files["Set/group.nfo"] != "group.nfo" || files["Set/cover.jpg"] != "cover.jpg" {
			t.Errorf("files = %q, want group.nfo and cover.jpg left in Set", files)
		}
	}
	for name, tc := range map[string]struct {
		template string
		other    bool
		want     []string
	}{
		"below the folder":     {"Set/Inner/{title}.{ext}", false, nil},
		"out of the folder":    {"Else/{title}.{ext}", false, []string{"cover.jpg", "group.nfo"}},
		"the last of several":  {"Else/{title}.{ext}", true, []string{"cover.jpg", "group.nfo"}},
		"renamed where it was": {"Set/{title}.{ext}", false, nil},
	} {
		t.Run(name, func(t *testing.T) {
			st, root, _ := setup(t)
			if tc.other {
				id := importFileOnDisk(t, st, "library-local", filepath.Join(root, "Set", "2.mp4"), "Two", "b")
				if err := st.SetMediaFields(context.Background(), id, []MediaField{{Name: "class", Type: EntityFieldText, Text: "part"}}); err != nil {
					t.Fatal(err)
				}
			}
			before := filesByName(t, root)
			req := organizeRequest(tc.template, OrganizeCollisionFail)
			req.Organize.PruneEmptyDirs = true
			plan := previewPlan(t, st, req, nil)
			var left []string
			for _, act := range plan.Actions {
				if act.Op == fileOpSkip && act.ConflictMsg == fileFolderReason {
					left = append(left, filepath.Base(act.SourcePath))
				}
			}
			if !slices.Equal(left, tc.want) {
				t.Errorf("plan leaves %q, want %q", left, tc.want)
			}
			batch, err := applyPlan(st, req, nil, plan)
			if err != nil {
				t.Fatal(err)
			}
			kept(t, root)
			if _, err := st.UndoBatch(context.Background(), batch.ID, filter, time.Unix(1700000060, 0)); err != nil {
				t.Fatal(err)
			}
			if got := filesByName(t, root); !maps.Equal(got, before) {
				t.Errorf("after undo files = %q, want %q", got, before)
			}
		})
	}
	t.Run("moved by hand", func(t *testing.T) {
		st, root, source := setup(t)
		writeAt(t, filepath.Join(root, "out", "other.txt"), "other")
		req := FilePlanRequest{LibraryID: "library-local", Kind: FilePlanMove, Paths: []string{source}, DestinationFolder: filepath.Join(root, "out")}
		plan := previewPlan(t, st, req, nil)
		if len(plan.Actions) != 3 || !slices.Equal(plan.Actions[0].Companions, []string{filepath.Join(root, "Set", "part-cover.jpg")}) {
			t.Fatalf("plan = %+v, want one move with its own artwork and two files left", plan.Actions)
		}
		if _, err := applyPlan(st, req, nil, plan); err != nil {
			t.Fatal(err)
		}
		kept(t, root)
	})
	t.Run("trashed", func(t *testing.T) {
		st, root, source := setup(t)
		req := FilePlanRequest{LibraryID: "library-local", Kind: FilePlanTrash, Paths: []string{source}}
		if _, err := applyPlan(st, req, nil, previewPlan(t, st, req, nil)); err != nil {
			t.Fatal(err)
		}
		kept(t, root)
	})
	t.Run("not cataloged", func(t *testing.T) {
		st, root, _ := setup(t)
		for name, want := range map[string]int{"part": 0, "whole": 1} {
			writeAt(t, filepath.Join(root, name, name+".mp4"), name)
			writeAt(t, filepath.Join(root, name, "group.nfo"), name)
			unit, err := st.ResolveFileUnit(context.Background(), "library-local", filepath.Join(root, name, name+".mp4"), nil)
			if err != nil || len(unit.Companions) != want {
				t.Errorf("%s: companions %+v, %v; want %d", name, unit.Companions, err, want)
			}
		}
	})
}

// A move to another folder takes along what its preview listed, with or without
// a plugin's companion rules, and shows a companion whose target is taken.
func TestFilePlanMoveTakesListedCompanions(t *testing.T) {
	for name, taken := range map[string]bool{"free": false, "taken": true} {
		t.Run(name, func(t *testing.T) {
			st, root := namingLibrary(t)
			source := filepath.Join(root, "in", "x.mp4")
			importFileOnDisk(t, st, "library-local", source, "Whole", "a")
			writeAt(t, filepath.Join(root, "in", "x.nfo"), "about")
			writeAt(t, filepath.Join(root, "out", "other.txt"), "other")
			if taken {
				writeAt(t, filepath.Join(root, "out", "x.nfo"), "taken")
			}
			req := FilePlanRequest{LibraryID: "library-local", Kind: FilePlanMove, Paths: []string{source}, DestinationFolder: filepath.Join(root, "out")}
			plan := previewPlan(t, st, req, nil)
			if len(plan.Actions) != 1 || len(plan.Actions[0].Companions) != 1 || plan.Actions[0].Conflict != taken {
				t.Fatalf("plan = %+v, want one row with one companion, conflict %v", plan.Actions, taken)
			}
			if taken {
				return
			}
			if _, err := applyPlan(st, req, nil, plan); err != nil {
				t.Fatal(err)
			}
			want := map[string]string{"out/x.mp4": "Whole bytes", "out/x.nfo": "about", "out/other.txt": "other"}
			if got := filesByName(t, root); !maps.Equal(got, want) {
				t.Errorf("files = %q, want %q", got, want)
			}
		})
	}
}

// A listed companion that is gone, changed or joined by another stops the
// apply before anything moves.
func TestFilePlanStopsWhenACompanionChanged(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, srt string){
		"gone":    func(_ *testing.T, srt string) { _ = os.Remove(srt) },
		"changed": func(t *testing.T, srt string) { writeAt(t, srt, "other words") },
		"new":     func(t *testing.T, srt string) { writeAt(t, strings.TrimSuffix(srt, ".srt")+".fr.srt", "mots") },
	} {
		t.Run(name, func(t *testing.T) {
			st, root := namingLibrary(t)
			importFileOnDisk(t, st, "library-local", filepath.Join(root, "in", "x.mp4"), "Whole", "a")
			srt := filepath.Join(root, "in", "x.srt")
			writeAt(t, srt, "words")
			req := organizeRequest("{title}.{ext}", OrganizeCollisionFail)
			plan := previewPlan(t, st, req, nil)
			change(t, srt)
			before := filesByName(t, root)
			var invalid ValidationError
			if _, err := applyPlan(st, req, nil, plan); !errors.As(err, &invalid) {
				t.Errorf("apply error = %v, want a validation error", err)
			}
			if got := filesByName(t, root); !maps.Equal(got, before) {
				t.Errorf("files = %q, want %q", got, before)
			}
		})
	}
}

// Artwork declared as a name plus extensions moves with its item (CORE-5042).
func TestOrganizeMovesArtworkNamedWithoutExtension(t *testing.T) {
	st, root := namingLibrary(t)
	spec := companionSpec()
	importFileOnDisk(t, st, "library-local", filepath.Join(root, "in", "x.mp4"), "Whole", "a")
	for _, name := range []string{"cover.jpg", "Cover.PNG", "cover.txt"} {
		writeAt(t, filepath.Join(root, "in", name), name)
	}
	req := organizeRequest("{title}/{title}.{ext}", OrganizeCollisionFail)
	if _, err := applyPlan(st, req, spec, previewPlan(t, st, req, spec)); err != nil {
		t.Fatal(err)
	}
	want := []string{"Whole/Cover.PNG", "Whole/Whole.mp4", "Whole/cover.jpg", "in/cover.txt"}
	if got := slices.Sorted(maps.Keys(filesByName(t, root))); !slices.Equal(got, want) {
		t.Errorf("files = %q, want %q", got, want)
	}
}

// A companion whose target is taken shows in the preview, and under skip a
// colliding file is listed with its reason (CORE-5042).
func TestOrganizeShowsTakenNames(t *testing.T) {
	for _, tc := range []struct {
		taken  string
		policy OrganizeCollisionPolicy
		op     string
	}{
		{"Whole.srt", OrganizeCollisionFail, "move"},
		{"Whole.srt", OrganizeCollisionTrashExisting, "move"},
		{"Whole.srt", OrganizeCollisionSkip, "skip"},
		{"Whole.mp4", OrganizeCollisionSkip, "skip"},
	} {
		t.Run(tc.taken+"/"+string(tc.policy), func(t *testing.T) {
			st, root := namingLibrary(t)
			importFileOnDisk(t, st, "library-local", filepath.Join(root, "in", "x.mp4"), "Whole", "a")
			writeAt(t, filepath.Join(root, "in", "x.srt"), "words")
			writeAt(t, filepath.Join(root, tc.taken), "taken")
			plan := previewPlan(t, st, organizeRequest("{title}.{ext}", tc.policy), nil)
			if len(plan.Actions) != 1 {
				t.Fatalf("plan = %+v, want one row", plan.Actions)
			}
			act := plan.Actions[0]
			if act.Op != tc.op || act.TrashExisting || act.Conflict != (tc.op == "move") || !strings.Contains(act.ConflictMsg, filepath.Join(root, tc.taken)) {
				t.Errorf("row = %+v, want %s naming %s", act, tc.op, tc.taken)
			}
		})
	}
}

// Parts of one item share a folder companion: the first takes it along, in the
// file plan and in the older organize call (CORE-5042).
func TestOrganizeMovesAPartsSharedCompanionOnce(t *testing.T) {
	const template = "{title}/{title}[ - cd{partOrdinal}].{ext}"
	spec := companionSpec()
	for name, legacy := range map[string]bool{"file plan": false, "organize": true} {
		t.Run(name, func(t *testing.T) {
			st, root := namingLibrary(t)
			var parts []ImportMediaFilePart
			for i, name := range []string{"in/a.mp4", "in/b.mp4"} {
				path := filepath.Join(root, name)
				writeAt(t, path, name)
				parts = append(parts, ImportMediaFilePart{SourceOrdinal: i + 1, File: ImportMediaFile{
					LibraryID: "library-local", Path: path, Title: "Whole", Container: "mp4", Codec: "h264",
					Class: MediaClassVideo, ContentFingerprint: HashMediaFilePath(path), OSHash: name}})
			}
			if _, _, err := st.ImportMediaFileParts(context.Background(), parts); err != nil {
				t.Fatal(err)
			}
			writeAt(t, filepath.Join(root, "in", "group.nfo"), "shared")
			var err error
			if legacy {
				_, err = st.OrganizeApplyWithOptions(context.Background(), "library-local",
					OrganizeOptions{Template: template, Spec: spec}, LibraryFilter{AllLibraries: true}, time.Unix(1700000000, 0))
			} else {
				req := organizeRequest(template, OrganizeCollisionFail)
				_, err = applyPlan(st, req, spec, previewPlan(t, st, req, spec))
			}
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]string{"Whole/Whole - cd1.mp4": "in/a.mp4", "Whole/Whole - cd2.mp4": "in/b.mp4", "Whole/group.nfo": "shared"}
			if got := filesByName(t, root); !maps.Equal(got, want) {
				t.Errorf("files = %q, want %q", got, want)
			}
		})
	}
}

// A rename may change only the case or Unicode form of a name, and says so in
// its preview when a companion's new name is taken.
func TestFilePlanRenameRespellsInPlace(t *testing.T) {
	st, root := namingLibrary(t)
	needFolding(t, root, true, true)
	source := filepath.Join(root, "cafe\u0301.mp4")
	importFileOnDisk(t, st, "library-local", source, "Whole", "a")
	writeAt(t, filepath.Join(root, "cafe\u0301.srt"), "words")
	rename := func(path, name string) FilePlanRequest {
		return FilePlanRequest{LibraryID: "library-local", Kind: FilePlanRename, Renames: []ManagedPathRename{{Path: path, Name: name}}}
	}
	req := rename(source, composed+".mp4")
	plan := previewPlan(t, st, req, nil)
	if len(plan.Actions) != 1 || plan.HasConflicts {
		t.Fatalf("plan = %+v, want one rename", plan.Actions)
	}
	if _, err := applyPlan(st, req, nil, plan); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{composed + ".mp4": "Whole bytes", composed + ".srt": "words"}
	if got := filesByName(t, root); !maps.Equal(got, want) {
		t.Fatalf("files = %q, want %q", got, want)
	}
	writeAt(t, filepath.Join(root, "Other.srt"), "taken")
	if plan := previewPlan(t, st, rename(filepath.Join(root, composed+".mp4"), "Other.mp4"), nil); !plan.HasConflicts {
		t.Errorf("plan = %+v, want a conflict on Other.srt", plan.Actions)
	}
}

var suffixedName = regexp.MustCompile(` \(\d+\)\.mp4$`)

// Random folders of similar names. Whatever the policy, no file the plan keeps
// or moves is trashed, apply does what the preview said, a second plan has
// nothing left for the files that got their names, and undo restores every byte
// (CORE-5042). On a volume that keeps two spellings apart they are two files
// and the same rules hold.
func TestOrganizeProperties(t *testing.T) {
	seeds := 16
	if testing.Short() {
		seeds = 8
	}
	for i, policy := range []OrganizeCollisionPolicy{OrganizeCollisionFail, OrganizeCollisionSkip, OrganizeCollisionSuffix, OrganizeCollisionTrashExisting} {
		t.Run(string(policy), func(t *testing.T) {
			moved := 0
			for seed := range seeds {
				rng := rand.New(rand.NewPCG(uint64(seed), uint64(i))) //nolint:gosec // repeatable cases, not a secret.
				moved += organizePropertyCase(t, rng, policy)
				if t.Failed() {
					t.Fatalf("seed %d", seed)
				}
			}
			if moved < seeds {
				t.Errorf("only %d files moved in %d cases", moved, seeds)
			}
		})
	}
}

func organizePropertyCase(t *testing.T, rng *rand.Rand, policy OrganizeCollisionPolicy) (moved int) {
	st, root := namingLibrary(t)
	spec := companionSpec()
	pick := func(from ...string) string { return from[rng.IntN(len(from))] }
	stems := []string{composed, decomposed, "caf\u00e9", "CAFE\u0301", "Whole", "whole", "Stra\u00dfe", "STRASSE", "A", "B", "Whole (2)"}
	folders := []string{"", "in", "Out", "out", composed, "cafe\u0301"}

	// place writes a file unless its name is taken, and returns it as listed.
	place := func(rel, content string) (string, bool) {
		path := filepath.Join(root, rel)
		if _, err := os.Lstat(path); err == nil {
			return "", false
		}
		writeAt(t, path, content)
		for listed, got := range filesByName(t, root) {
			if got == content {
				return filepath.Join(root, listed), true
			}
		}
		t.Fatalf("%s is not listed", path)
		return "", false
	}
	// Some cases start with files that hold each other's names: a swap, then a
	// chain that ends at a free name.
	var linked [][2]string
	linkedFolder := pick("", "Out")
	if rng.IntN(3) == 0 {
		linked = [][2]string{{"A", "B"}, {"B", "A"}, {"C", composed}, {decomposed, "Whole"}, {"whole", "D"}}
	}
	media := map[string]bool{} // by content
	for i := range len(linked) + 3 + rng.IntN(5) {
		stem, title, folder := pick(stems...), pick(stems...), pick(folders...)
		if i < len(linked) {
			stem, title, folder = linked[i][0], linked[i][1], linkedFolder
		}
		content := title + " media " + strings.Repeat("!", i)
		path, ok := place(filepath.Join(folder, stem+".mp4"), content)
		if !ok {
			continue
		}
		if _, _, err := st.ImportMediaFile(context.Background(), ImportMediaFile{LibraryID: "library-local", Path: path, Title: title,
			Container: "mp4", Codec: "h264", Class: MediaClassVideo, ContentFingerprint: HashMediaFilePath(path), OSHash: path}); err != nil {
			t.Fatal(err)
		}
		media[content] = true
		for _, companion := range []string{stem + ".srt", stem + "-cover.jpg", "cover.jpg", "group.nfo"} {
			if rng.IntN(4) == 0 {
				place(filepath.Join(folder, companion), "with "+content+companion)
			}
		}
	}
	for i := range rng.IntN(3) { // files the catalog does not know
		place(filepath.Join(pick(folders...), pick(stems...)+pick(".mp4", ".srt")), "loose "+strings.Repeat("?", i))
	}
	req := organizeRequest(pick("{title}.{ext}", "Out/{title}.{ext}", "{title}/{title}.{ext}"), policy)
	req.Organize.PruneEmptyDirs = rng.IntN(2) == 0

	read := func(path string) string {
		raw, err := os.ReadFile(path) //nolint:gosec // the test reads its own temporary folder.
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	first := filesByName(t, root)
	var batches []BulkOpBatch
	settled := map[MediaID]bool{}
	for round := 0; ; round++ {
		before := filesByName(t, root)
		plan := previewPlan(t, st, req, spec)
		req.ExcludedIndices = nil
		moves := map[string]string{}    // content that moves to its target, "" for a companion
		replaced := map[string]string{} // content trashed to its path
		for i, act := range plan.Actions {
			if act.Conflict || act.Op == fileOpSkip {
				if act.ConflictMsg == "" {
					t.Errorf("row %+v gives no reason", act)
				}
				req.ExcludedIndices = append(req.ExcludedIndices, i)
				continue
			}
			if round == 0 && rng.IntN(8) == 0 { // the user leaves a file out
				req.ExcludedIndices = append(req.ExcludedIndices, i)
				continue
			}
			if settled[act.MediaID] {
				t.Errorf("round %d plans %s -> %s again", round, act.SourcePath, act.TargetPath)
			}
			// A suffix is given up once the plain name is free.
			settled[act.MediaID] = !suffixedName.MatchString(act.TargetPath)
			moves[read(act.SourcePath)] = strings.TrimPrefix(act.TargetPath, root+"/")
			for _, path := range act.Companions {
				content := read(path)
				if _, twice := moves[content]; twice {
					t.Errorf("%s moves twice", path)
				}
				moves[content] = ""
			}
			if act.TrashExisting {
				replaced[read(act.TargetPath)] = act.TargetPath
			}
		}
		if len(moves) == 0 {
			if round == 0 && len(req.ExcludedIndices) != 0 {
				continue
			}
			break
		}
		// Each round frees at most the names of files that moved.
		if round > len(media)+3 {
			t.Fatalf("still moving after %d rounds: %+v", round, plan.Actions)
		}
		for content, path := range replaced {
			if _, moving := moves[content]; moving || media[content] {
				t.Errorf("trashes %s, which it keeps or moves", path)
			}
		}
		batch, err := applyPlan(st, req, spec, plan)
		if err != nil {
			t.Fatalf("round %d: apply: %v\nfiles %q\nplan %+v", round, err, before, plan.Actions)
		}
		batches = append(batches, batch)
		moved += batch.Affected

		// Apply equals preview.
		after := map[string]string{}
		for path, content := range filesByName(t, root) {
			after[content] = path
		}
		for path, content := range before {
			now, present := after[content]
			_, gone := replaced[content]
			target, moves := moves[content]
			switch {
			case present == gone:
				t.Errorf("%s: present %v, replaced in the preview %v", path, present, gone)
			case moves && target != "" && now != target:
				t.Errorf("%s went to %s, preview said %s", path, now, target)
			case moves && target == "" && now == path:
				t.Errorf("listed companion %s did not move", path)
			case !moves && !gone && now != path:
				t.Errorf("%s moved to %s, which the preview did not list", path, now)
			}
		}
		if len(after)+len(replaced) != len(before) {
			t.Errorf("%d files became %d with %d replaced", len(before), len(after), len(replaced))
		}
		// Every item still reaches its own bytes, under the name on disk.
		files, err := st.MediaFilesForLibrary(context.Background(), "library-local")
		if err != nil {
			t.Fatal(err)
		}
		listed := map[string]bool{}
		for content := range media {
			listed[after[content]] = true
		}
		for _, file := range files {
			delete(listed, strings.TrimPrefix(file.Path, root+"/"))
		}
		if len(files) != len(media) || len(listed) != 0 {
			t.Errorf("%d cataloged files for %d items; not cataloged: %q", len(files), len(media), slices.Sorted(maps.Keys(listed)))
		}
		if t.Failed() {
			t.Logf("round %d files %q\nplan %+v", round, before, plan.Actions)
			return moved
		}
	}
	for _, batch := range slices.Backward(batches) {
		if _, err := st.UndoBatch(context.Background(), batch.ID, LibraryFilter{AllLibraries: true}, time.Unix(1700000060, 0)); err != nil {
			t.Fatalf("undo: %v", err)
		}
	}
	if got := filesByName(t, root); !maps.Equal(got, first) {
		t.Errorf("after undo files = %q\nwant %q", got, first)
	}
	return moved
}
