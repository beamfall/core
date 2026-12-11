//go:build unix

package playback

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// Tests for staged finalization, tail generations and the generation
// frontier (CORE-2640).

const unlatched = 1 << 30

// latchedStageSessions returns staged sessions whose publication limit is the
// returned value: -1 publishes nothing, unlatched publishes everything.
func latchedStageSessions(t *testing.T, transcoder *stagedTranscoder) (*Sessions, *atomic.Int64) {
	t.Helper()
	sessions := newStagedTestSessions(t, transcoder)
	limit := &atomic.Int64{}
	limit.Store(-1)
	sessions.stageLimit = func() int { return int(limit.Load()) }
	return sessions, limit
}

func waitStage(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

type tailState struct {
	exists, proc, tail, sourceEndKnown bool
}

func stageSessionState(sessions *Sessions, key SessionKey) tailState {
	sessions.mu.Lock()
	defer sessions.mu.Unlock()
	h := sessions.sessions[key]
	if h == nil {
		return tailState{}
	}
	return tailState{exists: true, proc: h.proc != nil, tail: h.tail != nil, sourceEndKnown: h.sourceEndKnown}
}

// awaitTail waits until key's encoder was reaped into a tail generation.
func awaitTailState(t *testing.T, sessions *Sessions, key SessionKey) {
	t.Helper()
	waitStage(t, "the reap into a tail", func() bool {
		st := stageSessionState(sessions, key)
		return !st.proc && st.tail
	})
}

type fetchResult struct {
	path string
	err  error
}

func fetchAsync(sessions *Sessions, key SessionKey, name string) <-chan fetchResult {
	out := make(chan fetchResult, 1)
	go func() {
		path, err := filePath720(sessions, key, name)
		out <- fetchResult{path, err}
	}()
	return out
}

func awaitFetch(t *testing.T, what string, ch <-chan fetchResult) fetchResult {
	t.Helper()
	select {
	case got := <-ch:
		return got
	case <-time.After(10 * time.Second):
		t.Fatalf("%s never returned", what)
		return fetchResult{}
	}
}

func assertPending(t *testing.T, what string, ch <-chan fetchResult) {
	t.Helper()
	select {
	case got := <-ch:
		t.Fatalf("%s returned early: %+v", what, got)
	case <-time.After(30 * time.Millisecond):
	}
}

// mediaThenEmpty lays media fragments before last and an empty one at last.
func mediaThenEmpty(last int) func(int) []byte {
	return func(n int) []byte {
		if n == last {
			return emptySegment()
		}
		return validTestFragment()
	}
}

func gatePath(t *testing.T) string {
	return filepath.Join(t.TempDir(), "exit")
}

func openGate(t *testing.T, gate string) {
	t.Helper()
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestNoSourceEndWhilePublicationLatched(t *testing.T) {
	t.Parallel()
	gate := gatePath(t)
	transcoder := &stagedTranscoder{exitChild: true, exitGate: gate, playlist: true, segmentsToLay: 3, fragment: mediaThenEmpty(2)}
	sessions, limit := latchedStageSessions(t, transcoder)
	key := SessionKey{SessionID: "session-default", MediaID: "media-alpha"}
	rungDir := rung720Dir(t, sessions, key)

	seg0 := fetchAsync(sessions, key, "720p/seg00000.m4s")
	waitStage(t, "the launch", func() bool { return len(transcoder.launchDirs()) == 1 })
	openGate(t, gate)
	awaitTailState(t, sessions, key)
	// The encoder ended its input cleanly, but no commit is public: the
	// generation is not finalized, so no source end is recorded.
	time.Sleep(20 * time.Millisecond)
	if st := stageSessionState(sessions, key); st.sourceEndKnown || !st.tail {
		t.Fatalf("while latched: %+v, want a tail and no source end", st)
	}
	if len(generationDirs(t, rungDir)) == 0 {
		t.Fatal("the tail's generation was removed before it settled")
	}
	assertPending(t, "seg0 fetch", seg0)

	limit.Store(unlatched)
	if got := awaitFetch(t, "seg0 fetch", seg0); got.err != nil {
		t.Fatalf("seg0: %v", got.err)
	}
	waitStage(t, "the finalized source end", func() bool { return stageSessionState(sessions, key).sourceEndKnown })
	if st := stageSessionState(sessions, key); st.tail {
		t.Fatalf("settled tail still recorded: %+v", st)
	}
	waitNoGenerationDirs(t, rungDir)
}

func TestSourceEndRequiresContiguousCurrentCommits(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		omitLastURI bool
		// stale lays segment 2 in the rung directory as an earlier run's
		// valid file, while this generation commits 0, 1 and 3 only.
		stale   bool
		wantEnd bool
	}{
		{name: "contiguous", wantEnd: true},
		{name: "final URI omitted", omitLastURI: true},
		{name: "older valid file at the name", stale: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gate := gatePath(t)
			transcoder := &stagedTranscoder{exitChild: true, exitGate: gate, playlist: true, omitLastURI: tc.omitLastURI,
				segmentsToLay: 4, fragment: mediaThenEmpty(3)}
			sessions := newStagedTestSessions(t, transcoder)
			key := SessionKey{SessionID: "session-default", MediaID: "media-alpha"}
			rungDir := rung720Dir(t, sessions, key)
			if tc.stale {
				if err := os.MkdirAll(rungDir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(rungDir, "seg00002.m4s"), validTestFragment(), 0o600); err != nil {
					t.Fatal(err)
				}
				// This generation never commits segment 2.
				sessions.stageBeforeCommit = func(n int) {
					if n == 2 {
						for _, dir := range transcoder.launchDirs() {
							_ = os.Remove(filepath.Join(dir, "seg00002.m4s"))
						}
					}
				}
			}

			if _, err := filePath720(sessions, key, "720p/seg00000.m4s"); err != nil {
				t.Fatalf("seg0: %v", err)
			}
			openGate(t, gate)
			waitStage(t, "the reap", func() bool {
				st := stageSessionState(sessions, key)
				return !st.proc && !st.tail
			})
			waitNoGenerationDirs(t, rungDir)
			// The reaper records any source end before the run's exit is
			// visible; the run's waiters read it from there.
			time.Sleep(20 * time.Millisecond)
			if got := stageSessionState(sessions, key).sourceEndKnown; got != tc.wantEnd {
				t.Fatalf("source end known = %v, want %v", got, tc.wantEnd)
			}
		})
	}
}

