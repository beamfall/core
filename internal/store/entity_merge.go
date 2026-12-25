package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Entity merge + trash (FEAT-6 / ADR-0005 §3, sharing the ADR-0009 §6 batch-undo
// envelope). MergeEntities folds a loser Entity into a winner of the same Kind:
// every relation row touching the loser is re-pointed to the winner (colliding
// rows deduped against the unique indexes, self-loops dropped), then the loser
// is TRASHED — recoverable, never hard-deleted (hard invariant #6). The whole
// thing is ONE op-batch = ONE undo unit: UndoBatch replays the journaled prior
// relation rows of both entities and restores the loser from Trash.
//
// The journal item lives in op_batch_entity_item (0058), the entity arm of the
// 0037 journal — that table's media_id is NOT NULL, so an entity merge could not
// ride it. The op_batch parent row is shared; UndoBatch reads both arms.

// opKindMergeEntity is the op_batch.kind for an entity merge — distinct from the
// Media-cluster opKindMerge so UndoBatch routes it to the entity-item replay.
const opKindMergeEntity = "merge-entity"

// ErrOperatorRelationUndoConflict indicates a newer operator edit owns rows
// that a historical merge snapshot would otherwise overwrite.
const ErrOperatorRelationUndoConflict = ValidationError("entity merge undo would replace a later operator relation edit")

// ErrLaterEntityMergeUndoConflict indicates a later un-undone entity merge
// touched either the winner or loser of this batch, so undoing out of order
// would drop or duplicate relations.
const ErrLaterEntityMergeUndoConflict = ValidationError("an entity in this merge was part of a later merge; undo that merge first")

// entityRelationRow is one entity_relation row captured for the merge journal:
// every column, so undo re-inserts it verbatim. Exactly one of ToEntityID /
// ToMediaID is non-empty (the table's CHECK); SortOrder is nil when unordered
// and Writer is nil for an operator's or unattributed row (CORE-3152).
type entityRelationRow struct {
	FromEntityID   EntityID `json:"from"`
	Relation       string   `json:"rel"`
	ToEntityID     EntityID `json:"toEntity,omitempty"`
	ToMediaID      MediaID  `json:"toMedia,omitempty"`
	Attributes     *string  `json:"attrs,omitempty"`
	SortOrder      *int64   `json:"sort,omitempty"`
	Writer         *string  `json:"writer,omitempty"`
	LockActivityID *string  `json:"lockActivityID,omitempty"`
	LockedAtMS     *int64   `json:"lockedAtMS,omitempty"`
	LockOne        bool     `json:"lockOne,omitempty"`
}

// entityMergeItemState is the per-loser merge journal snapshot: the winner's id,
// every relation row that touched the loser OR the winner before the merge, plus
// the loser's trashed flag. Undo deletes all rows touching either entity,
// re-inserts both snapshots verbatim, and un-trashes the loser — an exact
// reversal regardless of which loser rows were deduped away or dropped as
// self-loops on apply. WinnerID is journaled, never inferred from the rows: a
// loser row pointing at an unrelated Entity would otherwise be mistaken for the
// winner and have its relations wiped (CORE-0743). Journals written before the
// field existed carry no WinnerID and are refused on undo.
type entityMergeItemState struct {
	WinnerID           EntityID            `json:"winner,omitempty"`
	LoserRelations     []entityRelationRow `json:"loserRelations"`
	WinnerRelations    []entityRelationRow `json:"winnerRelations"`
	Trashed            bool                `json:"trashed"`
	RelationActivityID int64               `json:"relationActivityID,omitempty"`
}

// TrashEntity soft-deletes one Entity (hard invariant #6): it is hidden from
// every reveal-filtered read and listing but its rows survive for restore. The
// Library must be visible to the caller; an already-trashed or invisible/missing
// Entity is "entity not found" (no existence oracle past the Reveal contract).
func (s *Store) TrashEntity(ctx context.Context, id EntityID, filter LibraryFilter, now time.Time) error {
	if id == "" {
		return ValidationError("entity id is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	if _, err := s.visibleEntitySQL(ctx, id, filter); err != nil {
		return err
	}
	// Entity trash writes the shared catalog only, as Media trash does: an
	// Entity on an encrypted Library's plane updates no row here, and that is
	// refused as not found rather than reported as success (CORE-0748).
	result, err := s.catalogW.ExecContext(ctx,
		`UPDATE entity SET trashed_at_ms = ? WHERE id = ? AND trashed_at_ms IS NULL`,
		timeToMillis(now.UTC()), id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return errVisibleEntityNotFound
	}
	return nil
}

// RestoreEntity reverses TrashEntity, returning a trashed Entity to live state.
// It bypasses visibleEntitySQL (which hides trashed rows) and instead confirms
// the Library is visible directly — a trashed Entity is invisible to the read
// path by design, so restore re-derives visibility from the Library.
func (s *Store) RestoreEntity(ctx context.Context, id EntityID, filter LibraryFilter) error {
	if id == "" {
		return ValidationError("entity id is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	var libraryID LibraryID
	var restricted int
	err := s.catalogR.QueryRowContext(ctx, `
		SELECT e.library_id, l.is_restricted
		FROM entity e JOIN library l ON l.id = e.library_id
		WHERE e.id = ?
	`, id).Scan(&libraryID, &restricted)
	if errors.Is(err, sql.ErrNoRows) {
		return ValidationError("entity not found")
	}
	if err != nil {
		return err
	}
	if !libraryVisible(Library{ID: libraryID, IsRestricted: restricted != 0}, filter) {
		return ValidationError("entity not found")
	}
	_, err = s.catalogW.ExecContext(ctx,
		`UPDATE entity SET trashed_at_ms = NULL WHERE id = ?`, id)
	return err
}

// MergeEntities folds loserID into winnerID: both must be live,
// visible, and of the SAME Kind. Every entity_relation row touching the loser is
// re-pointed to the winner (deduped against the unique indexes, self-loops
// dropped), then the loser is trashed. Recorded as one op-batch (kind
// "merge-entity") so UndoBatch reverses the whole merge. Returns the batch id
// (the undo handle); the affected count is 1 (the trashed loser).
func (s *Store) MergeEntities(ctx context.Context, winnerID, loserID EntityID, filter LibraryFilter, now time.Time) (BulkOpBatch, error) {
	return s.mergeEntities(ctx, winnerID, loserID, filter, now, false)
}

func (s *Store) mergeEntities(ctx context.Context, winnerID, loserID EntityID, filter LibraryFilter, now time.Time, titleFold bool) (BulkOpBatch, error) {
	if winnerID == "" || loserID == "" {
		return BulkOpBatch{}, ValidationError("winner and loser entity ids are required")
	}
	if winnerID == loserID {
		return BulkOpBatch{}, ValidationError("cannot merge an entity into itself")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return BulkOpBatch{}, err
	}

	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return BulkOpBatch{}, err
	}
	defer tx.Rollback()
	// Both entities and the merge journal live on the shared catalog, so the
	// live scope and both entities are read under the catalog writer.
	live, err := s.liveLibraryWriteFilter(ctx, tx, filter)
	if err != nil {
		return BulkOpBatch{}, err
	}
	winner, err := visibleEntityTx(ctx, tx, winnerID, live)
	if err != nil {
		return BulkOpBatch{}, err
	}
	loser, err := visibleEntityTx(ctx, tx, loserID, live)
	if err != nil {
		return BulkOpBatch{}, err
	}
	if winner.Kind != loser.Kind {
		return BulkOpBatch{}, ValidationError("cannot merge entities of different kinds")
	}

	loserRows, err := entityRelationRowsTx(ctx, tx, loserID)
	if err != nil {
		return BulkOpBatch{}, err
	}
	winnerRows, err := entityRelationRowsTx(ctx, tx, winnerID)
	if err != nil {
		return BulkOpBatch{}, err
	}

	// Automatic title folding must leave an operator's selected Entity
	// in place, even when it has the same folded title as a derived Entity.
	if titleFold {
		for _, row := range loserRows {
			if row.LockedAtMS != nil {
				return BulkOpBatch{}, nil
			}
		}
	}
	var relationActivityID int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM media_relation_activity`).Scan(&relationActivityID); err != nil {
		return BulkOpBatch{}, err
	}

	state, err := json.Marshal(entityMergeItemState{
		WinnerID:           winnerID,
		LoserRelations:     loserRows,
		WinnerRelations:    winnerRows,
		Trashed:            true,
		RelationActivityID: relationActivityID,
	})
	if err != nil {
		return BulkOpBatch{}, err
	}

	// Re-point: drop every loser-touching row, then re-insert each as the
	// winner-pointing form. INSERT OR IGNORE dedups against the unique indexes
	// (a collision with a winner row the merge would duplicate is silently
	// dropped — invariant: one winner row per (from, rel, to)). A row that would
	// become a self-loop after re-pointing (winner relating to itself) is dropped.
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM entity_relation WHERE from_entity_id = ? OR to_entity_id = ?`,
		loserID, loserID); err != nil {
		return BulkOpBatch{}, err
	}
	for _, row := range loserRows {
		from := row.FromEntityID
		if from == loserID {
			from = winnerID
		}
		toEntity := row.ToEntityID
		if toEntity == loserID {
			toEntity = winnerID
		}
		// Self-loop after re-point (entity-target row whose both ends are now the
		// winner) carries no meaning — drop it.
		if row.ToMediaID == "" && from == toEntity {
			continue
		}
		row.FromEntityID, row.ToEntityID = from, toEntity
		// An operator's merge owns the re-pointed row: automated cleanup must
		// not remove it as a scraper's link. Undo restores the original writer.
		row.Writer = nil
		if err := insertMergedEntityRelationTx(ctx, tx, row); err != nil {
			return BulkOpBatch{}, err
		}
	}

	// Soft-delete the loser (audited Trash, invariant #6).
	if _, err := tx.ExecContext(ctx,
		`UPDATE entity SET trashed_at_ms = ? WHERE id = ?`,
		timeToMillis(now.UTC()), loserID); err != nil {
		return BulkOpBatch{}, err
	}
	// Drop the loser's FTS document so a trashed entity can never surface in
	// search (the read-side trash filter covers the join, this keeps the index
	// honest); UndoBatch's restore resyncs it.
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM entity_fts WHERE entity_id = ?`, loserID); err != nil {
		return BulkOpBatch{}, err
	}

	batchID, err := newBatchID()
	if err != nil {
		return BulkOpBatch{}, err
	}
	if err := insertBatchTx(ctx, tx, batchID, opKindMergeEntity, now); err != nil {
		return BulkOpBatch{}, err
	}
	if err := appendBatchEntityItemTx(ctx, tx, batchID, 0, loserID, state); err != nil {
		return BulkOpBatch{}, err
	}
	if titleFold {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO server_config(key, value, updated_at_ms) VALUES (?, ?, ?)`,
			titleFoldUnrecordedPrefix+batchID, string(loser.LibraryID), timeToMillis(now.UTC())); err != nil {
			return BulkOpBatch{}, err
		}
	}
	if err := s.commitLibraryWrite(tx, live); err != nil {
		return BulkOpBatch{}, err
	}
	return BulkOpBatch{ID: batchID, Kind: opKindMergeEntity, Affected: 1}, nil
}

