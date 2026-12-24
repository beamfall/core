package store

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	sdk "github.com/beamfall/plugin-sdk"
)

// namingSpec selects on a "shape" field: "single" items are named from their
// title, "part" items from the group they belong to.
func namingSpec() *sdk.FileManagementSpec {
	return &sdk.FileManagementSpec{StorageBacked: true, Presets: []sdk.NamingPresetSpec{
		{ID: "auto", Template: "Singles/{title}.{ext}", Default: true,
			AppliesWhen: map[string]string{"shape": "single"}, Alternatives: []string{"grouped"}},
		{ID: "grouped", Template: "{rel.part-of.group.title}/{title}.{ext}",
			AppliesWhen: map[string]string{"shape": "part"}},
		{ID: "flat", Template: "Flat/{title}.{ext}",
			AppliesWhen: map[string]string{"shape": "single"}},
	}}
}

// A part whose group is unknown has no name under the preset. It keeps its own,
// never the single's, and the plan says so (CORE-5042).
func TestFilePlanSkipsItemsNoPresetNames(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	filter := LibraryFilter{AllLibraries: true}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	single := filepath.Join(root, "in", "single.mp4")
	orphan := filepath.Join(root, "in", "orphan.mp4")
	for path, item := range map[string][2]string{single: {"Whole", "single"}, orphan: {"Piece", "part"}} {
		id := importFileOnDisk(t, st, "library-local", path, item[0], "oshash-"+item[1])
		if err := st.SetMediaFields(ctx, id, []MediaField{{Name: "shape", Type: EntityFieldText, Text: item[1]}}); err != nil {
			t.Fatal(err)
		}
	}

	req := FilePlanRequest{LibraryID: "library-local", Kind: FilePlanOrganize,
		Organize: &OrganizeOptions{Template: namingSpec().Presets[0].Template}}
	plan, err := st.FilePlanPreview(ctx, req, namingSpec(), filter)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]FilePlanAction{}
	for _, action := range plan.Actions {
		got[action.SourcePath] = action
	}
	if want := filepath.Join(root, "Singles", "Whole.mp4"); got[single].TargetPath != want {
		t.Errorf("single target = %q, want %q (plan %+v)", got[single].TargetPath, want, plan.Actions)
	}
	if skip := got[orphan]; skip.Op != fileOpSkip || skip.TargetPath != orphan || skip.ConflictMsg != fileSkipReason {
		t.Errorf("orphan action = %+v, want a skip that keeps its path", skip)
	}

	req.ExpectedPlanHash = plan.PlanHash
	batch, results, err := st.FilePlanApply(ctx, req, namingSpec(), filter, time.Unix(1700250000, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	var skipped int
	for _, result := range results {
		if result.Skipped {
			skipped++
		}
	}
	if batch.Affected != 1 || skipped != 1 {
		t.Errorf("batch affected %d, skipped %d; want 1, 1 (%+v)", batch.Affected, skipped, results)
	}
	if _, err := os.Stat(orphan); err != nil {
		t.Errorf("skipped file moved: %v", err)
	}
}

func TestPresetForTemplate(t *testing.T) {
	spec := namingSpec()
	spec.Presets[2].Template = spec.Presets[0].Template
	shared := spec.Presets[0].Template
	for _, tc := range []struct {
		name, chosen, template string
		inPlace                bool
		want                   string
	}{
		{"default wins a shared template", "", shared, false, "auto"},
		{"the chosen preset wins", "flat", shared, false, "flat"},
		{"a file name matches in place", "", "{title}.{ext}", true, "auto"},
		{"a file name alone is not an organize preset", "", "{title}.{ext}", false, ""},
		{"an edited template is its own", "", "{title}-copy.{ext}", true, ""},
	} {
		if got, ok := presetForTemplate(spec, tc.chosen, tc.template, tc.inPlace); got != tc.want || ok != (tc.want != "") {
			t.Errorf("%s: preset = %q, %v; want %q", tc.name, got, ok, tc.want)
		}
	}
}

// planMoves previews an organize plan over the whole Library, by file name
// under root: what moves, and why the rest is skipped.
func planMoves(t *testing.T, st *Store, root string, opts OrganizeOptions, spec *sdk.FileManagementSpec) (FilePlan, map[string]string, map[string]string) {
	t.Helper()
	plan, err := st.FilePlanPreview(context.Background(),
		FilePlanRequest{LibraryID: "library-local", Kind: FilePlanOrganize, Organize: &opts}, spec, LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	moves, skips := map[string]string{}, map[string]string{}
	for _, action := range plan.Actions {
		source, target := strings.TrimPrefix(action.SourcePath, root+"/"), strings.TrimPrefix(action.TargetPath, root+"/")
		if action.Op == fileOpSkip {
			skips[source] = action.ConflictMsg
		} else {
			moves[source] = target
		}
	}
	return plan, moves, skips
}

func namingLibrary(t *testing.T) (*Store, string) {
	t.Helper()
	st := openSeeded(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(context.Background(), "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	return st, root
}

// Parts are numbered from 1, and only when a version has several (CORE-5042).
func TestOrganizeNumbersPartsFromOne(t *testing.T) {
	const template = "{title}[ - cd{partOrdinal}].{ext}"
	for _, count := range []int{1, 2, 3} {
		t.Run(strconv.Itoa(count), func(t *testing.T) {
			st, root := namingLibrary(t)
			parts := make([]ImportMediaFilePart, count)
			want := map[string]string{}
			for i := range parts {
				name := fmt.Sprintf("in/part %d.mp4", i+1)
				path := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
					t.Fatal(err)
				}
				parts[i] = ImportMediaFilePart{SourceOrdinal: i + 1, File: ImportMediaFile{
					LibraryID: "library-local", Path: path, Title: "Whole", Container: "mp4", Codec: "h264",
					Class: MediaClassVideo, ContentFingerprint: HashMediaFilePath(path), OSHash: name}}
				want[name] = fmt.Sprintf("Whole - cd%d.mp4", i+1)
			}
			if count == 1 {
				want["in/part 1.mp4"] = "Whole.mp4"
			}
			if _, _, err := st.ImportMediaFileParts(context.Background(), parts); err != nil {
				t.Fatal(err)
			}
			if _, moves, _ := planMoves(t, st, root, OrganizeOptions{Template: template}, nil); !maps.Equal(moves, want) {
				t.Errorf("moves = %v, want %v", moves, want)
			}
		})
	}
}

// A file that keeps its path holds it whichever row is read first, so another
// item cannot trash it (CORE-5042).
func TestOrganizeNeverTrashesAFileThatStays(t *testing.T) {
	const pairs = 8 // Rows follow random Media IDs: enough to see both orders.
	preset := namingSpec()
	for _, tc := range []struct {
		name, template        string
		spec                  *sdk.FileManagementSpec
		title                 string // of the file that stays; "" is its mover's
		stayShape, moverShape string
		skipped               bool
	}{
		{"skipped", preset.Presets[0].Template, preset, "Piece", "part", "single", true},
		{"unchanged", preset.Presets[0].Template, preset, "", "single", "single", false},
		{"unnamed by a written template", "{media.shape}/{title}.{ext}", nil, "Piece", "", "Singles", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, root := namingLibrary(t)
			add := func(path, title, shape string) {
				id := importFileOnDisk(t, st, "library-local", path, title, "oshash-"+path)
				if shape == "" {
					return
				}
				if err := st.SetMediaFields(context.Background(), id, []MediaField{{Name: "shape", Type: EntityFieldText, Text: shape}}); err != nil {
					t.Fatal(err)
				}
			}
			for i := range pairs {
				title := fmt.Sprintf("Whole %d", i)
				stay := title
				if tc.title != "" {
					stay = tc.title
				}
				add(filepath.Join(root, "Singles", title+".mp4"), stay, tc.stayShape)
				add(filepath.Join(root, "in", title+".mp4"), title, tc.moverShape)
			}
			plan, _, skips := planMoves(t, st, root, OrganizeOptions{Template: tc.template, CollisionPolicy: OrganizeCollisionTrashExisting}, tc.spec)
			conflicts := 0
			for _, action := range plan.Actions {
				if action.TrashExisting {
					t.Errorf("%s would trash %s, which stays", action.SourcePath, action.TargetPath)
				}
				if action.Conflict {
					conflicts++
				}
			}
			if conflicts != pairs || (len(skips) == pairs) != tc.skipped {
				t.Errorf("conflicts = %d, skips %v; want %d conflicts", conflicts, skips, pairs)
			}
		})
	}
}

// A part whose new name another part still holds conflicts; it never trashes it
// (CORE-5042).
func TestOrganizeNeverTrashesAFileThePlanMoves(t *testing.T) {
	st, root := namingLibrary(t)
	var parts []ImportMediaFilePart
	for i, name := range []string{"Whole.mp4", "Whole - cd1.mp4", "Whole - cd2.mp4"} {
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		parts = append(parts, ImportMediaFilePart{SourceOrdinal: i + 1, File: ImportMediaFile{
			LibraryID: "library-local", Path: path, Title: "Whole", Container: "mp4", Codec: "h264",
			Class: MediaClassVideo, ContentFingerprint: HashMediaFilePath(path), OSHash: name}})
	}
	if _, _, err := st.ImportMediaFileParts(context.Background(), parts); err != nil {
		t.Fatal(err)
	}
	plan, moves, _ := planMoves(t, st, root, OrganizeOptions{Template: "{title}[ - cd{partOrdinal}].{ext}", CollisionPolicy: OrganizeCollisionTrashExisting}, nil)
	if len(moves) != 3 || !plan.HasConflicts {
		t.Fatalf("plan = %+v, want 3 moves with conflicts", plan.Actions)
	}
	for _, action := range plan.Actions {
		if action.TrashExisting {
			t.Errorf("%s would trash %s", action.SourcePath, action.TargetPath)
		}
	}
}

// A preset's name is used only when a scan reads it as the same item
// (CORE-5042).
func TestNameKeepsIdentity(t *testing.T) {
	numbered := sdk.ParsedMedia{Class: "a", Index: 5}
	sequenced := sdk.ParsedMedia{Class: "a", Sequence: "2", Index: 5, IndexEnd: 6}
	whole := sdk.ParsedMedia{Class: "b"}
	part := func(n int) sdk.ParsedMedia { return sdk.ParsedMedia{Class: "b", PartGroup: "g", Index: n} }
	fields := func(class, sequence, index, end string) map[string]string {
		return map[string]string{"class": class, "sequence": sequence, "index": index, "index-end": end}
	}
	for _, tc := range []struct {
		name         string
		current, new sdk.ParsedMedia
		fields       map[string]string
		part         int
		want         bool
	}{
		{"same", numbered, numbered, fields("a", "", "5", ""), 0, true},
		{"becomes another class", numbered, whole, fields("a", "", "5", ""), 0, false},
		{"loses its sequence", sequenced, sdk.ParsedMedia{Class: "a", Index: 5, IndexEnd: 6}, fields("a", "2", "5", "6"), 0, false},
		{"corrected sequence", sequenced, sdk.ParsedMedia{Class: "a", Sequence: "3", Index: 5, IndexEnd: 6}, fields("a", "2", "5", "6"), 0, true},
		{"loses the end of its range", sequenced, sdk.ParsedMedia{Class: "a", Sequence: "2", Index: 5}, fields("a", "2", "5", "6"), 0, false},
		{"corrected index", numbered, sdk.ParsedMedia{Class: "a", Index: 7}, fields("a", "", "7", ""), 0, true},
		{"class set by hand", whole, whole, fields("a", "", "", ""), 0, true},
		{"same part", part(2), part(2), fields("b", "", "", ""), 2, true},
		{"another part's number", part(3), part(2), fields("b", "", "", ""), 2, false},
		{"loses its part number", part(1), whole, fields("b", "", "", ""), 0, false},
		{"part named by its catalog order", whole, part(1), fields("b", "", "", ""), 1, true},
		{"loses its year", sdk.ParsedMedia{Class: "a", Year: 2003}, sdk.ParsedMedia{Class: "a"}, fields("a", "", "", ""), 0, false},
		{"corrected year", sdk.ParsedMedia{Class: "a", Year: 2003}, sdk.ParsedMedia{Class: "a", Year: 2004}, fields("a", "", "", ""), 0, true},
		{"unreadable", whole, sdk.ParsedMedia{}, fields("b", "", "", ""), 0, false},
		{"unreadable before and after", sdk.ParsedMedia{}, sdk.ParsedMedia{}, fields("b", "", "", ""), 0, true},
	} {
		parse := func(path string) (sdk.ParsedMedia, bool) {
			parsed := map[string]sdk.ParsedMedia{"old": tc.current, "new": tc.new}[path]
			return parsed, parsed.Class != ""
		}
		if got := nameKeepsIdentity(parse, "old", "new", tc.fields, tc.part); got != tc.want {
			t.Errorf("%s: nameKeepsIdentity = %v, want %v", tc.name, got, tc.want)
		}
	}
}