func TestTailServesWaiterAcrossReapAtCapacityOne(t *testing.T) {
	t.Parallel()
	gate := gatePath(t)
	transcoder := &stagedTranscoder{exitChild: true, exitGate: gate, playlist: true, segmentsToLay: 2}
	sessions, limit := latchedStageSessions(t, transcoder)
	sessions.SetTranscodeCap(1)
	first := SessionKey{SessionID: "first", MediaID: "media-alpha"}
	second := SessionKey{SessionID: "second", MediaID: "media-alpha"}
	firstDir := rung720Dir(t, sessions, first)

	fetch := fetchAsync(sessions, first, "720p/seg00000.m4s")
	waitStage(t, "the first launch", func() bool { return len(transcoder.launchDirs()) == 1 })
	assertPending(t, "first fetch", fetch)
	openGate(t, gate)
	awaitTailState(t, sessions, first)

	// The tail released its slot at reap, so the second session is admitted
	// while the first fetch is still waiting on the tail.
	other := fetchAsync(sessions, second, "720p/seg00000.m4s")
	waitStage(t, "the second session's launch", func() bool { return len(transcoder.launchDirs()) == 2 })
	assertPending(t, "first fetch", fetch)

	limit.Store(unlatched)
	got := awaitFetch(t, "first fetch", fetch)
	if got.err != nil {
		t.Fatalf("first fetch: %v", got.err)
	}
	if got.path != filepath.Join(firstDir, "seg00000.m4s") {
		t.Fatalf("first fetch path = %s", got.path)
	}
	assertFileBytes(t, got.path, validTestFragment())
	if got := awaitFetch(t, "second fetch", other); got.err != nil {
		t.Fatalf("second fetch: %v", got.err)
	}
	waitNoGenerationDirs(t, firstDir)
}

