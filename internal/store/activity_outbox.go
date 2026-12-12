package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
)

// poisonedActivityPrefix marks an outbox row that cannot be published (it does
// not decode or fails validation). A poisoned row is kept for an operator but
// is never read again, so one bad row cannot fail every activity read.
const poisonedActivityPrefix = "poisoned:"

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
	rows, err := readActivityOutbox(ctx, reader)
	if err != nil {
		return err
	}
	for _, row := range rows {
		var activity ActivityEntry
		invalid := json.Unmarshal([]byte(row.activity), &activity)
		if invalid == nil {
			check := activity
			invalid = validateActivityEntry(&check)
		}
		if invalid != nil {
			slog.Warn("activity outbox row quarantined", "outbox_key", row.key, "error", invalid)
			if _, err := writer.ExecContext(ctx, `UPDATE activity_outbox SET outbox_key = ? WHERE outbox_key = ?`, poisonedActivityPrefix+row.key, row.key); err != nil {
				return err
			}
			continue
		}
		if err := s.publishActivityOutboxLocked(ctx, writer, row.key, activity); err != nil {
			return err
		}
	}
	return nil
}

// activityOutboxRow is one pending outbox row with its activity still encoded.
type activityOutboxRow struct {
	key      string
	activity string
}

func readActivityOutbox(ctx context.Context, reader rowsQueryer) ([]activityOutboxRow, error) {
	rows, err := reader.QueryContext(ctx, `SELECT outbox_key, activity FROM activity_outbox WHERE outbox_key NOT LIKE 'poisoned:%' ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var pending []activityOutboxRow
	for rows.Next() {
		var row activityOutboxRow
		if err := rows.Scan(&row.key, &row.activity); err != nil {
			return nil, err
		}
		pending = append(pending, row)
	}
	return pending, rows.Err()
}

// copyActivityOutboxTx copies an Encrypted Library plane's pending audit rows
// into the shared outbox in tx (CORE-3792). The rows are the shared activity
// log's own projection of the decision (the Media ID was cleared before they
// were written), so the shared plane learns nothing the activity log would not
// hold once they publish. The copy is idempotent by outbox key, and the append
// by operation ID, so a row present on both planes is recorded once.
func copyActivityOutboxTx(ctx context.Context, tx *sql.Tx, rows []activityOutboxRow) error {
	for _, row := range rows {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO activity_outbox(outbox_key, activity) VALUES (?, ?)`, row.key, row.activity); err != nil {
			return err
		}
	}
	return nil
}

// carryEncryptedActivityOutboxLocked moves a plane's pending audit rows to
// the shared outbox before the plane becomes unreadable. A sealed plane's
// rows can be read only with its key, and destroying the Library erases that
// key, so rows left behind at seal would be lost with it (CORE-3792). The
// shared copy commits before the private rows are removed, so a failure in
// between leaves the rows on both planes and nothing is dropped. The caller
// holds the store lock exclusively.
func (s *Store) carryEncryptedActivityOutboxLocked(ctx context.Context, db *encryptedLibraryDB) error {
	if db.reader == nil || db.writer == nil {
		return nil
	}
	rows, err := readActivityOutbox(ctx, db.reader)
	if err != nil || len(rows) == 0 {
		return err
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := copyActivityOutboxTx(ctx, tx, rows); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for _, row := range rows {
		if _, err := db.writer.ExecContext(ctx, `DELETE FROM activity_outbox WHERE outbox_key = ?`, row.key); err != nil {
			return err
		}
	}
	return nil
}
