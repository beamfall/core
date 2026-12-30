package graph

import (
	"encoding/json"
	"testing"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// feature:batch-edit — the GraphQL surface of per-item batch edit: manager
// gated, per-row preview diffs, per-row apply results at the manual tier.

type batchEditResponse struct {
	Data struct {
		Preview []BatchEditDiffInfo   `json:"batchEditPreview"`
		Apply   []BatchEditResultInfo `json:"batchEditApply"`
	} `json:"data"`
	Errors []graphError `json:"errors"`
}

func TestBatchEditPreviewAndApplyOverGraphQL(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	vars := `"variables":{"items":[` +
		`{"mediaID":"media-alpha","field":"title","value":"Renamed"},` +
		`{"mediaID":"media-alpha","field":"genre","value":"not declared"},` +
		`{"mediaID":"media-alpha","field":"year","value":"1984"}]}`

	var preview batchEditResponse
	raw := graphPost(t, handler, authorizeManager,
		`{"query":"query($items:[BatchEditItemInput!]!){ batchEditPreview(items:$items){ mediaID field old new error } }",`+vars+`}`)
	if err := json.Unmarshal(raw, &preview); err != nil || len(preview.Errors) != 0 {
		t.Fatalf("preview: %v %#v (%s)", err, preview.Errors, raw)
	}
	got := preview.Data.Preview
	if len(got) != 3 || got[0].New != "Renamed" || got[0].Error != "" || got[1].Error == "" || got[2].New != "1984" {
		t.Fatalf("preview = %#v", got)
	}
	before, err := st.Media(t.Context(), "media-alpha", store.LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil || before.Title == "Renamed" || before.Year == 1984 {
		t.Fatalf("preview wrote: %#v %v", before, err)
	}

	var apply batchEditResponse
	raw = graphPost(t, handler, authorizeManager,
		`{"query":"mutation($items:[BatchEditItemInput!]!){ batchEditApply(items:$items){ mediaID field ok error } }",`+vars+`}`)
	if err := json.Unmarshal(raw, &apply); err != nil || len(apply.Errors) != 0 {
		t.Fatalf("apply: %v %#v (%s)", err, apply.Errors, raw)
	}
	res := apply.Data.Apply
	if len(res) != 3 || !res[0].OK || res[1].OK || res[1].Error == "" || !res[2].OK {
		t.Fatalf("apply = %#v", res)
	}
	after, err := st.Media(t.Context(), "media-alpha", store.LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil || after.Title != "Renamed" || after.Year != 1984 {
		t.Fatalf("after apply = %#v %v", after, err)
	}
}

func TestBatchEditRequiresManagerRoleAndBound(t *testing.T) {
	t.Parallel()
	handler := newTestHandler(t)
	var resp response
	raw := graphPost(t, handler, authorizeViewer,
		`{"query":"mutation($items:[BatchEditItemInput!]!){ batchEditApply(items:$items){ ok } }","variables":{"items":[{"mediaID":"media-alpha","field":"title","value":"x"}]}}`)
	if err := json.Unmarshal(raw, &resp); err != nil || len(resp.Errors) != 1 || resp.Errors[0].Message != "manager role required" {
		t.Fatalf("viewer response = %s", raw)
	}
	items := make([]map[string]string, store.MaxBatchEditItems+1)
	for i := range items {
		items[i] = map[string]string{"mediaID": "media-alpha", "field": "title", "value": "x"}
	}
	body, _ := json.Marshal(map[string]any{
		"query":     `mutation($items:[BatchEditItemInput!]!){ batchEditApply(items:$items){ ok } }`,
		"variables": map[string]any{"items": items},
	})
	raw = graphPost(t, handler, authorizeManager, string(body))
	resp = response{}
	if err := json.Unmarshal(raw, &resp); err != nil || len(resp.Errors) != 1 {
		t.Fatalf("oversize response = %s", raw)
	}
}
