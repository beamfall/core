package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// opKindUnpairMotionPart journals an unpair: the motion Part's file went back
// to a Media of its own and both files were pinned. UndoBatch re-pairs.
const opKindUnpairMotionPart = "unpair-motion-part"

// UnpairMotionPart moves mediaID's motion Part back to a video Media of its
// own (ADR-0045 amendment A.2.3): the tombstone MediaID the scan pairing left
// in Trash when it is still there, otherwise a content-derived MediaID as
// SplitMedia mints. Both files are pinned, so a rescan never pairs them
// again, and the edit journals an op_batch whose undo restores the pair.
func (s *Store) UnpairMotionPart(ctx context.Context, mediaID MediaID, filter LibraryFilter, now time.Time) (BulkOpBatch, error) {
	if mediaID == "" {
		return BulkOpBatch{}, ValidationError("a Media is required")
	}
	if err := s.guardPartEdit(); err != nil {
		return BulkOpBatch{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardPartEditLocked(); err != nil {
		return BulkOpBatch{}, err
	}
	now = now.UTC()
	batchID, err := newBatchID()
	if err != nil {
		return BulkOpBatch{}, err
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return BulkOpBatch{}, err
	}
	defer tx.Rollback()
	live, err := s.liveLibraryWriteFilter(ctx, tx, filter)
	if err != nil {
		return BulkOpBatch{}, err
	}
	m, err := partEditMediaTx(ctx, tx, mediaID, filter, live)
	if err != nil {
		return BulkOpBatch{}, err
	}
	still, clip, err := motionSlotsTx(ctx, tx, mediaID)
	if err != nil {
		return BulkOpBatch{}, err
	}
	splitID, err := motionTombstoneTx(ctx, tx, clip.Fingerprint)
	if err != nil {
		return BulkOpBatch{}, err
	}
	if splitID == "" {
		splitID = mediaIDForFingerprint(clip.Fingerprint)
	}
	prior, err := splitTargetPriorTx(ctx, tx, splitID, m.library)
	if err != nil {
		return BulkOpBatch{}, err
	}
	if prior.Existed {
		if _, err := restoreMediaTx(ctx, tx, splitID, now); err != nil {
			return BulkOpBatch{}, err
		}
	} else if _, err := tx.ExecContext(ctx, `
		INSERT INTO media(id, library_id, title, duration_seconds, container, codec, video_width, video_height, media_class, mutated_by, extra)
		VALUES (?, ?, ?, 0, '', '', 0, 0, ?, 'manager', 0)
	`, splitID, m.library, partTitle(clip.Fingerprint, ctx, tx), MediaClassVideo); err != nil {
		return BulkOpBatch{}, err
	}
	if err := insertBatchTx(ctx, tx, batchID, opKindUnpairMotionPart, now); err != nil {
		return BulkOpBatch{}, err
	}
	slots := []partSlot{
		{Fingerprint: still.Fingerprint, MediaID: mediaID, Ordinal: 0, Pinned: true},
		{Fingerprint: clip.Fingerprint, MediaID: splitID, Ordinal: 0, Pinned: true},
	}
	if err := placePartsTx(ctx, tx, slots); err != nil {
		return BulkOpBatch{}, err
	}
	journal, err := json.Marshal(partEditState{Target: mediaID, Files: []partSlot{still, clip}, Prior: prior, TargetPrior: m})
	if err != nil {
		return BulkOpBatch{}, err
	}
	if err := appendBatchItemTx(ctx, tx, batchID, 0, splitID, journal); err != nil {
		return BulkOpBatch{}, err
	}
	if err := s.commitPartEdit(ctx, tx, nil, live, batchID, nil); err != nil {
		return BulkOpBatch{}, err
	}
	s.emitPartEditEvent(ctx, MediaEventCreated, splitID, nil, now)
	s.emitPartEditEvent(ctx, MediaEventUpdated, mediaID, nil, now)
	return BulkOpBatch{ID: batchID, Kind: opKindUnpairMotionPart, Affected: 1}, nil
}

// motionSlotsTx reads the still at Part 0 and the motion Part of mediaID's
// default Version, as the slots they sit in now. A Media without exactly that
// pair is refused.
func motionSlotsTx(ctx context.Context, tx *sql.Tx, id MediaID) (still, clip partSlot, err error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT content_fingerprint, version_label, part_ordinal, part_pinned, part_role FROM media_file
		WHERE media_id = ? AND missing_at_ms IS NULL ORDER BY part_ordinal
	`, id)
	if err != nil {
		return partSlot{}, partSlot{}, err
	}
	var haveStill, haveClip bool
	for rows.Next() {
		slot := partSlot{MediaID: id}
		var pinned int
		if err := rows.Scan(&slot.Fingerprint, &slot.Version, &slot.Ordinal, &pinned, &slot.Role); err != nil {
			return partSlot{}, partSlot{}, errors.Join(err, rows.Close())
		}
		slot.Pinned = pinned != 0
		switch {
		case slot.Role == PartRoleMotion:
			clip, haveClip = slot, true
		case slot.Ordinal == 0 && slot.Version == "":
			still, haveStill = slot, true
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return partSlot{}, partSlot{}, err
	}
	if !haveStill || !haveClip {
		return partSlot{}, partSlot{}, ValidationError("the Media has no motion Part to unpair")
	}
	return still, clip, nil
}

// motionTombstoneTx finds the Media a live scan pairing emptied of the clip
// with fingerprint, while it is still in Trash. It returns "" when none is.
func motionTombstoneTx(ctx context.Context, tx *sql.Tx, fingerprint string) (MediaID, error) {
	var id MediaID
	err := tx.QueryRowContext(ctx, `
		SELECT i.media_id FROM op_batch_item i
		JOIN op_batch b ON b.id = i.batch_id
		JOIN media m ON m.id = i.media_id
		WHERE b.kind = ? AND b.undone_at_ms = 0 AND m.trashed_at_ms IS NOT NULL
		  AND json_extract(i.prior_state, '$.fingerprint') = ?
		  AND NOT EXISTS (SELECT 1 FROM media_file f WHERE f.media_id = i.media_id)
		ORDER BY b.created_at_ms DESC, i.seq DESC LIMIT 1
	`, opKindPairMotionPart, fingerprint).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}
