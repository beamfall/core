package store

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// pinEncryptedArtworkWithDeferredAudit pins artwork on an unsealed Encrypted
// Library's Media while the activity log refuses the append, so the audit row
// stays in the plane's outbox. It returns the pin's operation ID.
func pinEncryptedArtworkWithDeferredAudit(t *testing.T, st *Store, media Media) string {
	t.Helper()
	ctx := context.Background()
	if _, err := st.eventsW.ExecContext(ctx, `
		CREATE TEMP TRIGGER fail_artwork_pin_activity
		BEFORE INSERT ON activity_entry
		WHEN NEW.action = 'artwork.pin'
		BEGIN
		  SELECT RAISE(ABORT, 'injected artwork activity failure');
		END`); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}
	if err := st.ApplyArtworkCandidate(ctx, ArtworkCandidateApply{
		WriteFilter: revealedAll,
		MediaID:     media.ID,
		Slot:        "poster",
		SourceURL:   "upload://poster",
		Activity: ActivityEntry{
			OccurredAt: time.Unix(100, 0).UTC(),
			Action:     ActivityArtworkPin,
			TargetType: "media",
			TargetID:   string(media.ID),
			LibraryID:  media.LibraryID,
		},
		WithPublication: stagedPublication(func() (func() error, error) { return func() error { return nil }, nil }),
	}); err != nil {
		t.Fatalf("ApplyArtworkCandidate: %v", err)
	}
	if _, err := st.eventsW.ExecContext(ctx, `DROP TRIGGER fail_artwork_pin_activity`); err != nil {
		t.Fatal(err)
	}
	db := st.encryptedDBs[media.LibraryID]
	var key string
	if err := db.reader.QueryRowContext(ctx, `SELECT outbox_key FROM activity_outbox`).Scan(&key); err != nil {
		t.Fatalf("private outbox row: %v", err)
	}
	return key[len(artworkPinAuditOutboxPrefix):]
}

// purgeAndCountPinAudit purges the trashed Encrypted Library, reads activity
// so the shared outbox publishes, and counts the pin's audit entries.
func purgeAndCountPinAudit(t *testing.T, st *Store, id LibraryID, operationID string) int {
	t.Helper()
	ctx := context.Background()
	if err := st.DeleteLibrary(ctx, id); err != nil {
		t.Fatalf("DeleteLibrary: %v", err)
	}
	eraser := &fakeKeyEraser{}
	st.SetEncryptedLibraryKeyEraser(eraser)
	if _, err := st.PurgeLibrary(ctx, id); err != nil {
		t.Fatalf("PurgeLibrary: %v", err)
	}
	assertEncryptedLibraryFilesGone(t, st, id)
	if eraser.callCount() != 1 {
		t.Fatalf("key eraser calls = %d, want 1", eraser.callCount())
	}
	if _, err := st.ActivityEntries(ctx, ActivityQuery{Filter: revealedAll}); err != nil {
		t.Fatal(err)
	}
	var entries int
	if err := st.eventsR.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM activity_entry
		WHERE operation_id = ? AND action = 'artwork.pin' AND library_id = ? AND target_id = ''`,
		operationID, id).Scan(&entries); err != nil {
		t.Fatal(err)
	}
	var pending int
	if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM activity_outbox`).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	if pending != 0 {
		t.Fatalf("shared outbox rows after the activity read = %d, want 0", pending)
	}
	return entries
}

// TestEncryptedLibrarySealedPurgeKeepsDeferredPinAudit covers CORE-3792: a
// pin's audit row still in the private outbox at seal is not lost when the
// sealed Library is destroyed and its key erased.
func TestEncryptedLibrarySealedPurgeKeepsDeferredPinAudit(t *testing.T) {
	ctx := context.Background()
	st, media := seededEncryptedMedia(t, "sealed-pin")
	t.Cleanup(func() { _ = st.Close() })
	operationID := pinEncryptedArtworkWithDeferredAudit(t, st, media)
	if err := st.SealEncryptedLibraryDB(ctx, media.LibraryID, copyEncryptedLibraryDBCipher{}); err != nil {
		t.Fatalf("SealEncryptedLibraryDB: %v", err)
	}
	if got := purgeAndCountPinAudit(t, st, media.LibraryID, operationID); got != 1 {
		t.Fatalf("pin audit entries after sealed purge = %d, want 1", got)
	}
}

// TestEncryptedLibraryUnsealedPurgeKeepsDeferredPinAudit covers the purge of
// an unsealed Encrypted Library: its pending audit rows move to the shared
// outbox in the purge commit, before the private database is removed.
func TestEncryptedLibraryUnsealedPurgeKeepsDeferredPinAudit(t *testing.T) {
	st, media := seededEncryptedMedia(t, "unsealed-pin")
	t.Cleanup(func() { _ = st.Close() })
	operationID := pinEncryptedArtworkWithDeferredAudit(t, st, media)
	if got := purgeAndCountPinAudit(t, st, media.LibraryID, operationID); got != 1 {
		t.Fatalf("pin audit entries after unsealed purge = %d, want 1", got)
	}
}

// TestActivityReadQuarantinesAMalformedOutboxRow pins that one outbox row that
// will not decode or validate is set aside, and activity reads still succeed
// and publish the healthy rows (CORE-3791).
func TestActivityReadQuarantinesAMalformedOutboxRow(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := Open(ctx, migratedDataDir(t), Options{SeedDevelopmentData: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	good, err := json.Marshal(ActivityEntry{OperationID: "op-good", OccurredAt: time.Unix(100, 0).UTC(), Action: "artwork.pin"})
	if err != nil {
		t.Fatal(err)
	}
	for key, raw := range map[string]string{
		"bad-json":    `{not json`,
		"bad-invalid": `{"Action":"","OperationID":"op-bad"}`,
		"good":        string(good),
	} {
		if _, err := st.catalogW.ExecContext(ctx, `INSERT INTO activity_outbox(outbox_key, activity) VALUES (?, ?)`, key, raw); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := st.ActivityEntries(ctx, ActivityQuery{Filter: LibraryFilter{Revealed: true, AllLibraries: true}})
	if err != nil {
		t.Fatalf("ActivityEntries with a malformed outbox row: %v", err)
	}
	published := 0
	for _, entry := range entries {
		if entry.OperationID == "op-good" {
			published++
		}
	}
	if published != 1 {
		t.Fatalf("healthy outbox row published %d times in %+v", published, entries)
	}
	var left int
	if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM activity_outbox WHERE outbox_key LIKE 'poisoned:%'`).Scan(&left); err != nil || left != 2 {
		t.Fatalf("poisoned rows = %d, %v; want 2", left, err)
	}
}
