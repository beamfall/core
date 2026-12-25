package graph

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/l10n"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
)

const fixMatchOrdinalMutation = `mutation($mediaID: String!, $candidateID: String!, $sequence: String, $index: Int, $planToken: String, $requestID: String, $keepLocks: [String!], $clearLocks: [String!]) {
	fixMatch(mediaID: $mediaID, pluginID: "demo", scraperID: "lookup", candidateID: $candidateID, sequence: $sequence, index: $index, planToken: $planToken, requestID: $requestID, keepLocks: $keepLocks, clearLocks: $clearLocks) { title }
}`

const fixMatchOrdinalPlanQuery = `query($mediaID: String!, $candidateID: String!, $sequence: String, $index: Int) {
	fixMatchPlan(mediaID: $mediaID, pluginID: "demo", scraperID: "lookup", candidateID: $candidateID, sequence: $sequence, index: $index) { planToken decisions { field value } }
}`

const fixMatchOrdinalPreview = `query($mediaID: String!, $candidateID: String!, $sequence: String, $index: Int, $clearLocks: [String!]) {
	fixMatchPreview(mediaID: $mediaID, pluginID: "demo", scraperID: "lookup", candidateID: $candidateID, sequence: $sequence, index: $index, clearLocks: $clearLocks) { field proposed }
}`

const clearMediaOrdinalMutation = `mutation($mediaID: String!) { clearMediaOrdinal(mediaID: $mediaID) }`
const setMediaOrdinalMutation = `mutation($mediaID: String!, $sequence: String, $index: Int) { setMediaOrdinal(mediaID: $mediaID, sequence: $sequence, index: $index) }`
const mediaOrdinalMetadataQuery = `query($mediaID: String!) { mediaMetadata(mediaID: $mediaID) { operatorOrdinal { sequence index } } }`

type ordinalTestParser struct{}

func (ordinalTestParser) ParsedMediaTitle(context.Context, store.MediaID, string) (string, error) {
	return "", nil
}

func (ordinalTestParser) ParsedMediaOrdinal(context.Context, store.MediaID, string) (string, int, error) {
	return "1", 3, nil
}

type ordinalTestEngine struct {
	identifyTestEngine
	lookedUp []store.MediaOrdinal
}

func (e *ordinalTestEngine) Lookup(_ context.Context, _ plugin.ScraperSpec, id string, vars ...scrape.Variables) (scrape.Result, error) {
	ordinal := store.MediaOrdinal{Sequence: vars[0].Sequence, Index: vars[0].Index}
	e.lookedUp = append(e.lookedUp, ordinal)
	if id == "failed-lookup" {
		return scrape.Result{}, errors.New("injected lookup failure")
	}
	result := scrape.Result{ID: id, Fields: map[string]any{"title": fmt.Sprintf("Sequence %s, index %d", ordinal.Sequence, ordinal.Index)}}
	if id == "failed-hydration" {
		result.Entities = []scrape.EntityResult{{Kind: "group", Name: "Hydrated group"}}
	}
	return result, nil
}

func (*ordinalTestEngine) ResolveID(_ context.Context, _ plugin.ScraperSpec, _, id string, _ ...scrape.Variables) (string, error) {
	return id, nil
}

func newOrdinalTestService(engine *ordinalTestEngine, bundles identify.Bundles, st *store.Store) *identify.Service {
	service := identify.NewService(engine, bundles, st)
	service.SetMediaTitles(ordinalTestParser{})
	return service
}

