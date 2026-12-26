package playback

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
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

// shareEncodeForTest adds a follower streaming from leaderKey's running encode.
func shareEncodeForTest(t *testing.T, s *Sessions, leaderKey, followerKey SessionKey) *hlsSession {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	leader := s.sessions[leaderKey]
	leader.profile = "prof-shared"
	i := slices.IndexFunc(leader.rungs, func(r Rung) bool { return r.ID == leader.currentRung })
	rung := leader.rungs[i]
	s.registerSharedLeaderLocked(leader, rung)
	follower := &hlsSession{
		key: followerKey, profile: leader.profile, library: leader.library, src: leader.src,
		dir: t.TempDir(), state: sessionRunning, sourceGeneration: leader.sourceGeneration, rungs: leader.rungs,
		priority: leader.priority, lastAccess: leader.lastAccess, audioProfile: leader.audioProfile,
		audioStreamIndex: leader.audioStreamIndex, encodePolicy: leader.encodePolicy, adjust: leader.adjust,
		burnSubtitleIndex: leader.burnSubtitleIndex, composed: leader.composed,
	}
	s.sessions[followerKey] = follower
	if s.attachSharedGroupLocked(follower, rung, -1) != leader {
		t.Fatal("the second device did not share the encode")
	}
	return follower
}

func TestGuestsSharingAnEncodeYieldItsSlot(t *testing.T) {
	t.Parallel()
	guestA := SessionKey{SessionID: "guest", MediaID: "media-alpha", ProfileCapability: "a"}
	guestB := SessionKey{SessionID: "guest", MediaID: "media-alpha", ProfileCapability: "b"}
	setup := func(t *testing.T) (*Sessions, *hlsSession) {
		sessions := newTestSessions(t, &fakeTranscoder{holdChild: true}, t.TempDir(), nil)
		t.Cleanup(func() { _ = sessions.Close() })
		sessions.SetTranscodeCap(1)
		if _, err := filePath720Priority(sessions, guestA, PriorityGuest, "720p/seg00000.m4s"); err != nil {
			t.Fatal(err)
		}
		return sessions, shareEncodeForTest(t, sessions, guestA, guestB)
	}
	t.Run("viewer", func(t *testing.T) {
		sessions, _ := setup(t)
		viewer := SessionKey{SessionID: "viewer", MediaID: "media-alpha"}
		if _, err := filePath720Priority(sessions, viewer, PriorityNormal, "720p/seg00000.m4s"); err != nil {
			t.Fatal(err)
		}
		if used, _ := sessions.TranscodeLoad(); used != 1 {
			t.Fatalf("load = %d, want 1", used)
		}
	})
	t.Run("live TV", func(t *testing.T) {
		sessions, _ := setup(t)
		if !sessions.YieldGuestSlot(t.Context()) {
			t.Fatal("the shared guest encode did not yield")
		}
		if used, _ := sessions.TranscodeLoad(); used != 0 {
			t.Fatalf("load = %d, want 0", used)
		}
	})
	t.Run("a viewer on the same encode keeps it", func(t *testing.T) {
		sessions, follower := setup(t)
		sessions.mu.Lock()
		follower.priority = PriorityNormal
		sessions.mu.Unlock()
		if sessions.YieldGuestSlot(t.Context()) {
			t.Fatal("ended an encode a viewer is watching")
		}
	})
}

