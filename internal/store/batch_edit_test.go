package store

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// feature:batch-edit — per-item batch field edit (CORE-3135): a preview of
// many rows with different values per row writes nothing, apply writes each
// value at the manual tier so a rescan keeps it, a refused row fails alone,
// and the batch undoes as one unit.


func TestBatchEditPreviewOfManyRowsWritesNothing(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	ids := importBulkEditMedia(t, st, 200, 0)
	items := make([]BatchEditItem, len(ids))
	for i, id := range ids {
		title := fmt.Sprintf("Song %03d", i)
		items[i] = BatchEditItem{MediaID: id, Title: &title, Fields: []MediaField{
			{Name: "artist", Type: EntityFieldText, Text: fmt.Sprintf("Artist %03d", i)},
		}}
	}
	filter := LibraryFilter{AllLibraries: true}
	outcomes, err := st.BatchEditPreview(ctx, items, filter)
	if err != nil {
		t.Fatal(err)
	}
	if len(outcomes) != 200 {
		t.Fatalf("preview rows = %d, want 200", len(outcomes))
	}
	for i, out := range outcomes {
		if out.Problem != "" || out.MediaID != ids[i] {
			t.Fatalf("row %d = %#v, want an admissible diff for %s", i, out, ids[i])
		}
		if len(out.Old) != 1 || out.Old[0].Name != "title" || out.Old[0].Text != fmt.Sprintf("bulk-edit-media-%05d", i) {
			t.Fatalf("row %d old = %#v, want the current title only", i, out.Old)
		}
		if len(out.New) != 2 || out.New[0].Text != fmt.Sprintf("Song %03d", i) || out.New[1].Text != fmt.Sprintf("Artist %03d", i) {
			t.Fatalf("row %d new = %#v", i, out.New)
		}
	}
	media, err := st.Media(ctx, ids[7], filter)
	if err != nil {
		t.Fatal(err)
	}
	if media.Title != "bulk-edit-media-00007" {
		t.Fatalf("preview wrote the title: %q", media.Title)
	}
	if _, ok := fieldByName(t, st, ids[7])["artist"]; ok {
		t.Fatal("preview wrote the artist field")
	}
	if source, err := st.MediaFieldProvenance(ctx, ids[7], "artist"); err != nil || source != "" {
		t.Fatalf("preview recorded provenance %q (%v)", source, err)
	}
}

func TestBatchEditApplyWritesManualTierThatRescanKeeps(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	ids := importBulkEditMedia(t, st, 3, 0)
	filter := LibraryFilter{AllLibraries: true}
	if err := st.SetMediaFields(ctx, ids[0], []MediaField{{Name: "artist", Type: EntityFieldText, Text: "Old Artist"}}); err != nil {
		t.Fatal(err)
	}
	titleA, titleC, blank := "Title A", "Title C", "   "
	items := []BatchEditItem{
		{MediaID: ids[0], Title: &titleA, Fields: []MediaField{{Name: "artist", Type: EntityFieldText, Text: "Artist A"}}},
		{MediaID: ids[1], Title: &blank},
		{MediaID: "media-missing", Fields: []MediaField{{Name: "artist", Type: EntityFieldText, Text: "x"}}},
		{MediaID: ids[2], Title: &titleC, Fields: []MediaField{{Name: "artist", Type: EntityFieldText, Text: "Artist C"}}},
	}
	now := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	batch, outcomes, err := st.BatchEditApply(ctx, items, filter, now)
	if err != nil {
		t.Fatal(err)
	}
	if batch.ID == "" || batch.Kind != opKindBulkEdit || batch.Affected != 2 {
		t.Fatalf("batch = %#v, want 2 affected", batch)
	}
	wantProblems := []string{"", BatchEditProblemInvalidValue, BatchEditProblemUnknownMedia, ""}
	for i, out := range outcomes {
		if out.Problem != wantProblems[i] {
			t.Fatalf("outcome %d problem = %q, want %q", i, out.Problem, wantProblems[i])
		}
	}
	if len(outcomes[0].Old) != 2 || outcomes[0].Old[1].Text != "Old Artist" {
		t.Fatalf("outcome 0 old = %#v", outcomes[0].Old)
	}
	if media, _ := st.Media(ctx, ids[1], filter); media.Title != "bulk-edit-media-00001" {
		t.Fatalf("refused row changed: %q", media.Title)
	}
	for _, name := range []string{"title", "artist"} {
		if source, err := st.MediaFieldProvenance(ctx, ids[0], name); err != nil || source != MutationSourceManual {
			t.Fatalf("%s provenance = %q (%v), want manual", name, source, err)
		}
	}

	// A rescan writes below the manual tier: both values survive.
	rescanned := "rescanned"
	if err := st.UpdateMediaMetadata(ctx, ids[0], MediaMetadata{Title: &rescanned, Source: MutationSourceScan}); err != nil {
		t.Fatal(err)
	}
	if err := st.RefreshParserMediaFields(ctx, ids[0], ParserFieldRefresh{Fields: []MediaField{
		{Name: "artist", Type: EntityFieldText, Text: "Parsed Artist"},
	}}); err != nil {
		t.Fatal(err)
	}
	if media, _ := st.Media(ctx, ids[0], filter); media.Title != "Title A" {
		t.Fatalf("title after rescan = %q, want Title A", media.Title)
	}
	if got := fieldByName(t, st, ids[0])["artist"].Text; got != "Artist A" {
		t.Fatalf("artist after rescan = %q, want Artist A", got)
	}

	// The batch undoes as one unit: titles and fields come back.
	if _, err := st.UndoBatch(ctx, batch.ID, filter, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if media, _ := st.Media(ctx, ids[2], filter); media.Title != "bulk-edit-media-00002" {
		t.Fatalf("title after undo = %q", media.Title)
	}
	if got := fieldByName(t, st, ids[0])["artist"].Text; got != "Old Artist" {
		t.Fatalf("artist after undo = %q, want Old Artist", got)
	}
	if _, ok := fieldByName(t, st, ids[2])["artist"]; ok {
		t.Fatal("artist created by the batch survived undo")
	}
}

func TestBatchEditApplyWithNothingAdmissibleWritesNoBatch(t *testing.T) {
	st := openSeeded(t)
	batch, outcomes, err := st.BatchEditApply(context.Background(), []BatchEditItem{{MediaID: "media-missing"}},
		LibraryFilter{AllLibraries: true}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if batch.ID != "" || batch.Affected != 0 || len(outcomes) != 1 || outcomes[0].Problem != BatchEditProblemUnknownMedia {
		t.Fatalf("batch = %#v outcomes = %#v", batch, outcomes)
	}
	if _, err := st.BatchEditPreview(context.Background(), make([]BatchEditItem, MaxBatchEditItems+1), LibraryFilter{}); err == nil {
		t.Fatal("oversized preview accepted")
	}
}