func TestTailPublishesOnlyNewlyEligibleSegments(t *testing.T) {
	t.Parallel()
	gate := gatePath(t)
	transcoder := &stagedTranscoder{exitChild: true, exitGate: gate, playlist: true, segmentsToLay: 3}
	sessions, limit := latchedStageSessions(t, transcoder)
	key := SessionKey{SessionID: "session-default", MediaID: "media-alpha"}
	rungDir := rung720Dir(t, sessions, key)

	seg0 := fetchAsync(sessions, key, "720p/seg00000.m4s")
	waitStage(t, "the launch", func() bool { return len(transcoder.launchDirs()) == 1 })
	openGate(t, gate)
	awaitTailState(t, sessions, key)

	public := func(n int) string { return filepath.Join(rungDir, fmt.Sprintf("seg%05d.m4s", n)) }
	exists := func(n int) bool { _, err := os.Stat(public(n)); return err == nil }
	for step, upTo := range []int{0, 1} {
		limit.Store(int64(upTo))
		waitStage(t, fmt.Sprintf("segment %d published", upTo), func() bool { return exists(upTo) })
		time.Sleep(20 * time.Millisecond)
		for n := upTo + 1; n < 3; n++ {
			if exists(n) {
				t.Fatalf("step %d: segment %d published past the limit %d", step, n, upTo)
			}
		}
		if !stageSessionState(sessions, key).tail {
			t.Fatalf("step %d: the tail settled with commits unpublished", step)
		}
	}
	if got := awaitFetch(t, "seg0 fetch", seg0); got.err != nil {
		t.Fatalf("seg0: %v", got.err)
	}
	limit.Store(unlatched)
	waitStage(t, "segment 2 published", func() bool { return exists(2) })
	waitStage(t, "the tail settled", func() bool { return !stageSessionState(sessions, key).tail })
	waitNoGenerationDirs(t, rungDir)
	for n := range 3 {
		assertFileBytes(t, public(n), validTestFragment())
	}
}

func TestTailEmptyFinalSegmentWaiterGetsSourceEndedAcrossReap(t *testing.T) {
	t.Parallel()
	gate := gatePath(t)
	transcoder := &stagedTranscoder{exitChild: true, exitGate: gate, playlist: true, segmentsToLay: 3, fragment: mediaThenEmpty(2)}
	sessions, limit := latchedStageSessions(t, transcoder)
	key := SessionKey{SessionID: "session-default", MediaID: "media-alpha"}
	rungDir := rung720Dir(t, sessions, key)

	seg0 := fetchAsync(sessions, key, "720p/seg00000.m4s")
	waitStage(t, "the launch", func() bool { return len(transcoder.launchDirs()) == 1 })
	seg2 := fetchAsync(sessions, key, "720p/seg00002.m4s")
	assertPending(t, "seg2 fetch", seg2)
	openGate(t, gate)
	awaitTailState(t, sessions, key)
	assertPending(t, "seg2 fetch", seg2)

	limit.Store(unlatched)
	if got := awaitFetch(t, "seg0 fetch", seg0); got.err != nil {
		t.Fatalf("seg0: %v", got.err)
	}
	if got := awaitFetch(t, "seg2 fetch", seg2); !errors.Is(got.err, ErrSourceEnded) {
		t.Fatalf("seg2 fetch = %+v, want ErrSourceEnded", got)
	}
	if starts := transcoder.launchStarts(); len(starts) != 1 {
		t.Fatalf("launches = %v, want the one run", starts)
	}
	waitNoGenerationDirs(t, rungDir)
	assertNoEntry(t, filepath.Join(rungDir, "seg00002.m4s"))
}

