//go:build unix

package playback

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
)

// manualStage is a staged generation whose watcher polls only when the test
// ticks it, attached to a real child process the budget can kill.
type manualStage struct {
	*encoderStage
	rungDir string
	proc    *ffmpeg.HLSProcess
	ticks   chan time.Time
	stepped chan struct{}
}

func newManualStage(t *testing.T) *manualStage {
	t.Helper()
	rungDir := t.TempDir()
	root, err := os.OpenRoot(rungDir)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := newStagePublisher(root, 1)
	if err != nil {
		t.Fatal(err)
	}
	m := &manualStage{
		rungDir: rungDir,
		ticks:   make(chan time.Time),
		stepped: make(chan struct{}),
	}
	m.encoderStage = &encoderStage{
		root:    root,
		pub:     pub,
		dir:     filepath.Join(rungDir, pub.stage),
		poll:    time.Hour,
		stop:    make(chan struct{}),
		done:    make(chan struct{}),
		ticks:   m.ticks,
		stepped: func() { m.stepped <- struct{}{} },
	}
	proc, err := ffmpeg.StartHLSCommand(exec.CommandContext(t.Context(), "sleep", "60"))
	if err != nil {
		t.Fatal(err)
	}
	m.proc = proc
	m.attach(proc)
	go m.watch()
	t.Cleanup(func() {
		m.discard.Store(true)
		if err := m.finish(); err != nil {
			t.Error(err)
		}
		proc.Kill()
		_ = proc.Wait()
	})
	return m
}

// poll runs exactly one watcher poll and returns once it has finished.
func (m *manualStage) poll() {
	m.ticks <- time.Time{}
	<-m.stepped
}

// sparse creates name (relative to the rung directory) with a size of n bytes
// and no allocated blocks.
func (m *manualStage) sparse(t *testing.T, name string, n int64) {
	t.Helper()
	f, err := os.Create(filepath.Join(m.rungDir, name)) // #nosec G304 -- beneath the test's temp dir.
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(f.Truncate(n), f.Close()); err != nil {
		t.Fatal(err)
	}
}

func (m *manualStage) write(t *testing.T, name string, data []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(m.rungDir, name), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// assertKilled proves the budget killed the run: the child died of a signal,
// the generation is refused, and its stage and verify directories are gone.
func (m *manualStage) assertKilled(t *testing.T) {
	t.Helper()
	if err := m.proc.Wait(); err == nil {
		t.Fatal("encoder exited cleanly; want it killed by the staging budget")
	}
	if !m.refused() {
		t.Fatal("generation not refused after exceeding the staging budget")
	}
	for _, dir := range []string{m.pub.stage, m.pub.verify} {
		if _, err := os.Lstat(filepath.Join(m.rungDir, dir)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%s still present after the budget kill: %v", dir, err)
		}
	}
}

func (m *manualStage) assertAlive(t *testing.T) {
	t.Helper()
	if m.refused() || !m.proc.Running() {
		t.Fatalf("run killed under the staging budget: refused %v running %v", m.refused(), m.proc.Running())
	}
}

const mib = 1 << 20

// TestStagedBudgetPollFailsBeforePublication preloads a stage under the
// budget, including a committed playable fragment and the init segment, then
// lets one temp file grow past the total. The next poll kills the run before
// it publishes anything.
func TestStagedBudgetPollFailsBeforePublication(t *testing.T) {
	t.Parallel()
	m := newManualStage(t)
	stage := m.pub.stage
	m.write(t, filepath.Join(stage, initSegmentName), testInitSegment())
	m.write(t, filepath.Join(stage, stagedSegmentName(0)), validTestFragment())
	m.sparse(t, filepath.Join(stage, "live.m3u8"), 100*mib)
	tmp := filepath.Join(stage, stagedSegmentName(1)+".tmp")
	m.sparse(t, tmp, 300*mib)

	// The temp file crosses the budget before the watcher ever polls.
	if err := os.Truncate(filepath.Join(m.rungDir, tmp), maxStagedBytes); err != nil {
		t.Fatal(err)
	}
	m.poll()

	m.assertKilled(t)
	for _, name := range []string{initSegmentName, stagedSegmentName(0)} {
		if _, err := os.Lstat(filepath.Join(m.rungDir, name)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%s published by the poll that exceeded the budget: %v", name, err)
		}
	}
	if _, ok := m.pub.commit(0); ok {
		t.Fatal("segment 0 committed by the poll that exceeded the budget")
	}
}

// TestStagedBudgetCountsVerifyAndStageTogether keeps each directory under the
// budget on its own and proves the poll kills the run once their sum is over.
func TestStagedBudgetCountsVerifyAndStageTogether(t *testing.T) {
	t.Parallel()
	m := newManualStage(t)
	m.sparse(t, filepath.Join(m.pub.stage, stagedSegmentName(10)+".tmp"), 300*mib)
	m.poll()
	m.assertAlive(t)

	// A retained over-limit fragment in the verify directory: still under the
	// budget alone, over it with the stage.
	m.sparse(t, filepath.Join(m.pub.verify, stagedSegmentName(9)), 300*mib)
	if staged, err := m.pub.unpublishedBytes(); err != nil || staged != 600*mib {
		t.Fatalf("unpublishedBytes = %d, %v; want %d", staged, err, 600*mib)
	}
	m.poll()
	m.assertKilled(t)
}

// TestStagedBudgetCountsNestedFilesNotSymlinkTargets pins what the budget
// walks: files in subdirectories the encoder creates count, and a symlink
// counts as itself, never as its target.
func TestStagedBudgetCountsNestedFilesNotSymlinkTargets(t *testing.T) {
	t.Parallel()
	m := newManualStage(t)
	outside := filepath.Join(t.TempDir(), "big")
	if err := os.WriteFile(outside, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(outside, 600*mib); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(m.rungDir, m.pub.stage, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(m.rungDir, m.pub.stage, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	m.sparse(t, filepath.Join(m.pub.stage, "nested", "part"), 200*mib)
	if staged, err := m.pub.unpublishedBytes(); err != nil || staged != 200*mib {
		t.Fatalf("unpublishedBytes = %d, %v; want %d", staged, err, 200*mib)
	}
	m.poll()
	m.assertAlive(t)

	m.sparse(t, filepath.Join(m.pub.stage, "nested", "more"), 400*mib)
	m.poll()
	m.assertKilled(t)
}

// TestStagedLaunchLowersPerFileLimit pins the per-run RLIMIT_FSIZE request: a
// staged launch asks for stagedFileSizeLimit, a direct one keeps the default.
func TestStagedLaunchLowersPerFileLimit(t *testing.T) {
	t.Parallel()
	for _, staged := range []bool{true, false} {
		transcoder := &stagedTranscoder{}
		sessions := newStagedTestSessions(t, transcoder)
		sessions.stageSupported = func() bool { return staged }
		key := SessionKey{SessionID: "session-limit", MediaID: "media-alpha"}
		if _, err := filePath720(sessions, key, "720p/seg00000.m4s"); err != nil {
			t.Fatalf("staged=%v seg0: %v", staged, err)
		}
		transcoder.mu.Lock()
		renditions := append([]ffmpeg.Rendition(nil), transcoder.renditions...)
		transcoder.mu.Unlock()
		want := uint64(0)
		if staged {
			want = stagedFileSizeLimit
		}
		if len(renditions) != 1 || renditions[0].FileSizeLimit() != want {
			t.Fatalf("staged=%v launch renditions %d, limit %d; want one with %d", staged, len(renditions), renditions[0].FileSizeLimit(), want)
		}
	}
}
