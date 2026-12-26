package store

import (
	"context"
	"sync"
)

// ScanProbeCache holds, for this process only, the media probes the scan took
// of one Library's files, so an unchanged rescan need not probe them again. It
// is nil for an encrypted Library, whose embedded tags must not outlive its
// lock.
func (s *Store) ScanProbeCache(ctx context.Context, libraryID LibraryID) *sync.Map {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.guardLocked() != nil {
		return nil
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if err != nil || plane.encrypted {
		return nil
	}
	return &s.scanProbes
}
