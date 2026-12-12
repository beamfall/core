//go:build unix

package playback

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
)

// waiterKey is the session the waiter-lifecycle tests share (CORE-2642).
var waiterKey = SessionKey{SessionID: "session-waiters", MediaID: "media-waiters"}

// waiterTranscoder starts unpaced runs that write init.mp4 and their start
// segment and then stay alive writing nothing more, so a test decides when
// each later segment appears. The start numbered failAt (1-based; 0 never)
// fails to launch with launchErr.
type waiterTranscoder struct {
	mu        sync.Mutex
	starts    []int
	dirs      []string
	failAt    int
	launchErr error
}

func (f *waiterTranscoder) StartHLS(ctx context.Context, src, dir string, rendition ffmpeg.Rendition) (*ffmpeg.HLSProcess, error) {
	return f.StartHLSSegments(ctx, src, dir, 0, segmentSeconds, rendition)
}

func (f *waiterTranscoder) StartHLSSegments(ctx context.Context, _, dir string, startSegment, _ int, _ ffmpeg.Rendition) (*ffmpeg.HLSProcess, error) {
	f.mu.Lock()
	f.starts = append(f.starts, startSegment)
	f.dirs = append(f.dirs, dir)
	fail := len(f.starts) == f.failAt
	f.mu.Unlock()
	if fail {
		return nil, f.launchErr
	}
	for name, body := range map[string][]byte{
		"init.mp4":                               []byte("init"),
		fmt.Sprintf("seg%05d.m4s", startSegment): mediaSegment(),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o600); err != nil {
			return nil, err
		}
	}
	return ffmpeg.StartHLSCommand(exec.CommandContext(ctx, "sleep", "60"))
}

func (f *waiterTranscoder) snapshot() (starts []int, dirs []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.starts), slices.Clone(f.dirs)
}

// produce writes segments first..last into the newest run's directory.
func (f *waiterTranscoder) produce(t *testing.T, first, last int) {
	t.Helper()
	_, dirs := f.snapshot()
	for segment := first; segment <= last; segment++ {
		writeArtifact(t, dirs[len(dirs)-1], fmt.Sprintf("seg%05d.m4s", segment), mediaSegment())
	}
}

func newWaiterSessions(t *testing.T, transcoder Transcoder, window time.Duration) *Sessions {
	t.Helper()
	sessions := newTestSessions(t, transcoder, t.TempDir(), nil)
	sessions.waitWindow = window
	t.Cleanup(func() { sessions.Close() })
	return sessions
}

// waiterRequest asks for one 720p segment of a ten-minute source.
func waiterRequest(ctx context.Context, sessions *Sessions, segment int) (string, error) {
	return sessions.FilePath(ctx, waiterKey, fakeSourcePath, 600, 1280, 720, false, fmt.Sprintf("720p/seg%05d.m4s", segment))
}

func waiterFetch(ctx context.Context, sessions *Sessions, segment int) <-chan error {
	done := make(chan error, 1)
	go func() {
		_, err := waiterRequest(ctx, sessions, segment)
		done <- err
	}()
	return done
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func currentRun(sessions *Sessions) *encoderRun {
	sessions.mu.Lock()
	defer sessions.mu.Unlock()
	if h := sessions.sessions[waiterKey]; h != nil {
		return h.run
	}
	return nil
}

func assertPendingFetch(t *testing.T, done <-chan error, wait time.Duration) {
	t.Helper()
	select {
	case err := <-done:
		t.Fatalf("pending fetch returned early: %v", err)
	case <-time.After(wait):
	}
}

func awaitWaiter(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("pending fetch never returned")
		return nil
	}
}

