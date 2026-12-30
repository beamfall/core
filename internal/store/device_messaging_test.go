package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func deviceMessage() SendNotificationRequest {
	return SendNotificationRequest{Source: "device:device-tv", SessionID: "session-default", ProfileID: "profile-default", DeviceID: "device-mac", Title: "Meet here", Body: "Start soon", EventType: "room.ready", IdempotencyKey: "first"}
}

func TestDeviceMessageAudience(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	req := deviceMessage()
	id, err := st.SendNotification(ctx, req)
	if err != nil || id == "" {
		t.Fatal(id, err)
	}
	if again, err := st.SendNotification(ctx, req); err != nil || again != id {
		t.Fatal(again, err)
	}
	req.Body = "Changed"
	if _, err := st.SendNotification(ctx, req); err == nil {
		t.Fatal("idempotency conflict accepted")
	}
	for _, device := range []DeviceID{"", "device-tv", "device-mac"} {
		filter := LibraryFilter{InboxDeviceID: device}
		want := device == "device-mac"
		got, ok, err := st.NotificationByID(ctx, id, req.ProfileID, filter)
		if err != nil || ok != want || ok && (got.Kind != NotificationEvent || got.Ref != "room.ready" || got.Body != "Start soon" || got.SenderKind != "device" || strings.HasPrefix(got.Title, "Device · ") || !strings.HasSuffix(got.Title, " · Meet here")) {
			t.Fatalf("%q detail=%+v err=%v", device, got, err)
		}
		count, err := st.UnreadNotificationCount(ctx, req.ProfileID, filter)
		if err != nil || count != boolInt(want) {
			t.Fatal(device, count, err)
		}
		list, err := st.ListNotifications(ctx, req.ProfileID, filter, false, 10)
		if err != nil || len(list) != boolInt(want) {
			t.Fatal(device, list, err)
		}
		marked, err := st.MarkNotificationRead(ctx, id, req.ProfileID, filter)
		if err != nil || marked != want {
			t.Fatal(device, marked, err)
		}
	}
	if _, err := st.catalogW.ExecContext(ctx, "UPDATE notification SET expires_at_ms=? WHERE id=?", time.Now().Add(-time.Minute).UnixMilli(), id); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := st.NotificationByID(ctx, id, req.ProfileID, LibraryFilter{InboxDeviceID: req.DeviceID}); ok || err != nil {
		t.Fatal(ok, err)
	}
}

