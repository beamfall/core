package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestRestoreBackupBumpsOfflinePackBackupGeneration(t *testing.T) {
	backupDir := t.TempDir()
	st := seedBackupStore(t, backupDir)
	ctx := context.Background()
	now := time.Unix(1000, 0).UTC()
	pack, err := st.CreateOfflinePack(ctx, OfflinePack{
		ID:                  "pack-backup-rev-test",
		ProfileID:           "profile-default",
		DeviceID:            "device-tv",
		TargetKind:          "media",
		TargetRef:           "media-alpha",
		State:               OfflinePackReady,
		BytesTotal:          128,
		BytesReady:          128,
		DeviceEnrollmentID:  "device-tv",
		DeviceKeyThumbprint: "kid-test",
		DevicePublicKey:     []byte("pub"),
		DeviceAttested:      true,
		LibraryIDs:          []LibraryID{"library-local"},
		ManifestRevision:    1,
		ManifestSHA256:      "digest",
		Manifest:            "manifest",
		RevGrant:            1,
		RevEnrollment:       1,
		RevProfile:          1,
		RevLibraryPolicy:    1,
		RevBackup:           1,
		WrappedCEK:          []byte("cek"),
	}, []OfflinePackItem{{
		MediaID:         "media-alpha",
		SortOrder:       1,
		SelectedVersion: "default",
		PlaintextSize:   128,
		SHA256:          "digest",
		CiphertextPath:  "/tmp/0000.bfop",
	}}, now)
	if err != nil {
		t.Fatalf("CreateOfflinePack: %v", err)
	}
	if pack.RevBackup != 1 {
		t.Fatalf("initial rev_backup = %d, want 1", pack.RevBackup)
	}

	res, err := st.backupPlaintextForTest(ctx, backupDir)
	if err != nil {
		t.Fatalf("backupPlaintextForTest: %v", err)
	}

	restoredDir := t.TempDir()
	if _, err := RestoreBackupWithOptions(ctx, res.Manifest, restoredDir, RestoreOptions{ReplaceIdentity: true}); err != nil {
		t.Fatalf("RestoreBackupWithOptions: %v", err)
	}
	restored, err := Open(ctx, restoredDir, Options{})
	if err != nil {
		t.Fatalf("Open restored: %v", err)
	}
	defer restored.Close()

	got, err := restored.OfflinePackByID(ctx, pack.ID, pack.ProfileID)
	if err != nil {
		t.Fatalf("OfflinePackByID after restore: %v", err)
	}
	if got.RevBackup != 2 {
		t.Fatalf("restored pack rev_backup = %d, want 2", got.RevBackup)
	}
	if _, err := restored.VerifyRestoredAgainstBackup(ctx, res.Manifest); err != nil {
		t.Fatalf("valid pack reset failed restore drill: %v", err)
	}
	for _, mutation := range []string{
		`UPDATE offline_pack SET rev_backup = 1`,
		`UPDATE offline_pack SET rev_backup = 2, manifest_json = 'corrupted'`,
	} {
		if _, err := restored.catalogW.ExecContext(ctx, mutation); err != nil {
			t.Fatal(err)
		}
		if _, err := restored.VerifyRestoredAgainstBackup(ctx, res.Manifest); err == nil || !strings.Contains(err.Error(), "offline_pack row checksum") {
			t.Fatalf("drill missed pack corruption after %s: %v", mutation, err)
		}
	}
}
