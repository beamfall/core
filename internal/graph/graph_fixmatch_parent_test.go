package graph

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	sdk "github.com/beamfall/plugin-sdk"

	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/l10n"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
)

const fixMatchParentPreviewQuery = `query($mediaID: String!, $parentKey: String, $sequence: String, $index: Int) {
	fixMatchPreview(mediaID: $mediaID, pluginID: "demo", scraperID: "lookup", candidateID: "42", sequence: $sequence, index: $index, parentKey: $parentKey) { field }
}`

const fixMatchParentMutation = `mutation($mediaID: String!, $parentKey: String, $sequence: String, $index: Int) {
	fixMatch(mediaID: $mediaID, pluginID: "demo", scraperID: "lookup", candidateID: "42", sequence: $sequence, index: $index, parentKey: $parentKey) { title }
}`

// A Fix Match on a parent row (CORE-3814) checks the parentKey and the
// ordinal against the candidate's child listings before it looks anything
// up, then keeps the parent with the stored ordinal.
func TestFixMatchParentKeyIsCheckedAgainstTheChildListings(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.RequestURI() {
		case "/api/v1/candidates/42/groups":
			http.ServeFile(w, r, "testdata/fix-match-children/level-1.json")
		case "/api/v1/candidates/42/groups/0/items/0?index=0":
			// The shared level-2 rows plus one the source left unnumbered.
			_, _ = w.Write([]byte(`[
				{"key":27,"name":"Opening","number":2,"index":1},
				{"key":"finale","name":"Finale","index":"3"},
				{"key":"hidden","name":"Hidden track","number":5}
			]`))
		case "/api/v1/title/42":
			_, _ = w.Write([]byte(`{"name":"Opening","overview":"From the chosen group","year":2023}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	handler, st := newIdentifyTestHandler(t, func(bundle *plugin.Bundle) {
		spec := &bundle.Scrapers[0]
		spec.MinRequestIntervalMS = 1
		spec.Children = []sdk.ChildListing{
			{
				Level: "group", ListTemplate: "/candidates/{id}/groups",
				ItemsPath: "data.groups[?type.type=official]", Key: "key", Label: "name",
				Sequence: "number", Index: "index", MaxItems: 2,
			},
			{
				Level: "item", ListTemplate: "/candidates/{id}/groups/{parent}/items/{sequence}?index={index}",
				ItemsPath: "$", Key: "key", Label: "name", Sequence: "number", Index: "index",
			},
		}
	})
	engine := scrape.New(scrape.WithInsecureLoopback())
	handler.SetIdentify(identify.NewService(engine, fixtureScraperBundles{handler.plugins, server.URL + "/api/v1"}, st))
	library, err := st.CreateLibrary(t.Context(), "Parent fixture", false, "demo", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	media, _, err := st.ImportMediaFile(t.Context(), store.ImportMediaFile{
		LibraryID: library.ID, Path: "/fixtures/parent.mkv", Title: "Parent",
		Container: "mkv", Codec: "h264", ContentFingerprint: "sha256:parent",
	})
	if err != nil {
		t.Fatal(err)
	}
	vars := func(parent, sequence, index any) map[string]any {
		return map[string]any{"mediaID": string(media.ID), "parentKey": parent, "sequence": sequence, "index": index}
	}

	for _, tc := range []struct {
		name                    string
		parent, sequence, index any
		message                 string
	}{
		{name: "unknown parent", parent: "missing", sequence: "2", index: 1, message: "parentKey was not returned by the previous level"},
		{name: "invalid parent", parent: "a/b", sequence: "2", index: 1, message: "invalid parentKey"},
		{name: "empty parent", parent: "", sequence: "2", index: 1, message: "invalid parentKey"},
		{name: "ordinal not under parent", parent: "0", sequence: "2", index: 9, message: "the chosen parent row lists no item with that sequence and index"},
		{name: "parent without ordinal", parent: "0", message: "parent row has no valid ordinal for this level"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, query := range []string{fixMatchParentPreviewQuery, fixMatchParentMutation} {
				resp := postGraphJSON(t, handler, authorizeManager, query, vars(tc.parent, tc.sequence, tc.index))
				if len(resp.Errors) != 1 || resp.Errors[0].Extensions.Code != ErrorCodeInvalid || resp.Errors[0].Message != tc.message {
					t.Fatalf("errors = %#v, want invalid %q", resp.Errors, tc.message)
				}
			}
		})
	}
	if ordinal, err := st.MediaOperatorOrdinal(t.Context(), media.ID); err != nil || ordinal != nil {
		t.Fatalf("ordinal after refusals = %+v, %v; want none", ordinal, err)
	}

	var diff []FixMatchFieldDiff
	execGraph(t, handler, authorizeManager, fixMatchParentPreviewQuery, vars("0", "2", 1), "fixMatchPreview", &diff)
	if len(diff) == 0 {
		t.Fatal("preview on a listed row proposed no change")
	}
	var applied MediaInfo
	execGraph(t, handler, authorizeManager, fixMatchParentMutation, vars("0", "2", 1), "fixMatch", &applied)
	if applied.Title != "Opening" {
		t.Fatalf("applied title = %q", applied.Title)
	}
	ordinal, err := st.MediaOperatorOrdinal(t.Context(), media.ID)
	if want := (store.MediaOrdinal{Sequence: "2", Index: 1, Parent: "0"}); err != nil || ordinal == nil || *ordinal != want {
		t.Fatalf("stored ordinal = %+v, %v; want %+v", ordinal, err, want)
	}
	// A row with no sequence matches an ordinal that names only its index.
	execGraph(t, handler, authorizeManager, fixMatchParentPreviewQuery, vars("0", nil, 3), "fixMatchPreview", &diff)

	// A row the source left unnumbered (CORE-4142) takes the index the
	// operator entered on its sequence, and the parent is kept with it.
	// Since an ordinal is already stored, apply via fixMatchPlan.
	const planQuery = `query($mediaID: String!, $parentKey: String, $sequence: String, $index: Int) {
		fixMatchPlan(mediaID: $mediaID, pluginID: "demo", scraperID: "lookup", candidateID: "42", sequence: $sequence, index: $index, parentKey: $parentKey) { planToken decisions { field value } }
	}`
	const plannedApply = `mutation($mediaID: String!, $parentKey: String, $sequence: String, $index: Int, $planToken: String, $requestID: String, $clearLocks: [String!]) {
		fixMatch(mediaID: $mediaID, pluginID: "demo", scraperID: "lookup", candidateID: "42", sequence: $sequence, index: $index, parentKey: $parentKey, planToken: $planToken, requestID: $requestID, clearLocks: $clearLocks) { title }
	}`
	var unnumberedPlan FixMatchPlanInfo
	execGraph(t, handler, authorizeManager, planQuery, vars("0", "5", 12), "fixMatchPlan", &unnumberedPlan)
	unnumberedVars := vars("0", "5", 12)
	unnumberedVars["planToken"], unnumberedVars["requestID"] = unnumberedPlan.PlanToken, "parent-planned-0000"
	unnumberedVars["clearLocks"] = []string{store.MediaOrdinalLockField}
	execGraph(t, handler, authorizeManager, plannedApply, unnumberedVars, "fixMatch", &applied)
	ordinal, err = st.MediaOperatorOrdinal(t.Context(), media.ID)
	if want := (store.MediaOrdinal{Sequence: "5", Index: 12, Parent: "0"}); err != nil || ordinal == nil || *ordinal != want {
		t.Fatalf("stored unnumbered-row ordinal = %+v, %v; want %+v", ordinal, err, want)
	}

	// A planned apply binds the parent: fixMatchPlan takes the same
	// parentKey, so its token matches the apply's (CORE-0707).
	var plan FixMatchPlanInfo
	execGraph(t, handler, authorizeManager, planQuery, vars("0", "2", 1), "fixMatchPlan", &plan)
	planned := vars("0", "2", 1)
	planned["planToken"], planned["requestID"] = plan.PlanToken, "parent-planned-0001"
	// The stored ordinal is the one planned decision; the new pick replaces it.
	if len(plan.Decisions) != 1 || plan.Decisions[0].Field != store.MediaOrdinalLockField {
		t.Fatalf("plan decisions = %+v, want the stored ordinal", plan.Decisions)
	}
	planned["clearLocks"] = []string{store.MediaOrdinalLockField}
	execGraph(t, handler, authorizeManager, plannedApply, planned, "fixMatch", &applied)
	ordinal, err = st.MediaOperatorOrdinal(t.Context(), media.ID)
	if want := (store.MediaOrdinal{Sequence: "2", Index: 1, Parent: "0"}); applied.Title != "Opening" || err != nil || ordinal == nil || *ordinal != want {
		t.Fatalf("planned parent apply = %q, ordinal %+v, %v; want Opening, %+v", applied.Title, ordinal, err, want)
	}
}

// Each apply-time parentKey refusal carries its own l10n key, so Assign can
// say whether the release, the track or the source is at fault (CORE-4143).
func TestFixMatchParentRefusalsCarryTheirOwnKeys(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		err  error
		want l10n.Key
	}{
		{"unknown parent", parentOrdinalError(scrape.ErrChildParentRow), l10n.FixMatchUnknownParent},
		{"ordinal not under parent", parentOrdinalError(identify.ErrOrdinalNotUnderParent), l10n.FixMatchOrdinalNotUnderParent},
		{"parent required", fixMatchLookupError(fmt.Errorf("lookup: %w", scrape.ErrLookupParentRequired)), l10n.FixMatchParentRequired},
	} {
		var le *l10n.Error
		if !errors.As(tc.err, &le) || le.Key != tc.want {
			t.Errorf("%s: error = %v, want key %s", tc.name, tc.err, tc.want)
			continue
		}
		if en := le.Localize("en"); en == string(tc.want) || en == "" {
			t.Errorf("%s: English text = %q, want catalog text", tc.name, en)
		}
	}
}
