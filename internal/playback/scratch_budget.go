package playback

import (
	"fmt"
	"math"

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
	pending := s.scratchReservedBytes - min(s.scratchReservedBytes, s.scratchObservedBytes)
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
	pending := s.scratchReservedBytes - min(s.scratchReservedBytes, s.scratchObservedBytes)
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
	pending := s.scratchReservedBytes - min(s.scratchReservedBytes, s.scratchObservedBytes)
	if pending > space.available-headroom {
		return fmt.Errorf("%w: transcode scratch headroom would be exhausted", ErrTranscodeCapacity)
	}
	return nil
}

func (s *Sessions) releaseScratchReservationLocked(path *scratchPath) {
	if path == nil || path.reservedBytes == 0 {
		return
	}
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
