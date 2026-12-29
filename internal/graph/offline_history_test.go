package graph

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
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

// guardEventClock stamps guarded reports with increasing event times, as an
// offline client does.
var guardEventClock atomic.Int64

// guardedReport posts reportPlayback with the given optional guard values;
// an empty value is left out. A report naming eventID carries eventTimeMS.
func guardedReport(t *testing.T, handler *Handler, mediaID, eventID, token string, position int) (PlaybackReport, []graphError) {
	t.Helper()
	vars := map[string]any{"mediaID": mediaID, "positionSeconds": position, "durationSeconds": 3600}
	if eventID != "" {
		vars["eventID"] = eventID
		vars["eventTimeMS"] = 1_000_000 + guardEventClock.Add(1)
	}
	if token != "" {
		vars["expectedHistoryToken"] = token
	}
	raw, err := json.Marshal(vars)
	if err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"query":"mutation R($mediaID: String!, $positionSeconds: Int!, $durationSeconds: Int, $eventTimeMS: Int, $eventID: String, $expectedHistoryToken: String) { reportPlayback(mediaID: $mediaID, positionSeconds: $positionSeconds, durationSeconds: $durationSeconds, eventTimeMS: $eventTimeMS, eventID: $eventID, expectedHistoryToken: $expectedHistoryToken) { mediaID positionSeconds watched duplicate } }","variables":%s}`, raw)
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
	t.Parallel()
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
	t.Parallel()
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

func historyDelete(t *testing.T, handler *Handler, token, pin string) (MyDataDeleteResult, []graphError) {
	t.Helper()
	body := fmt.Sprintf(`{"query":"mutation D($scope: String!, $pin: String, $expectedHistoryToken: String){ deleteMyEngagement(scope: $scope, pin: $pin, expectedHistoryToken: $expectedHistoryToken){ scope historyToken } }","variables":{"scope":"all","pin":%q,"expectedHistoryToken":%q}}`, pin, token)
	data, errs := post(t, handler, body, authorizeViewer)
	var result MyDataDeleteResult
	if len(errs) == 0 {
		mustUnmarshal(t, data["deleteMyEngagement"], &result)
	}
	return result, errs
}

// deleteMyEngagement compares expectedHistoryToken before the PIN: a stale
// token counts no PIN attempt, and the answer carries the new token (C7).
func TestDeleteMyEngagementHistoryToken(t *testing.T) {
	t.Parallel()
	handler := newTestHandler(t)
	mydataSeedEngagement(t, handler, authorizeViewer)
	old := offlineOwnerFor(t, handler, authorizeViewer).HistoryToken
	for i := 0; i < myDataDeleteBackoff.FreeAttempts+2; i++ {
		_, errs := historyDelete(t, handler, "ht-stale", "0000")
		wantReason(t, "stale-token delete", errs, ErrorCodeConflict, ErrorReasonHistoryMismatch)
	}
	if s := mydataReadEngagement(t, handler, authorizeViewer); len(s.PlaybackProgress) != 1 {
		t.Fatalf("stale-token deletes removed data: %#v", s)
	}
	result, errs := historyDelete(t, handler, old, "1234")
	if len(errs) != 0 {
		t.Fatalf("current-token delete errors = %#v (a stale token must not count PIN attempts)", errs)
	}
	if result.HistoryToken == "" || result.HistoryToken == old {
		t.Fatalf("delete answer token = %q (old %q)", result.HistoryToken, old)
	}
	if now := offlineOwnerFor(t, handler, authorizeViewer).HistoryToken; now != result.HistoryToken {
		t.Fatalf("offlineOwner after delete = %q, want %q", now, result.HistoryToken)
	}
	_, errs = guardedReport(t, handler, "media-alpha", "event-old", old, 300)
	wantReason(t, "report under the replaced token", errs, ErrorCodeConflict, ErrorReasonHistoryMismatch)
	if report, errs := guardedReport(t, handler, "media-alpha", "event-new", result.HistoryToken, 300); len(errs) != 0 || report.Duplicate {
		t.Fatalf("report under the new token = %#v, %#v", report, errs)
	}
}

// TestReportHistoryGuardRefusesPlayerBoundScopes pins C6 for player-bound
// sessions: a report naming eventID or expectedHistoryToken is refused with
// REPORT_REJECTED before any token read, and an unguarded one passes on to the
// store, which still refuses a tombstoned owner. A Profile session's guard
// carries its session ID so a Device-less ledger entry is keyed by it.
func TestReportHistoryGuardRefusesPlayerBoundScopes(t *testing.T) {
	t.Parallel()
	handler := newTestHandler(t)
	ctx := context.Background()
	player := auth.Scope{SessionID: "session-display", ProfileID: "profile-player", PlayerProfileID: "profile-player", OwnerID: "owner-player"}
	for _, vars := range []map[string]any{
		{"eventID": "event-1", "expectedHistoryToken": "ht-x"},
		{"eventID": "event-1"},
		{"expectedHistoryToken": "ht-x"},
	} {
		_, err := handler.reportHistoryGuard(ctx, player, request{Variables: vars})
		var reasoned reasonedClientError
		if !errors.As(err, &reasoned) || reasoned.reason != ErrorReasonReportRejected || !strings.Contains(err.Error(), "player-bound") {
			t.Fatalf("player-bound guard %v err = %v, want REPORT_REJECTED", vars, err)
		}
	}
	if guard, err := handler.reportHistoryGuard(ctx, player, request{Variables: map[string]any{}}); err != nil || guard.Active() {
		t.Fatalf("unguarded player-bound report = %+v, %v; want no guard", guard, err)
	}

	token := offlineOwnerFor(t, handler, authorizeViewer).HistoryToken
	profile, err := handler.store.Profile(ctx, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	viewer := auth.Scope{SessionID: "session-default", ProfileID: "profile-default", OwnerID: profile.OwnerID}
	if _, err := handler.reportHistoryGuard(ctx, viewer, request{Variables: map[string]any{"eventID": "event-1", "expectedHistoryToken": token}}); !isReportRejected(err) {
		t.Fatalf("guarded report without eventTimeMS err = %v, want REPORT_REJECTED", err)
	}
	guard, err := handler.reportHistoryGuard(ctx, viewer, request{Variables: map[string]any{"eventID": "event-1", "expectedHistoryToken": token, "eventTimeMS": float64(1000)}})
	if err != nil || guard.SessionID != "session-default" || guard.OwnerID != profile.OwnerID {
		t.Fatalf("viewer guard = %+v, %v; want the session and owner", guard, err)
	}
}

func isReportRejected(err error) bool {
	var reasoned reasonedClientError
	return errors.As(err, &reasoned) && reasoned.reason == ErrorReasonReportRejected
}

// TestReportPlaybackRejectsOnlyPermanentRefusals pins P2-c: a bad argument
// the store refuses (a negative position) carries REPORT_REJECTED, while a
// store failure stays a plain error the client retries.
func TestReportPlaybackRejectsOnlyPermanentRefusals(t *testing.T) {
	t.Parallel()
	handler := newTestHandler(t)
	ctx := context.Background()
	profile, err := handler.store.Profile(ctx, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	viewer := auth.Scope{SessionID: "session-default", ProfileID: "profile-default", OwnerID: profile.OwnerID}
	report := func(position int) error {
		_, err := handler.reportPlayback(ctx, viewer, request{Variables: map[string]any{"mediaID": "media-alpha", "positionSeconds": float64(position)}})
		return err
	}
	if _, errs := guardedReport(t, handler, "media-alpha", "", "", -5); len(errs) != 1 || errs[0].Extensions.Reason != ErrorReasonReportRejected {
		t.Fatalf("negative position errors = %#v, want REPORT_REJECTED", errs)
	}
	if err := handler.store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := report(30); err == nil || isReportRejected(err) {
		t.Fatalf("store failure err = %v, want a retryable error without REPORT_REJECTED", err)
	}
}

// TestDeleteMyEngagementSerializesTokenRotationWithThePIN pins P2-e: while
// another deletion of the same owner holds the owner's lock and rotates the
// token, a guarded delete waits, then answers HISTORY_MISMATCH from its token
// check instead of counting a PIN attempt against the token it read before.
func TestDeleteMyEngagementSerializesTokenRotationWithThePIN(t *testing.T) {
	handler := newTestHandler(t)
	ctx := context.Background()
	mydataSeedEngagement(t, handler, authorizeViewer)
	old := offlineOwnerFor(t, handler, authorizeViewer).HistoryToken
	profile, err := handler.store.Profile(ctx, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	lock, _ := handler.historyDeleteLocks.LoadOrStore(profile.OwnerID, &sync.Mutex{})
	lock.(*sync.Mutex).Lock()
	done := make(chan []graphError, 1)
	go func() {
		_, errs := historyDelete(t, handler, old, "0000")
		done <- errs
	}()
	time.Sleep(50 * time.Millisecond)
	if _, err := handler.store.DeleteMyEngagementAudited(ctx, "profile-default", store.MyDataDeleteAll, "", store.LibraryFilter{}, store.ActivityEntry{
		OccurredAt: time.Now().UTC(), Action: store.ActivityMyDataDelete, ProfileID: "profile-default", TargetType: "all",
	}, &old); err != nil {
		t.Fatal(err)
	}
	lock.(*sync.Mutex).Unlock()
	wantReason(t, "delete racing a rotation", <-done, ErrorCodeConflict, ErrorReasonHistoryMismatch)
}

// TestReportHistoryGuardRefusesAMalformedField pins P2-a: a present guard
// field, even empty or not a string, makes the report guarded and is refused
// with REPORT_REJECTED; only absent or null fields mean no guard.
func TestReportHistoryGuardRefusesAMalformedField(t *testing.T) {
	t.Parallel()
	handler := newTestHandler(t)
	ctx := context.Background()
	token := offlineOwnerFor(t, handler, authorizeViewer).HistoryToken
	profile, err := handler.store.Profile(ctx, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	viewer := auth.Scope{SessionID: "session-default", ProfileID: "profile-default", OwnerID: profile.OwnerID}
	for _, vars := range []map[string]any{
		{"eventID": "", "expectedHistoryToken": token, "eventTimeMS": float64(1000)},
		{"eventID": float64(7), "expectedHistoryToken": token, "eventTimeMS": float64(1000)},
		{"eventID": "event-1", "expectedHistoryToken": "", "eventTimeMS": float64(1000)},
		{"eventID": "event-1", "expectedHistoryToken": true, "eventTimeMS": float64(1000)},
		{"eventID": ""},
	} {
		if _, err := handler.reportHistoryGuard(ctx, viewer, request{Variables: vars}); !isReportRejected(err) {
			t.Fatalf("guard %v err = %v, want REPORT_REJECTED", vars, err)
		}
	}
	guard, err := handler.reportHistoryGuard(ctx, viewer, request{Variables: map[string]any{"eventID": nil, "expectedHistoryToken": nil}})
	if err != nil || guard.Active() {
		t.Fatalf("null guard fields = %+v, %v; want no guard", guard, err)
	}
	body := `{"query":"mutation D($t: Int){ deleteMyEngagement(scope: \"all\", pin: \"1234\", expectedHistoryToken: $t){ scope } }","variables":{"t":5}}`
	if _, errs := post(t, handler, body, authorizeViewer); len(errs) == 0 {
		t.Fatal("non-string deletion token was accepted")
	}
}

// TestOperatorDeleteHoldsTheOwnersHistoryDeleteLock pins round-2 P2: the
// operator erasure replaces the target owner's token under the same per-owner
// lock as deleteMyEngagement, so it cannot rotate between that path's token
// compare and its PIN accounting.
func TestOperatorDeleteHoldsTheOwnersHistoryDeleteLock(t *testing.T) {
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	openManagerAdminSession(t, st)
	ctx := context.Background()
	mydataSeedEngagement(t, handler, authorizeViewer)
	old := offlineOwnerFor(t, handler, authorizeViewer).HistoryToken
	profile, err := handler.store.Profile(ctx, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	lock, _ := handler.historyDeleteLocks.LoadOrStore(profile.OwnerID, &sync.Mutex{})
	lock.(*sync.Mutex).Lock()
	done := make(chan []graphError, 1)
	go func() {
		_, errs := post(t, handler, `{"query":"mutation D($profileID: String!){ operatorDeleteProfileData(profileID: $profileID){ profileID } }","variables":{"profileID":"profile-default"}}`, authorizeManager)
		done <- errs
	}()
	time.Sleep(100 * time.Millisecond)
	if got := offlineOwnerFor(t, handler, authorizeViewer).HistoryToken; got != old {
		lock.(*sync.Mutex).Unlock()
		t.Fatalf("operator delete rotated the token while the owner's lock was held: %q -> %q", old, got)
	}
	lock.(*sync.Mutex).Unlock()
	if errs := <-done; len(errs) != 0 {
		t.Fatalf("operator delete errors = %#v", errs)
	}
	if got := offlineOwnerFor(t, handler, authorizeViewer).HistoryToken; got == old {
		t.Fatal("operator delete did not replace the token")
	}
}

// TestOperatorDeleteOfAnUnknownProfileStillTakesTheLock pins round-3 P3: an
// erasure whose Profile does not resolve still serializes on a lock keyed by
// the requested ID before the store refuses it, rather than skipping the lock.
func TestOperatorDeleteOfAnUnknownProfileStillTakesTheLock(t *testing.T) {
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	openManagerAdminSession(t, st)
	lock, _ := handler.historyDeleteLocks.LoadOrStore(store.ProfileOwnerID("profile-missing"), &sync.Mutex{})
	lock.(*sync.Mutex).Lock()
	done := make(chan []graphError, 1)
	go func() {
		_, errs := post(t, handler, `{"query":"mutation D($profileID: String!){ operatorDeleteProfileData(profileID: $profileID){ profileID } }","variables":{"profileID":"profile-missing"}}`, authorizeManager)
		done <- errs
	}()
	select {
	case errs := <-done:
		lock.(*sync.Mutex).Unlock()
		t.Fatalf("operator delete of an unknown Profile ran without the lock: %#v", errs)
	case <-time.After(100 * time.Millisecond):
	}
	lock.(*sync.Mutex).Unlock()
	if errs := <-done; len(errs) == 0 || errs[0].Message != "profile not found" {
		t.Fatalf("operator delete errors = %#v, want profile not found", errs)
	}
}

// TestGuardedReportAnswersAGoneOwnerAsAMismatch pins round-2 P2: a guarded
// report whose Profile is deleted after its session resolved answers
// HISTORY_MISMATCH, as the token precheck would, never REPORT_REJECTED, so the
// client recovers the same way whichever side of the deletion it hit.
func TestGuardedReportAnswersAGoneOwnerAsAMismatch(t *testing.T) {
	t.Parallel()
	handler := newTestHandler(t)
	ctx := context.Background()
	token := offlineOwnerFor(t, handler, authorizeViewer).HistoryToken
	r := httptest.NewRequest(http.MethodPost, "/graphql", nil)
	authorizeViewer(r)
	scope, err := handler.auth.ScopeFromRequest(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	// The precheck passed for this owner; the Profile is then deleted before
	// the write reads it. Retiring another Profile and pointing the resolved
	// scope at it reproduces that window deterministically.
	if err := handler.store.DeleteProfile(ctx, "profile-managed"); err != nil {
		t.Fatal(err)
	}
	scope.ProfileID = "profile-managed"
	_, err = handler.reportPlayback(ctx, scope, request{Variables: map[string]any{
		"mediaID": "media-alpha", "positionSeconds": float64(30),
		"eventID": "event-gone", "expectedHistoryToken": token, "eventTimeMS": float64(1000),
	}})
	var reasoned reasonedClientError
	if !errors.As(err, &reasoned) || reasoned.reason != ErrorReasonHistoryMismatch {
		t.Fatalf("report after Profile deletion = %#v, want HISTORY_MISMATCH", err)
	}
}
