package store

import "context"

// ProfileOfflinePackReclaimWatchedPrefKey opts a Profile into automatic
// reclamation of ready Offline Packs once all frozen items are watched. Stored
// in profile_client_prefs with value "on"; absent/empty leaves reclamation off.
const ProfileOfflinePackReclaimWatchedPrefKey = "profile.offline-pack-reclaim-watched"

// WatchedMediaForProfile returns the set of MediaIDs currently marked watched
// for profileID.
func (s *Store) WatchedMediaForProfile(ctx context.Context, profileID ProfileID) (map[MediaID]bool, error) {
	if profileID == "" {
		return nil, ValidationError("profile ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	return s.watchedMediaLocked(ctx, profileID)
}

// ProfilesWithReclaimWatched lists ProfileIDs whose preference
// profile.offline-pack-reclaim-watched is set to "on".
func (s *Store) ProfilesWithReclaimWatched(ctx context.Context) ([]ProfileID, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	rows, err := s.catalogR.QueryContext(ctx, `
		SELECT profile_id
		FROM profile_client_prefs
		WHERE key = ? AND value = 'on'
		ORDER BY profile_id
	`, ProfileOfflinePackReclaimWatchedPrefKey)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var profiles []ProfileID
	for rows.Next() {
		var id ProfileID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		profiles = append(profiles, id)
	}
	return profiles, rows.Err()
}