func TestFixMatchOperatorOrdinalFollowsMedia(t *testing.T) {
	handler, st := newIdentifyTestHandler(t)
	engine := &ordinalTestEngine{}
	service := newOrdinalTestService(engine, handler.plugins, st)
	handler.SetIdentify(service)
	ctx := t.Context()
	imported := store.ImportMediaFile{
		LibraryID: "library-local", Path: "/fixtures/S01E03.mkv", Title: "Original",
		Container: "mkv", Codec: "h264", ContentFingerprint: "sha256:ordinal",
	}
	item, file, err := st.ImportMediaFile(ctx, imported)
	if err != nil {
		t.Fatal(err)
	}
	vars := map[string]any{"mediaID": string(item.ID), "candidateID": "42", "sequence": "2", "index": 5}
	want := store.MediaOrdinal{Sequence: "2", Index: 5}
	parsed := store.MediaOrdinal{Sequence: "1", Index: 3}
	assertLookup := func(want store.MediaOrdinal) {
		t.Helper()
		if len(engine.lookedUp) == 0 || engine.lookedUp[len(engine.lookedUp)-1] != want {
			t.Fatalf("lookups = %v, want last lookup %+v", engine.lookedUp, want)
		}
	}

	var preview []FixMatchFieldDiff
	execGraph(t, handler, authorizeManager, fixMatchOrdinalPreview, vars, "fixMatchPreview", &preview)
	assertLookup(want)
	if preview[0].Proposed != "Sequence 2, index 5" {
		t.Fatalf("preview = %+v", preview)
	}
	var metadata MediaMetadataInfo
	execGraph(t, handler, authorizeManager, mediaOrdinalMetadataQuery, vars, "mediaMetadata", &metadata)
	if metadata.OperatorOrdinal != nil {
		t.Fatalf("preview saved ordinal %+v", metadata.OperatorOrdinal)
	}

	var matched MediaInfo
	execGraph(t, handler, authorizeManager, fixMatchOrdinalMutation, vars, "fixMatch", &matched)
	assertLookup(want)
	if matched.Title != "Sequence 2, index 5" {
		t.Fatalf("applied title = %q", matched.Title)
	}
	execGraph(t, handler, authorizeManager, mediaOrdinalMetadataQuery, vars, "mediaMetadata", &metadata)
	if metadata.OperatorOrdinal == nil || *metadata.OperatorOrdinal != (MediaOrdinalInfo{Sequence: "2", Index: 5}) {
		t.Fatalf("editor ordinal = %+v", metadata.OperatorOrdinal)
	}
	var locks []FixMatchLockedFieldInfo
	execGraph(t, handler, authorizeManager, `query($mediaID: String!) { fixMatchLockedFields(mediaID: $mediaID) { field value } }`,
		vars, "fixMatchLockedFields", &locks)
	if !slices.Contains(locks, FixMatchLockedFieldInfo{Field: "ordinal", Value: "2 / 5"}) {
		t.Fatalf("preview's locked fields = %+v", locks)
	}
	export, err := st.ExportCatalog(ctx, managerScope().LibraryFilter())
	if err != nil {
		t.Fatal(err)
	}
	exported := slices.IndexFunc(export.Media, func(row store.ExportedMedia) bool { return row.Media.ID == item.ID })
	if exported < 0 || export.Media[exported].OperatorOrdinal == nil || *export.Media[exported].OperatorOrdinal != want {
		t.Fatalf("catalog export omitted ordinal for %s", item.ID)
	}

	assertRefresh := func() {
		t.Helper()
		if err := service.Refresh(ctx, item.ID); err != nil {
			t.Fatal(err)
		}
		assertLookup(want)
	}
	rescanned, _, err := st.ImportMediaFile(ctx, imported)
	if err != nil || rescanned.ID != item.ID {
		t.Fatalf("rescan = %s, %v, want %s", rescanned.ID, err, item.ID)
	}
	assertRefresh()
	parserFields := []store.MediaField{{Name: "sequence", Type: store.EntityFieldText, Text: "1"}, {Name: "index", Type: store.EntityFieldNumber, Number: 3}}
	if err := st.RefreshParserMediaFields(ctx, item.ID, store.ParserFieldRefresh{Fields: parserFields}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertMediaFieldsWithSource(ctx, item.ID, parserFields, store.MutationSourceScan); err != nil {
		t.Fatal(err)
	}
	assertRefresh()

	bundle, ok := handler.plugins.Bundle("demo")
	if !ok {
		t.Fatal("demo plugin missing")
	}
	bundle.Version = "0.2.0"
	upgraded, err := newTestPluginRegistry([]plugin.Bundle{bundle})
	if err != nil {
		t.Fatal(err)
	}
	service = newOrdinalTestService(engine, upgraded, st)
	handler.SetIdentify(service)
	assertRefresh()

	imported.Path = "/moved/renamed-S01E03.mkv"
	moved, _, err := st.ImportMediaFile(ctx, imported)
	if err != nil || moved.ID != item.ID {
		t.Fatalf("renamed item = %s, %v, want %s", moved.ID, err, item.ID)
	}
	assertRefresh()
	// Other bytes at another path are another Media; the same path would keep
	// this Media under new bytes (CORE-0369).
	imported.Path = "/other/different-S01E03.mkv"
	imported.ContentFingerprint = "sha256:different"
	different, _, err := st.ImportMediaFile(ctx, imported)
	if err != nil || different.ID == item.ID {
		t.Fatalf("different content = %s, %v", different.ID, err)
	}
	if err := service.Apply(ctx, different.ID, "demo", "lookup", "42"); err != nil {
		t.Fatal(err)
	}
	assertLookup(parsed)

	var cleared bool
	execGraph(t, handler, authorizeManager, clearMediaOrdinalMutation, vars, "clearMediaOrdinal", &cleared)
	if !cleared {
		t.Fatal("ordinal was not cleared")
	}
	execGraph(t, handler, authorizeManager, mediaOrdinalMetadataQuery, vars, "mediaMetadata", &metadata)
	if metadata.OperatorOrdinal != nil {
		t.Fatalf("after clear, editor ordinal = %+v", metadata.OperatorOrdinal)
	}
	if err := service.Refresh(ctx, item.ID); err != nil {
		t.Fatal(err)
	}
	assertLookup(parsed)
	if pinned, found, err := st.MatchPinned(ctx, file.ContentFingerprint); err != nil || !found || !pinned {
		t.Fatalf("match pin after clear = %v, %v, %v", pinned, found, err)
	}
}

func TestFixMatchOperatorOrdinalKeepClearAndFailure(t *testing.T) {
	handler, st := newIdentifyTestHandler(t)
	engine := &ordinalTestEngine{}
	handler.SetIdentify(newOrdinalTestService(engine, handler.plugins, st))
	ctx := t.Context()
	const id = "media-alpha"
	want := store.MediaOrdinal{Sequence: "2", Index: 5}
	parsed := store.MediaOrdinal{Sequence: "1", Index: 3}
	set := map[string]any{"mediaID": id, "candidateID": "42", "sequence": "2", "index": 5}
	planSeq := 0
	withPlan := func(t *testing.T, vars map[string]any, keepOrdinal bool) map[string]any {
		t.Helper()
		planVars := map[string]any{"mediaID": vars["mediaID"], "candidateID": vars["candidateID"]}
		if v, ok := vars["sequence"]; ok {
			planVars["sequence"] = v
		}
		if v, ok := vars["index"]; ok {
			planVars["index"] = v
		}
		var plan FixMatchPlanInfo
		execGraph(t, handler, authorizeManager, fixMatchOrdinalPlanQuery, planVars, "fixMatchPlan", &plan)
		out := maps.Clone(vars)
		if len(plan.Decisions) == 0 {
			return out
		}
		planSeq++
		out["planToken"] = plan.PlanToken
		out["requestID"] = fmt.Sprintf("ordinal-plan-%04d", planSeq)
		if keepOrdinal {
			out["keepLocks"] = []string{store.MediaOrdinalLockField}
			out["clearLocks"] = []string{}
		} else {
			out["keepLocks"] = []string{}
			out["clearLocks"] = []string{store.MediaOrdinalLockField}
		}
		return out
	}
	apply := func(t *testing.T, vars map[string]any) {
		t.Helper()
		var matched MediaInfo
		execGraph(t, handler, authorizeManager, fixMatchOrdinalMutation, vars, "fixMatch", &matched)
	}
	assertStored := func(t *testing.T, want *store.MediaOrdinal) {
		t.Helper()
		got, err := st.MediaOperatorOrdinal(ctx, id)
		if err != nil || (got == nil) != (want == nil) || (want != nil && *got != *want) {
			t.Fatalf("stored ordinal = %+v, %v, want %+v", got, err, want)
		}
	}
	for _, failure := range []string{"failed-lookup", "failed-hydration"} {
		t.Run(failure, func(t *testing.T) {
			attempt := maps.Clone(set)
			attempt["candidateID"], attempt["sequence"] = failure, "9"
			for _, previous := range []*store.MediaOrdinal{nil, &want} {
				var plannedAttempt map[string]any
				if previous != nil {
					apply(t, withPlan(t, set, false))
					plannedAttempt = withPlan(t, attempt, true)
				} else {
					plannedAttempt = attempt
				}
				before := len(engine.lookedUp)
				resp := postGraphJSON(t, handler, authorizeManager, fixMatchOrdinalMutation, plannedAttempt)
				if len(resp.Errors) != 1 || resp.Errors[0].Extensions.Code != ErrorCodeInternal ||
					len(engine.lookedUp) != before+1 || engine.lookedUp[before] != (store.MediaOrdinal{Sequence: "9", Index: 5}) {
					t.Fatalf("failure response = %+v, lookups = %v", resp.Errors, engine.lookedUp)
				}
				assertStored(t, previous)
			}
			var cleared bool
			execGraph(t, handler, authorizeManager, clearMediaOrdinalMutation, set, "clearMediaOrdinal", &cleared)
		})
	}

	for _, tc := range []struct {
		name        string
		candidate   string
		locks       []string
		keepOrdinal bool
		lookup      store.MediaOrdinal
		stored      *store.MediaOrdinal
	}{
		{"same candidate", "42", nil, true, want, &want},
		{"different candidate", "43", nil, false, parsed, nil},
		{"explicit clear", "42", []string{"ordinal"}, false, parsed, nil},
		{"explicitly keep", "43", []string{}, true, want, &want},
	} {
		t.Run(tc.name, func(t *testing.T) {
			apply(t, withPlan(t, set, false))
			vars := map[string]any{"mediaID": id, "candidateID": tc.candidate}
			if tc.locks != nil {
				vars["clearLocks"] = tc.locks
			}
			// The preview takes the same variables and must look up what Apply
			// will, without touching the stored ordinal.
			var diffs []FixMatchFieldDiff
			execGraph(t, handler, authorizeManager, fixMatchOrdinalPreview, vars, "fixMatchPreview", &diffs)
			if got := engine.lookedUp[len(engine.lookedUp)-1]; got != tc.lookup {
				t.Fatalf("preview lookup = %+v, want %+v", got, tc.lookup)
			}
			assertStored(t, &want)
			apply(t, withPlan(t, vars, tc.keepOrdinal))
			if got := engine.lookedUp[len(engine.lookedUp)-1]; got != tc.lookup {
				t.Fatalf("lookup = %+v, want %+v", got, tc.lookup)
			}
			assertStored(t, tc.stored)
			if tc.stored != nil {
				var cleared bool
				execGraph(t, handler, authorizeManager, clearMediaOrdinalMutation, set, "clearMediaOrdinal", &cleared)
			}
		})
	}

	partial := map[string]any{"mediaID": id, "candidateID": "42", "index": 0}
	apply(t, partial)
	assertStored(t, &store.MediaOrdinal{})
}

func TestFixMatchOperatorOrdinalValidationAndAccess(t *testing.T) {
	handler, _ := newIdentifyTestHandler(t)
	for _, tc := range []struct {
		field string
		value any
		want  string
	}{
		{"index", -1, "L’indice doit être un entier compris entre 0 et 2147483647."},
		{"sequence", strings.Repeat("é", 33), "La séquence doit être une chaîne de 32 caractères au maximum."},
	} {
		for _, query := range []string{fixMatchOrdinalMutation, fixMatchOrdinalPreview} {
			resp := postGraphJSON(t, handler, func(req *http.Request) {
				authorizeManager(req)
				*req = *req.WithContext(l10n.WithLocale(req.Context(), "fr"))
			}, query, map[string]any{"mediaID": "media-alpha", "candidateID": "42", tc.field: tc.value})
			if len(resp.Errors) != 1 || resp.Errors[0].Extensions.Code != ErrorCodeInvalid || resp.Errors[0].Message != tc.want {
				t.Fatalf("invalid %s = %+v, want %q", tc.field, resp.Errors, tc.want)
			}
		}
	}
	for _, query := range []string{fixMatchOrdinalMutation, fixMatchOrdinalPreview, clearMediaOrdinalMutation, setMediaOrdinalMutation, mediaOrdinalMetadataQuery} {
		for _, tc := range []struct {
			id        string
			authorize func(*http.Request)
			code      ErrorCode
		}{
			{"media-alpha", authorizeViewer, ErrorCodeForbidden},
			{"media-archive", authorizeManager, ErrorCodeNotFound},
		} {
			resp := postGraphJSON(t, handler, tc.authorize, query, map[string]any{"mediaID": tc.id, "candidateID": "42", "index": 5})
			if len(resp.Errors) != 1 || resp.Errors[0].Extensions.Code != tc.code {
				t.Fatalf("%s with %s = %+v, want %s", query, tc.id, resp.Errors, tc.code)
			}
		}
	}
}

// CORE-3133: a library move sets the operator ordinal without a candidate; a
// rescan keeps it, the caller must manage the Library, and a missing ordinal is
// refused.
func TestSetMediaOrdinalWithoutCandidateSurvivesRescan(t *testing.T) {
	handler, st := newIdentifyTestHandler(t)
	handler.SetIdentify(newOrdinalTestService(&ordinalTestEngine{}, handler.plugins, st))
	ctx := t.Context()
	const id = "media-alpha"
	vars := map[string]any{"mediaID": id, "sequence": "2", "index": 7}

	var set bool
	execGraph(t, handler, authorizeManager, setMediaOrdinalMutation, vars, "setMediaOrdinal", &set)
	if !set {
		t.Fatal("ordinal was not set")
	}
	want := store.MediaOrdinal{Sequence: "2", Index: 7}
	assertStored := func() {
		t.Helper()
		got, err := st.MediaOperatorOrdinal(ctx, id)
		if err != nil || got == nil || *got != want {
			t.Fatalf("stored ordinal = %+v, %v, want %+v", got, err, want)
		}
	}
	assertStored()
	if err := st.RefreshParserMediaFields(ctx, id, store.ParserFieldRefresh{}); err != nil {
		t.Fatal(err)
	}
	assertStored()

	// A second write replaces the first.
	vars["index"] = 8
	execGraph(t, handler, authorizeManager, setMediaOrdinalMutation, vars, "setMediaOrdinal", &set)
	want.Index = 8
	assertStored()

	resp := postGraphJSON(t, handler, authorizeViewer, setMediaOrdinalMutation, vars)
	if len(resp.Errors) != 1 || resp.Errors[0].Extensions.Code != ErrorCodeForbidden {
		t.Fatalf("viewer set = %+v", resp.Errors)
	}
	resp = postGraphJSON(t, handler, authorizeManager, setMediaOrdinalMutation, map[string]any{"mediaID": id})
	if len(resp.Errors) != 1 || resp.Errors[0].Extensions.Code != ErrorCodeInvalid {
		t.Fatalf("empty set = %+v", resp.Errors)
	}
	assertStored()
}
