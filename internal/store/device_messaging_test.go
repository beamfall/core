package store

import (
	"testing"
	"time"
)

func deviceMessage() SendNotificationRequest {
	return SendNotificationRequest{Source: "device:device-tv", SessionID: "session-default", ProfileID: "profile-default", DeviceID: "device-mac", Title: "Meet here", Body: "Start soon", EventType: "room.ready", IdempotencyKey: "first"}
}

func TestDeviceMessageAudience(t *testing.T) {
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
		if err != nil || ok != want || ok && (got.Kind != NotificationEvent || got.Ref != "room.ready" || got.Body != "Start soon") {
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
