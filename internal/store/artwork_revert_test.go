package store

import (
	"errors"
	"testing"
	"time"
)

func artworkRevertID(t *testing.T, st *Store, id MediaID, owner LibraryID) string {
	t.Helper()
	var revert string
	writeScopeOK(t, st.WithArtworkSelection(t.Context(), id, owner, "poster", func(sel ArtworkSlotSelection) error {
		revert = sel.Revert
		return nil
	}))
	return revert
}

// A revert the commit refuses must not leave a durable identity: recovery
// replays a revert journal only when the catalog holds the identity it names.
func TestArtworkRevertIdentityCommitsWithTheClear(t *testing.T) {
	ctx := t.Context()
	st, _ := seededEncryptedMedia(t, "revert-identity")
	t.Cleanup(func() { _ = st.Close() })
	target := Media{ID: "media-archive", LibraryID: "library-archive"}
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	deadline := now.Add(time.Minute)
	st.now = func() time.Time { return now }
	execWriteScopeSQL(t, st, `UPDATE auth_session SET expires_at_ms = ? WHERE id = ?`,
		timeToMillis(deadline), "session-manager")
	filter := LibraryFilter{AllLibraries: true, Revealed: true}.
		WithWriteScope("profile-default", "session-manager", LibraryWriteManager)
	writeScopeOK(t, st.SetSessionRevealed(ctx, "session-manager", true))
	journal := func(id string) func() (string, error) { return func() (string, error) { return id, nil } }

	st.libraryWriteCommitHook = func() { now = deadline }
	if _, err := st.RevertArtworkFieldLock(ctx, target.ID, "poster", filter, journal("refused")); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("revert error = %v, want session expiry at commit", err)
	}
	if got := artworkRevertID(t, st, target.ID, target.LibraryID); got != "" {
		t.Fatalf("refused revert left identity %q", got)
	}
	st.libraryWriteCommitHook = nil
	now = deadline.Add(-30 * time.Second)
	if _, err := st.RevertArtworkFieldLock(ctx, target.ID, "poster", filter, journal("committed")); err != nil {
		t.Fatal(err)
	}
	if got := artworkRevertID(t, st, target.ID, target.LibraryID); got != "committed" {
		t.Fatalf("committed revert identity = %q, want committed", got)
	}
}

// The plaintext decision reads the Library's flag under the writer. A Media
// still on the shared plane after its Library became encrypted gets no
// plaintext journal.
func TestArtworkRevertSkipsJournalAfterBackingFlip(t *testing.T) {
	ctx := t.Context()
	st, _ := seededEncryptedMedia(t, "revert-flip")
	t.Cleanup(func() { _ = st.Close() })
	target := Media{ID: "media-archive", LibraryID: "library-archive"}
	execWriteScopeSQL(t, st, `UPDATE library SET encrypted = 1 WHERE id = ?`, target.LibraryID)
	journaled := false
	_, err := st.RevertArtworkFieldLock(ctx, target.ID, "poster", LibraryFilter{AllLibraries: true, Revealed: true}, func() (string, error) {
		journaled = true
		return "flipped", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if journaled {
		t.Fatal("revert journaled a plaintext file operation for an encrypted Library")
	}
}

// An apply whose bound scope is already revoked must not reach its file
// callback, even without a publication guard: the callback writes files.
func TestArtworkUploadRefusedScopeStagesNothing(t *testing.T) {
	ctx := t.Context()
	st, _ := seededEncryptedMedia(t, "upload-revoked")
	t.Cleanup(func() { _ = st.Close() })
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	st.now = func() time.Time { return now }
	execWriteScopeSQL(t, st, `UPDATE auth_session SET expires_at_ms = ? WHERE id = ?`,
		timeToMillis(now.Add(-time.Minute)), "session-manager")
	filter := LibraryFilter{AllLibraries: true, Revealed: true}.
		WithWriteScope("profile-default", "session-manager", LibraryWriteManager)
	staged := false
	err := st.ApplyArtworkCandidate(ctx, ArtworkCandidateApply{
		WriteFilter: filter,
		MediaID:     "media-archive",
		Slot:        "poster",
		SourceURL:   "beamfall-upload://sha256/revoked",
		Activity:    ActivityEntry{OccurredAt: now, LibraryID: "library-archive"},
		ApplyArtwork: func() (func() error, error) {
			staged = true
			return func() error { return nil }, nil
		},
	})
	if err == nil {
		t.Fatal("upload under a revoked scope succeeded")
	}
	if staged {
		t.Fatalf("upload under a revoked scope staged artwork (err %v)", err)
	}
}
