package playback

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
)

func newSyntheticHLSSession(t *testing.T, key SessionKey, priority Priority, lastAccess time.Time, rungs []Rung) *hlsSession {
	t.Helper()
	cutoffCtx, cancelCutoff := context.WithCancel(context.Background())
	t.Cleanup(cancelCutoff)
	return &hlsSession{
		key:          key,
		profile:      "prof-1",
		library:      "lib-1",
		dir:          t.TempDir(),
		scratch:      &scratchPath{name: string(key.SessionID), state: scratchLive, cutoff: make(chan struct{})},
		cutoffCtx:    cutoffCtx,
		cancelCutoff: cancelCutoff,
		state:        sessionRunning,
		priority:     priority,
		lastAccess:   lastAccess,
		rungs:        rungs,
	}
}

func cleanupSyntheticSessions(t *testing.T, s *Sessions, sessions ...*hlsSession) {
	t.Helper()
	// Register after newTestSessions so LIFO cleanup clears synthetic sessions
	// before Close() waits on their unclosed run channels or live scratch paths.
	t.Cleanup(func() {
		s.mu.Lock()
		for _, h := range sessions {
			delete(s.sessions, h.key)
			delete(s.charges, h)
			if td := s.revocations[h]; td != nil {
				s.transitionLocked(h, td)
			}
			if h.scratch != nil && h.scratch.users == 0 {
				delete(s.paths, h.scratch.name)
			}
			h.charged = false
			h.proc = nil
			h.run = nil
			h.start = nil
		}
		s.mu.Unlock()
	})
}

