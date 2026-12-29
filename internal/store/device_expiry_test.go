package store

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestDeviceExpiry(t *testing.T) {
	t.Parallel()
	s := openSeeded(t)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Millisecond)
	set := func(days int, at time.Time) {
		t.Helper()
		cfg, err := s.SetConsoleConfig(ctx, ConsoleConfigPatch{DeviceExpiryDays: &days}, at)
		if err != nil || cfg.DeviceExpiryDays != days {
			t.Fatal(cfg.DeviceExpiryDays, err)
		}
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []DeviceID{"idle", "recent", "playing", "late", "renew"} {
		check(s.EnrollDevice(ctx, Device{ID: id, Name: string(id), Role: DeviceRoleManager, SecretHash: HashDeviceSecret("fixture")}, Session{ID: SessionID(id), DeviceID: id, ProfileID: "profile-default", ExpiresAt: now.AddDate(0, 3, 0)}))
	}
	bad := 31
	if _, err := s.SetConsoleConfig(ctx, ConsoleConfigPatch{DeviceExpiryDays: &bad}, now); err == nil {
		t.Fatal("invalid setting")
	}
	check(s.ExpireIdleDevices(ctx, now.AddDate(1, 0, 0)))
	set(30, now)
	check(s.ExpireIdleDevices(ctx, now))
	due := now.Add(30*24*time.Hour + time.Minute)
	check(s.ExpireIdleDevices(ctx, due.Add(-time.Millisecond)))
	check(s.DeviceConnection(ctx, "recent", due.Add(-time.Hour)))
	check(s.RecordStreamToken(ctx, "playing", "profile-default", "playing", "media-direct", "sample", false, due.Add(time.Hour)))
	check(s.TouchStreamTokenActivity(ctx, "playing", "profile-default", "sample", due))
	check(s.RecordStreamToken(ctx, "idle", "profile-default", "idle", "media-direct", "sample", false, due.Add(time.Hour)))
	if !errors.Is(s.DeviceConnection(ctx, "late", due), ErrDeviceRevoked) {
		t.Fatal("late reconnect revived access")
	}
	s.now = func() time.Time { return due }
	if _, err := s.RenewDeviceSession(ctx, "renew", "new", due.Add(time.Hour)); !errors.Is(err, ErrDeviceRevoked) {
		t.Fatal("renewal", err)
	}
	renewed, err := s.Device(ctx, "renew")
	check(err)
	if !renewed.Revoked {
		t.Fatal("expired renewal not persisted")
	}
	check(s.ExpireIdleDevices(ctx, due))
	for _, id := range []DeviceID{"idle", "recent", "playing", "late", "renew"} {
		d, err := s.Device(ctx, id)
		check(err)
		if d.Revoked != (id != "recent" && id != "playing") {
			t.Errorf("%s revoked %t", id, d.Revoked)
		}
	}
	var count int
	check(s.eventsR.QueryRowContext(ctx, "SELECT COUNT(*) FROM activity_entry WHERE target_id='idle' AND action=?", ActivityDeviceRevoke).Scan(&count))
	if count != 1 {
		t.Fatal("audit", count)
	}
	set(0, due)
	check(s.ExpireIdleDevices(ctx, due.AddDate(1, 0, 0)))
	d, err := s.Device(ctx, "recent")
	check(err)
	if d.Revoked {
		t.Fatal("off")
	}
	set(90, due.AddDate(1, 0, 0))
	check(s.ExpireIdleDevices(ctx, due.AddDate(1, 1, 0)))
	d, err = s.Device(ctx, "recent")
	check(err)
	if d.Revoked {
		t.Fatal("grace")
	}
}

