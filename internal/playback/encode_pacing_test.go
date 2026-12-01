package playback

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/governor"
)

// testClock is a manually advanced clock for Sessions.now.
type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func currentRun(t *testing.T, sessions *Sessions, key SessionKey) (*hlsSession, *encoderRun) {
	t.Helper()
	sessions.mu.Lock()
	defer sessions.mu.Unlock()
	session := sessions.sessions[key]
	if session == nil || session.run == nil {
		t.Fatal("no running encoder for session")
	}
	return session, session.run
}

// progressEncoder launches a held child that reports progress the way ffmpeg's
// -progress pipe does, so the session runs its stall/pacing watcher on it.
func progressEncoder(ctx context.Context) (*ffmpeg.HLSProcess, error) {
	return ffmpeg.StartHLSCommand(exec.CommandContext(ctx, "sh", "-c",
		`printf 'out_time_us=1000000\nprogress=continue\n'; exec sleep 60`, "sh", "-progress", "pipe:1"))
}

func layTestSegments(t *testing.T, dir string, from, to int) {
	t.Helper()
	for i := from; i <= to; i++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("seg%05d.m4s", i)), []byte("m4s"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// TestEncodeAheadPausesAndResumesSameProcess covers CORE-0022: a viewer that
// stops requesting at segment 2 leaves the encoder paused once the frontier is
// more than encodeAheadLead ahead; a request still well behind the frontier keeps it
// paused, one within encodeAheadLead resumes the same process, and a paused
// session stays admitted and is torn down within the reap bound.
func TestEncodeAheadPausesAndResumesSameProcess(t *testing.T) {
	if !ffmpeg.SupportsHLSPause {
		t.Skip("HLS process-group pause is unsupported on this platform")
	}
	t.Parallel()
	const laid = 20 // segments 0..19
	transcoder := &fakeTranscoder{holdChild: true, segmentsToLay: laid, launch: progressEncoder}
	sessions := newTestSessions(t, transcoder, t.TempDir(), nil)
	sessions.stallTimeout = 80 * time.Millisecond
	key := SessionKey{SessionID: "session-default", MediaID: "media-alpha"}

	for seg := 0; seg <= 2; seg++ {
		if _, err := filePath720(sessions, key, fmt.Sprintf("720p/seg%05d.m4s", seg)); err != nil {
			t.Fatalf("seg%d: %v", seg, err)
		}
	}
	_, run := currentRun(t, sessions, key)
	proc := run.proc
	deadline := time.Now().Add(5 * time.Second)
	for !run.paused.Load() {
		if time.Now().After(deadline) {
			t.Fatal("encoder 17 segments ahead of the playhead was never paused")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if keys := chargedKeys(sessions); len(keys) != 1 || keys[0] != key {
		t.Fatalf("charged keys while paused = %v, want [%v]", keys, key)
	}

	// Segment 3 is on disk and far behind the frontier: hysteresis keeps the
	// encoder paused.
	if _, err := filePath720(sessions, key, "720p/seg00003.m4s"); err != nil {
		t.Fatalf("seg3: %v", err)
	}
	if !run.paused.Load() {
		t.Fatal("request far behind the frontier resumed the encoder")
	}

	// Segment 13 is within encodeAheadLead of frontier 19: resume, no restart.
	if _, err := filePath720(sessions, key, "720p/seg00013.m4s"); err != nil {
		t.Fatalf("seg13: %v", err)
	}
	if run.paused.Load() {
		t.Fatal("request within the low-water mark left the encoder paused")
	}
	if n := transcoder.startCount(); n != 1 {
		t.Fatalf("encoder starts = %d, want 1 (resume, not restart)", n)
	}
	if _, cur := currentRun(t, sessions, key); cur != run || cur.proc != proc {
		t.Fatal("resume replaced the encoder process")
	}

	// Pause again, then tear down: a stopped process group must still be reaped
	// within the reap bound.
	run.pauseIfIdle()
	if !run.paused.Load() {
		t.Fatal("pauseIfIdle did not pause an idle encoder")
	}
	started := time.Now()
	if err := sessions.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case <-run.reaped:
	case <-time.After(10 * time.Second):
		t.Fatal("paused encoder was not reaped after Close")
	}
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Fatalf("Close of a paused session took %v", elapsed)
	}
}

// TestProductionRateIgnoresPausedTime checks the per-run EWMA: the first
// observation only anchors, advances produce segments per wall second, and a
// Resume moves the anchor so paused time does not read as a slow encoder.
func TestProductionRateIgnoresPausedTime(t *testing.T) {
	t.Parallel()
	t0 := time.Unix(1_700_000_000, 0)
	run := &encoderRun{}
	run.noteFrontierLocked(5, t0)
	if run.rate.perSecond != 0 {
		t.Fatalf("anchor produced a sample: %v", run.rate.perSecond)
	}
	run.noteFrontierLocked(9, t0.Add(time.Second))
	if run.rate.perSecond != 4 {
		t.Fatalf("rate = %v, want 4", run.rate.perSecond)
	}
	// Paused for 10s, resumed, then 4 segments in 1s: still 4/s.
	run.resumedAt.Store(t0.Add(11 * time.Second).UnixNano())
	run.noteFrontierLocked(13, t0.Add(12*time.Second))
	if run.rate.perSecond != 4 {
		t.Fatalf("rate after pause = %v, want 4", run.rate.perSecond)
	}
	// No advance, no sample.
	run.noteFrontierLocked(13, t0.Add(20*time.Second))
	if run.rate.perSecond != 4 {
		t.Fatalf("rate after idle scan = %v, want 4", run.rate.perSecond)
	}
}

// TestSeekLookaheadFollowsEncoderETA covers the CORE-0023 decision: with a
// rate sample a request waits when its ETA fits PostSeekTranscodeLatencyBudget,
// and without one it keeps today's fixed floor.
func TestSeekLookaheadFollowsEncoderETA(t *testing.T) {
	t.Parallel()
	rung := Rung{ID: "720p"}
	session := func(rate float64) *hlsSession {
		h := &hlsSession{baseSegment: 0, frontier: 5, run: &encoderRun{}}
		h.run.rate.perSecond = rate
		return h
	}
	cases := []struct {
		name    string
		rate    float64
		segment int
		want    bool
	}{
		{"fast encoder 10 ahead waits", 4, 15, true},
		{"slow encoder 10 ahead restarts", 0.5, 15, false},
		{"slow encoder within floor waits", 0.5, 8, true},
		{"fast encoder past budget restarts", 4, 5 + 24, false},
		{"no sample within floor waits", 0, 8, true},
		{"no sample past floor restarts", 0, 9, false},
		{"behind base never waits", 4, -1, false},
	}
	for _, tc := range cases {
		if got := session(tc.rate).withinSeekLookaheadLocked(rung, 0, tc.segment); got != tc.want {
			t.Errorf("%s: withinSeekLookahead(seg %d, rate %v) = %v, want %v", tc.name, tc.segment, tc.rate, got, tc.want)
		}
	}
}

// TestForwardSeekWaitsOnFastEncoderRestartsSlowOne drives the CORE-0023 rule
// through FilePath with a fake transcoder and clock: a request 10 segments
// past the frontier is served by the running process when the encoder makes
// 4 segments/s, and restarts it when it makes 0.5 segments/s.
func TestForwardSeekWaitsOnFastEncoderRestartsSlowOne(t *testing.T) {
	for _, tc := range []struct {
		name        string
		elapsed     time.Duration // to produce segments 2..5
		wantRestart bool
	}{
		{"fast", time.Second, false},
		{"slow", 8 * time.Second, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			clock := &testClock{now: time.Unix(1_700_000_000, 0)}
			transcoder := &fakeTranscoder{holdChild: true, segmentsToLay: 2, launch: progressEncoder}
			sessions := newTestSessions(t, transcoder, t.TempDir(), clock.Now)
			key := SessionKey{SessionID: "session-default", MediaID: "media-alpha"}

			if _, err := filePath720(sessions, key, "720p/seg00000.m4s"); err != nil {
				t.Fatalf("seg0: %v", err)
			}
			session, run := currentRun(t, sessions, key)
			rungDir := filepath.Join(session.dir, "720p")
			sessions.observeFrontier(run) // anchors at frontier 1
			layTestSegments(t, rungDir, 2, 5)
			clock.Advance(tc.elapsed)
			sessions.observeFrontier(run) // frontier 5, one rate sample

			done := make(chan error, 1)
			go func() {
				_, err := filePath720(sessions, key, "720p/seg00015.m4s")
				done <- err
			}()
			if !tc.wantRestart {
				// The request waits on the running encoder; produce up to it.
				deadline := time.Now().Add(5 * time.Second)
				for run.waiting.Load() == 0 {
					if time.Now().After(deadline) {
						t.Fatal("request never waited on the running encoder")
					}
					time.Sleep(2 * time.Millisecond)
				}
				layTestSegments(t, rungDir, 6, 15)
			}
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("seg15: %v", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("seg15 request did not finish")
			}
			want := []int{0}
			if tc.wantRestart {
				want = []int{0, 15}
			}
			if got := transcoder.segmentStartsSnapshot(); fmt.Sprint(got) != fmt.Sprint(want) {
				t.Fatalf("segment starts = %v, want %v", got, want)
			}
		})
	}
}

