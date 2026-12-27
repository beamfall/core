package playback

import (
	"context"
	"errors"
	"sort"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
)

func copyFilePath(sessions *Sessions, key SessionKey) (string, error) {
	return sessions.FilePath(context.Background(), key, fakeSourcePath, 120, 1280, 720, true, audioCopyRungID+"/seg00000.m4s")
}

func copyKey(id string) SessionKey {
	return SessionKey{SessionID: store.SessionID(id), MediaID: "media-alpha"}
}

func TestProcessCapBoundsCopiedVideoSessions(t *testing.T) {
	t.Parallel()
	sessions := newTestSessions(t, &fakeTranscoder{holdChild: true}, t.TempDir(), nil)
	defer sessions.Close()
	sessions.SetTranscodeCap(1)
	sessions.SetCapacityLimits(2, 0)

	for _, id := range []string{"a", "b"} {
		if _, err := copyFilePath(sessions, copyKey(id)); err != nil {
			t.Fatalf("session %s: %v", id, err)
		}
	}
	if _, err := copyFilePath(sessions, copyKey("c")); !errors.Is(err, ErrTranscodeCapacity) {
		t.Fatalf("third copied-video session error = %v, want ErrTranscodeCapacity", err)
	}
	if got := len(chargedKeys(sessions)); got != 2 {
		t.Fatalf("charged sessions = %d, want 2", got)
	}
}

func TestEgressBudgetCeilingBoundsCopiedVideoSessions(t *testing.T) {
	t.Parallel()
	sessions := newTestSessions(t, &fakeTranscoder{holdChild: true}, t.TempDir(), nil)
	defer sessions.Close()
	// Probe one session's reservation, then budget for exactly 1.5 of them at
	// the 80% ceiling: one fits, two do not.
	if _, err := copyFilePath(sessions, copyKey("probe")); err != nil {
		t.Fatal(err)
	}
	sessions.mu.Lock()
	var per int64
	for h := range sessions.charges {
		per = sessionEgress(h)
	}
	sessions.mu.Unlock()
	if per <= 0 {
		t.Fatalf("copied-video session reserved egress %d, want > 0", per)
	}
	sessions.SetCapacityLimits(0, per*3/2*100/egressCeilingPercent)

	if _, err := copyFilePath(sessions, copyKey("second")); !errors.Is(err, ErrTranscodeCapacity) {
		t.Fatalf("second session error = %v, want ErrTranscodeCapacity (egress ceiling)", err)
	}
	if got := len(chargedKeys(sessions)); got != 1 {
		t.Fatalf("charged sessions = %d, want 1", got)
	}
}

func TestCapacityLimitsDoNotBlockDegradedAdmission(t *testing.T) {
	t.Parallel()
	sessions := newTestSessions(t, &fakeTranscoder{holdChild: true}, t.TempDir(), nil)
	defer sessions.Close()
	sessions.SetCapacityLimits(1, 0)
	if _, err := copyFilePath(sessions, copyKey("first")); err != nil {
		t.Fatal(err)
	}
	if _, err := filePath720Degraded(sessions, copyKey("party"), "master.m3u8"); err != nil {
		t.Fatalf("degraded admission over the process cap: %v", err)
	}
}

func TestProcessCapPreemptsLowerPriorityForForegroundCopy(t *testing.T) {
	t.Parallel()
	sessions := newTestSessions(t, &fakeTranscoder{holdChild: true}, t.TempDir(), nil)
	defer sessions.Close()
	sessions.SetCapacityLimits(1, 0)
	normal, fg := copyKey("normal"), copyKey("fg")
	if _, err := copyFilePath(sessions, normal); err != nil {
		t.Fatal(err)
	}
	if sessions.CanAdmitPriority(copyKey("peer"), PriorityNormal) {
		t.Fatal("CanAdmitPriority(normal) = true at the process cap against an active peer")
	}
	if !sessions.CanAdmitPriority(fg, PriorityForeground) {
		t.Fatal("CanAdmitPriority(foreground) = false against an active lower-rank stream")
	}
	if _, err := sessions.FilePathPriority(context.Background(), fg, fakeSourcePath, 120, 1280, 720, true, false, VideoSignal{}, PriorityForeground, audioCopyRungID+"/seg00000.m4s"); err != nil {
		t.Fatalf("foreground preempting start: %v", err)
	}
	if keys := chargedKeys(sessions); len(keys) != 1 || keys[0] != fg {
		t.Fatalf("charged keys = %v, want [%v]", keys, fg)
	}
}

func TestHundredCopiedVideoRequestsLaunchAtMostProcessCap(t *testing.T) {
	t.Parallel()
	tc := &fakeTranscoder{holdChild: true}
	sessions := newTestSessions(t, tc, t.TempDir(), nil)
	defer sessions.Close()
	sessions.SetCapacityLimits(8, 0)

	admitted := 0
	for i := 0; i < 100; i++ {
		if _, err := copyFilePath(sessions, copyKey("s"+string(rune('A'+i/26))+string(rune('a'+i%26)))); err == nil {
			admitted++
		} else if !errors.Is(err, ErrTranscodeCapacity) {
			t.Fatalf("request %d: %v", i, err)
		}
	}
	if admitted != 8 {
		t.Fatalf("admitted %d of 100 copied-video requests, want 8", admitted)
	}
}

