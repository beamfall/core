package playback

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
)

func testClock(sec int64) (func() time.Time, func(time.Duration)) {
	var unixNano atomic.Int64
	unixNano.Store(time.Unix(sec, 0).UnixNano())
	return func() time.Time { return time.Unix(0, unixNano.Load()) },
		func(d time.Duration) { unixNano.Add(int64(d)) }
}

func attachAndArtifact720(t *testing.T, s *Sessions, key SessionKey, lib store.LibraryID, profile store.ProfileID, priority Priority, name string) (*LiveArtifact, error) {
	t.Helper()
	b, err := s.BindLive(key)
	if err != nil {
		return nil, err
	}
	defer b.Release()
	if err := b.Attach(lib, profile, nil); err != nil {
		return nil, err
	}
	return b.ArtifactShaped(context.Background(), fakeSourcePath, 120, 1280, 720, false, false, copyEvidenceCaps(), VideoSignal{}, -1, ffmpeg.AudioProfile{}, nil, StreamShape{LibraryID: lib}, priority, name)
}

func TestSpeculativeSessionImmediatelyPreemptedByNormalAtCapOne(t *testing.T) {
	t.Parallel()
	clock, advance := testClock(1000)
	transcoder := &fakeTranscoder{holdChild: true, segmentsToLay: 2}
	sessions := newTestSessions(t, transcoder, t.TempDir(), clock)
	defer sessions.Close()
	sessions.SetTranscodeCap(1)

	specKey := SessionKey{SessionID: "sess-spec", MediaID: "media-alpha"}
	realKey := SessionKey{SessionID: "sess-real", MediaID: "media-beta"}

	// Start an active speculative session at cap=1 (just accessed at `now`).
	art, err := attachAndArtifact720(t, sessions, specKey, "lib-1", "profile-a", PrioritySpeculative, "720p/seg00000.m4s")
	if err != nil {
		t.Fatalf("speculative start: %v", err)
	}
	art.Release()

	// HasSpeculativeHeadroom counts only real transcodes, so an active real
	// stream is still 0 here, while a normal newcomer MUST be able to admit
	// immediately by preempting the speculative session without any idle delay.
	if !sessions.CanAdmitPriority(realKey, PriorityNormal) {
		t.Fatal("CanAdmitPriority(PriorityNormal) = false against an active PrioritySpeculative session")
	}
	// A speculative newcomer must never preempt a real session (even an idle one).
	realArt, err := attachAndArtifact720(t, sessions, realKey, "lib-1", "profile-b", PriorityNormal, "720p/seg00000.m4s")
	if err != nil {
		t.Fatalf("normal start preempting speculative: %v", err)
	}
	realArt.Release()

	keys := chargedKeys(sessions)
	if len(keys) != 1 || keys[0] != realKey {
		t.Fatalf("charged keys = %v, want [%v] (speculative immediately preempted)", keys, realKey)
	}
	if sessions.HasSpeculativeHeadroom() {
		t.Fatal("HasSpeculativeHeadroom() = true while real transcode holds cap=1")
	}

	// Even after the real session goes idle past preemptIdleAfter, a speculative
	// session must never evict it.
	advance(preemptIdleAfter + time.Second)
	specKey2 := SessionKey{SessionID: "sess-spec-2", MediaID: "media-gamma"}
	if sessions.CanAdmitPriority(specKey2, PrioritySpeculative) {
		t.Fatal("CanAdmitPriority(PrioritySpeculative) = true against an idle real session")
	}
	if _, err := attachAndArtifact720(t, sessions, specKey2, "lib-1", "profile-c", PrioritySpeculative, "720p/seg00000.m4s"); !errors.Is(err, ErrTranscodeCapacity) {
		t.Fatalf("speculative start err = %v, want ErrTranscodeCapacity", err)
	}
}