// TestSessionsPacingCommittedZeroByteFragmentReapsWithoutSourceEnd: a
// generation whose zero-byte seg00002 is refused serves nothing and reaps
// without a source end. The segments are laid last first so that the stage
// cannot drain seg00000 before it sees seg00002: laid in order, a poll
// between the two would rightly publish the valid seg00000.
func TestSessionsPacingCommittedZeroByteFragmentReapsWithoutSourceEnd(t *testing.T) {
	t.Parallel()
	gate := gatePath(t)
	transcoder := &stagedTranscoder{exitChild: true, exitGate: gate, playlist: true, segmentsToLay: 3, lastFirst: true,
		fragment: func(n int) []byte {
			if n == 2 {
				return []byte{}
			}
			return validTestFragment()
		}}
	sessions := newStagedTestSessions(t, transcoder)
	key := SessionKey{SessionID: "session-default", MediaID: "media-alpha"}
	rungDir := rung720Dir(t, sessions, key)

	if _, err := filePath720(sessions, key, "720p/seg00000.m4s"); err == nil {
		t.Fatal("served a segment from a generation whose fragment was refused")
	}
	openGate(t, gate)
	waitStage(t, "the reap", func() bool {
		st := stageSessionState(sessions, key)
		return !st.proc && !st.tail
	})
	waitNoGenerationDirs(t, rungDir)
	time.Sleep(20 * time.Millisecond)
	if stageSessionState(sessions, key).sourceEndKnown {
		t.Fatal("a refused zero-byte fragment recorded a source end")
	}
}

// TestReapCleanExitAfterRefusalIsNotEndOfInput covers an encoder that exits 0
// before the stage refuses its output: the exit is an output error, so the
// run neither tails nor records a source end.
func TestReapCleanExitAfterRefusalIsNotEndOfInput(t *testing.T) {
	t.Parallel()
	transcoder := &stagedTranscoder{exitChild: true, playlist: true, segmentsToLay: 3,
		fragment: func(int) []byte { return []byte("m4s") }}
	sessions := newStagedTestSessions(t, transcoder)
	// Hold the first commit until the child has exited and been waited for
	// (its pid is gone), so the refusal lands after a clean exit.
	sessions.stageBeforeCommit = func(int) {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if pids := transcoder.childPids(); len(pids) > 0 && syscall.Kill(pids[0], 0) != nil {
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
	}
	key := SessionKey{SessionID: "session-default", MediaID: "media-alpha"}
	rungDir := rung720Dir(t, sessions, key)

	_, err := filePath720(sessions, key, "720p/seg00000.m4s")
	if err == nil || errors.Is(err, ErrSourceEnded) {
		t.Fatalf("seg2 fetch = %v, want an output error", err)
	}
	waitStage(t, "the reap", func() bool {
		st := stageSessionState(sessions, key)
		return !st.proc && !st.tail
	})
	waitNoGenerationDirs(t, rungDir)
	time.Sleep(20 * time.Millisecond)
	if stageSessionState(sessions, key).sourceEndKnown {
		t.Fatal("a clean exit after a refusal recorded a source end")
	}
	sessions.mu.Lock()
	h := sessions.sessions[key]
	var outcome encoderExit
	if h != nil && h.run != nil {
		outcome = h.run.outcome
	}
	sessions.mu.Unlock()
	if outcome == exitEndOfInput || outcome == exitStopped {
		t.Fatalf("outcome = %v, want an output error", outcome)
	}
}

func TestSeekIgnoresSegmentsCachedByEarlierRuns(t *testing.T) {
	t.Parallel()
	transcoder := &stagedTranscoder{holdChild: true, segmentsToLay: 2}
	sessions := newStagedTestSessions(t, transcoder)
	key := SessionKey{SessionID: "session-default", MediaID: "media-alpha"}
	rungDir := rung720Dir(t, sessions, key)
	if err := os.MkdirAll(rungDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Earlier runs left segments 2..11 in the rung directory: contiguous with
	// what this run will publish, but none of this generation's commits.
	for n := 2; n <= 11; n++ {
		if err := os.WriteFile(filepath.Join(rungDir, fmt.Sprintf("seg%05d.m4s", n)), validTestFragment(), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := filePath720(sessions, key, "720p/seg00000.m4s"); err != nil {
		t.Fatalf("seg0: %v", err)
	}
	waitStage(t, "the generation frontier", func() bool {
		sessions.mu.Lock()
		defer sessions.mu.Unlock()
		h := sessions.sessions[key]
		return h != nil && h.run != nil && h.run.stage != nil && h.run.stage.snapshot().frontier == 1
	})
	if _, err := filePath720(sessions, key, "720p/seg00013.m4s"); err != nil {
		t.Fatalf("seg13: %v", err)
	}
	if starts := transcoder.launchStarts(); len(starts) != 2 || starts[1] != 13 {
		t.Fatalf("launch starts = %v, want a relaunch at 13: cached segments must not extend the frontier", starts)
	}
}
