package graph

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
)

const offlineOwnerQuery = `{"query":"{ offlineOwner { ownerID historyToken } }"}`

func offlineOwnerFor(t *testing.T, handler *Handler, authorize func(*http.Request)) OfflineOwnerInfo {
	t.Helper()
	data, errs := post(t, handler, offlineOwnerQuery, authorize)
	if len(errs) != 0 {
		t.Fatalf("offlineOwner errors = %#v", errs)
	}
	var info OfflineOwnerInfo
	mustUnmarshal(t, data["offlineOwner"], &info)
	return info
}

// guardedReport posts reportPlayback with the given optional guard values;
// an empty value is left out.
func guardedReport(t *testing.T, handler *Handler, mediaID, eventID, token string, position int) (PlaybackReport, []graphError) {
	t.Helper()
	vars := map[string]any{"mediaID": mediaID, "positionSeconds": position, "durationSeconds": 3600}
	if eventID != "" {
		vars["eventID"] = eventID
	}
	if token != "" {
		vars["expectedHistoryToken"] = token
	}
	raw, err := json.Marshal(vars)
	if err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"query":"mutation R($mediaID: String!, $positionSeconds: Int!, $durationSeconds: Int, $eventID: String, $expectedHistoryToken: String) { reportPlayback(mediaID: $mediaID, positionSeconds: $positionSeconds, durationSeconds: $durationSeconds, eventID: $eventID, expectedHistoryToken: $expectedHistoryToken) { mediaID positionSeconds watched duplicate } }","variables":%s}`, raw)
	data, errs := post(t, handler, body, authorizeViewer)
	var report PlaybackReport
	if len(errs) == 0 {
		mustUnmarshal(t, data["reportPlayback"], &report)
	}
	return report, errs
}

func wantReason(t *testing.T, label string, errs []graphError, code ErrorCode, reason ErrorReason) {
	t.Helper()
	if len(errs) != 1 || errs[0].Extensions.Code != code || errs[0].Extensions.Reason != reason {
		t.Fatalf("%s errors = %#v, want %s/%s", label, errs, code, reason)
	}
}

func TestOfflineOwnerAnswersOwnerAndStableToken(t *testing.T) {
	handler := newTestHandler(t)
	first := offlineOwnerFor(t, handler, authorizeViewer)
	if first.OwnerID == "" || first.HistoryToken == "" {
		t.Fatalf("offlineOwner = %#v", first)
	}
	if again := offlineOwnerFor(t, handler, authorizeViewer); again != first {
		t.Fatalf("second offlineOwner = %#v, want %#v", again, first)
	}
}

func TestReportPlaybackHistoryGuard(t *testing.T) {
	handler := newTestHandler(t)
	token := offlineOwnerFor(t, handler, authorizeViewer).HistoryToken

	_, errs := guardedReport(t, handler, "media-alpha", "event-1", "ht-stale", 300)
	wantReason(t, "stale token", errs, ErrorCodeConflict, ErrorReasonHistoryMismatch)
	_, errs = guardedReport(t, handler, "media-alpha", "event-1", "", 300)
	wantReason(t, "eventID alone", errs, ErrorCodeInvalid, ErrorReasonReportRejected)
	_, errs = guardedReport(t, handler, "media-alpha", "", token, 300)
	wantReason(t, "token alone", errs, ErrorCodeInvalid, ErrorReasonReportRejected)

	report, errs := guardedReport(t, handler, "media-alpha", "event-1", token, 300)
	if len(errs) != 0 || report.Duplicate || report.PositionSeconds != 300 {
		t.Fatalf("first report = %#v, %#v", report, errs)
	}
	report, errs = guardedReport(t, handler, "media-alpha", "event-1", token, 900)
	if len(errs) != 0 || !report.Duplicate || report.PositionSeconds != 300 {
		t.Fatalf("repeat report = %#v, %#v; want a duplicate echoing 300", report, errs)
	}

	// Refusals a retry cannot change carry REPORT_REJECTED and keep their
	// code, guarded or not; a stale token wins over a removed Media (O1).
	_, plainErrs := guardedReport(t, handler, "media-missing", "", "", 300)
	if len(plainErrs) != 1 || plainErrs[0].Extensions.Reason != ErrorReasonReportRejected {
		t.Fatalf("unknown media errors = %#v", plainErrs)
	}
	_, errs = guardedReport(t, handler, "media-missing", "event-2", token, 300)
	wantReason(t, "unknown media, current token", errs, plainErrs[0].Extensions.Code, ErrorReasonReportRejected)
	_, errs = guardedReport(t, handler, "media-missing", "event-2", "ht-stale", 300)
	wantReason(t, "unknown media, stale token", errs, ErrorCodeConflict, ErrorReasonHistoryMismatch)
}