func TestSecondSpeculativeSessionForSameProfileCancelsFirst(t *testing.T) {
	t.Parallel()
	clock, _ := testClock(2000)
	transcoder := &fakeTranscoder{holdChild: true, segmentsToLay: 2}
	sessions := newTestSessions(t, transcoder, t.TempDir(), clock)
	defer sessions.Close()
	sessions.SetTranscodeCap(2)

	const profile = store.ProfileID("profile-a")
	firstKey := SessionKey{SessionID: "sess-1", MediaID: "media-alpha"}
	secondKey := SessionKey{SessionID: "sess-1", MediaID: "media-beta"}

	if err := sessions.PrewarmSession(context.Background(), PrewarmSpec{
		Key:               firstKey,
		Library:           "lib-1",
		Profile:           profile,
		Src:               fakeSourcePath,
		DurationSeconds:   120,
		VideoWidth:        1280,
		VideoHeight:       720,
		Caps:              copyEvidenceCaps(),
		BurnSubtitleIndex: -1,
		Shape:             StreamShape{LibraryID: "lib-1"},
	}); err != nil {
		t.Fatalf("first PrewarmSession: %v", err)
	}

	sessions.mu.Lock()
	_, firstPresent := sessions.sessions[firstKey]
	sessions.mu.Unlock()
	if !firstPresent {
		t.Fatal("expected first speculative session to remain cached after warming 2 segments")
	}
	// FFmpeg must have stopped and released its transcode charge after warming 2 segments.
	if got := chargedKeys(sessions); len(got) != 0 {
		t.Fatalf("charged keys after prewarm = %v, want empty (encoder stopped after 2 segments)", got)
	}

	if err := sessions.PrewarmSession(context.Background(), PrewarmSpec{
		Key:               secondKey,
		Library:           "lib-1",
		Profile:           profile,
		Src:               fakeSourcePath,
		DurationSeconds:   120,
		VideoWidth:        1280,
		VideoHeight:       720,
		Caps:              copyEvidenceCaps(),
		BurnSubtitleIndex: -1,
		Shape:             StreamShape{LibraryID: "lib-1"},
	}); err != nil {
		t.Fatalf("second PrewarmSession: %v", err)
	}

	sessions.mu.Lock()
	_, firstStillPresent := sessions.sessions[firstKey]
	_, secondPresent := sessions.sessions[secondKey]
	sessions.mu.Unlock()
	if firstStillPresent {
		t.Fatal("first speculative session for same profile was not cancelled when second started")
	}
	if !secondPresent {
		t.Fatal("second speculative session missing")
	}
}

func TestRealPlaybackPromotesSpeculativeAndReusesWarmSegments(t *testing.T) {
	t.Parallel()
	clock, advance := testClock(3000)
	transcoder := &fakeTranscoder{holdChild: true, segmentsToLay: 2}
	sessions := newTestSessions(t, transcoder, t.TempDir(), clock)
	defer sessions.Close()
	sessions.SetTranscodeCap(1)

	key := SessionKey{SessionID: "sess-user", MediaID: "media-alpha"}
	// Resume at 20s -> segment 5 (20 / 4 = 5), so prewarm warms seg00005 & seg00006.
	if err := sessions.PrewarmSession(context.Background(), PrewarmSpec{
		Key:               key,
		Library:           "lib-1",
		Profile:           "profile-a",
		Src:               fakeSourcePath,
		DurationSeconds:   120,
		VideoWidth:        1280,
		VideoHeight:       720,
		Caps:              copyEvidenceCaps(),
		BurnSubtitleIndex: -1,
		Shape:             StreamShape{LibraryID: "lib-1"},
		ResumeSeconds:     20,
	}); err != nil {
		t.Fatalf("PrewarmSession: %v", err)
	}

	transcoder.mu.Lock()
	startsAfterPrewarm := len(transcoder.starts)
	firstStartSeg := transcoder.segmentStarts[0]
	transcoder.mu.Unlock()
	if startsAfterPrewarm != 1 || firstStartSeg != 5 {
		t.Fatalf("transcoder starts=%d segmentStarts=%v, want 1 start at segment 5", startsAfterPrewarm, transcoder.segmentStarts)
	}

	// Real viewer requests master, index, init.mp4, seg00005, seg00006.
	// None of these should restart FFmpeg, and the session must be promoted.
	for _, artifactName := range []string{"master.m3u8", "720p/index.m3u8", "720p/init.mp4", "720p/seg00005.m4s", "720p/seg00006.m4s"} {
		art, err := attachAndArtifact720(t, sessions, key, "lib-1", "profile-a", PriorityNormal, artifactName)
		if err != nil {
			t.Fatalf("real artifact %s: %v", artifactName, err)
		}
		art.Release()
	}

	sessions.mu.Lock()
	sess := sessions.sessions[key]
	if sess == nil {
		sessions.mu.Unlock()
		t.Fatal("warm session disappeared")
	}
	gotPriority := sess.priority
	sessions.mu.Unlock()
	if gotPriority != PriorityNormal {
		t.Fatalf("promoted session priority = %d, want %d", gotPriority, PriorityNormal)
	}

	transcoder.mu.Lock()
	startsAfterWarmServe := len(transcoder.starts)
	transcoder.mu.Unlock()
	if startsAfterWarmServe != 1 {
		t.Fatalf("FFmpeg restarted while serving warm artifacts: starts=%d segmentStarts=%v, want 1", startsAfterWarmServe, transcoder.segmentStarts)
	}

	// Verify PromoteSession also raises to PriorityForeground and prevents 60s speculative reap.
	advance(speculativeSessionIdleTimeout + time.Second)
	sessions.reap()
	sessions.mu.Lock()
	_, survived := sessions.sessions[key]
	sessions.mu.Unlock()
	if !survived {
		t.Fatal("promoted PriorityNormal session was reaped at speculative 60s TTL")
	}

	// Requesting seg00007 (past the 2 warm segments) starts FFmpeg from seg 7.
	art7, err := attachAndArtifact720(t, sessions, key, "lib-1", "profile-a", PriorityNormal, "720p/seg00007.m4s")
	if err != nil {
		t.Fatalf("real artifact seg00007: %v", err)
	}
	art7.Release()

	transcoder.mu.Lock()
	startsAfterSeg7 := len(transcoder.starts)
	lastStartSeg := transcoder.segmentStarts[len(transcoder.segmentStarts)-1]
	transcoder.mu.Unlock()
	if startsAfterSeg7 != 2 || lastStartSeg != 7 {
		t.Fatalf("starts=%d lastStartSeg=%d, want 2 starts with second at segment 7", startsAfterSeg7, lastStartSeg)
	}
}

