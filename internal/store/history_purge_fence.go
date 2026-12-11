package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Media purge fence (CORE-3628).
//
// A Media ID is derived from its content fingerprint, so purging a Media and
// importing the same bytes again yields the same ID. An offline report that
// was observed before the purge names that ID and the owner's history token;
// the purge erased the owner's history for the Media, but it replaced no
// token, so without a fence the late report would be recorded against the new
// Media.
//
// Every purge therefore records the Media in history_deletion_erased as the
// operation "media-purge:<media id>" with an empty owner (it erases every
// owner's history for that Media), stamped no earlier than any live token. A
// guarded report for a fenced Media is refused while the owner's token was
// issued at or before that stamp: such a token cannot prove the report was
// observed after the purge. The refusal replaces the owner's token, so
// reports recorded from then on pass and the fence never refuses twice.
//
// An unguarded report carries no token: an offline engagement event replayed
// through ApplyOfflineEngagementEvent, or a playback report with a client
// event time and no expected token. It is fenced by that event time instead
// (CORE-3838): unguardedReportErasedTx ignores it when the Media was purged,
// or the owner deleted history, at or after the instant it was observed.
// Clients stamp the event time with their wall clock in epoch milliseconds; a
// report with no event time is stamped by the server on arrival and passes.
//
// A fence therefore outlives the tokens it refused. It is kept per Media for
// unguardedReplayWindow, the longest a client is expected to hold an offline
// event, and is then folded into the all-Media fence, a single row that
// ignores every unguarded report observed at or before its stamp. Folding
// keeps the table bounded without ever admitting a report a fence refused.

// mediaPurgeFencePrefix namespaces a fence row among deletion operation IDs.
// Deletion operation IDs are random and never carry a colon-separated prefix.
const mediaPurgeFencePrefix = "media-purge:"

// mediaPurgeFenceEnd is the first operation ID after every fence row (';'
// follows ':'), so fence rows are the range [mediaPurgeFencePrefix,
// mediaPurgeFenceEnd), which an index can answer, unlike a LIKE prefix.
const mediaPurgeFenceEnd = "media-purge;"

// mediaPurgeFenceAll is the all-Media fence: the bare prefix, which sorts
// before every per-Media fence. It is written by a purge that cannot name its
// Media and by folding spent per-Media fences, and only unguarded reports
// consult it: tokens are issued after it, so guarded reports need not.
const mediaPurgeFenceAll = mediaPurgeFencePrefix

// errHistoryMediaFenced is ErrHistoryMismatch for a report the purge fence
// refused; the caller replaces the owner's token after its rollback.
var errHistoryMediaFenced = fencedHistoryError{}

type fencedHistoryError struct{}

func (fencedHistoryError) Error() string { return ErrHistoryMismatch.Error() }

func (fencedHistoryError) Is(target error) bool { return target == ErrHistoryMismatch }

// unguardedReplayWindow is how long a purge fence stays per Media before it
// is folded into the all-Media fence. It covers the longest a client holds an
// unguarded offline event (the Android queue drops events after 30 days and
// an offline pack grant lasts 30 days) with the margin of the guarded ledger.
// A variable so tests can shrink it.
var unguardedReplayWindow = 180 * 24 * time.Hour

// fenceMediaPurge records the fence for ids in events.db. It runs before the
// catalog transaction that purges them commits: a crash between the two
// leaves a fence for a Media that still exists, which costs one refused
// offline report, never an admitted one.
func (s *Store) fenceMediaPurge(ctx context.Context, ids []MediaID) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := s.eventsW.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	nowMS := timeToMillis(s.serverNow().UTC())
	stamp, err := mediaPurgeFenceStampNowTx(ctx, tx, nowMS)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := writeMediaPurgeFenceTx(ctx, tx, mediaPurgeFencePrefix+string(id), stamp); err != nil {
			return err
		}
	}
	if err := foldSpentMediaPurgeFencesTx(ctx, tx, nowMS-unguardedReplayWindow.Milliseconds()); err != nil {
		return err
	}
	return tx.Commit()
}

