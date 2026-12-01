package app

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/beamfall/core/internal/governor"
)

// Run's teardown retires heavy governor jobs in the phase that cancels the
// runtime workers and joins them inside the bounded worker join, so a heavy
// job never outlives the store (CORE-0699).
func TestRuntimeShutdownRetiresAndJoinsGovernorJobs(t *testing.T) {
	a := &App{governor: governor.New()}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	release := a.governor.StartJob(governor.ClassInference, cancel)
	exit := make(chan struct{})
	var released atomic.Bool
	go func() {
		<-ctx.Done()
		<-exit
		released.Store(true)
		release()
	}()

	workersCancelled, workersJoined := false, false
	seq := a.runtimeShutdown(func() {}, nil, func() { workersCancelled = true }, func() { workersJoined = true })

	seq.cancelJobs()
	if !workersCancelled {
		t.Fatal("cancel phase skipped the runtime workers")
	}
	if ctx.Err() == nil {
		t.Fatal("cancel phase left the heavy governor job running")
	}
	late := false
	a.governor.StartJob(governor.ClassInference, func() { late = true })()
	if !late {
		t.Fatal("a heavy job started after the cancel phase")
	}

	joined := make(chan struct{})
	go func() {
		defer close(joined)
		seq.joinWorkers()
	}()
	select {
	case <-joined:
		t.Fatal("worker join returned while a heavy job was still running")
	default:
	}
	close(exit)
	<-joined
	if !workersJoined || !released.Load() {
		t.Fatalf("worker join incomplete: workers=%v heavyJobReleased=%v", workersJoined, released.Load())
	}
}

// An app built without a governor still tears down.
func TestRuntimeShutdownToleratesNoGovernor(t *testing.T) {
	a := &App{}
	seq := a.runtimeShutdown(func() {}, nil, func() {}, func() {})
	seq.cancelJobs()
	seq.joinWorkers()
}
