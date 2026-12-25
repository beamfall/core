package playback

import (
	"context"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
)

func TestSharedEncoderGroupSharesLeaderAndPromotesOnRevoke(t *testing.T) {
	s := newTestSessions(t, &fakeTranscoder{}, t.TempDir(), nil)

	rung := Rung{ID: "720p", Height: 720, VideoKbps: 4000}
	leader := &hlsSession{
		key:              SessionKey{SessionID: "sess-a", MediaID: "m1", ProfileCapability: "web"},
		profile:          "prof-1",
		library:          "lib-1",
		dir:              t.TempDir(),
		state:            sessionRunning,
		currentRung:      rung.ID,
		baseSegment:      0,
		frontier:         2,
		sourceGeneration: "fp1",
		start:            &encoderStart{},
		run:              &encoderRun{exited: make(chan struct{}), reaped: make(chan struct{})},
		admitted:         true,
		rungs:            []Rung{rung},
	}
	follower := &hlsSession{
		key:              SessionKey{SessionID: "sess-b", MediaID: "m1", ProfileCapability: "web"},
		profile:          "prof-1",
		library:          "lib-1",
		dir:              t.TempDir(),
		state:            sessionRunning,
		sourceGeneration: "fp1",
		admitted:         true,
		rungs:            []Rung{rung},
	}

	s.mu.Lock()
	s.reserveEncoderLocked(leader)
	s.registerSharedLeaderLocked(leader, rung)
	gotLeader := s.attachSharedGroupLocked(follower, rung, 1)
	if gotLeader != leader {
		s.mu.Unlock()
		t.Fatalf("attachSharedGroupLocked = %v, want leader %v", gotLeader, leader)
	}
	if follower.mediaDir() != leader.dir {
		s.mu.Unlock()
		t.Fatalf("follower mediaDir = %q, want %q", follower.mediaDir(), leader.dir)
	}
	s.mu.Unlock()
	if !s.HasSharedEncoder("m1", "fp1") {
		t.Fatal("HasSharedEncoder = false while leader start is active, want true")
	}
	// Detach leader: follower must be promoted and inherit the shared dir & charge.
	origDir := leader.dir
	s.mu.Lock()
	s.detachFromSharedGroupLocked(leader)
	s.mu.Unlock()

	if follower.dir != origDir {
		t.Fatalf("promoted follower.dir = %q, want %q", follower.dir, origDir)
	}
	if follower.sharedDir != "" {
		t.Fatalf("promoted follower.sharedDir = %q, want empty", follower.sharedDir)
	}
	if !follower.charged || leader.charged {
		t.Fatalf("charge did not transfer: follower.charged=%v leader.charged=%v", follower.charged, leader.charged)
	}
}