func TestIdleSharedLeaderIsNotPreempted(t *testing.T) {
	t.Parallel()
	sessions := newTestSessions(t, &fakeTranscoder{holdChild: true}, t.TempDir(), nil)
	t.Cleanup(func() { _ = sessions.Close() })
	sessions.SetTranscodeCap(1)
	a := SessionKey{SessionID: "a", MediaID: "media-alpha"}
	if _, err := filePath720Priority(sessions, a, PriorityNormal, "720p/seg00000.m4s"); err != nil {
		t.Fatal(err)
	}
	shareEncodeForTest(t, sessions, a, SessionKey{SessionID: "b", MediaID: "media-alpha"})
	sessions.mu.Lock()
	sessions.sessions[a].lastAccess = sessions.now().Add(-2 * preemptIdleAfter)
	sessions.mu.Unlock()
	newcomer := SessionKey{SessionID: "c", MediaID: "media-alpha"}
	if _, err := filePath720Priority(sessions, newcomer, PriorityNormal, "720p/seg00000.m4s"); !errors.Is(err, ErrTranscodeCapacity) {
		t.Fatalf("err = %v, want ErrTranscodeCapacity", err)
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

func TestSharedEncoderFollowerExitStoppedReturnsArtifactChanged(t *testing.T) {
	transcoder := &fakeTranscoder{}
	s := newTestSessions(t, transcoder, t.TempDir(), nil)
	rung := Rung{ID: "720p", Height: 720, VideoKbps: 4000}

	leaderDir := t.TempDir()
	followerDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(leaderDir, rung.ID), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(followerDir, rung.ID), 0o700); err != nil {
		t.Fatal(err)
	}

	leaderCtx, leaderCancel := context.WithCancel(context.Background())
	defer leaderCancel()
	followerCtx, followerCancel := context.WithCancel(context.Background())
	defer followerCancel()

	exited := make(chan struct{})
	close(exited)
	leaderRun := &encoderRun{
		exited:    exited,
		reaped:    make(chan struct{}),
		hasReason: true,
		outcome:   exitStopped,
	}
	leader := &hlsSession{
		key:              SessionKey{SessionID: "sess-a", MediaID: "m1", ProfileCapability: "web"},
		profile:          "prof-1",
		library:          "lib-1",
		dir:              leaderDir,
		scratch:          &scratchPath{name: "leader", state: scratchLive, cutoff: make(chan struct{})},
		cutoffCtx:        leaderCtx,
		cancelCutoff:     leaderCancel,
		state:            sessionRunning,
		currentRung:      rung.ID,
		baseSegment:      0,
		frontier:         0,
		sourceGeneration: "fp1",
		run:              leaderRun,
		admitted:         true,
		rungs:            []Rung{rung},
		durationSeconds:  60,
	}
	leaderRun.session = leader

	follower := &hlsSession{
		key:              SessionKey{SessionID: "sess-b", MediaID: "m1", ProfileCapability: "web"},
		profile:          "prof-1",
		library:          "lib-1",
		dir:              followerDir,
		scratch:          &scratchPath{name: "follower", state: scratchLive, cutoff: make(chan struct{})},
		cutoffCtx:        followerCtx,
		cancelCutoff:     followerCancel,
		state:            sessionRunning,
		sourceGeneration: "fp1",
		admitted:         true,
		rungs:            []Rung{rung},
		durationSeconds:  60,
	}

	s.mu.Lock()
	s.sessions[leader.key] = leader
	s.sessions[follower.key] = follower
	t.Cleanup(func() {
		s.mu.Lock()
		delete(s.sessions, leader.key)
		delete(s.sessions, follower.key)
		s.mu.Unlock()
	})
	leader.proc = &ffmpeg.HLSProcess{}
	s.reserveEncoderLocked(leader)
	s.registerSharedLeaderLocked(leader, rung)
	if got := s.attachSharedGroupLocked(follower, rung, 1); got != leader {
		s.mu.Unlock()
		t.Fatalf("attachSharedGroupLocked = %v, want leader", got)
	}
	s.mu.Unlock()

	leaderPath := filepath.Join(leaderDir, rung.ID, "seg00001.m4s")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err := s.waitForEncoder(ctx, follower.key, follower, rung, 1, true, leaderPath, leaderRun, nil)
	if !errors.Is(err, ErrArtifactChanged) {
		t.Fatalf("waitForEncoder(attached follower) err = %v, want ErrArtifactChanged", err)
	}
	if got := transcoder.startCount(); got != 0 {
		t.Fatalf("attached follower spawned %d encoders, want 0", got)
	}

	// Even after the follower has been detached (e.g. group dissolved on a
	// leader rung switch), watching the leader's stopped run against leaderDir
	// must still return ErrArtifactChanged instead of spawning in followerDir.
	s.mu.Lock()
	s.detachFromSharedGroupLocked(follower)
	s.mu.Unlock()
	_, err = s.waitForEncoder(ctx, follower.key, follower, rung, 1, true, leaderPath, leaderRun, nil)
	if !errors.Is(err, ErrArtifactChanged) {
		t.Fatalf("waitForEncoder(detached follower) err = %v, want ErrArtifactChanged", err)
	}
	if got := transcoder.startCount(); got != 0 {
		t.Fatalf("detached follower spawned %d encoders, want 0", got)
	}
}

func TestSharedEncoderRegisterLeaderAfterRungSwitch(t *testing.T) {
	s := newTestSessions(t, &fakeTranscoder{}, t.TempDir(), nil)
	rung720 := Rung{ID: "720p", Height: 720, VideoKbps: 4000}
	rung480 := Rung{ID: "480p", Height: 480, VideoKbps: 1500}

	leaderDir := t.TempDir()
	followerDir := t.TempDir()
	leaderProc := &ffmpeg.HLSProcess{}
	leaderRun := &encoderRun{exited: make(chan struct{}), reaped: make(chan struct{})}
	leader := &hlsSession{
		key:              SessionKey{SessionID: "sess-a", MediaID: "m1", ProfileCapability: "web"},
		profile:          "prof-1",
		library:          "lib-1",
		dir:              leaderDir,
		scratch:          &scratchPath{name: "leader", state: scratchLive, cutoff: make(chan struct{})},
		state:            sessionRunning,
		currentRung:      rung720.ID,
		baseSegment:      0,
		frontier:         2,
		sourceGeneration: "fp1",
		proc:             leaderProc,
		run:              leaderRun,
		admitted:         true,
		rungs:            []Rung{rung720, rung480},
	}
	leaderRun.session = leader
	follower := &hlsSession{
		key:              SessionKey{SessionID: "sess-b", MediaID: "m1", ProfileCapability: "web"},
		profile:          "prof-1",
		library:          "lib-1",
		dir:              followerDir,
		scratch:          &scratchPath{name: "follower", state: scratchLive, cutoff: make(chan struct{})},
		state:            sessionRunning,
		sourceGeneration: "fp1",
		admitted:         true,
		rungs:            []Rung{rung720, rung480},
	}
	viewer480 := &hlsSession{
		key:              SessionKey{SessionID: "sess-c", MediaID: "m1", ProfileCapability: "web"},
		profile:          "prof-1",
		library:          "lib-1",
		dir:              t.TempDir(),
		scratch:          &scratchPath{name: "viewer480", state: scratchLive, cutoff: make(chan struct{})},
		state:            sessionRunning,
		sourceGeneration: "fp1",
		admitted:         true,
		rungs:            []Rung{rung720, rung480},
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.reserveEncoderLocked(leader)
	key720, ok := s.sharedKeyFor(leader, rung720)
	if !ok {
		t.Fatal("sharedKeyFor(720p) failed")
	}
	key480, ok := s.sharedKeyFor(leader, rung480)
	if !ok {
		t.Fatal("sharedKeyFor(480p) failed")
	}
	s.registerSharedLeaderLocked(leader, rung720)
	if got := s.attachSharedGroupLocked(follower, rung720, 1); got != leader {
		t.Fatalf("attachSharedGroupLocked(720p) = %v, want leader", got)
	}
	beforeVer := follower.artifactVersion

	// Leader switches from 720p to 480p and re-registers.
	leader.currentRung = rung480.ID
	s.registerSharedLeaderLocked(leader, rung480)

	if _, stale := s.sharedGroups[key720]; stale {
		t.Fatal("stale 720p sharedGroups entry remained after rendition switch")
	}
	g480 := s.sharedGroups[key480]
	if g480 == nil || g480.leader != leader {
		t.Fatalf("sharedGroups[480p] = %+v, want leader", g480)
	}
	if len(g480.leases) != 1 {
		t.Fatalf("sharedGroups[480p].leases len = %d, want 1", len(g480.leases))
	}
	if leader.dir != leaderDir || leader.proc != leaderProc || leader.run != leaderRun || !leader.charged {
		t.Fatal("leader lost ownership of its encoder/dir/charge on rung switch")
	}
	if follower.sharedGroup != nil || follower.sharedDir != "" {
		t.Fatalf("old 720p follower stayed attached: group=%v sharedDir=%q", follower.sharedGroup, follower.sharedDir)
	}
	if follower.artifactVersion == beforeVer {
		t.Fatal("old 720p follower artifactVersion did not bump when dissolved")
	}
	if got := s.attachSharedGroupLocked(viewer480, rung480, 1); got != leader {
		t.Fatalf("attachSharedGroupLocked(480p viewer) = %v, want leader", got)
	}

	// Re-registering under the same key keeps active followers attached.
	s.registerSharedLeaderLocked(leader, rung480)
	if viewer480.sharedGroup != g480 || viewer480.sharedDir != leaderDir {
		t.Fatal("same-key registerSharedLeaderLocked disturbed existing follower")
	}

	// Becoming non-shareable dissolves the group cleanly.
	leader.degraded = true
	s.registerSharedLeaderLocked(leader, rung480)
	if _, stale := s.sharedGroups[key480]; stale {
		t.Fatal("sharedGroups[480p] remained after leader became non-shareable")
	}
	if leader.sharedGroup != nil || viewer480.sharedGroup != nil || viewer480.sharedDir != "" {
		t.Fatal("group members stayed attached after non-shareable dissolution")
	}
}

func TestSharedEncoderOpenPlainFollowerDetachRace(t *testing.T) {
	s := newTestSessions(t, &fakeTranscoder{}, t.TempDir(), nil)
	rung := Rung{ID: "720p", Height: 720, VideoKbps: 4000}

	leaderDir := t.TempDir()
	followerDir := t.TempDir()
	seedScratchFile(t, filepath.Join(leaderDir, masterPlaylistName))
	seedScratchFile(t, filepath.Join(followerDir, masterPlaylistName))
	seedScratchFile(t, filepath.Join(leaderDir, rung.ID, "seg00001.m4s"))
	seedScratchFile(t, filepath.Join(followerDir, rung.ID, "seg00001.m4s"))
	if err := os.WriteFile(filepath.Join(leaderDir, masterPlaylistName), []byte("leader-master"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(followerDir, masterPlaylistName), []byte("follower-master"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(leaderDir, rung.ID, "seg00001.m4s"), []byte("leader-seg1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(followerDir, rung.ID, "seg00001.m4s"), []byte("follower-seg1"), 0o600); err != nil {
		t.Fatal(err)
	}

	leaderCtx, leaderCancel := context.WithCancel(context.Background())
	defer leaderCancel()
	followerCtx, followerCancel := context.WithCancel(context.Background())
	defer followerCancel()

	leader := &hlsSession{
		key:              SessionKey{SessionID: "sess-a", MediaID: "m1", ProfileCapability: "web"},
		profile:          "prof-1",
		library:          "lib-1",
		dir:              leaderDir,
		scratch:          &scratchPath{name: "leader", state: scratchLive, cutoff: make(chan struct{})},
		cutoffCtx:        leaderCtx,
		cancelCutoff:     leaderCancel,
		state:            sessionRunning,
		currentRung:      rung.ID,
		baseSegment:      0,
		frontier:         2,
		sourceGeneration: "fp1",
		proc:             &ffmpeg.HLSProcess{},
		run:              &encoderRun{exited: make(chan struct{}), reaped: make(chan struct{})},
		admitted:         true,
		rungs:            []Rung{rung},
		durationSeconds:  60,
	}
	follower := &hlsSession{
		key:              SessionKey{SessionID: "sess-b", MediaID: "m1", ProfileCapability: "web"},
		profile:          "prof-1",
		library:          "lib-1",
		dir:              followerDir,
		scratch:          &scratchPath{name: "follower", state: scratchLive, cutoff: make(chan struct{})},
		cutoffCtx:        followerCtx,
		cancelCutoff:     followerCancel,
		state:            sessionRunning,
		sourceGeneration: "fp1",
		admitted:         true,
		rungs:            []Rung{rung},
		durationSeconds:  60,
	}

	s.mu.Lock()
	s.sessions[leader.key] = leader
	s.sessions[follower.key] = follower
	t.Cleanup(func() {
		s.mu.Lock()
		delete(s.sessions, leader.key)
		delete(s.sessions, follower.key)
		s.mu.Unlock()
	})
	s.reserveEncoderLocked(leader)
	s.registerSharedLeaderLocked(leader, rung)
	if got := s.attachSharedGroupLocked(follower, rung, 1); got != leader {
		s.mu.Unlock()
		t.Fatalf("attachSharedGroupLocked = %v, want leader", got)
	}
	segVersion := follower.artifactVersion
	s.mu.Unlock()

	// 1. trackRun=true with ctx: detaching between resolve and OpenPlain re-resolves
	// against followerDir instead of returning ErrNotFound (404).
	segArtifact := &LiveArtifact{
		manager:  s,
		session:  follower,
		scratch:  follower.scratch,
		path:     filepath.Join(leaderDir, rung.ID, "seg00001.m4s"),
		dir:      leaderDir,
		trackRun: true,
		version:  segVersion,
		ctx:      t.Context(),
		name:     "720p/seg00001.m4s",
		budget:   time.Second,
		deadline: time.Now().Add(time.Second),
	}
	// 2. trackRun=false (master.m3u8) with ctx: resolves while attached to leaderDir.
	masterObs, err := s.resolveArtifactPath(t.Context(), follower.key, follower, masterPlaylistName, time.Second)
	if err != nil {
		t.Fatalf("resolveArtifactPath(master): %v", err)
	}
	if masterObs.dir != leaderDir {
		t.Fatalf("masterObs.dir = %q, want %q", masterObs.dir, leaderDir)
	}
	masterArtifact := &LiveArtifact{
		manager:  s,
		session:  follower,
		scratch:  follower.scratch,
		path:     masterObs.path,
		dir:      masterObs.dir,
		version:  masterObs.version,
		ctx:      t.Context(),
		name:     masterPlaylistName,
		budget:   time.Second,
		deadline: time.Now().Add(time.Second),
	}
	// 3. trackRun=true without ctx: returns ErrArtifactChanged, never ErrNotFound.
	noCtxArtifact := &LiveArtifact{
		manager:  s,
		session:  follower,
		scratch:  follower.scratch,
		path:     filepath.Join(leaderDir, rung.ID, "seg00001.m4s"),
		dir:      leaderDir,
		trackRun: true,
		version:  segVersion,
	}

	s.mu.Lock()
	s.detachFromSharedGroupLocked(follower)
	// Also stop leader's rung so retry resolves to followerDir rather than
	// re-attaching to the same leader.
	leader.currentRung = ""
	s.mu.Unlock()

	f, _, err := segArtifact.OpenPlain()
	if err != nil {
		t.Fatalf("segArtifact.OpenPlain after detach: %v", err)
	}
	data, _ := io.ReadAll(f)
	_ = f.Close()
	if string(data) != "follower-seg1" {
		t.Fatalf("segArtifact content = %q, want %q", string(data), "follower-seg1")
	}

	mf, _, err := masterArtifact.OpenPlain()
	if err != nil {
		t.Fatalf("masterArtifact.OpenPlain after detach: %v", err)
	}
	mdata, _ := io.ReadAll(mf)
	_ = mf.Close()
	if string(mdata) != "follower-master" {
		t.Fatalf("masterArtifact content = %q, want %q", string(mdata), "follower-master")
	}

	// Reverse race: resolved against followerDir, then concurrently attached
	// to leaderDir before OpenPlain runs; OpenPlain retries and reads leaderDir.
	s.mu.Lock()
	leader.currentRung = rung.ID
	reattachArtifact := &LiveArtifact{
		manager:  s,
		session:  follower,
		scratch:  follower.scratch,
		path:     filepath.Join(followerDir, rung.ID, "seg00001.m4s"),
		dir:      followerDir,
		trackRun: true,
		version:  follower.artifactVersion,
		ctx:      t.Context(),
		name:     "720p/seg00001.m4s",
		budget:   time.Second,
		deadline: time.Now().Add(time.Second),
	}
	if got := s.attachSharedGroupLocked(follower, rung, 1); got != leader {
		s.mu.Unlock()
		t.Fatalf("re-attach = %v, want leader", got)
	}
	s.mu.Unlock()
	rf, _, err := reattachArtifact.OpenPlain()
	if err != nil {
		t.Fatalf("reattachArtifact.OpenPlain: %v", err)
	}
	rdata, _ := io.ReadAll(rf)
	_ = rf.Close()
	if string(rdata) != "leader-seg1" {
		t.Fatalf("reattachArtifact content = %q, want %q", string(rdata), "leader-seg1")
	}

	if _, _, err := noCtxArtifact.OpenPlain(); !errors.Is(err, ErrArtifactChanged) || errors.Is(err, ErrNotFound) {
		t.Fatalf("noCtxArtifact.OpenPlain err = %v, want ErrArtifactChanged (not ErrNotFound)", err)
	}

	// 4. Simulate detach happening strictly between validateVersion and sessionMediaDir
	// (same version, mismatched claim.dir vs mediaDir).
	s.mu.Lock()
	s.detachFromSharedGroupLocked(follower)
	currentVer := follower.artifactVersion
	s.mu.Unlock()
	raceArtifact := &LiveArtifact{
		manager:  s,
		session:  follower,
		scratch:  follower.scratch,
		path:     filepath.Join(leaderDir, rung.ID, "seg00001.m4s"),
		dir:      leaderDir,
		trackRun: true,
		version:  currentVer,
	}
	if _, _, err := raceArtifact.OpenPlain(); !errors.Is(err, ErrArtifactChanged) || errors.Is(err, ErrNotFound) {
		t.Fatalf("raceArtifact.OpenPlain err = %v, want ErrArtifactChanged (not ErrNotFound)", err)
	}
}