// undoEntityMergeBatch reverses an entity-merge batch (op_batch.kind
// "merge-entity"): it replays the entity arm of the journal, restoring each
// loser's prior relation rows and un-trashing it, then marks the batch undone so
// it can never be undone twice. The loser's visibility is re-derived from its
// Library (a trashed entity is invisible to the read path by design, so the
// Reveal check rides the Library, like RestoreEntity), under the live scope
// resolved inside the write transaction. A purged loser is skipped; a loser or
// winner that exists but is hidden refuses the undo and leaves the journal
// pending for an authorized retry.
func (s *Store) undoEntityMergeBatch(ctx context.Context, batchID string, filter LibraryFilter, now time.Time) (BulkOpBatch, error) {
	items, err := batchEntityItems(ctx, s.catalogR, batchID)
	if err != nil {
		return BulkOpBatch{}, err
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return BulkOpBatch{}, err
	}
	defer tx.Rollback()

	if err := claimUndoBatchTx(ctx, tx, batchID, now); err != nil {
		return BulkOpBatch{}, err
	}
	live, err := s.liveLibraryWriteFilter(ctx, tx, filter)
	if err != nil {
		return BulkOpBatch{}, err
	}
	reverted := 0
	for _, item := range items {
		ok, err := undoEntityTargetTx(ctx, tx, item.EntityID, live)
		if err != nil {
			return BulkOpBatch{}, err
		}
		if !ok {
			continue
		}
		if err := undoMergeEntityItemTx(ctx, tx, s, batchID, item, live); err != nil {
			return BulkOpBatch{}, err
		}
		reverted++
	}
	if err := s.commitLibraryWrite(tx, live); err != nil {
		return BulkOpBatch{}, err
	}
	return BulkOpBatch{ID: batchID, Kind: opKindMergeEntity, Affected: reverted}, nil
}

