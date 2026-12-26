package store

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	audiobook "github.com/beamfall/plugin-audiobook"
)

// An Audiobookshelf file keeps the number of a series in its name. A write of
// another field leaves it, and a new number goes there (CORE-5150).
func TestWriteTagsKeepsSeriesNumbersInNames(t *testing.T) {
	const before = `{"title":"Old","series":["Aside #3","Ser #1"],"tags":["mine"]}`
	ctx, now := context.Background(), time.Unix(1700260000, 0)
	st, root := namingLibrary(t)
	if _, err := st.SetLibraryFileManagementPolicy(ctx, "library-local", FileManagementPolicy{
		TagWritebackMode: TagWritebackManualOnly, SidecarWritebackEnabled: true}, everyLibrary, now); err != nil {
		t.Fatal(err)
	}
	id := importFileOnDisk(t, st, "library-local", filepath.Join(root, "Book", "book.ogg"), "New", "a")
	if _, err := st.catalogW.Exec(`INSERT INTO entity(id,library_id,kind,title) VALUES ('s','library-local','series','Ser');
		INSERT INTO entity_relation(from_entity_id, relation, to_media_id, attributes) VALUES ('s','contains-book',?,'{"sequence":"1"}')`, id); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "Book", "metadata.json")
	writeAt(t, file, before)
	spec := audiobook.Bundle().FileManagement
	req := FilePlanRequest{LibraryID: "library-local", Kind: FilePlanWriteTags, MediaIDs: []MediaID{id}}

	write := func(want string, fields ...string) BulkOpBatch {
		t.Helper()
		plan := previewPlan(t, st, req, spec)
		var changed []string
		for _, act := range plan.Actions {
			for _, diff := range act.TagDiffs {
				changed = append(changed, diff.Field+": "+diff.OldValue+" -> "+diff.NewValue)
			}
		}
		if got := strings.Join(changed, ", "); got != strings.Join(fields, ", ") {
			t.Errorf("the plan shows %q, want %q", got, fields)
		}
		batch, err := applyPlan(st, req, spec, plan)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(file); err != nil || string(got) != want { //nolint:gosec // the test's own file.
			t.Errorf("the file holds %s, %v; want %s", got, err, want)
		}
		return batch
	}
	titled := strings.Replace(before, "Old", "New", 1)
	first := write(titled, "title: Old -> New")
	if _, err := st.catalogW.Exec(`UPDATE entity_relation SET attributes='{"sequence":"1.5"}' WHERE from_entity_id='s'`); err != nil {
		t.Fatal(err)
	}
	second := write("{\"title\":\"New\",\"series\":[\n    \"Aside #3\",\n    \"Ser #1.5\"\n  ],\"tags\":[\"mine\"]}", "seriesSequence: 1 -> 1.5")
	for _, batch := range []BulkOpBatch{second, first} {
		if left := undoPlan(t, st, batch); len(left) != 0 {
			t.Errorf("undo left %v", left)
		}
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != before { //nolint:gosec // the test's own file.
		t.Errorf("after undo the file holds %s, %v; want %s", got, err, before)
	}
}
