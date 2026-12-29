package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

// TestFixMatchCommitsAuditOnceOnOwnPlane: a Fix Match commits the metadata,
// the match pin, the Unmatched-queue resolution and one immutable fix-match
// revision together on the Media's own plane; concurrent replays of the same
// request commit exactly one audit row; an encrypted Media's audit and pin stay
// on its private plane and nothing names it in the shared catalog or outbox.
func TestFixMatchCommitsAuditOnceOnOwnPlane(t *testing.T) {
	ctx := t.Context()
	for _, encrypted := range []bool{false, true} {
		var st *Store
		var media Media
		if encrypted {
			st, media = seededEncryptedMedia(t, "fix-match-private")
		} else {
			st, media = seededSharedMedia(t)
		}
		if err := st.QueueUnmatched(ctx, UnmatchedItem{MediaID: media.ID, PluginID: "fixture", ScraperID: "scraper", Confidence: 0.2, Threshold: 0.8}); err != nil {
			t.Fatalf("encrypted=%v QueueUnmatched: %v", encrypted, err)
		}
		title := "Fixed Match Title 91c4"
		commit := FixMatchCommit{
			IdentificationCommit: IdentificationCommit{
				RequestID:  "fix-request-91c4",
				Metadata:   MediaMetadata{Title: &title, ClearLocks: []string{"title"}, ClearOrdinal: true},
				Provenance: MediaMetadataProvenance{PluginID: "fixture", ScraperID: "scraper", CandidateID: "candidate-91c4"},
			},
			Filter: LibraryFilter{AllLibraries: true},
		}
		var wg sync.WaitGroup
		receipts := make([]IdentificationReceipt, 5)
		errs := make([]error, len(receipts))
		for i := range receipts {
			wg.Add(1)
			go func() {
				defer wg.Done()
				receipts[i], errs[i] = st.CommitFixMatch(ctx, media.ID, commit)
			}()
		}
		wg.Wait()
		fresh := 0
		for i, err := range errs {
			if err != nil || receipts[i].Revision != 1 {
				t.Fatalf("encrypted=%v CommitFixMatch %d = %+v, %v", encrypted, i, receipts[i], err)
			}
			if !receipts[i].Replayed {
				fresh++
			}
		}
		if fresh != 1 {
			t.Fatalf("encrypted=%v fresh fix-match commits = %d, want 1", encrypted, fresh)
		}
		revisions, err := st.MediaIdentificationRevisions(ctx, media.ID)
		if err != nil || len(revisions) != 1 || revisions[0].Kind != IdentificationKindFixMatch {
			t.Fatalf("encrypted=%v revisions = %+v, %v", encrypted, revisions, err)
		}
		var audit FixMatchAudit
		if err := json.Unmarshal([]byte(revisions[0].DetailJSON), &audit); err != nil {
			t.Fatalf("encrypted=%v audit detail %q: %v", encrypted, revisions[0].DetailJSON, err)
		}
		if audit.Ordinal != "cleared" || audit.PinnedFiles != 1 || !audit.UnmatchedCleared || len(audit.ClearedLocks) != 1 {
			t.Fatalf("encrypted=%v audit = %+v", encrypted, audit)
		}
		if queued, err := st.IsUnmatched(ctx, media.ID); err != nil || queued {
			t.Fatalf("encrypted=%v IsUnmatched after fix = %v, %v", encrypted, queued, err)
		}
		plane, err := st.catalogPlaneForMediaLocked(ctx, media.ID)
		if err != nil {
			t.Fatal(err)
		}
		var pinned int
		if err := plane.reader.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM media_file WHERE media_id = ? AND match_pinned = 1`, media.ID).Scan(&pinned); err != nil || pinned != 1 {
			t.Fatalf("encrypted=%v pinned files = %d, %v", encrypted, pinned, err)
		}
		// A different request kind with the same ID is a different request.
		if _, err := st.CommitMediaIdentification(ctx, media.ID, commit.IdentificationCommit); !errors.Is(err, ErrIdentificationRequestConflict) {
			t.Fatalf("encrypted=%v identify reusing a fix-match request ID err = %v", encrypted, err)
		}
		if encrypted {
			assertNoSharedIdentificationLeak(t, st, media.ID, title)
		}
		_ = st.Close()
	}
}

// TestFixMatchRefusalCommitsNothing: a Fix Match invisible to the caller's
// filter, or failing validation, leaves metadata, pin, queue and audit as they
// were; the transaction is all-or-nothing.
func TestFixMatchRefusalCommitsNothing(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, media := seededSharedMedia(t)
	defer func() { _ = st.Close() }()
	if err := st.QueueUnmatched(ctx, UnmatchedItem{MediaID: media.ID, PluginID: "fixture", ScraperID: "scraper"}); err != nil {
		t.Fatalf("QueueUnmatched: %v", err)
	}
	title := "Refused Fix Title"
	commit := FixMatchCommit{
		IdentificationCommit: IdentificationCommit{
			Metadata:   MediaMetadata{Title: &title},
			Provenance: MediaMetadataProvenance{PluginID: "fixture", ScraperID: "scraper", CandidateID: "c-refused"},
		},
		Filter: LibraryFilter{AllowedIDs: []LibraryID{"library-other"}},
	}
	if _, err := st.CommitFixMatch(ctx, media.ID, commit); err == nil {
		t.Fatal("Fix Match outside the caller's libraries reported success")
	}
	commit.Filter = LibraryFilter{AllLibraries: true}
	commit.Metadata.ClearLocks = []string{"no-such-field"}
	if _, err := st.CommitFixMatch(ctx, media.ID, commit); err == nil {
		t.Fatal("Fix Match clearing an unknown lock reported success")
	}
	got, err := st.Media(ctx, media.ID, LibraryFilter{AllLibraries: true})
	if err != nil || got.Title == title {
		t.Fatalf("title after refused Fix Match = %q, %v", got.Title, err)
	}
	if queued, err := st.IsUnmatched(ctx, media.ID); err != nil || !queued {
		t.Fatalf("IsUnmatched after refused Fix Match = %v, %v", queued, err)
	}
	var pinned, revisions int
	if err := st.catalogR.QueryRowContext(ctx, `
		SELECT (SELECT COUNT(*) FROM media_file WHERE media_id = ? AND match_pinned = 1),
		       (SELECT COUNT(*) FROM media_identification_revision WHERE media_id = ?)
	`, media.ID, media.ID).Scan(&pinned, &revisions); err != nil || pinned != 0 || revisions != 0 {
		t.Fatalf("pinned=%d revisions=%d after refused Fix Match, %v", pinned, revisions, err)
	}
}

func TestFixMatchTransactionalRelationArtworkAndLocalClearsOnOwnPlane(t *testing.T) {
	ctx := t.Context()
	filter := LibraryFilter{AllLibraries: true, Revealed: true}
	for _, encrypted := range []bool{false, true} {
		t.Run(fmt.Sprintf("encrypted=%v", encrypted), func(t *testing.T) {
			var st *Store
			var media Media
			if encrypted {
				st, media = seededEncryptedMedia(t, "fix-match-plan-plane")
			} else {
				st, media = seededSharedMedia(t)
			}
			defer func() { _ = st.Close() }()

			manualEntity := Entity{ID: EntityID("entity-manual-" + string(media.LibraryID)), LibraryID: media.LibraryID, Kind: "widget", Title: "Manual Holder"}
			keptEntity := Entity{ID: EntityID("entity-kept-" + string(media.LibraryID)), LibraryID: media.LibraryID, Kind: "widget", Title: "Kept Holder"}
			localEntity := Entity{ID: EntityID("entity-local-" + string(media.LibraryID)), LibraryID: media.LibraryID, Kind: "widget", Title: "Local Holder"}
			for _, entity := range []Entity{manualEntity, keptEntity, localEntity} {
				if err := st.UpsertEntity(ctx, entity); err != nil {
					t.Fatal(err)
				}
			}
			for i, e := range []Entity{manualEntity, keptEntity} {
				if _, err := st.SetOperatorMediaRelation(ctx, EntityRelation{
					FromEntityID: e.ID, Name: "member", ToMediaID: media.ID,
				}, Entity{}, filter, ActivityEntry{
					OperationID: fmt.Sprintf("op-rel-%v-%d", encrypted, i),
					ProfileID:   "profile-default",
					OccurredAt:  time.Now(),
				}); err != nil {
					t.Fatal(err)
				}
			}
			localSummary := "Local Sidecar Summary"
			if err := st.ApplyLocalMetadata(ctx, media.ID, LocalMetadata{
				Metadata:       MediaMetadata{Summary: &localSummary},
				Relations:      []EntityRelation{{FromEntityID: localEntity.ID, Name: "cast", ToMediaID: media.ID}},
				OwnedRelations: []WrittenRelation{{Kind: "widget", Name: "cast"}},
				SignatureField: "sidecar-signature",
				Signature:      "sig-1",
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := st.SetMediaFieldLock(ctx, media.ID, ArtworkLockField("poster"), true, filter); err != nil {
				t.Fatal(err)
			}
			if err := st.UpsertArtworkCandidate(ctx, media.ID, "poster", "https://img.example.test/poster.jpg", "demo", "lookup"); err != nil {
				t.Fatal(err)
			}
			if err := st.MarkArtworkCandidateApplied(ctx, ArtworkCandidateID(media.ID, "poster", "https://img.example.test/poster.jpg")); err != nil {
				t.Fatal(err)
			}

			stateBefore, err := st.MediaIdentificationState(ctx, media.ID, filter)
			if err != nil {
				t.Fatal(err)
			}
			relLocks, err := st.MediaRelationLocks(ctx, media.ID, filter)
			if err != nil || len(relLocks) != 3 {
				t.Fatalf("MediaRelationLocks = %+v, %v; want 3", relLocks, err)
			}

			// Stale ExpectState refuses without writing anything.
			newTitle := "New Match Title"
			newSummary := "New Match Summary"
			if _, err := st.CommitFixMatch(ctx, media.ID, FixMatchCommit{
				IdentificationCommit: IdentificationCommit{
					RequestID:       "stale-commit-check-1",
					Metadata:        MediaMetadata{Title: &newTitle, Summary: &newSummary, ClearLocks: []string{ArtworkLockField("poster")}},
					Provenance:      MediaMetadataProvenance{PluginID: "demo", ScraperID: "lookup", CandidateID: "cand-new"},
					ClearLocalLocks: []string{"summary"},
					ExpectState:     "stale-digest",
				},
				Filter:            filter,
				ClearRelations:    []MediaRelationLink{{FromEntityID: manualEntity.ID, Name: "member"}, {FromEntityID: localEntity.ID, Name: "cast"}},
				ClearArtworkSlots: []string{"poster"},
			}); !errors.Is(err, ErrIdentificationStale) {
				t.Fatalf("stale ExpectState err = %v, want ErrIdentificationStale", err)
			}

			// Valid ExpectState clears selected manual/local fields, relations, and artwork atomically.
			receipt, err := st.CommitFixMatch(ctx, media.ID, FixMatchCommit{
				IdentificationCommit: IdentificationCommit{
					RequestID:       "valid-commit-check-1",
					Metadata:        MediaMetadata{Title: &newTitle, Summary: &newSummary, ClearLocks: []string{ArtworkLockField("poster")}},
					Provenance:      MediaMetadataProvenance{PluginID: "demo", ScraperID: "lookup", CandidateID: "cand-new"},
					ClearLocalLocks: []string{"summary"},
					ExpectState:     stateBefore,
				},
				Filter:            filter,
				ClearRelations:    []MediaRelationLink{{FromEntityID: manualEntity.ID, Name: "member"}, {FromEntityID: localEntity.ID, Name: "cast"}},
				ClearArtworkSlots: []string{"poster"},
			})
			if err != nil || receipt.Replayed {
				t.Fatalf("CommitFixMatch = %+v, %v", receipt, err)
			}

			got, err := st.Media(ctx, media.ID, filter)
			if err != nil || got.Title != newTitle || got.Summary != newSummary {
				t.Fatalf("Media after commit = %+v, %v", got, err)
			}
			relLocks, err = st.MediaRelationLocks(ctx, media.ID, filter)
			if err != nil || len(relLocks) != 1 || relLocks[0].FromEntityID != keptEntity.ID {
				t.Fatalf("remaining MediaRelationLocks = %+v, %v; want only keptEntity", relLocks, err)
			}
			candidates, err := st.ArtworkCandidates(ctx, media.ID, "poster", filter)
			if err != nil || len(candidates) != 1 || candidates[0].Applied {
				t.Fatalf("poster candidates after clear = %+v, %v; want applied=false", candidates, err)
			}
			stateAfter, err := st.MediaIdentificationState(ctx, media.ID, filter)
			if err != nil || stateAfter == stateBefore {
				t.Fatalf("MediaIdentificationState did not change after commit (%q == %q, err=%v)", stateAfter, stateBefore, err)
			}
			if encrypted {
				assertNoSharedIdentificationLeak(t, st, media.ID, newTitle)
			}
		})
	}
}

func TestCommitFixMatchEnforces1024ChangeBound(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, media := seededSharedMedia(t)
	defer func() { _ = st.Close() }()
	filter := LibraryFilter{AllLibraries: true, Revealed: true}

	makeFields := func(n int) []MediaField {
		fields := make([]MediaField, n)
		for i := range n {
			fields[i] = MediaField{Name: fmt.Sprintf("f_%04d", i), Type: EntityFieldText, Text: "v"}
		}
		return fields
	}

	// 1024 changes (1 title + 1023 plugin fields) commits without truncation.
	title := "Bound 1024 Title"
	fields1023 := makeFields(MaxIdentificationChanges - 1)
	outboxBefore, err := st.ReadEventOutbox(ctx, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CommitFixMatch(ctx, media.ID, FixMatchCommit{
		IdentificationCommit: IdentificationCommit{
			RequestID:  "bound-1024-ok",
			Metadata:   MediaMetadata{Title: &title},
			Provenance: MediaMetadataProvenance{PluginID: "demo", ScraperID: "lookup", CandidateID: "c1024"},
			Fields:     fields1023,
		},
		Filter: filter,
	}); err != nil {
		t.Fatalf("1024 changes commit failed: %v", err)
	}
	stored, err := st.MediaFields(ctx, media.ID, filter)
	if err != nil || len(stored) != MaxIdentificationChanges-1 {
		t.Fatalf("stored fields = %d, %v; want %d", len(stored), err, MaxIdentificationChanges-1)
	}
	outboxMid, err := st.ReadEventOutbox(ctx, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}

	// 1025 changes (1 title + 1024 plugin fields) fails closed with zero writes, revisions, or events.
	fields1024 := makeFields(MaxIdentificationChanges)
	if _, err := st.CommitFixMatch(ctx, media.ID, FixMatchCommit{
		IdentificationCommit: IdentificationCommit{
			RequestID:  "bound-1025-fail",
			Metadata:   MediaMetadata{Title: &title},
			Provenance: MediaMetadataProvenance{PluginID: "demo", ScraperID: "lookup", CandidateID: "c1025"},
			Fields:     fields1024,
		},
		Filter: filter,
	}); !errors.Is(err, ErrIdentificationTooManyChanges) {
		t.Fatalf("1025 changes err = %v, want ErrIdentificationTooManyChanges", err)
	}
	revs, err := st.MediaIdentificationRevisions(ctx, media.ID)
	if err != nil || len(revs) != 1 || revs[0].RequestID != "bound-1024-ok" {
		t.Fatalf("revisions after 1025 refusal = %+v, %v", revs, err)
	}
	storedAfter, err := st.MediaFields(ctx, media.ID, filter)
	if err != nil || len(storedAfter) != MaxIdentificationChanges-1 {
		t.Fatalf("stored fields changed after 1025 refusal: %d -> %d (%v)", MaxIdentificationChanges-1, len(storedAfter), err)
	}
	outboxAfter, err := st.ReadEventOutbox(ctx, 0, 1000)
	if err != nil || len(outboxAfter) != len(outboxMid) || len(outboxMid) <= len(outboxBefore) {
		t.Fatalf("outbox changed on refused 1025 commit: before=%d mid=%d after=%d, err=%v", len(outboxBefore), len(outboxMid), len(outboxAfter), err)
	}
}

func TestIdentificationReconcilesOwnedExternalIDsAndPreservesUnrelated(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, media := seededSharedMedia(t)
	defer func() { _ = st.Close() }()
	filter := LibraryFilter{AllLibraries: true, Revealed: true}

	// Pre-existing unrelated identifiers (never owned by identification commits).
	if err := st.AddMediaExternalID(ctx, media.ID, "imdb", "tt9999999"); err != nil {
		t.Fatal(err)
	}
	if err := st.AddMediaExternalID(ctx, media.ID, "feed-guid", "opaque-guid-1"); err != nil {
		t.Fatal(err)
	}

	title1 := "Match One"
	if _, err := st.CommitFixMatch(ctx, media.ID, FixMatchCommit{
		IdentificationCommit: IdentificationCommit{
			RequestID:  "ext-reconcile-1",
			Metadata:   MediaMetadata{Title: &title1},
			Provenance: MediaMetadataProvenance{PluginID: "wasm-meta", ScraperID: "custom", CandidateID: "bfscheme:tmdb:10"},
			ExternalIDs: []MediaExternalID{
				{Scheme: "tmdb", Value: "10"},
				{Scheme: "tvdb", Value: "100"},
				{Scheme: "imdb", Value: "tt9999999"}, // already present -> stays unowned
			},
		},
		Filter: filter,
	}); err != nil {
		t.Fatalf("first CommitFixMatch: %v", err)
	}

	// Refresh with same IDs keeps ownership intact.
	if _, err := st.CommitMediaIdentification(ctx, media.ID, IdentificationCommit{
		RequestID:  "ext-reconcile-refresh",
		Metadata:   MediaMetadata{Title: &title1},
		Provenance: MediaMetadataProvenance{PluginID: "wasm-meta", ScraperID: "custom", CandidateID: "bfscheme:tmdb:10"},
		ExternalIDs: []MediaExternalID{
			{Scheme: "tmdb", Value: "10"},
			{Scheme: "tvdb", Value: "100"},
		},
	}); err != nil {
		t.Fatalf("refresh CommitMediaIdentification: %v", err)
	}

	// Correcting match to tmdb=20 (dropping tvdb and omitting imdb) removes tmdb=10 and tvdb=100,
	// attaches tmdb=20, and preserves pre-existing unrelated imdb and feed-guid.
	title2 := "Match Two"
	if _, err := st.CommitFixMatch(ctx, media.ID, FixMatchCommit{
		IdentificationCommit: IdentificationCommit{
			RequestID:  "ext-reconcile-2",
			Metadata:   MediaMetadata{Title: &title2},
			Provenance: MediaMetadataProvenance{PluginID: "wasm-meta", ScraperID: "custom", CandidateID: "bfscheme:tmdb:20"},
			ExternalIDs: []MediaExternalID{
				{Scheme: "tmdb", Value: "20"},
			},
		},
		Filter: filter,
	}); err != nil {
		t.Fatalf("second CommitFixMatch: %v", err)
	}

	got, err := st.MediaExternalIDs(ctx, media.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []MediaExternalID{
		{Scheme: "feed-guid", Value: "opaque-guid-1"},
		{Scheme: "imdb", Value: "tt9999999"},
		{Scheme: "tmdb", Value: "20"},
	}
	if len(got) != len(want) {
		t.Fatalf("MediaExternalIDs = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("MediaExternalIDs[%d] = %+v, want %+v (all=%+v)", i, got[i], want[i], got)
		}
	}

	// Switching to a built-in scraper with no external IDs removes tmdb=20 and preserves unrelated IDs.
	title3 := "Match Builtin"
	if _, err := st.CommitFixMatch(ctx, media.ID, FixMatchCommit{
		IdentificationCommit: IdentificationCommit{
			RequestID:  "ext-reconcile-3",
			Metadata:   MediaMetadata{Title: &title3},
			Provenance: MediaMetadataProvenance{PluginID: "builtin", ScraperID: "lookup", CandidateID: "cand-3"},
		},
		Filter: filter,
	}); err != nil {
		t.Fatalf("third CommitFixMatch: %v", err)
	}
	gotAfter, err := st.MediaExternalIDs(ctx, media.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantAfter := []MediaExternalID{
		{Scheme: "feed-guid", Value: "opaque-guid-1"},
		{Scheme: "imdb", Value: "tt9999999"},
	}
	if len(gotAfter) != len(wantAfter) {
		t.Fatalf("MediaExternalIDs after builtin = %+v, want %+v", gotAfter, wantAfter)
	}
	for i := range wantAfter {
		if gotAfter[i] != wantAfter[i] {
			t.Fatalf("MediaExternalIDs after builtin[%d] = %+v, want %+v", i, gotAfter[i], wantAfter[i])
		}
	}
}

func TestIdentificationEmptyOwnershipDoesNotFallbackToCandidateID(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, media := seededSharedMedia(t)
	defer func() { _ = st.Close() }()
	filter := LibraryFilter{AllLibraries: true, Revealed: true}

	// Pre-existing external ID that was NOT applied by any identification revision.
	if err := st.AddMediaExternalID(ctx, media.ID, "anidb", "777"); err != nil {
		t.Fatal(err)
	}

	// Match returns only the pre-existing ID, so owned is empty and detail_json must record appliedExternalIDs: [].
	title1 := "Preexisting Match"
	if _, err := st.CommitFixMatch(ctx, media.ID, FixMatchCommit{
		IdentificationCommit: IdentificationCommit{
			RequestID:   "ext-empty-owned-1",
			Metadata:    MediaMetadata{Title: &title1},
			Provenance:  MediaMetadataProvenance{PluginID: "wasm-meta", ScraperID: "custom", CandidateID: "bfscheme:anidb:777"},
			ExternalIDs: []MediaExternalID{{Scheme: "anidb", Value: "777"}},
		},
		Filter: filter,
	}); err != nil {
		t.Fatalf("first CommitFixMatch: %v", err)
	}

	// Replacing with a different match must NOT delete pre-existing anidb=777.
	title2 := "Replacement Match"
	if _, err := st.CommitFixMatch(ctx, media.ID, FixMatchCommit{
		IdentificationCommit: IdentificationCommit{
			RequestID:   "ext-empty-owned-2",
			Metadata:    MediaMetadata{Title: &title2},
			Provenance:  MediaMetadataProvenance{PluginID: "wasm-meta", ScraperID: "custom", CandidateID: "bfscheme:tmdb:30"},
			ExternalIDs: []MediaExternalID{{Scheme: "tmdb", Value: "30"}},
		},
		Filter: filter,
	}); err != nil {
		t.Fatalf("second CommitFixMatch: %v", err)
	}

	got, err := st.MediaExternalIDs(ctx, media.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []MediaExternalID{
		{Scheme: "anidb", Value: "777"},
		{Scheme: "tmdb", Value: "30"},
	}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("MediaExternalIDs = %+v, want %+v", got, want)
	}
}
