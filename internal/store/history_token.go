package store

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"
)

// History token (CORE-3619, offline ownership C5 to C8).
//
// Core keeps one random token per Profile owner ID in events.db, beside the
// history it guards. Every deletion of that owner's history replaces it in the
// events transaction that removes the history and records the deletion's
// operation ID as erased; Profile deletion tombstones it. An offline report or
// deletion names the token it was made under, so core can order it against
// every deletion: a missing or tombstoned token matches nothing.

// ErrHistoryMismatch reports that a request named a history token that is not
// the owner's current one (stale, never issued, or tombstoned). Nothing was
// written.
var ErrHistoryMismatch = errors.New("history token does not match")

// ErrHistoryEventDuplicate reports that a report's event ID is already in the
// owner's ledger for that Device. Nothing was written.
var ErrHistoryEventDuplicate = errors.New("history event already applied")

// ErrHistoryOwnerGone reports that the owner has no live Profile (deleted or
// never existed), so no history token can be issued.
var ErrHistoryOwnerGone = errors.New("history owner not found")

// maxHistoryEventIDLen bounds a client event ID so the ledger cannot be used to
// store arbitrary blobs.
const maxHistoryEventIDLen = 128

// HistoryGuard is the offline-report half of C6: the event ID the client
// assigned and the history token it was recorded under, for the scope's owner.
// A zero guard means an ordinary (unguarded) report.
type HistoryGuard struct {
	OwnerID       ProfileOwnerID
	EventID       string
	ExpectedToken string
	// SessionID keys the ledger when the report's session has no Device, so
	// two Device-less sessions never share one ledger.
	SessionID SessionID
}

// historyLedgerRetention and historyLedgerCap bound the report ledger. Every
// guarded write prunes the owner's entries older than the retention and keeps
// at most the cap newest for its ledger key. A replay of a pruned event ID
// applies again, so a guarded report must carry eventTimeMS: the position
// upsert then orders it by event time, and a replay older than the stored
// position's event time never regresses it. A late play joins its run, so an
// over-old replay costs at most one repeated history row.
// Variables so tests can shrink them.
// errGuardedReportUntimed refuses a guarded report without eventTimeMS.
const errGuardedReportUntimed = "a report naming eventID must send eventTimeMS"

var (
	historyLedgerRetention = 180 * 24 * time.Hour
	historyLedgerCap       = 4096
)

// historyLedgerKey is the ledger's Device column: the Device when the report
// has one, else its session (CORE-3619 C6).
func historyLedgerKey(deviceID string, sessionID SessionID) (string, error) {
	if deviceID != "" {
		return "device:" + deviceID, nil
	}
	if sessionID != "" {
		return "session:" + string(sessionID), nil
	}
	return "", ErrHistoryLedgerUnkeyed
}

// ErrHistoryLedgerUnkeyed refuses a guarded report with neither a Device nor
// a session to key its ledger entry.
var ErrHistoryLedgerUnkeyed = errors.New("offline report has no Device or session")

// Active reports whether the report carries a guard.
func (g HistoryGuard) Active() bool { return g.EventID != "" || g.ExpectedToken != "" }

// ValidateHistoryEventID checks a client event ID: non-empty, bounded and
// printable ASCII without spaces. It is checked exactly as sent.
func ValidateHistoryEventID(id string) error {
	if id == "" {
		return ValidationError("eventID and expectedHistoryToken must be sent together")
	}
	if len(id) > maxHistoryEventIDLen {
		return ValidationError("eventID is too long")
	}
	for i := 0; i < len(id); i++ {
		if c := id[i]; c <= ' ' || c > '~' {
			return ValidationError("eventID must be printable ASCII without spaces")
		}
	}
	return nil
}

func newHistoryToken() (string, error) {
	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return "ht-" + hex.EncodeToString(raw[:]), nil
}

type sqlQueryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// currentHistoryToken reads the owner's live token, or "" when it has none
// (missing or tombstoned).
func currentHistoryToken(ctx context.Context, q sqlQueryer, owner ProfileOwnerID) (string, error) {
	if owner == "" {
		return "", nil
	}
	var token string
	var tombstoned bool
	err := q.QueryRowContext(ctx, `SELECT token, tombstoned FROM history_token WHERE owner_id = ?`, string(owner)).Scan(&token, &tombstoned)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if tombstoned {
		return "", nil
	}
	return token, nil
}

// historyTokenMatches reports whether expected is the owner's current, live
// token. A missing row, a tombstoned row, an empty owner or an empty expected
// token never match.
func historyTokenMatches(ctx context.Context, q sqlQueryer, owner ProfileOwnerID, expected string) (bool, error) {
	if expected == "" {
		return false, nil
	}
	token, err := currentHistoryToken(ctx, q, owner)
	if err != nil || token == "" {
		return false, err
	}
	return subtle.ConstantTimeCompare([]byte(token), []byte(expected)) == 1, nil
}

// replaceHistoryTokenTx gives a live owner a new random token inside a
// deletion's events transaction. A tombstoned owner stays tombstoned: a
// deletion never revives a deleted Profile's history.
func (s *Store) replaceHistoryTokenTx(ctx context.Context, tx *sql.Tx, owner ProfileOwnerID) error {
	if owner == "" {
		return nil
	}
	token, err := newHistoryToken()
	if err != nil {
		return err
	}
	issued, err := historyTokenIssueMSTx(ctx, tx, timeToMillis(s.serverNow().UTC()))
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO history_token(owner_id, token, tombstoned, updated_at_ms) VALUES (?, ?, 0, ?)
		ON CONFLICT(owner_id) DO UPDATE SET token = excluded.token, updated_at_ms = excluded.updated_at_ms
		WHERE history_token.tombstoned = 0`,
		string(owner), token, issued)
	return err
}

// historyDeletionErasedTx reports whether a deletion's events step already
// committed (C5): a resumed deletion then skips it.
func historyDeletionErasedTx(ctx context.Context, q sqlQueryer, operationID string) (bool, error) {
	var one int
	err := q.QueryRowContext(ctx, `SELECT 1 FROM history_deletion_erased WHERE operation_id = ?`, operationID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// beginHistoryDeletionTx is the C5/C7 head of every deletion's events
// transaction. It answers skip=true when this operation's events step already
// committed (a resumed deletion does nothing in events.db). Otherwise it
// compares expected (when the request named a token), replaces the owner's
// token and records the operation as erased; the caller then removes the
// history and commits.
func (s *Store) beginHistoryDeletionTx(ctx context.Context, tx *sql.Tx, operationID string, owner ProfileOwnerID, expected *string) (skip bool, err error) {
	erased, err := historyDeletionErasedTx(ctx, tx, operationID)
	if err != nil || erased {
		return erased, err
	}
	if expected != nil {
		ok, err := historyTokenMatches(ctx, tx, owner, *expected)
		if err != nil {
			return false, err
		}
		if !ok {
			return false, ErrHistoryMismatch
		}
	}
	if err := s.replaceHistoryTokenTx(ctx, tx, owner); err != nil {
		return false, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO history_deletion_erased(operation_id, owner_id, erased_at_ms) VALUES (?, ?, ?)`,
		operationID, string(owner), timeToMillis(s.serverNow().UTC()))
	return false, err
}