func TestDeviceExpiryStuckAuditDoesNotBlockOtherDevices(t *testing.T) {
	t.Parallel()
	s := openSeeded(t)
	ctx := t.Context()
	start := time.Now().UTC()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	days := 30
	_, err := s.SetConsoleConfig(ctx, ConsoleConfigPatch{DeviceExpiryDays: &days}, start)
	check(err)
	for _, id := range []DeviceID{"first", "second"} {
		check(s.EnrollDevice(ctx, Device{ID: id, Name: string(id), Role: DeviceRoleViewer, SecretHash: HashDeviceSecret("fixture")}, Session{ID: SessionID(id), DeviceID: id, ProfileID: "profile-default", ExpiresAt: start.AddDate(0, 3, 0)}))
		check(s.DeviceConnection(ctx, id, start))
	}
	check(s.DeviceConnection(ctx, "second", start.Add(24*time.Hour)))
	_, err = s.eventsW.ExecContext(ctx, `CREATE TRIGGER simulate_audit_failure BEFORE INSERT ON activity_entry WHEN NEW.target_id='first' BEGIN SELECT RAISE(ABORT,'fixture audit unavailable'); END`)
	check(err)
	firstErr := s.DeviceConnection(ctx, "first", start.AddDate(0, 0, 30).Add(time.Hour))
	if !errors.Is(firstErr, ErrDeviceRevoked) || !strings.Contains(firstErr.Error(), "fixture audit unavailable") {
		t.Fatal("lost revocation or audit error", firstErr)
	}
	for _, day := range []int{30, 31} {
		err = s.ExpireIdleDevices(ctx, start.AddDate(0, 0, day).Add(time.Hour))
		if err == nil || !strings.Contains(err.Error(), "fixture audit unavailable") {
			t.Fatal("expected failed event", err)
		}
		second, err := s.Device(ctx, "second")
		check(err)
		if second.Revoked != (day == 31) {
			t.Fatal("unrelated device expiry", day)
		}
	}
	_, err = s.eventsW.ExecContext(ctx, "DROP TRIGGER simulate_audit_failure")
	check(err)
	check(s.ExpireIdleDevices(ctx, start.AddDate(0, 0, 32)))
	var count int
	check(s.eventsR.QueryRowContext(ctx, "SELECT COUNT(*) FROM activity_entry WHERE target_id IN ('first','second') AND action=?", ActivityDeviceRevoke).Scan(&count))
	if count != 2 {
		t.Fatal("recovered audit count", count)
	}
}

func TestDeviceExpiryNativeIssue(t *testing.T) {
	t.Parallel()
	s := openSeeded(t)
	ctx := t.Context()
	start := time.Now().UTC().Truncate(time.Millisecond)
	now := start
	s.now = func() time.Time { return now }
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	days := 30
	apply := func() {
		_, err := s.SetConsoleConfig(ctx, ConsoleConfigPatch{DeviceExpiryDays: &days}, now)
		check(err)
	}
	apply()
	for _, id := range []DeviceID{"active-phone", "idle-phone"} {
		enrollIssueDevice(t, s, id, SessionID(id), "profile-default")
		check(s.DeviceConnection(ctx, id, now))
	}
	now = start.AddDate(0, 0, 25)
	apply()
	_, err := s.IssueDeviceSession(ctx, issueReq("active-phone", "fresh", "", "", ""))
	check(err)
	_, err = s.IssueDeviceSession(ctx, issueReq("idle-phone", "rejected", "wrong-session", "", ""))
	if !errors.Is(err, ErrSessionReplaced) {
		t.Fatalf("stale attempt: %v", err)
	}
	now = start.AddDate(0, 0, 31)
	_, err = s.IssueDeviceSession(ctx, issueReq("idle-phone", "too-late", "", "", ""))
	if !errors.Is(err, ErrDeviceRevoked) {
		t.Fatalf("late native issue: %v", err)
	}
	d, err := s.Device(ctx, "idle-phone")
	check(err)
	if !d.Revoked {
		t.Fatal("late issue failed to persist revocation")
	}
	if _, err := s.Session(ctx, "too-late"); err == nil {
		t.Fatal("issued a session after expiry")
	}
	check(s.ExpireIdleDevices(ctx, now))
	_, err = s.IssueDeviceSession(ctx, issueReq("active-phone", "again", "", "", ""))
	check(err)
}
