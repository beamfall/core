package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// purgeAndReimportAlpha trashes and purges media-alpha, then imports a Media
// with the same ID again, as a rescan of the same bytes does.
func purgeAndReimportAlpha(t *testing.T, st *Store) {
	t.Helper()
	ctx := context.Background()
	revealed := LibraryFilter{AllowedIDs: []LibraryID{"library-local", "library-archive"}, Revealed: true}
	if err := st.TrashMedia(ctx, "media-alpha", revealed); err != nil {
		t.Fatal(err)
	}
	if n, err := st.PurgeTrashedBefore(ctx, time.Now().UTC().Add(time.Hour)); err != nil || n == 0 {
		t.Fatalf("purge = %d, %v", n, err)
	}
	if _, err := st.catalogW.ExecContext(ctx,
		`INSERT INTO media(id, library_id, title, duration_seconds, container, codec) VALUES ('media-alpha', 'library-local', 'Alpha again', 3600, 'mkv', 'h264')`); err != nil {
		t.Fatal(err)
	}
}

func fenceRows(t *testing.T, st *Store) int {
	t.Helper()
	var n int
	if err := st.eventsW.QueryRow(`SELECT COUNT(*) FROM history_deletion_erased WHERE operation_id >= 'media-purge:' AND operation_id < 'media-purge;'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A report observed before a purge names the token the purge left in place.
// After the same bytes are imported again it must not be recorded against the
// new Media (CORE-3628 path 1).
func TestPurgeFenceRefusesAReportObservedBeforeThePurge(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	owner, before := historyOwner(t, st, "profile-default")
	if err := historyReport(t, st, "profile-default", owner, "device-phone", "ev-online", before, 100); err != nil {
		t.Fatal(err)
	}

	purgeAndReimportAlpha(t, st)
	if _, ok := historyPosition(t, st, "profile-default"); ok {
		t.Fatal("purge left playback progress behind")
	}

	// The phone held this one while offline; it arrives after the re-import.
	err := historyReport(t, st, "profile-default", owner, "device-phone", "ev-held", before, 900)
	if !errors.Is(err, ErrHistoryMismatch) {
		t.Fatalf("held report = %v, want ErrHistoryMismatch", err)
	}
	if pos, ok := historyPosition(t, st, "profile-default"); ok {
		t.Fatalf("held report was recorded against the re-imported Media at %d", pos)
	}
	// A retry of the same report, and one from another Device, stay refused:
	// the refusal replaced the token they name.
	for _, device := range []DeviceID{"device-phone", "device-tablet"} {
		if err := historyReport(t, st, "profile-default", owner, device, "ev-held", before, 900); !errors.Is(err, ErrHistoryMismatch) {
			t.Fatalf("retry from %s = %v, want ErrHistoryMismatch", device, err)
		}
	}

	// The refusal moved the owner past the fence, so a report recorded under
	// the new token is admitted and the fence does not refuse twice.
	after := historyCurrent(t, st, owner)
	if after == "" || after == before {
		t.Fatalf("token after the fenced refusal = %q, want a replacement for %q", after, before)
	}
	if err := historyReport(t, st, "profile-default", owner, "device-phone", "ev-new", after, 300); err != nil {
		t.Fatalf("report under the replacement token: %v", err)
	}
	if pos, ok := historyPosition(t, st, "profile-default"); !ok || pos != 300 {
		t.Fatalf("position = %d, %v, want 300", pos, ok)
	}
	if again := historyCurrent(t, st, owner); again != after {
		t.Fatal("an admitted report replaced the token")
	}
}

func guardedReportFor(st *Store, media MediaID, owner ProfileOwnerID, eventID, token string) error {
	return st.UpsertPlaybackProgress(context.Background(), PlaybackProgress{
		ProfileID:       "profile-default",
		MediaID:         media,
		PositionSeconds: 60,
		DurationSeconds: 3600,
		DeviceID:        "device-phone",
		EventTimeMS:     nextHistoryEventTime(),
		History:         HistoryGuard{OwnerID: owner, EventID: eventID, ExpectedToken: token},
	}, false, ResumePolicy{Class: MediaClassVideo})
}

// The fence is per Media: a purge costs no other Media's held reports, and it
// never refuses a report that is observed as it arrives.
func TestPurgeFenceLeavesOtherMediaAndUnguardedReportsAlone(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	owner, token := historyOwner(t, st, "profile-default")
	purgeAndReimportAlpha(t, st)

	if err := guardedReportFor(st, "media-archive", owner, "ev-other", token); err != nil {
		t.Fatalf("held report for a Media that was not purged: %v", err)
	}
	if historyCurrent(t, st, owner) != token {
		t.Fatal("a report for another Media replaced the token")
	}
	if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{
		ProfileID: "profile-default", MediaID: "media-alpha", PositionSeconds: 42, DurationSeconds: 3600,
	}, false, ResumePolicy{Class: MediaClassVideo}); err != nil {
		t.Fatalf("unguarded report for the re-imported Media: %v", err)
	}
	if pos, ok := historyPosition(t, st, "profile-default"); !ok || pos != 42 {
		t.Fatalf("position = %d, %v, want 42", pos, ok)
	}
}

// An owner whose first token is issued after the purge recorded everything
// under it after the purge, so the fence does not refuse it.
func TestPurgeFenceAdmitsATokenIssuedAfterThePurge(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	// profile-default holds a token, so the purge has something to fence.
	historyOwner(t, st, "profile-default")
	purgeAndReimportAlpha(t, st)
	if fenceRows(t, st) == 0 {
		t.Fatal("purge recorded no fence")
	}
	now := time.Now().UTC().Add(time.Minute)
	st.now = func() time.Time { return now }
	p, err := st.CreateProfile(context.Background(), "Late", ProfileAdult, LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	token, err := st.OfflineOwner(context.Background(), p.ID, p.OwnerID)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertPlaybackProgress(context.Background(), PlaybackProgress{
		ProfileID: p.ID, MediaID: "media-alpha", PositionSeconds: 10, DurationSeconds: 3600, DeviceID: "device-late",
		EventTimeMS: nextHistoryEventTime(),
		History:     HistoryGuard{OwnerID: p.OwnerID, EventID: "ev-late", ExpectedToken: token},
	}, false, ResumePolicy{Class: MediaClassVideo}); err != nil {
		t.Fatalf("report under a token issued after the purge: %v", err)
	}
}

// A server clock that steps back before the purge must not let the token
// issued earlier sort after the fence, and the refusal's replacement token
// must still clear it.
func TestPurgeFenceHoldsWhenTheServerClockStepsBack(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	base := time.Now().UTC()
	st.now = func() time.Time { return base }
	owner, before := historyOwner(t, st, "profile-default")

	st.now = func() time.Time { return base.Add(-24 * time.Hour) }
	purgeAndReimportAlpha(t, st)

	if err := historyReport(t, st, "profile-default", owner, "device-phone", "ev-held", before, 900); !errors.Is(err, ErrHistoryMismatch) {
		t.Fatalf("held report after a clock step back = %v, want ErrHistoryMismatch", err)
	}
	after := historyCurrent(t, st, owner)
	if after == before {
		t.Fatal("the fenced refusal kept the token")
	}
	if err := historyReport(t, st, "profile-default", owner, "device-phone", "ev-new", after, 300); err != nil {
		t.Fatalf("report under the replacement token while the clock is behind: %v", err)
	}
}

// Every token issued while the server clock is behind a purge fence is still
// stamped after it: a deletion's replacement token and a new owner's first
// token admit their first report for the purged Media instead of being
// refused and replaced (CORE-3628).
func TestHistoryTokensIssuedBehindAFenceClearIt(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	base := time.Now().UTC()
	st.now = func() time.Time { return base }
	owner, t0 := historyOwner(t, st, "profile-default")
	purgeAndReimportAlpha(t, st)
	st.now = func() time.Time { return base.Add(-24 * time.Hour) }

	filter := LibraryFilter{Revealed: true, AllLibraries: true}
	t1, err := st.DeleteMyEngagementAudited(ctx, "profile-default", MyDataDeleteMedia, "media-alpha", filter, historyDeleteEntry("op-behind", MyDataDeleteMedia), &t0)
	if err != nil {
		t.Fatal(err)
	}
	if err := historyReport(t, st, "profile-default", owner, "device-phone", "ev-after-delete", t1, 300); err != nil {
		t.Fatalf("report under the deletion's token: %v", err)
	}
	if historyCurrent(t, st, owner) != t1 {
		t.Fatal("the fence refused the deletion's token")
	}

	p, err := st.CreateProfile(ctx, "Late", ProfileAdult, LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	first, err := st.OfflineOwner(ctx, p.ID, p.OwnerID)
	if err != nil {
		t.Fatal(err)
	}
	if err := historyReport(t, st, p.ID, p.OwnerID, "device-late", "ev-first", first, 120); err != nil {
		t.Fatalf("report under a first token issued behind the fence: %v", err)
	}

	var below int
	if err := st.eventsW.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM history_token AS token, history_deletion_erased AS fence
		WHERE token.tombstoned = 0 AND fence.owner_id = ''
		  AND fence.operation_id >= ? AND fence.operation_id < ?
		  AND token.updated_at_ms <= fence.erased_at_ms`,
		mediaPurgeFencePrefix, mediaPurgeFenceEnd).Scan(&below); err != nil {
		t.Fatal(err)
	}
	if below != 0 {
		t.Fatalf("%d live tokens are stamped at or before a fence", below)
	}
}