func TestSpeculativeSessionReapedAfterShortTTL(t *testing.T) {
	t.Parallel()
	clock, advance := testClock(4000)
	transcoder := &fakeTranscoder{holdChild: true, segmentsToLay: 2}
	sessions := newTestSessions(t, transcoder, t.TempDir(), clock)
	defer sessions.Close()

	key := SessionKey{SessionID: "sess-ttl", MediaID: "media-alpha"}
	if err := sessions.PrewarmSession(context.Background(), PrewarmSpec{
		Key:               key,
		Library:           "lib-1",
		Profile:           "profile-a",
		Src:               fakeSourcePath,
		DurationSeconds:   120,
		VideoWidth:        1280,
		VideoHeight:       720,
		Caps:              copyEvidenceCaps(),
		BurnSubtitleIndex: -1,
		Shape:             StreamShape{LibraryID: "lib-1"},
	}); err != nil {
		t.Fatalf("PrewarmSession: %v", err)
	}

	advance(speculativeSessionIdleTimeout + time.Second)
	sessions.reap()

	sessions.mu.Lock()
	_, stillPresent := sessions.sessions[key]
	sessions.mu.Unlock()
	if stillPresent {
		t.Fatal("speculative session was not reaped after speculativeSessionIdleTimeout (60s)")
	}
}

func TestIdlePreparationCannotDemoteViewerReservation(t *testing.T) {
	s := newTestSessions(t, &fakeTranscoder{}, t.TempDir(), nil)
	defer s.Close()
	key := SessionKey{MediaID: "video", SessionID: "viewer"}
	b, err := s.BindLive(key)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Release()
	err = s.PrewarmSession(context.Background(), PrewarmSpec{Key: key, IdleUHD: true, CheckIdle: func(context.Context) bool { return true }})
	if !errors.Is(err, ErrTranscodeCapacity) {
		t.Fatalf("expected refusal, got %v", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if b.session.priority != PriorityNormal {
		t.Fatal("viewer reservation demoted")
	}
}

func TestIdlePreparationWithdrawsOnPromotion(t *testing.T) {
	s := newTestSessions(t, &fakeTranscoder{holdChild: true, segmentsToLay: 2}, t.TempDir(), nil)
	defer s.Close()
	key := SessionKey{SessionID: "viewer", MediaID: "video"}
	b, err := s.bindLive(key, PrioritySpeculative)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Release()
	if err := b.Attach("lib", "profile", nil); err != nil {
		t.Fatal(err)
	}
	var pending *encoderStart
	check := func(context.Context) bool {
		master, e := attachAndArtifact720(t, s, key, "lib", "profile", PriorityNormal, "master.m3u8")
		if e != nil {
			t.Fatal(e)
		}
		master.Release()
		s.mu.Lock()
		pending = b.session.start
		s.mu.Unlock()
		return true
	}
	ctx := context.WithValue(context.Background(), idleAdmissionKey{}, check)
	art, err := b.ArtifactShaped(ctx, fakeSourcePath, 120, 1280, 720, false, false, copyEvidenceCaps(), VideoSignal{}, -1, ffmpeg.AudioProfile{}, nil, StreamShape{LibraryID: "lib"}, PrioritySpeculative, "720p/seg00000.m4s")
	if art != nil {
		art.Release()
	}
	if pending == nil || !errors.Is(pending.err, context.Canceled) || !errors.Is(err, context.Canceled) {
		t.Fatalf("pending start did not withdraw: %v", err)
	}
	viewer, err := attachAndArtifact720(t, s, key, "lib", "profile", PriorityNormal, "720p/seg00000.m4s")
	if err != nil {
		t.Fatal(err)
	}
	viewer.Release()
}