// guardHistoryReportTx is C6 inside the events transaction that writes a
// report: the token must be current, and the event ID is recorded in the
// owner's ledger for the Device. A token mismatch answers ErrHistoryMismatch
// before the ledger is consulted (core checks the token first); a recorded
// event ID answers ErrHistoryEventDuplicate. A current token that predates a
// purge of mediaID answers errHistoryMediaFenced, which is ErrHistoryMismatch
// to callers. Either way the caller rolls back.
func (s *Store) guardHistoryReportTx(ctx context.Context, tx *sql.Tx, guard HistoryGuard, mediaID MediaID, deviceID string, eventTimeMS int64) error {
	ok, err := historyTokenMatches(ctx, tx, guard.OwnerID, guard.ExpectedToken)
	if err != nil {
		return err
	}
	if !ok {
		return ErrHistoryMismatch
	}
	// A token issued before the Media was purged cannot prove the report was
	// observed after the purge (CORE-3628).
	if _, fenced, err := mediaPurgeFenceStampTx(ctx, tx, guard.OwnerID, mediaID); err != nil {
		return err
	} else if fenced {
		return errHistoryMediaFenced
	}
	if err := ValidateHistoryEventID(guard.EventID); err != nil {
		return err
	}
	if eventTimeMS <= 0 {
		return ValidationError(errGuardedReportUntimed)
	}
	key, err := historyLedgerKey(deviceID, guard.SessionID)
	if err != nil {
		return err
	}
	// The duplicate check runs before any pruning, so an event at the cap's
	// edge is still answered as a duplicate rather than evicted and reapplied.
	now := s.serverNow().UTC()
	result, err := tx.ExecContext(ctx, `
		INSERT INTO history_event_ledger(owner_id, device_id, event_id, applied_at_ms) VALUES (?, ?, ?, ?)
		ON CONFLICT(owner_id, device_id, event_id) DO NOTHING`,
		string(guard.OwnerID), key, guard.EventID, timeToMillis(now))
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrHistoryEventDuplicate
	}
	return pruneHistoryLedgerTx(ctx, tx, guard.OwnerID, key, guard.EventID, now)
}

// historyWriteAllowedTx runs in every playback write's events transaction
// (CORE-3619 C5, C6), whatever path the report came by: Graph, /v1, a
// player-bound session or an import. owner is the Profile's owner ID. A
// tombstoned owner refuses every write, guarded or not, so a
// legacy report cannot add history to a Profile being deleted. A guarded
// report must name that same owner, then passes guardHistoryReportTx.
func (s *Store) historyWriteAllowedTx(ctx context.Context, tx *sql.Tx, owner ProfileOwnerID, progress PlaybackProgress) error {
	if progress.History.Active() {
		if owner == "" || progress.History.OwnerID != owner {
			return ErrHistoryMismatch
		}
		return s.guardHistoryReportTx(ctx, tx, progress.History, progress.MediaID, string(progress.DeviceID), progress.EventTimeMS)
	}
	return historyOwnerLiveTx(ctx, tx, owner)
}

// historyOwnerLiveTx refuses any write for an owner whose token is
// tombstoned (Profile deletion's first step, C5).
func historyOwnerLiveTx(ctx context.Context, tx *sql.Tx, owner ProfileOwnerID) error {
	if owner == "" {
		return nil
	}
	var tombstoned bool
	err := tx.QueryRowContext(ctx, `SELECT tombstoned FROM history_token WHERE owner_id = ?`, string(owner)).Scan(&tombstoned)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if tombstoned {
		return ErrHistoryOwnerGone
	}
	return nil
}