func TestWeightedSlotPreemptionSkipsZeroCostAndInsufficientVictim(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_700_000_000, 0)
	rungCopy := []Rung{{ID: "copy", Height: 720, CopyVideo: true, Bandwidth: 4_000_000}}
	rung1080 := []Rung{{ID: "1080p", Height: 1080, VideoKbps: 8000, Bandwidth: 8_000_000}}
	rung4K := []Rung{{ID: "2160p", Height: 2160, VideoKbps: 25000, Bandwidth: 25_000_000}}

	t.Run("cost=1 newcomer does not preempt idle cost=0 victim", func(t *testing.T) {
		t.Parallel()
		s := newTestSessions(t, &fakeTranscoder{}, t.TempDir(), func() time.Time { return now })
		s.SetTranscodeCap(2)

		activeA := newSyntheticHLSSession(t, SessionKey{SessionID: "a", MediaID: "m1"}, PriorityForeground, now, rung1080)
		activeA.proc, activeA.run = &ffmpeg.HLSProcess{}, &encoderRun{session: activeA, exited: make(chan struct{}), reaped: make(chan struct{})}
		activeB := newSyntheticHLSSession(t, SessionKey{SessionID: "b", MediaID: "m2"}, PriorityForeground, now, rung1080)
		activeB.proc, activeB.run = &ffmpeg.HLSProcess{}, &encoderRun{session: activeB, exited: make(chan struct{}), reaped: make(chan struct{})}
		idleCopy := newSyntheticHLSSession(t, SessionKey{SessionID: "copy", MediaID: "m3"}, PriorityNormal, now.Add(-2*preemptIdleAfter), rungCopy)
		idleCopy.proc, idleCopy.run = &ffmpeg.HLSProcess{}, &encoderRun{session: idleCopy, exited: make(chan struct{}), reaped: make(chan struct{})}
		newcomer := newSyntheticHLSSession(t, SessionKey{SessionID: "new", MediaID: "m4"}, PriorityForeground, now, rung1080)
		cleanupSyntheticSessions(t, s, activeA, activeB, idleCopy, newcomer)

		s.mu.Lock()
		s.sessions[activeA.key], s.sessions[activeB.key], s.sessions[idleCopy.key], s.sessions[newcomer.key] = activeA, activeB, idleCopy, newcomer
		s.reserveEncoderLocked(activeA)
		s.reserveEncoderLocked(activeB)
		s.reserveEncoderLocked(idleCopy)

		start := &encoderStart{ctx: context.Background(), session: newcomer, run: &encoderRun{session: newcomer}}
		newcomer.start = start
		teardown, err := s.admitEncoderLocked(start, now)
		_, copyLive := s.sessions[idleCopy.key]
		s.mu.Unlock()

		if !errors.Is(err, ErrTranscodeCapacity) || teardown != nil {
			t.Fatalf("admitEncoderLocked = (%v, %v), want (nil, ErrTranscodeCapacity)", teardown, err)
		}
		if !copyLive {
			t.Fatal("idle cost=0 session was evicted even though it frees no transcode slot")
		}
		if s.CanAdmitPriority(SessionKey{SessionID: "probe", MediaID: "m5"}, PriorityForeground) {
			t.Fatal("CanAdmitPriority = true when only an idle cost=0 victim exists at cap")
		}
	})

	t.Run("cost=1 newcomer skips older idle cost=0 and picks newer idle cost=1", func(t *testing.T) {
		t.Parallel()
		s := newTestSessions(t, &fakeTranscoder{}, t.TempDir(), nil)
		s.SetTranscodeCap(2)

		activeA := newSyntheticHLSSession(t, SessionKey{SessionID: "a", MediaID: "m1"}, PriorityForeground, now, rung1080)
		activeA.proc, activeA.run = &ffmpeg.HLSProcess{}, &encoderRun{session: activeA, exited: make(chan struct{}), reaped: make(chan struct{})}
		idleCopy := newSyntheticHLSSession(t, SessionKey{SessionID: "copy", MediaID: "m2"}, PriorityNormal, now.Add(-4*preemptIdleAfter), rungCopy)
		idleCopy.proc, idleCopy.run = &ffmpeg.HLSProcess{}, &encoderRun{session: idleCopy, exited: make(chan struct{}), reaped: make(chan struct{})}
		idle1080 := newSyntheticHLSSession(t, SessionKey{SessionID: "idle1080", MediaID: "m3"}, PriorityNormal, now.Add(-2*preemptIdleAfter), rung1080)
		idle1080.proc, idle1080.run = &ffmpeg.HLSProcess{}, &encoderRun{session: idle1080, exited: make(chan struct{}), reaped: make(chan struct{})}
		newcomer := newSyntheticHLSSession(t, SessionKey{SessionID: "new", MediaID: "m4"}, PriorityForeground, now, rung1080)
		cleanupSyntheticSessions(t, s, activeA, idleCopy, idle1080, newcomer)

		s.mu.Lock()
		s.sessions[activeA.key], s.sessions[idleCopy.key], s.sessions[idle1080.key], s.sessions[newcomer.key] = activeA, idleCopy, idle1080, newcomer
		s.reserveEncoderLocked(activeA)
		s.reserveEncoderLocked(idleCopy)
		s.reserveEncoderLocked(idle1080)

		start := &encoderStart{ctx: context.Background(), session: newcomer, run: &encoderRun{session: newcomer}}
		newcomer.start = start
		teardown, err := s.admitEncoderLocked(start, now)
		if teardown != nil {
			s.transitionLocked(teardown.session, teardown)
		}
		s.mu.Unlock()

		if err != nil || teardown == nil {
			t.Fatalf("admitEncoderLocked = (%v, %v), want teardown, nil", teardown, err)
		}
		if teardown.session != idle1080 {
			t.Fatalf("preempted %v, want idle1080 (%v)", teardown.session.key, idle1080.key)
		}
	})

	t.Run("cost=2 newcomer does not preempt cost=1 victim or over-admit on transfer", func(t *testing.T) {
		t.Parallel()
		s := newTestSessions(t, &fakeTranscoder{}, t.TempDir(), nil)
		s.SetTranscodeCap(2)

		activeA := newSyntheticHLSSession(t, SessionKey{SessionID: "a", MediaID: "m1"}, PriorityForeground, now, rung1080)
		activeA.proc, activeA.run = &ffmpeg.HLSProcess{}, &encoderRun{session: activeA, exited: make(chan struct{}), reaped: make(chan struct{})}
		idleB := newSyntheticHLSSession(t, SessionKey{SessionID: "b", MediaID: "m2"}, PriorityNormal, now.Add(-2*preemptIdleAfter), rung1080)
		idleB.proc, idleB.run = &ffmpeg.HLSProcess{}, &encoderRun{session: idleB, exited: make(chan struct{}), reaped: make(chan struct{})}
		newcomer4K := newSyntheticHLSSession(t, SessionKey{SessionID: "4k", MediaID: "m3"}, PriorityForeground, now, rung4K)
		cleanupSyntheticSessions(t, s, activeA, idleB, newcomer4K)

		s.mu.Lock()
		s.sessions[activeA.key], s.sessions[idleB.key], s.sessions[newcomer4K.key] = activeA, idleB, newcomer4K
		s.reserveEncoderLocked(activeA)
		s.reserveEncoderLocked(idleB)

		start := &encoderStart{ctx: context.Background(), session: newcomer4K, run: &encoderRun{session: newcomer4K}}
		newcomer4K.start = start
		teardown, err := s.admitEncoderLocked(start, now)
		if !errors.Is(err, ErrTranscodeCapacity) || teardown != nil {
			s.mu.Unlock()
			t.Fatalf("admitEncoderLocked = (%v, %v), want (nil, ErrTranscodeCapacity)", teardown, err)
		}

		// Even if a transfer were already attached to idleB, reaping idleB leaves
		// live=1 on cap=2, so childReapedLocked must not admit cost=2 (would be 3/2).
		idleB.run.transfer = start
		s.childReapedLocked(idleB.run)
		charged := newcomer4K.charged
		live := s.admittedCount()
		s.mu.Unlock()

		if charged || live != 1 {
			t.Fatalf("after reap transfer for cost=2 at live=1/cap=2: charged=%v live=%d, want false, 1", charged, live)
		}
	})

	t.Run("cost=1 newcomer preempts idle cost=2 victim above cap=1", func(t *testing.T) {
		t.Parallel()
		s := newTestSessions(t, &fakeTranscoder{}, t.TempDir(), func() time.Time { return now })
		s.SetTranscodeCap(1)

		idle4K := newSyntheticHLSSession(t, SessionKey{SessionID: "4k", MediaID: "m1"}, PriorityNormal, now.Add(-2*preemptIdleAfter), rung4K)
		idle4K.proc, idle4K.run = &ffmpeg.HLSProcess{}, &encoderRun{session: idle4K, exited: make(chan struct{}), reaped: make(chan struct{})}
		newcomer := newSyntheticHLSSession(t, SessionKey{SessionID: "fg", MediaID: "m2"}, PriorityForeground, now, rung1080)
		cleanupSyntheticSessions(t, s, idle4K, newcomer)

		s.mu.Lock()
		s.sessions[idle4K.key], s.sessions[newcomer.key] = idle4K, newcomer
		s.reserveEncoderLocked(idle4K)
		if got := s.admittedCount(); got != 2 {
			s.mu.Unlock()
			t.Fatalf("initial admittedCount = %d, want 2", got)
		}
		s.mu.Unlock()
		if !s.CanAdmitPriority(newcomer.key, PriorityForeground) {
			t.Fatal("CanAdmitPriority = false against idle cost=2 victim on cap=1")
		}

		s.mu.Lock()
		start := &encoderStart{ctx: context.Background(), session: newcomer, run: &encoderRun{session: newcomer}}
		newcomer.start = start
		teardown, err := s.admitEncoderLocked(start, now)
		if err != nil || teardown == nil || teardown.session != idle4K {
			s.mu.Unlock()
			t.Fatalf("admitEncoderLocked = (%v, %v), want teardown of idle4K", teardown, err)
		}
		s.childReapedLocked(idle4K.run)
		s.transitionLocked(idle4K, teardown)
		charged := newcomer.charged
		live := s.admittedCount()
		s.mu.Unlock()

		if !charged || live != 1 {
			t.Fatalf("after reaping cost=2 victim: charged=%v live=%d, want true, 1", charged, live)
		}
	})

	t.Run("cost=0 transfer succeeds when admittedCount equals cap", func(t *testing.T) {
		t.Parallel()
		s := newTestSessions(t, &fakeTranscoder{}, t.TempDir(), nil)
		s.SetTranscodeCap(2)
		s.SetCapacityLimits(3, 0)

		activeA := newSyntheticHLSSession(t, SessionKey{SessionID: "a", MediaID: "m1"}, PriorityForeground, now, rung1080)
		activeA.proc, activeA.run = &ffmpeg.HLSProcess{}, &encoderRun{session: activeA, exited: make(chan struct{}), reaped: make(chan struct{})}
		activeB := newSyntheticHLSSession(t, SessionKey{SessionID: "b", MediaID: "m2"}, PriorityForeground, now, rung1080)
		activeB.proc, activeB.run = &ffmpeg.HLSProcess{}, &encoderRun{session: activeB, exited: make(chan struct{}), reaped: make(chan struct{})}
		idleCopy := newSyntheticHLSSession(t, SessionKey{SessionID: "copy", MediaID: "m3"}, PriorityNormal, now.Add(-2*preemptIdleAfter), rungCopy)
		idleCopy.proc, idleCopy.run = &ffmpeg.HLSProcess{}, &encoderRun{session: idleCopy, exited: make(chan struct{}), reaped: make(chan struct{})}
		newCopy := newSyntheticHLSSession(t, SessionKey{SessionID: "newcopy", MediaID: "m4"}, PriorityForeground, now, rungCopy)
		cleanupSyntheticSessions(t, s, activeA, activeB, idleCopy, newCopy)

		s.mu.Lock()
		s.sessions[activeA.key], s.sessions[activeB.key], s.sessions[idleCopy.key], s.sessions[newCopy.key] = activeA, activeB, idleCopy, newCopy
		s.reserveEncoderLocked(activeA)
		s.reserveEncoderLocked(activeB)
		s.reserveEncoderLocked(idleCopy)

		start := &encoderStart{ctx: context.Background(), session: newCopy, run: &encoderRun{session: newCopy}}
		newCopy.start = start
		teardown, err := s.admitEncoderLocked(start, now)
		if err != nil || teardown == nil || teardown.session != idleCopy {
			s.mu.Unlock()
			t.Fatalf("admitEncoderLocked = (%v, %v), want teardown of idleCopy", teardown, err)
		}
		s.childReapedLocked(idleCopy.run)
		s.transitionLocked(idleCopy, teardown)
		charged := newCopy.charged
		live := s.admittedCount()
		s.mu.Unlock()

		if !charged || live != 2 {
			t.Fatalf("after reaping cost=0 victim for cost=0 newcomer at live=2/cap=2: charged=%v live=%d, want true, 2", charged, live)
		}
	})
}

