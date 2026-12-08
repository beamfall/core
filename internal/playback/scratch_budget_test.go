package playback

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
)

func newBudgetTestSessions(t *testing.T, transcoder Transcoder, probe scratchSpaceProbe, maxBytes, headroomBytes uint64) *Sessions {
	t.Helper()
	s, err := NewSessionsInDir(transcoder, t.TempDir(), nil,
		WithScratchSpaceProbe(probe), WithScratchBudget(maxBytes, headroomBytes))
	return ownTestSessions(t, s, err)
}

func abundantScratch(string) (scratchSpace, error) {
	return scratchSpace{total: 100 << 30, available: 90 << 30}, nil
}

func TestScratchReservationUsesLargestEncodeAheadWindowAndBoundsOverflow(t *testing.T) {
	t.Parallel()
	got, ok := scratchReservationBytes([]Rung{{ID: "720p", Bandwidth: 4_320_000}, {ID: "480p", Bandwidth: 1_820_000}})
	want := uint64(4_320_000*encodeAheadHighWater*segmentSeconds/8) + scratchSessionAllowance
	if !ok || got != want {
		t.Fatalf("scratch reservation = %d, %v, want %d, true", got, ok, want)
	}
	if got, ok := scratchReservationBytes([]Rung{{ID: "overflow", Bandwidth: math.MaxInt}}); ok || got != 0 {
		t.Fatalf("overflow reservation = %d, %v, want 0, false", got, ok)
	}
}

func TestScratchReservationsConservativelyIncludeAlreadyWrittenBytes(t *testing.T) {
	t.Parallel()
	s := &Sessions{scratchHeadroomBytes: 5 << 30}
	rungs := []Rung{{ID: "720p", Bandwidth: 4_320_000}}
	estimate, ok := scratchReservationBytes(rungs)
	if !ok {
		t.Fatal("scratch estimate is invalid")
	}
	first := &scratchPath{}
	if _, err := s.reserveScratchLocked(first, rungs, scratchSpace{total: 10 << 30, available: 6 << 30}); err != nil {
		t.Fatal(err)
	}
	// statfs available space already falls as FFmpeg writes. Until observed-byte
	// reconciliation lands, the full reservation remains charged as well. This
	// deliberately conservative double count may refuse early but cannot eat
	// the configured headroom.
	second := &scratchPath{}
	available := (uint64(5) << 30) + 2*estimate - 1
	if _, err := s.reserveScratchLocked(second, rungs, scratchSpace{total: 10 << 30, available: available}); !errors.Is(err, ErrTranscodeCapacity) {
		t.Fatalf("second reservation = %v, want conservative capacity refusal", err)
	}
}

func TestScratchTenGiBHeadroomStressNeverOvercommits(t *testing.T) {
	t.Parallel()
	const attempts = 512
	s := &Sessions{scratchHeadroomBytes: 2 << 30}
	rungs := []Rung{{ID: "720p", Bandwidth: 4_320_000}}
	estimate, ok := scratchReservationBytes(rungs)
	if !ok {
		t.Fatal("scratch estimate is invalid")
	}
	space := scratchSpace{total: 10 << 30, available: 10 << 30}
	var accepted atomic.Int64
	var wg sync.WaitGroup
	for range attempts {
		wg.Go(func() {
			path := &scratchPath{}
			s.mu.Lock()
			_, err := s.reserveScratchLocked(path, rungs, space)
			s.mu.Unlock()
			if err == nil {
				accepted.Add(1)
			} else if !errors.Is(err, ErrTranscodeCapacity) {
				t.Errorf("reservation error = %v", err)
			}
		})
	}
	wg.Wait()
	s.mu.Lock()
	reserved := s.scratchReservedBytes
	s.mu.Unlock()
	limit := uint64(8 << 30)
	if reserved > limit || reserved+estimate <= limit {
		t.Fatalf("accepted=%d reserved=%d, want the greatest whole reservations <= %d", accepted.Load(), reserved, limit)
	}
}