// entityLibraryVisibleTx reports whether an Entity's Library is visible to the
// filter, inside a transaction, regardless of the Entity's trash state — the
// restore-time visibility check (a trashed loser is hidden from visibleEntitySQL
// by design, so undo re-derives the Reveal decision from the Library). A missing
// Entity returns sql.ErrNoRows so undo can tell it from a hidden one.
func entityLibraryVisibleTx(ctx context.Context, tx *sql.Tx, id EntityID, filter LibraryFilter) (bool, error) {
	var libraryID LibraryID
	var restricted int
	err := tx.QueryRowContext(ctx, `
		SELECT e.library_id, l.is_restricted
		FROM entity e JOIN library l ON l.id = e.library_id
		WHERE e.id = ?
	`, id).Scan(&libraryID, &restricted)
	if err != nil {
		return false, err
	}
	return libraryVisible(Library{ID: libraryID, IsRestricted: restricted != 0}, filter), nil
}

// entityRelationRowsTx loads every entity_relation row that touches the entity
// in either role (from or to), inside a transaction, for the merge journal.
func entityRelationRowsTx(ctx context.Context, tx *sql.Tx, id EntityID) ([]entityRelationRow, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT from_entity_id, relation, to_entity_id, to_media_id, attributes, sort_order, writer,
		       operator_lock_activity_id, operator_locked_at_ms, operator_lock_one
		FROM entity_relation
		WHERE from_entity_id = ? OR to_entity_id = ?
	`, id, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []entityRelationRow
	for rows.Next() {
		var row entityRelationRow
		var toEntity, attrs sql.NullString
		var toMedia sql.NullString
		var sortOrder sql.NullInt64
		var writer sql.NullString
		if err := rows.Scan(&row.FromEntityID, &row.Relation, &toEntity, &toMedia, &attrs, &sortOrder, &writer,
			&row.LockActivityID, &row.LockedAtMS, &row.LockOne); err != nil {
			return nil, err
		}
		if toEntity.Valid {
			row.ToEntityID = EntityID(toEntity.String)
		}
		if toMedia.Valid {
			row.ToMediaID = MediaID(toMedia.String)
		}
		if attrs.Valid {
			value := attrs.String
			row.Attributes = &value
		}
		if sortOrder.Valid {
			value := sortOrder.Int64
			row.SortOrder = &value
		}
		if writer.Valid {
			value := writer.String
			row.Writer = &value
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// appendBatchEntityItemTx writes one row to the entity arm of the journal
// (op_batch_entity_item, 0058) — the entity sibling of appendBatchItemTx.
func appendBatchEntityItemTx(ctx context.Context, tx *sql.Tx, batchID string, seq int, entityID EntityID, priorState []byte) error {
	_, err := tx.ExecContext(ctx,
		`INSERT INTO op_batch_entity_item(batch_id, seq, entity_id, prior_state) VALUES (?, ?, ?, ?)`,
		batchID, seq, entityID, string(priorState))
	return err
}

// opBatchEntityItem is one entity-arm journal row read back for undo.
type opBatchEntityItem struct {
	Seq        int
	EntityID   EntityID
	PriorState string
}

// batchEntityItems reads the entity arm of a batch's journal, ordered by seq.
func batchEntityItems(ctx context.Context, db *sql.DB, batchID string) ([]opBatchEntityItem, error) {
	rows, err := db.QueryContext(ctx,
		`SELECT seq, entity_id, prior_state FROM op_batch_entity_item WHERE batch_id = ? ORDER BY seq`, batchID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []opBatchEntityItem
	for rows.Next() {
		var item opBatchEntityItem
		if err := rows.Scan(&item.Seq, &item.EntityID, &item.PriorState); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// undoMergeEntityItemTx reverses one entity merge (the inverse of MergeEntities),
// inside the undo transaction: delete every relation row now touching the winner
// or loser, re-insert both entities' journaled prior rows verbatim, un-trash the
// loser, and resync its FTS document. Visibility was re-confirmed by UndoBatch.
func undoMergeEntityItemTx(ctx context.Context, tx *sql.Tx, s *Store, batchID string, item opBatchEntityItem, live LibraryFilter) error {
	var state entityMergeItemState
	if err := json.Unmarshal([]byte(item.PriorState), &state); err != nil {
		return err
	}
	loserID := item.EntityID
	winnerID := state.WinnerID
	// A journal without the winner (written before it was recorded) cannot name
	// the pair to reverse; guessing could wipe an unrelated Entity's relations, so
	// refuse and let the caller's transaction roll back untouched.
	if winnerID == "" || winnerID == loserID {
		return ValidationError("entity merge journal does not record its winner; undo refused")
	}
	// Undo rewrites the winner's relations too, so a hidden winner refuses.
	if _, err := undoEntityTargetTx(ctx, tx, winnerID, live); err != nil {
		return err
	}

	// Undoing an earlier merge out of order while a later merge merges either
	// entity, or merges an entity referenced by this batch's saved relations
	// (or vice versa), would wipe the later merge's relations or leave live
	// relations attached to a trashed entity. Two merges that only share an
	// untouched neighbor (e.g. a->x, b->x; merge a->c, merge b->d) affect
	// disjoint rows and may undo in either order.
	pairJSON, err := json.Marshal([]EntityID{loserID, winnerID})
	if err != nil {
		return err
	}
	touchedSet := map[EntityID]struct{}{loserID: {}, winnerID: {}}
	for _, row := range state.WinnerRelations {
		if row.FromEntityID != "" {
			touchedSet[row.FromEntityID] = struct{}{}
		}
		if row.ToEntityID != "" {
			touchedSet[row.ToEntityID] = struct{}{}
		}
	}
	for _, row := range state.LoserRelations {
		if row.FromEntityID != "" {
			touchedSet[row.FromEntityID] = struct{}{}
		}
		if row.ToEntityID != "" {
			touchedSet[row.ToEntityID] = struct{}{}
		}
	}
	touched := make([]EntityID, 0, len(touchedSet))
	for id := range touchedSet {
		touched = append(touched, id)
	}
	touchedJSON, err := json.Marshal(touched)
	if err != nil {
		return err
	}
	var laterMerge bool
	if err := tx.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM op_batch b
			JOIN op_batch_entity_item i ON i.batch_id = b.id
			WHERE b.rowid > (SELECT rowid FROM op_batch WHERE id = ?)
			  AND b.kind = ?
			  AND b.undone_at_ms = 0
			  AND (
			      i.entity_id IN (SELECT value FROM json_each(?))
			      OR json_extract(i.prior_state, '$.winner') IN (SELECT value FROM json_each(?))
			      OR EXISTS (
			          SELECT 1 FROM json_each(i.prior_state, '$.winnerRelations') r
			          WHERE json_extract(r.value, '$.from') IN (SELECT value FROM json_each(?))
			             OR json_extract(r.value, '$.toEntity') IN (SELECT value FROM json_each(?))
			      )
			      OR EXISTS (
			          SELECT 1 FROM json_each(i.prior_state, '$.loserRelations') r
			          WHERE json_extract(r.value, '$.from') IN (SELECT value FROM json_each(?))
			             OR json_extract(r.value, '$.toEntity') IN (SELECT value FROM json_each(?))
			      )
			  )
		)
	`, batchID, opKindMergeEntity, string(touchedJSON), string(touchedJSON),
		string(pairJSON), string(pairJSON), string(pairJSON), string(pairJSON)).Scan(&laterMerge); err != nil {
		return err
	}
	if laterMerge {
		return ErrLaterEntityMergeUndoConflict
	}
	var winnerTrashed bool
	err = tx.QueryRowContext(ctx, `
		SELECT trashed_at_ms IS NOT NULL FROM entity WHERE id = ?
	`, winnerID).Scan(&winnerTrashed)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if winnerTrashed {
		return ValidationError("entity merge winner is in Trash; restore it before undoing the merge")
	}

	// A later operator write wins over this historical snapshot, including
	// a removal that left no row to test for an active lock.
	var changed bool
	if err := tx.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM media_relation_activity a, json_each(a.before_rows) b
			WHERE a.id > ? AND json_extract(b.value, '$.entityID') IN (?, ?)
			UNION ALL
			SELECT 1 FROM media_relation_activity a, json_each(a.after_rows) b
			WHERE a.id > ? AND json_extract(b.value, '$.entityID') IN (?, ?)
			UNION ALL
			SELECT 1 FROM media_relation_activity a, json_each(?, '$.winnerRelations') b
			WHERE a.id > ? AND a.media_id = json_extract(b.value, '$.toMedia')
			  AND a.relation = json_extract(b.value, '$.rel')
			UNION ALL
			SELECT 1 FROM media_relation_activity a, json_each(?, '$.loserRelations') b
			WHERE a.id > ? AND a.media_id = json_extract(b.value, '$.toMedia')
			  AND a.relation = json_extract(b.value, '$.rel')
		)
	`, state.RelationActivityID, loserID, winnerID, state.RelationActivityID, loserID, winnerID,
		item.PriorState, state.RelationActivityID, item.PriorState, state.RelationActivityID).Scan(&changed); err != nil {
		return err
	}
	if changed {
		return ErrOperatorRelationUndoConflict
	}

	// Clear the post-merge rows for both entities, then restore the exact prior
	// sets. Deleting by both endpoints covers winner rows the merge created.
	for _, id := range []EntityID{loserID, winnerID} {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM entity_relation WHERE from_entity_id = ? OR to_entity_id = ?`,
			id, id); err != nil {
			return err
		}
	}
	for _, row := range append(append([]entityRelationRow{}, state.WinnerRelations...), state.LoserRelations...) {
		// An end purged since the merge has no relation to restore.
		live, err := entityRelationEndsExistTx(ctx, tx, row)
		if err != nil {
			return err
		}
		if !live {
			continue
		}
		if err := insertMergedEntityRelationTx(ctx, tx, row); err != nil {
			return err
		}
	}
	if state.Trashed {
		if _, err := tx.ExecContext(ctx,
			`UPDATE entity SET trashed_at_ms = NULL WHERE id = ?`, loserID); err != nil {
			return err
		}
		if err := resyncEntityFTSRowTx(ctx, tx, s, loserID); err != nil {
			return err
		}
	}
	return nil
}

