package playback

import (
	"context"
	"fmt"
	"math"
	"time"

	"golang.org/x/sys/unix"
)

const (
	defaultScratchMinHeadroom = uint64(5 << 30)
	defaultScratchHeadroomPct = uint64(10)
	scratchSessionAllowance   = uint64(4 << 20)
)

type scratchSpace struct {
	total     uint64
	available uint64
}

type scratchSpaceProbe func(string) (scratchSpace, error)

// WithScratchSpaceProbe replaces the filesystem-capacity probe. It exists for
// deterministic NAS, ENOSPC and lying-filesystem tests.
func WithScratchSpaceProbe(probe scratchSpaceProbe) SessionsOption {
	return func(s *Sessions) { s.scratchSpaceProbe = probe }
}

// WithAmpleScratchSpace makes the capacity probe report a fixed, nearly empty
// 1 TiB filesystem so tests do not depend on the host disk's fullness.
func WithAmpleScratchSpace() SessionsOption {
	return WithScratchSpaceProbe(func(string) (scratchSpace, error) {
		return scratchSpace{total: 1 << 40, available: 1 << 40}, nil
	})
}

// WithScratchBudget sets an optional global reservation maximum and an
// optional fixed free-space headroom. Zero selects no explicit maximum and
// the derived max(5 GiB, 10% filesystem) headroom respectively.
func WithScratchBudget(maxBytes, headroomBytes uint64) SessionsOption {
	return func(s *Sessions) {
		s.scratchMaxBytes = maxBytes
		s.scratchHeadroomBytes = headroomBytes
	}
}

// SetScratchBudget applies the operator's live-transcode scratch limits.
// Call it before the manager is published to request handlers.
func (s *Sessions) SetScratchBudget(maxBytes, headroomBytes uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scratchMaxBytes = maxBytes
	s.scratchHeadroomBytes = headroomBytes
}

func statScratchSpace(path string) (scratchSpace, error) {
	var stat unix.Statfs_t
	if err := unix.Statfs(path, &stat); err != nil {
		return scratchSpace{}, err
	}
	if stat.Bsize <= 0 {
		return scratchSpace{}, fmt.Errorf("scratch filesystem reported invalid block size %d", stat.Bsize)
	}
	blockSize := uint64(stat.Bsize)
	total, ok := saturatingUint64Mul(uint64(stat.Blocks), blockSize)
	if !ok {
		return scratchSpace{}, fmt.Errorf("scratch filesystem capacity overflows byte accounting")
	}
	available, ok := saturatingUint64Mul(uint64(stat.Bavail), blockSize)
	if !ok || available > total {
		return scratchSpace{}, fmt.Errorf("scratch filesystem reported invalid available capacity")
	}
	return scratchSpace{total: total, available: available}, nil
}

func (s *Sessions) probeScratchSpace() (scratchSpace, error) {
	probe := s.scratchSpaceProbe
	if probe == nil {
		probe = statScratchSpace
	}
	space, err := probe(s.dir)
	if err != nil {
		return scratchSpace{}, fmt.Errorf("probe transcode scratch capacity: %w", err)
	}
	if space.total == 0 || space.available > space.total {
		return scratchSpace{}, fmt.Errorf("probe transcode scratch capacity: invalid total/available bytes")
	}
	return space, nil
}

func scratchReservationBytes(rungs []Rung) (uint64, bool) {
	var largest uint64
	for _, rung := range rungs {
		segmentDuration := rungSegmentSeconds(rung)
		if rung.Bandwidth <= 0 || segmentDuration <= 0 {
			return 0, false
		}
		seconds := uint64(encodeAheadHighWater) * uint64(segmentDuration)
		bits, ok := saturatingUint64Mul(uint64(rung.Bandwidth), seconds)
		if !ok || bits > math.MaxUint64-7 {
			return 0, false
		}
		bytes := (bits + 7) / 8
		if bytes > math.MaxUint64-scratchSessionAllowance {
			return 0, false
		}
		bytes += scratchSessionAllowance
		if bytes > largest {
			largest = bytes
		}
	}
	return largest, largest > 0
}

func saturatingUint64Mul(left, right uint64) (uint64, bool) {
	if left == 0 || right == 0 {
		return 0, true
	}
	if left > math.MaxUint64/right {
		return math.MaxUint64, false
	}
	return left * right, true
}

