package graph

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
)

const fixMatchParentMutation = `mutation($mediaID: String!, $sequence: String, $index: Int, $parentKey: String) {
	fixMatch(mediaID: $mediaID, pluginID: "demo", scraperID: "lookup", candidateID: "42", sequence: $sequence, index: $index, parentKey: $parentKey) { title }
}`

const fixMatchParentPreview = `query($mediaID: String!, $sequence: String, $index: Int, $parentKey: String) {
	fixMatchPreview(mediaID: $mediaID, pluginID: "demo", scraperID: "lookup", candidateID: "42", sequence: $sequence, index: $index, parentKey: $parentKey) { field proposed }
}`

type parentTestEngine struct {
	identifyTestEngine
	parents []string
}

func (e *parentTestEngine) Lookup(_ context.Context, _ plugin.ScraperSpec, id string, vars ...scrape.Variables) (scrape.Result, error) {
	e.parents = append(e.parents, vars[0].Parent)
	return scrape.Result{ID: id, Fields: map[string]any{"title": "Track on " + vars[0].Parent}}, nil
}

func TestFixMatchCarriesParentKey(t *testing.T) {
	handler, st := newIdentifyTestHandler(t)
	engine := &parentTestEngine{}
	handler.SetIdentify(identify.NewService(engine, handler.plugins, st))
	ctx := t.Context()
	item, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: "library-local", Path: "/fixtures/01-02 Song.flac", Title: "Original",
		Container: "flac", Codec: "flac", ContentFingerprint: "sha256:parent",
	})
	if err != nil {
		t.Fatal(err)
	}
	vars := map[string]any{"mediaID": string(item.ID), "sequence": "1", "index": 2, "parentKey": "release-a"}

	var preview []FixMatchFieldDiff
	execGraph(t, handler, authorizeManager, fixMatchParentPreview, vars, "fixMatchPreview", &preview)
	var matched MediaInfo
	execGraph(t, handler, authorizeManager, fixMatchParentMutation, vars, "fixMatch", &matched)
	if !slices.Equal(engine.parents, []string{"release-a", "release-a"}) || matched.Title != "Track on release-a" {
		t.Fatalf("lookup parents = %q, title %q; want release-a for preview and apply", engine.parents, matched.Title)
	}
	var metadata MediaMetadataInfo
	execGraph(t, handler, authorizeManager, `query($mediaID: String!) { mediaMetadata(mediaID: $mediaID) { operatorOrdinal { sequence index parentKey } } }`,
		vars, "mediaMetadata", &metadata)
	if metadata.OperatorOrdinal == nil || *metadata.OperatorOrdinal != (MediaOrdinalInfo{Sequence: "1", Index: 2, ParentKey: "release-a"}) {
		t.Fatalf("editor ordinal = %+v, want the parent key", metadata.OperatorOrdinal)
	}
	if err := handler.identify.Refresh(ctx, item.ID); err != nil {
		t.Fatal(err)
	}
	if engine.parents[len(engine.parents)-1] != "release-a" {
		t.Fatalf("refresh lookup parent = %q, want the stored parent key", engine.parents[len(engine.parents)-1])
	}

	for name, bad := range map[string]map[string]any{
		"no ordinal":    {"mediaID": string(item.ID), "parentKey": "release-a"},
		"invalid key":   {"mediaID": string(item.ID), "index": 2, "parentKey": "a/b"},
		"oversized key": {"mediaID": string(item.ID), "index": 2, "parentKey": strings.Repeat("k", 256)},
	} {
		resp := postGraphJSON(t, handler, authorizeManager, fixMatchParentMutation, bad)
		if len(resp.Errors) == 0 || !strings.Contains(resp.Errors[0].Message, "parentKey") {
			t.Fatalf("%s: errors = %+v, want a parentKey refusal", name, resp.Errors)
		}
	}
}
