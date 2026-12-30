package graph

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/beamfall/core/internal/stalldiag"
	"github.com/beamfall/core/internal/store/storetest"
)

const (
	stallsQuery   = `{"query":"query { playbackStalls { enabled intervalSeconds retentionSeconds incidents { id sessionID mediaID title startedAt endedAt lostSeconds source cause confidence confidenceKnown } } }"}`
	analysisQuery = `{"query":"query A($incidentID: String, $sessionID: String, $at: String) { playbackStallAnalysis(incidentID: $incidentID, sessionID: $sessionID, at: $at) { incident { id sessionID mediaID title source cause } findings { cause confidence confidenceKnown evidence { key value } fixes } otherStreams uploadCapacityBps uploadCapacityEstimated } }","variables":%s}`
	stallReport   = `{"query":"mutation R($position: Int!, $rebufferMS: Int) { reportPlayback(mediaID: \"media-alpha\", positionSeconds: $position, durationSeconds: 3600, rebufferMS: $rebufferMS) { mediaID } }","variables":%s}`
)

// A retried guarded report is answered as a duplicate and must not count its
// rebuffering again.
// feature:playback-stall-diagnosis
func TestPlaybackStallsIgnoreDuplicateReports(t *testing.T) {
	t.Parallel()
	handler := newTestHandler(t)
	recorder := stalldiag.NewRecorder(stalldiag.DefaultConfig())
	handler.stallDiagnosis = recorder
	token := offlineOwnerFor(t, handler, authorizeViewer).HistoryToken
	body := fmt.Sprintf(`{"query":"mutation R($t: String) { reportPlayback(mediaID: \"media-alpha\", positionSeconds: 104, durationSeconds: 3600, eventTimeMS: 1000, eventID: \"stall-event\", expectedHistoryToken: $t, rebufferMS: 4000) { duplicate } }","variables":{"t":%q}}`, token)
	for range 2 {
		if _, errs := post(t, handler, body, authorizeViewer); len(errs) != 0 {
			t.Fatalf("reportPlayback errors = %#v", errs)
		}
	}
	if n := len(recorder.Timeline(time.Now()).Reports); n != 1 {
		t.Fatalf("recorded %d reports for one event sent twice, want 1", n)
	}
}

// feature:playback-stall-diagnosis
func TestPlaybackStallsFromClientRebufferReports(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	recorder := stalldiag.NewRecorder(stalldiag.DefaultConfig())
	handler.stallDiagnosis = recorder

	// A client that reports rebufferMS is diagnosed from its own reports.
	for _, vars := range []string{`{"position":100,"rebufferMS":0}`, `{"position":104,"rebufferMS":8000}`} {
		if _, errs := post(t, handler, fmt.Sprintf(stallReport, vars), authorizeViewer); len(errs) != 0 {
			t.Fatalf("reportPlayback errors = %#v", errs)
		}
	}
	// A client that does not is left to inference: its report is recorded
	// without a rebuffer count.
	if _, errs := post(t, handler, fmt.Sprintf(stallReport, `{"position":10}`), authorizeRevealed); len(errs) != 0 {
		t.Fatalf("reportPlayback errors = %#v", errs)
	}
	reported := map[string]bool{}
	for _, r := range recorder.Timeline(time.Now()).Reports {
		reported[r.Stream.SessionID] = reported[r.Stream.SessionID] || r.RebufferReported
	}
	if !reported["session-default"] || reported["session-revealed"] {
		t.Fatalf("rebuffer reported by session = %#v, want session-default only", reported)
	}
	// rebufferMS is refused unless it is a whole number of milliseconds up to
	// an hour.
	for _, bad := range []string{"-1", "0.5", "3600001", `"60"`} {
		if _, errs := post(t, handler, fmt.Sprintf(stallReport, `{"position":105,"rebufferMS":`+bad+`}`), authorizeViewer); len(errs) == 0 {
			t.Fatalf("reportPlayback with rebufferMS %s succeeded, want an error", bad)
		}
	}

	_, errs := post(t, handler, stallsQuery, authorizeManager)
	if len(errs) == 0 || errs[0].Message != "admin session required" {
		t.Fatalf("non-admin playbackStalls errors = %#v, want admin-session gate", errs)
	}
	_, errs = post(t, handler, fmt.Sprintf(analysisQuery, `{"incidentID":"x"}`), authorizeManager)
	if len(errs) == 0 || errs[0].Message != "admin session required" {
		t.Fatalf("non-admin playbackStallAnalysis errors = %#v, want admin-session gate", errs)
	}
	openManagerAdminSession(t, st)

	data, errs := post(t, handler, stallsQuery, authorizeManager)
	if len(errs) != 0 {
		t.Fatalf("playbackStalls errors = %#v", errs)
	}
	var stalls PlaybackStallsInfo
	if err := json.Unmarshal(data["playbackStalls"], &stalls); err != nil {
		t.Fatal(err)
	}
	if !stalls.Enabled || stalls.IntervalSeconds != 15 || stalls.RetentionSeconds != 6*3600 || len(stalls.Incidents) != 1 {
		t.Fatalf("playbackStalls = %#v, want enabled defaults and one incident", stalls)
	}
	inc := stalls.Incidents[0]
	if inc.SessionID != "session-default" || inc.MediaID != "media-alpha" || inc.Source != "client" ||
		inc.LostSeconds != 8 || inc.Title == "" || inc.Cause != "client" {
		t.Fatalf("incident = %#v, want an 8s client incident on media-alpha with no server cause", inc)
	}

	data, errs = post(t, handler, fmt.Sprintf(analysisQuery, fmt.Sprintf(`{"incidentID":%q}`, inc.ID)), authorizeManager)
	if len(errs) != 0 {
		t.Fatalf("playbackStallAnalysis errors = %#v", errs)
	}
	var analysis PlaybackStallAnalysisInfo
	if err := json.Unmarshal(data["playbackStallAnalysis"], &analysis); err != nil {
		t.Fatal(err)
	}
	if analysis.Incident.ID != inc.ID || len(analysis.Findings) == 0 || analysis.Findings[0].Cause != "client" ||
		len(analysis.Findings[0].Fixes) == 0 {
		t.Fatalf("analysis = %#v, want the incident with a client finding and fixes", analysis)
	}

	for vars, want := range map[string]string{
		`{"incidentID":"missing"}`: "unknown stall incident",
		`{}`:                       "incidentID, or sessionID with at, is required",
		`{"incidentID":"x","sessionID":"session-default"}`:           "incidentID, or sessionID with at, is required",
		`{"sessionID":"session-default","at":"yesterday"}`:           "at must be an RFC 3339 time",
		`{"sessionID":"session-nobody","at":"2026-12-08T00:00:00Z"}`: "playback for that session at that time not found",
	} {
		_, errs := post(t, handler, fmt.Sprintf(analysisQuery, vars), authorizeManager)
		if len(errs) == 0 || errs[0].Message != want {
			t.Errorf("playbackStallAnalysis(%s) errors = %#v, want %q", vars, errs, want)
		}
	}
}

