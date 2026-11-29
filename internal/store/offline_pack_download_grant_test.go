package store

import (
	"crypto/sha256"
	"testing"
	"time"
)

func TestOfflinePackDownloadGrantPersistsAcrossRestartAndCannotBeRestored(t *testing.T) {
	ctx := t.Context()
	dataDir, backupDir := migratedDataDir(t), t.TempDir()
	opts := Options{SeedDevelopmentData: true, AllowedRoots: []string{backupDir}}
	source, err := Open(ctx, dataDir, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = source.Close() })
	now := time.Now()
	binding := OfflinePackDownloadBinding{
		PackID: "pack-test", SessionID: "session-default", ProfileID: "profile-default", DeviceID: "device-tv",
	}
	if _, err := source.catalogW.ExecContext(ctx, `
		INSERT INTO offline_pack (id, profile_id, target_kind, state, created_at_ms, updated_at_ms,
			device_enrollment_id, device_attested, manifest_revision)
		VALUES (?, ?, 'media', 'ready', ?, ?, ?, 1, 1)
	`, binding.PackID, binding.ProfileID, now.UnixMilli(), now.UnixMilli(), binding.DeviceID); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte("synthetic grant secret"))
	created, err := source.CreateOfflinePackDownloadGrant(ctx, hash, binding, now, now.Add(3*time.Minute))
	if err != nil || !created {
		t.Fatalf("create = %t, %v", created, err)
	}
	snapshot, err := source.backupPlaintextForTest(ctx, backupDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := source.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(ctx, dataDir, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	consumed, err := reopened.ConsumeOfflinePackDownloadGrant(ctx, hash, binding, now)
	if err != nil || !consumed {
		t.Fatalf("consume after restart = %t, %v", consumed, err)
	}

	restoreDir := t.TempDir()
	if err := RestoreBackup(ctx, snapshot.Manifest, restoreDir); err != nil {
		t.Fatal(err)
	}
	restored, err := Open(ctx, restoreDir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restored.Close() })
	session, err := restored.OfflinePackDownloadGrantSession(ctx, hash, binding.PackID, now)
	if err != nil || session != "" {
		t.Fatalf("restore revived a spent grant: session present=%t, error=%v", session != "", err)
	}
}