// mediaPurgeFenceStampNowTx answers the stamp for a fence written at nowMS.
// It is never older than a live token, so a server clock that stepped back
// cannot let a token issued before the purge sort after it.
func mediaPurgeFenceStampNowTx(ctx context.Context, q sqlQueryer, nowMS int64) (int64, error) {
	var newest sql.NullInt64
	if err := q.QueryRowContext(ctx, `SELECT MAX(updated_at_ms) FROM history_token WHERE tombstoned = 0`).Scan(&newest); err != nil {
		return 0, err
	}
	return max(nowMS, newest.Int64), nil
}

// writeMediaPurgeFenceTx records the fence operationID at stamp, and never
// moves an existing fence back.
func writeMediaPurgeFenceTx(ctx context.Context, tx *sql.Tx, operationID string, stamp int64) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO history_deletion_erased(operation_id, owner_id, erased_at_ms) VALUES (?, '', ?)
		ON CONFLICT(operation_id) DO UPDATE SET erased_at_ms = max(erased_at_ms, excluded.erased_at_ms)`,
		operationID, stamp)
	return err
}

// foldSpentMediaPurgeFencesTx folds into the all-Media fence every per-Media
// fence that is spent: it is older than every live token, so it can refuse no
// guarded report, and older than cutoffMS, the start of the unguarded replay
// window. The all-Media fence takes the newest folded stamp, so an unguarded
// report a folded fence ignored stays ignored.
func foldSpentMediaPurgeFencesTx(ctx context.Context, tx *sql.Tx, cutoffMS int64) error {
	const spent = `operation_id > ? AND operation_id < ? AND owner_id = '' AND erased_at_ms < ?
		AND erased_at_ms < COALESCE((SELECT MIN(updated_at_ms) FROM history_token WHERE tombstoned = 0), ?)`
	args := []any{mediaPurgeFenceAll, mediaPurgeFenceEnd, cutoffMS, cutoffMS}
	var newest sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT MAX(erased_at_ms) FROM history_deletion_erased WHERE `+spent, args...).Scan(&newest); err != nil {
		return err
	}
	if !newest.Valid {
		return nil
	}
	if err := writeMediaPurgeFenceTx(ctx, tx, mediaPurgeFenceAll, newest.Int64); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM history_deletion_erased WHERE `+spent, args...)
	return err
}

// unguardedReportErasedTx reports whether an unguarded report for mediaID,
// observed by the client at eventMS, names history erased since: the Media
// was purged, or owner deleted history, at or after eventMS. The deletion
// check is per owner, as coarse as the token a guarded report must match.
// The caller ignores such a report. A report with no event time passes.
func unguardedReportErasedTx(ctx context.Context, q sqlQueryer, owner ProfileOwnerID, mediaID MediaID, eventMS int64) (bool, error) {
	if eventMS <= 0 {
		return false, nil
	}
	var erased sql.NullInt64
	err := q.QueryRowContext(ctx, `
		SELECT MAX(erased_at_ms) FROM (
			SELECT erased_at_ms FROM history_deletion_erased
			WHERE operation_id IN (?, ?) AND owner_id = ''
			UNION ALL
			SELECT erased_at_ms FROM history_deletion_erased
			WHERE owner_id = ? AND owner_id <> '' AND (operation_id < ? OR operation_id >= ?))`,
		mediaPurgeFenceAll, mediaPurgeFencePrefix+string(mediaID),
		string(owner), mediaPurgeFencePrefix, mediaPurgeFenceEnd).Scan(&erased)
	if err != nil {
		return false, err
	}
	return erased.Valid && eventMS <= erased.Int64, nil
}

// mediaPurgeFenceStampTx answers the stamp of the purge fence that still
// refuses owner's current token for mediaID, or ok=false when none does.
func mediaPurgeFenceStampTx(ctx context.Context, q sqlQueryer, owner ProfileOwnerID, mediaID MediaID) (stamp int64, ok bool, err error) {
	if owner == "" || mediaID == "" {
		return 0, false, nil
	}
	err = q.QueryRowContext(ctx, `
		SELECT fence.erased_at_ms
		FROM history_deletion_erased AS fence
		JOIN history_token AS token ON token.owner_id = ?
		WHERE fence.operation_id = ? AND fence.owner_id = ''
		  AND token.tombstoned = 0 AND token.updated_at_ms <= fence.erased_at_ms`,
		string(owner), mediaPurgeFencePrefix+string(mediaID)).Scan(&stamp)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return stamp, err == nil, err
}

// replaceFencedHistoryToken runs after a fenced report rolled back. It gives
// the owner a token issued after the fence, so reports recorded from now on
// pass. It does nothing when the token named by the report is no longer the
// owner's (a deletion or another fenced report already replaced it).
func (s *Store) replaceFencedHistoryToken(ctx context.Context, guard HistoryGuard, mediaID MediaID) error {
	tx, err := s.eventsW.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	matches, err := historyTokenMatches(ctx, tx, guard.OwnerID, guard.ExpectedToken)
	if err != nil || !matches {
		return err
	}
	_, fenced, err := mediaPurgeFenceStampTx(ctx, tx, guard.OwnerID, mediaID)
	if err != nil || !fenced {
		return err
	}
	token, err := newHistoryToken()
	if err != nil {
		return err
	}
	issued, err := historyTokenIssueMSTx(ctx, tx, timeToMillis(s.serverNow().UTC()))
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE history_token SET token = ?, updated_at_ms = ?
		WHERE owner_id = ? AND tombstoned = 0`, token, issued, string(guard.OwnerID)); err != nil {
		return err
	}
	return tx.Commit()
}