// reserveScratchLocked charges the largest encode-ahead window the session
// may switch to. The statfs snapshot was taken before acquiring Sessions.mu;
// concurrent admissions remain linearized by scratchReservedBytes here.
func (s *Sessions) reserveScratchLocked(path *scratchPath, rungs []Rung, space scratchSpace) (bool, error) {
	if path == nil {
		return false, fmt.Errorf("%w: scratch path is unavailable", ErrTranscodeCapacity)
	}
	estimate, ok := scratchReservationBytes(rungs)
	if !ok {
		return false, fmt.Errorf("%w: scratch reservation estimate is invalid", ErrTranscodeCapacity)
	}
	if path.reservedBytes >= estimate {
		return false, nil
	}
	delta := estimate - path.reservedBytes
	headroom := s.scratchHeadroomBytes
	if headroom == 0 {
		headroom = max(defaultScratchMinHeadroom, space.total/defaultScratchHeadroomPct)
	}
	if space.available <= headroom {
		return false, fmt.Errorf("%w: transcode scratch headroom would be exhausted", ErrTranscodeCapacity)
	}
	safeGrowth := space.available - headroom
	pending := s.scratchPendingLocked()
	if pending > safeGrowth || delta > safeGrowth-pending {
		return false, fmt.Errorf("%w: transcode scratch headroom would be exhausted", ErrTranscodeCapacity)
	}
	if s.scratchReservedBytes > math.MaxUint64-delta {
		return false, fmt.Errorf("%w: transcode scratch reservation accounting overflow", ErrTranscodeCapacity)
	}
	reserved := s.scratchReservedBytes + delta
	if s.scratchMaxBytes > 0 && reserved > s.scratchMaxBytes {
		return false, fmt.Errorf("%w: transcode scratch reservation limit reached", ErrTranscodeCapacity)
	}
	path.reservedBytes = estimate
	path.reservationUnit = estimate
	s.scratchReservedBytes = reserved
	return true, nil
}

// admitScratchWrite reserves an exact pre-publication write. Most writes use
// an already admitted encode-ahead tranche; crossing it probes capacity and
// adds at least one more tranche before a byte reaches the filesystem.
func (s *Sessions) admitScratchWrite(path *scratchPath, bytes uint64) error {
	if path == nil || bytes == 0 {
		return nil
	}
	s.mu.Lock()
	if !s.scratchWritableLocked(path) {
		s.mu.Unlock()
		return ErrSessionEvicted
	}
	if s.consumeScratchWriteLocked(path, bytes) {
		s.mu.Unlock()
		return nil
	}
	s.mu.Unlock()

	space, err := s.probeScratchSpace()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrTranscodeCapacity, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.scratchWritableLocked(path) {
		return ErrSessionEvicted
	}
	if s.consumeScratchWriteLocked(path, bytes) {
		return nil
	}
	if path.observedBytes > math.MaxUint64-bytes {
		return fmt.Errorf("%w: scratch observed-byte accounting overflow", ErrTranscodeCapacity)
	}
	needed := path.observedBytes + bytes - path.reservedBytes
	delta := max(path.reservationUnit, needed)
	if delta == 0 || path.reservedBytes > math.MaxUint64-delta || s.scratchReservedBytes > math.MaxUint64-delta {
		return fmt.Errorf("%w: scratch reservation accounting overflow", ErrTranscodeCapacity)
	}
	pending := s.scratchPendingLocked()
	headroom := s.scratchHeadroomBytes
	if headroom == 0 {
		headroom = max(defaultScratchMinHeadroom, space.total/defaultScratchHeadroomPct)
	}
	if space.available <= headroom {
		return fmt.Errorf("%w: transcode scratch headroom would be exhausted", ErrTranscodeCapacity)
	}
	safeGrowth := space.available - headroom
	if pending > safeGrowth || delta > safeGrowth-pending {
		return fmt.Errorf("%w: transcode scratch headroom would be exhausted", ErrTranscodeCapacity)
	}
	newGlobal := s.scratchReservedBytes + delta
	if s.scratchMaxBytes > 0 && newGlobal > s.scratchMaxBytes {
		return fmt.Errorf("%w: transcode scratch reservation limit reached", ErrTranscodeCapacity)
	}
	path.reservedBytes += delta
	s.scratchReservedBytes = newGlobal
	if !s.consumeScratchWriteLocked(path, bytes) {
		return fmt.Errorf("%w: scratch write exceeds extended reservation", ErrTranscodeCapacity)
	}
	return nil
}

// scratchPendingLocked is the growth still owed against free space: reserved
// but unwritten bytes, plus admitted writes a probe may not have seen yet.
func (s *Sessions) scratchPendingLocked() uint64 {
	pending := s.scratchReservedBytes - min(s.scratchReservedBytes, s.scratchObservedBytes)
	if pending > math.MaxUint64-s.scratchInflightBytes {
		return math.MaxUint64
	}
	return pending + s.scratchInflightBytes
}

func (s *Sessions) scratchWritableLocked(path *scratchPath) bool {
	if path == nil {
		return false
	}
	if path.name == "" {
		return true // deterministic accounting tests use an unregistered path
	}
	return s.paths[path.name] == path && (path.state == scratchLive || path.state == scratchPending)
}

func (s *Sessions) consumeScratchWriteLocked(path *scratchPath, bytes uint64) bool {
	if path == nil || path.observedBytes > path.reservedBytes || bytes > path.reservedBytes-path.observedBytes ||
		path.observedBytes > math.MaxUint64-bytes || s.scratchObservedBytes > math.MaxUint64-bytes {
		return false
	}
	path.observedBytes += bytes
	s.scratchObservedBytes += bytes
	// The write is admitted before it reaches the filesystem, so a concurrent
	// probe may not yet see it. Each session's writes are serial, so only its
	// latest admitted write can be in flight; hold it back from free space.
	s.scratchInflightBytes = s.scratchInflightBytes - path.inflightBytes + bytes
	path.inflightBytes = bytes
	return true
}

