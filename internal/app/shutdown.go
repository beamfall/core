package app

import (
	"context"
	"errors"
	"net/http"
	"time"
)

const (
	defaultJobDrainGracePeriod = 5 * time.Second
	// httpDrainBound caps the graceful HTTP drain. A connection still live when
	// it elapses is closed outright: byte routes stream media without a write
	// deadline, so waiting for one to finish is unbounded by construction.
	httpDrainBound = 5 * time.Second
	// workerJoinBound caps the wait for runtime workers after job cancellation,
	// so a worker that never returns costs a known delay instead of pinning the
	// process forever with no listener and no way out.
	workerJoinBound = 30 * time.Second
	// closeCheckpointBound caps the runtime checkpoint in App.Close, so a
	// wedged watcher or runtime close cannot hang the in-process harness path.
	closeCheckpointBound = 10 * time.Second
	// checkpointBound caps the runtime checkpoint. A worker that outlived the
	// join can still hold a lock the checkpoint needs (an ffmpeg wedged in
	// uninterruptible I/O under Sessions.mu), so the store closes after this
	// bound whether or not the checkpoint returned.
	checkpointBound = 15 * time.Second
)

// errWorkerJoinTimedOut reports that cancellation did not retire every runtime
// worker within workerJoinBound. The sequence continues past it deliberately —
// the durable checkpoint and the store close are what an operator loses if
// shutdown stalls, so they run either way.
var errWorkerJoinTimedOut = errors.New("app: runtime workers outlasted the shutdown join bound")

// errCheckpointTimedOut reports that the runtime checkpoint did not return
// within its bound: closeCheckpointBound for App.Close, checkpointBound for
// the Run shutdown sequence. The store closes anyway (CORE-0559, CORE-0730).
var errCheckpointTimedOut = errors.New("app: runtime checkpoint outlasted its shutdown or close bound")

// closeBounded runs checkpoint within bound, then closes the store whether
// or not the checkpoint finished, joining a timeout into the result. The
// checkpoint runs on its own goroutine so the bound is enforceable at all.
func closeBounded(checkpoint, closeStore func() error, bound time.Duration) error {
	done := make(chan error, 1)
	go func() { done <- checkpoint() }()
	var checkpointErr error
	select {
	case checkpointErr = <-done:
	case <-time.After(bound):
		checkpointErr = errCheckpointTimedOut
	}
	return errors.Join(checkpointErr, closeStore())
}

// errAlreadyRun reports a second Run on an app whose lifecycle already started.
// Run owns single-ownership resources — a bound listener, the address latch,
// and the store's close — none of which survive a second owner.
var errAlreadyRun = errors.New("app: Run already started for this app")

// shutdownSequence is the single ownership/order contract for retiring the
// runtime. Each phase is synchronous and every wait is bounded: claim
// acceptance stops before the graceful drain, cancellation and a bounded worker
// join happen before runtime state is checkpointed, and only then may the store
// close. The primary HTTP server retires its listener and connections before
// this sequence runs. Relay HTTP connections drain with the runtime workers.
type shutdownSequence struct {
	stopClaims    func()
	claimsDrained <-chan struct{}
	gracePeriod   time.Duration
	after         func(time.Duration) <-chan time.Time
	cancelJobs    func()
	joinWorkers   func()
	joinBound     time.Duration
	joinAfter     func(time.Duration) <-chan time.Time
	checkpoint    func() error
	// checkpointBound and checkpointAfter bound the checkpoint the way
	// joinBound and joinAfter bound the worker join.
	checkpointBound time.Duration
	checkpointAfter func(time.Duration) <-chan time.Time
	closeStore      func() error
}

func (s shutdownSequence) run() error {
	s.stopClaims()
	s.awaitClaimDrain()
	s.cancelJobs()
	joinErr := s.awaitWorkers()
	checkpointErr := s.awaitCheckpoint()
	closeErr := s.closeStore()
	return errors.Join(joinErr, checkpointErr, closeErr)
}

// awaitClaimDrain gives an in-flight job handler the graceful window to finish
// its own durable bookkeeping before cancellation reaches it.
func (s shutdownSequence) awaitClaimDrain() {
	select {
	case <-s.claimsDrained:
	case <-s.after(s.gracePeriod):
	}
}

// awaitWorkers joins the runtime worker group within joinBound. The join runs
// on its own goroutine so the bound is enforceable at all; a WaitGroup wait
// cannot itself be interrupted.
func (s shutdownSequence) awaitWorkers() error {
	joined := make(chan struct{})
	go func() {
		defer close(joined)
		s.joinWorkers()
	}()
	select {
	case <-joined:
		return nil
	case <-s.joinAfter(s.joinBound):
		return errWorkerJoinTimedOut
	}
}

// awaitCheckpoint runs the checkpoint within checkpointBound. Past the bound
// the checkpoint goroutine is abandoned so the store close still runs; the
// process is exiting, so it cannot outlive shutdown for long.
func (s shutdownSequence) awaitCheckpoint() error {
	result := make(chan error, 1)
	go func() { result <- s.checkpoint() }()
	select {
	case err := <-result:
		return err
	case <-s.checkpointAfter(s.checkpointBound):
		return errCheckpointTimedOut
	}
}

// drainHTTPServer retires an HTTP server within a bound and reports whether the
// bound elapsed. Connections get the graceful window; anything still live when
// it passes is closed outright, so neither a listener nor a connection
// goroutine outlives shutdown. serveErr is consumed on every path, so the Serve
// goroutine is always joined.
func drainHTTPServer(server *http.Server, serveErr <-chan error, bound time.Duration) (bool, error) {
	drainCtx, cancelDrain := context.WithTimeout(context.Background(), bound)
	defer cancelDrain()
	gracefulErr := server.Shutdown(drainCtx)
	if gracefulErr == nil {
		return false, <-serveErr
	}
	closeErr := server.Close()
	return true, errors.Join(closeErr, <-serveErr)
}
