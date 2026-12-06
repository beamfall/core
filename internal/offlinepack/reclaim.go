package offlinepack

import (
	"context"
	"errors"

	"github.com/beamfall/core/internal/store"
)

// ReclaimWatchedJobKind identifies the background job that revokes and sweeps
// watched Offline Packs for opted-in profiles.
const ReclaimWatchedJobKind store.JobKind = "offline-pack-reclaim-watched"

// ReclaimWatched revokes any ready Offline Pack owned by profileID whose every
// frozen item is marked watched by profileID, then sweeps terminal pack files
// from disk. Returns the number of packs revoked.
func (s *Service) ReclaimWatched(ctx context.Context, profileID store.ProfileID) (int, error) {
	if profileID == "" {
		return 0, errors.New("offlinepack: profile ID is required")
	}
	watched, err := s.store.WatchedMediaForProfile(ctx, profileID)
	if err != nil {
		return 0, err
	}
	if len(watched) == 0 {
		return 0, nil
	}
	packs, err := s.store.OfflinePacksForProfile(ctx, profileID)
	if err != nil {
		return 0, err
	}

	reclaimed := 0
	for _, pack := range packs {
		if err := ctx.Err(); err != nil {
			return reclaimed, err
		}
		if pack.State != store.OfflinePackReady {
			continue
		}
		items, err := s.store.OfflinePackItems(ctx, pack.ID)
		if err != nil {
			return reclaimed, err
		}
		if len(items) == 0 || !allItemsWatched(items, watched) {
			continue
		}
		if _, err := s.Revoke(ctx, pack.ID, profileID); err != nil {
			if errors.Is(err, store.ErrOfflinePackNotFound) {
				continue
			}
			return reclaimed, err
		}
		reclaimed++
	}
	if reclaimed > 0 {
		if err := s.sweepTerminalPackFiles(ctx); err != nil {
			return reclaimed, err
		}
	}
	return reclaimed, nil
}

// ReclaimWatchedDue runs ReclaimWatched for every profile whose
// profile.offline-pack-reclaim-watched preference is enabled ("on").
func (s *Service) ReclaimWatchedDue(ctx context.Context) (int, error) {
	profiles, err := s.store.ProfilesWithReclaimWatched(ctx)
	if err != nil {
		return 0, err
	}
	total := 0
	var errs []error
	for _, profileID := range profiles {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		n, err := s.ReclaimWatched(ctx, profileID)
		total += n
		if err != nil {
			errs = append(errs, err)
		}
	}
	return total, errors.Join(errs...)
}

// HandleReclaimWatchedJob runs one scheduled sweep of watched Offline Packs
// for opted-in profiles, returning the count revoked.
func (s *Service) HandleReclaimWatchedJob(ctx context.Context) (int, error) {
	return s.ReclaimWatchedDue(ctx)
}

func allItemsWatched(items []store.OfflinePackItem, watched map[store.MediaID]bool) bool {
	for _, item := range items {
		if !watched[item.MediaID] {
			return false
		}
	}
	return true
}
