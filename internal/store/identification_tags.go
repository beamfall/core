package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Ownership applies to a particular assignment, never to the tag definition.
// Older revisions without assignment evidence confer no ownership.
func reconcileIdentificationTagsTx(ctx context.Context, tx *sql.Tx, id MediaID, names []string, now time.Time) (int, map[TagID]int64, error) {
	if len(names) > MaxIdentificationChanges {
		return 0, nil, ErrIdentificationTooManyChanges
	}
	var previous struct {
		Rows map[TagID]int64 `json:"appliedTagRows"`
	}
	var detail string
	err := tx.QueryRowContext(ctx, `SELECT detail_json FROM media_identification_revision
        WHERE media_id = ? ORDER BY revision DESC LIMIT 1`, id).Scan(&detail)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, nil, err
	}
	if detail != "" {
		if err := json.Unmarshal([]byte(detail), &previous); err != nil {
			return 0, nil, err
		}
	}
	changes := 0
	owned := make(map[TagID]int64, len(names))
	for _, raw := range names {
		tagID, err := identificationTagIDTx(ctx, tx, raw, now)
		if err != nil {
			return 0, nil, err
		}
		if _, seen := owned[tagID]; seen {
			continue
		}
		// SQLite can reuse a deleted automatic rowid on manual reassignment.
		// Give provider links a distinct random negative identity. If a database
		// rewrite changes it, conservatively relinquish ownership.
		var row int64
		err = tx.QueryRowContext(ctx, `INSERT INTO media_tag(rowid, media_id, tag_id)
            VALUES (-1 - abs(random() % 9223372036854775807), ?, ?) ON CONFLICT(media_id,tag_id) DO NOTHING RETURNING rowid`, id, tagID).Scan(&row)
		if errors.Is(err, sql.ErrNoRows) {
			if prior, ok := previous.Rows[tagID]; ok {
				if err := tx.QueryRowContext(ctx, `SELECT rowid FROM media_tag WHERE media_id=? AND tag_id=?`, id, tagID).Scan(&row); err != nil {
					return 0, nil, err
				}
				if prior == row {
					owned[tagID] = row
				}
			}
		} else if err != nil {
			return 0, nil, err
		} else {
			changes++
			owned[tagID] = row
		}
		delete(previous.Rows, tagID)
	}
	for tagID, row := range previous.Rows {
		res, err := tx.ExecContext(ctx, `DELETE FROM media_tag WHERE media_id=? AND tag_id=? AND rowid=?`, id, tagID, row)
		if err != nil {
			return 0, nil, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, nil, err
		}
		changes += int(n)
	}
	return changes, owned, nil
}

func identificationTagIDTx(ctx context.Context, tx *sql.Tx, raw string, now time.Time) (TagID, error) {
	name, err := validateTagName(raw)
	if err != nil {
		return "", err
	}
	var id TagID
	err = tx.QueryRowContext(ctx, `SELECT id FROM tag WHERE lower(name)=lower(?) AND trashed_at_ms IS NULL`, name).Scan(&id)
	if !errors.Is(err, sql.ErrNoRows) {
		return id, err
	}
	id, err = randomTagID()
	if err != nil {
		return "", err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO tag(id,name,created_at_ms,updated_at_ms) VALUES(?,?,?,?)`, id, name, timeToMillis(now), timeToMillis(now))
	return id, err
}
