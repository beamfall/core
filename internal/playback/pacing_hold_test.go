//go:build (linux && !android) || (darwin && !ios)

package playback

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/beamfall/core/internal/encderiv"
	"github.com/beamfall/core/internal/ffmpeg"
)

// holdRun is an encoderRun around a real stopped-able fake encoder (a shell
// that sleeps) uploading through a live run, as an uploaded rung does.
func holdRun(t *testing.T) *encoderRun {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "r"), 0o700); err != nil {
		t.Fatal(err)
	}
	liveSession, err := encderiv.NewPlainLiveSession(dir)
	if err != nil {
		t.Fatal(err)
	}
	live, err := encderiv.StartLiveRun(encderiv.LiveRunConfig{Session: liveSession, Rung: "r", NoSource: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(live.Revoke)
	args := hungEncoder()
	proc, err := ffmpeg.StartHLSCommand(exec.CommandContext(t.Context(), args[0], args[1:]...)) // #nosec G204 -- fixed test command
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { proc.Kill(); _ = proc.Wait() })
	return &encoderRun{proc: proc, live: live}
}

// TestPauseHoldsLiveRunIdleTimeout: pausing an uploaded rung's encoder holds
// its live run's idle timeout, since a stopped encoder uploads nothing and the
// endpoint would otherwise expire the run and kill the paused encoder; the
// resume releases it, and the encoder is the same process throughout, so the
// segment numbering it continues is its own (CORE-0022).
func TestPauseHoldsLiveRunIdleTimeout(t *testing.T) {
	t.Parallel()
	run := holdRun(t)
	proc := run.proc
	run.pauseIfIdle()
	if !run.paused.Load() || !run.live.Suspended() {
		t.Fatalf("after pause: paused=%v suspended=%v, want both", run.paused.Load(), run.live.Suspended())
	}
	run.resumeIfPaused()
	if run.paused.Load() || run.live.Suspended() {
		t.Fatalf("after resume: paused=%v suspended=%v, want neither", run.paused.Load(), run.live.Suspended())
	}
	if run.proc != proc || !proc.Running() {
		t.Fatal("resume replaced or lost the paused encoder")
	}
}

// TestPauseWithWaiterLeavesLiveRunRunning: a request already waiting keeps the
// encoder running, and a pause that cannot stop the encoder releases the
// hold it took.
func TestPauseWithWaiterLeavesLiveRunRunning(t *testing.T) {
	t.Parallel()
	run := holdRun(t)
	run.waiting.Add(1)
	run.pauseIfIdle()
	if run.paused.Load() || run.live.Suspended() {
		t.Fatalf("with a waiter: paused=%v suspended=%v, want neither", run.paused.Load(), run.live.Suspended())
	}
	run.waiting.Add(-1)

	run.proc.Kill()
	run.pauseIfIdle()
	if run.paused.Load() || run.live.Suspended() {
		t.Fatalf("killed encoder: paused=%v suspended=%v, want neither", run.paused.Load(), run.live.Suspended())
	}
}