// feature:playback-stall-diagnosis
func TestPlaybackStallAnalysisForSessionAtTime(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	recorder := stalldiag.NewRecorder(stalldiag.DefaultConfig())
	handler.stallDiagnosis = recorder
	openManagerAdminSession(t, st)

	// An operator asks about a moment no incident covers: the analysis is of
	// that moment, under the operator source. A Media the caller cannot see
	// keeps its ID but loses its title.
	seen := time.Now().Add(-2 * time.Minute).Truncate(time.Second)
	recorder.Record(stalldiag.Tick{At: seen, Server: stalldiag.Server{Known: true, OK: true, Latency: 5 * time.Millisecond},
		Streams: []stalldiag.StreamSample{{Stream: stalldiag.StreamKey{SessionID: "session-ops", MediaID: "media-gone"}, Method: "direct"}}})
	vars := fmt.Sprintf(`{"sessionID":"session-ops","at":%q}`, seen.Add(time.Minute).UTC().Format(time.RFC3339))
	data, errs := post(t, handler, fmt.Sprintf(analysisQuery, vars), authorizeManager)
	if len(errs) != 0 {
		t.Fatalf("playbackStallAnalysis errors = %#v", errs)
	}
	var analysis PlaybackStallAnalysisInfo
	if err := json.Unmarshal(data["playbackStallAnalysis"], &analysis); err != nil {
		t.Fatal(err)
	}
	if got := analysis.Incident; got.Source != "operator" || got.SessionID != "session-ops" || got.MediaID != "media-gone" || got.Title != "" {
		t.Fatalf("incident = %#v, want an untitled operator incident for session-ops", got)
	}
	if len(analysis.Findings) == 0 {
		t.Fatalf("analysis = %#v, want at least the fallback finding", analysis)
	}
}

// feature:playback-stall-diagnosis
func TestPlaybackStallsOffReportsNothing(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	cfg := stalldiag.DefaultConfig()
	cfg.Enabled = false
	handler.stallDiagnosis = stalldiag.NewRecorder(cfg)
	openManagerAdminSession(t, st)

	if _, errs := post(t, handler, fmt.Sprintf(stallReport, `{"position":104,"rebufferMS":8000}`), authorizeViewer); len(errs) != 0 {
		t.Fatalf("reportPlayback errors = %#v", errs)
	}
	data, errs := post(t, handler, stallsQuery, authorizeManager)
	if len(errs) != 0 {
		t.Fatalf("playbackStalls errors = %#v", errs)
	}
	var stalls PlaybackStallsInfo
	if err := json.Unmarshal(data["playbackStalls"], &stalls); err != nil {
		t.Fatal(err)
	}
	if stalls.Enabled || len(stalls.Incidents) != 0 {
		t.Fatalf("playbackStalls = %#v, want off with no incidents", stalls)
	}
	_, errs = post(t, handler, fmt.Sprintf(analysisQuery, `{"incidentID":"x"}`), authorizeManager)
	if len(errs) == 0 || errs[0].Message != "playback stall diagnosis is off" {
		t.Fatalf("playbackStallAnalysis errors = %#v, want off", errs)
	}
}
