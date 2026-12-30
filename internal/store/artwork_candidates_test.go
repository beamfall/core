package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// stagedPublication runs stage as a publication with no Finish, the shape of
// a plain file swap.
func stagedPublication(stage func() (func() error, error)) func(context.Context, func(ArtworkFilePublication) error) error {
	return func(_ context.Context, commit func(ArtworkFilePublication) error) error {
		return commit(ArtworkFilePublication{Stage: stage})
	}
}

func TestWithPlaintextMediaArtworkChecksAndHoldsProtectionLock(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	published := false
	err := st.WithPlaintextMediaArtwork(t.Context(), "media-alpha", "library-local", func() error {
		// Unseal needs the write lock. A check that releases the lock
		// before this callback would leave publication open to the purge.
		if st.mu.TryLock() {
			st.mu.Unlock()
			t.Error("unseal could take the write lock during preview publication")
		}
		published = true
		return nil
	})
	if err != nil || !published {
		t.Fatalf("preview publication ran = %t, err = %v", published, err)
	}
	if err := st.SetLibraryBacking(t.Context(), "library-local", false, true); err != nil {
		t.Fatal(err)
	}
	if err := st.WithPlaintextMediaArtwork(t.Context(), "media-alpha", "library-local", func() error {
		t.Error("preview publication ran for an encrypted Library")
		return nil
	}); !errors.Is(err, ErrArtworkProtected) {
		t.Fatalf("encrypted Library preview publication = %v, want protected", err)
	}
}

