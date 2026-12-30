package store

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

const undoScopeLibrary = LibraryID("library-local")

var (
	undoScopeFamilies = []string{"entity merge", "bulk edit", "version merge"}
	undoScopeChanges  = []string{"Reveal exited", "Library revoked", "Media grant revoked", "ceiling tightened", "device revoked", "session expired"}
)

// undoScopeFixture holds a Manager request bound to a Profile, session and
// device whose live policy a test changes between a write and its undo.
type undoScopeFixture struct {
	st      *Store
	profile ProfileID
	session SessionID
	device  DeviceID
	keep    MediaID
	drop    MediaID
	target  MediaID
	filter  LibraryFilter
	now     time.Time
}

func newUndoScopeFixture(t *testing.T, change string) *undoScopeFixture {
	t.Helper()
	ctx := t.Context()
	st := openSeeded(t)
	f := &undoScopeFixture{st: st, profile: "profile-default", session: "session-manager", device: "device-mac", now: time.Now().UTC()}
	if change == "Media grant revoked" {
		f.profile, f.session, f.device = "profile-managed", "session-managed", "device-tv"
		_, err := st.SetDeviceRole(ctx, f.device, DeviceRoleManager)
		writeScopeOK(t, err)
	}
	f.keep, f.drop, _, _ = splitTitle(t, st)
	revealed := change == "Reveal exited"
	writeScopeOK(t, st.UpdateLibraryRestricted(ctx, undoScopeLibrary, revealed))
	_, err := st.SetProfileLibraries(ctx, f.profile, []LibraryID{undoScopeLibrary})
	writeScopeOK(t, err)
	writeScopeOK(t, st.SetSessionRevealed(ctx, f.session, revealed))

	st.SetCertificationScales(map[string][]string{writeScopePlugin: {"low", "high"}})
	execWriteScopeSQL(t, st, `UPDATE library SET plugin_id = ? WHERE id = ?`, writeScopePlugin, undoScopeLibrary)
	for _, id := range []MediaID{f.keep, f.drop} {
		writeScopeOK(t, st.SetMediaFields(ctx, id, []MediaField{{Name: certificationField, Type: EntityFieldText, Text: "high"}}))
	}
	filter := LibraryFilter{AllowedIDs: []LibraryID{undoScopeLibrary}, Revealed: revealed}
	ceiling := ProfileCertificationCeiling{PluginID: writeScopePlugin, Ceiling: "high"}
	if change == "Media grant revoked" {
		// The low ceiling hides both copies; only the grants admit them.
		ceiling.Ceiling = "low"
		for i, id := range []MediaID{f.keep, f.drop} {
			execWriteScopeSQL(t, st, `INSERT INTO access_grant (id, profile_id, media_id, created_at_ms, updated_at_ms)
				VALUES (?, ?, ?, 0, 0)`, fmt.Sprintf("undo-grant-%d", i), f.profile, id)
		}
		filter.GrantedMediaIDs = []MediaID{f.keep, f.drop}
	}
	profile, err := st.SetProfileCertificationCeiling(ctx, f.profile, ceiling)
	writeScopeOK(t, err)
	filter.Certification = st.CertificationConstraints(profile.CertificationCeilings)
	f.filter = filter.WithWriteScope(f.profile, f.session, LibraryWriteManager)
	return f
}

// write applies one undoable batch of the family under the bound request.
func (f *undoScopeFixture) write(t *testing.T, family string) string {
	t.Helper()
	ctx := t.Context()
	switch family {
	case "entity merge":
		for _, id := range []EntityID{"winner", "loser", "spare-winner", "spare-loser"} {
			writeScopeOK(t, f.st.UpsertEntity(ctx, widgetEntity(id, undoScopeLibrary)))
		}
		writeScopeOK(t, f.st.UpsertEntityRelation(ctx, EntityRelation{FromEntityID: "loser", ToMediaID: f.keep, Name: "linked"}))
		batch, err := f.st.MergeEntities(ctx, "winner", "loser", f.filter, f.now)
		writeScopeOK(t, err)
		return batch.ID
	case "bulk edit":
		f.target = f.drop
		batch, err := f.st.BulkEditApply(ctx, []MediaID{f.target}, writeScopeFields, f.filter, f.now)
		writeScopeOK(t, err)
		return batch.ID
	case "version merge":
		merge, err := f.st.MergeSplitVersions(ctx, undoScopeLibrary, []MediaID{f.keep, f.drop}, f.now)
		writeScopeOK(t, err)
		if len(merge.Merged) != 1 {
			t.Fatalf("version merge folded %v, want one copy", merge.Merged)
		}
		f.target = merge.Merged[0]
		return merge.BatchID
	}
	t.Fatalf("unknown family %q", family)
	return ""
}