// A fence outlives the tokens it refused, because unguarded reports are
// fenced by their event time: it is kept per Media for the replay window and
// then folded into the all-Media fence, so the table stays bounded and a
// report a folded fence ignored stays ignored (CORE-3838).
func TestPurgeFenceRowsAreBounded(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	base := time.Now().UTC()
	st.now = func() time.Time { return base }
	erased := func(media MediaID, at time.Time) bool {
		t.Helper()
		got, err := unguardedReportErasedTx(ctx, st.eventsW, "", media, at.UnixMilli())
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	// No owner holds a token yet; unguarded reports still need the fence.
	if err := st.fenceMediaPurge(ctx, []MediaID{"media-a", "media-b"}); err != nil {
		t.Fatal(err)
	}
	if err := st.fenceMediaPurge(ctx, []MediaID{"media-a"}); err != nil {
		t.Fatal(err)
	}
	if got := fenceRows(t, st); got != 2 {
		t.Fatalf("fence rows = %d, want 2 (one per Media, re-purge updates in place)", got)
	}
	historyOwner(t, st, "profile-default")
	// The live token is issued after those fences, so they refuse no guarded
	// report any more. Inside the replay window they are kept all the same.
	st.now = func() time.Time { return base.Add(unguardedReplayWindow - time.Hour) }
	if err := st.fenceMediaPurge(ctx, []MediaID{"media-c"}); err != nil {
		t.Fatal(err)
	}
	if got := fenceRows(t, st); got != 3 {
		t.Fatalf("fence rows inside the replay window = %d, want 3", got)
	}
	if !erased("media-a", base.Add(-time.Minute)) || erased("media-z", base.Add(-time.Minute)) {
		t.Fatal("inside the window the fence is per Media")
	}

	// Past the window the spent fences fold into the all-Media fence.
	// media-c is newer than the live token, so it still fences by Media.
	st.now = func() time.Time { return base.Add(unguardedReplayWindow + time.Hour) }
	if err := st.fenceMediaPurge(ctx, []MediaID{"media-d"}); err != nil {
		t.Fatal(err)
	}
	var folded int64
	if err := st.eventsW.QueryRow(`SELECT erased_at_ms FROM history_deletion_erased WHERE operation_id = ?`, mediaPurgeFenceAll).Scan(&folded); err != nil {
		t.Fatalf("all-Media fence: %v", err)
	}
	if got := fenceRows(t, st); got != 3 || folded < base.UnixMilli() {
		t.Fatalf("fence rows = %d, all-Media stamp = %d; want 3 rows (all, media-c, media-d) stamped at %d or later", got, folded, base.UnixMilli())
	}
	if !erased("media-a", base.Add(-time.Minute)) || !erased("media-z", base.Add(-time.Minute)) {
		t.Fatal("a folded fence admitted a report it ignored before")
	}
	if erased("media-a", base.Add(time.Hour)) {
		t.Fatal("the all-Media fence ignored a report made after the folded purges")
	}
}

// A backup holds the history token of its moment. A deletion made after the
// backup replaced that token; restoring the backup must not bring it back,
// or a report observed before the deletion would be admitted (CORE-3628
// path 2). Tombstones survive, and the restore drill still passes.
func TestRestoreIssuesFreshHistoryTokens(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dest := t.TempDir()
	st := seedBackupStore(t, dest)
	owner, backedUp := historyOwner(t, st, "profile-default")
	if err := historyReport(t, st, "profile-default", owner, "device-phone", "ev-1", backedUp, 100); err != nil {
		t.Fatal(err)
	}
	if err := st.tombstoneHistoryToken(ctx, "owner-deleted"); err != nil {
		t.Fatal(err)
	}
	result, err := st.backupPlaintextForTest(ctx, dest)
	if err != nil {
		t.Fatal(err)
	}

	restoreDir := t.TempDir()
	if _, err := RestoreBackupWithOptions(ctx, result.Manifest, restoreDir, RestoreOptions{ReplaceIdentity: true}); err != nil {
		t.Fatal(err)
	}
	restored, err := Open(ctx, restoreDir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restored.Close() })

	// The drill accepts the replaced tokens.
	if _, err := restored.VerifyRestoredAgainstBackup(ctx, result.Manifest); err != nil {
		t.Fatalf("drill on a restore with live tokens: %v", err)
	}
	fresh := historyCurrent(t, restored, owner)
	if fresh == "" || fresh == backedUp {
		t.Fatalf("restored token = %q, want a replacement for the backup's %q", fresh, backedUp)
	}
	if err := historyReport(t, restored, "profile-default", owner, "device-phone", "ev-held", backedUp, 900); !errors.Is(err, ErrHistoryMismatch) {
		t.Fatalf("report naming the backup's token = %v, want ErrHistoryMismatch", err)
	}
	if pos, ok := historyPosition(t, restored, "profile-default"); !ok || pos != 100 {
		t.Fatalf("restored position = %d, %v, want the backup's 100", pos, ok)
	}
	var tombstoned bool
	if err := restored.eventsW.QueryRow(`SELECT tombstoned FROM history_token WHERE owner_id = 'owner-deleted'`).Scan(&tombstoned); err != nil || !tombstoned {
		t.Fatalf("deleted owner after restore: tombstoned = %v, %v", tombstoned, err)
	}

	// It still notices a missing token row.
	if _, err := restored.eventsW.ExecContext(ctx, `DELETE FROM history_token WHERE owner_id = 'owner-deleted'`); err != nil {
		t.Fatal(err)
	}
	if _, err := restored.VerifyRestoredAgainstBackup(ctx, result.Manifest); err == nil || !strings.Contains(err.Error(), "table history_token") {
		t.Fatalf("drill on a restore that lost a history token row = %v, want a history_token mismatch", err)
	}
	if err := historyReport(t, restored, "profile-default", owner, "device-phone", "ev-new", fresh, 300); err != nil {
		t.Fatalf("report under the restored store's token: %v", err)
	}
}

// Two restores of one backup must not serve the same token either.
func TestRestoredHistoryTokensDifferPerRestore(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dest := t.TempDir()
	st := seedBackupStore(t, dest)
	owner, _ := historyOwner(t, st, "profile-default")
	result, err := st.backupPlaintextForTest(ctx, dest)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for range 2 {
		dir := t.TempDir()
		if err := RestoreBackup(ctx, result.Manifest, dir); err != nil {
			t.Fatal(err)
		}
		restored, err := Open(ctx, dir, Options{})
		if err != nil {
			t.Fatal(err)
		}
		seen[historyCurrent(t, restored, owner)] = true
		_ = restored.Close()
	}
	if len(seen) != 2 {
		t.Fatalf("distinct restored tokens = %d, want 2", len(seen))
	}
}
