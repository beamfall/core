//go:build unix

package playback

import (
	"context"
	"fmt"
	"math"
	"os/exec"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
)

// paceClock is a manually advanced Sessions clock for CORE-0023's pace tests.
type paceClock struct {
	mu sync.Mutex
	t  time.Time
}

func newPaceClock() *paceClock { return &paceClock{t: time.Unix(1_800_000_000, 0)} }

func (c *paceClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *paceClock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// paceTestRungs is a two-rung uniform-grid ladder, best first.
var paceTestRungs = []Rung{{ID: "1080p", Height: 1080}, {ID: "720p", Height: 720}}

// paceSession is a published session whose run encodes rungID from segment 0,
// with no process behind it, on clock.
func paceSession(t *testing.T, clock *paceClock, rungID string) (*Sessions, *hlsSession, *encoderRun, Rung) {
	t.Helper()
	s := &Sessions{sessions: make(map[SessionKey]*hlsSession), now: clock.now}
	session := newSessionReservation(SessionKey{SessionID: "pace", MediaID: "pace-media"})
	run := &encoderRun{session: session, proc: &ffmpeg.HLSProcess{}, reaped: make(chan struct{})}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.transitionLocked(session, publishSession{}).accepted {
		t.Fatal("could not publish the session")
	}
	session.rungs = paceTestRungs
	rung, ok := session.rung(rungID)
	if !ok {
		t.Fatalf("no rung %q", rungID)
	}
	session.run, session.proc = run, run.proc
	session.currentRung, session.baseSegment, session.frontier = rung.ID, 0, -1
	session.durationSeconds = 3600
	return s, session, run, rung
}

// produce advances run's frontier by count segments over elapsed clock time.
func produce(s *Sessions, session *hlsSession, run *encoderRun, clock *paceClock, elapsed time.Duration, count int) {
	clock.advance(elapsed)
	s.mu.Lock()
	s.advanceFrontierLocked(session, run, session.currentRung, session.baseSegment, session.frontier+count)
	s.mu.Unlock()
}

// perSegment is the wall time one segment takes at perSec segments/s.
func perSegment(perSec float64) time.Duration {
	return time.Duration(float64(time.Second) / perSec)
}

// TestSeekLookaheadFollowsEncoderETA proves CORE-0023's decision on a fake
// clock: once a run has a realtime-factor sample, a request 10 segments past
// the frontier waits for a run making 4 segments/s (16x realtime, 2.5s ETA)
// and restarts for one making 0.5 segments/s (2x, 20s ETA). Before any
// sample, and when the only interval spans a pause, the fixed rule decides.
func TestSeekLookaheadFollowsEncoderETA(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		perSec   float64
		wantWait bool
	}{
		{"fast encoder waits", 4, true},
		{"slow encoder restarts", 0.5, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clock := newPaceClock()
			s, session, run, rung := paceSession(t, clock, "720p")
			// The first advance only anchors: warm-up is not production.
			produce(s, session, run, clock, 3*time.Second, 4)
			s.mu.Lock()
			if run.pace.factor != 0 {
				t.Fatalf("factor after the first advance = %v, want no sample", run.pace.factor)
			}
			s.mu.Unlock()
			for range 3 {
				produce(s, session, run, clock, 4*perSegment(tc.perSec), 4)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			want := tc.perSec * segmentSeconds
			if math.Abs(run.pace.factor-want) > 1e-9 {
				t.Fatalf("realtime factor = %v, want %v", run.pace.factor, want)
			}
			if !session.withinSeekLookaheadLocked(rung, 0, session.frontier+seekLookaheadSegments) {
				t.Fatal("a request inside the 3-segment floor restarted")
			}
			ahead := session.frontier + 10
			eta, ok := session.seekETALocked(rung, 0, ahead)
			if wantETA := time.Duration(10 / tc.perSec * float64(time.Second)); !ok || eta != wantETA {
				t.Fatalf("eta = %v, %v; want %v", eta, ok, wantETA)
			}
			if got := session.withinSeekLookaheadLocked(rung, 0, ahead); got != tc.wantWait {
				t.Fatalf("request 10 segments ahead at %v segments/s: wait = %v, want %v", tc.perSec, got, tc.wantWait)
			}
		})
	}

	t.Run("no sample keeps the fixed floor", func(t *testing.T) {
		clock := newPaceClock()
		s, session, run, rung := paceSession(t, clock, "720p")
		produce(s, session, run, clock, time.Second, 4)
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, ok := session.seekETALocked(rung, 0, session.frontier+10); ok {
			t.Fatal("a run with no sample reported an ETA")
		}
		if !session.withinSeekLookaheadLocked(rung, 0, session.frontier+seekLookaheadSegments) ||
			session.withinSeekLookaheadLocked(rung, 0, session.frontier+seekLookaheadSegments+1) {
			t.Fatal("a run with no sample did not keep the 3-segment rule")
		}
	})

	t.Run("an interval spanning a pause is not sampled", func(t *testing.T) {
		clock := newPaceClock()
		s, session, run, rung := paceSession(t, clock, "720p")
		produce(s, session, run, clock, time.Second, 4)
		run.resumedAt.Store(1) // a pause and resume since the anchor
		produce(s, session, run, clock, 30*time.Second, 4)
		s.mu.Lock()
		if run.pace.factor != 0 || session.withinSeekLookaheadLocked(rung, 0, session.frontier+10) {
			s.mu.Unlock()
			t.Fatalf("paused interval sampled: factor = %v", run.pace.factor)
		}
		s.mu.Unlock()
		produce(s, session, run, clock, time.Second, 4)
		s.mu.Lock()
		defer s.mu.Unlock()
		if run.pace.factor != 16 || !session.withinSeekLookaheadLocked(rung, 0, session.frontier+10) {
			t.Fatalf("factor after resume = %v, want 16 from the resumed interval alone", run.pace.factor)
		}
	})

	t.Run("a no-time interval keeps its progress", func(t *testing.T) {
		clock := newPaceClock()
		s, session, run, _ := paceSession(t, clock, "720p")
		produce(s, session, run, clock, time.Second, 4)
		produce(s, session, run, clock, 0, 2)
		produce(s, session, run, clock, time.Second, 2)
		s.mu.Lock()
		defer s.mu.Unlock()
		if run.pace.factor != 16 {
			t.Fatalf("factor = %v, want 16 over the whole second", run.pace.factor)
		}
	})
}