// TestScanFrontierStopsAtGap: segments left past a gap by an earlier
// generation do not count toward this run's frontier.
func TestScanFrontierStopsAtGap(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	h := &hlsSession{dir: dir}
	rungDir := filepath.Join(dir, "rung")
	if err := os.Mkdir(rungDir, 0o700); err != nil {
		t.Fatal(err)
	}
	layTestSegments(t, rungDir, 10, 11)
	layTestSegments(t, rungDir, 50, 55)
	if got, _ := h.scanFrontier("rung", 10); got != 11 {
		t.Fatalf("frontier = %d, want 11 (stale 50..55 past the gap ignored)", got)
	}
	if got, _ := h.scanFrontier("rung", 12); got != 11 {
		t.Fatalf("frontier with nothing at base = %d, want 11 (base-1)", got)
	}
}

// sessionFrontier reads the session's cached frontier under the manager lock.
func sessionFrontier(sessions *Sessions, session *hlsSession) int {
	sessions.mu.Lock()
	defer sessions.mu.Unlock()
	return session.frontier
}

// waitFrontier waits for the pacing watcher to observe frontier, then for a
// few more watcher ticks so its pause decision for that frontier is made.
func waitFrontier(t *testing.T, sessions *Sessions, session *hlsSession, frontier int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for sessionFrontier(sessions, session) < frontier {
		if time.Now().After(deadline) {
			t.Fatalf("watcher never observed frontier %d", frontier)
		}
		time.Sleep(2 * time.Millisecond)
	}
	time.Sleep(sessions.stallTimeout)
}

