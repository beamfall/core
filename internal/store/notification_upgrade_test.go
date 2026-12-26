package store

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A catalog that already carries device messaging (0201) must keep it through
// the later migrations. The one-time OIDC revocation there leaves nothing to
// deliver to, address or publish to on the Devices it revokes.
func TestUpgradeFromDeviceMessagingCatalog(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "db", "catalog.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := openSQLite(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	before := migrationsBefore(t, catalogMigrations, "migrate/catalog", "0202")
	if err := migrate(ctx, slog.Default(), db, dbPath, "catalog", before, "migrate/catalog", filepath.Join(dir, "backups")); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	live := now.Add(time.Hour).UnixMilli()
	if _, err := db.ExecContext(ctx, `
		INSERT INTO profile(id, name, kind) VALUES ('p', 'P', 'adult');
		INSERT INTO device(id, name, role, secret_hash) VALUES
		  ('dev-oidc-legacy', 'Web (idp)', 'viewer', 'hash'),
		  ('dev-paired', 'Phone', 'viewer', 'hash');
		INSERT INTO auth_session(id, device_id, profile_id, revealed, expires_at_ms, kind) VALUES
		  ('sess-legacy', 'dev-oidc-legacy', 'p', 0, ?1, 'enrolled'),
		  ('sess-paired', 'dev-paired', 'p', 0, ?1, 'enrolled');
		INSERT INTO notification(id, recipient_profile_id, kind, title, body, ref, created_at_ms, expires_at_ms, sender, send_key)
		  VALUES ('n', 'p', 'message', 'Hi', '', '', ?2, ?1, 'device:dev-paired', 'k');
		INSERT INTO device_push_token(device_id, profile_id, platform, token, created_at_ms, updated_at_ms) VALUES
		  ('dev-oidc-legacy', 'p', 'apns', 'token-legacy', ?2, ?2),
		  ('dev-paired', 'p', 'apns', 'token-paired', ?2, ?2);
		INSERT INTO notification_push_work(notification_id, device_id, due_ms) VALUES
		  ('n', 'dev-oidc-legacy', ?2), ('n', 'dev-paired', ?2);
		INSERT INTO notification_service(id, credential_hash, name, profile_id, device_id, event_type, status, created_ms, expires_ms, granted_profile, granted_device)
		  VALUES ('svc', zeroblob(32), 'Service', 'p', 'dev-oidc-legacy', 'event', 'approved', ?2, ?1, 'p', 'dev-oidc-legacy');`,
		live, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	st, err := Open(ctx, dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	targets, err := st.NotificationTargets(ctx, "p")
	if err != nil || len(targets) != 1 || targets[0].ID != "dev-paired" {
		t.Fatalf("targets = %+v, %v; want only dev-paired", targets, err)
	}
	var delivered []DeviceID
	for range 3 {
		d, ok, err := st.NextNotificationDelivery(ctx, now.Add(time.Second))
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			delivered = append(delivered, d.DeviceID)
		}
	}
	if len(delivered) != 1 || delivered[0] != "dev-paired" {
		t.Fatalf("deliveries = %v, want only dev-paired", delivered)
	}
	var left int
	if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM notification_push_work WHERE device_id = 'dev-oidc-legacy'`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("work for the revoked Device = %d, %v", left, err)
	}
	req, err := st.ServiceNotificationSender(ctx, [32]byte{})
	if err != nil {
		t.Fatal(err)
	}
	req.Title, req.IdempotencyKey = "Hello", "k1"
	if _, err := st.SendNotification(ctx, req); err == nil {
		t.Fatal("a service published to a revoked Device")
	}

	if _, err := st.catalogW.ExecContext(ctx, `
		INSERT INTO notification(id, recipient_profile_id, kind, title, created_at_ms)
		VALUES ('n-other', 'p-other', 'system', 'Keep', 1)`); err != nil {
		t.Fatal(err)
	}
	if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM notification WHERE recipient_profile_id = 'p'`).Scan(&left); err != nil || left == 0 {
		t.Fatalf("inbox rows before Profile deletion = %d, %v; want some", left, err)
	}
	if err := st.DeleteProfile(ctx, "p"); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := st.NextNotificationDelivery(ctx, time.Now().Add(time.Hour)); err != nil || ok {
		t.Fatalf("delivery after Profile deletion = %v, %v", ok, err)
	}
	for _, table := range []string{"notification_push_work", "device_push_token", "notification_service"} {
		if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table).Scan(&left); err != nil || left != 0 {
			t.Fatalf("%s rows after Profile deletion = %d, %v", table, left, err)
		}
	}
	var recipients string
	if err := st.catalogR.QueryRowContext(ctx, `SELECT COALESCE(group_concat(recipient_profile_id), '') FROM notification`).Scan(&recipients); err != nil || recipients != "p-other" {
		t.Fatalf("inbox recipients after Profile deletion = %q, %v; want only p-other", recipients, err)
	}
}

// Unlinking an OIDC subject revokes its Devices: queued pushes, targets and
// registered tokens must stop with them.
func TestUnlinkOIDCSubjectStopsDeviceMessages(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, t.TempDir(), Options{SeedProfile: SeedProfileDevelopment})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	const subject = "oidc:v1:0123456789abcdef"
	const profile = ProfileID("profile-default")
	if err := st.LinkOIDCSubject(ctx, subject, profile); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.EnrollOIDCSignInDevice(ctx, subject,
		Device{ID: "dev-oidc-a", Name: "Web", SecretHash: "hash"}, "sess-a", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertDevicePushToken(ctx, DevicePushToken{DeviceID: "dev-oidc-a", ProfileID: profile, Platform: "apns", Token: "token-a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SendNotification(ctx, SendNotificationRequest{
		Source: "device:dev-oidc-a", SessionID: "sess-a", ProfileID: profile, DeviceID: "dev-oidc-a", Title: "Hi", IdempotencyKey: "k",
	}); err != nil {
		t.Fatal(err)
	}
	var queued int
	if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM notification_push_work`).Scan(&queued); err != nil || queued != 1 {
		t.Fatalf("queued = %d, %v; want 1", queued, err)
	}
	if _, _, err := st.UnlinkOIDCSubjectWithOptions(ctx, subject, true); err != nil {
		t.Fatal(err)
	}
	if d, ok, err := st.NextNotificationDelivery(ctx, time.Now().Add(time.Second)); err != nil || ok {
		t.Fatalf("delivery after unlink = %+v, %v, %v", d, ok, err)
	}
	if tokens, err := st.DevicePushTokensForProfile(ctx, profile); err != nil || len(tokens) != 0 {
		t.Fatalf("tokens after unlink = %+v, %v", tokens, err)
	}
	targets, err := st.NotificationTargets(ctx, profile)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range targets {
		if target.ID == "dev-oidc-a" {
			t.Fatal("the unlinked Device is still a target")
		}
	}
}
