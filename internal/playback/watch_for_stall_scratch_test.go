//go:build unix

package playback

import (
	"context"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
)

func TestWatchForStallScratchResumeFailureDoesNotLatchForceSoftware(t *testing.T) {
	t.Parallel()
	var full atomic.Bool
	probe := func(string) (scratchSpace, error) {
		if full.Load() {
			return scratchSpace{total: 10 << 30, available: 2 << 30}, nil
		}
		return scratchSpace{total: 10 << 30, available: 9 << 30}, nil
	}
	transcoder := &hardwareScriptedTranscoder{}
	s, err := NewSessionsInDir(transcoder, t.TempDir(), nil,
		WithScratchSpaceProbe(probe), WithScratchBudget(0, 2<<30))
	s = ownTestSessions(t, s, err)

	rung := Rung{ID: "720p", Height: 720, Bandwidth: 4_320_000}
	key := SessionKey{SessionID: "hw-resume-fail", MediaID: "media-hw"}
	session := newSyntheticHLSSession(t, key, PriorityNormal, time.Now(), []Rung{rung})
	session.started = true

	args := hungEncoder()
	proc, err := ffmpeg.StartHLSCommand(exec.CommandContext(t.Context(), args[0], args[1:]...)) // #nosec G204 -- fixed test command
	if err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithCancel(context.Background())
	run := &encoderRun{
		session: session,
		proc:    proc,
		ctx:     runCtx,
		cancel:  cancel,
		reaped:  make(chan struct{}),
		exited:  make(chan struct{}),
	}

	s.mu.Lock()
	s.sessions[key] = session
	session.run = run
	session.proc = proc
	session.currentRung = rung.ID
	session.scratch.users++
	s.paths[session.scratch.name] = session.scratch
	s.reserveEncoderLocked(session)
	if !s.rungUsesHardwareLocked(session, rung) {
		s.mu.Unlock()
		proc.Kill()
		_ = proc.Wait()
		t.Fatal("test setup error: rung should use hardware acceleration")
	}
	reapScratch := session.scratch
	s.mu.Unlock()

	// Simulate an encoder paused ahead of the viewer when another writer
	// consumes the protected scratch headroom, then a viewer starts waiting.
	run.paused.Store(true)
	full.Store(true)
	run.waiting.Add(1)

	s.reapProcess(key, session, run, rung, 0, reapScratch)
	go s.watchForStall(run, 40*time.Millisecond)

	select {
	case <-run.exited:
	case <-time.After(5 * time.Second):
		proc.Kill()
		t.Fatal("timed out waiting for watchForStall to stop the paused encoder")
	}

	s.mu.Lock()
	outcome := run.outcome
	forceSW := session.forceSoftware.Load()
	lastCrashed := session.lastCrashed
	failedRuns := session.failedRuns
	transcodeFailed := session.transcodeFailed
	s.mu.Unlock()

	if outcome != exitStopped {
		t.Fatalf("run.outcome = %v, want exitStopped (%v)", outcome, exitStopped)
	}
	if forceSW {
		t.Fatal("forceSoftware latched on scratch resume capacity failure")
	}
	if lastCrashed || failedRuns != 0 || transcodeFailed {
		t.Fatalf("unexpected crash accounting: lastCrashed=%v failedRuns=%d transcodeFailed=%v", lastCrashed, failedRuns, transcodeFailed)
	}
}
