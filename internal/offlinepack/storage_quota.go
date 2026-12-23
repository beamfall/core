package offlinepack

import (
	"context"
	"errors"
	"fmt"

	"github.com/beamfall/core/internal/store"
)

var (
	// ErrStorageQuota is returned when a build would take the server, the
	// Profile or the Device past its configured Offline Pack storage quota.
	ErrStorageQuota = errors.New("offline pack exceeds storage quota")
	// ErrStorageFull is returned when the pack volume lacks the free space a
	// build needs, so it fails before it writes a byte.
	ErrStorageFull = errors.New("offline pack volume lacks free space")
)

// StorageQuota bounds the Offline Pack bytes held on the server. Every limit
// is in plaintext bytes and zero means unlimited, except MinFreeBytes, the
// free space a build must leave on the pack volume.
type StorageQuota struct {
	Global       uint64
	PerProfile   uint64
	PerDevice    uint64
	MinFreeBytes uint64
}

// SetStorageQuota installs the Offline Pack storage quotas.
func (s *Service) SetStorageQuota(quota StorageQuota) {
	s.quotaMu.Lock()
	defer s.quotaMu.Unlock()
	s.quota = quota
}

type storageReservation struct {
	profile     store.ProfileID
	device      store.DeviceID
	bytes, disk uint64
}

func (s *Service) releaseStorage(r *storageReservation) {
	s.quotaMu.Lock()
	defer s.quotaMu.Unlock()
	delete(s.reservations, r)
}

func (s *Service) growStorage(ctx context.Context, r *storageReservation, running uint64) error {
	if running <= r.bytes {
		return nil
	}
	return s.reserveStorage(ctx, r, running, max(r.disk, running))
}

// admitStorage is the pre-transcode preflight. It sizes the build from the
// bytes it already knows (originals) and the transcode presets' estimate, then
// refuses it against the quotas and the volume's free space (statfs) before
// any transcode runs.
func (s *Service) admitStorage(ctx context.Context, r *storageReservation, sources []packBuildSource, quality string) error {
	var sealed, staged uint64
	for _, source := range sources {
		if !source.transcode {
			sealed += source.size
			continue
		}
		estimate := s.estimateTranscodeBytes(source, quality)
		sealed += estimate
		staged += estimate
	}
	if sealed+staged < sealed {
		return ErrStorageFull
	}
	return s.reserveStorage(ctx, r, sealed, sealed+staged)
}

// estimateTranscodeBytes is a transcoded item's preset bitrate over its
// duration, zero when either is unknown.
func (s *Service) estimateTranscodeBytes(source packBuildSource, quality string) uint64 {
	if s.qualityKbps == nil || source.duration <= 0 {
		return 0
	}
	rate, ok := s.qualityKbps(quality)
	if !ok {
		return 0
	}
	kbps := max(rate.VideoKbps, 0) + max(rate.AudioKbps, 0)
	return uint64(source.duration.Seconds()) * uint64(kbps) * 1000 / 8 //nolint:gosec // non-negative by construction
}

// Serialize the usage snapshot and reservation update, never the transcode.
// A build holds its reservation until its catalog commit or cleanup completes.
func (s *Service) reserveStorage(ctx context.Context, r *storageReservation, want, disk uint64) error {
	s.quotaMu.Lock()
	defer s.quotaMu.Unlock()
	q := s.quota
	var usage store.OfflinePackStorageUsage
	if q.Global != 0 || q.PerProfile != 0 || q.PerDevice != 0 {
		var err error
		usage, err = s.store.OfflinePackStorageUsage(ctx, r.profile, r.device)
		if err != nil {
			return err
		}
	}
	var global, profile, device, reserved uint64
	for other := range s.reservations {
		if other == r {
			continue
		}
		global += other.bytes
		reserved += other.disk
		if r.profile == other.profile {
			profile += other.bytes
		}
		if r.device == other.device {
			device += other.bytes
		}
	}
	for _, limit := range []struct {
		name  string
		quota uint64
		used  int64
		held  uint64
	}{
		{"server", q.Global, usage.Global, global},
		{"profile", q.PerProfile, usage.Profile, profile},
		{"device", q.PerDevice, usage.Device, device},
	} {
		if limit.quota == 0 {
			continue
		}
		used := uint64(max(limit.used, 0)) //nolint:gosec // clamped non-negative
		if used > limit.quota || limit.held > limit.quota-used || want > limit.quota-used-limit.held {
			return fmt.Errorf("%w: %s limit %d bytes", ErrStorageQuota, limit.name, limit.quota)
		}
	}
	if reserved+disk < reserved {
		return ErrStorageFull
	}
	if err := s.checkFreeSpace(reserved + disk); err != nil {
		return err
	}
	if s.reservations == nil {
		s.reservations = make(map[*storageReservation]struct{})
	}
	r.bytes, r.disk = want, disk
	s.reservations[r] = struct{}{}
	return nil
}

// checkFreeSpace refuses a build that needs more than the pack volume has
// free beyond the configured reserve.
func (s *Service) checkFreeSpace(need uint64) error {
	free := s.freeBytes
	if free == nil {
		free = diskFreeBytes
	}
	avail, err := free(s.packRoot)
	if err != nil {
		return fmt.Errorf("offline pack free-space check: %w", err)
	}
	if avail < s.quota.MinFreeBytes || need > avail-s.quota.MinFreeBytes {
		return fmt.Errorf("%w: need %d bytes, %d free", ErrStorageFull, need, avail)
	}
	return nil
}

// releaseTranscode frees one item's staged transcode as soon as its bytes are
// sealed, instead of holding every transcode until the build returns.
func releaseTranscode(source *packBuildSource) {
	removeTranscodes([]packBuildSource{*source})
	source.staged = nil
	source.transcoded = false
}
