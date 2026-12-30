package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func historySessionReport(t *testing.T, st *Store, owner ProfileOwnerID, device DeviceID, session SessionID, eventID, token string) error {
	t.Helper()
	return st.UpsertPlaybackProgress(context.Background(), PlaybackProgress{
		ProfileID:       "profile-default",
		MediaID:         "media-alpha",
		PositionSeconds: 120,
		DurationSeconds: 3600,
		DeviceID:        device,
		EventTimeMS:     nextHistoryEventTime(),
		History:         HistoryGuard{OwnerID: owner, EventID: eventID, ExpectedToken: token, SessionID: session},
	}, false, ResumePolicy{Class: MediaClassVideo})
}

func historyLedgerRows(t *testing.T, st *Store, owner ProfileOwnerID) int {
	t.Helper()
	var n int
	if err := st.eventsW.QueryRow(`SELECT COUNT(*) FROM history_event_ledger WHERE owner_id = ?`, string(owner)).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestHistoryLedgerKeysDeviceLessReportsBySession pins C6 for a Profile session
// with no Device: the ledger is keyed by the session, so two such sessions
// never share entries, and a report with neither key is refused.
func TestHistoryLedgerKeysDeviceLessReportsBySession(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	owner, token := historyOwner(t, st, "profile-default")
	if err := historySessionReport(t, st, owner, "", "session-a", "event-1", token); err != nil {
		t.Fatalf("first Device-less report: %v", err)
	}
	if err := historySessionReport(t, st, owner, "", "session-a", "event-1", token); !errors.Is(err, ErrHistoryEventDuplicate) {
		t.Fatalf("repeat on the same session err = %v, want duplicate", err)
	}
	if err := historySessionReport(t, st, owner, "", "session-b", "event-1", token); err != nil {
		t.Fatalf("same event ID on another session must apply: %v", err)
	}
	if err := historySessionReport(t, st, owner, "device-a", "session-a", "event-1", token); err != nil {
		t.Fatalf("same event ID from a Device must apply: %v", err)
	}
	if err := historySessionReport(t, st, owner, "", "", "event-2", token); !errors.Is(err, ErrHistoryLedgerUnkeyed) {
		t.Fatalf("report with no Device and no session err = %v", err)
	}
	if got := historyLedgerRows(t, st, owner); got != 3 {
		t.Fatalf("ledger rows = %d, want 3", got)
	}
}

// TestHistoryLedgerIsBoundedByCountAndAge pins the ledger bound: one owner
// and key keeps at most historyLedgerCap entries, and the owner's entries
// older than the retention, under any key, are dropped on the next guarded
// write.
func TestHistoryLedgerIsBoundedByCountAndAge(t *testing.T) {
	oldCap, oldRetention := historyLedgerCap, historyLedgerRetention
	historyLedgerCap, historyLedgerRetention = 3, 24*time.Hour
	t.Cleanup(func() { historyLedgerCap, historyLedgerRetention = oldCap, oldRetention })
	st := openSeeded(t)
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	st.now = func() time.Time { return now }
	owner, token := historyOwner(t, st, "profile-default")
	for _, id := range []string{"e1", "e2", "e3", "e4", "e5"} {
		now = now.Add(time.Minute)
		if err := historySessionReport(t, st, owner, "device-a", "", id, token); err != nil {
			t.Fatalf("report %s: %v", id, err)
		}
	}
	if got := historyLedgerRows(t, st, owner); got != 3 {
		t.Fatalf("ledger rows after five reports = %d, want cap 3", got)
	}
	if err := historySessionReport(t, st, owner, "device-a", "", "e5", token); !errors.Is(err, ErrHistoryEventDuplicate) {
		t.Fatalf("newest event replay err = %v, want duplicate", err)
	}
	if err := historySessionReport(t, st, owner, "device-b", "", "other", token); err != nil {
		t.Fatal(err)
	}
	now = now.Add(25 * time.Hour)
	if err := historySessionReport(t, st, owner, "device-a", "", "e6", token); err != nil {
		t.Fatal(err)
	}
	if got := historyLedgerRows(t, st, owner); got != 1 {
		t.Fatalf("ledger rows after the retention passed = %d, want only e6 (age prune covers every key)", got)
	}
}

// TestHistoryUnguardedReportCannotBypassATombstone pins C5 for every write
// path: once the owner's token is tombstoned (Profile deletion's first step),
// a legacy report with no event ID writes nothing, and a guarded report must
// name the Profile's own owner.
func TestHistoryUnguardedReportCannotBypassATombstone(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	owner, token := historyOwner(t, st, "profile-default")
	if err := historySessionReport(t, st, "owner-someone-else", "device-a", "", "event-1", token); !errors.Is(err, ErrHistoryMismatch) {
		t.Fatalf("guard naming a foreign owner err = %v, want mismatch", err)
	}
	if err := historySessionReport(t, st, "", "device-a", "", "", ""); err != nil {
		t.Fatalf("legacy report before the tombstone: %v", err)
	}
	if err := st.tombstoneHistoryToken(ctx, owner); err != nil {
		t.Fatal(err)
	}
	if err := historySessionReport(t, st, "", "device-a", "", "", ""); !errors.Is(err, ErrHistoryOwnerGone) {
		t.Fatalf("legacy report after the tombstone err = %v, want owner gone", err)
	}
	if err := historySessionReport(t, st, owner, "device-a", "", "event-2", token); !errors.Is(err, ErrHistoryMismatch) {
		t.Fatalf("guarded report after the tombstone err = %v, want mismatch", err)
	}
}

// TestHistoryLegacyReportAfterProfileDeletionCompletes pins C5 once the
// catalog row is gone: the owner lookup finds a retired Profile ID, and a
// legacy report is refused instead of recreating the deleted history.
func TestHistoryLegacyReportAfterProfileDeletionCompletes(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	p, err := st.CreateProfile(ctx, "Gone", ProfileAdult, LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteProfile(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if err := historyReport(t, st, p.ID, "", "device-a", "", "", 300); !errors.Is(err, ErrHistoryOwnerGone) {
		t.Fatalf("legacy report after Profile deletion err = %v, want owner gone", err)
	}
	if _, ok := historyPosition(t, st, p.ID); ok {
		t.Fatal("a legacy report recreated a deleted Profile's history")
	}
}

// TestHistoryImportedPlaysRefuseATombstonedOwner pins C5 on the import path:
// an imported play for an owner whose token is tombstoned writes nothing.
func TestHistoryImportedPlaysRefuseATombstonedOwner(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	owner, _ := historyOwner(t, st, "profile-default")
	if err := st.tombstoneHistoryToken(ctx, owner); err != nil {
		t.Fatal(err)
	}
	err := st.ApplyImportedPlays(ctx, "profile-default", "media-alpha", 3, time.Now(), EngagementProvenance{})
	if !errors.Is(err, ErrHistoryOwnerGone) {
		t.Fatalf("imported play for a tombstoned owner err = %v, want owner gone", err)
	}
	if _, ok := historyPosition(t, st, "profile-default"); ok {
		t.Fatal("an imported play wrote history for a tombstoned owner")
	}
}

// TestHistoryLedgerAnswersTheOldestEntryAsADuplicateAtTheCap pins the order:
// a retry of the oldest entry a full ledger still holds is a duplicate, not
// evicted by the prune and then applied again.
func TestHistoryLedgerAnswersTheOldestEntryAsADuplicateAtTheCap(t *testing.T) {
	oldCap := historyLedgerCap
	historyLedgerCap = 3
	t.Cleanup(func() { historyLedgerCap = oldCap })
	st := openSeeded(t)
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	st.now = func() time.Time { return now }
	owner, token := historyOwner(t, st, "profile-default")
	for _, id := range []string{"e1", "e2", "e3"} {
		now = now.Add(time.Minute)
		if err := historySessionReport(t, st, owner, "device-a", "", id, token); err != nil {
			t.Fatalf("report %s: %v", id, err)
		}
	}
	now = now.Add(time.Minute)
	if err := historySessionReport(t, st, owner, "device-a", "", "e1", token); !errors.Is(err, ErrHistoryEventDuplicate) {
		t.Fatalf("oldest held event replay err = %v, want duplicate", err)
	}
	if got := historyLedgerRows(t, st, owner); got != 3 {
		t.Fatalf("ledger rows = %d, want cap 3", got)
	}
}

// TestHistoryGuardedReportIsOrderedByEventTime pins the replay rule past the
// ledger horizon: a guarded report must carry eventTimeMS, and a replay whose
// event time is older than the stored position's never regresses it.
func TestHistoryGuardedReportIsOrderedByEventTime(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	owner, token := historyOwner(t, st, "profile-default")
	report := func(eventID string, eventTime int64, position int) error {
		return st.UpsertPlaybackProgress(context.Background(), PlaybackProgress{
			ProfileID: "profile-default", MediaID: "media-alpha", PositionSeconds: position,
			DurationSeconds: 3600, DeviceID: "device-a", EventTimeMS: eventTime,
			History: HistoryGuard{OwnerID: owner, EventID: eventID, ExpectedToken: token},
		}, false, ResumePolicy{Class: MediaClassVideo})
	}
	var validation ValidationError
	if err := report("untimed", 0, 900); !errors.As(err, &validation) {
		t.Fatalf("untimed guarded report err = %v, want a validation error", err)
	}
	if err := report("newer", 2_000_000, 1200); err != nil {
		t.Fatal(err)
	}
	if err := report("pruned-replay", 1_000_000, 300); err != nil {
		t.Fatal(err)
	}
	if position, _ := historyPosition(t, st, "profile-default"); position != 1200 {
		t.Fatalf("position after an older replay = %d, want 1200", position)
	}
}