func TestScratchVictimTeardownReclaimsFinishedPrewarm(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_700_000_000, 0)
	s := newTestSessions(t, &fakeTranscoder{}, t.TempDir(), nil)
	rung720 := []Rung{{ID: "720p", Height: 720, Bandwidth: 4_320_000}}

	prewarm := newSyntheticHLSSession(t, SessionKey{SessionID: "prewarm", MediaID: "m1"}, PrioritySpeculative, now, rung720)
	prewarm.scratch.reservedBytes = 1024
	newcomer := newSyntheticHLSSession(t, SessionKey{SessionID: "viewer", MediaID: "m2"}, PriorityNormal, now, rung720)
	cleanupSyntheticSessions(t, s, prewarm, newcomer)

	s.mu.Lock()
	s.paths[prewarm.scratch.name] = prewarm.scratch
	s.scratchReservedBytes = prewarm.scratch.reservedBytes
	s.sessions[prewarm.key] = prewarm
	s.sessions[newcomer.key] = newcomer

	reclaim, path := s.scratchVictimTeardownLocked(newcomer, now)
	s.mu.Unlock()

	if reclaim == nil || path != prewarm.scratch {
		t.Fatalf("scratchVictimTeardownLocked = (%v, %v), want finished prewarm scratch %v", reclaim, path, prewarm.scratch)
	}
	s.runTeardowns([]*sessionTeardown{reclaim})
	s.mu.Lock()
	reserved := s.scratchReservedBytes
	pathReserved := path.reservedBytes
	s.mu.Unlock()
	if reserved != 0 || pathReserved != 0 {
		t.Fatalf("after teardown: global=%d path=%d, want 0/0", reserved, pathReserved)
	}
}

