package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// errUndoTargetHidden refuses an undo whose target still exists but has left
// the caller's live scope. It reads as an unknown batch, never an existence
// oracle, and the refusal rolls back the claim so the journal stays pending
// for an authorized retry (CORE-3164 slice B).
var errUndoTargetHidden = ValidationError("batch not found")

// claimUndoBatchTx marks a pending journal undone in the transaction that
// replays it, so two undos cannot both replay one batch. A refusal later in
// the same transaction rolls the claim back.
func claimUndoBatchTx(ctx context.Context, tx *sql.Tx, batchID string, now time.Time) error {
	result, err := tx.ExecContext(ctx,
		`UPDATE op_batch SET undone_at_ms = ? WHERE id = ? AND undone_at_ms = 0`, timeToMillis(now), batchID)
	if err != nil {
		return err
	}
	claimed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if claimed == 0 {
		return ValidationError("batch already undone")
	}
	return nil
}

// undoMediaTargetTx decides whether an undo may replay onto a shared-catalog
// Media under the live scope (ADR-0010 Reveal, ADR-0113 ceilings and grants).
// It reports false for a purged Media, which the undo skips, and refuses one
// that exists but is hidden by its Library or by either certification policy.
// Trashed Media stay eligible: a merge undo restores its trashed losers.
func undoMediaTargetTx(ctx context.Context, tx *sql.Tx, id MediaID, request, live LibraryFilter) (bool, error) {
	if _, err := visibleMediaTx(ctx, tx, id, live); errors.Is(err, errMediaNotVisible) {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM media WHERE id = ?)`, id).Scan(&exists); err != nil {
			return false, err
		}
		if exists {
			return false, errUndoTargetHidden
		}
		return false, nil
	} else if err != nil {
		return false, err
	}
	if err := undoMediaCertifiedTx(ctx, tx, request, live, id); err != nil {
		return false, err
	}
	return true, nil
}

// undoMediaCertifiedTx applies the live certification ceiling and, for a
// bound request, the request's own ceiling: a grant in one policy cannot
// exempt Media from a ceiling the other applies.
func undoMediaCertifiedTx(ctx context.Context, tx *sql.Tx, request, live LibraryFilter, ids ...MediaID) error {
	filters := []LibraryFilter{live}
	if request.writeScope.bound() {
		request.PlaybackGate = true
		filters = append(filters, request)
	}
	for _, filter := range filters {
		ok, err := certifiedMediaTx(ctx, tx, filter, ids...)
		if err != nil {
			return err
		}
		if !ok {
			return errUndoTargetHidden
		}
	}
	return nil
}

// undoEntityTargetTx is undoMediaTargetTx for an Entity: a trashed merge loser
// is hidden from the read path by design, so its Library carries the check.
func undoEntityTargetTx(ctx context.Context, tx *sql.Tx, id EntityID, live LibraryFilter) (bool, error) {
	visible, err := entityLibraryVisibleTx(ctx, tx, id, live)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !visible {
		return false, errUndoTargetHidden
	}
	return true, nil
}

// visibleEntityTx reads a live, visible Entity from the shared catalog inside
// a write transaction. A hidden Entity reads as not found.
func visibleEntityTx(ctx context.Context, tx *sql.Tx, id EntityID, live LibraryFilter) (Entity, error) {
	var entity Entity
	var restricted bool
	err := tx.QueryRowContext(ctx, `
		SELECT e.id, e.library_id, e.kind, e.title, l.is_restricted
		FROM entity e JOIN library l ON l.id = e.library_id
		WHERE e.id = ? AND e.trashed_at_ms IS NULL
	`, id).Scan(&entity.ID, &entity.LibraryID, &entity.Kind, &entity.Title, &restricted)
	if errors.Is(err, sql.ErrNoRows) {
		return Entity{}, errVisibleEntityNotFound
	}
	if err != nil {
		return Entity{}, err
	}
	if !libraryVisible(Library{ID: entity.LibraryID, IsRestricted: restricted}, live) {
		return Entity{}, errVisibleEntityNotFound
	}
	return entity, nil
}
