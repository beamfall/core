package store

import (
	"context"
	"os"
	"path/filepath"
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
