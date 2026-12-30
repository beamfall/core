package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// historyEventClock stamps the helpers' guarded reports with increasing
// event times, as an offline client does, so each later report wins.
var historyEventClock atomic.Int64

func nextHistoryEventTime() int64 {
	return 1_700_000_000_000 + historyEventClock.Add(1)
}

// historyReport sends one guarded report for profile-default's Media.
func historyReport(t *testing.T, st *Store, profile ProfileID, owner ProfileOwnerID, device DeviceID, eventID, token string, position int) error {
	t.Helper()
	return st.UpsertPlaybackProgress(context.Background(), PlaybackProgress{
		ProfileID:       profile,
		MediaID:         "media-alpha",
		PositionSeconds: position,
		DurationSeconds: 3600,
		DeviceID:        device,
		EventTimeMS:     nextHistoryEventTime(),
		History:         HistoryGuard{OwnerID: owner, EventID: eventID, ExpectedToken: token},
	}, false, ResumePolicy{Class: MediaClassVideo})
}

func historyOwner(t *testing.T, st *Store, profile ProfileID) (ProfileOwnerID, string) {
	t.Helper()
	p, err := st.Profile(context.Background(), profile)
	if err != nil {
		t.Fatal(err)
	}
	if p.OwnerID == "" {
		t.Fatalf("profile %s has no owner ID", profile)
	}
	token, err := st.OfflineOwner(context.Background(), profile, p.OwnerID)
	if err != nil {
		t.Fatal(err)
	}
	return p.OwnerID, token
}

func historyPosition(t *testing.T, st *Store, profile ProfileID) (int, bool) {
	t.Helper()
	progress, ok, err := st.PlaybackProgressFor(context.Background(), profile, "media-alpha")
	if err != nil {
		t.Fatal(err)
	}
	return progress.PositionSeconds, ok
}