// change applies a live policy change and returns the refusal it causes.
func (f *undoScopeFixture) change(t *testing.T, change string) error {
	t.Helper()
	ctx := t.Context()
	switch change {
	case "Reveal exited":
		writeScopeOK(t, f.st.SetSessionRevealed(ctx, f.session, false))
	case "Library revoked":
		_, err := f.st.SetProfileLibraries(ctx, f.profile, nil)
		writeScopeOK(t, err)
	case "Media grant revoked":
		writeScopeOK(t, f.st.RevokeAccessGrant(ctx, f.profile, f.target))
	case "ceiling tightened":
		_, err := f.st.SetProfileCertificationCeiling(ctx, f.profile, ProfileCertificationCeiling{PluginID: writeScopePlugin, Ceiling: "low"})
		writeScopeOK(t, err)
	case "device revoked":
		writeScopeOK(t, f.st.RevokeDevice(ctx, f.device))
		return ErrDeviceRevoked
	case "session expired":
		execWriteScopeSQL(t, f.st, `UPDATE auth_session SET expires_at_ms = 1 WHERE id = ?`, f.session)
		return ErrSessionExpired
	default:
		t.Fatalf("unknown change %q", change)
	}
	return errUndoTargetHidden
}

func undoScopeUndoneAt(t *testing.T, st *Store, batchID string) int64 {
	t.Helper()
	var undoneAt int64
	writeScopeOK(t, st.catalogR.QueryRowContext(t.Context(), `SELECT undone_at_ms FROM op_batch WHERE id = ?`, batchID).Scan(&undoneAt))
	return undoneAt
}

// TestUndoWriteScopeRefusesHiddenTargetsAndKeepsJournalPending covers
// CORE-3753: each merge and undo family resolves the live scope inside its
// write transaction. A target the caller can no longer see refuses without a
// commit, and the journal stays pending for an authorized retry.
func TestUndoWriteScopeRefusesHiddenTargetsAndKeepsJournalPending(t *testing.T) {
	t.Parallel()
	for _, family := range undoScopeFamilies {
		for _, change := range undoScopeChanges {
			if family == "entity merge" && (change == "Media grant revoked" || change == "ceiling tightened") {
				continue // Entities carry no certification; Library revocation covers their grant.
			}
			t.Run(family+"/"+change, func(t *testing.T) {
				ctx := t.Context()
				f := newUndoScopeFixture(t, change)
				batchID := f.write(t, family)
				want := f.change(t, change)

				unchanged := assertWriteScopeUnchanged(t, f.st.catalogR, f.st.eventsR)
				if family == "entity merge" {
					mergeWant := want
					if errors.Is(want, errUndoTargetHidden) {
						mergeWant = errVisibleEntityNotFound
					}
					if _, err := f.st.MergeEntities(ctx, "spare-winner", "spare-loser", f.filter, f.now); !errors.Is(err, mergeWant) {
						t.Errorf("MergeEntities after %s = %v, want %v", change, err, mergeWant)
					}
				}
				if _, err := f.st.UndoBatch(ctx, batchID, f.filter, f.now.Add(time.Minute)); !errors.Is(err, want) {
					t.Errorf("UndoBatch after %s = %v, want %v", change, err, want)
				}
				unchanged()
				if got := undoScopeUndoneAt(t, f.st, batchID); got != 0 {
					t.Fatalf("refused undo marked the journal undone at %d", got)
				}

				owner := LibraryFilter{AllLibraries: true, Revealed: true}
				result, err := f.st.UndoBatch(ctx, batchID, owner, f.now.Add(2*time.Minute))
				if err != nil {
					t.Fatalf("authorized retry: %v", err)
				}
				if result.Affected != 1 {
					t.Fatalf("authorized retry reverted %d items, want 1", result.Affected)
				}
			})
		}
	}
}