func TestScratchVictimTeardownSkipsSharedLeaderWithFollower(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_700_000_000, 0)
	s := newTestSessions(t, &fakeTranscoder{}, t.TempDir(), nil)
	rung := Rung{ID: "720p", Height: 720, VideoKbps: 4000, Bandwidth: 4_320_000}

	leader := newSyntheticHLSSession(t, SessionKey{SessionID: "leader", MediaID: "m1", ProfileCapability: "web"}, PriorityNormal, now.Add(-2*preemptIdleAfter), []Rung{rung})
	leader.proc = &ffmpeg.HLSProcess{}
	leader.run = &encoderRun{session: leader, exited: make(chan struct{}), reaped: make(chan struct{})}
	leader.currentRung = rung.ID
	leader.frontier = 2
	leader.sourceGeneration = "fp1"
	leader.scratch.reservedBytes = 2048

	follower := newSyntheticHLSSession(t, SessionKey{SessionID: "follower", MediaID: "m1", ProfileCapability: "web"}, PriorityForeground, now, []Rung{rung})
	follower.sourceGeneration = "fp1"

	newcomer := newSyntheticHLSSession(t, SessionKey{SessionID: "new", MediaID: "m2", ProfileCapability: "web"}, PriorityForeground, now, []Rung{rung})
	cleanupSyntheticSessions(t, s, leader, follower, newcomer)

	s.mu.Lock()
	s.sessions[leader.key] = leader
	s.sessions[follower.key] = follower
	s.sessions[newcomer.key] = newcomer
	s.reserveEncoderLocked(leader)
	s.registerSharedLeaderLocked(leader, rung)
	if got := s.attachSharedGroupLocked(follower, rung, 1); got != leader {
		s.mu.Unlock()
		t.Fatalf("attachSharedGroupLocked = %v, want leader", got)
	}

	reclaim, path := s.scratchVictimTeardownLocked(newcomer, now)
	if reclaim != nil || path != nil {
		s.mu.Unlock()
		t.Fatalf("scratchVictimTeardownLocked selected shared leader with follower: (%v, %v)", reclaim, path)
	}

	// Once the follower detaches, the solo idle leader is eligible for reclaim.
	s.detachFromSharedGroupLocked(follower)
	reclaim, path = s.scratchVictimTeardownLocked(newcomer, now)
	if reclaim != nil {
		s.transitionLocked(leader, reclaim)
	}
	s.mu.Unlock()

	if reclaim == nil || path != leader.scratch {
		t.Fatalf("after follower detached: scratchVictimTeardownLocked = (%v, %v), want leader scratch", reclaim, path)
	}
}