func TestScratchInvalidFilesystemCapacityFailsClosed(t *testing.T) {
	t.Parallel()
	transcoder := &fakeTranscoder{}
	s := newBudgetTestSessions(t, transcoder, func(string) (scratchSpace, error) {
		return scratchSpace{total: 10 << 30, available: 11 << 30}, nil
	}, 0, 1)
	_, err := filePath720(s, SessionKey{SessionID: "lying-fs", MediaID: "media"}, "720p/seg00000.m4s")
	if !errors.Is(err, ErrTranscodeCapacity) {
		t.Fatalf("invalid capacity error = %v, want ErrTranscodeCapacity", err)
	}
	transcoder.mu.Lock()
	starts := len(transcoder.starts)
	transcoder.mu.Unlock()
	if starts != 0 {
		t.Fatalf("encoder starts = %d, want 0", starts)
	}
}

func TestScratchLongSessionExtendsCumulativeRetainedGrowth(t *testing.T) {
	t.Parallel()
	s := &Sessions{scratchHeadroomBytes: 1, scratchSpaceProbe: abundantScratch}
	path := &scratchPath{}
	rungs := []Rung{{ID: "720p", Bandwidth: 4_320_000}}
	if _, err := s.reserveScratchLocked(path, rungs, scratchSpace{total: 100 << 30, available: 90 << 30}); err != nil {
		t.Fatal(err)
	}
	unit := path.reservationUnit
	for range 100 {
		if err := s.admitScratchWrite(path, unit/2); err != nil {
			t.Fatalf("admit retained growth: %v", err)
		}
	}
	if path.observedBytes != 50*unit || path.reservedBytes < path.observedBytes || path.reservedBytes-path.observedBytes >= unit {
		t.Fatalf("long session observed/reserved = %d/%d, unit %d", path.observedBytes, path.reservedBytes, unit)
	}
}

func TestScratchSeekGapAndRungSwitchChargeOnlyPublishedBytes(t *testing.T) {
	t.Parallel()
	s := &Sessions{scratchHeadroomBytes: 1, scratchSpaceProbe: abundantScratch}
	path := &scratchPath{}
	if _, err := s.reserveScratchLocked(path, []Rung{{ID: "1080p", Bandwidth: 8_000_000}, {ID: "480p", Bandwidth: 1_820_000}}, scratchSpace{total: 100 << 30, available: 90 << 30}); err != nil {
		t.Fatal(err)
	}
	writes := []uint64{9 << 20, 3 << 20, 17 << 20} // far seek, then another rung and an oversized segment
	var total uint64
	for _, write := range writes {
		if err := s.admitScratchWrite(path, write); err != nil {
			t.Fatalf("admit %d-byte published write: %v", write, err)
		}
		total += write
	}
	if path.observedBytes != total || path.reservedBytes < total {
		t.Fatalf("seek/rung observed/reserved = %d/%d, want observed %d", path.observedBytes, path.reservedBytes, total)
	}
}

func TestScratchExternalWriteRefusesNextGrowthBeforePublication(t *testing.T) {
	t.Parallel()
	space := scratchSpace{total: 10 << 30, available: 9 << 30}
	s := &Sessions{scratchHeadroomBytes: 2 << 30, scratchSpaceProbe: func(string) (scratchSpace, error) { return space, nil }}
	path := &scratchPath{}
	if _, err := s.reserveScratchLocked(path, []Rung{{ID: "720p", Bandwidth: 4_320_000}}, space); err != nil {
		t.Fatal(err)
	}
	if err := s.admitScratchWrite(path, path.reservedBytes); err != nil {
		t.Fatal(err)
	}
	before := path.observedBytes
	space.available = s.scratchHeadroomBytes // another NAS writer consumed the remaining free space
	if err := s.admitScratchWrite(path, 1); !errors.Is(err, ErrTranscodeCapacity) {
		t.Fatalf("post-external-write admission = %v, want capacity refusal", err)
	}
	if path.observedBytes != before {
		t.Fatalf("refused byte was published in accounting: %d -> %d", before, path.observedBytes)
	}
}

