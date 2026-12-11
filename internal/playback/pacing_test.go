//go:build unix

package playback

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/governor"
)

// pacingBound covers several stall-watch ticks (stallSessions: 100ms / 4) and
// a SIGKILL reap on a loaded test host.
const pacingBound = 3 * time.Second

func pacingPath(s *Sessions, key SessionKey, segment int) (string, error) {
	return s.FilePath(context.Background(), key, fakeSourcePath, 3600, 1280, 720, false, fmt.Sprintf("720p/seg%05d.m4s", segment))
}

func writeSegments(t *testing.T, dir string, from, to int) {
	t.Helper()
	for seg := from; seg <= to; seg++ {
		writeArtifact(t, dir, fmt.Sprintf("seg%05d.m4s", seg), mediaSegment())
	}
}

func pacedRun(s *Sessions, key SessionKey) *encoderRun {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h := s.sessions[key]; h != nil {
		return h.run
	}
	return nil
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(pacingBound)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("%s: not within %v", what, pacingBound)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// processStopped reports whether pid is in job-control stop (SIGSTOP), as ps
// shows it on Linux and macOS.
func processStopped(t *testing.T, pid int) bool {
	t.Helper()
	out, err := exec.Command("ps", "-o", "stat=", "-p", fmt.Sprint(pid)).Output() // #nosec G204 -- test pid
	if err != nil {
		return false
	}
	return strings.HasPrefix(strings.TrimSpace(string(out)), "T")
}

func processGone(pid int) bool {
	return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

// pacingTranscoder writes span segments from each start segment, then runs an
// encoder that reports progress and idles, so only pacing moves its state.
func pacingTranscoder(t *testing.T, span func(n int) int) *scriptedTranscoder {
	transcoder := &scriptedTranscoder{cmds: make(chan *exec.Cmd, 4)}
	transcoder.start = func(n int, dir string, startSegment int) []string {
		writeSegments(t, dir, startSegment, startSegment+span(n)-1)
		return hungEncoder()
	}
	return transcoder
}

// pauseAhead starts a session whose first encode runs encodeAheadHighWater+4
// segments past segment 0 and waits until pacing stops the encoder.
func pauseAhead(t *testing.T, sessions *Sessions, transcoder *scriptedTranscoder, key SessionKey) (*encoderRun, int) {
	t.Helper()
	if _, err := pacingPath(sessions, key, 0); err != nil {
		t.Fatalf("seg0: %v", err)
	}
	pid := (<-transcoder.cmds).Process.Pid
	run := pacedRun(sessions, key)
	waitUntil(t, "pause far ahead of the playhead", func() bool {
		return run.paused.Load() && processStopped(t, pid)
	})
	return run, pid
}

// TestEncodeAheadPausesAndResumesWithoutRestart proves CORE-0022's core loop:
// an encoder encodeAheadHighWater segments ahead of the highest request is
// SIGSTOPped while keeping its session and transcode slot, a request still
// well behind the frontier leaves it paused, and one within
// encodeAheadLowWater resumes the same process instead of restarting it.
func TestEncodeAheadPausesAndResumesWithoutRestart(t *testing.T) {
	t.Parallel()
	transcoder := pacingTranscoder(t, func(int) int { return encodeAheadHighWater + 4 })
	sessions := stallSessions(t, transcoder)
	key := SessionKey{SessionID: "session-pace", MediaID: "media-pace"}
	frontier := encodeAheadHighWater + 3

	run, pid := pauseAhead(t, sessions, transcoder, key)
	if used, _ := sessions.TranscodeLoad(); used != 1 {
		t.Fatalf("paused session holds %d transcode slots, want 1", used)
	}

	behind := frontier - encodeAheadLowWater - 2
	if _, err := pacingPath(sessions, key, behind); err != nil {
		t.Fatalf("seg%d: %v", behind, err)
	}
	if !run.paused.Load() {
		t.Fatalf("request at %d resumed an encoder %d segments ahead; want it held until within %d", behind, frontier-behind, encodeAheadLowWater)
	}

	near := frontier - encodeAheadLowWater + 1
	if _, err := pacingPath(sessions, key, near); err != nil {
		t.Fatalf("seg%d: %v", near, err)
	}
	waitUntil(t, "resume near the frontier", func() bool {
		return !run.paused.Load() && !processStopped(t, pid)
	})
	if pacedRun(sessions, key) != run || processGone(pid) || transcoder.startCount() != 1 {
		t.Fatalf("resume restarted the encoder: starts = %d", transcoder.startCount())
	}
}

// TestSeekWhilePausedRestartsAtTarget proves a far seek replaces a paused
// encoder: the stopped process is killed and reaped (SIGKILL needs no
// SIGCONT first) and the new run starts at the seek target, unpaused.
func TestSeekWhilePausedRestartsAtTarget(t *testing.T) {
	t.Parallel()
	transcoder := pacingTranscoder(t, func(n int) int {
		if n == 0 {
			return encodeAheadHighWater + 4
		}
		return 3
	})
	sessions := stallSessions(t, transcoder)
	key := SessionKey{SessionID: "session-pace-seek", MediaID: "media-pace-seek"}
	_, pid := pauseAhead(t, sessions, transcoder, key)

	const target = 200
	if _, err := pacingPath(sessions, key, target); err != nil {
		t.Fatalf("seek to %d: %v", target, err)
	}
	waitUntil(t, "paused encoder reaped after the seek", func() bool { return processGone(pid) })
	transcoder.mu.Lock()
	starts := append([]int(nil), transcoder.starts...)
	transcoder.mu.Unlock()
	if len(starts) != 2 || starts[1] != target {
		t.Fatalf("starts = %v, want a restart at %d", starts, target)
	}
	if run := pacedRun(sessions, key); run == nil || run.paused.Load() {
		t.Fatal("seek restart left no running encoder")
	}
}

// TestTerminateWhilePausedReapsEncoder proves teardown of a paused session
// kills and reaps the stopped encoder and frees its transcode slot.
func TestTerminateWhilePausedReapsEncoder(t *testing.T) {
	t.Parallel()
	transcoder := pacingTranscoder(t, func(int) int { return encodeAheadHighWater + 4 })
	sessions := stallSessions(t, transcoder)
	key := SessionKey{SessionID: "session-pace-stop", MediaID: "media-pace-stop"}
	_, pid := pauseAhead(t, sessions, transcoder, key)

	if stopped := sessions.TerminateSession(key.SessionID); stopped != 1 {
		t.Fatalf("TerminateSession stopped %d sessions, want 1", stopped)
	}
	waitUntil(t, "paused encoder reaped after terminate", func() bool { return processGone(pid) })
	waitUntil(t, "transcode slot released", func() bool {
		used, _ := sessions.TranscodeLoad()
		return used == 0
	})
}

// TestCloseWhilePausedReleasesLeaseAndReapsEncoder proves a paused session
// stays live for the governor (its transcode lease is held while stopped) and
// that Close() of the whole Sessions tears the stopped group down within the
// reap bound and releases the lease, leaving no stuck process.
func TestCloseWhilePausedReleasesLeaseAndReapsEncoder(t *testing.T) {
	t.Parallel()
	transcoder := pacingTranscoder(t, func(int) int { return encodeAheadHighWater + 4 })
	sessions := stallSessions(t, transcoder)
	g := governor.New()
	sessions.SetGovernor(g)
	key := SessionKey{SessionID: "session-pace-close", MediaID: "media-pace-close"}
	_, pid := pauseAhead(t, sessions, transcoder, key)

	if got := g.ActiveTranscodes(); got != 1 {
		t.Fatalf("paused session ActiveTranscodes = %d, want 1 (lease kept)", got)
	}
	if !processStopped(t, pid) {
		t.Fatal("encoder not in job-control stop before Close")
	}

	closed := make(chan error, 1)
	go func() { closed <- sessions.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("Close: %v", err)
		}
	case <-time.After(pacingBound):
		t.Fatalf("Close of a paused session did not return within %v", pacingBound)
	}
	waitUntil(t, "paused encoder reaped after Close", func() bool { return processGone(pid) })
	if got := g.ActiveTranscodes(); got != 0 {
		t.Fatalf("ActiveTranscodes after Close = %d, want 0 (lease released)", got)
	}
}

// TestBackwardSeekIgnoresEarlierRunsSegments proves the frontier belongs to
// the encoder run: after a backward seek, segments an earlier run left ahead
// of the new start do not count as the new run's lead, so it is not paused
// at once (which would starve the playhead once it caught up).
func TestBackwardSeekIgnoresEarlierRunsSegments(t *testing.T) {
	t.Parallel()
	transcoder := pacingTranscoder(t, func(n int) int {
		if n == 0 {
			return encodeAheadHighWater + 4
		}
		return 3
	})
	sessions := stallSessions(t, transcoder)
	key := SessionKey{SessionID: "session-pace-back", MediaID: "media-pace-back"}

	if _, err := pacingPath(sessions, key, 30); err != nil {
		t.Fatalf("seg30: %v", err)
	}
	firstPID := (<-transcoder.cmds).Process.Pid
	first := pacedRun(sessions, key)
	waitUntil(t, "first run paused", func() bool { return first.paused.Load() })

	if _, err := pacingPath(sessions, key, 5); err != nil {
		t.Fatalf("seg5: %v", err)
	}
	waitUntil(t, "first run reaped", func() bool { return processGone(firstPID) })
	second := pacedRun(sessions, key)
	time.Sleep(16 * sessions.encoderStallTimeout() / 4) // many pacing ticks
	if second.paused.Load() {
		t.Fatal("new run paused at once: earlier run's segments counted as its lead")
	}
	h := second.session
	if got, _ := h.scanFrontier("720p", 5, second.preexisting); got != 7 {
		t.Fatalf("run frontier = %d, want 7 (only the new run's seg5..7)", got)
	}
}

// TestScanFrontierSkipsSnapshottedSegments covers segmentSnapshot directly:
// untouched earlier files do not count, while new, replaced and rewritten
// files do, and a snapshot of another rung is ignored.
func TestScanFrontierSkipsSnapshottedSegments(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	h := &hlsSession{dir: root}
	dir := filepath.Join(root, "rung")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeSegments(t, dir, 20, 30)
	prior := h.snapshotSegmentsIn(root, 5, "rung", "pair")
	if got, ok := h.scanFrontier("rung", 5, prior); !ok || got != 4 {
		t.Fatalf("frontier with only earlier files = %d,%v; want 4,true", got, ok)
	}
	writeSegments(t, dir, 5, 6)
	if got, _ := h.scanFrontier("rung", 5, prior); got != 6 {
		t.Fatalf("frontier = %d, want 6 (new files)", got)
	}
	if got, _ := h.scanFrontier("rung", 5, h.snapshotSegmentsIn(root, 5, "other")); got != 30 {
		t.Fatalf("frontier with another rung's snapshot = %d, want 30", got)
	}
	// Rewritten in place: same inode, new mtime.
	seg20 := filepath.Join(dir, "seg00020.m4s")
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(seg20, later, later); err != nil {
		t.Fatal(err)
	}
	if got, _ := h.scanFrontier("rung", 5, prior); got != 20 {
		t.Fatalf("frontier = %d, want 20 (rewritten in place)", got)
	}
	// Replaced by rename: another inode.
	tmp := filepath.Join(dir, "tmp")
	writeArtifact(t, dir, "tmp", mediaSegment())
	if err := os.Rename(tmp, filepath.Join(dir, "seg00025.m4s")); err != nil {
		t.Fatal(err)
	}
	if got, _ := h.scanFrontier("rung", 5, prior); got != 25 {
		t.Fatalf("frontier = %d, want 25 (replaced)", got)
	}
}

// memSegmentInfo is a segment-memory entry as readRungIn lists it: no inode.
type memSegmentInfo struct {
	size int64
	mod  time.Time
}

func (i memSegmentInfo) Name() string       { return "seg00007.m4s" }
func (i memSegmentInfo) Size() int64        { return i.size }
func (i memSegmentInfo) Mode() fs.FileMode  { return 0o600 }
func (i memSegmentInfo) ModTime() time.Time { return i.mod }
func (i memSegmentInfo) IsDir() bool        { return false }
func (i memSegmentInfo) Sys() any           { return nil }

// TestSegmentSnapshotMatchesMemoryHeldSegments covers segments an uploaded
// run holds in segment memory (CORE-0025): an entry the snapshot saw is the
// earlier run's even without an inode, while a re-published one (new mtime)
// or one on a rung the snapshot did not cover counts as the run's own.
func TestSegmentSnapshotMatchesMemoryHeldSegments(t *testing.T) {
	t.Parallel()
	at := time.Now()
	held := memSegmentInfo{size: 3, mod: at}
	snap := &segmentSnapshot{rungs: map[string]map[int]fs.FileInfo{"480p": {7: held}}}
	if snap.written("480p", 7, memSegmentInfo{size: 3, mod: at}) {
		t.Fatal("unchanged memory-held segment counted as the run's own")
	}
	if !snap.written("480p", 7, memSegmentInfo{size: 3, mod: at.Add(time.Second)}) {
		t.Fatal("re-published memory segment not counted as the run's own")
	}
	if !snap.written("480p", 8, held) {
		t.Fatal("segment absent from the snapshot not counted as the run's own")
	}
	if !snap.written("720p", 7, held) {
		t.Fatal("segment on an uncovered rung not counted")
	}
}

// encoderStates is ps's stat column for every process whose arguments name
// src: the confined encoder and any confinement wrapper in its group.
func encoderStates(t *testing.T, src string) []string {
	t.Helper()
	out, err := exec.Command("ps", "-axww", "-o", "stat=,args=").Output()
	if err != nil {
		t.Fatalf("ps: %v", err)
	}
	var states []string
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 1 && strings.Contains(line, src) && !strings.Contains(line, "ps -axww") {
			states = append(states, fields[0])
		}
	}
	return states
}

