package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func enrollIssueDevice(t *testing.T, st *Store, deviceID DeviceID, sessionID SessionID, profileID ProfileID) {
	t.Helper()
	if err := st.EnrollDevice(context.Background(),
		Device{ID: deviceID, Name: "Phone", Role: DeviceRoleViewer, SecretHash: HashDeviceSecret("device-secret")},
		Session{ID: sessionID, DeviceID: deviceID, ProfileID: profileID, ExpiresAt: time.Now().Add(time.Hour)},
	); err != nil {
		t.Fatalf("EnrollDevice: %v", err)
	}
}

func issueReq(deviceID DeviceID, newID, replaces SessionID, enter ProfileID, pin string) IssueDeviceSessionRequest {
	return IssueDeviceSessionRequest{
		DeviceID:       deviceID,
		DeviceSecret:   "device-secret",
		NewID:          newID,
		AttemptAt:      time.Now().UTC(),
		ExpiresAt:      time.Now().Add(30 * 24 * time.Hour),
		Replaces:       replaces,
		EnterProfileID: enter,
		EnterPIN:       pin,
	}
}

func TestIssueDeviceSessionRecoveryKeepsProfileAndFixesSession(t *testing.T) {
	ctx := context.Background()
	st := openSeeded(t)
	enrollIssueDevice(t, st, "device-phone", "session-phone", "profile-default")
	if err := st.UpsertDevicePushToken(ctx, DevicePushToken{DeviceID: "device-phone", ProfileID: "profile-default", Platform: "apns", Token: "tok-phone"}); err != nil {
		t.Fatal(err)
	}
	pinKey := ProfileEntryAttemptKey("profile-default", "device-phone")
	now := time.Now().UTC()
	for range ProfileEntryBackoff.FreeAttempts + 1 {
		if err := st.RecordAuthAttempt(ctx, AuthAttempt{OccurredAt: now, Action: ProfileEntryAttemptAction, Key: pinKey}); err != nil {
			t.Fatal(err)
		}
	}

	got, err := st.IssueDeviceSession(ctx, issueReq("device-phone", "session-fixed", "", "", ""))
	if err != nil {
		t.Fatalf("IssueDeviceSession: %v", err)
	}
	profile, err := st.Profile(ctx, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	if got.Session.ID != "session-fixed" || got.Session.ProfileID != "profile-default" || !got.Session.ProfileFixed {
		t.Fatalf("issued session = %+v", got.Session)
	}
	if got.OwnerID == "" || got.OwnerID != profile.OwnerID {
		t.Fatalf("owner ID = %q, profile owner = %q", got.OwnerID, profile.OwnerID)
	}
	if len(got.Replaced) != 1 || got.Replaced[0] != "session-phone" {
		t.Fatalf("replaced = %v", got.Replaced)
	}
	if _, err := st.Session(ctx, "session-phone"); err == nil {
		t.Fatal("replaced session survived the issue")
	}
	stored, err := st.Session(ctx, "session-fixed")
	if err != nil || !stored.ProfileFixed || stored.Revealed || !stored.AdminUntil.IsZero() || stored.Kind != SessionKindEnrolled {
		t.Fatalf("stored session = %+v, %v", stored, err)
	}
	// Device-keyed state survives: the device row and its secret, its push
	// token and its PIN throttle history are untouched.
	tokens, err := st.DevicePushTokensForProfile(ctx, "profile-default")
	if err != nil || len(tokens) != 1 || tokens[0].DeviceID != "device-phone" {
		t.Fatalf("push tokens after issue = %+v, %v", tokens, err)
	}
	if until, err := st.AuthBackoffUntil(ctx, ProfileEntryAttemptAction, pinKey, now, ProfileEntryBackoff); err != nil || !now.Before(until) {
		t.Fatalf("PIN throttle after issue = %v, %v; want still throttled", until, err)
	}
	if _, err := st.VerifyDeviceSecret(ctx, "device-phone", "device-secret"); err != nil {
		t.Fatalf("device secret no longer verifies: %v", err)
	}
	if n := deviceSessionCount(t, st, "device-phone"); n != 1 {
		t.Fatalf("device session rows = %d, want 1", n)
	}
	if _, err := st.Session(ctx, "session-manager"); err != nil {
		t.Fatalf("issue deleted another device's session: %v", err)
	}
}

func TestFixedSessionCannotBeMoved(t *testing.T) {
	ctx := context.Background()
	st := openSeeded(t)
	enrollIssueDevice(t, st, "device-phone", "session-phone", "profile-default")
	other, err := st.CreateProfile(ctx, "Other", ProfileAdult, LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.IssueDeviceSession(ctx, issueReq("device-phone", "session-fixed", "", "", "")); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSessionProfile(ctx, "session-fixed", other.ID); !errors.Is(err, ErrSessionProfileFixed) {
		t.Fatalf("SetSessionProfile on fixed session = %v, want ErrSessionProfileFixed", err)
	}
	if err := st.SetSessionProfileWithEntryPIN(ctx, "session-fixed", other.ID, ""); !errors.Is(err, ErrSessionProfileFixed) {
		t.Fatalf("SetSessionProfileWithEntryPIN on fixed session = %v, want ErrSessionProfileFixed", err)
	}
	if _, err := st.catalogW.ExecContext(ctx, `UPDATE auth_session SET profile_id = ? WHERE id = 'session-fixed'`, other.ID); err == nil {
		t.Fatal("raw UPDATE moved a fixed session")
	}
	if _, err := st.catalogW.ExecContext(ctx, `UPDATE auth_session SET profile_fixed = 0 WHERE id = 'session-fixed'`); err == nil {
		t.Fatal("raw UPDATE cleared the fixed flag")
	}
	stored, err := st.Session(ctx, "session-fixed")
	if err != nil || stored.ProfileID != "profile-default" || !stored.ProfileFixed {
		t.Fatalf("fixed session after refused moves = %+v, %v", stored, err)
	}
	// A session that is not fixed still switches in place.
	if err := st.SetSessionProfile(ctx, "session-manager", other.ID); err != nil {
		t.Fatalf("SetSessionProfile on a non-fixed session: %v", err)
	}
}

func TestIssueDeviceSessionEnterChecksReplacesBeforePIN(t *testing.T) {
	ctx := context.Background()
	st := openSeeded(t)
	enrollIssueDevice(t, st, "device-phone", "session-a1", "profile-default")
	target, err := st.CreateProfile(ctx, "Locked", ProfileAdult, LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetProfileEntryPIN(ctx, target.ID, "424290"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.IssueDeviceSession(ctx, issueReq("device-phone", "session-x", "", target.ID, "424290")); err == nil {
		t.Fatal("enter without replaces was accepted")
	}
	// A wrong replaces is refused as replaced, even with a wrong PIN.
	if _, err := st.IssueDeviceSession(ctx, issueReq("device-phone", "session-x", "session-stale", target.ID, "0000")); !errors.Is(err, ErrSessionReplaced) {
		t.Fatalf("stale replaces = %v, want ErrSessionReplaced", err)
	}
	for _, pin := range []string{"", "0000"} {
		if _, err := st.IssueDeviceSession(ctx, issueReq("device-phone", "session-x", "session-a1", target.ID, pin)); !errors.Is(err, ErrProfileEntryPINMismatch) {
			t.Fatalf("PIN %q = %v, want ErrProfileEntryPINMismatch", pin, err)
		}
	}
	if _, err := st.Session(ctx, "session-a1"); err != nil {
		t.Fatalf("refused entry deleted the current session: %v", err)
	}
	got, err := st.IssueDeviceSession(ctx, issueReq("device-phone", "session-c", "session-a1", target.ID, "424290"))
	if err != nil {
		t.Fatalf("enter with PIN: %v", err)
	}
	if got.Session.ProfileID != target.ID || !got.Session.ProfileFixed || got.OwnerID != target.OwnerID {
		t.Fatalf("entered session = %+v owner %q", got.Session, got.OwnerID)
	}
	// Entering a Player Profile or a missing one is not found.
	if _, err := st.IssueDeviceSession(ctx, issueReq("device-phone", "session-y", "session-c", "profile-missing", "")); err == nil || err.Error() != "profile not found" {
		t.Fatalf("missing profile = %v", err)
	}
}

func TestIssueDeviceSessionDelayedSwitchAfterReturnIsRefused(t *testing.T) {
	ctx := context.Background()
	st := openSeeded(t)
	all := LibraryFilter{Revealed: true, AllLibraries: true}
	a, err := st.CreateProfile(ctx, "A", ProfileAdult, all)
	if err != nil {
		t.Fatal(err)
	}
	c, err := st.CreateProfile(ctx, "C", ProfileAdult, all)
	if err != nil {
		t.Fatal(err)
	}
	enrollIssueDevice(t, st, "device-phone", "session-1", a.ID)
	// A -> C -> A.
	if _, err := st.IssueDeviceSession(ctx, issueReq("device-phone", "session-2", "session-1", c.ID, "")); err != nil {
		t.Fatal(err)
	}
	if _, err := st.IssueDeviceSession(ctx, issueReq("device-phone", "session-3", "session-2", a.ID, "")); err != nil {
		t.Fatal(err)
	}
	// A delayed copy of the first switch, and a replay of the second, are refused.
	for _, replaces := range []SessionID{"session-1", "session-2"} {
		if _, err := st.IssueDeviceSession(ctx, issueReq("device-phone", "session-late", replaces, c.ID, "")); !errors.Is(err, ErrSessionReplaced) {
			t.Fatalf("delayed switch replacing %s = %v, want ErrSessionReplaced", replaces, err)
		}
	}
	stored, err := st.Session(ctx, "session-3")
	if err != nil || stored.ProfileID != a.ID {
		t.Fatalf("current session = %+v, %v", stored, err)
	}
}

func TestDeletedProfileIDIsRetired(t *testing.T) {
	ctx := context.Background()
	st := openSeeded(t)
	doomed, err := st.CreateProfile(ctx, "Doomed", ProfileAdult, LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	enrollIssueDevice(t, st, "device-phone", "session-1", "profile-default")
	admitted, err := st.IssueDeviceSession(ctx, issueReq("device-phone", "session-2", "session-1", doomed.ID, ""))
	if err != nil {
		t.Fatal(err)
	}
	// The scope a request admitted on session-2 carries.
	scope, err := st.Session(ctx, "session-2")
	if err != nil || scope.ProfileID != doomed.ID || admitted.OwnerID != doomed.OwnerID {
		t.Fatalf("admitted scope = %+v, owner %s, %v; want Profile %s owner %s", scope, admitted.OwnerID, err, doomed.ID, doomed.OwnerID)
	}
	if err := st.DeleteProfile(ctx, doomed.ID); err != nil {
		t.Fatal(err)
	}
	// Deletion ends the Profile's sessions.
	if _, err := st.Session(ctx, "session-2"); err == nil {
		t.Fatal("deleted Profile's session survived")
	}
	// A late request naming the old session cannot reach any Profile.
	if _, err := st.IssueDeviceSession(ctx, issueReq("device-phone", "session-3", "session-2", "profile-default", "")); !errors.Is(err, ErrNoDeviceSession) {
		t.Fatalf("late request after deletion = %v, want ErrNoDeviceSession", err)
	}
	enrollIssueDevice(t, st, "device-tablet", "session-t1", "profile-default")
	if _, err := st.IssueDeviceSession(ctx, issueReq("device-tablet", "session-t2", "session-t1", doomed.ID, "")); err == nil || err.Error() != "profile not found" {
		t.Fatalf("enter deleted profile = %v, want profile not found", err)
	}
	// The ID and the owner ID are never reissued.
	if _, err := st.catalogW.ExecContext(ctx, `INSERT INTO profile(id, name, kind) VALUES (?, 'Again', 'adult')`, doomed.ID); err == nil {
		t.Fatal("retired Profile ID was reinserted")
	}
	if _, err := st.catalogW.ExecContext(ctx, `INSERT INTO profile(id, owner_id, name, kind) VALUES ('profile-fresh', ?, 'Again', 'adult')`, doomed.OwnerID); err == nil {
		t.Fatal("retired owner ID was reused")
	}
	fresh, err := st.CreateProfile(ctx, "Doomed", ProfileAdult, LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if fresh.ID == doomed.ID || fresh.OwnerID == doomed.OwnerID || fresh.OwnerID == "" {
		t.Fatalf("recreated Profile reused identity: %+v vs %+v", fresh, doomed)
	}
	// The admitted request finishes after the deletion and the recreation: its
	// Profile-scoped write reaches no Profile, and the new one is untouched.
	if err := st.SetClientPref(ctx, scope.ProfileID, "web.late", "admitted-before-delete", time.Now()); err == nil {
		t.Fatal("a write under the deleted Profile's scope succeeded")
	}
	if prefs, err := st.ClientPrefs(ctx, fresh.ID); err != nil || len(prefs) != 0 {
		t.Fatalf("recreated Profile prefs = %+v, %v; want none", prefs, err)
	}
	if _, err := st.catalogW.ExecContext(ctx, `UPDATE profile SET owner_id = 'owner-other' WHERE id = ?`, fresh.ID); err == nil {
		t.Fatal("owner ID was changed")
	}
}

func TestIssueDeviceSessionRefusals(t *testing.T) {
	ctx := context.Background()
	st := openSeeded(t)
	// Unknown device, wrong secret, and a secret rotated before the issue.
	if _, err := st.IssueDeviceSession(ctx, issueReq("device-missing", "session-x", "", "", "")); !errors.Is(err, ErrDeviceSecretInvalid) {
		t.Fatalf("unknown device = %v, want ErrDeviceSecretInvalid", err)
	}
	enrollIssueDevice(t, st, "device-rotated", "session-r1", "profile-default")
	wrong := issueReq("device-rotated", "session-x", "", "", "")
	wrong.DeviceSecret = "guess"
	if _, err := st.IssueDeviceSession(ctx, wrong); !errors.Is(err, ErrDeviceSecretInvalid) {
		t.Fatalf("wrong secret = %v, want ErrDeviceSecretInvalid", err)
	}
	if _, err := st.catalogW.ExecContext(ctx, `UPDATE device SET secret_hash = ? WHERE id = 'device-rotated'`, HashDeviceSecret("rotated")); err != nil {
		t.Fatal(err)
	}
	if _, err := st.IssueDeviceSession(ctx, issueReq("device-rotated", "session-x", "", "", "")); !errors.Is(err, ErrDeviceSecretInvalid) {
		t.Fatalf("rotated-away secret = %v, want ErrDeviceSecretInvalid", err)
	}
	if _, err := st.Session(ctx, "session-r1"); err != nil {
		t.Fatalf("refused secret deleted the session: %v", err)
	}
	// Revoked device.
	enrollIssueDevice(t, st, "device-gone", "session-g1", "profile-default")
	if err := st.RevokeDevice(ctx, "device-gone"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.IssueDeviceSession(ctx, issueReq("device-gone", "session-x", "", "", "")); !errors.Is(err, ErrDeviceRevoked) {
		t.Fatalf("revoked device = %v, want ErrDeviceRevoked", err)
	}
	// Device without a session.
	enrollIssueDevice(t, st, "device-phone", "session-1", "profile-default")
	if err := st.TerminateSession(ctx, "session-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.IssueDeviceSession(ctx, issueReq("device-phone", "session-x", "", "", "")); !errors.Is(err, ErrNoDeviceSession) {
		t.Fatalf("no session = %v, want ErrNoDeviceSession", err)
	}
}

func TestIssueDeviceSessionBoundDeviceWithoutSessionEnrolsAgain(t *testing.T) {
	ctx := context.Background()
	st := openSeeded(t)
	player, err := st.CreateProfile(ctx, "Player", ProfilePlayer, LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	enrollIssueDevice(t, st, "device-stage", "session-s1", "profile-default")
	if _, err := st.SetDevicePlayerBinding(ctx, "device-stage", player.ID, "Stage"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.catalogW.ExecContext(ctx, `DELETE FROM auth_session WHERE device_id = 'device-stage'`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.IssueDeviceSession(ctx, issueReq("device-stage", "session-x", "", "", "")); !errors.Is(err, ErrNoDeviceSession) {
		t.Fatalf("bound device without session = %v, want ErrNoDeviceSession", err)
	}
}

func TestIssueDeviceSessionPINLaneIsAtomicAndAfterReplaces(t *testing.T) {
	ctx := context.Background()
	st := openSeeded(t)
	enrollIssueDevice(t, st, "device-phone", "session-a1", "profile-default")
	target, err := st.CreateProfile(ctx, "Locked", ProfileAdult, LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetProfileEntryPIN(ctx, target.ID, "424290"); err != nil {
		t.Fatal(err)
	}
	// One attempt time for the whole lockout: ProfileEntryBackoff.BaseDelay is
	// two seconds, so a slow run would otherwise outlast it between attempts.
	attemptAt := time.Now().UTC()
	attempt := func(newID, replaces SessionID, pin string) error {
		req := issueReq("device-phone", newID, replaces, target.ID, pin)
		req.AttemptAt = attemptAt
		_, err := st.IssueDeviceSession(ctx, req)
		return err
	}
	// Parallel wrong PINs: exactly the free attempts reach the PIN check.
	attempts := ProfileEntryBackoff.FreeAttempts + 4
	errs := make(chan error, attempts)
	for i := range attempts {
		go func() {
			errs <- attempt(SessionID(fmt.Sprintf("session-g%d", i)), "session-a1", "0000")
		}()
	}
	mismatches, throttled := 0, 0
	for range attempts {
		switch err := <-errs; {
		case errors.Is(err, ErrProfileEntryPINMismatch):
			mismatches++
		case errors.Is(err, ErrProfileEntryThrottled):
			throttled++
		default:
			t.Fatalf("parallel wrong PIN = %v", err)
		}
	}
	if mismatches != ProfileEntryBackoff.FreeAttempts || throttled != attempts-mismatches {
		t.Fatalf("mismatches = %d, throttled = %d, want %d PIN checks", mismatches, throttled, ProfileEntryBackoff.FreeAttempts)
	}
	// While the lane is locked a stale replaces still answers replaced, and
	// the right PIN is throttled.
	if err := attempt("session-x", "session-stale", "424290"); !errors.Is(err, ErrSessionReplaced) {
		t.Fatalf("stale replaces under lockout = %v, want ErrSessionReplaced", err)
	}
	if err := attempt("session-x", "session-a1", "424290"); !errors.Is(err, ErrProfileEntryThrottled) {
		t.Fatalf("right PIN under lockout = %v, want ErrProfileEntryThrottled", err)
	}
	// After the lockout the right PIN enters and its success reopens the lane.
	later := issueReq("device-phone", "session-c", "session-a1", target.ID, "424290")
	later.AttemptAt = attemptAt.Add(ProfileEntryBackoff.MaxDelay + time.Minute)
	if _, err := st.IssueDeviceSession(ctx, later); err != nil {
		t.Fatalf("right PIN after lockout: %v", err)
	}
	lane := ProfileEntryAttemptKey(target.ID, "device-phone")
	if until, err := st.AuthBackoffUntil(ctx, ProfileEntryAttemptAction, lane, later.AttemptAt, ProfileEntryBackoff); err != nil || !until.IsZero() {
		t.Fatalf("lane after success = %v, %v", until, err)
	}
}

func TestRenewDeviceSessionKeepsFixedFlag(t *testing.T) {
	ctx := context.Background()
	st := openSeeded(t)
	enrollIssueDevice(t, st, "device-phone", "session-1", "profile-default")
	if _, err := st.IssueDeviceSession(ctx, issueReq("device-phone", "session-2", "", "", "")); err != nil {
		t.Fatal(err)
	}
	// Admit a Reveal so renewal cannot converge on the row and mints a new one.
	if _, err := st.catalogW.ExecContext(ctx, `UPDATE auth_session SET revealed = 1 WHERE id = 'session-2'`); err != nil {
		t.Fatal(err)
	}
	renewed, err := st.RenewDeviceSession(ctx, "device-phone", "session-3", time.Now().Add(30*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	stored, err := st.Session(ctx, renewed.ID)
	if err != nil || renewed.ID != "session-3" || !renewed.ProfileFixed || !stored.ProfileFixed {
		t.Fatalf("renewed = %+v stored = %+v, %v", renewed, stored, err)
	}
	// A session that was not fixed renews into one that is not fixed.
	renewedTV, err := st.RenewDeviceSession(ctx, "device-tv", "session-tv-2", time.Now().Add(30*24*time.Hour))
	if err != nil || renewedTV.ProfileFixed {
		t.Fatalf("renewed tv = %+v, %v", renewedTV, err)
	}
}

// TestOnlyOneStatementChangesASessionProfile is the C3 writer census: every
// non-test store statement that updates auth_session.profile_id must be
// setSessionProfileSQL, which never matches a fixed session.
func TestOnlyOneStatementChangesASessionProfile(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	update := regexp.MustCompile(`(?is)UPDATE\s+auth_session\s+SET\s+(.*?)(?:\bWHERE\b|;|` + "`" + `|")`)
	assigns := regexp.MustCompile(`(?i)\bprofile_id\s*=`)
	var hits []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		body, err := os.ReadFile(f) //nolint:gosec // G304: f is a package source file from filepath.Glob.
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range update.FindAllSubmatch(body, -1) {
			if assigns.Match(m[1]) {
				hits = append(hits, f+": "+string(m[0]))
			}
		}
	}
	if len(hits) != 1 || !strings.HasPrefix(hits[0], "store.go: ") {
		t.Fatalf("statements updating auth_session.profile_id = %q, want only setSessionProfileSQL", hits)
	}
	if !strings.Contains(setSessionProfileSQL, "profile_fixed = 0") {
		t.Fatal("setSessionProfileSQL no longer excludes fixed sessions")
	}
}

// An issue ends the replaced sessions the way termination does: a party
// screen registered under the old session is dropped, so the Device's new
// session is not held to that party.
func TestIssueDeviceSessionDropsReplacedSessionPartyScreen(t *testing.T) {
	ctx := context.Background()
	st := openSeeded(t)
	enrollIssueDevice(t, st, "device-phone", "session-phone", "profile-default")
	view := startTestParty(t, st, false)
	screen, err := st.RegisterPartyScreen(ctx, view.Session.ID, "profile-default", "session-phone", "Phone", "popout", "local", partyHostFilter(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.IssueDeviceSession(ctx, issueReq("device-phone", "session-new", "session-phone", "", "")); err != nil {
		t.Fatal(err)
	}
	var dropped sql.NullInt64
	if err := st.eventsR.QueryRowContext(ctx, `SELECT dropped_at_ms FROM party_screen WHERE screen_id = ?`, screen.ID).Scan(&dropped); err != nil {
		t.Fatal(err)
	}
	if !dropped.Valid {
		t.Fatal("the replaced session's party screen is still registered")
	}
}

func TestIssueDeviceSessionPINGlobalLaneSpansDevices(t *testing.T) {
	ctx := context.Background()
	st := openSeeded(t)
	target, err := st.CreateProfile(ctx, "Locked", ProfileAdult, LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetProfileEntryPIN(ctx, target.ID, "424290"); err != nil {
		t.Fatal(err)
	}
	attemptAt := time.Now().UTC()
	attempt := func(device DeviceID, pin string, at time.Time) error {
		req := issueReq(device, SessionID("next-"+string(device)), SessionID("session-"+string(device)), target.ID, pin)
		req.AttemptAt = at
		_, err := st.IssueDeviceSession(ctx, req)
		return err
	}
	for i := range ProfileEntryBackoff.FreeAttempts + 1 {
		device := DeviceID(fmt.Sprintf("device-%d", i))
		enrollIssueDevice(t, st, device, SessionID("session-"+string(device)), "profile-default")
	}
	for i := range ProfileEntryBackoff.FreeAttempts {
		if err := attempt(DeviceID(fmt.Sprintf("device-%d", i)), "0000", attemptAt); !errors.Is(err, ErrProfileEntryPINMismatch) {
			t.Fatalf("wrong PIN %d = %v", i, err)
		}
	}
	fresh := DeviceID(fmt.Sprintf("device-%d", ProfileEntryBackoff.FreeAttempts))
	if err := attempt(fresh, "424290", attemptAt); !errors.Is(err, ErrProfileEntryThrottled) {
		t.Fatalf("fresh Device under global lockout = %v, want ErrProfileEntryThrottled", err)
	}
	later := attemptAt.Add(ProfileEntryBackoff.MaxDelay + time.Minute)
	if err := attempt(fresh, "424290", later); err != nil {
		t.Fatalf("right PIN after lockout: %v", err)
	}
	if until, err := st.AuthBackoffUntil(ctx, ProfileEntryAttemptAction, ProfileEntryGlobalAttemptKey(target.ID), later, ProfileEntryBackoff); err != nil || !until.IsZero() {
		t.Fatalf("global lane after success = %v, %v", until, err)
	}
}
