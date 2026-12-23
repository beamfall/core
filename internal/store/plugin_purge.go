package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
)

// PurgePluginData hard-deletes Libraries' Entities of the given Kinds plus all
// their dependent rows and plugin-scoped Media fields across plaintext and
// unsealed encrypted catalog planes (PANEL-8 / ADR-0104 Uninstall). It fails
// closed with ErrEncryptedLibraryDBDisabled if any bound encrypted Library is
// sealed before committing any deletes.
//
// Returns the number of Entity rows purged.
func (s *Store) PurgePluginData(ctx context.Context, libraries []LibraryID, kinds []string) (int64, error) {
	if len(libraries) == 0 {
		return 0, nil
	}
	for _, libraryID := range libraries {
		if libraryID == "" {
			return 0, ValidationError("library id is required")
		}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return 0, err
	}

	type planeLibraries struct {
		writer    *sql.DB
		libraries []LibraryID
	}
	planeOrder := make([]*sql.DB, 0, len(libraries))
	byPlane := make(map[*sql.DB]*planeLibraries, len(libraries))
	for _, libraryID := range libraries {
		plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
		if err != nil {
			return 0, err
		}
		group := byPlane[plane.writer]
		if group == nil {
			group = &planeLibraries{writer: plane.writer}
			byPlane[plane.writer] = group
			planeOrder = append(planeOrder, plane.writer)
		}
		group.libraries = append(group.libraries, libraryID)
	}

	var kindsJSON string
	if len(kinds) > 0 {
		encodedKinds, err := json.Marshal(kinds)
		if err != nil {
			return 0, err
		}
		kindsJSON = string(encodedKinds)
	}

	var totalPurged int64
	for _, writer := range planeOrder {
		group := byPlane[writer]
		libIDs := make([]string, len(group.libraries))
		for i, libraryID := range group.libraries {
			libIDs[i] = string(libraryID)
		}
		encodedLibs, err := json.Marshal(libIDs)
		if err != nil {
			return 0, err
		}
		libsJSON := string(encodedLibs)

		tx, err := writer.BeginTx(ctx, nil)
		if err != nil {
			return 0, err
		}
		var purged int64
		if len(kinds) > 0 {
			res, execErr := tx.ExecContext(ctx,
				"DELETE FROM entity WHERE library_id IN (SELECT value FROM json_each(?)) AND kind IN (SELECT value FROM json_each(?))",
				libsJSON, kindsJSON)
			if execErr != nil {
				_ = tx.Rollback()
				return 0, execErr
			}
			purged, _ = res.RowsAffected()
		}
		for _, table := range mediaFieldTables {
			// #nosec G202 -- table comes from fixed mediaFieldTables.
			if _, execErr := tx.ExecContext(ctx,
				"DELETE FROM "+table+" WHERE media_id IN (SELECT id FROM media WHERE library_id IN (SELECT value FROM json_each(?)))",
				libsJSON); execErr != nil {
				_ = tx.Rollback()
				return 0, execErr
			}
		}
		if _, execErr := tx.ExecContext(ctx,
			"DELETE FROM media_field_provenance WHERE media_id IN (SELECT id FROM media WHERE library_id IN (SELECT value FROM json_each(?)))",
			libsJSON); execErr != nil {
			_ = tx.Rollback()
			return 0, execErr
		}
		if err := tx.Commit(); err != nil {
			return 0, err
		}
		totalPurged += purged
	}
	return totalPurged, nil
}

// PurgePlugin purges all bound library entity data and operational state rows
// owned by pluginID during an explicit uninstall.
func (s *Store) PurgePlugin(ctx context.Context, pluginID string, libraries []LibraryID, kinds []string) (int64, error) {
	if !pluginConfigKeyPartPattern.MatchString(pluginID) {
		return 0, ValidationError("plugin id must be a lowercase slug")
	}
	purged, err := s.PurgePluginData(ctx, libraries, kinds)
	if err != nil {
		return 0, err
	}
	if err := s.PurgePluginOperationalState(ctx, pluginID); err != nil {
		return 0, err
	}
	return purged, nil
}

// PurgePluginOperationalState removes stored operational rows owned by pluginID
// (grants, update source, worker row, and server_config plugin/profile-link
// settings) during explicit uninstall.
func (s *Store) PurgePluginOperationalState(ctx context.Context, pluginID string) error {
	if !pluginConfigKeyPartPattern.MatchString(pluginID) {
		return ValidationError("plugin id must be a lowercase slug")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, stmt := range []string{
		`DELETE FROM plugin_grant WHERE plugin_id = ?`,
		`DELETE FROM plugin_update_source WHERE plugin_id = ?`,
		`DELETE FROM plugin_worker_state WHERE plugin_id = ?`,
		`DELETE FROM integration_worker WHERE plugin_id = ?`,
	} {
		if _, err := tx.ExecContext(ctx, stmt, pluginID); err != nil {
			return err
		}
	}
	configPattern := escapeLikeLiteral(pluginConfigPrefix+pluginID+".") + "%"
	linkPattern := escapeLikeLiteral(pluginProfileLinkPrefix+pluginID+".") + "%"
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM server_config WHERE key LIKE ? ESCAPE '\' OR key LIKE ? ESCAPE '\'`,
		configPattern, linkPattern); err != nil {
		return err
	}
	return tx.Commit()
}

func escapeLikeLiteral(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return s
}
