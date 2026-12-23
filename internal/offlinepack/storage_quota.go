package offlinepack

import (
	"context"
	"errors"
	"fmt"

	"github.com/beamfall/core/internal/auth"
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
	s.quota = quota
}

// admitStorage is the pre-transcode preflight. It sizes the build from the
// bytes it already knows (originals) and the transcode presets' estimate, then
// refuses it against the quotas and the volume's free space (statfs) before
// any transcode runs.
func (s *Service) admitStorage(ctx context.Context, scope auth.Scope, sources []packBuildSource, quality string) error {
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
	if err := s.checkQuota(ctx, scope, sealed); err != nil {
		return err
	}
	return s.checkFreeSpace(sealed + staged)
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

// checkQuota refuses want more bytes when the live packs plus want would pass
// a configured global, per-Profile or per-Device quota.
func (s *Service) checkQuota(ctx context.Context, scope auth.Scope, want uint64) error {
	q := s.quota
	if q.Global == 0 && q.PerProfile == 0 && q.PerDevice == 0 {
		return nil
	}
	usage, err := s.store.OfflinePackStorageUsage(ctx, scope.ProfileID, scope.DeviceID)
	if err != nil {
		return err
	}
	for _, limit := range []struct {
		name  string
		quota uint64
		used  int64
	}{
		{"server", q.Global, usage.Global},
		{"profile", q.PerProfile, usage.Profile},
		{"device", q.PerDevice, usage.Device},
	} {
		if limit.quota == 0 {
			continue
		}
		used := uint64(max(limit.used, 0)) //nolint:gosec // clamped non-negative
		if used > limit.quota || want > limit.quota-used {
			return fmt.Errorf("%w: %s limit %d bytes", ErrStorageQuota, limit.name, limit.quota)
		}
	}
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
