package store

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func TestArtworkCandidatesUpsertIsIdempotentAndAdditive(t *testing.T) {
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
			MediaID:   "media-alpha",
			Slot:      "poster",
			SourceURL: sourceURL,
			Activity:  activity,
			ApplyArtwork: func() (func() error, error) {
				imports++
				return func() error {
					rollbacks++
					return nil
				}, nil
			},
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
	st := openSeeded(t)
	ctx := context.Background()
	const (
		sourceA = "beamfall-upload://sha256/content-a"
		sourceB = "beamfall-upload://sha256/content-b"
	)
	imports := 0
	for _, sourceURL := range []string{sourceA, sourceB, sourceA} {
		if err := st.ApplyArtworkCandidate(ctx, ArtworkCandidateApply{
			MediaID:   "media-alpha",
			Slot:      "poster",
			SourceURL: sourceURL,
			Activity: ActivityEntry{
				OccurredAt: time.Unix(100, 0).UTC(),
				LibraryID:  "library-local",
			},
			ApplyArtwork: func() (func() error, error) {
				imports++
				return func() error { return nil }, nil
			},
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
	st := openSeeded(t)
	ctx := context.Background()
	injected := errors.New("injected import failure")
	fileChanged := false
	err := st.ApplyArtworkCandidate(ctx, ArtworkCandidateApply{
		MediaID:   "media-alpha",
		Slot:      "poster",
		SourceURL: "beamfall-upload://sha256/failed-content",
		Activity: ActivityEntry{
			OccurredAt: time.Unix(100, 0).UTC(),
			Action:     ActivityArtworkPin,
			TargetType: "media",
			TargetID:   "media-alpha",
			LibraryID:  "library-local",
		},
		ApplyArtwork: func() (func() error, error) {
			fileChanged = true
			return func() error {
				fileChanged = false
				return nil
			}, injected
		},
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

func TestApplyArtworkCandidateActivityFailureRestoresPriorState(t *testing.T) {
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
		MediaID:   "media-alpha",
		Slot:      "poster",
		SourceURL: "beamfall-upload://sha256/new-content",
		Activity: ActivityEntry{
			OccurredAt: time.Unix(100, 0).UTC(),
			Action:     ActivityArtworkPin,
			TargetType: "media",
			TargetID:   "media-alpha",
			LibraryID:  "library-local",
		},
		ApplyArtwork: func() (func() error, error) {
			fileState = "new"
			return func() error {
				fileState = "prior"
				return nil
			}, nil
		},
	})
	if err == nil || !strings.Contains(err.Error(), "injected artwork activity failure") {
		t.Fatalf("ApplyArtworkCandidate error = %v, want injected activity failure", err)
	}
	if fileState != "prior" {
		t.Fatalf("file state = %q, want prior", fileState)
	}
	candidates, err := st.ArtworkCandidates(ctx, "media-alpha", "poster", LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 1 || candidates[0].SourceURL != priorURL || !candidates[0].Applied {
		t.Fatalf("candidates after activity failure = %#v, want only prior applied", candidates)
	}
	if posterLocked(t, st) {
		t.Fatal("failed apply left the poster slot locked")
	}
}

func TestArtworkPublicationRecoversAuditAfterEventsCommitFailure(t *testing.T) {
	ctx := t.Context()
	dir := migratedDataDir(t)
	opts := Options{SeedDevelopmentData: true}
	st, err := Open(ctx, dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	// The audit INSERT succeeds, then COMMIT fails the deferred constraint.
	for _, stmt := range []string{
		`CREATE TEMP TABLE pin_fault_parent (id INTEGER PRIMARY KEY)`,
		`CREATE TEMP TABLE pin_fault_child (parent INTEGER REFERENCES pin_fault_parent(id) DEFERRABLE INITIALLY DEFERRED)`,
		`CREATE TEMP TRIGGER pin_fault AFTER INSERT ON main.activity_entry WHEN NEW.action = 'artwork.pin'
		 BEGIN INSERT INTO pin_fault_child VALUES (1); END`,
	} {
		if _, err := st.eventsW.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	filter := LibraryFilter{AllLibraries: true}
	const id MediaID = "media-alpha"
	const url = "https://images.example.test/picked.jpg"
	withLock := func(_ context.Context, _ MediaID, _ string, run func() error) error { return run() }
	var published []byte
	publish := func(_ MediaID, _ string, data []byte) error {
		published = data
		return nil
	}
	err = st.ApplyArtworkCandidate(ctx, ArtworkCandidateApply{
		MediaID: id, Slot: "poster", SourceURL: url, Filter: &filter,
		WithArtworkLock: func(run func() error) error { return withLock(ctx, id, "poster", run) },
		StageArtwork:    func() ([]byte, error) { return []byte("staged image"), nil },
		PublishArtwork:  publish,
	})
	if err == nil || !strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
		t.Fatalf("apply did not reach events commit: %v", err)
	}
	assertState := func(st *Store, wantAudit int) {
		t.Helper()
		candidate, err := st.ArtworkCandidate(ctx, ArtworkCandidateID(id, "poster", url), filter)
		if err != nil || !candidate.Applied || !posterLocked(t, st) {
			t.Fatalf("candidate and lock were not committed: %+v, %v", candidate, err)
		}
		var count int
		if err := st.eventsR.QueryRowContext(ctx, `SELECT count(*) FROM activity_entry WHERE action = ?`, ActivityArtworkPin).Scan(&count); err != nil || count != wantAudit {
			t.Fatalf("audit count = %d, %v, want %d", count, err, wantAudit)
		}
	}
	assertState(st, 0)
	if published != nil {
		t.Fatal("unaudited file was published")
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(ctx, dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	for range 2 {
		if err := reopened.RecoverArtworkPublications(ctx, withLock, publish); err != nil {
			t.Fatal(err)
		}
		assertState(reopened, 1)
		if string(published) != "staged image" {
			t.Fatalf("recovered artwork = %q", published)
		}
	}
}

func TestPendingArtworkPublicationDoesNotLeavePlaintextWhenLibraryIsSealed(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		name := "private-stage"
		if legacy {
			name = "legacy-inline-payload"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			st, err := Open(ctx, migratedDataDir(t), Options{SeedDevelopmentData: true, EnableEncryptedLibraryDBLifecycle: true})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = st.Close() })
			const libraryID LibraryID = "library-local"
			const mediaID MediaID = "media-alpha"
			const slot = "poster"
			filter := LibraryFilter{AllLibraries: true}
			data := []byte("unique normalized artwork bytes for this publication")
			fault := errors.New("injected file publication failure")
			err = st.ApplyArtworkCandidate(ctx, ArtworkCandidateApply{
				MediaID: mediaID, Slot: slot, SourceURL: "https://images.example.test/picked.jpg", Filter: &filter,
				WithArtworkLock: func(run func() error) error { return run() },
				StageArtwork:    func() ([]byte, error) { return data, nil },
				PublishArtwork:  func(_ MediaID, _ string, _ []byte) error { return fault },
			})
			if !errors.Is(err, fault) {
				t.Fatalf("pin did not reach publication: %v", err)
			}
			key := artworkPublicationKey(mediaID, slot)
			assertCatalogPayload := func(want bool) {
				t.Helper()
				var hasPayload bool
				err := st.catalogR.QueryRowContext(ctx, `SELECT EXISTS (
					SELECT 1 FROM server_config WHERE key = ? AND json_type(value, '$.Data') = 'text'
				)`, key).Scan(&hasPayload)
				if err != nil || hasPayload != want {
					t.Fatalf("catalog contains image payload = %t, want %t (%v)", hasPayload, want, err)
				}
			}
			if legacy {
				encoded := base64.StdEncoding.EncodeToString(data)
				if _, err := st.catalogW.ExecContext(ctx, `UPDATE server_config SET value = json_set(value, '$.Data', ?) WHERE key = ?`, encoded, key); err != nil {
					t.Fatal(err)
				}
			}
			assertCatalogPayload(legacy)
			if !st.ArtworkPublicationPending(ctx, mediaID, slot) {
				t.Fatal("interrupted publication has no recovery intent")
			}
			stage := st.artworkPublicationPath(artworkPublication{
				MediaID: mediaID, Slot: slot, Activity: ActivityEntry{LibraryID: libraryID},
			})
			if info, err := os.Stat(stage); err != nil || info.Mode().Perm() != 0o600 {
				t.Fatalf("pending artwork is absent from its private stage or has unsafe permissions: %v", err)
			}
			assertProtected := func() {
				t.Helper()
				assertCatalogPayload(false)
				if _, err := os.Stat(st.artworkPublicationDir(libraryID)); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("pending image still exists outside the encrypted Library: %v", err)
				}
				for _, path := range []string{st.catalogPath, st.catalogPath + "-wal"} {
					raw, err := os.ReadFile(path) // #nosec G304 -- server-owned catalog paths in the test data directory.
					if err != nil && !errors.Is(err, os.ErrNotExist) {
						t.Fatal(err)
					}
					if bytes.Contains(raw, []byte(base64.StdEncoding.EncodeToString(data))) {
						t.Fatal("shared SQLite storage still contains the artwork payload")
					}
				}
			}
			if err := st.SetLibraryBacking(ctx, libraryID, false, true); err != nil {
				t.Fatal(err)
			}
			assertProtected()
			if err := st.RecoverArtworkPublications(ctx,
				func(_ context.Context, _ MediaID, _ string, run func() error) error { return run() },
				func(MediaID, string, []byte) error {
					t.Fatal("recovery attempted to publish artwork on the encrypted Library")
					return nil
				}); err != nil {
				t.Fatal(err)
			}
			if err := st.SetLibraryBacking(ctx, libraryID, false, false); err != nil {
				t.Fatal(err)
			}
			if !st.ArtworkPublicationPending(ctx, mediaID, slot) {
				t.Fatal("canceling encryption exposed the prior artwork under the pending pick")
			}
			if err := st.SetLibraryBacking(ctx, libraryID, false, true); err != nil {
				t.Fatal(err)
			}
			cipher := copyEncryptedLibraryDBCipher{}
			if err := st.UnsealEncryptedLibraryDB(ctx, libraryID, cipher); err != nil || !st.EncryptedLibraryDBRegistered(libraryID) {
				t.Fatalf("provision Library DB: %v", err)
			}
			if err := st.SealEncryptedLibraryDB(ctx, libraryID, cipher); err != nil || st.EncryptedLibraryDBRegistered(libraryID) {
				t.Fatalf("seal Library DB: %v", err)
			}
			assertProtected()
		})
	}
}

// TestApplyArtworkCandidateRelocksAfterRevert covers a re-upload of the same
// image after "revert to provider" cleared the lock: the apply is a no-op on
// files but the slot is a manual pick again.
func TestApplyArtworkCandidateRelocksAfterRevert(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	apply := ArtworkCandidateApply{
		MediaID:   "media-alpha",
		Slot:      "poster",
		SourceURL: "beamfall-upload://sha256/relock",
		Activity:  ActivityEntry{OccurredAt: time.Unix(100, 0).UTC(), LibraryID: "library-local"},
		ApplyArtwork: func() (func() error, error) {
			return func() error { return nil }, nil
		},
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

func TestApplyArtworkCandidateCloseWaitsForPublication(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	importStarted := make(chan struct{})
	finishImport := make(chan struct{})
	applyResult := make(chan error, 1)
	fileState := "prior"
	go func() {
		applyResult <- st.ApplyArtworkCandidate(ctx, ArtworkCandidateApply{
			MediaID:   "media-alpha",
			Slot:      "poster",
			SourceURL: "beamfall-upload://sha256/close-race",
			Activity: ActivityEntry{
				OccurredAt: time.Unix(100, 0).UTC(),
				LibraryID:  "library-local",
			},
			ApplyArtwork: func() (func() error, error) {
				close(importStarted)
				<-finishImport
				fileState = "new"
				return func() error {
					fileState = "prior"
					return nil
				}, nil
			},
		})
	}()
	<-importStarted
	closeResult := make(chan error, 1)
	go func() { closeResult <- st.Close() }()
	select {
	case err := <-closeResult:
		close(finishImport)
		t.Fatalf("Close crossed the artwork publication boundary: %v", err)
	case <-time.After(25 * time.Millisecond):
	}
	close(finishImport)
	select {
	case err := <-applyResult:
		if err != nil {
			t.Fatalf("ApplyArtworkCandidate: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("ApplyArtworkCandidate did not return")
	}
	if err := <-closeResult; err != nil {
		t.Fatalf("Close: %v", err)
	}
	if fileState != "new" {
		t.Fatalf("file state = %q, want new", fileState)
	}
}

func TestArtworkCandidatesAreRevealFiltered(t *testing.T) {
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
