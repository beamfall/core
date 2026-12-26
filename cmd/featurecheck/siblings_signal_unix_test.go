//go:build unix

package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestSiblingFreshnessTerminationKillsGit covers the gate stopping featurecheck
// during ls-remote: git runs in its own process group, outside the one the
// gate signals, so featurecheck must kill that group itself before exiting.
func TestSiblingFreshnessTerminationKillsGit(t *testing.T) {
	newSiblingFreshnessFixture(t)
	scratch := t.TempDir()
	pidFile := filepath.Join(scratch, "ssh.pid")
	// A stand-in ssh that records its pid and hangs like a stalled connection.
	fakeSSH := filepath.Join(scratch, "fake-ssh")
	script := "#!/bin/sh\necho $$ > '" + pidFile + ".tmp'\nmv '" + pidFile + ".tmp' '" + pidFile + "'\nexec sleep 600\n"
	if err := os.WriteFile(fakeSSH, []byte(script), 0o700); err != nil { // #nosec G306 -- the test's own helper must be executable
		t.Fatal(err)
	}
	t.Setenv("GIT_SSH_COMMAND", fakeSSH)
	t.Setenv(siblingsRemoteEnv, "ssh://hang.invalid/")

	type result struct {
		code   int
		stderr string
	}
	done := make(chan result, 1)
	t.Setenv(siblingsMatchEnv, "")
	go func() {
		var stdout, stderr bytes.Buffer
		code := run(runOptions{siblingsFresh: true}, &stdout, &stderr)
		done <- result{code, stderr.String()}
	}()

	var sshPid int
	for deadline := time.Now().Add(30 * time.Second); sshPid == 0; {
		if data, err := os.ReadFile(pidFile); err == nil { // #nosec G304 -- the test's own temp file
			sshPid, _ = strconv.Atoi(strings.TrimSpace(string(data)))
		}
		if time.Now().After(deadline) {
			t.Fatal("the stand-in ssh never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// The stand-in ssh starting means ls-remote, and so the signal handler,
	// is running: SIGTERM reaches featurecheck's handler, not the test binary's
	// default action.
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}

	select {
	case got := <-done:
		if got.code != 2 || !strings.Contains(got.stderr, "interrupted while reading main for beamfall-web") {
			t.Fatalf("exit = %d, want 2 after interruption\nstderr:\n%s", got.code, got.stderr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("featurecheck did not stop after SIGTERM")
	}
	// The group was killed with SIGKILL; allow a moment for the kernel to
	// reap it.
	for deadline := time.Now().Add(5 * time.Second); ; {
		if err := syscall.Kill(sshPid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		if time.Now().After(deadline) {
			_ = syscall.Kill(sshPid, syscall.SIGKILL)
			t.Fatalf("ssh child %d outlived featurecheck's interruption", sshPid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