// admitScratchResume re-probes the external filesystem before SIGCONT. It
// does not add a tranche: the pre-publication sink does that exactly when the
// current one is consumed. This check prevents a paused encoder from resuming
// after another NAS writer has already eaten the protected headroom.
func (s *Sessions) admitScratchResume(path *scratchPath) error {
	space, err := s.probeScratchSpace()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrTranscodeCapacity, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.scratchWritableLocked(path) {
		return ErrSessionEvicted
	}
	headroom := s.scratchHeadroomBytes
	if headroom == 0 {
		headroom = max(defaultScratchMinHeadroom, space.total/defaultScratchHeadroomPct)
	}
	if space.available <= headroom {
		return fmt.Errorf("%w: transcode scratch headroom would be exhausted", ErrTranscodeCapacity)
	}
	pending := s.scratchPendingLocked()
	if pending > space.available-headroom {
		return fmt.Errorf("%w: transcode scratch headroom would be exhausted", ErrTranscodeCapacity)
	}
	return nil
}

func (s *Sessions) releaseScratchReservationLocked(path *scratchPath) {
	if path == nil || path.reservedBytes == 0 {
		return
	}
	s.scratchInflightBytes -= min(s.scratchInflightBytes, path.inflightBytes)
	path.inflightBytes = 0
	if path.reservedBytes > s.scratchReservedBytes || path.observedBytes > path.reservedBytes || path.observedBytes > s.scratchObservedBytes {
		// Corrupt accounting must leak capacity rather than erase another
		// session's charge and permit unsafe over-admission.
		path.reservedBytes = 0
		path.observedBytes = 0
		path.reservationUnit = 0
		return
	}
	s.scratchReservedBytes -= path.reservedBytes
	s.scratchObservedBytes -= path.observedBytes
	path.reservedBytes = 0
	path.observedBytes = 0
	path.reservationUnit = 0
}

// scratchVictimTeardownLocked detaches the idle, strictly lower-priority
// session holding scratch that has gone longest without a fetch, or returns
// nil, together with the scratch path whose release the caller must await. It never selects an active or equal/higher-priority session, and does
// no filesystem work: the caller joins the teardown outside the lock.
func (s *Sessions) scratchVictimTeardownLocked(h *hlsSession, now time.Time) (*sessionTeardown, *scratchPath) {
	cutoff := now.Add(-preemptIdleAfter)
	var victim *hlsSession
	for _, other := range s.sessions {
		if other == h || other.proc == nil || !other.charged || other.start != nil ||
			other.scratch == nil || other.scratch.reservedBytes == 0 ||
			other.priority >= h.priority || !other.lastAccess.Before(cutoff) {
			continue
		}
		if victim == nil || other.priority < victim.priority ||
			(other.priority == victim.priority && other.lastAccess.Before(victim.lastAccess)) {
			victim = other
		}
	}
	if victim == nil {
		return nil, nil
	}
	// transition may detach the session's scratch pointer; keep it to wait on.
	path := victim.scratch
	return s.transitionLocked(victim, detachSession{cleanupOnRelease: true}).teardown, path
}

const scratchReclaimWait = 5 * time.Second

// waitScratchReleased blocks until a preempted victim's directory is removed
// and its reservation released. Reclaimed bytes are never assumed: a removal
// failure leaves the charge in place, and the wait ends in a refusal.
func (s *Sessions) waitScratchReleased(ctx context.Context, p *scratchPath) error {
	if p == nil {
		return nil
	}
	deadline := time.NewTimer(scratchReclaimWait)
	defer deadline.Stop()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		s.mu.Lock()
		released := p.reservedBytes == 0
		s.mu.Unlock()
		if released {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return fmt.Errorf("victim scratch cleanup incomplete after %s", scratchReclaimWait)
		case <-tick.C:
		}
	}
}

// ScratchStats is a lock-only snapshot of live-transcode scratch accounting;
// reading it performs no filesystem I/O.
type ScratchStats struct {
	ReservedBytes, ObservedBytes uint64
	MaxBytes, HeadroomBytes      uint64
	Refusals, Preemptions        uint64
	CleanupDebt                  uint64
}

// ScratchStats returns current scratch accounting.
func (s *Sessions) ScratchStats() ScratchStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.scratchStatsLocked()
}

func (s *Sessions) scratchStatsLocked() ScratchStats {
	stats := ScratchStats{
		ReservedBytes: s.scratchReservedBytes, ObservedBytes: s.scratchObservedBytes,
		MaxBytes: s.scratchMaxBytes, HeadroomBytes: s.scratchHeadroomBytes,
		Refusals: s.scratchRefusals, Preemptions: s.scratchPreemptions,
	}
	for _, p := range s.paths {
		if p.state == scratchDebt {
			stats.CleanupDebt++
		}
	}
	return stats
}

// SetScratchReporter registers a callback invoked off the session lock when
// admission refuses a session or reclaims a victim ("refused", "preempt").
// Call it before the manager is published to request handlers.
func (s *Sessions) SetScratchReporter(report func(ScratchStats, string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scratchReporter = report
}