// entityRelationEndsExistTx reports whether both ends of a journaled relation
// row still have a row to reference.
func entityRelationEndsExistTx(ctx context.Context, tx *sql.Tx, row entityRelationRow) (bool, error) {
	var exist bool
	err := tx.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM entity WHERE id = ?)
		   AND (? = '' OR EXISTS (SELECT 1 FROM entity WHERE id = ?))
		   AND (? = '' OR EXISTS (SELECT 1 FROM media WHERE id = ?))
	`, row.FromEntityID, row.ToEntityID, row.ToEntityID, row.ToMediaID, row.ToMediaID).Scan(&exist)
	return exist, err
}

// Preserve lock metadata when the operator explicitly merges Entities. A
// locked loser row takes precedence over an unlocked colliding winner row.
func insertMergedEntityRelationTx(ctx context.Context, tx *sql.Tx, row entityRelationRow) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO entity_relation(from_entity_id, relation, to_entity_id, to_media_id, attributes,
			sort_order, writer, operator_lock_activity_id, operator_locked_at_ms, operator_lock_one)
		VALUES (?, ?, NULLIF(?, ''), NULLIF(?, ''), ?, ?, ?, ?, ?, ?)
		ON CONFLICT(from_entity_id, relation, to_media_id) WHERE to_media_id IS NOT NULL
		DO UPDATE SET attributes = excluded.attributes, sort_order = excluded.sort_order, writer = excluded.writer,
			operator_lock_activity_id = excluded.operator_lock_activity_id,
			operator_locked_at_ms = excluded.operator_locked_at_ms, operator_lock_one = excluded.operator_lock_one
		WHERE entity_relation.operator_locked_at_ms IS NULL AND excluded.operator_locked_at_ms IS NOT NULL
		ON CONFLICT DO NOTHING
	`, row.FromEntityID, row.Relation, row.ToEntityID, row.ToMediaID, row.Attributes, row.SortOrder,
		row.Writer, row.LockActivityID, row.LockedAtMS, row.LockOne)
	return err
}

