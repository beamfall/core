package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
)

// ErrIdentificationStale refuses a commit whose ExpectState no longer matches
// the Media's identification state: another writer appended a revision or
// changed a manual lock or the operator ordinal after the caller read it.
// Nothing is written.
const ErrIdentificationStale = ValidationError("identification state changed after it was read")

// MediaIdentificationState digests what a Fix Match plan binds on one visible
// Media: its newest identification revision, its manual and local field locks
// (and locked field values), its manual and local relation locks, its applied
// artwork selections, and its operator ordinal. A commit that names the digest
// in IdentificationCommit.ExpectState compares it again inside its own
// transaction, so a lock edit, metadata edit, relation edit, artwork change,
// scan, refresh or other identification that lands after the read refuses the
// commit whichever path wrote it (CORE-0707).
func (s *Store) MediaIdentificationState(ctx context.Context, id MediaID, filter LibraryFilter) (string, error) {
	if id == "" {
		return "", ValidationError("media ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return "", err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, id)
	if err != nil {
		return "", err
	}
	if _, err := s.visibleMediaSQLFrom(ctx, plane.reader, id, filter); err != nil {
		return "", err
	}
	return mediaIdentificationStateFrom(ctx, plane.reader, id, plane.encrypted)
}

// MediaRelationLock is one manual or local Media-target relation lock on a Media.
type MediaRelationLock struct {
	FromEntityID EntityID
	EntityTitle  string
	Relation     string
	Local        bool
	Locked       bool
}

// MediaRelationLocks lists every manual or local Media-target relation lock on
// one visible Media in deterministic (relation, from_entity_id) order.
func (s *Store) MediaRelationLocks(ctx context.Context, id MediaID, filter LibraryFilter) ([]MediaRelationLock, error) {
	if id == "" {
		return nil, ValidationError("media ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, id)
	if err != nil {
		return nil, err
	}
	if _, err := s.visibleMediaSQLFrom(ctx, plane.reader, id, filter); err != nil {
		return nil, err
	}
	rows, err := plane.reader.QueryContext(ctx, `
		SELECT r.from_entity_id, e.title, r.relation,
		       COALESCE(r.writer, '') = ? AS local,
		       r.operator_locked_at_ms IS NOT NULL AS locked
		FROM entity_relation r
		JOIN entity e ON e.id = r.from_entity_id
		WHERE r.to_media_id = ? AND e.trashed_at_ms IS NULL
		  AND (r.operator_locked_at_ms IS NOT NULL OR r.writer = ?)
		ORDER BY r.relation, r.from_entity_id`,
		LocalRelationWriter, id, LocalRelationWriter)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var locks []MediaRelationLock
	for rows.Next() {
		var lock MediaRelationLock
		if err := rows.Scan(&lock.FromEntityID, &lock.EntityTitle, &lock.Relation, &lock.Local, &lock.Locked); err != nil {
			return nil, err
		}
		locks = append(locks, lock)
	}
	return locks, rows.Err()
}

type identificationStateQueryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func mediaIdentificationStateFrom(ctx context.Context, q identificationStateQueryer, id MediaID, encrypted bool) (string, error) {
	type lockedFieldValue struct {
		Field string
		Type  string
		Value string
	}
	type lockedRelation struct {
		FromEntityID EntityID
		Relation     string
		EntityTitle  string
		Attributes   string
		SortOrder    sql.NullInt64
		Writer       string
		LockedAtMS   sql.NullInt64
		LockOne      bool
	}
	type appliedArtwork struct {
		Slot          string
		CandidateID   string
		SourceURL     string
		PublicationID string
	}
	var state struct {
		Revision           int64
		RequestID          sql.NullString
		Title              string
		Summary            string
		Year               int
		SortTitle          string
		Locks              [][2]string
		LockedFieldValues  []lockedFieldValue
		Ordinal            *MediaOrdinal
		Relations          []lockedRelation
		RelationActivityID int64
		AppliedArtwork     []appliedArtwork
	}
	err := q.QueryRowContext(ctx, `
		SELECT revision, request_id FROM media_identification_revision
		WHERE media_id = ? ORDER BY revision DESC LIMIT 1`, id).Scan(&state.Revision, &state.RequestID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	err = q.QueryRowContext(ctx, `
		SELECT title, COALESCE(summary, ''), COALESCE(year, 0) FROM media WHERE id = ?`, id).
		Scan(&state.Title, &state.Summary, &state.Year)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if !encrypted {
		err = q.QueryRowContext(ctx, `SELECT sort_title FROM media_sort_title WHERE media_id = ?`, id).Scan(&state.SortTitle)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
	}
	rows, err := q.QueryContext(ctx,
		"SELECT field, source FROM media_field_provenance WHERE media_id = ? AND source IN (?, ?) ORDER BY field",
		id, string(MutationSourceManual), string(MutationSourceLocal))
	if err != nil {
		return "", err
	}
	for rows.Next() {
		var lock [2]string
		if err := rows.Scan(&lock[0], &lock[1]); err != nil {
			_ = rows.Close()
			return "", err
		}
		state.Locks = append(state.Locks, lock)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return "", err
	}
	for _, query := range []string{
		`SELECT p.field, t.field_type, t.value FROM media_field_provenance p
		 JOIN media_field_text t ON t.media_id = p.media_id AND t.field = p.field
		 WHERE p.media_id = ? AND p.source IN (?, ?) ORDER BY p.field`,
		`SELECT p.field, t.field_type, CAST(t.value AS TEXT) FROM media_field_provenance p
		 JOIN media_field_real t ON t.media_id = p.media_id AND t.field = p.field
		 WHERE p.media_id = ? AND p.source IN (?, ?) ORDER BY p.field`,
		`SELECT p.field, t.field_type, CAST(t.value AS TEXT) FROM media_field_provenance p
		 JOIN media_field_int t ON t.media_id = p.media_id AND t.field = p.field
		 WHERE p.media_id = ? AND p.source IN (?, ?) ORDER BY p.field`,
		`SELECT p.field, t.field_type, CAST(t.value_ms AS TEXT) FROM media_field_provenance p
		 JOIN media_field_date t ON t.media_id = p.media_id AND t.field = p.field
		 WHERE p.media_id = ? AND p.source IN (?, ?) ORDER BY p.field`,
	} {
		valRows, err := q.QueryContext(ctx, query, id, string(MutationSourceManual), string(MutationSourceLocal))
		if err != nil {
			return "", err
		}
		for valRows.Next() {
			var fv lockedFieldValue
			if err := valRows.Scan(&fv.Field, &fv.Type, &fv.Value); err != nil {
				_ = valRows.Close()
				return "", err
			}
			state.LockedFieldValues = append(state.LockedFieldValues, fv)
		}
		if err := errors.Join(valRows.Err(), valRows.Close()); err != nil {
			return "", err
		}
	}
	var ordinal MediaOrdinal
	err = q.QueryRowContext(ctx,
		`SELECT sequence, ordinal_index, parent_key FROM media_operator_ordinal WHERE media_id = ?`, id).
		Scan(&ordinal.Sequence, &ordinal.Index, &ordinal.Parent)
	switch {
	case err == nil:
		state.Ordinal = &ordinal
	case !errors.Is(err, sql.ErrNoRows):
		return "", err
	}
	relRows, err := q.QueryContext(ctx, `
		SELECT r.from_entity_id, r.relation, e.title, COALESCE(r.attributes, ''),
		       r.sort_order, COALESCE(r.writer, ''), r.operator_locked_at_ms, r.operator_lock_one
		FROM entity_relation r
		JOIN entity e ON e.id = r.from_entity_id
		WHERE r.to_media_id = ? AND e.trashed_at_ms IS NULL
		  AND (r.operator_locked_at_ms IS NOT NULL OR r.writer = ?)
		ORDER BY r.relation, r.from_entity_id`,
		id, LocalRelationWriter)
	if err != nil {
		return "", err
	}
	for relRows.Next() {
		var rel lockedRelation
		if err := relRows.Scan(&rel.FromEntityID, &rel.Relation, &rel.EntityTitle, &rel.Attributes,
			&rel.SortOrder, &rel.Writer, &rel.LockedAtMS, &rel.LockOne); err != nil {
			_ = relRows.Close()
			return "", err
		}
		state.Relations = append(state.Relations, rel)
	}
	if err := errors.Join(relRows.Err(), relRows.Close()); err != nil {
		return "", err
	}
	if err := q.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(id), 0) FROM media_relation_activity WHERE media_id = ?`, id).
		Scan(&state.RelationActivityID); err != nil {
		return "", err
	}
	artRows, err := q.QueryContext(ctx, `
		SELECT slot, id, source_url, publication_id FROM artwork_candidate
		WHERE media_id = ? AND applied = 1 ORDER BY slot, id`, id)
	if err != nil {
		return "", err
	}
	for artRows.Next() {
		var art appliedArtwork
		if err := artRows.Scan(&art.Slot, &art.CandidateID, &art.SourceURL, &art.PublicationID); err != nil {
			_ = artRows.Close()
			return "", err
		}
		state.AppliedArtwork = append(state.AppliedArtwork, art)
	}
	if err := errors.Join(artRows.Err(), artRows.Close()); err != nil {
		return "", err
	}
	payload, err := json.Marshal(state)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:]), nil
}
