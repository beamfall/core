package graph

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store/storetest"
)

func slideActionBody(groupID, action, item string) string {
	// The web remote's own mutation (areas/slideshow/lib/ambientRemote.ts).
	return `{"query":"mutation SlideAction($groupID: String!, $slideAction: String!, $item: String) { transitionGroup(groupID: $groupID, slideAction: $slideAction, item: $item) { groupID item presentAtMS } }",` +
		`"variables":{"groupID":"` + groupID + `","slideAction":"` + action + `","item":"` + item + `"}}`
}

// TestGroupRemoteDrivesTheSlideTimeline is the CORE-2990 graph seam: a member
// names the sequence, the remote skips and hides with slideAction, and every
// broadcast names the showing item and what was hidden.
//
// feature:ambient-group-conductor
func TestGroupRemoteDrivesTheSlideTimeline(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_700_000_000, 0).UTC()
	st := storetest.Open(t)
	h := newConductorHandler(st, now)

	groupID := formGroupID(t, h, authorizeViewer)
	if _, errs := post(t, h, joinGroupBody(groupID, 200, 50), authorizeViewer); len(errs) != 0 {
		t.Fatalf("join errors = %#v", errs)
	}
	start := `{"query":"mutation T($groupID: String!, $item: String!){ transitionGroup(groupID:$groupID, item:$item){ groupID } }",` +
		`"variables":{"groupID":"` + groupID + `","item":"media-alpha","slideIndex":0,"intervalMS":10000,"fadeMS":1000,` +
		`"slideItems":["media-alpha","media-beta","media-gamma"]}}`
	if _, errs := post(t, h, start, authorizeViewer); len(errs) != 0 {
		t.Fatalf("start errors = %#v", errs)
	}
	if _, errs := post(t, h, slideActionBody(groupID, "next", ""), authorizeViewer); len(errs) != 0 {
		t.Fatalf("next errors = %#v", errs)
	}
	if _, errs := post(t, h, slideActionBody(groupID, "hide", ""), authorizeViewer); len(errs) != 0 {
		t.Fatalf("hide errors = %#v", errs)
	}
	data, errs := post(t, h, slideActionBody(groupID, "current", ""), authorizeViewer)
	if len(errs) != 0 || !strings.Contains(string(data["transitionGroup"]), `"item":"media-gamma"`) {
		t.Fatalf("current = %s, %#v", data, errs)
	}
	got := slideSyncPayloads(t, st)
	if len(got) != 3 {
		t.Fatalf("slide payloads = %d, want 3", len(got))
	}
	if next := got[1]; next.SlideIndex != 1 || next.Item != "media-beta" || len(next.Hidden) != 0 {
		t.Errorf("next payload = %+v", next)
	}
	if hide := got[2]; hide.SlideIndex != 1 || hide.Item != "media-gamma" || !slices.Equal(hide.Hidden, []string{"media-beta"}) {
		t.Errorf("hide payload = %+v", hide)
	}
	if _, errs := post(t, h, slideActionBody(groupID, "rewind", ""), authorizeViewer); len(errs) == 0 {
		t.Error("an unknown slideAction was accepted")
	}
}
