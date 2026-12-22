package playback

import (
	"testing"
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

func TestSharedEncoderSeparatesSegmentDurations(t *testing.T) {
	s := &Sessions{}
	h := &hlsSession{key: SessionKey{MediaID: "movie"}, profile: "profile"}
	rung := Rung{ID: "720p", Height: 720}
	standard, ok := s.sharedKeyFor(h, rung)
	rung.shortSegments = true
	short, ok2 := s.sharedKeyFor(h, rung)
	if !ok || !ok2 || standard == short {
		t.Fatal("segment indices with distinct time offsets must not share an encoder")
	}
}