func TestSharedEncoderDetachSessionPromotesAndCleansUp(t *testing.T) {
	s := newTestSessions(t, &fakeTranscoder{}, t.TempDir(), nil)

	rung := Rung{ID: "720p", Height: 720, VideoKbps: 4000}
	leaderDir := t.TempDir()
	followerDir := t.TempDir()
	leaderScratch := &scratchPath{name: "leader", state: scratchLive, cutoff: make(chan struct{})}
	followerScratch := &scratchPath{name: "follower", state: scratchLive, cutoff: make(chan struct{})}
	leader := &hlsSession{
		key:              SessionKey{SessionID: "sess-a", MediaID: "m1", ProfileCapability: "web"},
		profile:          "prof-1",
		library:          "lib-1",
		dir:              leaderDir,
		scratch:          leaderScratch,
		state:            sessionRunning,
		currentRung:      rung.ID,
		baseSegment:      0,
		frontier:         2,
		sourceGeneration: "fp1",
		start:            &encoderStart{},
		run:              &encoderRun{exited: make(chan struct{}), reaped: make(chan struct{})},
		admitted:         true,
		rungs:            []Rung{rung},
	}
	follower := &hlsSession{
		key:              SessionKey{SessionID: "sess-b", MediaID: "m1", ProfileCapability: "web"},
		profile:          "prof-1",
		library:          "lib-1",
		dir:              followerDir,
		scratch:          followerScratch,
		state:            sessionRunning,
		sourceGeneration: "fp1",
		admitted:         true,
		rungs:            []Rung{rung},
	}

	s.mu.Lock()
	s.sessions[leader.key] = leader
	s.sessions[follower.key] = follower
	s.reserveEncoderLocked(leader)
	s.registerSharedLeaderLocked(leader, rung)
	s.attachSharedGroupLocked(follower, rung, 1)
	s.mu.Unlock()

	// Exercise concurrent mediaDir() reads while detaching leader through detachSession
	// (the path used by reap, preemption, replacement, Drain, and Close).
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 200 {
			_ = follower.mediaDir()
			_ = leader.mediaDir()
		}
	}()

	s.mu.Lock()
	res := s.transitionLocked(leader, detachSession{cleanupOnRelease: true})
	s.mu.Unlock()
	<-done

	if !res.accepted || res.teardown == nil {
		t.Fatalf("detachSession(leader) not accepted: %+v", res)
	}
	// Leader's original scratch dir must now belong to the promoted follower and stay live.
	if follower.dir != leaderDir || follower.scratch != leaderScratch {
		t.Fatalf("follower did not inherit leader dir/scratch: dir=%q scratch=%v", follower.dir, follower.scratch)
	}
	if leaderScratch.state != scratchLive {
		t.Fatalf("promoted leader scratch state = %v, want scratchLive", leaderScratch.state)
	}
	// Detaching the last remaining member must remove the shared group from s.sharedGroups,
	// and completing both teardowns leaves s.detached at zero so Close does not hang.
	s.mu.Lock()
	res2 := s.transitionLocked(follower, detachSession{cleanupOnRelease: true})
	if !res2.accepted || res2.teardown == nil {
		s.mu.Unlock()
		t.Fatalf("detachSession(follower) not accepted: %+v", res2)
	}
	remaining := len(s.sharedGroups)
	s.transitionLocked(leader, res.teardown)
	s.transitionLocked(follower, res2.teardown)
	detached := s.detached
	s.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("sharedGroups leaked %d entries after all members detached", remaining)
	}
	if detached != 0 {
		t.Fatalf("detached = %d after completing teardowns, want 0", detached)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestSharedEncoderLeaderWithFollowerNotPreempted(t *testing.T) {
	s := newTestSessions(t, &fakeTranscoder{}, t.TempDir(), nil)
	s.cap = 1
	now := time.Now()
	rung := Rung{ID: "720p", Height: 720, VideoKbps: 4000}

	leaderCtx, leaderCancel := context.WithCancel(context.Background())
	defer leaderCancel()
	followerCtx, followerCancel := context.WithCancel(context.Background())
	defer followerCancel()

	leader := &hlsSession{
		key:              SessionKey{SessionID: "sess-a", MediaID: "m1", ProfileCapability: "web"},
		profile:          "prof-1",
		library:          "lib-1",
		dir:              t.TempDir(),
		scratch:          &scratchPath{name: "leader", state: scratchLive, cutoff: make(chan struct{})},
		cutoffCtx:        leaderCtx,
		cancelCutoff:     leaderCancel,
		state:            sessionRunning,
		priority:         PriorityNormal,
		lastAccess:       now.Add(-2 * preemptIdleAfter),
		currentRung:      rung.ID,
		baseSegment:      0,
		frontier:         2,
		sourceGeneration: "fp1",
		proc:             &ffmpeg.HLSProcess{},
		run:              &encoderRun{exited: make(chan struct{}), reaped: make(chan struct{})},
		admitted:         true,
		rungs:            []Rung{rung},
	}
	follower := &hlsSession{
		key:              SessionKey{SessionID: "sess-b", MediaID: "m1", ProfileCapability: "web"},
		profile:          "prof-1",
		library:          "lib-1",
		dir:              t.TempDir(),
		scratch:          &scratchPath{name: "follower", state: scratchLive, cutoff: make(chan struct{})},
		cutoffCtx:        followerCtx,
		cancelCutoff:     followerCancel,
		state:            sessionRunning,
		priority:         PriorityForeground,
		lastAccess:       now,
		sourceGeneration: "fp1",
		admitted:         true,
		rungs:            []Rung{rung},
	}

	s.mu.Lock()
	s.sessions[leader.key] = leader
	s.sessions[follower.key] = follower
	// Remove synthetic sessions before newTestSessions's Close() cleanup runs,
	// even if an assertion fails early; Close() otherwise waits forever on the
	// synthetic unclosed run channels.
	t.Cleanup(func() {
		s.mu.Lock()
		delete(s.sessions, leader.key)
		delete(s.sessions, follower.key)
		s.mu.Unlock()
	})
	s.reserveEncoderLocked(leader)
	s.registerSharedLeaderLocked(leader, rung)
	s.attachSharedGroupLocked(follower, rung, 1)

	newcomer := SessionKey{SessionID: "sess-c", MediaID: "m2", ProfileCapability: "web"}
	if victim := s.preemptableLocked(newcomer, PriorityForeground, now); victim != nil {
		s.mu.Unlock()
		t.Fatalf("preemptableLocked selected shared leader %v while follower is attached", victim.key)
	}

	// Once the follower detaches, the solo idle leader becomes preemptable.
	s.detachFromSharedGroupLocked(follower)
	victim := s.preemptableLocked(newcomer, PriorityForeground, now)
	s.mu.Unlock()
	if victim != leader {
		t.Fatalf("preemptableLocked after follower detached = %v, want leader", victim)
	}
}

func TestPromotedSharedFollowerCutoffStaysOpen(t *testing.T) {
	s := newTestSessions(t, &fakeTranscoder{}, t.TempDir(), nil)
	rung := Rung{ID: "720p", Height: 720, VideoKbps: 4000}

	leaderCtx, leaderCancel := context.WithCancel(context.Background())
	defer leaderCancel()
	followerCtx, followerCancel := context.WithCancel(context.Background())
	defer followerCancel()

	leaderScratch := &scratchPath{name: "leader", state: scratchLive, cutoff: make(chan struct{})}
	followerScratch := &scratchPath{name: "follower", state: scratchLive, cutoff: make(chan struct{})}
	leader := &hlsSession{
		key:              SessionKey{SessionID: "sess-a", MediaID: "m1", ProfileCapability: "web"},
		profile:          "prof-1",
		library:          "lib-1",
		dir:              t.TempDir(),
		scratch:          leaderScratch,
		cutoffCtx:        leaderCtx,
		cancelCutoff:     leaderCancel,
		state:            sessionRunning,
		currentRung:      rung.ID,
		baseSegment:      0,
		frontier:         2,
		sourceGeneration: "fp1",
		start:            &encoderStart{},
		run:              &encoderRun{exited: make(chan struct{}), reaped: make(chan struct{})},
		admitted:         true,
		rungs:            []Rung{rung},
	}
	follower := &hlsSession{
		key:              SessionKey{SessionID: "sess-b", MediaID: "m1", ProfileCapability: "web"},
		profile:          "prof-1",
		library:          "lib-1",
		dir:              t.TempDir(),
		scratch:          followerScratch,
		cutoffCtx:        followerCtx,
		cancelCutoff:     followerCancel,
		state:            sessionRunning,
		sourceGeneration: "fp1",
		admitted:         true,
		rungs:            []Rung{rung},
	}

	s.mu.Lock()
	s.sessions[leader.key] = leader
	s.sessions[follower.key] = follower
	s.reserveEncoderLocked(leader)
	s.registerSharedLeaderLocked(leader, rung)
	gotLeader := s.attachSharedGroupLocked(follower, rung, 1)
	res := s.transitionLocked(leader, detachSession{cleanupOnRelease: true})
	if res.teardown != nil {
		s.transitionLocked(leader, res.teardown)
	}
	// Clear synthetic sessions before t.Cleanup calls Close().
	delete(s.sessions, leader.key)
	delete(s.sessions, follower.key)
	s.mu.Unlock()

	if gotLeader != leader {
		t.Fatalf("attachSharedGroupLocked = %v, want leader", gotLeader)
	}

	if !res.accepted || res.teardown == nil {
		t.Fatalf("detach leader not accepted: %+v", res)
	}
	// Detaching the old leader closes its swapped-in scratch cutoff, which must
	// not signal cutoffDone() on the promoted follower.
	select {
	case <-followerScratch.cutoff:
	default:
		t.Fatal("expected old leader teardown to close swapped-in scratch cutoff")
	}
	select {
	case <-follower.cutoffDone():
		t.Fatal("promoted follower cutoffDone closed when old leader detached")
	default:
	}
}