func TestDeviceMessageAuthorization(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	for _, change := range []func(*SendNotificationRequest){
		func(r *SendNotificationRequest) { r.ProfileID = "profile-managed" },
		func(r *SendNotificationRequest) { r.DeviceID = "device-revoked" },
		func(r *SendNotificationRequest) { r.DeviceID = "unknown" },
		func(r *SendNotificationRequest) { r.SessionID = "session-manager" },
		func(r *SendNotificationRequest) { r.Source = "service:untrusted" },
		func(r *SendNotificationRequest) { r.TTLSeconds = -1 },
		func(r *SendNotificationRequest) { r.EventType = "invalid event!" },
	} {
		req := deviceMessage()
		change(&req)
		if _, err := st.SendNotification(ctx, req); err == nil {
			t.Fatal("invalid request accepted", req)
		}
	}
	req := deviceMessage()
	req.DeviceID = ""
	req.EventType = ""
	id, err := st.SendNotification(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	for _, device := range []DeviceID{"device-tv", "device-mac"} {
		n, ok, err := st.NotificationByID(ctx, id, req.ProfileID, LibraryFilter{InboxDeviceID: device})
		if err != nil || !ok || n.Kind != NotificationMessage {
			t.Fatal(n, ok, err)
		}
	}
}

func TestDeviceMessageRetryLifecycle(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := migratedDataDir(t)
	open := func() *Store {
		st, err := OpenOwner(ctx, dir, Options{SeedDevelopmentData: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		return st
	}
	st := open()
	req := deviceMessage()
	for _, device := range []DeviceID{"device-mac", "device-tv"} {
		if err := st.UpsertDevicePushToken(ctx, DevicePushToken{ProfileID: req.ProfileID, DeviceID: device, Platform: "apns", Token: string(device)}); err != nil {
			t.Fatal(err)
		}
	}
	id, err := st.SendNotification(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	next := func(want bool) NotificationDelivery {
		d, ok, err := st.NextNotificationDelivery(ctx, now)
		if err != nil || ok != want || ok && (d.ID != id || d.DeviceID != req.DeviceID) {
			t.Fatalf("delivery %+v ok=%v err=%v", d, ok, err)
		}
		return d
	}
	first := next(true)
	next(false)
	if err := st.FinishNotificationDelivery(ctx, first, false, now); err != nil {
		t.Fatal(err)
	}
	next(false)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = open()
	now = now.Add(time.Minute)
	second := next(true)
	if second.attempt != 2 {
		t.Fatal(second.attempt)
	}
	if err := st.FinishNotificationDelivery(ctx, first, true, now); err != nil {
		t.Fatal(err)
	}
	now = now.Add(3 * time.Minute)
	third := next(true)
	if err := st.FinishNotificationDelivery(ctx, third, true, now); err != nil {
		t.Fatal(err)
	}
	now = now.Add(4 * time.Minute)
	next(false)
	req.IdempotencyKey = "second"
	if _, err := st.SendNotification(ctx, req); err != nil {
		t.Fatal(err)
	}
	if err := st.SetNotificationPreference(ctx, req.ProfileID, NotificationPreference{Kind: NotificationEvent, Inbox: true, Push: false}); err != nil {
		t.Fatal(err)
	}
	next(false)
	if err := st.SetNotificationPreference(ctx, req.ProfileID, NotificationPreference{Kind: NotificationEvent, Inbox: false}); err != nil {
		t.Fatal(err)
	}
	req.IdempotencyKey = "third"
	if _, err := st.SendNotification(ctx, req); err == nil {
		t.Fatal("muted event accepted")
	}
	if err := st.ExpireNotifications(ctx, now.Add(8*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := st.NotificationByID(ctx, id, req.ProfileID, LibraryFilter{InboxDeviceID: req.DeviceID}); err != nil || ok {
		t.Fatal("expired entry still present", err)
	}
}

func TestDeviceMessageRefreshesDestinationBeforeRetry(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"revoked", "switched", "read", "expired", "missing-expiry", "refreshed"} {
		t.Run(change, func(t *testing.T) {
			st := openSeeded(t)
			ctx := t.Context()
			req := deviceMessage()
			register := func(token string) {
				if err := st.UpsertDevicePushToken(ctx, DevicePushToken{ProfileID: req.ProfileID, DeviceID: req.DeviceID, Platform: "apns", Token: token}); err != nil {
					t.Fatal(err)
				}
			}
			register("old")
			id, err := st.SendNotification(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			d, ok, err := st.NextNotificationDelivery(ctx, now)
			if err != nil || !ok || d.ID != id || d.Token != "old" {
				t.Fatalf("initial lease %+v err=%v", d, err)
			}
			if err := st.FinishNotificationDelivery(ctx, d, false, now); err != nil {
				t.Fatal(err)
			}
			switch change {
			case "missing-expiry":
				if _, err = st.catalogW.ExecContext(ctx, "UPDATE auth_session SET expires_at_ms=NULL WHERE device_id=?", req.DeviceID); err != nil {
					t.Fatal(err)
				}
				targets, err := st.NotificationTargets(ctx, req.ProfileID)
				if err != nil || slices.ContainsFunc(targets, func(target NotificationTarget) bool { return target.ID == req.DeviceID }) {
					t.Fatalf("missing session expiry admitted: %v, %v", targets, err)
				}
				req.IdempotencyKey = "new-destination"
				if _, err := st.SendNotification(ctx, req); err == nil {
					t.Fatal("sent to a session with no expiry")
				}
			case "revoked":
				err = st.RevokeDevice(ctx, req.DeviceID)
			case "switched":
				err = st.SetSessionProfile(ctx, "session-manager", "profile-managed")
			case "read":
				ok, err = st.MarkNotificationRead(ctx, id, req.ProfileID, LibraryFilter{InboxDeviceID: req.DeviceID})
				if !ok {
					t.Fatal("failed to mark read")
				}
			case "expired":
				now = now.Add(8 * 24 * time.Hour)
			case "refreshed":
				register("new")
			}
			if err != nil {
				t.Fatal(err)
			}
			d, ok, err = st.NextNotificationDelivery(ctx, now.Add(time.Minute))
			if err != nil || ok != (change == "refreshed") || ok && d.Token != "new" {
				t.Fatalf("retry %+v ok=%v err=%v", d, ok, err)
			}
		})
	}
}

func TestDeviceMessageExpiryDrainsBacklog(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	now := time.Now()
	result, err := st.catalogW.ExecContext(ctx, `WITH RECURSIVE items(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM items WHERE i<2203)
        INSERT INTO notification(id,recipient_profile_id,kind,title,created_at_ms,expires_at_ms)
        SELECT 'expiry-'||i,'profile-default','message','test',0,
        CASE i WHEN 2203 THEN NULL WHEN 2202 THEN ? ELSE ? END FROM items`, now.UnixMilli(), now.Add(-2*time.Minute).UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 2203 {
		t.Fatalf("inserted %d err=%v", n, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := st.ExpireNotifications(canceled, now); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := st.ExpireNotifications(ctx, now); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := st.catalogR.QueryRowContext(ctx, `SELECT count(*) FROM notification WHERE id LIKE 'expiry-%'`).Scan(&count); err != nil || count != 2 {
		t.Fatal(count, err)
	}
}

func TestDeviceMessageReplayAfterDestinationSwitch(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	req := deviceMessage()
	id, err := st.SendNotification(ctx, req)
	if err != nil || id == "" {
		t.Fatal(id, err)
	}
	if err := st.SetSessionProfile(ctx, "session-manager", "profile-managed"); err != nil {
		t.Fatal(err)
	}
	if got, err := st.SendNotification(ctx, req); err != nil || got != id {
		t.Fatal(got, err)
	}
	req.IdempotencyKey = "new"
	if _, err := st.SendNotification(ctx, req); err == nil {
		t.Fatal("new send to switched destination")
	}
	req.IdempotencyKey = "first"
	if err := st.RevokeDevice(ctx, "device-tv"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SendNotification(ctx, req); err == nil {
		t.Fatal("replay from revoked sender")
	}
}
