package store

import (
	"context"
	"errors"
	"testing"
)

// queueSuppressionRecord queues the Unmatched Record a record-bearing
// suppression names: SuppressUnmatched refuses a record no plane holds.
func queueSuppressionRecord(t *testing.T, st *Store, id string) {
	t.Helper()
	if _, err := st.QueueUnmatchedRecord(context.Background(), UnmatchedRecord{
		ID: id, Origin: UnmatchedOriginScan, SourceHandle: "/media/one.mkv",
	}); err != nil {
		t.Fatalf("QueueUnmatchedRecord(%s): %v", id, err)
	}
}

func TestFileSuppressionChecksEveryFileOnTheOwningPlane(t *testing.T) {
	ctx := t.Context()
	st, anchor := seededEncryptedMedia(t, "suppression-1")
	t.Cleanup(func() { _ = st.Close() })
	first := encryptedImport(anchor.LibraryID, "sha256:suppression-1", "/enc/suppression-1.mkv")
	second := encryptedImport(anchor.LibraryID, "sha256:suppression-2", "/enc/suppression-2.mkv")
	media, _, err := st.ImportMediaFileParts(ctx, []ImportMediaFilePart{{File: first, SourceOrdinal: 1}, {File: second, SourceOrdinal: 2}})
	if err != nil {
		t.Fatal(err)
	}
	version := encryptedImport(anchor.LibraryID, "sha256:suppression-3", "/enc/suppression-3.mkv")
	if _, err := st.ImportMediaFileVersion(ctx, MediaVersionImport{MediaID: media.ID, File: version, Label: "Alternate"}); err != nil {
		t.Fatal(err)
	}
	files := []ImportMediaFile{first, second, version}
	for _, file := range files {
		if _, err := st.catalogW.ExecContext(ctx, `
			INSERT INTO unmatched_suppression(scope, scope_key, created_at_ms) VALUES (?, ?, 1)
		`, SuppressionScopeFile, file.ContentFingerprint); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.QueueUnmatched(ctx, UnmatchedItem{MediaID: media.ID, PluginID: "plugin", ScraperID: "scraper"}); err != nil {
		t.Fatal(err)
	}
	assertQueued := func(want bool) {
		t.Helper()
		if got, err := st.IsUnmatched(ctx, media.ID); err != nil || got != want {
			t.Fatalf("IsUnmatched = %v, %v, want %v", got, err, want)
		}
	}
	assertQueued(true)
	recordID, err := st.QueueUnmatchedRecord(ctx, UnmatchedRecord{Origin: UnmatchedOriginScan, LibraryID: media.LibraryID, MediaID: media.ID})
	if err != nil {
		t.Fatal(err)
	}
	for i, file := range files {
		if err := st.SuppressUnmatched(ctx, UnmatchedSuppression{
			Scope: SuppressionScopeFile, Key: file.ContentFingerprint, RecordID: recordID,
		}); err != nil {
			t.Fatal(err)
		}
		assertQueued(i < len(files)-1)
	}
	if err := st.SealEncryptedLibraryDB(ctx, media.LibraryID, copyEncryptedLibraryDBCipher{}); err != nil {
		t.Fatal(err)
	}
	assertQueued(false)
	if err := st.UnsealEncryptedLibraryDB(ctx, media.LibraryID, copyEncryptedLibraryDBCipher{}); err != nil {
		t.Fatal(err)
	}
	assertQueued(false)
}

// METAPARITY-7 (ADR-0068 §A): the three suppression scopes must be
// independently resettable, and each must carry the provenance the operator
// surface renders beside its own reset control.

// TestSuppressionScopesAreIndependent is the core contract: suppressing all
// three scopes and resetting ONE leaves both siblings suppressed. Resetting the
// candidate scope in particular must not un-suppress the whole record, and
// resetting the record must not restore an individually-ignored candidate.
func TestSuppressionScopesAreIndependent(t *testing.T) {
	ctx := context.Background()
	st := openSeeded(t)
	queueSuppressionRecord(t, st, "urec-1")
	candidateKey := CandidateSuppressionKey("urec-1", "cand-9")
	all := []struct{ scope, key string }{
		{SuppressionScopeSourceRecord, "urec-1"},
		{SuppressionScopeFile, "sha256:file-1"},
		{SuppressionScopeCandidate, candidateKey},
	}
	for _, target := range all {
		if err := st.SuppressUnmatched(ctx, UnmatchedSuppression{
			Scope: target.scope, Key: target.key, RecordID: "urec-1", SourceHandle: "/media/one.mkv",
		}); err != nil {
			t.Fatalf("SuppressUnmatched(%s): %v", target.scope, err)
		}
	}

	for _, reset := range all {
		removed, err := st.ResetUnmatchedSuppression(ctx, reset.scope, reset.key, "urec-1")
		if err != nil || !removed {
			t.Fatalf("ResetUnmatchedSuppression(%s) = %v, %v; want a removal", reset.scope, removed, err)
		}
		for _, other := range all {
			suppressed, err := st.UnmatchedSuppressed(ctx, other.scope, other.key)
			if err != nil {
				t.Fatalf("UnmatchedSuppressed(%s): %v", other.scope, err)
			}
			want := other != reset
			if suppressed != want {
				t.Fatalf("after resetting %s, %s suppressed = %v, want %v", reset.scope, other.scope, suppressed, want)
			}
		}
		// Restore for the next iteration so each reset is tested against a
		// fully-suppressed sibling set.
		if err := st.SuppressUnmatched(ctx, UnmatchedSuppression{
			Scope: reset.scope, Key: reset.key, RecordID: "urec-1",
		}); err != nil {
			t.Fatalf("re-suppress %s: %v", reset.scope, err)
		}
	}
}

// TestCandidateSuppressionIsPerRecord keeps an ignored suggestion scoped to the
// one record it was wrong for: the same candidate stays eligible everywhere else.
func TestCandidateSuppressionIsPerRecord(t *testing.T) {
	ctx := context.Background()
	st := openSeeded(t)
	queueSuppressionRecord(t, st, "urec-1")
	if err := st.SuppressUnmatched(ctx, UnmatchedSuppression{
		Scope:    SuppressionScopeCandidate,
		Key:      CandidateSuppressionKey("urec-1", "cand-9"),
		RecordID: "urec-1",
	}); err != nil {
		t.Fatalf("SuppressUnmatched: %v", err)
	}
	other, err := st.UnmatchedSuppressed(ctx, SuppressionScopeCandidate,
		CandidateSuppressionKey("urec-2", "cand-9"))
	if err != nil {
		t.Fatalf("UnmatchedSuppressed: %v", err)
	}
	if other {
		t.Fatal("suppressing a candidate for one record suppressed it for another record")
	}
}

// TestSuppressUnmatchedIsIdempotent covers the mockup's atomic-retry state: a
// retried suppression refreshes provenance instead of creating a second row, so
// a reset can never leave a duplicate behind.
func TestSuppressUnmatchedIsIdempotent(t *testing.T) {
	ctx := context.Background()
	st := openSeeded(t)
	queueSuppressionRecord(t, st, "urec-1")
	for i := 0; i < 2; i++ {
		if err := st.SuppressUnmatched(ctx, UnmatchedSuppression{
			Scope: SuppressionScopeSourceRecord, Key: "urec-1",
			RecordID: "urec-1", SourceHandle: "/media/one.mkv", ActorProfileID: "profile-adult",
		}); err != nil {
			t.Fatalf("SuppressUnmatched #%d: %v", i, err)
		}
	}
	listed, err := st.UnmatchedSuppressions(ctx, "urec-1", LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatalf("UnmatchedSuppressions: %v", err)
	}
	if len(listed) != 1 {
		t.Fatalf("suppressions = %d, want 1 after a retry", len(listed))
	}
	got := listed[0]
	if got.SourceHandle != "/media/one.mkv" || got.ActorProfileID != "profile-adult" || got.CreatedAt.IsZero() {
		t.Fatalf("provenance = %#v, want actor, handle, and time", got)
	}
	removed, err := st.ResetUnmatchedSuppression(ctx, SuppressionScopeSourceRecord, "urec-1", "urec-1")
	if err != nil || !removed {
		t.Fatalf("reset = %v, %v; want a single removal", removed, err)
	}
	if removed, err = st.ResetUnmatchedSuppression(ctx, SuppressionScopeSourceRecord, "urec-1", "urec-1"); err != nil || removed {
		t.Fatalf("second reset = %v, %v; want no-op", removed, err)
	}
}

// TestSuppressUnmatchedRejectsUnknownScope keeps a typo from creating a
// suppression nothing knows how to reset.
func TestSuppressUnmatchedRejectsUnknownScope(t *testing.T) {
	ctx := context.Background()
	st := openSeeded(t)
	queueSuppressionRecord(t, st, "urec-1")
	if err := st.SuppressUnmatched(ctx, UnmatchedSuppression{Scope: "everything", Key: "urec-1"}); err == nil {
		t.Fatal("SuppressUnmatched accepted an unknown scope")
	}
	if err := st.SuppressUnmatched(ctx, UnmatchedSuppression{Scope: SuppressionScopeFile}); err == nil {
		t.Fatal("SuppressUnmatched accepted an empty key")
	}
}

// TestSuppressUnmatchedRefusesUnknownRecord keeps a suppression that names a
// record no readable plane holds (unknown, or on a sealed Encrypted Library
// plane) out of the shared catalog instead of writing it there.
func TestSuppressUnmatchedRefusesUnknownRecord(t *testing.T) {
	ctx := context.Background()
	st := openSeeded(t)
	err := st.SuppressUnmatched(ctx, UnmatchedSuppression{
		Scope: SuppressionScopeSourceRecord, Key: "urec-missing", RecordID: "urec-missing",
		SourceHandle: "/media/secret.mkv",
	})
	if !errors.Is(err, ErrUnmatchedRecordNotFound) {
		t.Fatalf("SuppressUnmatched(unknown record) = %v, want ErrUnmatchedRecordNotFound", err)
	}
	if suppressed, err := st.UnmatchedSuppressed(ctx, SuppressionScopeSourceRecord, "urec-missing"); err != nil || suppressed {
		t.Fatalf("UnmatchedSuppressed = %v, %v; want no row written", suppressed, err)
	}
}

func TestLegacyFileSuppressionStaysUnowned(t *testing.T) {
	ctx := t.Context()
	dir := migratedDataDir(t)
	open := func() *Store {
		t.Helper()
		st, err := Open(ctx, dir, Options{SeedDevelopmentData: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		return st
	}
	st := open()
	const id = "urec-legacy-path"
	const key = "sha256:legacy"
	const handle = "/media/one.mkv"
	queueSuppressionRecord(t, st, id)
	if _, err := st.catalogW.ExecContext(ctx, `
		INSERT INTO unmatched_suppression(scope, scope_key, source_handle, actor_profile_id, created_at_ms)
		VALUES (?, ?, ?, 'profile-legacy', 1234)
	`, SuppressionScopeFile, key, handle); err != nil {
		t.Fatal(err)
	}

	all := LibraryFilter{AllLibraries: true}
	assertLegacy := func() {
		t.Helper()
		if active, err := st.UnmatchedSuppressed(ctx, SuppressionScopeFile, key); err != nil || !active {
			t.Fatalf("legacy matching = %v, %v; want true", active, err)
		}
		var rows int
		err := st.catalogR.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM unmatched_suppression
			WHERE scope = ? AND scope_key = ? AND record_id IS NULL
			AND source_handle = ? AND actor_profile_id = 'profile-legacy' AND created_at_ms = 1234
		`, SuppressionScopeFile, key, handle).Scan(&rows)
		if err != nil || rows != 1 {
			t.Fatalf("unchanged legacy rows = %d, %v; want one", rows, err)
		}
	}
	assertHidden := func() {
		t.Helper()
		for _, recordID := range []string{"", id} {
			if rows, err := st.UnmatchedSuppressions(ctx, recordID, all); err != nil || len(rows) != 0 {
				t.Fatalf("suppressions for %q = %#v, %v; want empty", recordID, rows, err)
			}
		}
	}
	assertHidden()
	if removed, err := st.ResetUnmatchedSuppression(ctx, SuppressionScopeFile, key, id); err != nil || removed {
		t.Fatalf("record reset of legacy row = %v, %v; want false", removed, err)
	}
	if removed, err := st.ResetUnmatchedSuppression(ctx, SuppressionScopeFile, key, ""); !errors.Is(err, ErrUnmatchedRecordNotFound) || removed {
		t.Fatalf("recordless reset = %v, %v; want record not found", removed, err)
	}
	if err := st.SuppressUnmatched(ctx, UnmatchedSuppression{Scope: SuppressionScopeFile, Key: key}); !errors.Is(err, ErrUnmatchedRecordNotFound) {
		t.Fatalf("recordless suppression error = %v; want record not found", err)
	}
	assertLegacy()

	for range 2 {
		if err := st.SuppressUnmatched(ctx, UnmatchedSuppression{
			Scope: SuppressionScopeFile, Key: key, RecordID: id, SourceHandle: handle, ActorProfileID: "profile-new",
		}); err != nil {
			t.Fatal(err)
		}
	}
	if rows, err := st.UnmatchedSuppressions(ctx, id, all); err != nil || len(rows) != 1 || rows[0].ActorProfileID != "profile-new" {
		t.Fatalf("owned suppression = %#v, %v; want one with the new actor", rows, err)
	}
	assertLegacy()
	if removed, err := st.ResetUnmatchedSuppression(ctx, SuppressionScopeFile, key, id); err != nil || !removed {
		t.Fatalf("owned reset = %v, %v; want true", removed, err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = open()
	assertHidden()
	assertLegacy()
}