func TestScratchPausedResumeReprobesExternalHeadroom(t *testing.T) {
	t.Parallel()
	space := scratchSpace{total: 10 << 30, available: 9 << 30}
	s := &Sessions{scratchHeadroomBytes: 2 << 30, scratchSpaceProbe: func(string) (scratchSpace, error) { return space, nil }}
	path := &scratchPath{}
	if _, err := s.reserveScratchLocked(path, []Rung{{ID: "720p", Bandwidth: 4_320_000}}, space); err != nil {
		t.Fatal(err)
	}
	space.available = s.scratchHeadroomBytes
	if err := s.admitScratchResume(path); !errors.Is(err, ErrTranscodeCapacity) {
		t.Fatalf("resume after external growth = %v, want capacity refusal", err)
	}
}

func TestScratchCleanupRaceRefusesLateUpload(t *testing.T) {
	t.Parallel()
	s := &Sessions{scratchHeadroomBytes: 1, scratchSpaceProbe: abundantScratch, paths: make(map[string]*scratchPath)}
	path := &scratchPath{name: "removed", state: scratchLive}
	s.paths[path.name] = path
	if _, err := s.reserveScratchLocked(path, []Rung{{ID: "720p", Bandwidth: 4_320_000}}, scratchSpace{total: 100 << 30, available: 90 << 30}); err != nil {
		t.Fatal(err)
	}
	delete(s.paths, path.name)
	if err := s.admitScratchWrite(path, 1); !errors.Is(err, ErrSessionEvicted) {
		t.Fatalf("late upload = %v, want ErrSessionEvicted", err)
	}
}

func TestScratchReservationUnderflowFailsSafe(t *testing.T) {
	t.Parallel()
	s := &Sessions{scratchReservedBytes: 100}
	path := &scratchPath{reservedBytes: 200}
	s.releaseScratchReservationLocked(path)
	if s.scratchReservedBytes != 100 || path.reservedBytes != 0 {
		t.Fatalf("release after corrupt charge = global %d path %d, want 100/0", s.scratchReservedBytes, path.reservedBytes)
	}
}

func TestScratchHeadroomRefusesBeforeEncoderLaunch(t *testing.T) {
	t.Parallel()
	transcoder := &fakeTranscoder{}
	s := newBudgetTestSessions(t, transcoder, func(string) (scratchSpace, error) {
		return scratchSpace{total: 10 << 30, available: 2 << 30}, nil
	}, 0, 2<<30)

	_, err := filePath720(s, SessionKey{SessionID: "headroom", MediaID: "media"}, "720p/seg00000.m4s")
	if !errors.Is(err, ErrTranscodeCapacity) {
		t.Fatalf("start error = %v, want ErrTranscodeCapacity", err)
	}
	transcoder.mu.Lock()
	starts := len(transcoder.starts)
	transcoder.mu.Unlock()
	if starts != 0 {
		t.Fatalf("encoder starts = %d, want 0", starts)
	}
	s.mu.Lock()
	reserved := s.scratchReservedBytes
	s.mu.Unlock()
	if reserved != 0 {
		t.Fatalf("reserved bytes = %d after refusal, want 0", reserved)
	}
}