// resyncEntityFTSRowTx rebuilds one restored Entity's FTS document (title +
// searchable field values) inside the undo transaction — the inverse of the
// loser-FTS delete MergeEntities did. Mirrors UpsertEntity's FTS write.
func resyncEntityFTSRowTx(ctx context.Context, tx *sql.Tx, s *Store, id EntityID) error {
	var entity Entity
	err := tx.QueryRowContext(ctx,
		`SELECT id, library_id, kind, title FROM entity WHERE id = ?`, id).
		Scan(&entity.ID, &entity.LibraryID, &entity.Kind, &entity.Title)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, table := range entityFieldTables {
		column := "value"
		if table == "entity_field_date" {
			column = "value_ms"
		}
		rows, err := tx.QueryContext(ctx,
			`SELECT field, field_type, `+column+` FROM `+table+` WHERE entity_id = ?`, id)
		if err != nil {
			return err
		}
		for rows.Next() {
			var field EntityField
			switch table {
			case "entity_field_text":
				err = rows.Scan(&field.Name, &field.Type, &field.Text)
			case "entity_field_real":
				err = rows.Scan(&field.Name, &field.Type, &field.Number)
			case "entity_field_int":
				var value int64
				if err = rows.Scan(&field.Name, &field.Type, &value); err == nil {
					field.Flag = value != 0
				}
			case "entity_field_date":
				var millis int64
				if err = rows.Scan(&field.Name, &field.Type, &millis); err == nil {
					field.Date = millisToDate(millis)
				}
			}
			if err != nil {
				_ = rows.Close()
				return err
			}
			entity.Fields = append(entity.Fields, field)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		_ = rows.Close()
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM entity_fts WHERE entity_id = ?`, id); err != nil {
		return err
	}
	if !s.entityKindFullTextSearchableLocked(entity.Kind) {
		return nil
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO entity_fts(entity_id, title, fields) VALUES (?, ?, ?)
	`, id, entity.Title, s.entitySearchTextLocked(entity))
	return err
}
