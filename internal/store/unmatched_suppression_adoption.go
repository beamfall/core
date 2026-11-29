package store

import (
	"context"
	"database/sql"
)

type legacyFileSuppression struct {
	key, sourceHandle string
	actor             sql.NullString
	createdMS         int64
}

// adoptLegacyFileSuppressionsLocked runs under the store's write lock so a
// reset or seal cannot interleave with the move. An empty key visits all rows.
func (s *Store) adoptLegacyFileSuppressionsLocked(ctx context.Context, key string) error {
	legacy, err := loadLegacyFileSuppressions(ctx, s.catalogR, key)
	if err != nil || len(legacy) == 0 {
		return err
	}
	planes := s.unsealedEncryptedPlanesLocked()
	type adoption struct {
		key, recordID string
		encrypted     bool
	}
	var adopted []adoption
	for _, row := range legacy {
		plane, recordID, err := s.legacyFileSuppressionOwnerLocked(ctx, planes, row.sourceHandle)
		if err != nil {
			return err
		}
		if recordID == "" {
			continue
		}
		if plane.encrypted {
			// Commit on the protected plane before removing the catalog copy.
			// A retry after interruption preserves any already-owned row.
			_, err := plane.writer.ExecContext(ctx, `
				INSERT INTO unmatched_suppression(scope, scope_key, record_id, source_handle, actor_profile_id, created_at_ms)
				VALUES (?, ?, ?, ?, ?, ?)
				ON CONFLICT(scope, scope_key) DO NOTHING
			`, SuppressionScopeFile, row.key, recordID, row.sourceHandle, row.actor, row.createdMS)
			if err != nil {
				return err
			}
		}
		adopted = append(adopted, adoption{key: row.key, recordID: recordID, encrypted: plane.encrypted})
	}
	if len(adopted) == 0 {
		return nil
	}
	// Plaintext adoption assigns ownership in place. Use the catalog's secure
	// evacuation transaction to erase the copies moved to protected planes.
	return s.runEvacuationDeletesLocked(ctx, []evacuationPlan{{deleteRows: func(ctx context.Context, tx *sql.Tx) error {
		for _, row := range adopted {
			var err error
			if row.encrypted {
				_, err = tx.ExecContext(ctx, `
					DELETE FROM unmatched_suppression WHERE scope = ? AND scope_key = ? AND record_id IS NULL
				`, SuppressionScopeFile, row.key)
			} else {
				_, err = tx.ExecContext(ctx, `
					UPDATE unmatched_suppression SET record_id = ? WHERE scope = ? AND scope_key = ? AND record_id IS NULL
				`, row.recordID, SuppressionScopeFile, row.key)
			}
			if err != nil {
				return err
			}
		}
		return nil
	}}})
}

func loadLegacyFileSuppressions(ctx context.Context, reader *sql.DB, key string) ([]legacyFileSuppression, error) {
	rows, err := reader.QueryContext(ctx, `
		SELECT scope_key, source_handle, actor_profile_id, created_at_ms
		FROM unmatched_suppression
		WHERE scope = ? AND record_id IS NULL AND source_handle <> '' AND (? = '' OR scope_key = ?)
	`, SuppressionScopeFile, key, key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var legacy []legacyFileSuppression
	for rows.Next() {
		var row legacyFileSuppression
		if err := rows.Scan(&row.key, &row.sourceHandle, &row.actor, &row.createdMS); err != nil {
			return nil, err
		}
		legacy = append(legacy, row)
	}
	return legacy, rows.Err()
}

// legacyFileSuppressionOwnerLocked uses an exact path match. Resolved records
// are eligible. If the available records name multiple Libraries, keep the
// suppression unowned.
func (s *Store) legacyFileSuppressionOwnerLocked(ctx context.Context, planes []catalogPlane, sourceHandle string) (catalogPlane, string, error) {
	var catalogLibrary, catalogRecord sql.NullString
	var catalogEncrypted sql.NullBool
	var libraryCount int
	err := s.catalogR.QueryRowContext(ctx, `
		SELECT count(DISTINCT l.id), min(l.id), min(r.id), max(l.encrypted)
		FROM unmatched_record r JOIN library l ON l.id = r.library_id
		WHERE r.source_handle = ?
	`, sourceHandle).Scan(&libraryCount, &catalogLibrary, &catalogRecord, &catalogEncrypted)
	if err != nil || libraryCount > 1 {
		return catalogPlane{}, "", err
	}
	var owner catalogPlane
	var recordID string
	if catalogLibrary.Valid && !catalogEncrypted.Bool {
		owner.libraryID, recordID = LibraryID(catalogLibrary.String), catalogRecord.String
	}
	for _, plane := range planes {
		var match sql.NullString
		err := plane.reader.QueryRowContext(ctx, `
			SELECT min(id) FROM unmatched_record WHERE library_id = ? AND source_handle = ?
		`, plane.libraryID, sourceHandle).Scan(&match)
		if err != nil {
			return catalogPlane{}, "", err
		}
		if !match.Valid {
			continue
		}
		if recordID != "" || (catalogLibrary.Valid && LibraryID(catalogLibrary.String) != plane.libraryID) {
			return catalogPlane{}, "", nil
		}
		owner, recordID = plane, match.String
	}
	return owner, recordID, nil
}