// refreshLiveHistoryTokensTx gives every live owner a new token, issued after
// every purge fence, and leaves tombstones alone. It is the fence for history
// that went without naming its Media: a restored database, and the purge of
// a sealed Encrypted Library. It answers how many tokens it replaced.
func refreshLiveHistoryTokensTx(ctx context.Context, tx *sql.Tx, nowMS int64) (int, error) {
	issued, err := historyTokenIssueMSTx(ctx, tx, nowMS)
	if err != nil {
		return 0, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT owner_id FROM history_token WHERE tombstoned = 0 ORDER BY owner_id`)
	if err != nil {
		return 0, err
	}
	var owners []string
	for rows.Next() {
		var owner string
		if err := rows.Scan(&owner); err != nil {
			return 0, errors.Join(err, rows.Close())
		}
		owners = append(owners, owner)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, err
	}
	for _, owner := range owners {
		token, err := newHistoryToken()
		if err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE history_token SET token = ?, updated_at_ms = ?
			WHERE owner_id = ? AND tombstoned = 0`, token, issued, owner); err != nil {
			return 0, err
		}
	}
	return len(owners), nil
}

// refreshLiveHistoryTokens fences a purge that cannot name its Media, the
// purge of a sealed Encrypted Library: it records the all-Media fence for
// unguarded reports and replaces every live token for guarded ones.
func (s *Store) refreshLiveHistoryTokens(ctx context.Context) error {
	tx, err := s.eventsW.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	nowMS := timeToMillis(s.serverNow().UTC())
	stamp, err := mediaPurgeFenceStampNowTx(ctx, tx, nowMS)
	if err != nil {
		return err
	}
	if err := writeMediaPurgeFenceTx(ctx, tx, mediaPurgeFenceAll, stamp); err != nil {
		return err
	}
	if _, err := refreshLiveHistoryTokensTx(ctx, tx, nowMS); err != nil {
		return err
	}
	return tx.Commit()
}

// historyTokenIssueMSTx answers the updated_at_ms stamp for a token issued at
// nowMS: never earlier than one millisecond after the newest purge fence. A
// server clock that stepped back would otherwise issue a token the fence still
// refuses, and each refusal would replace it with another such token.
func historyTokenIssueMSTx(ctx context.Context, q sqlQueryer, nowMS int64) (int64, error) {
	var newest sql.NullInt64
	if err := q.QueryRowContext(ctx, `
		SELECT MAX(erased_at_ms) FROM history_deletion_erased
		WHERE operation_id >= ? AND operation_id < ? AND owner_id = ''`,
		mediaPurgeFencePrefix, mediaPurgeFenceEnd).Scan(&newest); err != nil {
		return 0, err
	}
	if newest.Valid {
		nowMS = max(nowMS, newest.Int64+1)
	}
	return nowMS, nil
}