func TestHistoryTokenBindsReportsAndLedgerIsPerOwnerAndDevice(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	owner, token := historyOwner(t, st, "profile-default")
	if again, err := st.OfflineOwner(ctx, "profile-default", owner); err != nil || again != token {
		t.Fatalf("second offlineOwner = %q, %v; want %q", again, err, token)
	}
	if _, err := st.OfflineOwner(ctx, "profile-default", "owner-someone-else"); !errors.Is(err, ErrHistoryOwnerGone) {
		t.Fatalf("offlineOwner with a foreign owner err = %v", err)
	}
	for _, bad := range []string{"", "ht-wrong", token + "x"} {
		if ok, err := st.HistoryTokenMatches(ctx, owner, bad); err != nil || ok {
			t.Fatalf("HistoryTokenMatches(%q) = %v, %v", bad, ok, err)
		}
		if err := historyReport(t, st, "profile-default", owner, "device-a", "event-1", bad, 300); !errors.Is(err, ErrHistoryMismatch) {
			t.Fatalf("report with token %q err = %v", bad, err)
		}
	}
	if _, ok := historyPosition(t, st, "profile-default"); ok {
		t.Fatal("a mismatched report wrote progress")
	}
	if err := historyReport(t, st, "profile-default", owner, "device-a", "event-1", token, 300); err != nil {
		t.Fatal(err)
	}
	if err := historyReport(t, st, "profile-default", owner, "device-a", "event-1", token, 900); !errors.Is(err, ErrHistoryEventDuplicate) {
		t.Fatalf("duplicate err = %v", err)
	}
	if pos, _ := historyPosition(t, st, "profile-default"); pos != 300 {
		t.Fatalf("position after duplicate = %d, want 300", pos)
	}
	// The ledger is keyed by owner and Device: the same eventID from another
	// Device is a new event.
	if err := historyReport(t, st, "profile-default", owner, "device-b", "event-1", token, 600); err != nil {
		t.Fatalf("same eventID from another Device: %v", err)
	}
	if pos, _ := historyPosition(t, st, "profile-default"); pos != 600 {
		t.Fatalf("position after second Device = %d, want 600", pos)
	}
	// And by owner: another Profile's owner may use the same eventID.
	other, err := st.CreateProfile(ctx, "Other", ProfileAdult, LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	otherOwner, otherToken := historyOwner(t, st, other.ID)
	if otherOwner == owner || otherToken == token {
		t.Fatalf("owners share identity: %q/%q", otherOwner, otherToken)
	}
	if err := historyReport(t, st, other.ID, otherOwner, "device-a", "event-1", otherToken, 120); err != nil {
		t.Fatalf("same eventID for another owner: %v", err)
	}
	// One owner's token never authorizes another owner's history.
	if err := historyReport(t, st, other.ID, otherOwner, "device-a", "event-2", token, 120); !errors.Is(err, ErrHistoryMismatch) {
		t.Fatalf("cross-owner token err = %v", err)
	}
	if err := historyReport(t, st, "profile-default", owner, "device-a", "bad id", token, 120); err == nil {
		t.Fatal("an eventID with a space was accepted")
	}
}

func historyDeleteEntry(op string, scope MyDataDeleteScope) ActivityEntry {
	return ActivityEntry{
		OperationID: op,
		OccurredAt:  time.Unix(200, 0).UTC(),
		Action:      ActivityMyDataDelete,
		ProfileID:   "profile-default",
		TargetType:  string(scope),
	}
}

func historyCurrent(t *testing.T, st *Store, owner ProfileOwnerID) string {
	t.Helper()
	token, err := st.HistoryToken(context.Background(), owner)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func TestHistoryTokenEveryDeletionReplacesItOnce(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	filter := LibraryFilter{Revealed: true, AllLibraries: true}
	owner, t0 := historyOwner(t, st, "profile-default")
	if err := historyReport(t, st, "profile-default", owner, "device-a", "event-1", t0, 300); err != nil {
		t.Fatal(err)
	}

	// Media scope: one events transaction replaces the token.
	stale := "ht-stale"
	if _, err := st.DeleteMyEngagementAudited(ctx, "profile-default", MyDataDeleteMedia, "media-alpha", filter, historyDeleteEntry("op-media-stale", MyDataDeleteMedia), &stale); !errors.Is(err, ErrHistoryMismatch) {
		t.Fatalf("stale media delete err = %v", err)
	}
	if _, ok := historyPosition(t, st, "profile-default"); !ok {
		t.Fatal("a stale media delete removed history")
	}
	t1, err := st.DeleteMyEngagementAudited(ctx, "profile-default", MyDataDeleteMedia, "media-alpha", filter, historyDeleteEntry("op-media", MyDataDeleteMedia), &t0)
	if err != nil {
		t.Fatal(err)
	}
	if t1 == "" || t1 == t0 || historyCurrent(t, st, owner) != t1 {
		t.Fatalf("media delete token = %q (old %q)", t1, t0)
	}
	if _, ok := historyPosition(t, st, "profile-default"); ok {
		t.Fatal("media delete kept history")
	}
	// A report recorded before the deletion and sent after it is dropped.
	if err := historyReport(t, st, "profile-default", owner, "device-a", "event-2", t0, 500); !errors.Is(err, ErrHistoryMismatch) {
		t.Fatalf("pre-deletion report err = %v", err)
	}

	// All scope: a stale token is refused before any intent is written.
	if err := st.SetMediaFavorite(ctx, "profile-default", "media-alpha", true, filter); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DeleteMyEngagementAudited(ctx, "profile-default", MyDataDeleteAll, "", filter, historyDeleteEntry("op-all-stale", MyDataDeleteAll), &t0); !errors.Is(err, ErrHistoryMismatch) {
		t.Fatalf("stale full delete err = %v", err)
	}
	var pending int
	if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM server_config WHERE key = ?`, profileDeleteIntentKey("profile-default")).Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("stale full delete left %d intents, err=%v", pending, err)
	}
	if fav, err := st.MediaFavorited(ctx, "profile-default", "media-alpha"); err != nil || !fav {
		t.Fatalf("stale full delete removed a favorite: %v, %v", fav, err)
	}
	t2, err := st.DeleteMyEngagementAudited(ctx, "profile-default", MyDataDeleteAll, "", filter, historyDeleteEntry("op-all", MyDataDeleteAll), &t1)
	if err != nil {
		t.Fatal(err)
	}
	if t2 == "" || t2 == t1 || historyCurrent(t, st, owner) != t2 {
		t.Fatalf("full delete token = %q (old %q)", t2, t1)
	}

	// The operator and guardian path replaces it too, with no token named.
	if err := st.DeleteProfileFootprintAudited(ctx, "profile-default", historyDeleteEntry("op-operator", MyDataDeleteAll)); err != nil {
		t.Fatal(err)
	}
	if t3 := historyCurrent(t, st, owner); t3 == "" || t3 == t2 {
		t.Fatalf("operator delete token = %q (old %q)", t3, t2)
	}
	// Report and deletion in the other order: the new token works.
	if err := historyReport(t, st, "profile-default", owner, "device-a", "event-3", historyCurrent(t, st, owner), 700); err != nil {
		t.Fatalf("report after deletions: %v", err)
	}
}

// strandAfterEventsStep strands full deletion op-resume after its events
// transaction committed (phase rewound as if the crash came before the phase
// write) and writes a report at 400 under the new token, which it returns.
func strandAfterEventsStep(t *testing.T, st *Store, owner ProfileOwnerID, t0 string) string {
	t.Helper()
	ctx := context.Background()
	filter := LibraryFilter{Revealed: true, AllLibraries: true}
	if _, err := st.catalogW.ExecContext(ctx, `
		CREATE TEMP TRIGGER fail_history_catalog_delete
		BEFORE DELETE ON saved_filter
		BEGIN
		  SELECT RAISE(ABORT, 'injected catalog delete failure');
		END`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateSavedFilter(ctx, SavedFilter{
		ProfileID: "profile-default", LibraryID: "library-local", Name: "Delete me", FilterJSON: `{}`,
	}, time.Unix(100, 0).UTC()); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DeleteMyEngagementAudited(ctx, "profile-default", MyDataDeleteAll, "", filter, historyDeleteEntry("op-resume", MyDataDeleteAll), &t0); err == nil {
		t.Fatal("injected catalog failure did not fail the delete")
	}
	t1 := historyCurrent(t, st, owner)
	if t1 == "" || t1 == t0 {
		t.Fatalf("events step token = %q (old %q)", t1, t0)
	}
	if err := historyReport(t, st, "profile-default", owner, "device-a", "event-after", t1, 400); err != nil {
		t.Fatal(err)
	}
	// Rewind the saved phase as if the crash came before the phase write.
	if _, err := st.catalogW.ExecContext(ctx, `UPDATE server_config SET value = replace(value, '"phase":"events-deleted"', '"phase":"audit-durable"') WHERE key = ?`, profileDeleteIntentKey("profile-default")); err != nil {
		t.Fatal(err)
	}
	if _, err := st.catalogW.ExecContext(ctx, `DROP TRIGGER fail_history_catalog_delete`); err != nil {
		t.Fatal(err)
	}
	return t1
}

// A deletion resumed after its events transaction committed must not replace
// the token again or remove a report made under the new token: its ID is
// recorded as erased in that transaction.
func TestHistoryTokenResumedDeletionSkipsErasedEventsStep(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	filter := LibraryFilter{Revealed: true, AllLibraries: true}
	owner, t0 := historyOwner(t, st, "profile-default")
	t1 := strandAfterEventsStep(t, st, owner, t0)
	if _, err := st.DeleteMyEngagementAudited(ctx, "profile-default", MyDataDeleteAll, "", filter, historyDeleteEntry("op-resume", MyDataDeleteAll), nil); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if got := historyCurrent(t, st, owner); got != t1 {
		t.Fatalf("resume replaced the token again: %q, want %q", got, t1)
	}
	if pos, ok := historyPosition(t, st, "profile-default"); !ok || pos != 400 {
		t.Fatalf("resume removed the new report: %d, %v", pos, ok)
	}
	if filters, err := st.SavedFilters(ctx, "profile-default", "library-local"); err != nil || len(filters) != 0 {
		t.Fatalf("resume left the catalog step undone: %d, %v", len(filters), err)
	}
}

func TestHistoryTokenProfileDeletionTombstones(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	p, err := st.CreateProfile(ctx, "Gone", ProfileAdult, LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	owner, token := historyOwner(t, st, p.ID)
	if err := historyReport(t, st, p.ID, owner, "device-a", "event-1", token, 300); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteProfile(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if got := historyCurrent(t, st, owner); got != "" {
		t.Fatalf("token after Profile deletion = %q", got)
	}
	if ok, err := st.HistoryTokenMatches(ctx, owner, token); err != nil || ok {
		t.Fatalf("tombstoned token matched: %v, %v", ok, err)
	}
	if _, err := st.OfflineOwner(ctx, p.ID, owner); !errors.Is(err, ErrHistoryOwnerGone) {
		t.Fatalf("offlineOwner after deletion err = %v", err)
	}
	var ledger int
	if err := st.eventsW.QueryRowContext(ctx, `SELECT COUNT(*) FROM history_event_ledger WHERE owner_id = ?`, string(owner)).Scan(&ledger); err != nil || ledger != 0 {
		t.Fatalf("ledger rows after deletion = %d, err=%v", ledger, err)
	}
}

// keyedProgress inserts a report under playbackID, received at arrived and
// observed at observed, with playedMS of real play so far.
func keyedProgress(t *testing.T, st *Store, arrived, observed time.Time, position int, played time.Duration, watched bool) {
	t.Helper()
	eventTime := timeToMillis(observed)
	playedMS := played.Milliseconds()
	paused := false
	payload, err := json.Marshal(playbackProjectionEvent{
		Operation: playbackProjectionOperationProgress, ProfileID: "profile-default", MediaID: "media-alpha",
		PositionSeconds: position, DurationSeconds: 3600, Watched: watched, UpdatedAtMS: timeToMillis(arrived),
		EventTimeMS: &eventTime, PlaybackID: "playback-late", Paused: &paused, PlayedMS: &playedMS,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.eventsW.Exec(`
		INSERT INTO engagement_event(id, profile_id, media_id, kind, payload, occurred_at_ms, created_at_ms)
		VALUES (?, 'profile-default', 'media-alpha', ?, ?, ?, ?)`,
		fmt.Sprintf("keyed-%d", arrived.UnixNano()), playbackProjectionEventKind, string(payload), timeToMillis(arrived), timeToMillis(arrived)); err != nil {
		t.Fatal(err)
	}
}

// An offline Device's last report for a play may arrive a day later; it
// counts toward the same play (CORE-3619, C6).
func TestHistoryLateKeyedReportJoinsItsPlay(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	played := time.Date(2026, 11, 10, 20, 0, 0, 0, time.UTC)
	for i := 0; i <= 20; i++ {
		at := played.Add(time.Duration(i) * time.Minute)
		keyedProgress(t, st, at, at, 2400+i*60, time.Duration(i)*time.Minute, false)
	}
	end := played.Add(21 * time.Minute)
	keyedProgress(t, st, end.Add(24*time.Hour), end, 3660, 21*time.Minute, true)
	plays, err := st.PlayHistory(context.Background(), LibraryFilter{AllLibraries: true}, PlayHistoryQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(plays) != 1 {
		t.Fatalf("plays = %d, want 1: %#v", len(plays), plays)
	}
	if !plays[0].StartedAt.Equal(played) || !plays[0].Finished {
		t.Fatalf("play = %#v, want one finished play starting when it was played", plays[0])
	}
}

// A stranded full deletion keeps its request's token in the intent. When the
// token has moved on before the resume, the resume abandons the intent rather
// than erase history written under the newer token (C7).
func TestHistoryTokenResumeEnforcesTheIntentsToken(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	filter := LibraryFilter{Revealed: true, AllLibraries: true}
	owner, t0 := historyOwner(t, st, "profile-default")
	if _, err := st.eventsW.ExecContext(ctx, `
		CREATE TEMP TRIGGER fail_history_events_step
		BEFORE INSERT ON history_deletion_erased WHEN NEW.operation_id = 'op-stale'
		BEGIN
		  SELECT RAISE(ABORT, 'injected events step failure');
		END`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DeleteMyEngagementAudited(ctx, "profile-default", MyDataDeleteAll, "", filter, historyDeleteEntry("op-stale", MyDataDeleteAll), &t0); err == nil {
		t.Fatal("injected events failure did not fail the delete")
	}
	if _, err := st.eventsW.ExecContext(ctx, `DROP TRIGGER fail_history_events_step`); err != nil {
		t.Fatal(err)
	}
	t1, err := st.DeleteMyEngagementAudited(ctx, "profile-default", MyDataDeleteMedia, "media-alpha", filter, historyDeleteEntry("op-media", MyDataDeleteMedia), &t0)
	if err != nil || t1 == "" || t1 == t0 {
		t.Fatalf("media delete token = %q, %v (old %q)", t1, err, t0)
	}
	if err := historyReport(t, st, "profile-default", owner, "device-a", "event-newer", t1, 400); err != nil {
		t.Fatal(err)
	}
	if err := st.resumeProfileFootprintDeletes(ctx); err != nil {
		t.Fatalf("boot resume: %v", err)
	}
	if pos, ok := historyPosition(t, st, "profile-default"); !ok || pos != 400 {
		t.Fatalf("resume erased history written under the newer token: %d, %v", pos, ok)
	}
	if got := historyCurrent(t, st, owner); got != t1 {
		t.Fatalf("token after the abandoned resume = %q, want %q", got, t1)
	}
	if _, err := st.profileDeleteStateLocked(ctx, profileDeleteIntentKey("profile-default")); err == nil {
		t.Fatal("the stale intent was not abandoned")
	}
}

// A fresh full deletion that finds another operation's stranded intent
// finishes that one first and then runs its own events step, so it never
// reports success while a report made after the older deletion survives.
func TestHistoryTokenFreshDeletionRunsAsItsOwnOperation(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	filter := LibraryFilter{Revealed: true, AllLibraries: true}
	owner, t0 := historyOwner(t, st, "profile-default")
	t1 := strandAfterEventsStep(t, st, owner, t0)
	t2, err := st.DeleteMyEngagementAudited(ctx, "profile-default", MyDataDeleteAll, "", filter, historyDeleteEntry("op-fresh", MyDataDeleteAll), &t1)
	if err != nil {
		t.Fatalf("fresh delete: %v", err)
	}
	if t2 == "" || t2 == t1 {
		t.Fatalf("fresh delete token = %q, want a new one (was %q)", t2, t1)
	}
	if _, ok := historyPosition(t, st, "profile-default"); ok {
		t.Fatal("fresh delete reported success but kept the newer report")
	}
	if _, err := st.profileDeleteStateLocked(ctx, profileDeleteIntentKey("profile-default")); err == nil {
		t.Fatal("an intent survived both deletions")
	}
}

// Concurrent one-Media deletions each answer the token their own events
// transaction generated, never another deletion's (C5).
func TestHistoryTokenMediaDeletionsAnswerTheirOwnToken(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	filter := LibraryFilter{Revealed: true, AllLibraries: true}
	historyOwner(t, st, "profile-default")
	const n = 16
	tokens := make([]string, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tokens[i], errs[i] = st.DeleteMyEngagementAudited(ctx, "profile-default", MyDataDeleteMedia, "media-alpha", filter,
				historyDeleteEntry(fmt.Sprintf("op-media-%d", i), MyDataDeleteMedia), nil)
		}()
	}
	wg.Wait()
	seen := map[string]bool{}
	for i := range n {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		if tokens[i] == "" || seen[tokens[i]] {
			t.Fatalf("deletion %d answered token %q, already answered by another deletion", i, tokens[i])
		}
		seen[tokens[i]] = true
	}
}

// strandBeforeEventsStep leaves full deletion op-a's intent, guarded by t0,
// as a crash before its events step would, over a report made under t0.
func strandBeforeEventsStep(t *testing.T, st *Store, owner ProfileOwnerID, t0 string) {
	t.Helper()
	if err := historyReport(t, st, "profile-default", owner, "device-a", "event-before", t0, 400); err != nil {
		t.Fatal(err)
	}
	if _, err := st.loadOrCreateProfileDeleteStateLocked(context.Background(), "profile-default", historyDeleteEntry("op-a", MyDataDeleteAll), &t0); err != nil {
		t.Fatal(err)
	}
}

// A guarded deletion with a stale token is refused before it resumes another
// operation's stranded intent: it erases nothing and leaves that intent for
// recovery.
func TestHistoryTokenStaleDeletionDoesNotResumeAStrandedOne(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	filter := LibraryFilter{Revealed: true, AllLibraries: true}
	owner, t0 := historyOwner(t, st, "profile-default")
	strandBeforeEventsStep(t, st, owner, t0)
	stale := "ht-stale"
	if _, err := st.DeleteMyEngagementAudited(ctx, "profile-default", MyDataDeleteAll, "", filter, historyDeleteEntry("op-b", MyDataDeleteAll), &stale); !errors.Is(err, ErrHistoryMismatch) {
		t.Fatalf("stale delete = %v, want ErrHistoryMismatch", err)
	}
	if _, ok := historyPosition(t, st, "profile-default"); !ok {
		t.Fatal("a refused deletion erased history by resuming the stranded one")
	}
	if _, err := st.profileDeleteStateLocked(ctx, profileDeleteIntentKey("profile-default")); err != nil {
		t.Fatalf("stranded intent was consumed: %v", err)
	}
}

// The pre-PIN check finishes a stranded deletion before it compares, so a
// token that deletion replaces is answered as a mismatch there (no PIN is
// verified or recorded after it).
func TestHistoryTokenPrecheckFinishesAStrandedDeletionFirst(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	owner, t0 := historyOwner(t, st, "profile-default")
	strandBeforeEventsStep(t, st, owner, t0)
	ok, err := st.HistoryTokenMatchesAfterStrandedDelete(ctx, "profile-default", t0)
	if err != nil || ok {
		t.Fatalf("precheck = %v, %v; want a mismatch after the stranded deletion", ok, err)
	}
	if _, ok := historyPosition(t, st, "profile-default"); ok {
		t.Fatal("the stranded deletion did not run")
	}
	if _, err := st.profileDeleteStateLocked(ctx, profileDeleteIntentKey("profile-default")); err == nil {
		t.Fatal("the stranded intent survived the precheck")
	}
}
