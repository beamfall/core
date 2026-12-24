package store

import "context"

// dropLegacyOIDCPartyScreens finishes migration 0200 in the events database,
// which a catalog migration cannot reach. It only touches Devices that are
// already revoked, so running it on every open changes nothing further.
func (s *Store) dropLegacyOIDCPartyScreens(ctx context.Context) error {
	rows, err := s.catalogW.QueryContext(ctx,
		`SELECT id FROM device WHERE id GLOB 'dev-oidc-*' AND oidc_subject_key = '' AND revoked = 1`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []DeviceID
	for rows.Next() {
		var id DeviceID
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	nowMS := timeToMillis(s.now())
	for _, id := range ids {
		if _, err := s.eventsW.ExecContext(ctx,
			`UPDATE party_screen SET dropped_at_ms = ? WHERE device_id = ? AND dropped_at_ms IS NULL`, nowMS, id); err != nil {
			return err
		}
	}
	return nil
}
