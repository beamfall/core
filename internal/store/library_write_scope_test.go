package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"modernc.org/sqlite"
)

// Capture the authenticated filter before changing policy, then invoke the same
// store entry points as GraphQL. data_version on each pinned reader detects any
// commit, including a batch marked undone or an audit/outbox-only change.
func TestScopedMutationsRecheckLiveLibraryAccess(t *testing.T) {
	const (
		profileID = "profile-default"
		sessionID = "session-revealed"
		winner    = "scope-winner"
		loser     = "scope-loser"
	)
	full := LibraryFilter{AllLibraries: true, Revealed: true}
	edit := []MediaField{{Name: "genre", Type: EntityFieldText, Text: "edited"}}
	for _, target := range []struct {
		family    string
		encrypted bool
	}{
		{"field lock", false}, {"trash", false}, {"entity merge", false},
		{"entity merge undo", false}, {"bulk edit apply", false},
		{"bulk edit undo", false}, {"version merge undo", false},
		{"relation set", false}, {"relation remove", false},
		{"field lock", true}, {"trash", true}, {"bulk edit apply", true},
		{"relation set", true}, {"relation remove", true},
	} {
		family := target.family
		name := family
		if target.encrypted {
			name += " encrypted"
		}
		for _, change := range []string{"exit Reveal", "revoke Library grant"} {
			t.Run(name+"/"+change, func(t *testing.T) {
				ctx := t.Context()
				now := time.Now().UTC()
				libraryID := LibraryID("library-archive")
				mediaID := MediaID("media-archive")
				relation := EntityRelation{FromEntityID: winner, ToMediaID: "media-alpha", Name: "member"}
				var st *Store
				if target.encrypted {
					var media Media
					st, media = seededEncryptedMedia(t, "write-scope")
					t.Cleanup(func() { _ = st.Close() })
					libraryID, mediaID = media.LibraryID, media.ID
					relation.ToMediaID = mediaID
					if err := st.UpdateLibraryRestricted(ctx, libraryID, true); err != nil {
						t.Fatal(err)
					}
				} else {
					st = openSeeded(t)
				}
				var batchID string
				switch family {
				case "entity merge", "entity merge undo", "relation set", "relation remove":
					for _, entity := range []Entity{
						widgetEntity(winner, libraryID),
						widgetEntity(loser, "library-local"),
					} {
						if err := st.UpsertEntity(ctx, entity); err != nil {
							t.Fatal(err)
						}
					}
				}
				entry := ActivityEntry{OperationID: "scope-relation", ProfileID: profileID, OccurredAt: now}
				switch family {
				case "entity merge undo":
					batch, err := st.MergeEntities(ctx, winner, loser, full, now)
					if err != nil || batch.Affected != 1 {
						t.Fatalf("prepare entity merge: %+v, %v", batch, err)
					}
					batchID = batch.ID
				case "bulk edit undo":
					batch, err := st.BulkEditApply(ctx, []MediaID{mediaID}, edit, full, now)
					if err != nil || batch.Affected != 1 {
						t.Fatalf("prepare bulk edit: %+v, %v", batch, err)
					}
					batchID = batch.ID
				case "version merge undo":
					libraryID = "library-local"
					keep, drop, _, _ := splitTitle(t, st)
					insertRawQueueRow(t, st, profileID, 0, drop)
					result, err := st.MergeSplitVersions(ctx, libraryID, []MediaID{keep, drop}, now)
					if err != nil || len(result.Merged) != 1 {
						t.Fatalf("prepare version merge: %+v, %v", result, err)
					}
					if err := st.UpdateLibraryRestricted(ctx, libraryID, true); err != nil {
						t.Fatal(err)
					}
					batchID = result.BatchID
				case "relation remove":
					if err := st.UpsertEntityRelation(ctx, relation); err != nil {
						t.Fatal(err)
					}
				}

				session, err := st.Session(ctx, sessionID)
				if err != nil || !session.Revealed {
					t.Fatalf("session preflight: %+v, %v", session, err)
				}
				profile, err := st.Profile(ctx, session.ProfileID)
				if err != nil {
					t.Fatal(err)
				}
				filter := LibraryFilter{
					AllowedIDs: profile.Library, Revealed: session.Revealed,
				}.WithWriteScope(profile.ID, session.ID)
				visible, err := st.LibraryVisible(ctx, libraryID, filter)
				if err != nil || !visible {
					t.Fatalf("Library must be visible at authentication: %v, %v", visible, err)
				}
				switch change {
				case "exit Reveal":
					if err := st.SetSessionRevealed(ctx, session.ID, false); err != nil {
						t.Fatal(err)
					}
				case "revoke Library grant":
					remaining := []LibraryID{"library-local"}
					if libraryID == "library-local" {
						remaining = []LibraryID{"library-archive"}
					}
					if _, err := st.SetProfileLibraries(ctx, profile.ID, remaining); err != nil {
						t.Fatal(err)
					}
				}
				assertCatalogUnchanged := assertNoDatabaseCommit(t, st.catalogR)
				assertEventsUnchanged := assertNoDatabaseCommit(t, st.eventsR)
				if target.encrypted {
					assertPrivateUnchanged := assertNoDatabaseCommit(t, st.encryptedDBs[libraryID].reader)
					defer assertPrivateUnchanged("encrypted catalog")
				}
				undoNow := now.Add(time.Minute)
				switch family {
				case "field lock":
					_, err = st.SetMediaFieldLock(ctx, mediaID, "summary", true, filter)
				case "trash":
					err = st.TrashMedia(ctx, mediaID, filter)
				case "entity merge":
					_, err = st.MergeEntities(ctx, winner, loser, filter, now)
				case "entity merge undo", "version merge undo", "bulk edit undo":
					_, err = st.UndoBatch(ctx, batchID, filter, undoNow)
				case "bulk edit apply":
					// A still-visible Media must not be changed as a partial batch.
					_, err = st.BulkEditApply(ctx, []MediaID{"media-alpha", mediaID}, edit, filter, now)
				case "relation set":
					_, err = st.SetOperatorMediaRelation(ctx, relation, Entity{}, filter, entry)
				case "relation remove":
					err = st.RemoveOperatorMediaRelation(ctx, relation, filter, entry)
				}
				if err == nil {
					t.Error("mutation did not refuse the stale scope")
				}
				if err != nil && err.Error() != "media not found" && err.Error() != "entity not found" &&
					err.Error() != "unknown media" && err.Error() != "unknown entity" && err.Error() != "batch not found" {
					t.Errorf("unexpected refusal: %v", err)
				}
				assertCatalogUnchanged("catalog")
				assertEventsUnchanged("events")
			})
		}
	}
}