// TestSessionsUncachedRewindReattachesPendingFetch: a fetch pending on the
// run at 12 is handed to the rewind's run at 2, which reaches it only after
// more than one wait window; the fetch keeps waiting on that run instead of
// failing at the first window.
func TestSessionsUncachedRewindReattachesPendingFetch(t *testing.T) {
	t.Parallel()
	const window = 300 * time.Millisecond
	transcoder := &waiterTranscoder{}
	sessions := newWaiterSessions(t, transcoder, window)
	ctx := context.Background()
	if _, err := waiterRequest(ctx, sessions, 12); err != nil {
		t.Fatalf("seg12: %v", err)
	}
	initial := currentRun(sessions)
	pending := waiterFetch(ctx, sessions, 13)
	waitFor(t, "seg13 to wait on the run at 12", func() bool { return initial.waiting.Load() == 1 })
	if _, err := waiterRequest(ctx, sessions, 2); err != nil {
		t.Fatalf("rewind to seg2: %v", err)
	}
	rewind := currentRun(sessions)
	waitFor(t, "seg13 to follow the rewind", func() bool { return rewind.waiting.Load() == 1 || len(pending) > 0 })
	// The rewind writes a segment every third of a window, so seg13 lands
	// after the first window has expired.
	for segment := 3; segment <= 13; segment++ {
		time.Sleep(window / 3)
		transcoder.produce(t, segment, segment)
	}
	if err := awaitWaiter(t, pending); err != nil {
		t.Fatalf("rewind did not deliver the pending seg13: %v", err)
	}
	if starts, _ := transcoder.snapshot(); !slices.Equal(starts, []int{12, 2}) {
		t.Fatalf("starts = %v, want [12 2]", starts)
	}
}

// TestSessionsTwoSeeksReattachAndWakePendingFetch: the seek to 100 cannot
// produce the pending seg13, so the fetch only watches it; the rewind to 2
// wakes it, and the rewind's run delivers it without another launch.
func TestSessionsTwoSeeksReattachAndWakePendingFetch(t *testing.T) {
	t.Parallel()
	transcoder := &waiterTranscoder{}
	sessions := newWaiterSessions(t, transcoder, 3*time.Second)
	ctx := context.Background()
	if _, err := waiterRequest(ctx, sessions, 12); err != nil {
		t.Fatalf("seg12: %v", err)
	}
	initial := currentRun(sessions)
	pending := waiterFetch(ctx, sessions, 13)
	waitFor(t, "seg13 to wait on the run at 12", func() bool { return initial.waiting.Load() == 1 })
	if _, err := waiterRequest(ctx, sessions, 100); err != nil {
		t.Fatalf("seek to seg100: %v", err)
	}
	<-initial.exitedChan()
	waitFor(t, "seg13 to leave the run at 12", func() bool { return initial.waiting.Load() == 0 })
	assertPendingFetch(t, pending, 100*time.Millisecond)
	if _, err := waiterRequest(ctx, sessions, 2); err != nil {
		t.Fatalf("rewind to seg2: %v", err)
	}
	rewind := currentRun(sessions)
	waitFor(t, "seg13 to follow the rewind", func() bool { return rewind.waiting.Load() == 1 })
	transcoder.produce(t, 3, 13)
	if err := awaitWaiter(t, pending); err != nil {
		t.Fatalf("rewind did not deliver the pending seg13: %v", err)
	}
	if starts, _ := transcoder.snapshot(); !slices.Equal(starts, []int{12, 100, 2}) {
		t.Fatalf("starts = %v, want [12 100 2]", starts)
	}
}

// TestSessionsCloseEvictsPendingFetchSkippedBySeek: Close wakes a fetch the
// seek to 100 left waiting, the session's scratch is removed, and a late init
// wait without a run is evicted too instead of waiting out its context.
func TestSessionsCloseEvictsPendingFetchSkippedBySeek(t *testing.T) {
	t.Parallel()
	transcoder := &waiterTranscoder{}
	sessions := newWaiterSessions(t, transcoder, 5*time.Second)
	ctx := context.Background()
	if _, err := waiterRequest(ctx, sessions, 12); err != nil {
		t.Fatalf("seg12: %v", err)
	}
	session := registeredSession(t, sessions, waiterKey)
	initial := currentRun(sessions)
	pending := waiterFetch(ctx, sessions, 13)
	waitFor(t, "seg13 to wait on the run at 12", func() bool { return initial.waiting.Load() == 1 })
	if _, err := waiterRequest(ctx, sessions, 100); err != nil {
		t.Fatalf("seek to seg100: %v", err)
	}
	<-initial.exitedChan()
	waitFor(t, "seg13 to leave the run at 12", func() bool { return initial.waiting.Load() == 0 })
	assertPendingFetch(t, pending, 50*time.Millisecond)
	closed := make(chan struct{})
	go func() {
		sessions.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("Close did not drain the pending fetch")
	}
	select {
	case err := <-pending:
		if !errors.Is(err, ErrSessionEvicted) {
			t.Fatalf("pending seg13 = %v, want ErrSessionEvicted", err)
		}
	case <-time.After(time.Second):
		t.Fatal("seg13 still waiting after Close")
	}
	if _, err := os.Stat(session.dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("session scratch after Close: %v", err)
	}
	initCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	_, _, err := sessions.waitForEncoder(initCtx, waiterKey, session, Rung{ID: "720p"}, initRequest, false,
		filepath.Join(session.dir, "720p", initSegmentName), nil, nil)
	if !errors.Is(err, ErrSessionEvicted) {
		t.Fatalf("late init wait = %v, want ErrSessionEvicted", err)
	}
}

