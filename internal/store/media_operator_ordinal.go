package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const MediaOrdinalLockField = "ordinal"

// MediaOrdinal is the manual lookup ordinal for one Media item.
type MediaOrdinal struct {
	Sequence string
	Index    int
	// Parent is the key of the child row the operator chose at the
	// scraper's penultimate child level (CORE-3814); empty when none.
	// omitempty keeps earlier ordinals' fix-match intent digests stable.
	Parent string `json:",omitempty"`
}

// MediaOperatorOrdinal reads the manual tier on the plane that owns the Media.
// The caller gates visibility when exposing this value over the wire.
func (s *Store) MediaOperatorOrdinal(ctx context.Context, id MediaID) (*MediaOrdinal, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, id)
	if errors.Is(err, errPlaneMediaNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ordinal MediaOrdinal
	err = plane.reader.QueryRowContext(ctx,
		`SELECT sequence, ordinal_index, parent_key FROM media_operator_ordinal WHERE media_id = ?`, id).
		Scan(&ordinal.Sequence, &ordinal.Index, &ordinal.Parent)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &ordinal, nil
}

// SetMediaOrdinal writes the manual tier for a Media item without a lookup
// candidate (CORE-3133: moving a track onto a library album). A rescan,
// re-hydrate or plugin upgrade keeps it; ClearMediaOrdinal returns the item to
// the parser's reading. It reports false when the Media does not exist.
func (s *Store) SetMediaOrdinal(ctx context.Context, id MediaID, ordinal MediaOrdinal, actor ProfileID) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, id)
	if errors.Is(err, errPlaneMediaNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, err = plane.writer.ExecContext(ctx, `
		INSERT INTO media_operator_ordinal(media_id, sequence, ordinal_index, set_at_ms, actor_profile_id)
		VALUES (?, ?, ?, ?, NULLIF(?, ''))
		ON CONFLICT(media_id) DO UPDATE SET sequence = excluded.sequence,
			ordinal_index = excluded.ordinal_index, set_at_ms = excluded.set_at_ms,
			actor_profile_id = excluded.actor_profile_id`,
		id, ordinal.Sequence, ordinal.Index, timeToMillis(time.Now().UTC()), actor)
	return err == nil, err
}

// ClearMediaOrdinal removes the manual tier without changing match pins.
func (s *Store) ClearMediaOrdinal(ctx context.Context, id MediaID) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, id)
	if errors.Is(err, errPlaneMediaNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	result, err := deleteMediaOrdinal(ctx, plane.writer, id)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count != 0, err
}

func deleteMediaOrdinal(ctx context.Context, db sqlExecer, id MediaID) (sql.Result, error) {
	return db.ExecContext(ctx, `DELETE FROM media_operator_ordinal WHERE media_id = ?`, id)
}