func assertNoDatabaseCommit(t *testing.T, db *sql.DB) func(string) {
	t.Helper()
	ctx := t.Context()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	version := func() int {
		var v int
		if err := conn.QueryRowContext(ctx, "PRAGMA data_version").Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	before := version()
	return func(plane string) {
		t.Helper()
		if after := version(); after != before {
			t.Errorf("%s changed after refusal: data_version %d -> %d", plane, before, after)
		}
	}
}

func TestScopedMutationRefusesInvalidSession(t *testing.T) {
	for _, test := range []struct {
		name string
		want error
	}{
		{"device revoked", ErrDeviceRevoked},
		{"session expired", ErrSessionExpired},
	} {
		t.Run(test.name, func(t *testing.T) {
			st := openSeeded(t)
			ctx := t.Context()
			now := time.Now()
			st.now = func() time.Time { return now }
			const sessionID = "session-revealed"
			const mediaID = "media-archive"
			filter := LibraryFilter{AllowedIDs: []LibraryID{"library-archive"}, Revealed: true}.
				WithWriteScope("profile-default", sessionID)
			if _, err := st.SetMediaFieldLock(ctx, mediaID, "summary", true, filter); err != nil {
				t.Fatalf("authenticated write: %v", err)
			}
			if test.want == ErrDeviceRevoked {
				if err := st.RevokeDevice(ctx, "device-tv"); err != nil {
					t.Fatal(err)
				}
			} else {
				const update = `UPDATE auth_session SET expires_at_ms = ? WHERE id = ?`
				if _, err := st.catalogW.ExecContext(ctx, update, now.Add(time.Minute).UnixMilli(), sessionID); err != nil {
					t.Fatal(err)
				}
				now = now.Add(time.Minute)
			}
			if session, err := st.Session(ctx, sessionID); err != nil || !session.Revealed {
				t.Fatalf("fixture must retain its Reveal bit: %+v, %v", session, err)
			}
			unchanged := assertNoDatabaseCommit(t, st.catalogR)
			if _, err := st.SetMediaFieldLock(ctx, mediaID, "summary", false, filter); !errors.Is(err, test.want) {
				t.Fatalf("write with stale session = %v, want %v", err, test.want)
			}
			unchanged("catalog")
		})
	}
}

// SQLite invokes this test hook from a TEMP trigger while the target write is
// open. Register it before any test connections are created.
var scopedFieldLockHooks sync.Map

func init() {
	sqlite.MustRegisterScalarFunction("hold_scoped_field_lock", 1,
		func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			if hook, ok := scopedFieldLockHooks.Load(MediaID(args[0].(string))); ok {
				hook.(func())()
			}
			return nil, nil
		})
}

