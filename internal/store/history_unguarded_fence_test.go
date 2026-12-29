package store

import (
	"context"
	"testing"
	"time"
)

// unguardedReportAt sends a playback report with a client event time and no
// history token, as a client older than the guarded protocol does.
func unguardedReportAt(t *testing.T, st *Store, at time.Time, position int) {
	t.Helper()
	if err := st.UpsertPlaybackProgress(context.Background(), PlaybackProgress{
		ProfileID: "profile-default", MediaID: "media-alpha", DeviceID: "device-phone",
		PositionSeconds: position, DurationSeconds: 3600, EventTimeMS: at.UnixMilli(),
	}, false, ResumePolicy{Class: MediaClassVideo}); err != nil {
		t.Fatalf("unguarded report: %v", err)
	}
}

func offlineLedgerRows(t *testing.T, st *Store) int {
	t.Helper()
	var n int
	if err := st.eventsW.QueryRow(`SELECT COUNT(*) FROM offline_engagement_event`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A phone plays the Media offline, the Media is purged and the same bytes are
// imported again, then the phone replays the play. The replay carries no
// token, so the purge fence must refuse it by its played-at time (CORE-3838).
func TestOfflineReplayPlayedBeforeAPurgeIsIgnored(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	base := time.Now().UTC()
	st.now = func() time.Time { return base }
	purgeAndReimportAlpha(t, st)
	st.now = func() time.Time { return base.Add(time.Hour) }

	held := offlineEvent("profile-default", "ev-held", 400, true, base.Add(-time.Hour))
	for range 2 {
		outcome, err := st.ApplyOfflineEngagementEvent(ctx, held)
		if err != nil || !outcome.Erased || outcome.Duplicate || outcome.BecameWatched {
			t.Fatalf("held replay = %+v, %v, want Erased", outcome, err)
		}
	}
	if _, ok := historyPosition(t, st, "profile-default"); ok {
		t.Fatal("a play from before the purge was recorded against the re-imported Media")
	}
	if got := offlineLedgerRows(t, st); got != 0 {
		t.Fatalf("offline ledger rows for the ignored play = %d, want 0", got)
	}

	// A play of the re-imported Media, made after the purge, is recorded.
	fresh := offlineEvent("profile-default", "ev-fresh", 250, false, base.Add(time.Minute))
	if outcome, err := st.ApplyOfflineEngagementEvent(ctx, fresh); err != nil || outcome.Erased {
		t.Fatalf("replay played after the purge = %+v, %v", outcome, err)
	}
	if pos, ok := historyPosition(t, st, "profile-default"); !ok || pos != 250 {
		t.Fatalf("position = %d, %v, want 250", pos, ok)
	}
}

// The Android offline queue replays through reportPlayback with the played-at
// time as the event time and no token. The store answers success, so the
// queue drains, and records nothing (CORE-3838).
func TestBackdatedUnguardedReportBeforeAPurgeIsIgnored(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	base := time.Now().UTC()
	st.now = func() time.Time { return base }
	purgeAndReimportAlpha(t, st)
	st.now = func() time.Time { return base.Add(time.Hour) }

	unguardedReportAt(t, st, base.Add(-time.Hour), 400)
	unguardedReportAt(t, st, base, 410) // the instant of the purge is fenced too
	if pos, ok := historyPosition(t, st, "profile-default"); ok {
		t.Fatalf("a report from before the purge was recorded at %d", pos)
	}
	var events int
	if err := st.eventsW.QueryRow(`SELECT COUNT(*) FROM engagement_event WHERE media_id = 'media-alpha'`).Scan(&events); err != nil {
		t.Fatal(err)
	}
	if events != 0 {
		t.Fatalf("engagement events for the ignored reports = %d, want 0", events)
	}

	unguardedReportAt(t, st, base.Add(time.Minute), 250)
	if pos, ok := historyPosition(t, st, "profile-default"); !ok || pos != 250 {
		t.Fatalf("position after a report made after the purge = %d, %v, want 250", pos, ok)
	}
}

// Deleting a Profile's history erases the offline ledger rows too, so a held
// play resent afterwards is not a duplicate. Its played-at time is what keeps
// the deleted history from coming back (CORE-3838).
func TestUnguardedReplayFromBeforeAHistoryDeletionIsIgnored(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	base := time.Now().UTC()
	st.now = func() time.Time { return base }
	_, token := historyOwner(t, st, "profile-default")
	played := offlineEvent("profile-default", "ev-played", 400, false, base.Add(-time.Hour))
	if outcome, err := st.ApplyOfflineEngagementEvent(ctx, played); err != nil || outcome.Erased {
		t.Fatalf("play before the deletion = %+v, %v", outcome, err)
	}
	filter := LibraryFilter{Revealed: true, AllLibraries: true}
	if _, err := st.DeleteMyEngagementAudited(ctx, "profile-default", MyDataDeleteMedia, "media-alpha", filter,
		historyDeleteEntry("op-unguarded", MyDataDeleteMedia), &token); err != nil {
		t.Fatal(err)
	}
	st.now = func() time.Time { return base.Add(time.Hour) }

	if outcome, err := st.ApplyOfflineEngagementEvent(ctx, played); err != nil || !outcome.Erased {
		t.Fatalf("resent play = %+v, %v, want Erased", outcome, err)
	}
	unguardedReportAt(t, st, base.Add(-time.Minute), 410)
	if pos, ok := historyPosition(t, st, "profile-default"); ok {
		t.Fatalf("deleted history came back at %d", pos)
	}
	// Another owner deleted nothing, so the same old play is theirs to keep.
	other := offlineEvent("profile-managed", "ev-other", 300, false, base.Add(-time.Hour))
	if outcome, err := st.ApplyOfflineEngagementEvent(ctx, other); err != nil || outcome.Erased {
		t.Fatalf("another owner's old play = %+v, %v", outcome, err)
	}
	// A play made after the deletion is recorded.
	unguardedReportAt(t, st, base.Add(time.Minute), 250)
	if pos, ok := historyPosition(t, st, "profile-default"); !ok || pos != 250 {
		t.Fatalf("position after the deletion = %d, %v, want 250", pos, ok)
	}
}

// The purge of a sealed Encrypted Library cannot name its Media, so it fences
// every Media: an unguarded report from before it is ignored whatever Media
// it names (CORE-3838).
func TestSealedLibraryPurgeFencesUnguardedReportsForEveryMedia(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	base := time.Now().UTC()
	st.now = func() time.Time { return base }
	if err := st.refreshLiveHistoryTokens(ctx); err != nil {
		t.Fatal(err)
	}
	st.now = func() time.Time { return base.Add(time.Hour) }
	held := offlineEvent("profile-default", "ev-held", 400, false, base.Add(-time.Hour))
	if outcome, err := st.ApplyOfflineEngagementEvent(ctx, held); err != nil || !outcome.Erased {
		t.Fatalf("held replay = %+v, %v, want Erased", outcome, err)
	}
	unguardedReportAt(t, st, base.Add(time.Minute), 250)
	if pos, ok := historyPosition(t, st, "profile-default"); !ok || pos != 250 {
		t.Fatalf("position after the purge = %d, %v, want 250", pos, ok)
	}
}