func TestScratchGlobalQuotaReleasesAfterCleanup(t *testing.T) {
	transcoder := &fakeTranscoder{holdChild: true}
	estimate, ok := scratchReservationBytes(rungsFor(1280, 720))
	if !ok {
		t.Fatal("720p scratch estimate is invalid")
	}
	s := newBudgetTestSessions(t, transcoder, abundantScratch, estimate, 1)
	first := SessionKey{SessionID: "first", MediaID: "media"}
	second := SessionKey{SessionID: "second", MediaID: "media"}
	if _, err := filePath720(s, first, "720p/seg00000.m4s"); err != nil {
		t.Fatalf("first start: %v", err)
	}
	if _, err := filePath720(s, second, "720p/seg00000.m4s"); !errors.Is(err, ErrTranscodeCapacity) {
		t.Fatalf("second start = %v, want ErrTranscodeCapacity", err)
	}

	if stopped := s.TerminatePlayback(first.SessionID, first.MediaID); stopped != 1 {
		t.Fatalf("stopped sessions = %d, want 1", stopped)
	}
	deadline := time.Now().Add(5 * time.Second)
	var reserved uint64
	var paths map[string]uint64
	for {
		s.mu.Lock()
		reserved = s.scratchReservedBytes
		paths = make(map[string]uint64, len(s.paths))
		for name, path := range s.paths {
			paths[name] = path.reservedBytes
		}
		s.mu.Unlock()
		if reserved == 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if reserved != 0 {
		t.Fatalf("reserved bytes after cleanup = %d paths=%v, want 0", reserved, paths)
	}
}

func TestScratchCleanupDebtRetainsReservationUntilRetry(t *testing.T) {
	s := newBudgetTestSessions(t, nil, abundantScratch, 0, 1)
	path := &scratchPath{name: "session-1", state: scratchRemoving, reservedBytes: 1234}
	if err := os.Mkdir(filepath.Join(s.dir, path.name), 0o700); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.paths[path.name] = path
	s.scratchReservedBytes = path.reservedBytes
	s.removing++
	s.mu.Unlock()
	want := errors.New("NAS cleanup unavailable")
	s.removeDir = func(string) error { return want }
	if err := s.removeScratch(path); !errors.Is(err, want) {
		t.Fatalf("removeScratch = %v, want cleanup failure", err)
	}
	s.mu.Lock()
	reserved, state := s.scratchReservedBytes, path.state
	s.mu.Unlock()
	if reserved != 1234 || state != scratchDebt {
		t.Fatalf("cleanup debt reserved=%d state=%d, want 1234 and debt", reserved, state)
	}
	s.removeDir = os.RemoveAll
	if err := s.retryScratch(true); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	reserved = s.scratchReservedBytes
	s.mu.Unlock()
	if reserved != 0 {
		t.Fatalf("reserved bytes after cleanup retry = %d, want 0", reserved)
	}
}

func TestScratchProbeRunsOutsideSessionLockAndFailureIsCapacity(t *testing.T) {
	var s *Sessions
	probeUnlocked := false
	probe := func(string) (scratchSpace, error) {
		if s.mu.TryLock() {
			probeUnlocked = true
			s.mu.Unlock()
		}
		return scratchSpace{}, errors.New("slow NAS statfs failed")
	}
	s = newBudgetTestSessions(t, &fakeTranscoder{}, probe, 0, 1)
	_, err := filePath720(s, SessionKey{SessionID: "nas", MediaID: "media"}, "720p/seg00000.m4s")
	if !errors.Is(err, ErrTranscodeCapacity) {
		t.Fatalf("probe failure = %v, want ErrTranscodeCapacity", err)
	}
	if !probeUnlocked {
		t.Fatal("scratch capacity probe ran while Sessions.mu was held")
	}
}

type failingStartTranscoder struct{}

func (failingStartTranscoder) StartHLS(context.Context, string, string, ffmpeg.Rendition) (*ffmpeg.HLSProcess, error) {
	return nil, context.Canceled
}

func (failingStartTranscoder) StartHLSSegments(context.Context, string, string, int, int, ffmpeg.Rendition) (*ffmpeg.HLSProcess, error) {
	return nil, context.Canceled
}

func TestScratchFirstLaunchFailureReleasesReservation(t *testing.T) {
	t.Parallel()
	s := newBudgetTestSessions(t, failingStartTranscoder{}, abundantScratch, 0, 1)
	_, err := filePath720(s, SessionKey{SessionID: "cancel", MediaID: "media"}, "720p/seg00000.m4s")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("launch failure = %v, want context.Canceled", err)
	}
	s.mu.Lock()
	reserved := s.scratchReservedBytes
	s.mu.Unlock()
	if reserved != 0 {
		t.Fatalf("reserved bytes after first launch failure = %d, want 0", reserved)
	}
}