func TestAggregateEgressStaysUnderCeiling(t *testing.T) {
	t.Parallel()
	sessions := newTestSessions(t, &fakeTranscoder{holdChild: true}, t.TempDir(), nil)
	defer sessions.Close()
	if _, err := copyFilePath(sessions, copyKey("probe")); err != nil {
		t.Fatal(err)
	}
	sessions.mu.Lock()
	var per int64
	for h := range sessions.charges {
		per = sessionEgress(h)
	}
	sessions.mu.Unlock()
	budget := per * 5 * 100 / 80 // room for 5 sessions at the ceiling
	sessions.SetCapacityLimits(0, budget)
	for i := 0; i < 20; i++ {
		_, _ = copyFilePath(sessions, copyKey("e"+string(rune('a'+i))))
	}
	sessions.mu.Lock()
	egress, _ := sessions.reservedLocked(nil)
	sessions.mu.Unlock()
	if egress > budget/100*egressCeilingPercent {
		t.Fatalf("reserved egress %d exceeds 80%% of budget %d", egress, budget)
	}
}

func TestDirectPlayReservesWithoutProcessSlot(t *testing.T) {
	t.Parallel()
	sessions := newTestSessions(t, &fakeTranscoder{holdChild: true}, t.TempDir(), nil)
	defer sessions.Close()
	sessions.SetCapacityLimits(1, 1_000_000) // 800 kbit/s ceiling
	sessions.SetStorageReadBudget(10_000_000)

	rel1, ok := sessions.ReserveDirect("d1/m", 500_000)
	if !ok {
		t.Fatal("first direct reservation refused")
	}
	// Parallel range reads of the same playback share one reservation.
	rel1b, ok := sessions.ReserveDirect("d1/m", 500_000)
	if !ok {
		t.Fatal("same-playback reservation refused")
	}
	if _, ok := sessions.ReserveDirect("d2/m", 500_000); ok {
		t.Fatal("second playback fit past the egress ceiling")
	}
	// Direct play took no FFmpeg process: the process cap is still free.
	if _, err := copyFilePath(sessions, copyKey("c")); err != nil && !errors.Is(err, ErrTranscodeCapacity) {
		t.Fatal(err)
	}
	rel1()
	if _, ok := sessions.ReserveDirect("d2/m", 500_000); ok {
		t.Fatal("reservation released while a sibling request is in flight")
	}
	rel1b()
	rel1b() // idempotent
	rel2, ok := sessions.ReserveDirect("d2/m", 500_000)
	if !ok {
		t.Fatal("reservation not released after all requests ended")
	}
	rel2()
}

func TestStorageReadBudgetRefusesDirectPlay(t *testing.T) {
	t.Parallel()
	sessions := newTestSessions(t, &fakeTranscoder{holdChild: true}, t.TempDir(), nil)
	defer sessions.Close()
	sessions.SetStorageReadBudget(1_000_000)
	if _, ok := sessions.ReserveDirect("a", 700_000); !ok {
		t.Fatal("first refused")
	}
	if _, ok := sessions.ReserveDirect("b", 700_000); ok {
		t.Fatal("storage read budget not enforced")
	}
}

func TestReservationOverheadAndReleaseLatency(t *testing.T) {
	sessions := newTestSessions(t, &fakeTranscoder{holdChild: true}, t.TempDir(), nil)
	defer sessions.Close()
	sessions.SetCapacityLimits(1000, 1<<40)
	sessions.SetStorageReadBudget(1 << 40)
	lat := make([]time.Duration, 0, 200)
	for i := 0; i < 200; i++ {
		start := time.Now()
		rel, ok := sessions.ReserveDirect("k"+string(rune(i)), 1000)
		lat = append(lat, time.Since(start))
		if !ok {
			t.Fatal("refused")
		}
		rel()
	}
	sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
	if p95 := lat[len(lat)*95/100]; p95 > 5*time.Millisecond {
		t.Fatalf("reservation p95 = %v, want < 5ms", p95)
	}
	rel, _ := sessions.ReserveDirect("x", 1000)
	start := time.Now()
	rel()
	if d := time.Since(start); d > 250*time.Millisecond {
		t.Fatalf("release took %v", d)
	}
	if n := len(sessions.direct); n != 0 {
		t.Fatalf("direct reservations leaked: %d", n)
	}
}

