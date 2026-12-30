package store

import (
	"errors"
	"testing"
	"time"
)

func TestNotificationServiceRechecksGrant(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	if err := st.SetSessionAdminUntil(ctx, "session-manager", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	digest := [32]byte{1}
	grant := NotificationService{Name: "Home", ProfileID: "profile-default", EventType: "job.ready"}
	id, err := st.RequestNotificationService(ctx, digest, grant, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DecideNotificationService(ctx, "profile-default", "session-manager", id, "approve"); err != nil {
		t.Fatal(err)
	}
	req, err := st.ServiceNotificationSender(ctx, digest)
	if err != nil {
		t.Fatal(err)
	}
	req.Title, req.IdempotencyKey = "Home event", "key-1"
	note, err := st.SendNotification(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	got, ok, err := st.NotificationByID(ctx, note, grant.ProfileID, LibraryFilter{InboxDeviceID: "device-tv"})
	if err != nil || !ok || got.SenderKind != "service" || got.Title != "Home · Home event" {
		t.Fatalf("missing service attribution: %+v, err=%v", got, err)
	}
	if _, err = st.catalogW.ExecContext(ctx, `INSERT OR IGNORE INTO notification_push_work(notification_id,device_id,due_ms) VALUES (?,'device-tv',0)`, note); err != nil {
		t.Fatal(err)
	}
	check := func(want int) {
		t.Helper()
		var n int
		if err := st.catalogR.QueryRowContext(ctx, `SELECT count(*) FROM notification_push_work WHERE notification_id=?`, note).Scan(&n); err != nil || n != want {
			t.Fatal(n, err)
		}
	}
	check(1)
	if err := st.DecideNotificationService(ctx, "profile-default", "session-manager", id, "revoke"); err != nil {
		t.Fatal(err)
	}
	check(0)
	req.IdempotencyKey = "key-2"
	if _, err := st.SendNotification(ctx, req); !errors.Is(err, ErrNotificationGrant) {
		t.Fatalf("stale authorization accepted: %v", err)
	}
}

func TestNotificationServiceExpiry(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	if err := st.SetSessionAdminUntil(ctx, "session-manager", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	then := time.Now().Add(-91 * 24 * time.Hour)
	digest := [32]byte{2}
	grant := NotificationService{Name: "Home", ProfileID: "profile-default", EventType: "job.ready"}
	id, err := st.RequestNotificationService(ctx, digest, grant, then)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DecideNotificationService(ctx, "profile-default", "session-manager", id, "approve"); !errors.Is(err, ErrNotificationRequest) {
		t.Fatal(err)
	}
	st.now = func() time.Time { return then }
	if err := st.DecideNotificationService(ctx, "profile-default", "session-manager", id, "approve"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ServiceNotificationSender(ctx, digest); !errors.Is(err, ErrNotificationGrant) {
		t.Fatal(err)
	}
}

func TestNotificationServiceRechecksManager(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]string{
		"role lost":      "UPDATE device SET role='viewer' WHERE id='device-mac'",
		"locked":         "UPDATE auth_session SET admin_until_ms=NULL WHERE id='session-manager'",
		"expired":        "UPDATE auth_session SET expires_at_ms=1 WHERE id='session-manager'",
		"missing expiry": "UPDATE auth_session SET expires_at_ms=NULL WHERE id='session-manager'",
		"signed out":     "DELETE FROM auth_session WHERE id='session-manager'",
	} {
		t.Run(name, func(t *testing.T) {
			st := openSeeded(t)
			ctx := t.Context()
			now := time.Now()
			if err := st.SetSessionAdminUntil(ctx, "session-manager", now.Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
			grant := NotificationService{Name: "Home", ProfileID: "profile-default", EventType: "job.ready"}
			id, err := st.RequestNotificationService(ctx, [32]byte{3}, grant, now)
			if err != nil {
				t.Fatal(err)
			}
			result, err := st.catalogW.ExecContext(ctx, change)
			if err != nil {
				t.Fatal(err)
			}
			if n, err := result.RowsAffected(); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			if err := st.DecideNotificationService(ctx, "profile-default", "session-manager", id, "approve"); !errors.Is(err, ErrNotificationGrant) {
				t.Fatalf("decision error = %v", err)
			}
			services, err := st.NotificationServices(ctx, now)
			if err != nil || len(services) != 1 || services[0].Status != "pending" {
				t.Fatalf("after refusal: %+v, %v", services, err)
			}
		})
	}
}
