//go:build beamfall_dev_live && !beamfall_appstore

package store

import "context"

// DevelopmentLibraryIDAvailable prevents auto-seeding a suffixed duplicate
// when an unbound, trashed or permanently retired ID exists. Called only
// during exclusive server startup before serving requests or running jobs.
func (s *Store) DevelopmentLibraryIDAvailable(ctx context.Context, id LibraryID) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	var available bool
	err := s.catalogR.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT 1 FROM library WHERE id=?)
 AND NOT EXISTS(SELECT 1 FROM server_config WHERE key=?)`, id, libraryPurgedConfigPrefix+string(id)).Scan(&available)
	return available, err
}