func allStopped(states []string) bool {
	for _, state := range states {
		if !strings.HasPrefix(state, "T") {
			return false
		}
	}
	return len(states) > 0
}

// TestEncodeAheadPausesDualRungProcess drives the real runner's two-rung
// process (CORE-0025): pacing stops the one confined process emitting 720p
// and 480p, the paused session keeps its slot and governor lease, a 480p
// request far behind leaves it stopped, one near the frontier resumes the
// same process with its pair intact, and teardown reaps a stopped group.
func TestEncodeAheadPausesDualRungProcess(t *testing.T) {
	src := dualRungSource(t)
	g := governor.New()
	sessions := newTestSessions(t, ffmpeg.New(), t.TempDir(), nil)
	sessions.SetGovernor(g)
	sessions.stallTimeout = 5 * time.Second
	defer sessions.Close()
	key := SessionKey{SessionID: "dual-rung-pace", MediaID: "dual-rung-pace-media"}
	fetch := func(rel string) string {
		t.Helper()
		path, err := sessions.FilePath(context.Background(), key, src, dualRungSeconds, 1280, 720, false, rel)
		if err != nil {
			t.Fatalf("%s: %v", rel, err)
		}
		return path
	}
	until := func(what string, bound time.Duration, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(bound)
		for !cond() {
			if time.Now().After(deadline) {
				t.Fatalf("%s: not within %v", what, bound)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	requireSegment(t, fetch("720p/seg00000.m4s"))
	proc, current, pair := liveProc(sessions, key)
	if proc == nil || current != "720p" || pair != "480p" {
		t.Fatalf("live process rungs (%q, %q), want one process emitting 720p and 480p", current, pair)
	}
	run := pacedRun(sessions, key)
	until("pause far ahead of the playhead", time.Minute, func() bool {
		return run.paused.Load() && allStopped(encoderStates(t, src))
	})
	if used, _ := sessions.TranscodeLoad(); used != 1 {
		t.Fatalf("paused session holds %d transcode slots, want 1", used)
	}
	if got := g.ActiveTranscodes(); got != 1 {
		t.Fatalf("paused session ActiveTranscodes = %d, want 1 (lease kept)", got)
	}
	sessions.mu.Lock()
	frontier := sessions.sessions[key].frontier
	sessions.mu.Unlock()
	if frontier < encodeAheadHighWater {
		t.Fatalf("paused at frontier %d, want at least %d", frontier, encodeAheadHighWater)
	}

	requireSegment(t, fetch("480p/seg00001.m4s"))
	if !run.paused.Load() || !allStopped(encoderStates(t, src)) {
		t.Fatalf("480p request at 1 resumed an encoder at frontier %d", frontier)
	}

	near := frontier - encodeAheadLowWater
	requireSegment(t, fetch(fmt.Sprintf("480p/seg%05d.m4s", near)))
	until("resume near the frontier", 10*time.Second, func() bool {
		states := encoderStates(t, src)
		return !run.paused.Load() && len(states) > 0 && !allStopped(states)
	})
	if after, current, pair := liveProc(sessions, key); after != proc || current != "720p" || pair != "480p" || pacedRun(sessions, key) != run {
		t.Fatalf("resume replaced the process (same=%v, rungs %q, %q)", after == proc, current, pair)
	}

	until("pause again", time.Minute, func() bool { return run.paused.Load() })
	if stopped := sessions.TerminateSession(key.SessionID); stopped != 1 {
		t.Fatalf("TerminateSession stopped %d sessions, want 1", stopped)
	}
	until("paused dual-rung encoder reaped", 10*time.Second, func() bool { return len(encoderStates(t, src)) == 0 })
	until("transcode slot released", 10*time.Second, func() bool {
		used, _ := sessions.TranscodeLoad()
		return used == 0 && g.ActiveTranscodes() == 0
	})
}