// TestSessionsReplacementLaunchFailureReachesPendingFetch: the rewind's
// launch fails, and the fetch pending on the run it replaced gets that launch
// error at once instead of launching a run of its own.
func TestSessionsReplacementLaunchFailureReachesPendingFetch(t *testing.T) {
	t.Parallel()
	launchErr := errors.New("replacement encoder launch failed")
	transcoder := &waiterTranscoder{failAt: 2, launchErr: launchErr}
	sessions := newWaiterSessions(t, transcoder, 5*time.Second)
	ctx := context.Background()
	if _, err := waiterRequest(ctx, sessions, 12); err != nil {
		t.Fatalf("seg12: %v", err)
	}
	initial := currentRun(sessions)
	pending := waiterFetch(ctx, sessions, 13)
	waitFor(t, "seg13 to wait on the run at 12", func() bool { return initial.waiting.Load() == 1 })
	if _, err := waiterRequest(ctx, sessions, 2); !errors.Is(err, launchErr) {
		t.Fatalf("rewind = %v, want %v", err, launchErr)
	}
	select {
	case err := <-pending:
		if !errors.Is(err, launchErr) {
			t.Fatalf("pending seg13 = %v, want %v", err, launchErr)
		}
	case <-time.After(time.Second):
		t.Fatal("pending seg13 did not receive the replacement launch error")
	}
	if starts, _ := transcoder.snapshot(); !slices.Equal(starts, []int{12, 2}) {
		t.Fatalf("starts = %v, want [12 2]: the pending fetch must not launch a run", starts)
	}
}

// TestSessionsReplacementWindowFollowsCurrentRun: once a fetch follows a
// replacement run, its wait windows judge that run's progress, not the run
// it started on; a replacement that stops writing still fails the fetch at
// the end of a window.
func TestSessionsReplacementWindowFollowsCurrentRun(t *testing.T) {
	t.Parallel()
	const window = 200 * time.Millisecond
	transcoder := &waiterTranscoder{}
	sessions := newWaiterSessions(t, transcoder, window)
	ctx := context.Background()
	if _, err := waiterRequest(ctx, sessions, 12); err != nil {
		t.Fatalf("seg12: %v", err)
	}
	initial := currentRun(sessions)
	pending := waiterFetch(ctx, sessions, 15)
	waitFor(t, "seg15 to wait on the run at 12", func() bool { return initial.waiting.Load() == 1 })
	if _, err := waiterRequest(ctx, sessions, 4); err != nil {
		t.Fatalf("rewind to seg4: %v", err)
	}
	rewind := currentRun(sessions)
	waitFor(t, "seg15 to follow the rewind", func() bool { return rewind.waiting.Load() == 1 || len(pending) > 0 })
	// Progress through three windows, then stall short of seg15.
	began := time.Now()
	for segment := 5; segment <= 10; segment++ {
		time.Sleep(window / 2)
		transcoder.produce(t, segment, segment)
	}
	err := awaitWaiter(t, pending)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("seg15 after the rewind stalled = %v, want context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(began); elapsed < 3*window {
		t.Fatalf("seg15 failed after %v: the rewind's progress must keep it waiting", elapsed)
	}
	if starts, _ := transcoder.snapshot(); !slices.Equal(starts, []int{12, 4}) {
		t.Fatalf("starts = %v, want [12 4]", starts)
	}
}
