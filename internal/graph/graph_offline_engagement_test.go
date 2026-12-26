package graph

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store/storetest"
)

const replayMutation = `mutation Replay($events: [OfflineEngagementEventInput!]!) { replayOfflineEngagement(events: $events) { applied duplicates rejected results { eventID status reason } } }`

func replayBody(t *testing.T, events ...map[string]any) string {
	t.Helper()
	body, err := json.Marshal(map[string]any{"query": replayMutation, "variables": map[string]any{"events": events}})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func replay(t *testing.T, h *Handler, body string) OfflineEngagementReplay {
	t.Helper()
	data, errs := post(t, h, body, authorizeViewer)
	if len(errs) != 0 {
		t.Fatalf("replayOfflineEngagement errors = %#v", errs)
	}
	var out OfflineEngagementReplay
	if err := json.Unmarshal(data["replayOfflineEngagement"], &out); err != nil {
		t.Fatalf("decode: %v (%s)", err, data["replayOfflineEngagement"])
	}
	return out
}

// TestReplayOfflineEngagementAppliesOnceAndRejectsHidden pins the B7 wire
// behaviour: events apply in played-at order, a resend reads as duplicate,
// unknown Media is rejected without a record, completion fires the watched
// observer once, and one engagement-changed invalidation follows the batch.
func TestReplayOfflineEngagementAppliesOnceAndRejectsHidden(t *testing.T) {
	st := storetest.Open(t)
	h := newTestHandlerWithStore(st)
	obs := &fakeWatchedObserver{}
	h.SetWatchedObserver(obs)
	base := time.Now().Add(-time.Hour).UnixMilli()
	before := engagementInvalidations(t, st, "profile-default")

	body := replayBody(t,
		map[string]any{"eventID": "evt-2", "mediaID": "media-alpha", "positionSeconds": 120, "durationSeconds": 120, "completed": true, "playedAtMS": base + 2000},
		map[string]any{"eventID": "evt-1", "mediaID": "media-alpha", "positionSeconds": 30, "durationSeconds": 120, "completed": false, "playedAtMS": base + 1000},
		map[string]any{"eventID": "evt-x", "mediaID": "media-does-not-exist", "positionSeconds": 1, "completed": false, "playedAtMS": base},
	)
	out := replay(t, h, body)
	if out.Applied != 2 || out.Duplicates != 0 || out.Rejected != 1 {
		t.Fatalf("counts = %+v", out)
	}
	order := []string{}
	for _, r := range out.Results {
		order = append(order, r.EventID+":"+r.Status)
	}
	if got := strings.Join(order, ","); got != "evt-x:rejected,evt-1:applied,evt-2:applied" {
		t.Fatalf("results = %s, want played-at order", got)
	}
	if out.Results[0].Reason == nil || *out.Results[0].Reason != "unknown media" {
		t.Fatalf("rejected reason = %v", out.Results[0].Reason)
	}
	progress, ok, err := st.PlaybackProgressFor(t.Context(), "profile-default", "media-alpha")
	if err != nil || !ok || !progress.Watched {
		t.Fatalf("progress = %+v ok=%v err=%v, want watched", progress, ok, err)
	}
	if obs.count() != 1 {
		t.Fatalf("watched observer fired %d times, want 1", obs.count())
	}
	if want := time.UnixMilli(base + 2000).UTC(); !obs.got[0].WatchedAt.Equal(want) {
		t.Fatalf("scrobble WatchedAt = %v, want the offline play time %v", obs.got[0].WatchedAt, want)
	}
	if got := engagementInvalidations(t, st, "profile-default") - before; got != 1 {
		t.Fatalf("engagement invalidations = %d, want 1", got)
	}

	again := replay(t, h, body)
	if again.Applied != 0 || again.Duplicates != 2 || again.Rejected != 1 {
		t.Fatalf("resend counts = %+v, want 2 duplicates and the rejection again", again)
	}
	if obs.count() != 1 {
		t.Fatalf("resend re-fired the watched observer (%d)", obs.count())
	}
	if got := engagementInvalidations(t, st, "profile-default") - before; got != 1 {
		t.Fatalf("a duplicate-only resend emitted an invalidation (%d)", got)
	}
}

func TestReplayOfflineEngagementRefusesOversizeBatchAndBadEvents(t *testing.T) {
	h := newTestHandlerWithStore(storetest.Open(t))
	events := make([]map[string]any, 501)
	for i := range events {
		events[i] = map[string]any{"eventID": fmt.Sprintf("e-%d", i), "mediaID": "media-alpha", "positionSeconds": 1, "completed": false, "playedAtMS": 1000}
	}
	if _, errs := post(t, h, replayBody(t, events...), authorizeViewer); len(errs) == 0 {
		t.Fatal("501 events must be refused")
	}

	out := replay(t, h, replayBody(t,
		map[string]any{"eventID": "neg", "mediaID": "media-alpha", "positionSeconds": -5, "completed": false, "playedAtMS": 1000},
		map[string]any{"eventID": "nots", "mediaID": "media-alpha", "positionSeconds": 5, "completed": false, "playedAtMS": 0},
	))
	if out.Applied != 0 || out.Rejected != 2 {
		t.Fatalf("bad events = %+v, want both rejected", out)
	}
	if _, ok, _ := h.store.PlaybackProgressFor(t.Context(), "profile-default", "media-alpha"); ok {
		t.Fatal("a rejected event wrote progress")
	}

	// A malformed field must not consume the event ID: it is refused, and the
	// corrected resend applies.
	at := time.Now().Add(-time.Minute).UnixMilli()
	for _, bad := range []map[string]any{
		{"eventID": "fix-me", "mediaID": "media-alpha", "completed": false, "playedAtMS": at},
		{"eventID": "fix-me", "mediaID": "media-alpha", "positionSeconds": 5, "completed": "yes", "playedAtMS": at},
		{"eventID": "fix-me", "mediaID": "media-alpha", "positionSeconds": 5.5, "completed": false, "playedAtMS": at},
	} {
		data, errs := post(t, h, replayBody(t, bad), authorizeViewer)
		if len(errs) == 0 {
			var out OfflineEngagementReplay
			if err := json.Unmarshal(data["replayOfflineEngagement"], &out); err != nil || out.Rejected != 1 {
				t.Fatalf("malformed %v = %s, want rejected", bad, data["replayOfflineEngagement"])
			}
		}
	}
	fixed := replay(t, h, replayBody(t,
		map[string]any{"eventID": "fix-me", "mediaID": "media-alpha", "positionSeconds": 5, "completed": false, "playedAtMS": at}))
	if fixed.Applied != 1 {
		t.Fatalf("corrected resend = %+v, want applied", fixed)
	}
}

func TestReplayOfflineEngagementHonoursExpectedProfile(t *testing.T) {
	h := newTestHandlerWithStore(storetest.Open(t))
	body, _ := json.Marshal(map[string]any{
		"query": `mutation Replay($events: [OfflineEngagementEventInput!]!, $expectedProfileID: ID) { replayOfflineEngagement(events: $events, expectedProfileID: $expectedProfileID) { applied } }`,
		"variables": map[string]any{
			"expectedProfileID": "profile-other",
			"events":            []map[string]any{{"eventID": "e1", "mediaID": "media-alpha", "positionSeconds": 5, "completed": false, "playedAtMS": 1000}},
		},
	})
	if _, errs := post(t, h, string(body), authorizeViewer); len(errs) == 0 {
		t.Fatal("a mismatched expectedProfileID must refuse the batch")
	}
	if _, ok, _ := h.store.PlaybackProgressFor(t.Context(), "profile-default", "media-alpha"); ok {
		t.Fatal("a refused batch wrote progress")
	}
}

// A play held offline and replayed after its history was deleted must not
// bring the history back (CORE-3838). The replay answers rejected, which is
// terminal for the client, and a backdated reportPlayback with no token, the
// Android queue's path, answers success and records nothing.
func TestOfflineReplayFromBeforeAHistoryDeletionIsNotRecorded(t *testing.T) {
	st := storetest.Open(t)
	h := newTestHandlerWithStore(st)
	played := time.Now().Add(-time.Hour).UnixMilli()
	held := replayBody(t, map[string]any{"eventID": "evt-held", "mediaID": "media-alpha", "positionSeconds": 30, "durationSeconds": 120, "completed": false, "playedAtMS": played})
	if out := replay(t, h, held); out.Applied != 1 {
		t.Fatalf("first replay = %+v, want applied", out)
	}
	delBody := `{"query":"mutation D($scope: String!, $pin: String){ deleteMyEngagement(scope: $scope, pin: $pin){ scope } }","variables":{"scope":"all","pin":"1234"}}`
	if _, errs := post(t, h, delBody, authorizeViewer); len(errs) != 0 {
		t.Fatalf("deleteMyEngagement errors = %#v", errs)
	}

	out := replay(t, h, held)
	if out.Rejected != 1 || out.Applied != 0 || out.Duplicates != 0 {
		t.Fatalf("resent replay = %+v, want rejected", out)
	}
	if reason := out.Results[0].Reason; reason == nil || *reason != "played before this history was erased" {
		t.Fatalf("rejected reason = %v", reason)
	}
	report := fmt.Sprintf(`{"query":"mutation R($mediaID: String!, $positionSeconds: Int!, $durationSeconds: Int, $eventTimeMS: Int){ reportPlayback(mediaID: $mediaID, positionSeconds: $positionSeconds, durationSeconds: $durationSeconds, eventTimeMS: $eventTimeMS){ positionSeconds } }","variables":{"mediaID":"media-alpha","positionSeconds":40,"durationSeconds":120,"eventTimeMS":%d}}`, played+1000)
	if _, errs := post(t, h, report, authorizeViewer); len(errs) != 0 {
		t.Fatalf("backdated reportPlayback errors = %#v, want success so the queue drains", errs)
	}
	if progress, ok, err := st.PlaybackProgressFor(t.Context(), "profile-default", "media-alpha"); err != nil || ok {
		t.Fatalf("deleted history came back: %+v ok=%v err=%v", progress, ok, err)
	}
}

func TestPlaysWithWatchHistoryOffAreTerminalAndSilent(t *testing.T) {
	st := storetest.Open(t)
	h := newTestHandlerWithStore(st)
	obs := &fakeWatchedObserver{}
	h.SetWatchedObserver(obs)
	if err := st.SetLibraryWatchHistory(t.Context(), "library-local", false); err != nil {
		t.Fatal(err)
	}
	before := engagementInvalidations(t, st, "profile-default")

	out := replay(t, h, replayBody(t, map[string]any{"eventID": "evt-off", "mediaID": "media-alpha", "positionSeconds": 120, "durationSeconds": 120, "completed": true, "playedAtMS": time.Now().Add(-time.Hour).UnixMilli()}))
	if out.Rejected != 1 || out.Applied != 0 || out.Duplicates != 0 {
		t.Fatalf("replay = %+v, want rejected so the client drops the event", out)
	}
	if reason := out.Results[0].Reason; reason == nil || *reason != "this Library keeps no watch history" {
		t.Fatalf("rejected reason = %v", reason)
	}
	for _, report := range []string{
		`"positionSeconds":40`, `"positionSeconds":120`,
		`"positionSeconds":60,"paused":true`, `"positionSeconds":120,"finished":true`,
	} {
		body := fmt.Sprintf(`{"query":"mutation R($mediaID: String!, $positionSeconds: Int!, $durationSeconds: Int, $paused: Boolean, $finished: Boolean){ reportPlayback(mediaID: $mediaID, positionSeconds: $positionSeconds, durationSeconds: $durationSeconds, paused: $paused, finished: $finished){ mediaID positionSeconds } }","variables":{"mediaID":"media-alpha","durationSeconds":120,%s}}`, report)
		data, errs := post(t, h, body, authorizeViewer)
		if len(errs) != 0 {
			t.Fatalf("reportPlayback(%s) errors = %#v", report, errs)
		}
		if !strings.Contains(string(data["reportPlayback"]), `"mediaID":"media-alpha"`) {
			t.Fatalf("reportPlayback(%s) = %s, want the reported item's ID", report, data["reportPlayback"])
		}
	}
	if obs.count() != 0 {
		t.Fatalf("watched observer fired %d times, want none", obs.count())
	}
	if got := engagementInvalidations(t, st, "profile-default") - before; got != 0 {
		t.Fatalf("engagement invalidations = %d, want none", got)
	}
}

// CORE-5144: a title finished twice offline reaches the watched observer, and
// so any scrobble service, once per finish, each at its own time; a resend
// reaches it no more.
func TestReplayOfflineEngagementReportsEachFinish(t *testing.T) {
	st := storetest.Open(t)
	h := newTestHandlerWithStore(st)
	obs := &fakeWatchedObserver{}
	h.SetWatchedObserver(obs)
	base := time.Now().Add(-time.Hour).UnixMilli()
	event := func(id string, position int, completed bool, at int64) map[string]any {
		return map[string]any{"eventID": id, "mediaID": "media-alpha", "positionSeconds": position, "durationSeconds": 120, "completed": completed, "playedAtMS": at}
	}
	body := replayBody(t, event("evt-1", 120, true, base), event("evt-2", 10, false, base+1000), event("evt-3", 120, true, base+130_000))
	for range 2 {
		replay(t, h, body)
	}
	if obs.count() != 2 || !obs.got[0].WatchedAt.Equal(time.UnixMilli(base).UTC()) || !obs.got[1].WatchedAt.Equal(time.UnixMilli(base+130_000).UTC()) {
		t.Fatalf("watched observer got %+v, want the two finishes at their own times", obs.got)
	}
	progress, ok, err := st.PlaybackProgressFor(t.Context(), "profile-default", "media-alpha")
	if err != nil || !ok || !progress.Watched || progress.PlayCount != 2 {
		t.Fatalf("progress = %+v ok=%v err=%v, want watched with two plays", progress, ok, err)
	}
}
