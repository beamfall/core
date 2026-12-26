package graph

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
)

const (
	fixMatchPlanTestQuery = `query($mediaID: String!) {
		fixMatchPlan(mediaID: $mediaID, pluginID: "demo", scraperID: "lookup", candidateID: "42") { planToken decisions { field value } }
	}`
	fixMatchPlannedApplyTestMutation = `mutation($mediaID: String!, $planToken: String, $requestID: String, $keepLocks: [String!], $clearLocks: [String!]) {
		fixMatch(mediaID: $mediaID, pluginID: "demo", scraperID: "lookup", candidateID: "42",
			planToken: $planToken, requestID: $requestID, keepLocks: $keepLocks, clearLocks: $clearLocks) { title summary year }
	}`
)

// A planned Fix Match enumerates every manual lock, refuses a stale plan or
// an inexhaustive decision set with nothing written, and replays one
// operation for a repeated requestID (CORE-0707).
func TestFixMatchPlanIsStaleSafeExhaustiveAndIdempotent(t *testing.T) {
	handler, st := newIdentifyTestHandler(t)
	service := identify.NewService(&rematchTestEngine{}, handler.plugins, st)
	service.SetAutoStores(st, st)
	service.RegisterScorer("demo", fixedScorer{scores: map[string]float64{"42": 1}}, 0.75)
	handler.SetIdentify(service)
	ctx := t.Context()
	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: "library-local", Path: "/fixtures/planned.mkv", Title: "Previous Title",
		Container: "mkv", Codec: "h264", ContentFingerprint: "sha256:planned",
	})
	if err != nil {
		t.Fatal(err)
	}
	title, summary := "Operator Title", "Operator Summary"
	if err := st.UpdateMediaMetadata(ctx, media.ID, store.MediaMetadata{Title: &title, Summary: &summary, Source: store.MutationSourceManual}); err != nil {
		t.Fatal(err)
	}
	vars := map[string]any{"mediaID": string(media.ID)}
	plan := func() FixMatchPlanInfo {
		t.Helper()
		var got FixMatchPlanInfo
		execGraph(t, handler, authorizeManager, fixMatchPlanTestQuery, vars, "fixMatchPlan", &got)
		return got
	}
	revisions := func() int {
		t.Helper()
		revs, err := st.MediaIdentificationRevisions(ctx, media.ID)
		if err != nil {
			t.Fatal(err)
		}
		return len(revs)
	}
	refused := func(apply map[string]any, code ErrorCode, message string) {
		t.Helper()
		before := revisions()
		resp := postGraphJSON(t, handler, authorizeManager, fixMatchPlannedApplyTestMutation, apply)
		if len(resp.Errors) != 1 || resp.Errors[0].Extensions.Code != code || resp.Errors[0].Message != message {
			t.Fatalf("apply %v = %+v, want %s %q", apply, resp.Errors, code, message)
		}
		if after := revisions(); after != before {
			t.Fatalf("refused apply wrote revisions %d -> %d", before, after)
		}
		got, err := st.Media(ctx, media.ID, managerScope().LibraryFilter())
		if err != nil || got.Title != title {
			t.Fatalf("refused apply changed the title to %q (%v)", got.Title, err)
		}
	}
	with := func(extra map[string]any) map[string]any {
		out := map[string]any{"mediaID": string(media.ID)}
		for k, v := range extra {
			out[k] = v
		}
		return out
	}

	first := plan()
	if !strings.HasPrefix(first.PlanToken, fixMatchPlanTokenPrefix) {
		t.Fatalf("plan token = %q", first.PlanToken)
	}
	if want := []FixMatchLockedFieldInfo{{Field: "title", Value: title}, {Field: "summary", Value: summary}}; !slices.Equal(first.Decisions, want) {
		t.Fatalf("plan decisions = %+v, want %+v", first.Decisions, want)
	}
	if again := plan(); again.PlanToken != first.PlanToken {
		t.Fatalf("unchanged state re-planned %q, want %q", again.PlanToken, first.PlanToken)
	}

	token, requestID := first.PlanToken, "planned-apply-0001"
	refused(with(map[string]any{"planToken": token, "requestID": requestID, "clearLocks": []string{"title"}}), ErrorCodeInvalid, string(errFixMatchPlanDecisions))
	refused(with(map[string]any{"planToken": token, "requestID": requestID, "keepLocks": []string{"summary", "title", "year"}}), ErrorCodeInvalid, string(errFixMatchPlanDecisions))
	refused(with(map[string]any{"planToken": token, "requestID": requestID, "keepLocks": []string{"summary"}, "clearLocks": []string{"summary", "title"}}), ErrorCodeInvalid, string(errFixMatchPlanDecisions))
	refused(with(map[string]any{"planToken": token, "keepLocks": []string{"summary"}, "clearLocks": []string{"title"}}), ErrorCodeInvalid, string(errFixMatchPlanRequestID))
	refused(with(map[string]any{"planToken": "fmp1.bogus", "requestID": requestID}), ErrorCodeInvalid, string(errFixMatchPlanToken))
	refused(with(map[string]any{"keepLocks": []string{"summary"}}), ErrorCodeInvalid, string(errFixMatchKeepLocksNoPlan))

	// A state change after planning stales the token.
	edited := "Edited Summary"
	if err := st.UpdateMediaMetadata(ctx, media.ID, store.MediaMetadata{Summary: &edited, Source: store.MutationSourceManual}); err != nil {
		t.Fatal(err)
	}
	refused(with(map[string]any{"planToken": token, "requestID": requestID, "keepLocks": []string{"summary"}, "clearLocks": []string{"title"}}), ErrorCodeConflict, string(errFixMatchPlanStale))

	summary = edited
	fresh := plan()
	if fresh.PlanToken == token {
		t.Fatal("edited summary did not change the plan token")
	}
	apply := with(map[string]any{"planToken": fresh.PlanToken, "requestID": requestID, "keepLocks": []string{"summary"}, "clearLocks": []string{"title"}})
	var matched MediaInfo
	execGraph(t, handler, authorizeManager, fixMatchPlannedApplyTestMutation, apply, "fixMatch", &matched)
	if matched.Title != "Blue Harvest" || matched.Summary != summary || matched.Year != 1977 {
		t.Fatalf("planned apply = %+v", matched)
	}
	applied := revisions()

	// The same request replays one operation even though it staled its own plan.
	execGraph(t, handler, authorizeManager, fixMatchPlannedApplyTestMutation, apply, "fixMatch", &matched)
	if got := revisions(); got != applied {
		t.Fatalf("replay wrote revisions %d -> %d", applied, got)
	}
	title = "Blue Harvest"
	conflicting := with(map[string]any{"planToken": token, "requestID": requestID, "keepLocks": []string{"summary"}, "clearLocks": []string{"title"}})
	refused(conflicting, ErrorCodeConflict, string(store.ErrIdentificationRequestConflict))
	// The applied commit stales the plan it consumed.
	refused(with(map[string]any{"planToken": fresh.PlanToken, "requestID": "planned-apply-0002", "keepLocks": []string{"summary"}, "clearLocks": []string{"title"}}), ErrorCodeConflict, string(errFixMatchPlanStale))
}

