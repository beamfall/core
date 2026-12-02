package store

import (
	"context"
	"database/sql"
	"encoding/json"
)

// artworkPinAuditOutboxPrefix keys an artwork pin's audit row by operation.
const artworkPinAuditOutboxPrefix = "artwork.pin-audit:"

// recordActivityOutboxTx commits an audit row in the catalog transaction of
// the decision it describes. The row is appended to the activity log from
// the outbox, so the decision is never undone after its commit.
func recordActivityOutboxTx(ctx context.Context, tx *sql.Tx, key string, activity ActivityEntry) error {
	raw, err := json.Marshal(activity)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO activity_outbox(outbox_key, activity) VALUES (?, ?)`, key, string(raw))
	return err
}

// publishActivityOutboxLocked appends one outbox row to the activity log and
// clears it. The append is idempotent by operation ID, so a replay after a
// failed clear records the entry once.
func (s *Store) publishActivityOutboxLocked(ctx context.Context, writer *sql.DB, key string, activity ActivityEntry) error {
	if err := appendActivitySQL(ctx, s.eventsW, activity); err != nil {
		return err
	}
	_, err := writer.ExecContext(ctx, `DELETE FROM activity_outbox WHERE outbox_key = ?`, key)
	return err
}

// flushActivityOutboxLocked appends every pending outbox row on the shared
// plane and each readable private plane before activity is read.
func (s *Store) flushActivityOutboxLocked(ctx context.Context) error {
	if err := s.flushActivityOutboxPlaneLocked(ctx, s.catalogR, s.catalogW); err != nil {
		return err
	}
	for id, db := range s.encryptedDBs {
		if reader := s.encryptedMediaReaderLocked(id); reader != nil {
			if err := s.flushActivityOutboxPlaneLocked(ctx, reader, db.writer); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) flushActivityOutboxPlaneLocked(ctx context.Context, reader rowsQueryer, writer *sql.DB) error {
	rows, err := reader.QueryContext(ctx, `SELECT outbox_key, activity FROM activity_outbox ORDER BY rowid`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type pending struct {
		key      string
		activity ActivityEntry
	}
	var entries []pending
	for rows.Next() {
		var row pending
		var raw string
		if err := rows.Scan(&row.key, &raw); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(raw), &row.activity); err != nil {
			return err
		}
		entries = append(entries, row)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, row := range entries {
		if err := s.publishActivityOutboxLocked(ctx, writer, row.key, row.activity); err != nil {
			return err
		}
	}
	return nil
}