// TestPaceDecisionWarrantsLowerRung proves CORE-0023's rung decision: a run
// below realtimeHeadroom on a video rung warrants the next lower rung, once
// per run, while a run at headroom, the lowest rung, and a run with no sample
// warrant nothing.
func TestPaceDecisionWarrantsLowerRung(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		rung   string
		perSec float64 // 0 = no sample
		want   string  // "" = no lower rung warranted
	}{
		{"below realtime on 1080p falls to 720p", "1080p", 0.2, "720p"},
		{"at headroom keeps the rung", "1080p", realtimeHeadroom * 1.01 / segmentSeconds, ""},
		{"the lowest rung has nowhere to fall", "720p", 0.2, ""},
		{"no sample decides nothing", "1080p", 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clock := newPaceClock()
			s, session, run, _ := paceSession(t, clock, tc.rung)
			produce(s, session, run, clock, time.Second, 1)
			if tc.perSec > 0 {
				produce(s, session, run, clock, 4*perSegment(tc.perSec), 4)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			d := session.paceDecisionLocked(tc.rung)
			if d.lower != (tc.want != "") || d.hintRung != tc.want {
				t.Fatalf("decision = %+v, want hint %q", d, tc.want)
			}
			first, second := session.notePaceLocked(tc.rung), session.notePaceLocked(tc.rung)
			if first.hintRung != tc.want || second.lower {
				t.Fatalf("notes = %+v then %+v, want %q once", first, second, tc.want)
			}
		})
	}
}

// paceEncoder stands in for an ffmpeg whose output time keeps advancing, so
// the stall watcher never kills it while a request waits.
func paceEncoder() []string {
	return []string{"sh", "-c", `i=1; while :; do printf 'out_time_us=%d000000\nprogress=continue\n' "$i"; i=$((i+1)); sleep 0.02; done`, "sh", "-progress", "pipe:1"}
}

func paceWriteSegments(t *testing.T, dir string, from, to int) {
	t.Helper()
	for seg := from; seg <= to; seg++ {
		writeArtifact(t, dir, fmt.Sprintf("seg%05d.m4s", seg), mediaSegment())
	}
}

func paceWaitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	const bound = 3 * time.Second
	deadline := time.Now().Add(bound)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("%s: not within %v", what, bound)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestForwardSeekWaitsOnFastEncoder proves CORE-0023 end to end on a fake
// clock: the session's own watcher samples the run's frontier advances, and a
// request 10 segments past the frontier is served by the running process when
// it produced 4 segments/s, while at 0.5 segments/s the same request restarts
// the encoder at the requested segment.
func TestForwardSeekWaitsOnFastEncoder(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		perSec      float64
		wantRestart bool
	}{
		{"4 segments per second waits", 4, false},
		{"0.5 segments per second restarts", 0.5, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			clock := newPaceClock()
			var dirMu sync.Mutex
			var rungDir string
			transcoder := &scriptedTranscoder{cmds: make(chan *exec.Cmd, 4)}
			transcoder.start = func(_ int, dir string, startSegment int) []string {
				dirMu.Lock()
				rungDir = dir
				dirMu.Unlock()
				paceWriteSegments(t, dir, startSegment, startSegment+3)
				return paceEncoder()
			}
			sessions := newTestSessions(t, transcoder, t.TempDir(), clock.now)
			sessions.stallTimeout = 100 * time.Millisecond
			sessions.waitWindow = 5 * time.Second
			key := SessionKey{SessionID: store.SessionID("session-pace-" + strconv.FormatFloat(tc.perSec, 'f', -1, 64)), MediaID: "media-pace"}
			segmentPath := func(segment int) (string, error) {
				return sessions.FilePath(context.Background(), key, fakeSourcePath, 3600, 1280, 720, false, fmt.Sprintf("720p/seg%05d.m4s", segment))
			}
			currentRun := func() *encoderRun {
				sessions.mu.Lock()
				defer sessions.mu.Unlock()
				if h := sessions.sessions[key]; h != nil {
					return h.run
				}
				return nil
			}

			if _, err := segmentPath(0); err != nil {
				t.Fatalf("seg0: %v", err)
			}
			<-transcoder.cmds
			run := currentRun()
			frontierIs := func(want int) func() bool {
				return func() bool {
					sessions.mu.Lock()
					defer sessions.mu.Unlock()
					return sessions.sessions[key] != nil && sessions.sessions[key].frontier == want
				}
			}
			paceWaitUntil(t, "frontier anchors at 3", frontierIs(3))
			dirMu.Lock()
			dir := rungDir
			dirMu.Unlock()
			last := 3
			for range 2 {
				clock.advance(4 * perSegment(tc.perSec))
				// Highest first, so the frontier moves once per batch.
				for seg := last + 4; seg > last; seg-- {
					paceWriteSegments(t, dir, seg, seg)
				}
				last += 4
				paceWaitUntil(t, fmt.Sprintf("frontier reaches %d", last), frontierIs(last))
			}
			sessions.mu.Lock()
			factor := run.pace.factor
			sessions.mu.Unlock()
			if want := tc.perSec * segmentSeconds; math.Abs(factor-want) > 1e-9 {
				t.Fatalf("sampled realtime factor = %v, want %v", factor, want)
			}

			target := last + 10
			served := make(chan error, 1)
			go func() {
				_, err := segmentPath(target)
				served <- err
			}()
			if tc.wantRestart {
				if err := <-served; err != nil {
					t.Fatalf("seg%d: %v", target, err)
				}
				transcoder.mu.Lock()
				starts := append([]int(nil), transcoder.starts...)
				transcoder.mu.Unlock()
				if len(starts) != 2 || starts[1] != target {
					t.Fatalf("starts = %v, want a restart at %d", starts, target)
				}
				return
			}
			paceWaitUntil(t, "request waits on the running encoder", func() bool { return run.waiting.Load() > 0 })
			paceWriteSegments(t, dir, last+1, target)
			if err := <-served; err != nil {
				t.Fatalf("seg%d: %v", target, err)
			}
			if currentRun() != run || transcoder.startCount() != 1 {
				t.Fatalf("a request the running encoder reaches in %.1fs restarted it: starts = %d", 10/tc.perSec, transcoder.startCount())
			}
		})
	}
}