func TestScopedFieldLockSerializesRevealRevocation(t *testing.T) {
	for _, name := range []string{"shared", "encrypted"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			var st *Store
			libraryID, mediaID := LibraryID("library-archive"), MediaID("media-archive")
			if name == "encrypted" {
				var media Media
				st, media = seededEncryptedMedia(t, "locked-write-scope")
				t.Cleanup(func() { _ = st.Close() })
				libraryID, mediaID = media.LibraryID, media.ID
				if err := st.UpdateLibraryRestricted(ctx, libraryID, true); err != nil {
					t.Fatal(err)
				}
			} else {
				st = openSeeded(t)
			}
			if _, err := st.SetProfileLibraries(ctx, "profile-default", []LibraryID{libraryID}); err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			const sessionID = "session-revealed"
			if _, err := st.catalogW.ExecContext(ctx, `UPDATE auth_session SET expires_at_ms = ? WHERE id = ?`, now.Add(time.Hour).UnixMilli(), sessionID); err != nil {
				t.Fatal(err)
			}
			writer := st.catalogW
			if name == "encrypted" {
				writer = st.encryptedDBs[libraryID].writer
			}
			if _, err := writer.ExecContext(ctx, `
				CREATE TEMP TRIGGER hold_field_lock AFTER INSERT ON main.media_field_provenance
				WHEN NEW.field = 'summary' BEGIN SELECT hold_scoped_field_lock(NEW.media_id); END
			`); err != nil {
				t.Fatal(err)
			}
			checked, writeReached := make(chan struct{}), make(chan struct{})
			afterCheck := sync.OnceFunc(func() { close(checked) })
			afterWrite := sync.OnceFunc(func() { close(writeReached) })
			resumeCheck, resumeWrite := make(chan struct{}), make(chan struct{})
			releaseCheck := sync.OnceFunc(func() { close(resumeCheck) })
			releaseWrite := sync.OnceFunc(func() { close(resumeWrite) })
			defer releaseCheck()
			defer releaseWrite()
			st.now = func() time.Time {
				afterCheck()
				<-resumeCheck
				return now
			}
			scopedFieldLockHooks.Store(mediaID, func() {
				afterWrite()
				<-resumeWrite
			})
			defer scopedFieldLockHooks.Delete(mediaID)
			filter := LibraryFilter{AllowedIDs: []LibraryID{libraryID}, Revealed: true}.
				WithWriteScope("profile-default", sessionID)
			result := make(chan error, 1)
			go func() {
				_, err := st.SetMediaFieldLock(ctx, mediaID, "summary", true, filter)
				result <- err
			}()
			assertRevocationWaits := func(stage string, reached <-chan struct{}) {
				t.Helper()
				select {
				case <-reached:
				case err := <-result:
					t.Fatalf("write returned before %s: %v", stage, err)
				case <-time.After(2 * time.Second):
					t.Fatalf("write did not reach %s", stage)
				}
				revocation, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
				defer cancel()
				if err := st.SetSessionRevealed(revocation, sessionID, false); !errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("revocation crossed the %s boundary: %v", stage, err)
				}
			}
			assertRevocationWaits("session check", checked)
			releaseCheck()
			assertRevocationWaits("uncommitted field write", writeReached)
			releaseWrite()
			if err := <-result; err != nil {
				t.Fatalf("write under policy lock: %v", err)
			}
			if err := st.SetSessionRevealed(ctx, sessionID, false); err != nil {
				t.Fatalf("revoke after the write: %v", err)
			}
			if _, err := st.SetMediaFieldLock(ctx, mediaID, "summary", false, filter); !errors.Is(err, errPlaneMediaNotFound) {
				t.Fatalf("write after revocation = %v", err)
			}
			if locked, err := st.MediaFieldLocks(ctx, mediaID, LibraryFilter{AllLibraries: true, Revealed: true}); err != nil || !slices.ContainsFunc(locked, func(lock MediaFieldLock) bool {
				return lock.Field == "summary" && lock.Locked
			}) {
				t.Fatalf("committed lock = %+v, %v", locked, err)
			}
		})
	}
}