// TestUndoWriteScopeSkipsMissingTargets: only a purged target is skipped; the
// undo still settles its journal.
func TestUndoWriteScopeSkipsMissingTargets(t *testing.T) {
	t.Parallel()
	for _, family := range undoScopeFamilies {
		t.Run(family, func(t *testing.T) {
			ctx := t.Context()
			f := newUndoScopeFixture(t, "")
			batchID := f.write(t, family)
			if family == "entity merge" {
				execWriteScopeSQL(t, f.st, `DELETE FROM entity WHERE id = 'loser'`)
			} else {
				execWriteScopeSQL(t, f.st, `DELETE FROM media WHERE id = ?`, f.target)
			}
			result, err := f.st.UndoBatch(ctx, batchID, f.filter, f.now.Add(time.Minute))
			if err != nil {
				t.Fatalf("UndoBatch with a purged target: %v", err)
			}
			if result.Affected != 0 {
				t.Fatalf("UndoBatch reverted %d items, want the purged one skipped", result.Affected)
			}
			if undoScopeUndoneAt(t, f.st, batchID) == 0 {
				t.Fatal("undo with a purged target left the journal pending")
			}
		})
	}
}

// TestUndoBatchConcurrentUndoReplaysOnce covers CORE-3749: two undos of one
// pending batch race, and exactly one claims and replays it. The loser gets
// the already-undone refusal and reverts nothing.
func TestUndoBatchConcurrentUndoReplaysOnce(t *testing.T) {
	t.Parallel()
	for _, family := range []string{"bulk edit", "entity merge", "version merge"} {
		t.Run(family, func(t *testing.T) {
			ctx := t.Context()
			f := newUndoScopeFixture(t, "")
			batchID := f.write(t, family)

			const racers = 2
			var ready, done sync.WaitGroup
			start := make(chan struct{})
			ready.Add(racers)
			done.Add(racers)
			results := make([]BulkOpBatch, racers)
			errs := make([]error, racers)
			for i := range racers {
				go func() {
					defer done.Done()
					ready.Done()
					<-start
					results[i], errs[i] = f.st.UndoBatch(ctx, batchID, f.filter, f.now.Add(time.Minute))
				}()
			}
			ready.Wait()
			close(start)
			done.Wait()

			wins, affected := 0, 0
			for i, err := range errs {
				switch {
				case err == nil:
					wins++
					affected += results[i].Affected
				case !strings.Contains(err.Error(), "batch already undone"):
					t.Errorf("racer %d: %v, want nil or batch already undone", i, err)
				}
			}
			if wins != 1 {
				t.Fatalf("%d undos succeeded, want exactly one (errs %v)", wins, errs)
			}
			if affected != 1 {
				t.Fatalf("replay reverted %d items in total, want 1", affected)
			}
			if undoScopeUndoneAt(t, f.st, batchID) == 0 {
				t.Fatal("winning undo left the journal pending")
			}
		})
	}
}

// TestUndoVersionMergeUsesOneInstantForDeadlineAndCommit expires the session
// between the undo's deadline check and its catalog commit: the commit must
// judge the same instant, so the queue repoints and the catalog restore land
// together rather than leaving the repoints to a best-effort revert (CORE-3767).
func TestUndoVersionMergeUsesOneInstantForDeadlineAndCommit(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newUndoScopeFixture(t, "")
	insertRawQueueRow(t, f.st, f.profile, 0, f.drop)
	batchID := f.write(t, "version merge")
	if got := queuedMedia(t, f.st); len(got) != 1 || got[0] != f.keep {
		t.Fatalf("queue after merge = %v, want %s", got, f.keep)
	}
	now := f.now
	deadline := now.Add(time.Minute)
	f.st.now = func() time.Time { return now }
	execWriteScopeSQL(t, f.st, `UPDATE auth_session SET expires_at_ms = ? WHERE id = ?`, timeToMillis(deadline), f.session)
	f.st.libraryWriteCommitHook = func() { now = deadline }
	if _, err := f.st.UndoBatch(ctx, batchID, f.filter, now); err != nil {
		t.Fatalf("UndoBatch with the session expiring after its deadline check: %v", err)
	}
	if _, err := f.st.Media(ctx, f.drop, f.filter); err != nil {
		t.Fatalf("restored copy missing after undo: %v", err)
	}
	if got := queuedMedia(t, f.st); len(got) != 1 || got[0] != f.drop {
		t.Fatalf("queue after undo = %v, want restored %s", got, f.drop)
	}
	if n := tableRows(t, f.st.eventsR, "version_merge_undo_queue"); n != 0 {
		t.Fatalf("undo left %d pending queue moves", n)
	}
}
