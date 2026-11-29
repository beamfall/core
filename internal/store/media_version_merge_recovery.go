package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

func (s *Store) recoverVersionCopyEngagement(ctx context.Context) error {
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `
		SELECT b.id, b.created_at_ms, json_extract(i.prior_state, '$.engagementLibraryId'),
		  EXISTS (SELECT 1 FROM media_insert_seq
		          WHERE seq = json_extract(i.prior_state, '$.survivorInsertSeq')
		            AND media_id = json_extract(i.prior_state, '$.survivor'))
		FROM op_batch b JOIN op_batch_item i ON i.batch_id = b.id
		WHERE b.kind = ? AND b.undone_at_ms = 0
		  AND json_extract(i.prior_state, '$.engagementLibraryId') IS NOT NULL
		ORDER BY b.rowid, i.seq
	`, opKindMergeVersion)
	if err != nil {
		return err
	}
	type pendingMerge struct {
		batchID      string
		atMS         int64
		library      LibraryID
		sameSurvivor bool
	}
	var pending []pendingMerge
	for rows.Next() {
		var merge pendingMerge
		if err := rows.Scan(&merge.batchID, &merge.atMS, &merge.library, &merge.sameSurvivor); err != nil {
			return errors.Join(err, rows.Close())
		}
		pending = append(pending, merge)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, merge := range pending {
		if merge.sameSurvivor {
			if err := s.finishVersionCopyEngagement(ctx, merge.batchID, merge.library, time.UnixMilli(merge.atMS)); err != nil {
				return fmt.Errorf("recover Version merge %s: %w", merge.batchID, err)
			}
		}
		if err := clearVersionCopyEngagement(ctx, tx, merge.batchID); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	// Discard staging without a matching committed merge and survivor identity.
	_, err = s.eventsW.ExecContext(ctx, "DELETE FROM version_merge_playback")
	return err
}

// Stage before the catalog commit. Recovery ignores rows without a committed
// catalog batch, and erasure can remove rows without consulting the catalog.
func (s *Store) stageVersionMergePlayback(ctx context.Context, batchID string, from, to MediaID) error {
	tx, err := s.eventsW.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	events, err := versionMergeProgressEventsTx(ctx, tx, from, to, true)
	if err != nil {
		return err
	}
	for _, event := range events {
		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO version_merge_playback (batch_id, profile_id, source_id, media_id, payload)
			VALUES (?, ?, ?, ?, ?)
		`, batchID, event.ProfileID, from, to, string(payload)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func applyPendingVersionMergePlayback(ctx context.Context, tx *sql.Tx, batchID string) error {
	rows, err := tx.QueryContext(ctx, "DELETE FROM version_merge_playback WHERE batch_id = ? RETURNING payload", batchID)
	if err != nil {
		return err
	}
	var events []playbackProjectionEvent
	for rows.Next() {
		var payload string
		var event playbackProjectionEvent
		if err := rows.Scan(&payload); err != nil {
			return errors.Join(err, rows.Close())
		}
		if err := json.Unmarshal([]byte(payload), &event); err != nil {
			return errors.Join(err, rows.Close())
		}
		events = append(events, event)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, event := range events {
		if err := recordVersionMergeProgressTx(ctx, tx, event); err != nil {
			return err
		}
	}
	return nil
}

// The activity acknowledgement commits with the playback delta. Favorites,
// ratings, watchlist and queue changes are only attempted by the initial write.
func (s *Store) finishVersionCopyEngagement(ctx context.Context, batchID string, libraryID LibraryID, now time.Time) error {
	tx, err := s.eventsW.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := applyPendingVersionMergePlayback(ctx, tx, batchID); err != nil {
		return err
	}
	// The activity lookup only deduplicates the audit entry. Pending rows
	// themselves determine which playback contributions to apply.
	var audited bool
	if err := tx.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM activity_entry WHERE action = ? AND target_id = ?)
	`, ActivityMediaMerge, batchID).Scan(&audited); err != nil {
		return err
	}
	if audited {
		return tx.Commit()
	}
	if err := appendActivitySQL(ctx, tx, ActivityEntry{
		OccurredAt: now, Action: ActivityMediaMerge, TargetType: "batch",
		TargetID: batchID, LibraryID: libraryID, OperationID: batchID,
	}); err != nil {
		return err
	}
	return tx.Commit()
}

func clearVersionCopyEngagement(ctx context.Context, db sqlExecer, batchID string) error {
	_, err := db.ExecContext(ctx, `
		UPDATE op_batch_item SET prior_state = json_remove(prior_state, '$.engagementLibraryId', '$.survivorInsertSeq')
		WHERE batch_id = ? AND json_extract(prior_state, '$.engagementLibraryId') IS NOT NULL
	`, batchID)
	return err
}

type versionMergeUndoQueue struct {
	Loser    MediaID
	Survivor MediaID
	LoserSeq int64
	Moves    []queueMove
}

// Erase the pending moves in the same events transaction as the queue rows.
// Before recovery the entry can still point to the survivor, so deleting by
// the queue's current Media ID alone cannot erase the move to the loser.
func deleteVersionUndoQueueMoves(ctx context.Context, tx *sql.Tx, profileID ProfileID, mediaID MediaID) error {
	rows, err := tx.QueryContext(ctx, `SELECT batch_id, payload FROM version_merge_undo`)
	if err != nil {
		return err
	}
	defer rows.Close()
	updates := make(map[string][]versionMergeUndoQueue)
	for rows.Next() {
		var batchID, payload string
		if err := rows.Scan(&batchID, &payload); err != nil {
			return err
		}
		var plan []versionMergeUndoQueue
		if err := json.Unmarshal([]byte(payload), &plan); err != nil {
			return err
		}
		for i := range plan {
			entry := &plan[i]
			if mediaID != "" && mediaID != entry.Loser && mediaID != entry.Survivor {
				continue
			}
			before := len(entry.Moves)
			entry.Moves = slices.DeleteFunc(entry.Moves, func(move queueMove) bool { return move.Profile == profileID })
			if len(entry.Moves) != before {
				updates[batchID] = plan
			}
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for batchID, plan := range updates {
		plan = slices.DeleteFunc(plan, func(entry versionMergeUndoQueue) bool { return len(entry.Moves) == 0 })
		payload, err := json.Marshal(plan)
		if err != nil {
			return err
		}
		// Keep the batch marker so recovery still clears its playback staging.
		if _, err := tx.ExecContext(ctx, `UPDATE version_merge_undo SET payload = ? WHERE batch_id = ?`, string(payload), batchID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) stageVersionMergeUndo(ctx context.Context, catalog *sql.Tx, batchID string, restored []versionMergeRestored) error {
	var queueMoved bool
	// Only the original merge activity certifies queue moves. Playback-only
	// merge recovery uses the batch ID as its activity operation ID.
	if err := s.eventsR.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM activity_entry WHERE action = ? AND target_id = ? AND operation_id IS NULL)
	`, ActivityMediaMerge, batchID).Scan(&queueMoved); err != nil {
		return err
	}
	var plan []versionMergeUndoQueue
	if queueMoved {
		for _, item := range restored {
			if len(item.state.Queue) == 0 {
				continue
			}
			entry := versionMergeUndoQueue{Loser: item.loser, Survivor: item.state.Survivor, Moves: item.state.Queue}
			if err := catalog.QueryRowContext(ctx, `SELECT seq FROM media_insert_seq WHERE media_id = ?`, item.loser).Scan(&entry.LoserSeq); err != nil {
				return err
			}
			plan = append(plan, entry)
		}
	}
	payload, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	_, err = s.eventsW.ExecContext(ctx, `
		INSERT INTO version_merge_undo(batch_id, payload) VALUES (?, ?)
		ON CONFLICT(batch_id) DO UPDATE SET payload = excluded.payload
	`, batchID, string(payload))
	return err
}

func (s *Store) recoverVersionMergeUndos(ctx context.Context) error {
	rows, err := s.eventsR.QueryContext(ctx, `SELECT batch_id FROM version_merge_undo`)
	if err != nil {
		return err
	}
	var batches []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return errors.Join(err, rows.Close())
		}
		batches = append(batches, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, id := range batches {
		if err := s.finishVersionMergeUndo(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// Hold the catalog writer while checking the restored Media and consuming the
// events plan. An interrupted catalog restore leaves the queue untouched.
func (s *Store) finishVersionMergeUndo(ctx context.Context, batchID string) error {
	catalog, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer catalog.Rollback()
	var restored bool
	if err := catalog.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM op_batch WHERE id = ? AND kind = ? AND undone_at_ms != 0)
	`, batchID, opKindMergeVersion).Scan(&restored); err != nil {
		return err
	}
	events, err := s.eventsW.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer events.Rollback()
	var payload string
	err = events.QueryRowContext(ctx, `DELETE FROM version_merge_undo WHERE batch_id = ? RETURNING payload`, batchID).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if restored {
		var plan []versionMergeUndoQueue
		if err := json.Unmarshal([]byte(payload), &plan); err != nil {
			return err
		}
		for _, entry := range plan {
			var live bool
			if err := catalog.QueryRowContext(ctx, `
				SELECT EXISTS (SELECT 1 FROM media m JOIN media_insert_seq i ON i.media_id = m.id
				               JOIN library l ON l.id = m.library_id
				               WHERE m.id = ? AND i.seq = ? AND m.trashed_at_ms IS NULL
				                 AND l.trashed_at_ms IS NULL AND l.encrypted = 0)
			`, entry.Loser, entry.LoserSeq).Scan(&live); err != nil {
				return err
			}
			if !live {
				continue
			}
			for _, move := range entry.Moves {
				if err := repointQueueEntryTx(ctx, events, move, entry.Survivor, entry.Loser); err != nil {
					return err
				}
			}
		}
		if _, err := events.ExecContext(ctx, `DELETE FROM version_merge_playback WHERE batch_id = ?`, batchID); err != nil {
			return err
		}
	}
	return events.Commit()
}
