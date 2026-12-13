package graph

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/identify"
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

// A plan lists a locked artwork slot with its current version for every slot
// Core knows, so a new or removed image in any locked slot stales the plan
// (CORE-0707). logo, banner, clearart, disc and season-poster once rendered
// no value, and a change to them left the token unchanged.
func TestFixMatchPlanBindsEveryLockedArtworkSlot(t *testing.T) {
	handler, st := newIdentifyTestHandler(t)
	service := identify.NewService(&rematchTestEngine{}, handler.plugins, st)
	service.SetAutoStores(st, st)
	handler.SetIdentify(service)
	ctx := t.Context()
	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: "library-local", Path: "/fixtures/artwork-plan.mkv", Title: "Artwork Plan",
		Container: "mkv", Codec: "h264", ContentFingerprint: "sha256:artwork-plan",
	})
	if err != nil {
		t.Fatal(err)
	}
	present := map[string]bool{}
	handler.SetArtwork(fakeArtworkLocator{media: map[store.MediaID]map[string]bool{media.ID: present}})
	for _, slot := range artwork.KnownSlots {
		present[slot] = true
		if _, err := st.SetMediaFieldLock(ctx, media.ID, store.ArtworkLockField(slot), true, managerScope().LibraryFilter()); err != nil {
			t.Fatal(err)
		}
	}
	plan := func() FixMatchPlanInfo {
		t.Helper()
		var got FixMatchPlanInfo
		execGraph(t, handler, authorizeManager, fixMatchPlanTestQuery, map[string]any{"mediaID": string(media.ID)}, "fixMatchPlan", &got)
		return got
	}

	first := plan()
	values := map[string]string{}
	for _, decision := range first.Decisions {
		values[decision.Field] = decision.Value
	}
	for _, slot := range artwork.KnownSlots {
		field := store.ArtworkLockField(slot)
		if want := "/api/media/artwork/" + string(media.ID) + "/" + slot + "?v=" + fakeArtworkVersion; values[field] != want {
			t.Errorf("decision %s = %q, want %q", field, values[field], want)
		}
	}
	if len(first.Decisions) != len(artwork.KnownSlots) {
		t.Fatalf("plan decisions = %+v, want one per artwork slot", first.Decisions)
	}

	for _, slot := range artwork.KnownSlots {
		present[slot] = false
		if got := plan().PlanToken; got == first.PlanToken {
			t.Errorf("removing the %s artwork left the plan token unchanged", slot)
		}
		present[slot] = true
	}
	if got := plan().PlanToken; got != first.PlanToken {
		t.Fatalf("restored artwork planned %q, want %q", got, first.PlanToken)
	}
}
