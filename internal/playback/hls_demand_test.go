//go:build unix

package playback

import (
	"context"
	"path/filepath"
	"testing"
)

// Tests for per-request segment demand (CORE-2641). The stage limit is not
// wired to demand until L7a, so they read stageDemand.limit directly.

// demandFixture is a staged session whose run started at segment 0 and has
// seg00000.m4s public, with the session's frontier raised so a request for
// a far segment is served by that run instead of replacing it.
type demandFixture struct {
	sessions *Sessions
	key      SessionKey
	rungDir  string
}

func newDemandFixture(t *testing.T) *demandFixture {
	t.Helper()
	transcoder := &stagedTranscoder{holdChild: true, segmentsToLay: 1}
	sessions := newStagedTestSessions(t, transcoder)
	key := SessionKey{SessionID: "session-default", MediaID: "media-alpha"}
	rungDir := rung720Dir(t, sessions, key)
	if _, err := filePath720(sessions, key, "720p/seg00000.m4s"); err != nil {
		t.Fatal(err)
	}
	sessions.mu.Lock()
	sessions.sessions[key].frontier = 20
	sessions.mu.Unlock()
	return &demandFixture{sessions: sessions, key: key, rungDir: rungDir}
}

func (f *demandFixture) stage(t *testing.T) *encoderStage {
	t.Helper()
	f.sessions.mu.Lock()
	defer f.sessions.mu.Unlock()
	run := f.sessions.sessions[f.key].run
	if run == nil || run.stage == nil {
		t.Fatal("the session has no staged run")
	}
	return run.stage
}

func (f *demandFixture) fetch(ctx context.Context, name string) <-chan fetchResult {
	out := make(chan fetchResult, 1)
	go func() {
		path, err := f.sessions.FilePath(ctx, f.key, fakeSourcePath, 120, 1280, 720, false, name)
		out <- fetchResult{path, err}
	}()
	return out
}

func (d *stageDemand) registered() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.served)
}

func (f *demandFixture) awaitRegistered(t *testing.T, want int) {
	t.Helper()
	stage := f.stage(t)
	waitStage(t, "the registered requests", func() bool { return stage.demand.registered() == want })
}

func (f *demandFixture) assertLimit(t *testing.T, want int) {
	t.Helper()
	if got := f.stage(t).demand.limit(); got != want {
		t.Fatalf("demand limit = %d, want %d", got, want)
	}
}

func TestSessionsCancelOneOfTwoIdenticalRequests(t *testing.T) {
	t.Parallel()
	f := newDemandFixture(t)
	ctxA, cancelA := context.WithCancel(context.Background())
	ctxB, cancelB := context.WithCancel(context.Background())
	defer cancelA()
	defer cancelB()
	a := f.fetch(ctxA, "720p/seg00023.m4s")
	b := f.fetch(ctxB, "720p/seg00023.m4s")
	f.awaitRegistered(t, 2)
	// A cached rewind moves the playhead back, so only registered requests
	// keep the limit up.
	if _, err := filePath720(f.sessions, f.key, "720p/seg00000.m4s"); err != nil {
		t.Fatal(err)
	}
	f.assertLimit(t, 23)

	cancelA()
	awaitFetch(t, "the cancelled request", a)
	f.awaitRegistered(t, 1)
	f.assertLimit(t, 23)
	assertPending(t, "the surviving request", b)

	cancelB()
	awaitFetch(t, "the second cancelled request", b)
	f.awaitRegistered(t, 0)
	f.assertLimit(t, leadSegments)
}

func TestSessionsRewindPreservesPendingFetch(t *testing.T) {
	t.Parallel()
	f := newDemandFixture(t)
	pending := f.fetch(context.Background(), "720p/seg00023.m4s")
	f.awaitRegistered(t, 1)
	f.assertLimit(t, 23+leadSegments)

	// A rewind to a cached segment makes it the playhead; the pending
	// request's segment stays within the limit.
	if _, err := filePath720(f.sessions, f.key, "720p/seg00000.m4s"); err != nil {
		t.Fatal(err)
	}
	f.assertLimit(t, 23)
	assertPending(t, "the pending fetch", pending)

	// The encoder writes it: the original fetch is served.
	if err := writeCommitted(f.rungDir, "seg00023.m4s", validTestFragment()); err != nil {
		t.Fatal(err)
	}
	got := awaitFetch(t, "the pending fetch", pending)
	if got.err != nil || filepath.Base(got.path) != "seg00023.m4s" {
		t.Fatalf("pending fetch = %+v", got)
	}
	f.awaitRegistered(t, 0)
	// The playhead stays at the rewind: nothing registered holds the limit up.
	f.assertLimit(t, leadSegments)
}

// TestSessionsRewindPreservesPrimedAACTail checks the range a merged playlist
// segment registers: its tail encoder segment stays within the limit after
// the playhead rewinds, though the request is still on an earlier part.
func TestSessionsRewindPreservesPrimedAACTail(t *testing.T) {
	t.Parallel()
	f := newDemandFixture(t)
	stage := f.stage(t)
	merged := newSegmentDemand(21, 40)
	defer merged.release()
	merged.attach(stage)
	f.assertLimit(t, 40)

	if _, err := filePath720(f.sessions, f.key, "720p/seg00000.m4s"); err != nil {
		t.Fatal(err)
	}
	f.assertLimit(t, 40)
	merged.release()
	f.assertLimit(t, leadSegments)
}

// TestSessionsDemandFollowsServingGeneration checks that a pending request
// counts toward the generation that serves it and moves to the replacement
// run, which still writes its segment, when a seek replaces the run.
func TestSessionsDemandFollowsServingGeneration(t *testing.T) {
	t.Parallel()
	f := newDemandFixture(t)
	first := f.stage(t)
	pending := f.fetch(context.Background(), "720p/seg00023.m4s")
	f.awaitRegistered(t, 1)

	// A seek past what the frontier covers replaces the run at segment 21,
	// before the pending segment.
	f.sessions.mu.Lock()
	f.sessions.sessions[f.key].frontier = 0
	f.sessions.mu.Unlock()
	if _, err := filePath720(f.sessions, f.key, "720p/seg00021.m4s"); err != nil {
		t.Fatal(err)
	}
	second := f.stage(t)
	if second == first {
		t.Fatal("the seek did not replace the run")
	}
	waitStage(t, "the pending request to move to the new generation", func() bool {
		return first.demand.registered() == 0 && second.demand.registered() == 1
	})
	if err := writeCommitted(f.rungDir, "seg00023.m4s", validTestFragment()); err != nil {
		t.Fatal(err)
	}
	if got := awaitFetch(t, "the pending fetch", pending); got.err != nil {
		t.Fatal(got.err)
	}
	waitStage(t, "the served request to release", func() bool { return second.demand.registered() == 0 })
}