// pruneHistoryLedgerTx drops the owner's ledger entries older than the
// retention under every key (so a Device that goes quiet does not keep its
// entries forever), then this key's entries other than the just-recorded
// eventID beyond the newest historyLedgerCap-1, so the count stays at the cap
// and the new entry is never its own eviction.
func pruneHistoryLedgerTx(ctx context.Context, tx *sql.Tx, owner ProfileOwnerID, key, eventID string, now time.Time) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM history_event_ledger WHERE owner_id = ? AND applied_at_ms < ?`,
		string(owner), timeToMillis(now.Add(-historyLedgerRetention))); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `
		DELETE FROM history_event_ledger WHERE owner_id = ? AND device_id = ? AND event_id IN (
			SELECT event_id FROM history_event_ledger WHERE owner_id = ? AND device_id = ? AND event_id <> ?
			ORDER BY applied_at_ms DESC, event_id DESC LIMIT -1 OFFSET ?)`,
		string(owner), key, string(owner), key, eventID, historyLedgerCap-1)
	return err
}

// HistoryTokenMatches is the read-only C6/C7 pre-check run before any other
// report validation, or before the deletion PIN check. It never creates a
// token.
func (s *Store) HistoryTokenMatches(ctx context.Context, owner ProfileOwnerID, expected string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	return historyTokenMatches(ctx, s.eventsW, owner, expected)
}

// HistoryToken returns the owner's live token, or "" when it has none. It
// never creates one.
func (s *Store) HistoryToken(ctx context.Context, owner ProfileOwnerID) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return "", err
	}
	return currentHistoryToken(ctx, s.eventsW, owner)
}

// OfflineOwner returns the history token for the live Profile that holds owner,
// creating it on first read (C8). A deleted Profile's owner (tombstoned, or no
// Profile row) answers ErrHistoryOwnerGone.
func (s *Store) OfflineOwner(ctx context.Context, profileID ProfileID, owner ProfileOwnerID) (string, error) {
	if profileID == "" || owner == "" {
		return "", ErrHistoryOwnerGone
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return "", err
	}
	var one int
	err := s.catalogW.QueryRowContext(ctx, `SELECT 1 FROM profile WHERE id = ? AND owner_id = ?`, profileID, string(owner)).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrHistoryOwnerGone
	}
	if err != nil {
		return "", err
	}
	token, err := newHistoryToken()
	if err != nil {
		return "", err
	}
	tx, err := s.eventsW.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	issued, err := historyTokenIssueMSTx(ctx, tx, timeToMillis(s.serverNow().UTC()))
	if err != nil {
		return "", err
	}
	// Insert-if-absent: an existing live token is kept, and a tombstone wins
	// over a racing first read, so a deleted Profile's history stays dead.
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO history_token(owner_id, token, tombstoned, updated_at_ms) VALUES (?, ?, 0, ?)
		ON CONFLICT(owner_id) DO NOTHING`, string(owner), token, issued); err != nil {
		return "", err
	}
	current, err := currentHistoryToken(ctx, tx, owner)
	if err != nil {
		return "", err
	}
	if current == "" {
		return "", ErrHistoryOwnerGone
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return current, nil
}

// tombstoneHistoryToken is the first step of Profile deletion (C5): the owner's
// token is tombstoned and its ledger dropped in events.db before the catalog
// transaction deletes the Profile, so no report or deletion naming the old
// token can apply once the Profile is gone.
func (s *Store) tombstoneHistoryToken(ctx context.Context, owner ProfileOwnerID) error {
	if owner == "" {
		return nil
	}
	tx, err := s.eventsW.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO history_token(owner_id, token, tombstoned, updated_at_ms) VALUES (?, '', 1, ?)
		ON CONFLICT(owner_id) DO UPDATE SET token = '', tombstoned = 1, updated_at_ms = excluded.updated_at_ms`,
		string(owner), timeToMillis(s.serverNow().UTC())); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM history_event_ledger WHERE owner_id = ?`, string(owner)); err != nil {
		return err
	}
	return tx.Commit()
}

// historyWriteOwnerRead reads a playback write's Profile owner ID from the
// catalog read pool, for a write path that must not wait on the catalog
// writer. A deleted (retired) Profile answers ErrHistoryOwnerGone, so a legacy
// report that arrives after Profile deletion completed cannot recreate its
// history (C5). A Profile ID that never existed answers "" with no error.
func (s *Store) historyWriteOwnerRead(ctx context.Context, profileID ProfileID) (ProfileOwnerID, error) {
	var owner string
	err := s.catalogR.QueryRowContext(ctx, `SELECT owner_id FROM profile WHERE id = ?`, profileID).Scan(&owner)
	if !errors.Is(err, sql.ErrNoRows) {
		return ProfileOwnerID(owner), err
	}
	var one int
	err = s.catalogR.QueryRowContext(ctx, `SELECT 1 FROM retired_profile_id WHERE profile_id = ?`, profileID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return "", ErrHistoryOwnerGone
}

// profileOwnerIDLocked reads a Profile's owner ID from the catalog. A missing
// Profile answers "" with no error.
func (s *Store) profileOwnerIDLocked(ctx context.Context, profileID ProfileID) (ProfileOwnerID, error) {
	var owner string
	err := s.catalogW.QueryRowContext(ctx, `SELECT owner_id FROM profile WHERE id = ?`, profileID).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return ProfileOwnerID(owner), err
}
