//go:build unix

package playback

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// Tests for demand pacing of staged runs (CORE-2643): a staged run publishes
// up to its demand limit, pauses once its commits reach it, and resumes when a
// request raises the limit past them.

// stagedPacingSessions is a staged session whose encoder lays segments
// 0..laid-1 at launch and then idles, with a stall watch fast enough that
// pacing acts within pacingBound.
func stagedPacingSessions(t *testing.T, laid int) (*Sessions, *stagedTranscoder, SessionKey, string) {
	t.Helper()
	transcoder := &stagedTranscoder{holdChild: true, progressChild: true, segmentsToLay: laid}
	sessions := newStagedTestSessions(t, transcoder)
	sessions.stallTimeout = 100 * time.Millisecond
	sessions.waitWindow = 5 * time.Second
	key := SessionKey{SessionID: "session-staged-pace", MediaID: "media-staged-pace"}
	return sessions, transcoder, key, rung720Dir(t, sessions, key)
}

func segment720(n int) string { return fmt.Sprintf("720p/seg%05d.m4s", n) }

// pauseStaged requests seg0 and waits until pacing stops the encoder.
func pauseStaged(t *testing.T, sessions *Sessions, transcoder *stagedTranscoder, key SessionKey) (*encoderRun, int) {
	t.Helper()
	if _, err := filePath720(sessions, key, segment720(0)); err != nil {
		t.Fatalf("seg0: %v", err)
	}
	pids := transcoder.childPids()
	if len(pids) != 1 {
		t.Fatalf("encoder children = %v, want one", pids)
	}
	run := pacedRun(sessions, key)
	if run == nil || run.demand == nil {
		t.Fatal("the staged run carries no demand")
	}
	waitUntil(t, "pause at the demand limit", func() bool {
		return run.paused.Load() && processStopped(t, pids[0])
	})
	return run, pids[0]
}

// TestStagedRunPausesAtDemandLimitAndResumesOnRaise proves a staged run
// publishes only through playhead+leadSegments, pauses once its commits reach
// that limit while keeping its process and transcode slot, stays paused while
// a raised limit is still within its commits, and resumes the same process
// when a request raises the limit past them.
func TestStagedRunPausesAtDemandLimitAndResumesOnRaise(t *testing.T) {
	t.Parallel()
	laid := leadSegments + 4 // seg0..seg11
	sessions, transcoder, key, rungDir := stagedPacingSessions(t, laid)
	run, pid := pauseStaged(t, sessions, transcoder, key)

	if used, _ := sessions.TranscodeLoad(); used != 1 {
		t.Fatalf("paused staged session holds %d transcode slots, want 1", used)
	}
	if _, err := os.Stat(filepath.Join(rungDir, fmt.Sprintf("seg%05d.m4s", leadSegments))); err != nil {
		t.Fatalf("seg%d at the limit is not public: %v", leadSegments, err)
	}
	assertNoEntry(t, filepath.Join(rungDir, fmt.Sprintf("seg%05d.m4s", leadSegments+1)))

	// seg3 raises the limit to 11, the last laid segment: the commits past
	// the old limit publish, and the run stays paused at the new one.
	if _, err := filePath720(sessions, key, segment720(3)); err != nil {
		t.Fatalf("seg3: %v", err)
	}
	waitUntil(t, "the raised limit published", func() bool {
		_, err := os.Stat(filepath.Join(rungDir, fmt.Sprintf("seg%05d.m4s", laid-1)))
		return err == nil
	})
	if !run.paused.Load() || !processStopped(t, pid) {
		t.Fatal("a limit still within the run's commits resumed it")
	}

	// seg5 raises the limit past the commits: the same process resumes.
	if _, err := filePath720(sessions, key, segment720(5)); err != nil {
		t.Fatalf("seg5: %v", err)
	}
	if run.paused.Load() || processStopped(t, pid) {
		t.Fatal("a limit past the run's commits left it paused")
	}
	if starts := transcoder.launchStarts(); len(starts) != 1 {
		t.Fatalf("launches = %v, want the one paced run", starts)
	}
	if got := pacedRun(sessions, key); got != run {
		t.Fatal("resuming replaced the run")
	}
}

