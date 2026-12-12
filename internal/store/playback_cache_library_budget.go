package store

import (
	"context"
	"strconv"
	"strings"
	"time"
)

// configPlaybackCacheLibraryBudgetPrefix keys a Library's own precompute disk
// budget in server_config (CORE-3526). An absent row inherits the global
// playback-cache budget; a stored 0 disables precompute for the Library.
const configPlaybackCacheLibraryBudgetPrefix = "playback_cache.library_budget."

// PlaybackCacheLibraryBudgets lists the per-Library precompute budgets in
// bytes. A Library with no entry inherits the global budget.
func (s *Store) PlaybackCacheLibraryBudgets(ctx context.Context) (map[LibraryID]int64, error) {
	values, err := s.serverConfigValues(ctx)
	if err != nil {
		return nil, err
	}
	budgets := map[LibraryID]int64{}
	for key, value := range values {
		id, ok := strings.CutPrefix(key, configPlaybackCacheLibraryBudgetPrefix)
		if !ok || id == "" {
			continue
		}
		if n, err := strconv.ParseInt(value, 10, 64); err == nil && n >= 0 {
			budgets[LibraryID(id)] = n
		}
	}
	return budgets, nil
}

// SetPlaybackCacheLibraryBudget stores a Library's precompute budget in bytes,
// or reverts it to the global default when bytes is nil. It takes effect for
// the next admission without a restart.
func (s *Store) SetPlaybackCacheLibraryBudget(ctx context.Context, id LibraryID, bytes *int64, now time.Time) error {
	if id == "" {
		return ValidationError("library ID is required")
	}
	key := configPlaybackCacheLibraryBudgetPrefix + string(id)
	if bytes == nil {
		return s.clearServerConfigValues(ctx, []string{key})
	}
	if *bytes < 0 {
		return ValidationError("playback cache budget must be non-negative")
	}
	return s.setServerConfigValues(ctx, map[string]string{key: strconv.FormatInt(*bytes, 10)}, now)
}

// PlaybackRenditionReadyBytesForLibrary sums the ready rendition bytes of one
// Library: its rows in the shared catalog (joined to Media) and, for an
// Unsealed Encrypted Library, every row of its own plane.
func (s *Store) PlaybackRenditionReadyBytesForLibrary(ctx context.Context, id LibraryID) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return 0, err
	}
	var total int64
	for _, plane := range s.playbackRenditionPlanesLocked() {
		query, args := `SELECT COALESCE(SUM(size_bytes), 0) FROM playback_rendition WHERE status = 'ready'`, []any(nil)
		switch {
		case !plane.encrypted:
			query = `SELECT COALESCE(SUM(r.size_bytes), 0) FROM playback_rendition r
				JOIN media m ON m.id = r.media_id WHERE r.status = 'ready' AND m.library_id = ?`
			args = []any{id}
		case plane.libraryID != id:
			continue
		}
		var n int64
		if err := plane.reader.QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
			return 0, err
		}
		total += n
	}
	return total, nil
}
