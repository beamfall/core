package store

import (
	"errors"
	"testing"
	"time"
)

func TestNotificationServiceRechecksGrant(t *testing.T) {
	st := openSeeded(t)
	ctx := t.Context()
	now := time.Now()
	digest := [32]byte{1}
	grant := NotificationService{Name: "Home", ProfileID: "profile-default", EventType: "job.ready"}
	id, err := st.RequestNotificationService(ctx, digest, grant, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DecideNotificationService(ctx, id, "approve", now); err != nil {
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
	if err := st.DecideNotificationService(ctx, id, "revoke", now); err != nil {
		t.Fatal(err)
	}
	check(0)
	req.IdempotencyKey = "key-2"
	if _, err := st.SendNotification(ctx, req); !errors.Is(err, ErrNotificationGrant) {
		t.Fatalf("stale authorization accepted: %v", err)
	}
}

func TestNotificationServiceExpiry(t *testing.T) {
	st := openSeeded(t)
	ctx := t.Context()
	then := time.Now().Add(-91 * 24 * time.Hour)
	digest := [32]byte{2}
	grant := NotificationService{Name: "Home", ProfileID: "profile-default", EventType: "job.ready"}
	id, err := st.RequestNotificationService(ctx, digest, grant, then)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DecideNotificationService(ctx, id, "approve", then.Add(25*time.Hour)); !errors.Is(err, ErrNotificationRequest) {
		t.Fatal(err)
	}
	if err := st.DecideNotificationService(ctx, id, "approve", then); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ServiceNotificationSender(ctx, digest); !errors.Is(err, ErrNotificationGrant) {
		t.Fatal(err)
	}
}