func TestFixMatchPlanRequiresManagerAndVisibleMedia(t *testing.T) {
	handler, _ := newIdentifyTestHandler(t)
	for _, tc := range []struct {
		authorize func(*http.Request)
		mediaID   string
		message   string
	}{
		{authorizeManager, "media-archive", "unknown media"},
		{authorizeViewer, "media-alpha", "manager role required"},
	} {
		resp := postGraphJSON(t, handler, tc.authorize, fixMatchPlanTestQuery, map[string]any{"mediaID": tc.mediaID})
		if len(resp.Errors) != 1 || resp.Errors[0].Message != tc.message {
			t.Fatalf("fixMatchPlan(%s) = %+v, want %q", tc.mediaID, resp.Errors, tc.message)
		}
	}
}

type planRichEngine struct {
	fields   map[string]any
	entities []scrape.EntityResult
	artwork  map[string]string
}

func (e planRichEngine) Search(_ context.Context, _ plugin.ScraperSpec, _ string, _ ...scrape.Variables) ([]scrape.Result, error) {
	return nil, nil
}

func (e planRichEngine) Lookup(_ context.Context, _ plugin.ScraperSpec, id string, _ ...scrape.Variables) (scrape.Result, error) {
	fields := map[string]any{"title": "Candidate " + id, "summary": "Summary " + id, "year": "2024"}
	for k, v := range e.fields {
		fields[k] = v
	}
	return scrape.Result{
		ID:       id,
		Fields:   fields,
		Entities: e.entities,
		Artwork:  e.artwork,
	}, nil
}

func (planRichEngine) ResolveID(_ context.Context, _ plugin.ScraperSpec, _, id string, _ ...scrape.Variables) (string, error) {
	return id, nil
}

type planAuditSnapshot struct {
	revisions int
	activity  int
	outbox    int
}

func capturePlanAuditSnapshot(t *testing.T, st *store.Store, mediaID store.MediaID) planAuditSnapshot {
	t.Helper()
	ctx := t.Context()
	revs, err := st.MediaIdentificationRevisions(ctx, mediaID)
	if err != nil {
		t.Fatal(err)
	}
	acts, err := st.ActivityEntries(ctx, store.ActivityQuery{Filter: store.LibraryFilter{AllLibraries: true}})
	if err != nil {
		t.Fatal(err)
	}
	outbox, err := st.ReadEventOutbox(ctx, 0, 10000)
	if err != nil {
		t.Fatal(err)
	}
	return planAuditSnapshot{revisions: len(revs), activity: len(acts), outbox: len(outbox)}
}

func assertNoPlanWrites(t *testing.T, st *store.Store, mediaID store.MediaID, before planAuditSnapshot, contextLabel string) {
	t.Helper()
	after := capturePlanAuditSnapshot(t, st, mediaID)
	if after != before {
		t.Fatalf("%s: expected zero writes/audit/events, got before=%+v after=%+v", contextLabel, before, after)
	}
}

