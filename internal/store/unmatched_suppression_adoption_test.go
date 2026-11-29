package store

import (
	"strings"
	"testing"
	"time"
)

func TestLegacyEncryptedFileSuppressionAdoption(t *testing.T) {
	ctx := t.Context()
	dir := migratedDataDir(t)
	options := Options{SeedDevelopmentData: true, EnableEncryptedLibraryDBLifecycle: true}
	open := func() *Store {
		t.Helper()
		st, err := Open(ctx, dir, options)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		return st
	}
	st := open()
	const source = "/encrypted/refusal/legacy"
	const fingerprint = "sha256:legacy-encrypted"
	const actor ProfileID = "profile-legacy"
	cipher := copyEncryptedLibraryDBCipher{}
	library, err := st.CreateLibrary(ctx, "Protected Library", false, "demo", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	libraryID := library.ID
	if err := st.SetLibraryBacking(ctx, libraryID, false, true); err != nil {
		t.Fatal(err)
	}
	if err := st.UnsealEncryptedLibraryDB(ctx, libraryID, cipher); err != nil {
		t.Fatal(err)
	}
	recordID, err := st.QueueUnmatchedRecord(ctx, UnmatchedRecord{
		LibraryID: libraryID, Origin: UnmatchedOriginScan, SourceHandle: source,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SealEncryptedLibraryDB(ctx, libraryID, cipher); err != nil {
		t.Fatal(err)
	}
	if _, err := st.catalogW.ExecContext(ctx, `
		INSERT INTO unmatched_suppression(scope, scope_key, source_handle, actor_profile_id, created_at_ms)
		VALUES (?, ?, ?, ?, 1234)
	`, SuppressionScopeFile, fingerprint, source, actor); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = open()
	all := LibraryFilter{AllLibraries: true, Revealed: true}
	assertHidden := func(filter LibraryFilter) {
		t.Helper()
		for _, id := range []string{"", recordID} {
			if rows, err := st.UnmatchedSuppressions(ctx, id, filter); err != nil || len(rows) != 0 {
				t.Fatalf("hidden suppressions (%q) = %#v, %v", id, rows, err)
			}
		}
	}
	assertHidden(all)
	page, err := st.LibraryHealthIssues(ctx, all, "demo", "", "", IssueScanRefusal, 10, 0)
	if err != nil || len(page.Items) != 0 || page.Counts[IssueScanRefusal] != 0 {
		t.Fatalf("sealed refusal page = %#v, %v; want zero issues", page, err)
	}
	if active, err := st.UnmatchedSuppressed(ctx, SuppressionScopeFile, fingerprint); err != nil || !active {
		t.Fatalf("sealed legacy matching = %v, %v; want active", active, err)
	}
	if err := st.UnsealEncryptedLibraryDB(ctx, libraryID, cipher); err != nil {
		t.Fatal(err)
	}
	// Interrupt the move after the protected commit and before catalog cleanup.
	if _, err := st.catalogW.ExecContext(ctx, `
		CREATE TRIGGER fail_legacy_adoption_delete BEFORE DELETE ON unmatched_suppression
		WHEN OLD.record_id IS NULL
		BEGIN SELECT RAISE(ABORT, 'legacy adoption interrupted'); END
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UnmatchedSuppressions(ctx, recordID, all); err == nil || !strings.Contains(err.Error(), "legacy adoption interrupted") {
		t.Fatalf("interrupted adoption error = %v", err)
	}
	private := st.encryptedDBs[libraryID].reader
	if n := identificationRowCount(t, private, `SELECT COUNT(*) FROM unmatched_suppression WHERE record_id = ?`, recordID); n != 1 {
		t.Fatalf("protected copies after interruption = %d, want 1", n)
	}
	if n := identificationRowCount(t, st.catalogR, `SELECT COUNT(*) FROM unmatched_suppression WHERE scope_key = ? AND record_id IS NULL`, fingerprint); n != 1 {
		t.Fatalf("legacy copies after interruption = %d, want 1", n)
	}

	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = open()
	assertHidden(all)
	if _, err := st.catalogW.ExecContext(ctx, `DROP TRIGGER fail_legacy_adoption_delete`); err != nil {
		t.Fatal(err)
	}
	if err := st.RepairEncryptedLibraryDBQuarantine(ctx, libraryID, cipher); err != nil {
		t.Fatal(err)
	}
	if err := st.UnsealEncryptedLibraryDB(ctx, libraryID, cipher); err != nil {
		t.Fatal(err)
	}
	assertHidden(LibraryFilter{AllowedIDs: []LibraryID{"library-archive"}, Revealed: true})
	granted := LibraryFilter{AllowedIDs: []LibraryID{libraryID}, Revealed: true}
	rows, err := st.UnmatchedSuppressions(ctx, recordID, granted)
	if err != nil || len(rows) != 1 || rows[0].RecordID != recordID || rows[0].Key != fingerprint ||
		rows[0].SourceHandle != source || rows[0].ActorProfileID != actor || !rows[0].CreatedAt.Equal(time.UnixMilli(1234)) {
		t.Fatalf("adopted suppression = %#v, %v", rows, err)
	}
	if n := identificationRowCount(t, st.catalogR, `SELECT COUNT(*) FROM unmatched_suppression WHERE scope_key = ?`, fingerprint); n != 0 {
		t.Fatalf("catalog copies after retry = %d, want 0", n)
	}
	if removed, err := st.ResetUnmatchedSuppression(ctx, SuppressionScopeFile, fingerprint, recordID); err != nil || !removed {
		t.Fatalf("reset adopted suppression = %v, %v", removed, err)
	}
	if active, err := st.UnmatchedSuppressed(ctx, SuppressionScopeFile, fingerprint); err != nil || active {
		t.Fatalf("matching after reset = %v, %v; want inactive", active, err)
	}
}

func TestLegacyPlaintextFileSuppressionAdoption(t *testing.T) {
	ctx := t.Context()
	st := openSeeded(t)
	const libraryID LibraryID = "library-local"
	const source = "/plaintext/refusal/legacy"
	const fingerprint = "sha256:legacy-plaintext"
	recordID, err := st.QueueUnmatchedRecord(ctx, UnmatchedRecord{
		LibraryID: libraryID, Origin: UnmatchedOriginScan, SourceHandle: source,
	})
	if err != nil {
		t.Fatal(err)
	}
	if resolved, err := st.ResolveUnmatchedRecord(ctx, recordID, "", time.Now()); err != nil || !resolved {
		t.Fatalf("resolve owning record = %v, %v", resolved, err)
	}
	if _, err := st.catalogW.ExecContext(ctx, `
		INSERT INTO unmatched_suppression(scope, scope_key, source_handle, actor_profile_id, created_at_ms)
		VALUES (?, ?, ?, 'profile-legacy', 1234)
	`, SuppressionScopeFile, fingerprint, source); err != nil {
		t.Fatal(err)
	}
	granted := LibraryFilter{AllowedIDs: []LibraryID{libraryID}}
	for _, id := range []string{"", recordID} {
		rows, err := st.UnmatchedSuppressions(ctx, id, granted)
		if err != nil || len(rows) != 1 || rows[0].RecordID != recordID || rows[0].SourceHandle != source ||
			rows[0].ActorProfileID != "profile-legacy" {
			t.Fatalf("plaintext suppressions (%q) = %#v, %v", id, rows, err)
		}
	}
	if n := identificationRowCount(t, st.catalogR, `SELECT COUNT(*) FROM unmatched_suppression WHERE scope_key = ? AND record_id = ?`, fingerprint, recordID); n != 1 {
		t.Fatalf("owned catalog copies = %d, want 1", n)
	}
}
