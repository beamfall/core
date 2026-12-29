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

// METAPARITY-7 (ADR-0068 §A): the three suppression scopes must be
// independently resettable, and each must carry the provenance the operator
// surface renders beside its own reset control.

// TestSuppressionScopesAreIndependent is the core contract: suppressing all
// three scopes and resetting ONE leaves both siblings suppressed. Resetting the
// candidate scope in particular must not un-suppress the whole record, and
// resetting the record must not restore an individually-ignored candidate.
func TestSuppressionScopesAreIndependent(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	listed, err := st.UnmatchedSuppressions(ctx, "urec-1")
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
	t.Parallel()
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
	t.Parallel()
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

// TestFileSuppressionMustNameItsRecord is CORE-3511 gap 1: a file suppression
// with no record cannot be routed to its Library's plane, so it is refused
// rather than written to the shared catalog, and a reset is confined to the
// record it names.
func TestFileSuppressionMustNameItsRecord(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)
	queueSuppressionRecord(t, st, "urec-1")
	if err := st.SuppressUnmatched(ctx, UnmatchedSuppression{
		Scope: SuppressionScopeFile, Key: "sha256:file-1", SourceHandle: "/media/one.mkv",
	}); err == nil {
		t.Fatal("SuppressUnmatched accepted a file suppression with no record")
	}
	if n := identificationRowCount(t, st.catalogR, `SELECT COUNT(*) FROM unmatched_suppression`); n != 0 {
		t.Fatalf("catalog unmatched_suppression rows = %d after a refused write, want 0", n)
	}
	if err := st.SuppressUnmatched(ctx, UnmatchedSuppression{
		Scope: SuppressionScopeFile, Key: "sha256:file-1", RecordID: "urec-1",
	}); err != nil {
		t.Fatalf("SuppressUnmatched(file): %v", err)
	}
	if removed, err := st.ResetUnmatchedSuppression(ctx, SuppressionScopeFile, "sha256:file-1", ""); err != nil || removed {
		t.Fatalf("record-less reset = %v, %v; want it to reach only legacy rows", removed, err)
	}
	if removed, err := st.ResetUnmatchedSuppression(ctx, SuppressionScopeFile, "sha256:file-1", "urec-missing"); !errors.Is(err, ErrUnmatchedRecordNotFound) || removed {
		t.Fatalf("reset for an unknown record = %v, %v; want ErrUnmatchedRecordNotFound", removed, err)
	}
	if removed, err := st.ResetUnmatchedSuppression(ctx, SuppressionScopeFile, "sha256:file-1", "urec-1"); err != nil || !removed {
		t.Fatalf("reset for its record = %v, %v; want a removal", removed, err)
	}
}

// TestResetLiftsLegacyRecordlessSuppression keeps catalog rows written before
// suppressions were plane-routed resettable from any record naming that key.
func TestResetLiftsLegacyRecordlessSuppression(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)
	queueSuppressionRecord(t, st, "urec-1")
	if _, err := st.catalogW.ExecContext(ctx, `INSERT INTO unmatched_suppression(scope, scope_key, source_handle, created_at_ms) VALUES (?, ?, '', 1)`,
		SuppressionScopeFile, "sha256:legacy"); err != nil {
		t.Fatalf("seed legacy row: %v", err)
	}
	if removed, err := st.ResetUnmatchedSuppression(ctx, SuppressionScopeFile, "sha256:legacy", "urec-1"); err != nil || !removed {
		t.Fatalf("legacy reset = %v, %v; want a removal", removed, err)
	}
	if _, err := st.catalogW.ExecContext(ctx, `INSERT INTO unmatched_suppression(scope, scope_key, source_handle, created_at_ms) VALUES (?, ?, '', 1)`,
		SuppressionScopeFile, "sha256:legacy"); err != nil {
		t.Fatalf("reseed legacy row: %v", err)
	}
	if removed, err := st.ResetUnmatchedSuppression(ctx, SuppressionScopeFile, "sha256:legacy", ""); err != nil || !removed {
		t.Fatalf("record-less legacy reset = %v, %v; want a removal", removed, err)
	}
}