// TestStagedPausedRunReapsOnTerminate proves a staged run paused at its
// demand limit is reaped and its transcode slot released when its session
// is terminated.
func TestStagedPausedRunReapsOnTerminate(t *testing.T) {
	t.Parallel()
	sessions, transcoder, key, _ := stagedPacingSessions(t, leadSegments+4)
	_, pid := pauseStaged(t, sessions, transcoder, key)

	if stopped := sessions.TerminateSession(key.SessionID); stopped != 1 {
		t.Fatalf("TerminateSession stopped %d sessions, want 1", stopped)
	}
	waitUntil(t, "paused staged encoder reaped", func() bool { return processGone(pid) })
	waitUntil(t, "transcode slot released", func() bool {
		used, _ := sessions.TranscodeLoad()
		return used == 0
	})
}

// TestCachedRungHitMovesLivePlayhead proves a viewer served from a cached
// rendition on the live run's segment grid moves that run's playhead, so the
// live run keeps its lead on the viewer instead of stalling at its old limit.
func TestCachedRungHitMovesLivePlayhead(t *testing.T) {
	t.Parallel()
	sessions, transcoder, key, rungDir := stagedPacingSessions(t, leadSegments+4)
	run, pid := pauseStaged(t, sessions, transcoder, key)

	cached := filepath.Join(filepath.Dir(rungDir), "480p")
	if err := os.MkdirAll(cached, 0o750); err != nil {
		t.Fatal(err)
	}
	writeArtifact(t, cached, initSegmentName, testInitSegment())
	writeArtifact(t, cached, "seg00006.m4s", validTestFragment())
	if _, err := filePath720(sessions, key, "480p/seg00006.m4s"); err != nil {
		t.Fatalf("cached 480p seg6: %v", err)
	}
	if got := run.demand.limit(); got != 6+leadSegments {
		t.Fatalf("live demand limit = %d after the cached hit, want %d", got, 6+leadSegments)
	}
	waitUntil(t, "the live run resumed past its commits", func() bool {
		return !run.paused.Load() && !processStopped(t, pid)
	})
	if starts := transcoder.launchStarts(); len(starts) != 1 {
		t.Fatalf("launches = %v, want the one paced run", starts)
	}
}

// TestStagedDeletedSegmentBehindRunRestartsAtIt proves a segment a live staged
// run already published, then deleted from the rung directory, is produced
// again by one launch at that segment at once, rather than leaving the fetch
// waiting on a run that never writes it again until the stall timeout
// (CORE-2646).
func TestStagedDeletedSegmentBehindRunRestartsAtIt(t *testing.T) {
	t.Parallel()
	sessions, transcoder, key, rungDir := stagedPacingSessions(t, leadSegments+4)
	// A stall timeout past the fetch deadline: only a fetch that does not
	// wait on the passed run completes in time.
	sessions.stallTimeout = 2 * time.Second
	pauseStaged(t, sessions, transcoder, key)

	deleted := filepath.Join(rungDir, "seg00004.m4s")
	if err := os.Remove(deleted); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	got, err := sessions.FilePath(ctx, key, fakeSourcePath, 120, 1280, 720, false, segment720(4))
	if err != nil || got != deleted || !fileReady(got) {
		t.Fatalf("deleted segment = %q, %v; want it produced again at %s", got, err, deleted)
	}
	if starts := transcoder.launchStarts(); !slices.Equal(starts, []int{0, 4}) {
		t.Fatalf("launches = %v, want the paced run and one at the deleted segment", starts)
	}
}

// TestStagedPausedRunServesDeletedInitWithoutResuming proves an init.mp4
// deleted behind a paused staged run is republished from the generation's
// copy without resuming or restarting the encoder.
func TestStagedPausedRunServesDeletedInitWithoutResuming(t *testing.T) {
	t.Parallel()
	sessions, transcoder, key, rungDir := stagedPacingSessions(t, leadSegments+4)
	run, pid := pauseStaged(t, sessions, transcoder, key)

	if err := os.Remove(filepath.Join(rungDir, initSegmentName)); err != nil {
		t.Fatal(err)
	}
	path, err := filePath720(sessions, key, "720p/"+initSegmentName)
	if err != nil {
		t.Fatalf("init: %v", err)
	}
	assertFileBytes(t, path, testInitSegment())
	if !run.paused.Load() || !processStopped(t, pid) {
		t.Fatal("serving the restored init resumed the paused run")
	}
	if starts := transcoder.launchStarts(); len(starts) != 1 {
		t.Fatalf("launches = %v, want the one paced run", starts)
	}
}
