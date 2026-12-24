package offlinepack

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/beamfall/core/internal/encderiv"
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
// free space a build must leave on the pack volume, which is checked against
// the stored (framed) sizes of the files builds have yet to write.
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

// storageReservation holds one build's claim: bytes is plaintext, against the
// quotas; disk is the stored bytes it has yet to write, against free space.
// What is written has already left the volume's free space.
type storageReservation struct {
	profile     store.ProfileID
	device      store.DeviceID
	bytes, disk uint64
	// writing is the file being written now, and expect its share of disk.
	writing string
	expect  uint64
}

func (r *storageReservation) pendingDisk() uint64 {
	if r.writing == "" {
		return r.disk
	}
	info, err := os.Stat(r.writing)
	if err != nil {
		return r.disk
	}
	written := min(uint64(max(info.Size(), 0)), r.expect) //nolint:gosec // clamped non-negative
	return r.disk - min(written, r.disk)
}

func (s *Service) releaseStorage(r *storageReservation) {
	s.quotaMu.Lock()
	defer s.quotaMu.Unlock()
	delete(s.reservations, r)
}

// publishStorage commits a build's pack row and drops its reservation as one
// step, so no reserveWriting counts the pack both as usage and as reserved.
// A failed commit keeps the reservation until the build's files are removed.
func (s *Service) publishStorage(r *storageReservation, commit func() error) error {
	s.quotaMu.Lock()
	defer s.quotaMu.Unlock()
	err := commit()
	if err == nil {
		delete(s.reservations, r)
	}
	return err
}

// startWrite names the file the build writes next, so the part of it already
// on disk is not also counted as still to come.
func (s *Service) startWrite(r *storageReservation, path string, expect uint64) {
	s.quotaMu.Lock()
	defer s.quotaMu.Unlock()
	r.writing, r.expect = path, expect
}

// finishWrite drops a finished file's share from the bytes still to be written.
func (s *Service) finishWrite(r *storageReservation) {
	s.quotaMu.Lock()
	defer s.quotaMu.Unlock()
	r.disk -= min(r.expect, r.disk)
	r.writing, r.expect = "", 0
}

const (
	// transcodeHeadroom is claimed beyond what a running transcode has written,
	// so free space cannot be used up between two looks at its output. It is
	// far more than an encoder writes in one transcodeCapPoll.
	transcodeHeadroom = 64 << 20
	transcodeCapPoll  = 250 * time.Millisecond
)

// transcodeCapped runs one transcode within what is reserved for it. The claim
// is made before it starts and grows as the staged file at path does, which
// covers an unknown or low estimate (every part of a multi-part video has
// none); the transcode is cancelled once the claim is refused. running is the
// plaintext already finished.
func (s *Service) transcodeCapped(ctx context.Context, r *storageReservation, sources []packBuildSource, index int, quality, path string, running uint64, run func(context.Context) error) error {
	headroom, poll := s.transcodeHeadroom, s.transcodePoll
	if headroom == 0 {
		headroom = transcodeHeadroom
	}
	if poll == 0 {
		poll = transcodeCapPoll
	}
	// A copy: run records its result in sources while the watcher reads.
	sources = slices.Clone(sources)
	source := &sources[index]
	encrypted := source.encrypted
	estimate := s.estimateTranscodeBytes(*source, quality)
	claim := func() error {
		// The file holds stored bytes; the claims start from the plaintext.
		var written uint64
		if info, err := os.Stat(path); err == nil {
			written = uint64(max(info.Size(), 0)) //nolint:gosec // clamped non-negative
		}
		if encrypted {
			written = encderiv.StagePlaintext(written)
		}
		source.floor = written + headroom
		_, disk := s.buildDemand(sources, quality)
		return s.reserveWriting(ctx, r, max(r.bytes, running+written), disk,
			path, stagedFileSize(max(estimate, source.floor), encrypted))
	}
	if err := claim(); err != nil {
		return err
	}
	runCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var refused error
	done, watched := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(watched)
		ticker := time.NewTicker(poll)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-runCtx.Done():
				return
			case <-ticker.C:
				if err := claim(); err != nil {
					if ctx.Err() == nil {
						refused = err
						cancel(err)
					}
					return
				}
			}
		}
	}()
	err := run(runCtx)
	close(done)
	<-watched
	if err != nil && refused != nil {
		return refused
	}
	return err
}

// packFileSize is the size on disk of a sealed item: plaintext plus the BFOP
// header and per-chunk tags.
func packFileSize(plaintext uint64) uint64 {
	bounded := min(plaintext, BFOPMaxItemSize)
	size, err := BFOPFileSize(bounded)
	if err != nil {
		return plaintext
	}
	return size + (plaintext - bounded)
}

// stagedFileSize is the size on disk of a transcode awaiting sealing. An
// Encrypted Library's is staged as an at-rest stream.
func stagedFileSize(plaintext uint64, encrypted bool) uint64 {
	if !encrypted {
		return plaintext
	}
	return encderiv.StageSize(plaintext)
}

// buildDemand is what a build claims from here: the plaintext it will seal,
// and the stored bytes it has yet to write. A transcode still to run is sized
// by the presets' estimate and needs both its staged file and its sealed one.
func (s *Service) buildDemand(sources []packBuildSource, quality string) (sealed, disk uint64) {
	for _, source := range sources {
		size := source.size
		if source.transcode && !source.transcoded {
			size = max(s.estimateTranscodeBytes(source, quality), source.floor)
			disk += stagedFileSize(size, source.encrypted || s.isEncrypted(source.libraryID))
		}
		sealed += size
		disk += packFileSize(size)
	}
	return sealed, disk
}

// growStorage re-reserves after a transcode: the quota claim grows if the
// output beat the estimate, and the disk claim drops what is now written.
func (s *Service) growStorage(ctx context.Context, r *storageReservation, running uint64, sources []packBuildSource, quality string) error {
	_, disk := s.buildDemand(sources, quality)
	return s.reserveStorage(ctx, r, max(r.bytes, running), disk)
}

// admitStorage is the pre-transcode preflight. It sizes the build from the
// bytes it already knows (originals) and the transcode presets' estimate, then
// refuses it against the quotas and the volume's free space (statfs) before
// any transcode runs.
func (s *Service) admitStorage(ctx context.Context, r *storageReservation, sources []packBuildSource, quality string) error {
	sealed, disk := s.buildDemand(sources, quality)
	if disk < sealed {
		return ErrStorageFull
	}
	return s.reserveStorage(ctx, r, sealed, disk)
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
	return s.reserveWriting(ctx, r, want, disk, "", 0)
}

// reserveWriting is reserveStorage for a build that is writing path, whose
// share of disk is expect.
func (s *Service) reserveWriting(ctx context.Context, r *storageReservation, want, disk uint64, path string, expect uint64) error {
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
		reserved += other.pendingDisk()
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
	next := *r
	next.bytes, next.disk, next.writing, next.expect = want, disk, path, expect
	pending := next.pendingDisk()
	if reserved+pending < reserved {
		return ErrStorageFull
	}
	if err := s.checkFreeSpace(reserved + pending); err != nil {
		return err
	}
	if s.reservations == nil {
		s.reservations = make(map[*storageReservation]struct{})
	}
	*r = next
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
