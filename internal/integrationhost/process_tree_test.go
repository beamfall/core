package integrationhost

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestSuperviseWorkerRejectsWaitDelayBeforeSetup(t *testing.T) {
	cmd := workerCommandForMissingExecutable()
	cmd.WaitDelay = time.Second
	err := superviseWorker(context.Background(), cmd, nil)
	if !errors.Is(err, errWorkerWaitDelayUnsupported) {
		t.Fatalf("WaitDelay conflict = %v, want %v", err, errWorkerWaitDelayUnsupported)
	}
	if cmd.Process != nil {
		t.Fatal("WaitDelay conflict started the worker")
	}
	if cmd.SysProcAttr != nil {
		t.Fatal("WaitDelay conflict configured the process tree")
	}
}

func TestSuperviseWorkerReportsStartFailure(t *testing.T) {
	cmd := workerCommandForMissingExecutable()
	err := superviseWorker(context.Background(), cmd, nil)
	if err == nil || !strings.Contains(err.Error(), "launch worker") {
		t.Fatalf("start failure = %v, want launch worker error", err)
	}
}