func TestFreshHiddenUndoPreservesJournal(t *testing.T) {
	for _, name := range []string{"bulk edit", "entity merge"} {
		t.Run(name, func(t *testing.T) {
			st := openSeeded(t)
			ctx := t.Context()
			now := time.Now()
			full := LibraryFilter{AllLibraries: true, Revealed: true}
			const profile = "profile-default"
			const session = "session-revealed"
			stale := full.WithWriteScope(profile, session)
			fresh := LibraryFilter{AllowedIDs: []LibraryID{"library-local"}}.WithWriteScope(profile, session)
			var batch BulkOpBatch
			var err error
			if name == "entity merge" {
				if err := st.UpsertEntity(ctx, widgetEntity("undo-winner", "library-local")); err != nil {
					t.Fatal(err)
				}
				if err := st.UpsertEntity(ctx, widgetEntity("undo-loser", "library-archive")); err != nil {
					t.Fatal(err)
				}
				batch, err = st.MergeEntities(ctx, "undo-winner", "undo-loser", full, now)
			} else {
				batch, err = st.BulkEditApply(ctx, []MediaID{"media-archive"},
					[]MediaField{{Name: "genre", Type: EntityFieldText, Text: "edited"}}, full, now)
			}
			if err != nil || batch.Affected != 1 {
				t.Fatalf("prepare %s: %+v, %v", name, batch, err)
			}
			if _, err := st.SetProfileLibraries(ctx, profile, []LibraryID{"library-local"}); err != nil {
				t.Fatal(err)
			}
			unchanged := assertNoDatabaseCommit(t, st.catalogR)
			for _, filter := range []LibraryFilter{stale, fresh} {
				if _, err := st.UndoBatch(ctx, batch.ID, filter, now); err != ValidationError("batch not found") {
					t.Errorf("undo of hidden batch: %v", err)
				}
			}
			unchanged("catalog")
			if _, err := st.SetProfileLibraries(ctx, profile, []LibraryID{"library-local", "library-archive"}); err != nil {
				t.Fatal(err)
			}
			if undone, err := st.UndoBatch(ctx, batch.ID, stale, now); err != nil || undone.Affected != 1 {
				t.Fatalf("retry with restored access: %+v, %v", undone, err)
			}
		})
	}
}

func TestUndoBatchRefusesReplayAfterConcurrentClaim(t *testing.T) {
	st := openSeeded(t)
	ctx := t.Context()
	now := time.Now()
	const mediaID = "media-alpha"
	filter := LibraryFilter{AllLibraries: true}
	edit := []MediaField{{Name: "genre", Type: EntityFieldText, Text: "to undo"}}
	batch, err := st.BulkEditApply(ctx, []MediaID{mediaID}, edit, filter, now)
	if err != nil || batch.Affected != 1 {
		t.Fatalf("prepare bulk edit: %+v, %v", batch, err)
	}
	items, err := batchItems(ctx, st.catalogR, batch.ID)
	if err != nil || len(items) != 1 {
		t.Fatalf("prepare undo journal: %+v, %v", items, err)
	}
	tx, err := st.catalogW.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	waitCount := st.catalogW.Stats().WaitCount
	result := make(chan error, 1)
	go func() {
		_, err := st.UndoBatch(ctx, batch.ID, filter, now)
		result <- err
	}()
	// Once the second request waits for the writer it has read the pending
	// batch state. Finish the first replay and simulate an edit in between.
	deadline := time.Now().Add(2 * time.Second)
	for st.catalogW.Stats().WaitCount == waitCount {
		if time.Now().After(deadline) {
			t.Fatal("second undo did not reach the writer")
		}
		time.Sleep(time.Millisecond)
	}
	if err := undoBulkEditItemTx(ctx, tx, items[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE op_batch SET undone_at_ms = ? WHERE id = ?`, now.UnixMilli(), batch.ID); err != nil {
		t.Fatal(err)
	}
	edit[0].Text = "intervening edit"
	if err := upsertMediaFieldsBatchTx(ctx, tx, []MediaID{mediaID}, edit); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != ValidationError("batch already undone") {
		t.Errorf("second undo: %v", err)
	}
	fields, err := st.MediaFields(ctx, mediaID, filter)
	if err != nil || !slices.ContainsFunc(fields, func(field MediaField) bool {
		return field.Name == "genre" && field.Text == "intervening edit"
	}) {
		t.Fatalf("fields after second undo = %+v, %v", fields, err)
	}
}

func TestTrashMediaRejectsVisibleEncryptedTarget(t *testing.T) {
	st, media := seededEncryptedMedia(t, "private-trash-target")
	t.Cleanup(func() { _ = st.Close() })
	ctx := t.Context()
	filter := LibraryFilter{AllLibraries: true, Revealed: true}
	if _, err := st.Media(ctx, media.ID, filter); err != nil {
		t.Fatalf("encrypted target must be visible: %v", err)
	}
	unchanged := assertNoDatabaseCommit(t, st.eventsR)
	if moved, err := st.trashMediaReporting(ctx, media.ID, filter, time.Now()); moved || !errors.Is(err, errPlaneMediaNotFound) {
		t.Errorf("encrypted Trash = %v, %v", moved, err)
	}
	if _, err := st.Media(ctx, media.ID, filter); err != nil {
		t.Fatalf("encrypted target must stay live: %v", err)
	}
	unchanged("events")
}
