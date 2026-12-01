package governor

import (
	"context"
	"sync/atomic"
	"testing"
)

// startHeldJob admits one inference job whose goroutine, once cancelled, waits
// for exit before it releases. It returns the job context, the exit gate and a
// flag set just before the release fires.
func startHeldJob(t *testing.T, g *Governor) (context.Context, chan struct{}, *atomic.Bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	release := g.StartJob(ClassInference, cancel)
	exit := make(chan struct{})
	released := new(atomic.Bool)
	go func() {
		<-ctx.Done()
		<-exit
		released.Store(true)
		release()
	}()
	return ctx, exit, released
}

// joinJobs runs WaitJobs on its own goroutine and returns its completion.
func joinJobs(g *Governor) <-chan struct{} {
	joined := make(chan struct{})
	go func() {
		defer close(joined)
		g.WaitJobs()
	}()
	return joined
}

// Teardown cancels every running heavy job and the join returns only after
// each one has released (CORE-0699).
func TestRetireJobsCancelsAndWaitJobsJoinsEveryJob(t *testing.T) {
	g := New()
	ctxA, exitA, releasedA := startHeldJob(t, g)
	ctxB, exitB, releasedB := startHeldJob(t, g)

	g.RetireJobs()
	if ctxA.Err() == nil || ctxB.Err() == nil {
		t.Fatal("RetireJobs left a running job uncancelled")
	}
	joined := joinJobs(g)
	close(exitA)
	select {
	case <-joined:
		t.Fatal("WaitJobs returned while a job had not released")
	default:
	}
	close(exitB)
	<-joined
	if !releasedA.Load() || !releasedB.Load() {
		t.Fatal("WaitJobs returned before every job released")
	}
}

// A job a transcode already preempted leaves the cancellable map but is still
// running; teardown must join it all the same.
func TestWaitJobsJoinsJobsAlreadyPreempted(t *testing.T) {
	g := New()
	ctx, exit, released := startHeldJob(t, g)
	lease := g.BeginTranscode()
	defer lease.Release()
	if ctx.Err() == nil {
		t.Fatal("transcode did not preempt the job")
	}
	if n := g.ActiveJobs(ClassInference); n != 0 {
		t.Fatalf("preempted job still counted active: %d", n)
	}

	g.RetireJobs()
	joined := joinJobs(g)
	close(exit)
	<-joined
	if !released.Load() {
		t.Fatal("WaitJobs returned before the preempted job released")
	}
}

// After RetireJobs nothing new starts: StartJob cancels at once, registers
// nothing, and the join does not wait on it.
func TestStartJobAfterRetireIsRefused(t *testing.T) {
	g := New()
	g.RetireJobs()
	g.RetireJobs() // idempotent
	cancelled := false
	release := g.StartJob(ClassInference, func() { cancelled = true })
	if !cancelled {
		t.Fatal("StartJob after RetireJobs did not cancel the job")
	}
	if n := g.ActiveJobs(ClassInference); n != 0 {
		t.Fatalf("refused job registered: active=%d", n)
	}
	release()
	g.WaitJobs() // returns at once: nothing is live
}

// A release fired twice must not hide another live job from the join.
func TestDoubleReleaseKeepsOtherJobsLive(t *testing.T) {
	g := New()
	release := g.StartJob(ClassInference, nil)
	other := g.StartJob(ClassInference, nil)
	release()
	release()
	g.jobs.mu.Lock()
	live := g.jobs.live
	g.jobs.mu.Unlock()
	if live != 1 {
		t.Fatalf("live jobs after a double release = %d, want 1", live)
	}
	other()
	g.WaitJobs()
}
