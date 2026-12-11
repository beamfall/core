package app

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

// A failing checkpoint must not prevent the store from closing, and a worker
// join timeout, checkpoint failure, and store close failure must all survive
// in the joined shutdown error.
func TestShutdownSequenceJoinsAllErrorsAndClosesStoreAfterCheckpointFailure(t *testing.T) {
	checkpointErr := errors.New("injected checkpoint failure")
	closeStoreErr := errors.New("injected close-store failure")

	var phases []string
	recordErr := func(phase string, err error) func() error {
		return func() error {
			phases = append(phases, phase)
			return err
		}
	}

	claimsDrained := make(chan struct{})
	close(claimsDrained)
	releaseWorker := make(chan struct{})
	t.Cleanup(func() { close(releaseWorker) })
	joinBound := make(chan time.Time, 1)
	joinArmed := make(chan struct{})

	sequence := shutdownSequence{
		stopClaims:    func() {},
		claimsDrained: claimsDrained,
		gracePeriod:   time.Second,
		after:         time.After,
		cancelJobs:    func() {},
		joinWorkers:   func() { <-releaseWorker },
		joinBound:     42 * time.Second,
		joinAfter: func(got time.Duration) <-chan time.Time {
			if got != 42*time.Second {
				t.Errorf("join bound = %v, want %v", got, 42*time.Second)
			}
			close(joinArmed)
			return joinBound
		},
		checkpoint: recordErr("checkpoint-state", checkpointErr),
		closeStore: recordErr("close-store", closeStoreErr),
	}

	done := make(chan error, 1)
	go func() { done <- sequence.run() }()

	waitForShutdownSignal(t, joinArmed, "shutdown did not arm the worker join bound")
	select {
	case <-done:
		t.Fatal("shutdown abandoned the worker join before the bound elapsed")
	default:
	}
	joinBound <- time.Now()

	var err error
	select {
	case err = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown did not return after the worker join bound elapsed")
	}

	for _, wantErr := range []error{errWorkerJoinTimedOut, checkpointErr, closeStoreErr} {
		if !errors.Is(err, wantErr) {
			t.Errorf("errors.Is(%v, %v) = false, want true", err, wantErr)
		}
	}
	wantPhases := []string{"checkpoint-state", "close-store"}
	if !reflect.DeepEqual(phases, wantPhases) {
		t.Fatalf("phases past the join bound = %v, want %v", phases, wantPhases)
	}
}
