package graph

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/beamfall/core/internal/conductor"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func slideBody(groupID string, index int, intervalMS, fadeMS int64) string {
	return `{"query":"mutation T($groupID: String!, $item: String!, $positionMS: Int!){ transitionGroup(groupID:$groupID, item:$item, positionMS:$positionMS){ groupID item presentAtMS } }",` +
		`"variables":{"groupID":"` + groupID + `","item":"media-alpha","positionMS":0,"slideIndex":` + jsonNumber(int64(index)) +
		`,"intervalMS":` + jsonNumber(intervalMS) + `,"fadeMS":` + jsonNumber(fadeMS) + `,"queue":"/slideshow?collection=c1"}}`
}

func slideSyncPayloads(t *testing.T, st *store.Store) []store.GroupSyncPayload {
	t.Helper()
	events, err := st.ReadEventOutbox(t.Context(), 0, 256)
	if err != nil {
		t.Fatalf("ReadEventOutbox: %v", err)
	}
	var out []store.GroupSyncPayload
	for _, e := range events {
		if e.AggregateType != store.OutboxAggregateGroup {
			continue
		}
		var p store.GroupSyncPayload
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			t.Fatalf("decode payload: %v", err)
		}
		if p.Slides {
			out = append(out, p)
		}
	}
	return out
}

// TestGroupSlideTransitionCarriesTheTimeline is the CORE-2989 acceptance at
// the graph seam: a slide transition broadcasts the slide index, interval,
// fade and queue anchored one pre-buffer window ahead on the server clock, and
// a member that (re)joins is re-sent the anchor so it syncs in mid-slideshow.
//
// feature:ambient-group-conductor
func TestGroupSlideTransitionCarriesTheTimeline(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_700_000_000, 0).UTC()
	st := storetest.Open(t)
	h := newConductorHandler(st, now)

	groupID := formGroupID(t, h, authorizeViewer)
	if _, errs := post(t, h, joinGroupBody(groupID, 200, 50), authorizeViewer); len(errs) != 0 {
		t.Fatalf("join errors = %#v", errs)
	}
	if _, errs := post(t, h, slideBody(groupID, 3, 12000, 2000), authorizeViewer); len(errs) != 0 {
		t.Fatalf("slide transition errors = %#v", errs)
	}
	got := slideSyncPayloads(t, st)
	if len(got) != 1 {
		t.Fatalf("slide sync events = %d, want 1", len(got))
	}
	p := got[0]
	want := now.Add(conductor.PreBufferWindow).UnixMilli()
	if p.SlideIndex != 3 || p.IntervalMS != 12000 || p.FadeMS != 2000 ||
		p.Queue != "/slideshow?collection=c1" || p.PresentAtMS != want || p.Paused {
		t.Fatalf("slide payload = %#v, want index 3 interval 12000 fade 2000 present %d", p, want)
	}

	if _, errs := post(t, h, joinGroupBody(groupID, 150, 40), authorizeViewer); len(errs) != 0 {
		t.Fatalf("rejoin errors = %#v", errs)
	}
	if got := slideSyncPayloads(t, st); len(got) != 2 || got[1].SlideIndex != 3 {
		t.Fatalf("rejoin slide sync = %#v, want the anchor re-sent", got)
	}

	if _, errs := post(t, h, slideBody(groupID, 0, 10, 0), authorizeViewer); len(errs) == 0 ||
		errs[0].Message != "invalid slide timeline" {
		t.Fatalf("invalid timeline errors = %#v, want invalid slide timeline", errs)
	}
}