func newPreemptionSessions(t *testing.T, clock *atomic.Int64) (*Sessions, *fakeTranscoder) {
	t.Helper()
	transcoder := &fakeTranscoder{holdChild: true}
	estimate, ok := scratchReservationBytes(rungsFor(1280, 720))
	if !ok {
		t.Fatal("720p scratch estimate is invalid")
	}
	base := time.Unix(1_700_000_000, 0)
	s, err := NewSessionsInDir(transcoder, t.TempDir(), func() time.Time { return base.Add(time.Duration(clock.Load())) },
		WithScratchSpaceProbe(abundantScratch), WithScratchBudget(estimate, 1))
	return ownTestSessions(t, s, err), transcoder
}

func TestScratchPressureReclaimsIdleLowerPriorityVictim(t *testing.T) {
	var clock atomic.Int64
	s, _ := newPreemptionSessions(t, &clock)
	victim := SessionKey{SessionID: "background", MediaID: "media"}
	winner := SessionKey{SessionID: "foreground", MediaID: "media"}
	if _, err := filePath720Priority(s, victim, PriorityNormal, "720p/seg00000.m4s"); err != nil {
		t.Fatalf("victim start: %v", err)
	}
	clock.Add(int64(preemptIdleAfter + time.Second))
	if _, err := filePath720Priority(s, winner, PriorityForeground, "720p/seg00000.m4s"); err != nil {
		t.Fatalf("foreground start should reclaim idle victim: %v", err)
	}
	s.mu.Lock()
	_, victimLive := s.sessions[victim]
	reserved := s.scratchReservedBytes
	s.mu.Unlock()
	if victimLive {
		t.Fatal("victim session still live after reclaim")
	}
	estimate, _ := scratchReservationBytes(rungsFor(1280, 720))
	if reserved != estimate {
		t.Fatalf("reserved = %d, want exactly the replacement's %d", reserved, estimate)
	}
}

func TestScratchPressureNeverPreemptsActiveOrEqualPriority(t *testing.T) {
	var clock atomic.Int64
	s, _ := newPreemptionSessions(t, &clock)
	first := SessionKey{SessionID: "first", MediaID: "media"}
	if _, err := filePath720Priority(s, first, PriorityNormal, "720p/seg00000.m4s"); err != nil {
		t.Fatalf("first start: %v", err)
	}
	// Active (not idle): even a foreground newcomer is refused.
	if _, err := filePath720Priority(s, SessionKey{SessionID: "fg-active", MediaID: "media"}, PriorityForeground, "720p/seg00000.m4s"); !errors.Is(err, ErrTranscodeCapacity) {
		t.Fatalf("active victim: err = %v, want ErrTranscodeCapacity", err)
	}
	// Idle but equal priority: refused.
	clock.Add(int64(preemptIdleAfter + time.Second))
	if _, err := filePath720Priority(s, SessionKey{SessionID: "peer", MediaID: "media"}, PriorityNormal, "720p/seg00000.m4s"); !errors.Is(err, ErrTranscodeCapacity) {
		t.Fatalf("equal priority: err = %v, want ErrTranscodeCapacity", err)
	}
	s.mu.Lock()
	_, alive := s.sessions[first]
	s.mu.Unlock()
	if !alive {
		t.Fatal("protected session was preempted")
	}
}
