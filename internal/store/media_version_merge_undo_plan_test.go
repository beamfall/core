package store

import (
	"testing"
	"time"
)

// An undo that exits after its queue moves commit and before the catalog
// restore does leaves a persisted plan. Owner recovery reads the catalog
// batch: pending reverses the moves, undone keeps them (CORE-3752).
func TestVersionMergeUndoQueuePlanSettlesAtRestart(t *testing.T) {
	for _, tc := range []struct {
		name          string
		catalogCommit bool
		wantQueued    func(keep, drop MediaID) MediaID
	}{
		{"exit before the catalog commit", false, func(keep, _ MediaID) MediaID { return keep }},
		{"exit after the catalog commit", true, func(_, drop MediaID) MediaID { return drop }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			dir := migratedDataDir(t)
			opts := Options{SeedDevelopmentData: true}
			st, err := Open(ctx, dir, opts)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = st.Close() })
			filter := LibraryFilter{Revealed: true, AllLibraries: true}
			keep, drop, _, _ := splitTitle(t, st)
			insertRawQueueRow(t, st, "profile-default", 0, drop)
			now := time.Now().UTC()
			result, err := st.MergeSplitVersions(ctx, "library-local", []MediaID{keep, drop}, now)
			if err != nil || len(result.Merged) != 1 {
				t.Fatalf("merge = %+v err=%v", result, err)
			}
			if got := queuedMedia(t, st); len(got) != 1 || got[0] != keep {
				t.Fatalf("queue after merge = %v, want the survivor", got)
			}

			if tc.catalogCommit {
				// The undo completes, then the exit lands before the plan is cleared.
				if _, err := st.UndoBatch(ctx, result.BatchID, filter, now.Add(time.Minute)); err != nil {
					t.Fatal(err)
				}
				if rows := tableRows(t, st.eventsR, "version_merge_undo_queue"); rows != 0 {
					t.Fatalf("undo left %d plan rows", rows)
				}
			}
			// The events side of the undo: plan and move in one transaction.
			var entryID string
			var addedAtMS int64
			if err := st.eventsR.QueryRowContext(ctx, `SELECT entry_id, added_at_ms FROM play_queue WHERE profile_id = 'profile-default'`).Scan(&entryID, &addedAtMS); err != nil {
				t.Fatal(err)
			}
			move := queueMove{Profile: "profile-default", AddedAtMS: addedAtMS, EntryID: entryID}
			from, to := keep, drop
			if tc.catalogCommit {
				from, to = drop, keep
			}
			tx, err := st.eventsW.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := stageVersionMergeUndoMoveTx(ctx, tx, result.BatchID, move, from, to); err != nil {
				t.Fatal(err)
			}
			if !tc.catalogCommit {
				if err := repointQueueEntryTx(ctx, tx, move, keep, drop); err != nil {
					t.Fatal(err)
				}
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}

			for boot := range 2 {
				if err := st.Close(); err != nil {
					t.Fatal(err)
				}
				if st, err = Open(ctx, dir, opts); err != nil {
					t.Fatal(err)
				}
				if boot == 0 && tableRows(t, st.eventsR, "version_merge_undo_queue") != 1 {
					t.Fatal("ordinary open settled the undo plan before owner recovery")
				}
				if err := st.RecoverStartup(ctx); err != nil {
					t.Fatal(err)
				}
				if rows := tableRows(t, st.eventsR, "version_merge_undo_queue"); rows != 0 {
					t.Fatalf("boot %d: %d plan rows after recovery", boot, rows)
				}
				want := tc.wantQueued(keep, drop)
				if got := queuedMedia(t, st); len(got) != 1 || got[0] != want {
					t.Fatalf("boot %d: queue = %v, want %s", boot, got, want)
				}
			}
			if tc.catalogCommit {
				return
			}
			// The rolled-back undo stays retryable and lands the entry on the loser.
			if _, err := st.UndoBatch(ctx, result.BatchID, filter, now.Add(2*time.Minute)); err != nil {
				t.Fatalf("retry undo: %v", err)
			}
			if got := queuedMedia(t, st); len(got) != 1 || got[0] != drop {
				t.Fatalf("queue after retried undo = %v, want the restored Media", got)
			}
			if rows := tableRows(t, st.eventsR, "version_merge_undo_queue"); rows != 0 {
				t.Fatalf("retried undo left %d plan rows", rows)
			}
		})
	}
}

// Erasing a Profile, or one Media from it, drops that Profile's pending moves.
func TestPrivacyDeleteRemovesPendingVersionMergeUndoMoves(t *testing.T) {
	for _, scope := range []MyDataDeleteScope{MyDataDeleteAll, MyDataDeleteMedia} {
		t.Run(string(scope), func(t *testing.T) {
			st := openSeeded(t)
			ctx := t.Context()
			filter := LibraryFilter{Revealed: true, AllLibraries: true}
			keep, drop, _, _ := splitTitle(t, st)
			for _, profile := range []ProfileID{"profile-default", "profile-other"} {
				if _, err := st.eventsW.ExecContext(ctx, `
					INSERT INTO version_merge_undo_queue (batch_id, profile_id, entry_id, added_at_ms, from_media_id, to_media_id)
					VALUES ('batch-1', ?, 'entry-1', 1, ?, ?)
				`, profile, keep, drop); err != nil {
					t.Fatal(err)
				}
			}
			var mediaID MediaID
			if scope == MyDataDeleteMedia {
				mediaID = keep
			}
			if err := st.DeleteMyEngagement(ctx, "profile-default", scope, mediaID, filter); err != nil {
				t.Fatal(err)
			}
			var remaining []string
			rows, err := st.eventsR.QueryContext(ctx, `SELECT profile_id FROM version_merge_undo_queue`)
			if err != nil {
				t.Fatal(err)
			}
			for rows.Next() {
				var profile string
				if err := rows.Scan(&profile); err != nil {
					t.Fatal(err)
				}
				remaining = append(remaining, profile)
			}
			if err := rows.Close(); err != nil {
				t.Fatal(err)
			}
			if len(remaining) != 1 || remaining[0] != "profile-other" {
				t.Fatalf("pending moves after erasure = %v, want only the other Profile's", remaining)
			}
		})
	}
}
