package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

const archivePluginRenameMarker = "migration.archive_plugin_rename"

// legacyPluginIDAliases maps retired first-party plugin IDs to their canonical
// IDs so existing databases, configs, and callers using "familyarchive"
// upgrade cleanly to "archive".
var legacyPluginIDAliases = map[string]string{
	"familyarchive": "archive",
}

// CanonicalPluginID resolves a legacy plugin ID alias (such as "familyarchive"
// -> "archive") to its canonical ID, returning id unchanged otherwise.
func CanonicalPluginID(id string) string {
	if canonical, ok := legacyPluginIDAliases[id]; ok {
		return canonical
	}
	return id
}

func migrateLegacyPluginIDs(ctx context.Context, db *sql.DB, now time.Time) error {
	var done bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM server_config WHERE key = ?)`, archivePluginRenameMarker).Scan(&done); err != nil {
		return err
	}
	if done {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	directUpdateStmts := []string{
		`UPDATE library SET plugin_id = ? WHERE plugin_id = ?`,
		`UPDATE artwork_candidate SET plugin_id = ? WHERE plugin_id = ?`,
		`UPDATE unmatched_queue SET plugin_id = ? WHERE plugin_id = ?`,
		`UPDATE media_metadata_provenance SET plugin_id = ? WHERE plugin_id = ?`,
		`UPDATE media_artwork_action SET plugin_id = ? WHERE plugin_id = ?`,
		`UPDATE identify_request SET plugin_id = ? WHERE plugin_id = ?`,
	}
	uniqueKeyPairs := [][2]string{
		{`UPDATE OR IGNORE plugin_activation SET plugin_id = ? WHERE plugin_id = ?`, `DELETE FROM plugin_activation WHERE plugin_id = ?`},
		{`UPDATE OR IGNORE profile_certification_ceiling SET plugin_id = ? WHERE plugin_id = ?`, `DELETE FROM profile_certification_ceiling WHERE plugin_id = ?`},
		{`UPDATE OR IGNORE integration_worker SET plugin_id = ? WHERE plugin_id = ?`, `DELETE FROM integration_worker WHERE plugin_id = ?`},
		{`UPDATE OR IGNORE plugin_grant SET plugin_id = ? WHERE plugin_id = ?`, `DELETE FROM plugin_grant WHERE plugin_id = ?`},
		{`UPDATE OR IGNORE plugin_update_source SET plugin_id = ? WHERE plugin_id = ?`, `DELETE FROM plugin_update_source WHERE plugin_id = ?`},
		{`UPDATE OR IGNORE plugin_worker_state SET plugin_id = ? WHERE plugin_id = ?`, `DELETE FROM plugin_worker_state WHERE plugin_id = ?`},
		{`UPDATE OR IGNORE profile_player_spec_override SET plugin_id = ? WHERE plugin_id = ?`, `DELETE FROM profile_player_spec_override WHERE plugin_id = ?`},
	}

	var changed int64
	for legacy, canonical := range legacyPluginIDAliases {
		for _, stmt := range directUpdateStmts {
			res, err := tx.ExecContext(ctx, stmt, canonical, legacy)
			if err != nil {
				return fmt.Errorf("migrate plugin_id %s -> %s (%s): %w", legacy, canonical, stmt, err)
			}
			n, _ := res.RowsAffected()
			changed += n
		}
		for _, pair := range uniqueKeyPairs {
			res, err := tx.ExecContext(ctx, pair[0], canonical, legacy)
			if err != nil {
				return fmt.Errorf("migrate plugin_id %s -> %s (%s): %w", legacy, canonical, pair[0], err)
			}
			n, _ := res.RowsAffected()
			changed += n
			res, err = tx.ExecContext(ctx, pair[1], legacy)
			if err != nil {
				return fmt.Errorf("cleanup plugin_id %s (%s): %w", legacy, pair[1], err)
			}
			n, _ = res.RowsAffected()
			changed += n
		}
		oldPrefix := pluginConfigPrefix + legacy + "."
		newPrefix := pluginConfigPrefix + canonical + "."
		res, err := tx.ExecContext(ctx, `
			UPDATE OR IGNORE server_config
			SET key = ? || substr(key, ?)
			WHERE key LIKE ?`,
			newPrefix, len(oldPrefix)+1, oldPrefix+"%",
		)
		if err != nil {
			return fmt.Errorf("migrate server_config prefix %s -> %s: %w", oldPrefix, newPrefix, err)
		}
		n, _ := res.RowsAffected()
		changed += n
		res, err = tx.ExecContext(ctx, `DELETE FROM server_config WHERE key LIKE ?`, oldPrefix+"%")
		if err != nil {
			return fmt.Errorf("cleanup server_config prefix %s: %w", oldPrefix, err)
		}
		n, _ = res.RowsAffected()
		changed += n
	}

	if changed == 0 {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO server_config(key, value, updated_at_ms)
		VALUES (?, '1', ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at_ms = excluded.updated_at_ms`,
		archivePluginRenameMarker, timeToMillis(now),
	); err != nil {
		return err
	}
	return tx.Commit()
}

func migrateLegacyEncryptedLibraryPluginIDs(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmts := []string{
		`UPDATE artwork_candidate SET plugin_id = ? WHERE plugin_id = ?`,
		`UPDATE unmatched_queue SET plugin_id = ? WHERE plugin_id = ?`,
		`UPDATE media_metadata_provenance SET plugin_id = ? WHERE plugin_id = ?`,
		`UPDATE media_artwork_action SET plugin_id = ? WHERE plugin_id = ?`,
	}
	for legacy, canonical := range legacyPluginIDAliases {
		for _, stmt := range stmts {
			if _, err := tx.ExecContext(ctx, stmt, canonical, legacy); err != nil {
				return fmt.Errorf("migrate encrypted plugin_id %s -> %s (%s): %w", legacy, canonical, stmt, err)
			}
		}
	}
	return tx.Commit()
}