func TestFixMatchPlanRelationAndArtworkTargetsKeepAndClear(t *testing.T) {
	handler, st := newIdentifyTestHandler(t, func(bundle *plugin.Bundle) {
		bundle.EntityKinds = []plugin.EntityKind{
			{Name: "album", Archetype: "container", Relations: []plugin.RelationSpec{
				{Name: "album-track", ToKind: plugin.MediaKindName, Cardinality: "one"},
			}},
			{Name: "person", Archetype: "person", Relations: []plugin.RelationSpec{
				{Name: "cast", ToKind: plugin.MediaKindName},
			}},
		}
		bundle.Scrapers = append(bundle.Scrapers, plugin.ScraperSpec{
			ID: "alt", DisplayName: plugin.L("Alt"), Kind: "http-json", Endpoint: "https://demo.example.test",
			LookupTemplate: "/alt/{id}", FieldMap: map[string]string{"title": "name", "summary": "overview", "year": "year"},
		})
		bundle.Scrapers[0].EntityMaps = []plugin.EntityMap{
			{Kind: "album", Relation: "album-track", Path: "album"},
			{Kind: "person", Relation: "cast", Path: "cast"},
		}
	})
	ctx := t.Context()
	artDir := t.TempDir()
	artSvc := artwork.NewService(st, nil, artDir)
	handler.SetArtwork(artSvc)
	handler.SetArtworkCandidateServices(&fakeArtworkCandidateFetcher{data: testPNG(t)}, artSvc)

	service := identify.NewService(planRichEngine{
		entities: []scrape.EntityResult{
			{Kind: "album", Relation: "album-track", Name: "Candidate Album"},
			{Kind: "person", Relation: "cast", Name: "Candidate Person"},
		},
		artwork: map[string]string{
			artwork.SlotPoster:   "https://img.example.test/new-poster.png",
			artwork.SlotBackdrop: "https://img.example.test/new-backdrop.png",
			artwork.SlotLogo:     "https://img.example.test/new-logo.png",
		},
	}, handler.plugins, st)
	service.SetEntities(st)
	service.SetArtwork(&fakeArtworkCandidateFetcher{data: testPNG(t)}, artSvc)
	service.SetArtworkCandidates(st)
	handler.SetIdentify(service)

	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: "library-local", Path: "/fixtures/rel-art.mkv", Title: "Initial",
		Container: "mkv", Codec: "h264", ContentFingerprint: "sha256:rel-art",
	})
	if err != nil {
		t.Fatal(err)
	}
	filter := managerScope().LibraryFilter()

	// Manual field + manual artwork (poster + non-poster/backdrop/thumb slot logo).
	manualTitle := "Manual Title"
	if err := st.UpdateMediaMetadata(ctx, media.ID, store.MediaMetadata{Title: &manualTitle, Source: store.MutationSourceManual}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetMediaFieldLock(ctx, media.ID, store.ArtworkLockField(artwork.SlotPoster), true, filter); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertArtworkCandidate(ctx, media.ID, artwork.SlotPoster, "https://img.example.test/old-poster.png", "demo", "lookup"); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkArtworkCandidateApplied(ctx, store.ArtworkCandidateID(media.ID, artwork.SlotPoster, "https://img.example.test/old-poster.png")); err != nil {
		t.Fatal(err)
	}
	if err := artSvc.ImportManualArtwork(ctx, media.ID, artwork.SlotPoster, testPNG(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetMediaFieldLock(ctx, media.ID, store.ArtworkLockField(artwork.SlotLogo), true, filter); err != nil {
		t.Fatal(err)
	}
	if err := artSvc.ImportManualArtwork(ctx, media.ID, artwork.SlotLogo, testPNG(t)); err != nil {
		t.Fatal(err)
	}

	// Local sidecar artwork lock on backdrop (file-backed .lock).
	sidecarRoot := t.TempDir()
	backdropSrc := filepath.Join(sidecarRoot, "backdrop.png")
	if err := os.WriteFile(backdropSrc, testPNG(t), 0o600); err != nil {
		t.Fatal(err)
	}
	if changed, err := artSvc.ImportLocalArtwork(ctx, media.ID, artwork.SlotBackdrop, sidecarRoot, backdropSrc); err != nil || !changed {
		t.Fatalf("ImportLocalArtwork = %v, %v", changed, err)
	}

	// Local sidecar field (summary) + local sidecar relation (cast).
	localPerson := store.Entity{ID: "entity-local-person", LibraryID: "library-local", Kind: "person", Title: "Local Person"}
	manualAlbum := store.Entity{ID: "entity-manual-album", LibraryID: "library-local", Kind: "album", Title: "Manual Album"}
	for _, e := range []store.Entity{localPerson, manualAlbum} {
		if err := st.UpsertEntity(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	localSummary := "Local Sidecar Summary"
	if err := st.ApplyLocalMetadata(ctx, media.ID, store.LocalMetadata{
		Metadata:       store.MediaMetadata{Summary: &localSummary},
		Relations:      []store.EntityRelation{{FromEntityID: localPerson.ID, Name: "cast", ToMediaID: media.ID}},
		OwnedRelations: []store.WrittenRelation{{Kind: "person", Name: "cast"}},
		SignatureField: "sidecar-signature",
		Signature:      "sig-rel-art",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetOperatorMediaRelation(ctx, store.EntityRelation{
		FromEntityID: manualAlbum.ID, Name: "album-track", ToMediaID: media.ID, Cardinality: "one",
	}, store.Entity{}, filter, store.ActivityEntry{
		OperationID: "op-manual-album", ProfileID: "profile-default", OccurredAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetMediaOrdinal(ctx, media.ID, store.MediaOrdinal{Sequence: "1", Index: 7}, "profile-default"); err != nil {
		t.Fatal(err)
	}

	var plan FixMatchPlanInfo
	execGraph(t, handler, authorizeManager, fixMatchPlanTestQuery, map[string]any{"mediaID": string(media.ID)}, "fixMatchPlan", &plan)

	manualAlbumTarget := fixMatchRelationTarget("album-track", manualAlbum.ID)
	localPersonTarget := fixMatchRelationTarget("cast", localPerson.ID)
	wantFields := []string{
		store.MediaOrdinalLockField,
		"title",
		"summary",
		store.ArtworkLockField(artwork.SlotPoster),
		store.ArtworkLockField(artwork.SlotLogo),
		store.ArtworkLockField(artwork.SlotBackdrop),
		manualAlbumTarget,
		localPersonTarget,
	}
	gotFields := make([]string, len(plan.Decisions))
	for i, d := range plan.Decisions {
		gotFields[i] = d.Field
		if d.Field == store.ArtworkLockField(artwork.SlotLogo) && d.Value == "" {
			t.Fatalf("logo artwork decision omitted artwork value: %+v", d)
		}
	}
	slices.Sort(wantFields)
	slices.Sort(gotFields)
	if !slices.Equal(gotFields, wantFields) {
		t.Fatalf("plan decision targets = %v, want %v", gotFields, wantFields)
	}

	// Keep manual album, manual poster, and manual title; clear local summary, local cast, local backdrop, manual logo, and ordinal.
	keepLocks := []string{"title", store.ArtworkLockField(artwork.SlotPoster), manualAlbumTarget}
	clearLocks := []string{store.MediaOrdinalLockField, "summary", store.ArtworkLockField(artwork.SlotLogo), store.ArtworkLockField(artwork.SlotBackdrop), localPersonTarget}
	var matched MediaInfo
	execGraph(t, handler, authorizeManager, fixMatchPlannedApplyTestMutation, map[string]any{
		"mediaID":    string(media.ID),
		"planToken":  plan.PlanToken,
		"requestID":  "plan-rel-art-0001",
		"keepLocks":  keepLocks,
		"clearLocks": clearLocks,
	}, "fixMatch", &matched)

	if matched.Title != manualTitle {
		t.Fatalf("kept manual title = %q, want %q", matched.Title, manualTitle)
	}
	if matched.Summary != "Summary 42" {
		t.Fatalf("cleared local summary = %q, want %q", matched.Summary, "Summary 42")
	}
	if ord, err := st.MediaOperatorOrdinal(ctx, media.ID); err != nil || ord != nil {
		t.Fatalf("cleared ordinal = %+v, %v; want nil", ord, err)
	}
	// Kept manual album-track blocks Candidate Album; cleared local cast is replaced by Candidate Person.
	albums, err := st.EntitiesForMedia(ctx, media.ID, "album-track", filter)
	if err != nil || len(albums) != 1 || albums[0].Entity.ID != manualAlbum.ID || !albums[0].OperatorLocked {
		t.Fatalf("album-track after fix = %+v, %v; want manual album kept", albums, err)
	}
	casts, err := st.EntitiesForMedia(ctx, media.ID, "cast", filter)
	if err != nil || len(casts) != 1 || casts[0].Entity.Title != "Candidate Person" {
		t.Fatalf("cast after fix = %+v, %v; want only Candidate Person", casts, err)
	}
	// Kept poster stays locked; cleared backdrop sidecar lock and logo manual lock are unlocked and replaced.
	if artSvc.IsArtworkLocked(media.ID, artwork.SlotBackdrop) {
		t.Fatal("cleared local backdrop sidecar lock remained locked")
	}
	locks, err := st.MediaFieldLocks(ctx, media.ID, filter)
	if err != nil {
		t.Fatal(err)
	}
	lockedSet := map[string]bool{}
	for _, l := range locks {
		if l.Locked {
			lockedSet[l.Field] = true
		}
	}
	if !lockedSet[store.ArtworkLockField(artwork.SlotPoster)] || lockedSet[store.ArtworkLockField(artwork.SlotLogo)] || lockedSet[store.ArtworkLockField(artwork.SlotBackdrop)] {
		t.Fatalf("artwork lock states after fix = %+v", lockedSet)
	}
}

func TestFixMatchPlanBounds256DecisionsAnd1024Changes(t *testing.T) {
	const totalPluginFields = 1025
	handler, st := newIdentifyTestHandler(t, func(bundle *plugin.Bundle) {
		bundle.MediaFields = make([]plugin.FieldSpec, totalPluginFields)
		for i := range totalPluginFields {
			bundle.MediaFields[i] = plugin.FieldSpec{Name: fmt.Sprintf("pf-%04d", i), Type: "text"}
		}
	})
	ctx := t.Context()
	filter := managerScope().LibraryFilter()

	// Part 1: 256 decisions succeeds; 257 decisions fails closed.
	mDec, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: "library-local", Path: "/fixtures/bounds-256.mkv", Title: "Bounds 256",
		Container: "mkv", Codec: "h264", ContentFingerprint: "sha256:bounds-256",
	})
	if err != nil {
		t.Fatal(err)
	}
	fields250 := make([]store.MediaField, 250)
	for i := range 250 {
		fields250[i] = store.MediaField{Name: fmt.Sprintf("pf-%04d", i), Type: store.EntityFieldText, Text: "locked"}
	}
	if err := st.UpsertMediaFieldsWithSource(ctx, mDec.ID, fields250, store.MutationSourceManual); err != nil {
		t.Fatal(err)
	}
	for i := range 4 {
		e := store.Entity{ID: store.EntityID(fmt.Sprintf("entity-b256-%d", i)), LibraryID: "library-local", Kind: "widget", Title: fmt.Sprintf("Rel %d", i)}
		if err := st.UpsertEntity(ctx, e); err != nil {
			t.Fatal(err)
		}
		if _, err := st.SetOperatorMediaRelation(ctx, store.EntityRelation{FromEntityID: e.ID, Name: "member", ToMediaID: mDec.ID}, store.Entity{}, filter, store.ActivityEntry{
			OperationID: fmt.Sprintf("op-b256-%d", i), ProfileID: "profile-default", OccurredAt: time.Now(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.SetMediaFieldLock(ctx, mDec.ID, store.ArtworkLockField(artwork.SlotPoster), true, filter); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetMediaOrdinal(ctx, mDec.ID, store.MediaOrdinal{Sequence: "1", Index: 2}, "profile-default"); err != nil {
		t.Fatal(err)
	}

	var plan256 FixMatchPlanInfo
	execGraph(t, handler, authorizeManager, fixMatchPlanTestQuery, map[string]any{"mediaID": string(mDec.ID)}, "fixMatchPlan", &plan256)
	if len(plan256.Decisions) != fixMatchPlanMaxDecisions {
		t.Fatalf("256-decision plan length = %d, want %d", len(plan256.Decisions), fixMatchPlanMaxDecisions)
	}
	keep256 := make([]string, len(plan256.Decisions))
	for i, d := range plan256.Decisions {
		keep256[i] = d.Field
	}
	// 257th decision in apply must fail closed with zero writes/audit/events.
	snap256 := capturePlanAuditSnapshot(t, st, mDec.ID)
	respOverApply := postGraphJSON(t, handler, authorizeManager, fixMatchPlannedApplyTestMutation, map[string]any{
		"mediaID":    string(mDec.ID),
		"planToken":  plan256.PlanToken,
		"requestID":  "bounds-257-apply-fail",
		"keepLocks":  append(slices.Clone(keep256), "pf-0250"),
		"clearLocks": []string{},
	})
	if len(respOverApply.Errors) != 1 || respOverApply.Errors[0].Extensions.Code != ErrorCodeInvalid {
		t.Fatalf("257 decisions apply = %+v, want INVALID", respOverApply.Errors)
	}
	assertNoPlanWrites(t, st, mDec.ID, snap256, "257 decision apply")

	// Exact 256 decisions apply succeeds cleanly without truncation.
	var matched256 MediaInfo
	execGraph(t, handler, authorizeManager, fixMatchPlannedApplyTestMutation, map[string]any{
		"mediaID":    string(mDec.ID),
		"planToken":  plan256.PlanToken,
		"requestID":  "bounds-256-apply-ok",
		"keepLocks":  keep256,
		"clearLocks": []string{},
	}, "fixMatch", &matched256)

	// Adding 1 more lock makes 257 decisions -> fixMatchPlan fails closed.
	if err := st.UpsertMediaFieldsWithSource(ctx, mDec.ID, []store.MediaField{{Name: "pf-0250", Type: store.EntityFieldText, Text: "locked"}}, store.MutationSourceManual); err != nil {
		t.Fatal(err)
	}
	resp257 := postGraphJSON(t, handler, authorizeManager, fixMatchPlanTestQuery, map[string]any{"mediaID": string(mDec.ID)})
	if len(resp257.Errors) != 1 || resp257.Errors[0].Extensions.Code != ErrorCodeInvalid || resp257.Errors[0].Message != string(errFixMatchPlanTooLarge) {
		t.Fatalf("257 decisions plan = %+v, want %q", resp257.Errors, errFixMatchPlanTooLarge)
	}

	// Part 2: 1,024 changes succeeds cleanly; 1,025 changes fails closed with zero writes/audit/events.
	mChg, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: "library-local", Path: "/fixtures/bounds-1024.mkv", Title: "Bounds 1024",
		Container: "mkv", Codec: "h264", ContentFingerprint: "sha256:bounds-1024",
	})
	if err != nil {
		t.Fatal(err)
	}
	fields1023 := make(map[string]any, 1023)
	for i := range 1023 {
		fields1023[fmt.Sprintf("media.pf-%04d", i)] = "val"
	}
	// Candidate "ok1024": 1 title + 1023 plugin fields = 1024 changes.
	// Candidate "over1025": 1 title + 1024 plugin fields = 1025 changes.
	fields1024 := maps.Clone(fields1023)
	fields1024["media.pf-1023"] = "val"
	serviceBound := identify.NewService(boundsTestEngine{byID: map[string]map[string]any{
		"ok1024":   fields1024WithTitle("Bound OK", fields1023),
		"over1025": fields1024WithTitle("Bound Over", fields1024),
	}}, handler.plugins, st)
	handler.SetIdentify(serviceBound)

	snap1024 := capturePlanAuditSnapshot(t, st, mChg.ID)
	const candMutation = `mutation($mediaID: String!, $candidateID: String!, $requestID: String) {
		fixMatch(mediaID: $mediaID, pluginID: "demo", scraperID: "lookup", candidateID: $candidateID, requestID: $requestID) { id title }
	}`
	resp1025 := postGraphJSON(t, handler, authorizeManager, candMutation, map[string]any{
		"mediaID": string(mChg.ID), "candidateID": "over1025", "requestID": "bounds-1025-fail-req",
	})
	if len(resp1025.Errors) != 1 || resp1025.Errors[0].Extensions.Code != ErrorCodeInvalid {
		t.Fatalf("1025 changes fixMatch = %+v, want INVALID", resp1025.Errors)
	}
	assertNoPlanWrites(t, st, mChg.ID, snap1024, "1025 changes refusal")

	var matched1024 MediaInfo
	execGraph(t, handler, authorizeManager, candMutation, map[string]any{
		"mediaID": string(mChg.ID), "candidateID": "ok1024", "requestID": "bounds-1024-ok-req",
	}, "fixMatch", &matched1024)
	storedFields, err := st.MediaFields(ctx, mChg.ID, filter)
	if err != nil || len(storedFields) != 1023 {
		t.Fatalf("stored plugin fields after 1024-change apply = %d, %v; want 1023", len(storedFields), err)
	}
}

type boundsTestEngine struct {
	byID map[string]map[string]any
}

func (e boundsTestEngine) Search(_ context.Context, _ plugin.ScraperSpec, _ string, _ ...scrape.Variables) ([]scrape.Result, error) {
	return nil, nil
}

func (e boundsTestEngine) Lookup(_ context.Context, _ plugin.ScraperSpec, id string, _ ...scrape.Variables) (scrape.Result, error) {
	return scrape.Result{ID: id, Fields: e.byID[id]}, nil
}

func (boundsTestEngine) ResolveID(_ context.Context, _ plugin.ScraperSpec, _, id string, _ ...scrape.Variables) (string, error) {
	return id, nil
}

func fields1024WithTitle(title string, pluginFields map[string]any) map[string]any {
	out := maps.Clone(pluginFields)
	out["title"] = title
	return out
}

func TestFixMatchPlanLegacyAndOldNewMatrix(t *testing.T) {
	handler, st := newIdentifyTestHandler(t, func(bundle *plugin.Bundle) {
		bundle.Scrapers = append(bundle.Scrapers, plugin.ScraperSpec{
			ID: "alt", DisplayName: plugin.L("Alt"), Kind: "http-json", Endpoint: "https://demo.example.test",
			LookupTemplate: "/alt/{id}", FieldMap: map[string]string{"title": "name", "summary": "overview", "year": "year"},
		})
		bundle.EntityKinds = []plugin.EntityKind{
			{Name: "album", Archetype: "container", Relations: []plugin.RelationSpec{
				{Name: "album-track", ToKind: plugin.MediaKindName, Cardinality: "one"},
			}},
		}
	})
	ctx := t.Context()
	artSvc := artwork.NewService(st, nil, t.TempDir())
	handler.SetArtwork(artSvc)
	handler.SetArtworkCandidateServices(&fakeArtworkCandidateFetcher{data: testPNG(t)}, artSvc)
	service := identify.NewService(&rematchTestEngine{}, handler.plugins, st)
	service.SetAutoStores(st, st)
	service.SetEntities(st)
	service.SetArtwork(&fakeArtworkCandidateFetcher{data: testPNG(t)}, artSvc)
	service.RegisterScorer("demo", fixedScorer{scores: map[string]float64{"42": 1}}, 0.75)
	handler.SetIdentify(service)
	filter := managerScope().LibraryFilter()

	// 1. Preserve candidate/lookup/legacy preview wire shapes.
	mZero, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: "library-local", Path: "/fixtures/matrix-zero.mkv", Title: "Matrix Zero",
		Container: "mkv", Codec: "h264", ContentFingerprint: "sha256:matrix-zero",
	})
	if err != nil {
		t.Fatal(err)
	}
	var cands []FixMatchCandidateInfo
	execGraph(t, handler, authorizeManager, `query($mediaID: String!) {
		fixMatchCandidates(mediaID: $mediaID, pluginID: "demo", scraperID: "lookup", query: "blue harvest") { id title pluginID scraperID confidence threshold scored reason }
	}`, map[string]any{"mediaID": string(mZero.ID)}, "fixMatchCandidates", &cands)
	if len(cands) == 0 || cands[0].ID != "42" {
		t.Fatalf("fixMatchCandidates = %+v", cands)
	}
	var preview []FixMatchFieldDiff
	execGraph(t, handler, authorizeManager, `query($mediaID: String!) {
		fixMatchPreview(mediaID: $mediaID, pluginID: "demo", scraperID: "lookup", candidateID: "42") { field current proposed changed }
	}`, map[string]any{"mediaID": string(mZero.ID)}, "fixMatchPreview", &preview)
	if len(preview) != 3 {
		t.Fatalf("fixMatchPreview = %+v", preview)
	}

	// Legacy fixMatch (no planToken) succeeds ONLY when 0 decisions are needed.
	var zeroApplied MediaInfo
	execGraph(t, handler, authorizeManager, `mutation($mediaID: String!) {
		fixMatch(mediaID: $mediaID, pluginID: "demo", scraperID: "lookup", candidateID: "42") { title summary year }
	}`, map[string]any{"mediaID": string(mZero.ID)}, "fixMatch", &zeroApplied)
	if zeroApplied.Title != "Blue Harvest" {
		t.Fatalf("zero-decision legacy apply = %+v", zeroApplied)
	}

	// Legacy fixMatch MUST fail closed with plan-required error and zero writes/audit/events when >= 1 decision exists.
	legacyBlockedCases := []struct {
		name  string
		setup func(t *testing.T, id store.MediaID)
	}{
		{"manual field", func(t *testing.T, id store.MediaID) {
			val := "Manual Title"
			if err := st.UpdateMediaMetadata(ctx, id, store.MediaMetadata{Title: &val, Source: store.MutationSourceManual}); err != nil {
				t.Fatal(err)
			}
		}},
		{"local field", func(t *testing.T, id store.MediaID) {
			val := "Local Summary"
			if err := st.ApplyLocalMetadata(ctx, id, store.LocalMetadata{
				Metadata: store.MediaMetadata{Summary: &val}, SignatureField: "sidecar-sig", Signature: "s1",
			}); err != nil {
				t.Fatal(err)
			}
		}},
		{"manual relation", func(t *testing.T, id store.MediaID) {
			ent := store.Entity{ID: store.EntityID("ent-leg-man-" + string(id)), LibraryID: "library-local", Kind: "album", Title: "Album"}
			if err := st.UpsertEntity(ctx, ent); err != nil {
				t.Fatal(err)
			}
			if _, err := st.SetOperatorMediaRelation(ctx, store.EntityRelation{FromEntityID: ent.ID, Name: "album-track", ToMediaID: id, Cardinality: "one"}, store.Entity{}, filter, store.ActivityEntry{
				OperationID: "op-leg-" + string(id), ProfileID: "profile-default", OccurredAt: time.Now(),
			}); err != nil {
				t.Fatal(err)
			}
		}},
		{"local relation", func(t *testing.T, id store.MediaID) {
			ent := store.Entity{ID: store.EntityID("ent-leg-loc-" + string(id)), LibraryID: "library-local", Kind: "album", Title: "Local Album"}
			if err := st.UpsertEntity(ctx, ent); err != nil {
				t.Fatal(err)
			}
			if err := st.ApplyLocalMetadata(ctx, id, store.LocalMetadata{
				Relations:      []store.EntityRelation{{FromEntityID: ent.ID, Name: "album-track", ToMediaID: id, Cardinality: "one"}},
				OwnedRelations: []store.WrittenRelation{{Kind: "album", Name: "album-track"}},
				SignatureField: "sidecar-sig", Signature: "s2",
			}); err != nil {
				t.Fatal(err)
			}
		}},
		{"manual artwork", func(t *testing.T, id store.MediaID) {
			if _, err := st.SetMediaFieldLock(ctx, id, store.ArtworkLockField(artwork.SlotPoster), true, filter); err != nil {
				t.Fatal(err)
			}
		}},
		{"local sidecar artwork", func(t *testing.T, id store.MediaID) {
			root := t.TempDir()
			p := filepath.Join(root, "poster.png")
			if err := os.WriteFile(p, testPNG(t), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := artSvc.ImportLocalArtwork(ctx, id, artwork.SlotPoster, root, p); err != nil {
				t.Fatal(err)
			}
		}},
		{"operator ordinal", func(t *testing.T, id store.MediaID) {
			if _, err := st.SetMediaOrdinal(ctx, id, store.MediaOrdinal{Sequence: "1", Index: 2}, "profile-default"); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for i, tc := range legacyBlockedCases {
		t.Run("legacy-refuses-"+tc.name, func(t *testing.T) {
			m, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
				LibraryID: "library-local", Path: fmt.Sprintf("/fixtures/leg-%d.mkv", i), Title: "Untouched",
				Container: "mkv", Codec: "h264", ContentFingerprint: fmt.Sprintf("sha256:leg-%d", i),
			})
			if err != nil {
				t.Fatal(err)
			}
			tc.setup(t, m.ID)
			snap := capturePlanAuditSnapshot(t, st, m.ID)
			resp := postGraphJSON(t, handler, authorizeManager, `mutation($mediaID: String!) {
				fixMatch(mediaID: $mediaID, pluginID: "demo", scraperID: "lookup", candidateID: "42") { title }
			}`, map[string]any{"mediaID": string(m.ID)})
			if len(resp.Errors) != 1 || resp.Errors[0].Extensions.Code != ErrorCodeConflict || resp.Errors[0].Message != string(errFixMatchPlanRequired) {
				t.Fatalf("legacy apply with %s = %+v, want CONFLICT %q", tc.name, resp.Errors, errFixMatchPlanRequired)
			}
			assertNoPlanWrites(t, st, m.ID, snap, "legacy "+tc.name)
		})
	}

	// 2. Independent state-component staling matrix + idempotency key length bounds (16-128 bytes) + conflicting reuse.
	const fullPlanQuery = `query($mediaID: String!, $scraperID: String!, $candidateID: String!, $sequence: String, $index: Int) {
		fixMatchPlan(mediaID: $mediaID, pluginID: "demo", scraperID: $scraperID, candidateID: $candidateID, sequence: $sequence, index: $index) {
			planToken decisions { field value }
		}
	}`
	const fullApplyMut = `mutation($mediaID: String!, $scraperID: String!, $candidateID: String!, $sequence: String, $index: Int, $planToken: String, $requestID: String, $keepLocks: [String!], $clearLocks: [String!]) {
		fixMatch(mediaID: $mediaID, pluginID: "demo", scraperID: $scraperID, candidateID: $candidateID, sequence: $sequence, index: $index, planToken: $planToken, requestID: $requestID, keepLocks: $keepLocks, clearLocks: $clearLocks) { title summary year }
	}`

	// Test every bound state component stales independently with zero writes/audit/events.
	staleComponents := []struct {
		name   string
		mutate func(t *testing.T, id store.MediaID)
	}{
		{"revision", func(t *testing.T, id store.MediaID) {
			title := "External Identify"
			if _, err := st.CommitMediaIdentification(ctx, id, store.IdentificationCommit{
				Metadata:   store.MediaMetadata{Title: &title},
				Provenance: store.MediaMetadataProvenance{PluginID: "demo", ScraperID: "lookup", CandidateID: "ext"},
			}); err != nil {
				t.Fatal(err)
			}
		}},
		{"manual field lock", func(t *testing.T, id store.MediaID) {
			if _, err := st.SetMediaFieldLock(ctx, id, "summary", true, filter); err != nil {
				t.Fatal(err)
			}
		}},
		{"local field", func(t *testing.T, id store.MediaID) {
			val := "Sidecar Summary"
			if err := st.ApplyLocalMetadata(ctx, id, store.LocalMetadata{
				Metadata: store.MediaMetadata{Summary: &val}, SignatureField: "sidecar-sig", Signature: "stale-loc-1",
			}); err != nil {
				t.Fatal(err)
			}
		}},
		{"manual relation", func(t *testing.T, id store.MediaID) {
			ent := store.Entity{ID: store.EntityID("ent-stale-man-" + string(id)), LibraryID: "library-local", Kind: "album", Title: "Album"}
			if err := st.UpsertEntity(ctx, ent); err != nil {
				t.Fatal(err)
			}
			if _, err := st.SetOperatorMediaRelation(ctx, store.EntityRelation{FromEntityID: ent.ID, Name: "album-track", ToMediaID: id, Cardinality: "one"}, store.Entity{}, filter, store.ActivityEntry{
				OperationID: "op-stale-" + string(id), ProfileID: "profile-default", OccurredAt: time.Now(),
			}); err != nil {
				t.Fatal(err)
			}
		}},
		{"local relation", func(t *testing.T, id store.MediaID) {
			ent := store.Entity{ID: store.EntityID("ent-stale-loc-" + string(id)), LibraryID: "library-local", Kind: "album", Title: "Local Album"}
			if err := st.UpsertEntity(ctx, ent); err != nil {
				t.Fatal(err)
			}
			if err := st.ApplyLocalMetadata(ctx, id, store.LocalMetadata{
				Relations:      []store.EntityRelation{{FromEntityID: ent.ID, Name: "album-track", ToMediaID: id, Cardinality: "one"}},
				OwnedRelations: []store.WrittenRelation{{Kind: "album", Name: "album-track"}},
				SignatureField: "sidecar-sig", Signature: "stale-loc-rel",
			}); err != nil {
				t.Fatal(err)
			}
		}},
		{"manual artwork", func(t *testing.T, id store.MediaID) {
			if _, err := st.SetMediaFieldLock(ctx, id, store.ArtworkLockField(artwork.SlotPoster), true, filter); err != nil {
				t.Fatal(err)
			}
		}},
		{"local sidecar artwork", func(t *testing.T, id store.MediaID) {
			root := t.TempDir()
			p := filepath.Join(root, "poster.png")
			if err := os.WriteFile(p, testPNG(t), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := artSvc.ImportLocalArtwork(ctx, id, artwork.SlotPoster, root, p); err != nil {
				t.Fatal(err)
			}
		}},
		{"operator ordinal", func(t *testing.T, id store.MediaID) {
			if _, err := st.SetMediaOrdinal(ctx, id, store.MediaOrdinal{Sequence: "2", Index: 9}, "profile-default"); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for i, tc := range staleComponents {
		t.Run("stale-"+tc.name, func(t *testing.T) {
			m, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
				LibraryID: "library-local", Path: fmt.Sprintf("/fixtures/stale-%d.mkv", i), Title: "Before",
				Container: "mkv", Codec: "h264", ContentFingerprint: fmt.Sprintf("sha256:stale-%d", i),
			})
			if err != nil {
				t.Fatal(err)
			}
			initTitle := "Manual Initial"
			if err := st.UpdateMediaMetadata(ctx, m.ID, store.MediaMetadata{Title: &initTitle, Source: store.MutationSourceManual}); err != nil {
				t.Fatal(err)
			}
			var plan FixMatchPlanInfo
			execGraph(t, handler, authorizeManager, fullPlanQuery, map[string]any{
				"mediaID": string(m.ID), "scraperID": "lookup", "candidateID": "42",
			}, "fixMatchPlan", &plan)

			tc.mutate(t, m.ID)
			snap := capturePlanAuditSnapshot(t, st, m.ID)
			resp := postGraphJSON(t, handler, authorizeManager, fullApplyMut, map[string]any{
				"mediaID": string(m.ID), "scraperID": "lookup", "candidateID": "42",
				"planToken": plan.PlanToken, "requestID": fmt.Sprintf("stale-req-%07d", i),
				"keepLocks": []string{"title"}, "clearLocks": []string{},
			})
			if len(resp.Errors) != 1 || resp.Errors[0].Extensions.Code != ErrorCodeConflict || resp.Errors[0].Message != string(errFixMatchPlanStale) {
				t.Fatalf("stale %s = %+v, want CONFLICT %q", tc.name, resp.Errors, errFixMatchPlanStale)
			}
			assertNoPlanWrites(t, st, m.ID, snap, "stale "+tc.name)
		})
	}

	// Candidate/request args mismatch stales the token.
	mArg, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: "library-local", Path: "/fixtures/stale-args.mkv", Title: "Arg Title",
		Container: "mkv", Codec: "h264", ContentFingerprint: "sha256:stale-args",
	})
	if err != nil {
		t.Fatal(err)
	}
	initTitle := "Locked Title"
	if err := st.UpdateMediaMetadata(ctx, mArg.ID, store.MediaMetadata{Title: &initTitle, Source: store.MutationSourceManual}); err != nil {
		t.Fatal(err)
	}
	var argPlan FixMatchPlanInfo
	execGraph(t, handler, authorizeManager, fullPlanQuery, map[string]any{
		"mediaID": string(mArg.ID), "scraperID": "lookup", "candidateID": "42", "sequence": "1", "index": 3,
	}, "fixMatchPlan", &argPlan)

	for _, mismatch := range []struct {
		name string
		vars map[string]any
	}{
		{"candidateID", map[string]any{"mediaID": string(mArg.ID), "scraperID": "lookup", "candidateID": "43", "sequence": "1", "index": 3}},
		{"scraperID", map[string]any{"mediaID": string(mArg.ID), "scraperID": "alt", "candidateID": "42", "sequence": "1", "index": 3}},
		{"ordinal sequence", map[string]any{"mediaID": string(mArg.ID), "scraperID": "lookup", "candidateID": "42", "sequence": "2", "index": 3}},
		{"ordinal index", map[string]any{"mediaID": string(mArg.ID), "scraperID": "lookup", "candidateID": "42", "sequence": "1", "index": 4}},
	} {
		snap := capturePlanAuditSnapshot(t, st, mArg.ID)
		v := maps.Clone(mismatch.vars)
		v["planToken"] = argPlan.PlanToken
		v["requestID"] = "arg-mismatch-0001"
		v["keepLocks"] = []string{"title"}
		v["clearLocks"] = []string{}
		resp := postGraphJSON(t, handler, authorizeManager, fullApplyMut, v)
		if len(resp.Errors) != 1 || resp.Errors[0].Extensions.Code != ErrorCodeConflict || resp.Errors[0].Message != string(errFixMatchPlanStale) {
			t.Fatalf("arg mismatch %s = %+v, want CONFLICT %q", mismatch.name, resp.Errors, errFixMatchPlanStale)
		}
		assertNoPlanWrites(t, st, mArg.ID, snap, "arg mismatch "+mismatch.name)
	}

	// Idempotency key boundaries: 16 bytes and 128 bytes succeed & replay once; 129 bytes and <8 bytes reject;
	// conflicting reuse rejects with zero writes/audit/events.
	for _, keyLen := range []int{16, 128} {
		key := strings.Repeat("k", keyLen)
		mIdem, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
			LibraryID: "library-local", Path: fmt.Sprintf("/fixtures/idem-%d.mkv", keyLen), Title: "Idem",
			Container: "mkv", Codec: "h264", ContentFingerprint: fmt.Sprintf("sha256:idem-%d", keyLen),
		})
		if err != nil {
			t.Fatal(err)
		}
		tVal := "Locked"
		if err := st.UpdateMediaMetadata(ctx, mIdem.ID, store.MediaMetadata{Title: &tVal, Source: store.MutationSourceManual}); err != nil {
			t.Fatal(err)
		}
		var p FixMatchPlanInfo
		execGraph(t, handler, authorizeManager, fixMatchPlanTestQuery, map[string]any{"mediaID": string(mIdem.ID)}, "fixMatchPlan", &p)

		applyVars := map[string]any{
			"mediaID": string(mIdem.ID), "planToken": p.PlanToken, "requestID": key,
			"keepLocks": []string{}, "clearLocks": []string{"title"},
		}
		var res1, res2 MediaInfo
		execGraph(t, handler, authorizeManager, fixMatchPlannedApplyTestMutation, applyVars, "fixMatch", &res1)
		snapAfterCommit := capturePlanAuditSnapshot(t, st, mIdem.ID)
		execGraph(t, handler, authorizeManager, fixMatchPlannedApplyTestMutation, applyVars, "fixMatch", &res2)
		assertNoPlanWrites(t, st, mIdem.ID, snapAfterCommit, fmt.Sprintf("idempotent replay keyLen=%d", keyLen))

		// Conflicting reuse: swap clearLocks -> keepLocks with same requestID.
		conflictVars := map[string]any{
			"mediaID": string(mIdem.ID), "planToken": p.PlanToken, "requestID": key,
			"keepLocks": []string{"title"}, "clearLocks": []string{},
		}
		respConflict := postGraphJSON(t, handler, authorizeManager, fixMatchPlannedApplyTestMutation, conflictVars)
		if len(respConflict.Errors) != 1 || respConflict.Errors[0].Extensions.Code != ErrorCodeConflict || respConflict.Errors[0].Message != string(store.ErrIdentificationRequestConflict) {
			t.Fatalf("conflicting reuse = %+v, want CONFLICT %q", respConflict.Errors, store.ErrIdentificationRequestConflict)
		}
		assertNoPlanWrites(t, st, mIdem.ID, snapAfterCommit, fmt.Sprintf("conflicting reuse keyLen=%d", keyLen))
	}

	snapBadKey := capturePlanAuditSnapshot(t, st, mArg.ID)
	for _, badKey := range []string{"tiny", strings.Repeat("x", 129)} {
		resp := postGraphJSON(t, handler, authorizeManager, fixMatchPlannedApplyTestMutation, map[string]any{
			"mediaID": string(mArg.ID), "planToken": argPlan.PlanToken, "requestID": badKey,
			"keepLocks": []string{"title"}, "clearLocks": []string{},
		})
		if len(resp.Errors) != 1 || resp.Errors[0].Extensions.Code != ErrorCodeInvalid {
			t.Fatalf("bad requestID len=%d = %+v, want INVALID", len(badKey), resp.Errors)
		}
		assertNoPlanWrites(t, st, mArg.ID, snapBadKey, fmt.Sprintf("bad requestID len=%d", len(badKey)))
	}
}