// TestEncodeAheadLeadPacesOnDemandProducer covers the CORE-0022 acceptance
// scenario segment by segment: the encoder produces segments one at a time,
// the viewer stops requesting at segment 2, and the encoder is paused exactly
// when its frontier passes 2+encodeAheadLead. A request for segment 3 resumes
// the same process, which pauses again one segment later: the lead stays
// bounded. While paused the session keeps its admission charge and governor
// lease.
func TestEncodeAheadLeadPacesOnDemandProducer(t *testing.T) {
	if !ffmpeg.SupportsHLSPause {
		t.Skip("HLS process-group pause is unsupported on this platform")
	}
	t.Parallel()
	g := governor.New()
	transcoder := &fakeTranscoder{holdChild: true, segmentsToLay: 3, launch: progressEncoder}
	sessions := newTestSessions(t, transcoder, t.TempDir(), nil)
	sessions.SetGovernor(g)
	sessions.stallTimeout = 40 * time.Millisecond
	key := SessionKey{SessionID: "session-default", MediaID: "media-alpha"}

	for seg := 0; seg <= 2; seg++ {
		if _, err := filePath720(sessions, key, fmt.Sprintf("720p/seg%05d.m4s", seg)); err != nil {
			t.Fatalf("seg%d: %v", seg, err)
		}
	}
	session, run := currentRun(t, sessions, key)
	proc := run.proc
	rungDir := filepath.Join(session.dir, "720p")

	// The encoder produces one segment at a time; the viewer stays at 2.
	pauseAt := 2 + encodeAheadLead + 1
	for seg := 3; seg < pauseAt; seg++ {
		layTestSegments(t, rungDir, seg, seg)
		waitFrontier(t, sessions, session, seg)
		if run.paused.Load() {
			t.Fatalf("encoder paused at frontier %d, within the %d-segment lead of segment 2", seg, encodeAheadLead)
		}
	}
	layTestSegments(t, rungDir, pauseAt, pauseAt)
	waitFrontier(t, sessions, session, pauseAt)
	if !run.paused.Load() {
		t.Fatalf("encoder not paused at frontier %d, past the lead of segment 2", pauseAt)
	}
	if keys := chargedKeys(sessions); len(keys) != 1 || keys[0] != key {
		t.Fatalf("charged keys while paused = %v, want [%v]", keys, key)
	}
	if got := g.ActiveTranscodes(); got != 1 {
		t.Fatalf("governor transcode leases while paused = %d, want 1", got)
	}

	// Segment 3 is on disk and within the lead of the frontier: resume the
	// same process, no restart.
	if _, err := filePath720(sessions, key, "720p/seg00003.m4s"); err != nil {
		t.Fatalf("seg3: %v", err)
	}
	if run.paused.Load() {
		t.Fatal("request for segment 3 left the encoder paused")
	}
	if n := transcoder.startCount(); n != 1 {
		t.Fatalf("encoder starts = %d, want 1 (resume, not restart)", n)
	}
	if _, cur := currentRun(t, sessions, key); cur != run || cur.proc != proc {
		t.Fatal("resume replaced the encoder process")
	}

	// One more segment puts the encoder past the lead of segment 3 again.
	layTestSegments(t, rungDir, pauseAt+1, pauseAt+1)
	waitFrontier(t, sessions, session, pauseAt+1)
	if !run.paused.Load() {
		t.Fatalf("encoder not paused again at frontier %d, past the lead of segment 3", pauseAt+1)
	}
}