func TestDeviceRevocationReleasesCapacity(t *testing.T) {
	t.Parallel()
	sessions := newTestSessions(t, &fakeTranscoder{holdChild: true}, t.TempDir(), nil)
	defer sessions.Close()
	sessions.SetCapacityLimits(1, 0)
	if _, err := copyFilePath(sessions, copyKey("gone")); err != nil {
		t.Fatal(err)
	}
	if _, err := copyFilePath(sessions, copyKey("next")); !errors.Is(err, ErrTranscodeCapacity) {
		t.Fatalf("want capacity refusal, got %v", err)
	}
	sessions.TerminateSession("gone")
	deadline := time.Now().Add(250 * time.Millisecond)
	var err error
	for time.Now().Before(deadline) {
		if _, err = copyFilePath(sessions, copyKey("next")); err == nil {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("capacity not released within 250ms of termination: %v", err)
}

// Live tune sessions share the transcode cap (ADR-0244 D4): with the cap
// held by external encodes, a new transcode is refused, and it is admitted
// once they stop.
func TestExternalTranscodesShareTheCap(t *testing.T) {
	t.Parallel()
	sessions := newTestSessions(t, &fakeTranscoder{holdChild: true}, t.TempDir(), nil)
	defer sessions.Close()
	sessions.SetTranscodeCap(1)
	var external atomic.Int32
	external.Store(1)
	sessions.SetExternalTranscodes(func() int { return int(external.Load()) })

	key := SessionKey{SessionID: "session-a", MediaID: "media-alpha"}
	if _, err := filePath720(sessions, key, "720p/seg00000.m4s"); !errors.Is(err, ErrTranscodeCapacity) {
		t.Fatalf("transcode with the cap held by live = %v, want ErrTranscodeCapacity", err)
	}
	external.Store(0)
	if _, err := filePath720(sessions, key, "720p/seg00000.m4s"); err != nil {
		t.Fatalf("transcode after live stopped: %v", err)
	}
	if used, limit := sessions.TranscodeLoad(); used != 1 || limit != 1 {
		t.Fatalf("TranscodeLoad = %d/%d, want 1/1", used, limit)
	}
}

// Audio-only and copied-video encodes cost no weighted slot, but each holds a
// process a signed-in viewer may need, shared ones included.
func TestGuestsYieldProcessesToViewers(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_700_000_000, 0)
	copied := []Rung{{ID: "copy", Height: 720, CopyVideo: true, Bandwidth: 4_000_000}}
	converted := []Rung{{ID: "1080p", Height: 1080, VideoKbps: 8000, Bandwidth: 8_000_000}}
	s := newTestSessions(t, &fakeTranscoder{}, t.TempDir(), func() time.Time { return now })
	s.SetTranscodeCap(4)
	s.SetCapacityLimits(2, 0)

	start := func(id string, age time.Duration, rungs []Rung) *hlsSession {
		h := newSyntheticHLSSession(t, copyKey(id), PriorityGuest, now.Add(-age), rungs)
		h.proc, h.run = &ffmpeg.HLSProcess{}, &encoderRun{session: h, exited: make(chan struct{}), reaped: make(chan struct{})}
		return h
	}
	leader, other := start("leader", time.Second, copied), start("other", 0, converted)
	follower := newSyntheticHLSSession(t, copyKey("follower"), PriorityGuest, now, copied)
	cleanupSyntheticSessions(t, s, leader, other, follower)
	group := &sharedGroup{leader: leader, leases: map[*hlsSession]struct{}{leader: {}, follower: {}}}
	leader.sharedGroup, follower.sharedGroup = group, group

	s.mu.Lock()
	for _, h := range []*hlsSession{leader, other, follower} {
		s.sessions[h.key] = h
	}
	s.reserveEncoderLocked(leader)
	s.reserveEncoderLocked(other)
	oldest := s.guestsInTheWayLocked(1, true)
	external := s.guestsInTheWayLocked(1, false)
	s.cap = 1
	both := s.guestsInTheWayLocked(1, true)
	alone := s.guestsInTheWayLocked(2, true)
	s.cap = 4
	follower.priority = PriorityNormal
	spared := s.guestsInTheWayLocked(0, true)
	follower.priority = PriorityGuest
	s.mu.Unlock()

	if len(oldest) != 1 || oldest[0] != leader {
		t.Fatalf("victims at a full process cap = %v, want the shared copied-video guest", oldest)
	}
	if len(external) != 0 {
		t.Fatalf("an encode outside the process cap ends %d guests, want none", len(external))
	}
	if len(both) != 1 || both[0] != other {
		t.Fatalf("victims at both caps = %v, want only the guest that frees a slot and a process", both)
	}
	if len(alone) != 1 || alone[0] != other {
		t.Fatalf("victims for an encode larger than the cap = %v, want the slots cleared", alone)
	}
	if len(spared) != 1 || spared[0] != other {
		t.Fatalf("victims = %v, want the encode a signed-in viewer shares kept", spared)
	}
	if !s.CanAdmitPriority(copyKey("viewer"), PriorityNormal) {
		t.Fatal("a viewer is refused while guests hold every process")
	}
	if s.CanAdmitPriority(copyKey("guest"), PriorityGuest) {
		t.Fatal("a guest can take another guest's process")
	}
}