func TestArtworkCandidatesUpsertIsIdempotentAndAdditive(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()

	if err := st.UpsertArtworkCandidate(ctx, "media-alpha", "poster", "https://images.example.test/a.jpg", "demo", "lookup"); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertArtworkCandidate(ctx, "media-alpha", "poster", "https://images.example.test/a.jpg", "demo", "lookup"); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertArtworkCandidate(ctx, "media-alpha", "poster", "https://images.example.test/b.jpg", "demo", "lookup"); err != nil {
		t.Fatal(err)
	}

	candidates, err := st.ArtworkCandidates(ctx, "media-alpha", "poster", LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := len(candidates), 2; got != want {
		t.Fatalf("len(candidates) = %d, want %d: %#v", got, want, candidates)
	}
	byURL := map[string]ArtworkCandidate{}
	for _, candidate := range candidates {
		byURL[candidate.SourceURL] = candidate
	}
	first := byURL["https://images.example.test/a.jpg"]
	if first.ID != ArtworkCandidateID("media-alpha", "poster", "https://images.example.test/a.jpg") {
		t.Fatalf("candidate id = %q, want deterministic hash", first.ID)
	}
	if first.PluginID != "demo" || first.ScraperID != "lookup" {
		t.Fatalf("provenance = %#v", first)
	}
}

func TestMarkArtworkCandidateAppliedIsExclusivePerMediaSlot(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	a := ArtworkCandidateID("media-alpha", "poster", "https://images.example.test/a.jpg")
	b := ArtworkCandidateID("media-alpha", "poster", "https://images.example.test/b.jpg")
	otherSlot := ArtworkCandidateID("media-alpha", "backdrop", "https://images.example.test/c.jpg")
	for _, row := range []struct {
		slot string
		url  string
	}{
		{"poster", "https://images.example.test/a.jpg"},
		{"poster", "https://images.example.test/b.jpg"},
		{"backdrop", "https://images.example.test/c.jpg"},
	} {
		if err := st.UpsertArtworkCandidate(ctx, "media-alpha", row.slot, row.url, "demo", "lookup"); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.MarkArtworkCandidateApplied(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkArtworkCandidateApplied(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkArtworkCandidateApplied(ctx, otherSlot); err != nil {
		t.Fatal(err)
	}

	posters, err := st.ArtworkCandidates(ctx, "media-alpha", "poster", LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	applied := map[string]bool{}
	for _, candidate := range posters {
		applied[candidate.ID] = candidate.Applied
	}
	if applied[a] || !applied[b] {
		t.Fatalf("poster applied flags = %#v, want only B applied", applied)
	}
	backdrops, err := st.ArtworkCandidates(ctx, "media-alpha", "backdrop", LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(backdrops) != 1 || !backdrops[0].Applied {
		t.Fatalf("backdrop applied flags = %#v, want untouched by poster pin", backdrops)
	}
}

func TestApplyArtworkCandidateRetryConverges(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	sourceURL := "beamfall-upload://sha256/content-digest"
	activity := ActivityEntry{
		OccurredAt: time.Unix(100, 0).UTC(),
		Action:     ActivityArtworkPin,
		ProfileID:  "profile-default",
		TargetType: "media",
		TargetID:   "media-alpha",
		LibraryID:  "library-local",
	}
	imports := 0
	rollbacks := 0
	for range 2 {
		if err := st.ApplyArtworkCandidate(ctx, ArtworkCandidateApply{
			WriteFilter: LibraryFilter{AllLibraries: true, Revealed: true},
			MediaID:     "media-alpha",
			Slot:        "poster",
			SourceURL:   sourceURL,
			Activity:    activity,
			WithPublication: stagedPublication(func() (func() error, error) {
				imports++
				return func() error {
					rollbacks++
					return nil
				}, nil
			}),
		}); err != nil {
			t.Fatalf("ApplyArtworkCandidate: %v", err)
		}
	}
	if imports != 1 || rollbacks != 0 {
		t.Fatalf("imports=%d rollbacks=%d, want one import and no rollback", imports, rollbacks)
	}
	if !posterLocked(t, st) {
		t.Fatal("uploaded poster slot is not locked")
	}
	candidates, err := st.ArtworkCandidates(ctx, "media-alpha", "poster", LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 1 || !candidates[0].Applied {
		t.Fatalf("candidates = %#v, want one applied candidate", candidates)
	}
	entries, err := st.ActivityEntries(ctx, ActivityQuery{Filter: LibraryFilter{Revealed: true, AllLibraries: true}})
	if err != nil {
		t.Fatal(err)
	}
	pins := 0
	for _, entry := range entries {
		if entry.Action == ActivityArtworkPin && entry.TargetID == "media-alpha" {
			pins++
		}
	}
	if pins != 1 {
		t.Fatalf("artwork pin activity rows = %d, want 1", pins)
	}
}

func TestApplyArtworkCandidateReapplyRecordsEachRealTransition(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	const (
		sourceA = "beamfall-upload://sha256/content-a"
		sourceB = "beamfall-upload://sha256/content-b"
	)
	imports := 0
	for _, sourceURL := range []string{sourceA, sourceB, sourceA} {
		if err := st.ApplyArtworkCandidate(ctx, ArtworkCandidateApply{
			WriteFilter: LibraryFilter{AllLibraries: true, Revealed: true},
			MediaID:     "media-alpha",
			Slot:        "poster",
			SourceURL:   sourceURL,
			Activity: ActivityEntry{
				OccurredAt: time.Unix(100, 0).UTC(),
				LibraryID:  "library-local",
			},
			WithPublication: stagedPublication(func() (func() error, error) {
				imports++
				return func() error { return nil }, nil
			}),
		}); err != nil {
			t.Fatalf("ApplyArtworkCandidate(%q): %v", sourceURL, err)
		}
	}
	if imports != 3 {
		t.Fatalf("imports = %d, want 3 real state transitions", imports)
	}
	candidates, err := st.ArtworkCandidates(ctx, "media-alpha", "poster", LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	applied := map[string]bool{}
	for _, candidate := range candidates {
		applied[candidate.SourceURL] = candidate.Applied
	}
	if len(candidates) != 2 || !applied[sourceA] || applied[sourceB] {
		t.Fatalf("applied candidates = %#v, want only A applied", applied)
	}
	entries, err := st.ActivityEntries(ctx, ActivityQuery{Filter: LibraryFilter{Revealed: true, AllLibraries: true}})
	if err != nil {
		t.Fatal(err)
	}
	operationIDs := map[string]bool{}
	for _, entry := range entries {
		if entry.Action == ActivityArtworkPin && entry.TargetID == "media-alpha" {
			operationIDs[entry.OperationID] = true
		}
	}
	if len(operationIDs) != 3 || operationIDs[""] {
		t.Fatalf("artwork pin operation IDs = %#v, want 3 distinct non-empty IDs", operationIDs)
	}
}

func TestApplyArtworkCandidateImportFailureRollsBack(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	injected := errors.New("injected import failure")
	fileChanged := false
	err := st.ApplyArtworkCandidate(ctx, ArtworkCandidateApply{
		WriteFilter: LibraryFilter{AllLibraries: true, Revealed: true},
		MediaID:     "media-alpha",
		Slot:        "poster",
		SourceURL:   "beamfall-upload://sha256/failed-content",
		Activity: ActivityEntry{
			OccurredAt: time.Unix(100, 0).UTC(),
			Action:     ActivityArtworkPin,
			TargetType: "media",
			TargetID:   "media-alpha",
			LibraryID:  "library-local",
		},
		WithPublication: stagedPublication(func() (func() error, error) {
			fileChanged = true
			return func() error {
				fileChanged = false
				return nil
			}, injected
		}),
	})
	if !errors.Is(err, injected) {
		t.Fatalf("ApplyArtworkCandidate error = %v, want injected failure", err)
	}
	if fileChanged {
		t.Fatal("artwork rollback did not restore the prior file state")
	}
	candidates, err := st.ArtworkCandidates(ctx, "media-alpha", "poster", LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 0 {
		t.Fatalf("candidates after failed apply = %#v, want none", candidates)
	}
	entries, err := st.ActivityEntries(ctx, ActivityQuery{Filter: LibraryFilter{Revealed: true, AllLibraries: true}})
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Action == ActivityArtworkPin && entry.TargetID == "media-alpha" {
			t.Fatalf("activity after failed apply = %#v, want none", entry)
		}
	}
}

// TestApplyArtworkCandidateAuditFailureKeepsCommittedPinInOutbox covers the
// CORE-3748 audit outbox: an activity-log failure after the pin commits never
// undoes the pin, and the outbox row records the audit once it can publish.
func TestApplyArtworkCandidateAuditFailureKeepsCommittedPinInOutbox(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	priorURL := "https://images.example.test/prior.jpg"
	if err := st.UpsertArtworkCandidate(ctx, "media-alpha", "poster", priorURL, "demo", "lookup"); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkArtworkCandidateApplied(ctx, ArtworkCandidateID("media-alpha", "poster", priorURL)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.eventsW.ExecContext(ctx, `
		CREATE TEMP TRIGGER fail_artwork_pin_activity
		BEFORE INSERT ON activity_entry
		WHEN NEW.action = 'artwork.pin'
		BEGIN
		  SELECT RAISE(ABORT, 'injected artwork activity failure');
		END`); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}
	fileState := "prior"
	err := st.ApplyArtworkCandidate(ctx, ArtworkCandidateApply{
		WriteFilter: LibraryFilter{AllLibraries: true, Revealed: true},
		MediaID:     "media-alpha",
		Slot:        "poster",
		SourceURL:   "beamfall-upload://sha256/new-content",
		Activity: ActivityEntry{
			OccurredAt: time.Unix(100, 0).UTC(),
			Action:     ActivityArtworkPin,
			TargetType: "media",
			TargetID:   "media-alpha",
			LibraryID:  "library-local",
		},
		WithPublication: stagedPublication(func() (func() error, error) {
			fileState = "new"
			return func() error {
				fileState = "prior"
				return nil
			}, nil
		}),
	})
	if err != nil {
		t.Fatalf("ApplyArtworkCandidate error = %v, want committed pin", err)
	}
	if fileState != "new" {
		t.Fatalf("file state = %q, want new", fileState)
	}
	if !posterLocked(t, st) {
		t.Fatal("committed pin left the poster slot unlocked")
	}
	var pending int
	if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM activity_outbox WHERE outbox_key LIKE 'artwork.pin-audit:%'`).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	if pending != 1 {
		t.Fatalf("pending audit rows = %d, want 1", pending)
	}
	if _, err := st.eventsW.ExecContext(ctx, `DROP TRIGGER fail_artwork_pin_activity`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		entries, err := st.ActivityEntries(ctx, ActivityQuery{Filter: LibraryFilter{Revealed: true, AllLibraries: true}})
		if err != nil {
			t.Fatal(err)
		}
		pins := 0
		for _, entry := range entries {
			if entry.Action == ActivityArtworkPin && entry.TargetID == "media-alpha" {
				pins++
			}
		}
		if pins != 1 {
			t.Fatalf("artwork pin audit entries = %d, want 1", pins)
		}
	}
	if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM activity_outbox`).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	if pending != 0 {
		t.Fatalf("pending audit rows after flush = %d, want 0", pending)
	}
}

// TestApplyArtworkCandidateRelocksAfterRevert covers a re-upload of the same
// image after "revert to provider" cleared the lock: the apply is a no-op on
// files but the slot is a manual pick again.
func TestApplyArtworkCandidateRelocksAfterRevert(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	apply := ArtworkCandidateApply{
		WriteFilter: LibraryFilter{AllLibraries: true, Revealed: true},
		MediaID:     "media-alpha",
		Slot:        "poster",
		SourceURL:   "beamfall-upload://sha256/relock",
		Activity:    ActivityEntry{OccurredAt: time.Unix(100, 0).UTC(), LibraryID: "library-local"},
		WithPublication: stagedPublication(func() (func() error, error) {
			return func() error { return nil }, nil
		}),
	}
	if err := st.ApplyArtworkCandidate(ctx, apply); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetMediaFieldLock(ctx, "media-alpha", ArtworkLockField("poster"), false, LibraryFilter{AllLibraries: true}); err != nil {
		t.Fatal(err)
	}
	if posterLocked(t, st) {
		t.Fatal("unlock did not clear the poster lock")
	}
	if err := st.ApplyArtworkCandidate(ctx, apply); err != nil {
		t.Fatal(err)
	}
	if !posterLocked(t, st) {
		t.Fatal("re-upload did not lock the poster slot again")
	}
}

func posterLocked(t *testing.T, st *Store) bool {
	t.Helper()
	locks, err := st.MediaFieldLocks(context.Background(), "media-alpha", LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, lock := range locks {
		if lock.Field == ArtworkLockField("poster") {
			return lock.Locked
		}
	}
	return false
}

func TestApplyArtworkCandidateCloseDuringImportRollsBack(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	importStarted := make(chan struct{})
	finishImport := make(chan struct{})
	applyResult := make(chan error, 1)
	fileState := "prior"
	go func() {
		applyResult <- st.ApplyArtworkCandidate(ctx, ArtworkCandidateApply{
			WriteFilter: LibraryFilter{AllLibraries: true, Revealed: true},
			MediaID:     "media-alpha",
			Slot:        "poster",
			SourceURL:   "beamfall-upload://sha256/close-race",
			Activity: ActivityEntry{
				OccurredAt: time.Unix(100, 0).UTC(),
				LibraryID:  "library-local",
			},
			WithPublication: stagedPublication(func() (func() error, error) {
				close(importStarted)
				<-finishImport
				fileState = "new"
				return func() error {
					fileState = "prior"
					return nil
				}, nil
			}),
		})
	}()
	<-importStarted
	closeResult := make(chan error, 1)
	go func() { closeResult <- st.Close() }()
	select {
	case err := <-closeResult:
		if err != nil {
			t.Fatalf("Close: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Close blocked behind the artwork importer")
	}
	close(finishImport)
	select {
	case err := <-applyResult:
		if !errors.Is(err, ErrClosed) {
			t.Fatalf("ApplyArtworkCandidate error = %v, want ErrClosed", err)
		}
	case <-time.After(time.Second):
		t.Fatal("ApplyArtworkCandidate did not return after Close")
	}
	if fileState != "prior" {
		t.Fatalf("file state = %q, want prior", fileState)
	}
}

func TestArtworkCandidatesAreRevealFiltered(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	if err := st.UpsertArtworkCandidate(ctx, "media-archive", "poster", "https://images.example.test/hidden.jpg", "demo", "lookup"); err != nil {
		t.Fatal(err)
	}
	id := ArtworkCandidateID("media-archive", "poster", "https://images.example.test/hidden.jpg")

	hidden, err := st.ArtworkCandidates(ctx, "media-archive", "poster", LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(hidden) != 0 {
		t.Fatalf("hidden candidates = %#v, want empty", hidden)
	}
	if _, err := st.ArtworkCandidate(ctx, id, LibraryFilter{AllLibraries: true}); err == nil || err.Error() != "artwork candidate not found" {
		t.Fatalf("hidden candidate err = %v, want artwork candidate not found", err)
	}

	revealed, err := st.ArtworkCandidates(ctx, "media-archive", "poster", LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(revealed) != 1 || revealed[0].ID != id {
		t.Fatalf("revealed candidates = %#v, want hidden candidate", revealed)
	}
	if _, err := st.ArtworkCandidate(ctx, id, LibraryFilter{Revealed: true, AllLibraries: true}); err != nil {
		t.Fatalf("revealed candidate returned error: %v", err)
	}
}

func TestPurgeTrashedBeforeDeletesArtworkCandidates(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	revealed := LibraryFilter{AllowedIDs: []LibraryID{"library-local", "library-archive"}, Revealed: true}

	if err := st.UpsertArtworkCandidate(ctx, "media-alpha", "poster", "https://images.example.test/purged.jpg", "demo", "lookup"); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertArtworkCandidate(ctx, "media-archive", "poster", "https://images.example.test/survivor.jpg", "demo", "lookup"); err != nil {
		t.Fatal(err)
	}
	if err := st.TrashMedia(ctx, "media-alpha", revealed); err != nil {
		t.Fatal(err)
	}
	purged, err := st.PurgeTrashedBefore(ctx, time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if purged != 1 {
		t.Fatalf("purged = %d, want 1", purged)
	}
	if got := countCatalogRows(t, st, `SELECT COUNT(*) FROM artwork_candidate WHERE media_id = 'media-alpha'`); got != 0 {
		t.Fatalf("purged media candidates = %d, want 0", got)
	}
	if got := countCatalogRows(t, st, `SELECT COUNT(*) FROM artwork_candidate WHERE media_id = 'media-archive'`); got != 1 {
		t.Fatalf("surviving media candidates = %d, want 1", got)
	}
}

// TestApplyArtworkCandidateRefusesSlotChangedDuringNormalization covers
// CORE-3748: a pick reserved before unlocked normalization refuses when the
// slot was decided by someone else before it publishes, and stages nothing.
func TestApplyArtworkCandidateRefusesSlotChangedDuringNormalization(t *testing.T) {
	t.Parallel()
	cases := map[string]func(t *testing.T, st *Store){
		"another pick applied": func(t *testing.T, st *Store) {
			other := "https://images.example.test/other.jpg"
			if err := st.UpsertArtworkCandidate(t.Context(), "media-alpha", "poster", other, "demo", "lookup"); err != nil {
				t.Fatal(err)
			}
			if err := st.MarkArtworkCandidateApplied(t.Context(), ArtworkCandidateID("media-alpha", "poster", other)); err != nil {
				t.Fatal(err)
			}
		},
		"slot lock changed": func(t *testing.T, st *Store) {
			if _, err := st.catalogW.ExecContext(t.Context(),
				`INSERT INTO media_field_provenance(media_id, field, source) VALUES ('media-alpha', ?, 'provider')
				 ON CONFLICT(media_id, field) DO UPDATE SET source = excluded.source`, ArtworkLockField("poster")); err != nil {
				t.Fatal(err)
			}
		},
		"media recreated": func(t *testing.T, st *Store) {
			if _, err := st.catalogW.ExecContext(t.Context(),
				`UPDATE media_insert_seq SET seq = seq + 1000 WHERE media_id = 'media-alpha'`); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			st := openSeeded(t)
			ctx := context.Background()
			staged := false
			err := st.ApplyArtworkCandidate(ctx, ArtworkCandidateApply{
				WriteFilter: LibraryFilter{AllLibraries: true, Revealed: true},
				MediaID:     "media-alpha",
				Slot:        "poster",
				SourceURL:   "beamfall-upload://sha256/raced",
				Activity:    ActivityEntry{Action: ActivityArtworkPin, LibraryID: "library-local"},
				WithPublication: func(ctx context.Context, commit func(ArtworkFilePublication) error) error {
					// Normalization runs here with no lock held.
					change(t, st)
					return commit(ArtworkFilePublication{Stage: func() (func() error, error) {
						staged = true
						return func() error { staged = false; return nil }, nil
					}})
				},
			})
			if !errors.Is(err, ErrArtworkSlotChanged) {
				t.Fatalf("ApplyArtworkCandidate error = %v, want ErrArtworkSlotChanged", err)
			}
			if staged {
				t.Fatal("refused pick left its staged files in place")
			}
			candidates, err := st.ArtworkCandidates(ctx, "media-alpha", "poster", LibraryFilter{AllLibraries: true})
			if err != nil {
				t.Fatal(err)
			}
			for _, candidate := range candidates {
				if candidate.SourceURL == "beamfall-upload://sha256/raced" {
					t.Fatalf("refused pick recorded candidate %#v", candidate)
				}
			}
			var pending int
			if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM activity_outbox`).Scan(&pending); err != nil {
				t.Fatal(err)
			}
			if pending != 0 {
				t.Fatalf("refused pick queued %d audit rows", pending)
			}
		})
	}
}

func TestWithMediaArtworkSourceAcceptsMediaFileCopy(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	now := time.Unix(100, 0).UTC()
	copyPath := "/media/local/alpha-copy.jpg"
	fp := HashMediaFilePath("/media/local/alpha.jpg")
	if _, err := st.catalogW.ExecContext(ctx, `
		INSERT INTO media_file(id, content_fingerprint, media_id, path, size_bytes, mtime_ms, last_seen_at_ms)
		VALUES (?, ?, 'media-alpha', '/media/local/alpha.jpg', 123, 1000, ?)
	`, fp, fp, timeToMillis(now)); err != nil {
		t.Fatalf("insert media_file: %v", err)
	}

	if _, err := st.catalogW.ExecContext(ctx, `
		INSERT INTO media_file_copy(path, content_fingerprint, size_bytes, mtime_ms, last_seen_at_ms)
		VALUES (?, ?, 123, 1000, ?)
	`, copyPath, fp, timeToMillis(now)); err != nil {
		t.Fatalf("insert media_file_copy: %v", err)
	}

	called := false
	err := st.WithMediaArtworkSource(ctx, "media-alpha", "library-local", copyPath, fp, func() error {
		called = true
		return nil
	})
	if err != nil {
		t.Fatalf("WithMediaArtworkSource(copyPath) = %v, want nil", err)
	}
	if !called {
		t.Fatal("WithMediaArtworkSource did not invoke callback for media_file_copy path")
	}
}
