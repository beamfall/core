package graph

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/manifest"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// feature:batch-edit — per-item batch field edit over GraphQL (CORE-3135):
// fields are checked against the item's plugin declaration, a bad row fails
// alone, preview writes nothing, and apply writes at the manual tier.

func newBatchEditFixture(t *testing.T) (*Handler, *store.Store, []store.MediaID) {
	t.Helper()
	st := storetest.Open(t)
	registry, err := newTestPluginRegistry([]plugin.Bundle{{
		ID:          "songbook",
		Version:     "1.0.0",
		DisplayName: plugin.L("Songbook"),
		MediaLabel:  plugin.L("Song"),
		MediaFields: []plugin.FieldSpec{
			{Name: "artist", Type: "text"},
			{Name: "track", Type: "number"},
			{Name: "singer-notes", Type: "text", Sensitive: true},
		},
		Layouts: []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(
		manifest.NewService(st, func() time.Time { return time.Unix(0, 0).UTC() }, registry),
		auth.NewService(st), st, registry,
	)
	ctx := context.Background()
	library, err := st.CreateLibrary(ctx, "Songbook", false, "songbook", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]store.MediaID, 4)
	for i := range ids {
		media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
			LibraryID: library.ID, Path: fmt.Sprintf("/srv/songs/%d.mp3", i), Title: fmt.Sprintf("file %d", i),
			Container: "mp3", Codec: "mp3", ContentFingerprint: fmt.Sprintf("fp-song-%d", i),
		})
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = media.ID
	}
	return handler, st, ids
}

func batchEditBody(op string, edits []map[string]any) string {
	field := "batchEditPreview(edits:$edits){ mediaID title problem old{ name value } new{ name type value } }"
	if op == "mutation" {
		field = "batchEditApply(edits:$edits){ batchID kind affected items{ mediaID problem new{ name value } } }"
	}
	body, _ := json.Marshal(map[string]any{
		"query":     op + "($edits:[BatchEditInput!]!){ " + field + " }",
		"variables": map[string]any{"edits": edits},
	})
	return string(body)
}

func batchEditFixtureEdits(ids []store.MediaID) []map[string]any {
	e := func(id store.MediaID, field string, value any) map[string]any {
		return map[string]any{"mediaID": string(id), "field": field, "value": value}
	}
	return []map[string]any{
		e(ids[0], "title", "Song A"), e(ids[0], "artist", "Artist A"), e(ids[0], "track", 3),
		e(ids[1], "genre", "rock"),
		e(ids[2], "track", "three"),
		e("media-nope", "artist", "x"),
		e(ids[3], "artist", "Artist D"), e(ids[3], "artist", "again"),
		e(ids[1], "singer-notes", "x"),
	}
}

func TestBatchEditPreviewReportsPerItemDiffAndProblems(t *testing.T) {
	handler, st, ids := newBatchEditFixture(t)
	raw := graphPost(t, handler, authorizeManager, batchEditBody("query", batchEditFixtureEdits(ids)))
	var resp struct {
		Data struct {
			BatchEditPreview []BatchEditChangeInfo `json:"batchEditPreview"`
		} `json:"data"`
		Errors []graphError `json:"errors"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil || len(resp.Errors) != 0 {
		t.Fatalf("preview: %v %s", err, raw)
	}
	rows := resp.Data.BatchEditPreview
	want := []struct{ id, problem string }{
		{string(ids[0]), ""},
		{string(ids[1]), batchEditProblemUnknownField},
		{string(ids[2]), store.BatchEditProblemInvalidValue},
		{"media-nope", store.BatchEditProblemUnknownMedia},
		{string(ids[3]), batchEditProblemDuplicateField},
	}
	if len(rows) != len(want) {
		t.Fatalf("rows = %#v", rows)
	}
	for i, w := range want {
		if rows[i].MediaID != w.id || rows[i].Problem != w.problem {
			t.Fatalf("row %d = %#v, want %s/%q", i, rows[i], w.id, w.problem)
		}
	}
	if rows[3].Title != "" {
		t.Fatalf("unknown media leaked a title: %#v", rows[3])
	}
	first := rows[0]
	if first.Title != "file 0" || len(first.Old) != 1 || first.Old[0].Value != "file 0" ||
		len(first.New) != 3 || first.New[0].Value != "Song A" || first.New[2].Type != "number" || first.New[2].Value != "3" {
		t.Fatalf("first row diff = %#v", first)
	}
	media, err := st.Media(context.Background(), ids[0], store.LibraryFilter{AllLibraries: true})
	if err != nil || media.Title != "file 0" {
		t.Fatalf("preview wrote the title: %q (%v)", media.Title, err)
	}
}

func TestBatchEditApplyWritesValidRowsAtManualTier(t *testing.T) {
	handler, st, ids := newBatchEditFixture(t)
	raw := graphPost(t, handler, authorizeManager, batchEditBody("mutation", batchEditFixtureEdits(ids)))
	var resp struct {
		Data struct {
			BatchEditApply BatchEditResultInfo `json:"batchEditApply"`
		} `json:"data"`
		Errors []graphError `json:"errors"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil || len(resp.Errors) != 0 {
		t.Fatalf("apply: %v %s", err, raw)
	}
	result := resp.Data.BatchEditApply
	if result.BatchID == "" || result.Kind != "bulk-edit" || result.Affected != 1 || len(result.Items) != 5 {
		t.Fatalf("apply result = %#v", result)
	}
	if result.Items[0].Problem != "" || result.Items[1].Problem != batchEditProblemUnknownField {
		t.Fatalf("apply items = %#v", result.Items)
	}
	ctx := context.Background()
	filter := store.LibraryFilter{AllLibraries: true}
	media, err := st.Media(ctx, ids[0], filter)
	if err != nil || media.Title != "Song A" {
		t.Fatalf("title = %q (%v), want Song A", media.Title, err)
	}
	for _, name := range []string{"title", "artist", "track"} {
		if source, err := st.MediaFieldProvenance(ctx, ids[0], name); err != nil || source != store.MutationSourceManual {
			t.Fatalf("%s provenance = %q (%v), want manual", name, source, err)
		}
	}
	fields, err := st.MediaFields(ctx, ids[3], filter)
	if err != nil || len(fields) != 0 {
		t.Fatalf("refused row was written: %#v (%v)", fields, err)
	}
}

func TestBatchEditIsManagerGatedAndBounded(t *testing.T) {
	handler, _, ids := newBatchEditFixture(t)
	edits := []map[string]any{{"mediaID": string(ids[0]), "field": "title", "value": "x"}}
	raw := graphPost(t, handler, authorizeViewer, batchEditBody("mutation", edits))
	var resp struct {
		Errors []graphError `json:"errors"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil || len(resp.Errors) == 0 {
		t.Fatalf("viewer apply was not refused: %s", raw)
	}
	many := make([]map[string]any, store.MaxBatchEditItems+1)
	for i := range many {
		many[i] = map[string]any{"mediaID": fmt.Sprintf("media-%d", i), "field": "title", "value": "x"}
	}
	raw = graphPost(t, handler, authorizeManager, batchEditBody("query", many))
	resp.Errors = nil
	if err := json.Unmarshal(raw, &resp); err != nil || len(resp.Errors) == 0 {
		t.Fatalf("oversized preview was accepted: %.200s", raw)
	}
}
