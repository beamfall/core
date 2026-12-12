//go:build unix

package playback

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

// Pacing stress and descriptor tests for staged runs (CORE-2644). The
// descriptor tests are not parallel: they count the process's open
// descriptors, which another test running beside them would move.

// openDescriptors counts this process's open descriptors: /proc/self/fd on
// Linux, /dev/fd on macOS and the BSDs.
func openDescriptors(t *testing.T) int {
	t.Helper()
	dir := "/dev/fd"
	if runtime.GOOS == "linux" {
		dir = "/proc/self/fd"
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

// descriptorSlack is how many descriptors a staged session may hold beyond
// the baseline: the encoder's pipes, the stage watcher's directory handles
// and the runtime's own. One per cached file would exceed it.
const descriptorSlack = 12

// TestSessionsPacingFastProducerBlockedWatcher proves a producer that lays
// far more segments than the demand allows, while the stage watcher is
// blocked, publishes nothing past the limit once the watcher runs again:
// publication stops at playhead+leadSegments, the run pauses at its
// commits, and a later request inside them is served without a relaunch
// while publication stops at the raised limit.
func TestSessionsPacingFastProducerBlockedWatcher(t *testing.T) {
	t.Parallel()
	const laid = 30
	sessions, transcoder, key, rungDir := stagedPacingSessions(t, laid)
	// seg0 waits on the run while the watcher is held, and the test encoder
	// reports no progress: a stall timeout well past the hold keeps that
	// wait from reading as a stall.
	sessions.stallTimeout = time.Second
	held := make(chan struct{})
	release := make(chan struct{})
	var holdOnce sync.Once
	sessions.stageBeforeCommit = func(n int) {
		if n == 3 {
			holdOnce.Do(func() {
				close(held)
				<-release
			})
		}
	}
	released := false
	t.Cleanup(func() {
		if !released {
			close(release)
		}
	})

	// A watcher step publishes only after committing every fragment it
	// found, so the hold can also hold back seg0: request it beside the
	// hold.
	first := make(chan error, 1)
	go func() {
		_, err := filePath720(sessions, key, segment720(0))
		first <- err
	}()
	select {
	case <-held:
	case <-time.After(pacingBound):
		t.Fatal("the watcher never reached the held commit")
	}
	var run *encoderRun
	waitUntil(t, "the staged run to start", func() bool {
		run = pacedRun(sessions, key)
		return run != nil
	})
	pids := transcoder.childPids()
	if run.demand == nil || len(pids) != 1 {
		t.Fatalf("staged run %v, children %v: want one demand-paced run", run, pids)
	}
	// A stall-watch tick passes with the watcher blocked at seg3: seg3 is not
	// public and the run is not paused.
	time.Sleep(300 * time.Millisecond)
	assertNoEntry(t, filepath.Join(rungDir, "seg00003.m4s"))
	if run.paused.Load() {
		t.Fatal("a run whose commits are behind its limit paused")
	}

	released = true
	close(release)
	if err := <-first; err != nil {
		t.Fatalf("seg0: %v", err)
	}
	waitUntil(t, "pause at the commits once the watcher drains", func() bool {
		return run.paused.Load() && processStopped(t, pids[0])
	})
	if got := run.stage.snapshot().frontier; got != laid-1 {
		t.Fatalf("committed frontier = %d, want %d", got, laid-1)
	}
	if _, err := os.Stat(filepath.Join(rungDir, fmt.Sprintf("seg%05d.m4s", leadSegments))); err != nil {
		t.Fatalf("seg%d at the limit is not public: %v", leadSegments, err)
	}
	assertNoEntry(t, filepath.Join(rungDir, fmt.Sprintf("seg%05d.m4s", leadSegments+1)))

	// seg10 is committed but not public: the raised limit publishes through
	// seg18 and serves it. Waiting on the run resumes it, and pacing stops it
	// again at its commits, which are still past the new limit.
	if _, err := filePath720(sessions, key, segment720(10)); err != nil {
		t.Fatalf("seg10: %v", err)
	}
	waitUntil(t, "the raised limit published", func() bool {
		_, err := os.Stat(filepath.Join(rungDir, fmt.Sprintf("seg%05d.m4s", 10+leadSegments)))
		return err == nil
	})
	assertNoEntry(t, filepath.Join(rungDir, fmt.Sprintf("seg%05d.m4s", 10+leadSegments+1)))
	waitUntil(t, "pause again at the raised limit", func() bool {
		return run.paused.Load() && processStopped(t, pids[0])
	})
	assertNoEntry(t, filepath.Join(rungDir, fmt.Sprintf("seg%05d.m4s", 10+leadSegments+1)))
	if starts := transcoder.launchStarts(); len(starts) != 1 {
		t.Fatalf("launches = %v, want the one paced run", starts)
	}
}

// TestSessionsPacingDescriptorsBoundedWhilePending proves a request pending
// on a staged run's next commit holds no descriptor per cached file while it
// waits, and that its fetch completes once the encoder commits. It runs on
// Linux and macOS alike.
func TestSessionsPacingDescriptorsBoundedWhilePending(t *testing.T) {
	sessions, transcoder, key, _ := stagedPacingSessions(t, 20)
	sessions.stallTimeout = 2 * time.Second
	for n := 0; n <= 12; n++ {
		if _, err := filePath720(sessions, key, segment720(n)); err != nil {
			t.Fatalf("seg%d: %v", n, err)
		}
	}
	run := pacedRun(sessions, key)
	baseline := openDescriptors(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pending := make(chan error, 1)
	go func() {
		_, err := sessions.FilePath(ctx, key, fakeSourcePath, 120, 1280, 720, false, segment720(21))
		pending <- err
	}()
	waitUntil(t, "the request waits on the run", func() bool { return run.waiting.Load() == 1 })
	deadline := time.NewTimer(200 * time.Millisecond)
	defer deadline.Stop()
	sample := time.NewTicker(10 * time.Millisecond)
	defer sample.Stop()
sampling:
	for {
		select {
		case err := <-pending:
			t.Fatalf("a request for an uncommitted segment returned: %v", err)
		case <-sample.C:
			if used := openDescriptors(t) - baseline; used > descriptorSlack {
				t.Fatalf("the pending request holds %d extra descriptors", used)
			}
		case <-deadline.C:
			break sampling
		}
	}
	stageDir := transcoder.launchDirs()[0]
	for n := 20; n <= 21; n++ {
		if err := writeCommitted(stageDir, fmt.Sprintf("seg%05d.m4s", n), validTestFragment()); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case err := <-pending:
		if err != nil {
			t.Fatalf("the pending request failed after the commit: %v", err)
		}
	case <-time.After(pacingBound):
		t.Fatal("the pending request did not finish after the commit")
	}
	if starts := transcoder.launchStarts(); len(starts) != 1 {
		t.Fatalf("launches = %v, want the one paced run", starts)
	}
}

// TestSessionsPacingKeepsDarwinDescriptorsBounded proves paced playback
// through a staged run on macOS, where the watcher's kqueue use would pin a
// descriptor per watched file, keeps the process's descriptors bounded and
// that Close returns every one.
func TestSessionsPacingKeepsDarwinDescriptorsBounded(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("covers macOS kqueue descriptor usage")
	}
	baseline := openDescriptors(t)
	sessions, transcoder, key, _ := stagedPacingSessions(t, 30)
	for n := 0; n <= 29; n++ {
		if _, err := filePath720(sessions, key, segment720(n)); err != nil {
			t.Fatalf("seg%d: %v", n, err)
		}
		if used := openDescriptors(t) - baseline; used > descriptorSlack {
			t.Fatalf("request %d left %d extra descriptors", n, used)
		}
	}
	if starts := transcoder.launchStarts(); len(starts) != 1 {
		t.Fatalf("launches = %v, want the one paced run", starts)
	}
	sessions.Close()
	if used := openDescriptors(t) - baseline; used > 0 {
		t.Fatalf("Close left %d extra descriptors", used)
	}
}
