package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// historyReport sends one guarded report for profile-default's Media.
func historyReport(t *testing.T, st *Store, profile ProfileID, owner ProfileOwnerID, device DeviceID, eventID, token string, position int) error {
	t.Helper()
	return st.UpsertPlaybackProgress(context.Background(), PlaybackProgress{
		ProfileID:       profile,
		MediaID:         "media-alpha",
		PositionSeconds: position,
		DurationSeconds: 3600,
		DeviceID:        device,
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
