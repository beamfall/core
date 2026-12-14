//go:build unix

package playback

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/governor"
	"golang.org/x/sys/unix"
)

// mp4Box encodes one ISO-BMFF box with a 32-bit size.
func mp4Box(typ string, payload []byte) []byte {
	out := make([]byte, 8, 8+len(payload))
	binary.BigEndian.PutUint32(out, uint32(8+len(payload))) // #nosec G115 -- test payloads are a few bytes
	copy(out[4:], typ)
	return append(out, payload...)
}

// emptySegment is what ffmpeg's HLS muxer writes when it starts past the end
// of a truncated input: a lone 24-byte styp box (#EXTINF:0.000000).
func emptySegment() []byte {
	return mp4Box("styp", []byte("msdh\x00\x00\x00\x00msdhmsix"))
}

// mediaSegment is a minimal playable-shaped segment: styp, moof, mdat.
func mediaSegment() []byte {
	out := emptySegment()
	out = append(out, mp4Box("moof", make([]byte, 8))...)
	return append(out, mp4Box("mdat", []byte("media-bytes"))...)
}

// scriptedTranscoder runs a real child process per start (so the reaper and
// exit watch run exactly as for ffmpeg) and lets each test script what every
// start writes and how the process ends.
type scriptedTranscoder struct {
	mu     sync.Mutex
	starts []int
	// start writes the start's artifacts and returns the command standing in
	// for ffmpeg; n is the zero-based start ordinal.
	start func(n int, dir string, startSegment int) []string
	cmds  chan *exec.Cmd
}

func (f *scriptedTranscoder) StartHLS(ctx context.Context, src, dir string, rendition ffmpeg.Rendition) (*ffmpeg.HLSProcess, error) {
	return f.StartHLSSegments(ctx, src, dir, 0, segmentSeconds, rendition)
}

func (f *scriptedTranscoder) StartHLSSegments(ctx context.Context, _, dir string, startSegment, _ int, _ ffmpeg.Rendition) (*ffmpeg.HLSProcess, error) {
	f.mu.Lock()
	n := len(f.starts)
	f.starts = append(f.starts, startSegment)
	f.mu.Unlock()
	argv := f.start(n, dir, startSegment)
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...) // #nosec G204 -- test-scripted argv
	proc, err := ffmpeg.StartHLSCommand(cmd)
	if err != nil {
		return nil, err
	}
	if f.cmds != nil {
		f.cmds <- cmd
	}
	return proc, nil
}

func (f *scriptedTranscoder) startCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.starts)
}

func writeArtifact(t *testing.T, dir, name string, body []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), body, 0o600); err != nil {
		t.Errorf("write %s: %v", name, err)
	}
}

// TestEncoderCrashMidWaitRestartsInsideRequest proves a request waiting on a
// segment notices its encoder dying at once and restarts it at the requested
// segment, succeeding well inside the latency budget instead of waiting it out.
func TestEncoderCrashMidWaitRestartsInsideRequest(t *testing.T) {
	t.Parallel()
	transcoder := &scriptedTranscoder{cmds: make(chan *exec.Cmd, 4)}
	transcoder.start = func(n int, dir string, startSegment int) []string {
		writeArtifact(t, dir, "init.mp4", []byte("init"))
		if n == 0 {
			return []string{"sleep", "60"} // hangs until the test kills it
		}
		writeArtifact(t, dir, fmt.Sprintf("seg%05d.m4s", startSegment), mediaSegment())
		return []string{"sleep", "60"}
	}
	sessions := newTestSessions(t, transcoder, t.TempDir(), nil)
	defer sessions.Close()
	key := SessionKey{SessionID: "session-crash", MediaID: "media-crash"}

	type result struct {
		path string
		err  error
	}
	done := make(chan result, 1)
	begin := time.Now()
	go func() {
		path, err := filePath720(sessions, key, "720p/seg00005.m4s")
		done <- result{path, err}
	}()
	first := <-transcoder.cmds
	if err := first.Process.Kill(); err != nil {
		t.Fatalf("kill encoder: %v", err)
	}
	var got result
	select {
	case got = <-done:
	case <-time.After(TranscodeStartLatencyBudget):
		t.Fatal("request waited out its budget after the encoder died")
	}
	if got.err != nil {
		t.Fatalf("segment after crash: %v", got.err)
	}
	if filepath.Base(got.path) != "seg00005.m4s" {
		t.Fatalf("path = %q, want seg00005.m4s", got.path)
	}
	if elapsed := time.Since(begin); elapsed > 3*time.Second {
		t.Fatalf("crash recovery took %v, want well under the %v budget", elapsed, TranscodeStartLatencyBudget)
	}
	transcoder.mu.Lock()
	starts := append([]int(nil), transcoder.starts...)
	transcoder.mu.Unlock()
	if len(starts) != 2 || starts[1] != 5 {
		t.Fatalf("starts = %v, want the crashed start then a restart at segment 5", starts)
	}
}

// TestEncoderCrashBudgetFailsFast proves crash recovery is bounded: a source
// that kills FFmpeg every time is retried at most twice per request and within
// the session budget, then fails fast without another spawn. The first request
// stays on the retryable 503 path; once encoderMaxFailedRuns runs in a row
// produced nothing, the session is failed for good (CORE-2379).
func TestEncoderCrashBudgetFailsFast(t *testing.T) {
	t.Parallel()
	transcoder := &scriptedTranscoder{}
	transcoder.start = func(_ int, _ string, _ int) []string {
		return []string{"sh", "-c", "echo 'Invalid data found when processing input' >&2; exit 1"}
	}
	sessions := newTestSessions(t, transcoder, t.TempDir(), nil)
	defer sessions.Close()
	key := SessionKey{SessionID: "session-doomed", MediaID: "media-doomed"}

	begin := time.Now()
	for i, want := range []struct {
		starts int
		err    error
	}{
		{1 + maxRequestEncoderRestarts, errEncoderFailing}, // first request: start + its per-request restarts
		{encoderRestartBudget + 1, ErrTranscodeFailed},     // second: its start is the last run that may fail
		{encoderRestartBudget + 1, ErrTranscodeFailed},     // third: failed session, refused before spawning
	} {
		_, err := filePath720(sessions, key, "720p/seg00000.m4s")
		if !errors.Is(err, want.err) {
			t.Fatalf("request %d err = %v, want %v", i, err, want.err)
		}
		if errors.Is(err, ErrNotFound) || errors.Is(err, ErrSessionEvicted) {
			t.Fatalf("request %d err = %v, want an encoder failure", i, err)
		}
		if got := transcoder.startCount(); got != want.starts {
			t.Fatalf("after request %d starts = %d, want %d", i, got, want.starts)
		}
	}
	if elapsed := time.Since(begin); elapsed > 3*time.Second {
		t.Fatalf("failing requests took %v, want fail-fast well under the latency budget", elapsed)
	}
}

// TestTruncatedSourceRefusesSegmentsPastItsEnd reproduces CORE-1343: the
// source ends after its first segment although its probed duration is 120s.
// The real segment serves; every later segment fails as not-found without
// spawning an encoder that would write an empty, zero-duration segment.
func TestTruncatedSourceRefusesSegmentsPastItsEnd(t *testing.T) {
	t.Parallel()
	transcoder := &scriptedTranscoder{}
	transcoder.start = func(_ int, dir string, startSegment int) []string {
		writeArtifact(t, dir, "init.mp4", []byte("init"))
		if startSegment == 0 {
			writeArtifact(t, dir, "seg00000.m4s", mediaSegment())
		} else {
			writeArtifact(t, dir, fmt.Sprintf("seg%05d.m4s", startSegment), emptySegment())
		}
		return []string{"sh", "-c", "echo 'File ended prematurely' >&2; exit 0"}
	}
	sessions := newTestSessions(t, transcoder, t.TempDir(), nil)
	defer sessions.Close()
	key := SessionKey{SessionID: "session-short", MediaID: "media-short"}

	if _, err := filePath720(sessions, key, "720p/seg00000.m4s"); err != nil {
		t.Fatalf("real first segment: %v", err)
	}
	for _, name := range []string{"720p/seg00001.m4s", "720p/seg00002.m4s", "720p/seg00020.m4s"} {
		path, err := filePath720(sessions, key, name)
		if !errors.Is(err, ErrSourceEnded) || !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s = (%q, %v), want ErrSourceEnded wrapping ErrNotFound", name, path, err)
		}
	}
	if got := transcoder.startCount(); got != 1 {
		t.Fatalf("starts = %d, want 1 (no encoder spawned past the source end)", got)
	}
}

// TestSeekPastTruncatedEndNeverServesEmptySegment covers the far-seek path: a
// fresh session seeks straight past the real end, FFmpeg writes a styp-only
// segment, and the request must refuse it rather than serve it as playable.
func TestSeekPastTruncatedEndNeverServesEmptySegment(t *testing.T) {
	t.Parallel()
	transcoder := &scriptedTranscoder{}
	transcoder.start = func(_ int, dir string, startSegment int) []string {
		writeArtifact(t, dir, "init.mp4", []byte("init"))
		writeArtifact(t, dir, fmt.Sprintf("seg%05d.m4s", startSegment), emptySegment())
		return []string{"sleep", "60"} // still running: the content check alone must catch it
	}
	sessions := newTestSessions(t, transcoder, t.TempDir(), nil)
	defer sessions.Close()
	key := SessionKey{SessionID: "session-seek", MediaID: "media-seek"}

	if _, err := filePath720(sessions, key, "720p/seg00010.m4s"); !errors.Is(err, ErrSourceEnded) {
		t.Fatalf("empty segment err = %v, want ErrSourceEnded", err)
	}
	if _, err := filePath720(sessions, key, "720p/seg00011.m4s"); !errors.Is(err, ErrSourceEnded) {
		t.Fatalf("segment past the known end err = %v, want ErrSourceEnded", err)
	}
	if got := transcoder.startCount(); got != 1 {
		t.Fatalf("starts = %d, want 1", got)
	}
}

// TestShortLastSegmentStillServes proves a source that really ends inside its
// last declared segment is not mistaken for a truncated one.
func TestShortLastSegmentStillServes(t *testing.T) {
	t.Parallel()
	transcoder := &scriptedTranscoder{}
	transcoder.start = func(_ int, dir string, startSegment int) []string {
		writeArtifact(t, dir, "init.mp4", []byte("init"))
		for i := startSegment; i < 3; i++ { // 10s: segments of 4s, 4s and a short 2s
			writeArtifact(t, dir, fmt.Sprintf("seg%05d.m4s", i), mediaSegment())
		}
		return []string{"true"}
	}
	sessions := newTestSessions(t, transcoder, t.TempDir(), nil)
	defer sessions.Close()
	key := SessionKey{SessionID: "session-ten", MediaID: "media-ten"}
	for _, name := range []string{"720p/seg00000.m4s", "720p/seg00002.m4s"} {
		if _, err := sessions.FilePath(context.Background(), key, fakeSourcePath, 10, 1280, 720, false, name); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	// Let the clean exit be reaped, then the short last segment must still serve.
	deadline := time.Now().Add(2 * time.Second)
	for {
		sessions.mu.Lock()
		reaped := sessions.sessions[key].proc == nil
		known := sessions.sessions[key].sourceEndKnown
		sessions.mu.Unlock()
		if known {
			t.Fatal("a complete encode recorded a premature source end")
		}
		if reaped || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := sessions.FilePath(context.Background(), key, fakeSourcePath, 10, 1280, 720, false, "720p/seg00002.m4s"); err != nil {
		t.Fatalf("short last segment after reap: %v", err)
	}
}

func TestSegmentLacksMedia(t *testing.T) {
	t.Parallel()
	large := make([]byte, 16)
	binary.BigEndian.PutUint32(large, 1)
	copy(large[4:], "styp")
	binary.BigEndian.PutUint64(large[8:], 16)
	toEnd := []byte{0, 0, 0, 0, 'm', 'd', 'a', 't', 'x'}
	cases := []struct {
		name string
		body []byte
		want bool
	}{
		{"styp only", emptySegment(), true},
		{"empty mdat", append(emptySegment(), mp4Box("mdat", nil)...), true},
		{"64-bit styp only", large, true},
		{"media", mediaSegment(), false},
		{"mdat to end of file", append(emptySegment(), toEnd...), false},
		{"unparseable", []byte("m4s"), false},
		{"truncated box", emptySegment()[:20], false},
		{"oversized box", mp4Box("styp", make([]byte, 4))[:10], false},
	}
	dir := t.TempDir()
	h := &hlsSession{dir: dir}
	for i, tc := range cases {
		path := filepath.Join(dir, fmt.Sprintf("case%d.m4s", i))
		if err := os.WriteFile(path, tc.body, 0o600); err != nil {
			t.Fatal(err)
		}
		if got, _ := h.inspectSegment(path); got != tc.want {
			t.Errorf("%s: segmentLacksMedia = %v, want %v", tc.name, got, tc.want)
		}
	}
	if empty, _ := h.inspectSegment(filepath.Join(dir, "missing.m4s")); empty {
		t.Error("a missing file must not read as an empty segment")
	}
}

// TestStoppedEncoderWaiterStartsItsOwnWhenTheReplacementEnds reproduces
// CORE-1256: a request waits on seg0 while a seek for seg5 stops its encoder
// and starts one at segment 5, which then reaches end of input. Nothing will
// ever write seg0, so the waiter starts its own encoder at seg0 once no encoder
// is live instead of waiting out its budget into a 503.
func TestStoppedEncoderWaiterStartsItsOwnWhenTheReplacementEnds(t *testing.T) {
	t.Parallel()
	const window = 3 * time.Second
	transcoder := &scriptedTranscoder{cmds: make(chan *exec.Cmd, 4)}
	transcoder.start = func(n int, dir string, startSegment int) []string {
		writeArtifact(t, dir, "init.mp4", []byte("init"))
		switch n {
		case 0:
			return []string{"sleep", "60"} // slow: writes nothing before it is stopped
		case 1:
			for segment := startSegment; segment < 30; segment++ {
				writeArtifact(t, dir, fmt.Sprintf("seg%05d.m4s", segment), mediaSegment())
			}
			return []string{"true"} // reaches end of input at once
		default:
			writeArtifact(t, dir, fmt.Sprintf("seg%05d.m4s", startSegment), mediaSegment())
			return []string{"sleep", "60"}
		}
	}
	sessions := newTestSessions(t, transcoder, t.TempDir(), nil)
	sessions.waitWindow = window
	defer sessions.Close()
	key := SessionKey{SessionID: "session-burst", MediaID: "media-burst"}

	type result struct {
		path string
		err  error
	}
	done := make(chan result, 1)
	begin := time.Now()
	go func() {
		path, err := filePath720(sessions, key, "720p/seg00000.m4s")
		done <- result{path, err}
	}()
	<-transcoder.cmds
	if _, err := filePath720(sessions, key, "720p/seg00005.m4s"); err != nil {
		t.Fatalf("seg5: %v", err)
	}
	got := <-done
	if got.err != nil {
		t.Fatalf("seg0 after its encoder was replaced: %v", got.err)
	}
	if filepath.Base(got.path) != "seg00000.m4s" {
		t.Fatalf("path = %q, want seg00000.m4s", got.path)
	}
	if elapsed := time.Since(begin); elapsed >= window {
		t.Fatalf("seg0 took %v, want well inside its %v budget", elapsed, window)
	}
	transcoder.mu.Lock()
	starts := append([]int(nil), transcoder.starts...)
	transcoder.mu.Unlock()
	if len(starts) != 3 || starts[1] != 5 || starts[2] != 0 {
		t.Fatalf("starts = %v, want [0 5 0]", starts)
	}
}

// TestStoppedEncoderWaiterNeverStopsANewerSeek guards the other side of
// CORE-1256: a request left behind by a far seek watches the seek's live
// encoder but never stops it, so the seek keeps its encoder and two requests
// cannot trade one back and forth.
func TestStoppedEncoderWaiterNeverStopsANewerSeek(t *testing.T) {
	t.Parallel()
	const window = 300 * time.Millisecond
	transcoder := &scriptedTranscoder{cmds: make(chan *exec.Cmd, 4)}
	transcoder.start = func(n int, dir string, startSegment int) []string {
		writeArtifact(t, dir, "init.mp4", []byte("init"))
		if n > 0 {
			writeArtifact(t, dir, fmt.Sprintf("seg%05d.m4s", startSegment), mediaSegment())
		}
		return []string{"sleep", "60"}
	}
	sessions := newTestSessions(t, transcoder, t.TempDir(), nil)
	sessions.waitWindow = window
	defer sessions.Close()
	key := SessionKey{SessionID: "session-seek", MediaID: "media-seek"}

	done := make(chan error, 1)
	go func() {
		_, err := filePath720(sessions, key, "720p/seg00000.m4s")
		done <- err
	}()
	<-transcoder.cmds
	if _, err := filePath720(sessions, key, "720p/seg00020.m4s"); err != nil {
		t.Fatalf("seg20: %v", err)
	}
	if err := <-done; !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("stale seg0 err = %v, want context.DeadlineExceeded", err)
	}
	transcoder.mu.Lock()
	starts := append([]int(nil), transcoder.starts...)
	transcoder.mu.Unlock()
	if len(starts) != 2 || starts[1] != 20 {
		t.Fatalf("starts = %v, want [0 20]: the stale request must not restart the encoder", starts)
	}
}

// TestStoppedInitWaiterStartsItsOwnWhenASeekEndsWithoutInit covers init.mp4 in
// CORE-1256: a seek past the real end of a truncated source stops the encoder
// an init request waits on, and its replacement ends without writing init.mp4.
// The init request starts its own encoder instead of failing.
func TestStoppedInitWaiterStartsItsOwnWhenASeekEndsWithoutInit(t *testing.T) {
	t.Parallel()
	const window = 3 * time.Second
	fifo := filepath.Join(t.TempDir(), "release-seg20")
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	// The release must not depend on when the segment-20 encoder runs: seg20 is
	// written before that encoder is exec'd, so the init waiter can attach while
	// the process is still starting and has not opened the fifo. A one-shot
	// release (opening and closing a writer) is lost then, since a reader still
	// to reach or blocked in open() needs a writer present when it runs, and the
	// encoder never ends (CORE-3846). Holding the fifo open O_RDWR for the whole
	// test lets the encoder's open return whenever it runs, and the byte written
	// to release it stays buffered until the encoder reads it.
	releaseSeg20, err := os.OpenFile(fifo, os.O_RDWR, 0) // #nosec G304 -- fifo is beneath a test-owned temporary directory.
	if err != nil {
		t.Fatalf("open fifo: %v", err)
	}
	defer releaseSeg20.Close()

	transcoder := &scriptedTranscoder{cmds: make(chan *exec.Cmd, 4)}
	transcoder.start = func(n int, dir string, startSegment int) []string {
		switch n {
		case 0:
			return []string{"sleep", "60"} // stopped before it writes anything
		case 1:
			writeArtifact(t, dir, fmt.Sprintf("seg%05d.m4s", startSegment), mediaSegment())
			return []string{"head", "-c", "1", fifo} // held alive until init attaches, then ends without init.mp4
		default:
			writeArtifact(t, dir, "init.mp4", []byte("init"))
			return []string{"sleep", "60"}
		}
	}
	sessions := newTestSessions(t, transcoder, t.TempDir(), nil)
	sessions.waitWindow = window
	defer sessions.Close()
	key := SessionKey{SessionID: "session-init", MediaID: "media-init"}

	done := make(chan error, 1)
	begin := time.Now()
	go func() {
		_, err := filePath720(sessions, key, "720p/init.mp4")
		done <- err
	}()
	<-transcoder.cmds
	if _, err := filePath720(sessions, key, "720p/seg00020.m4s"); err != nil {
		t.Fatalf("seg20: %v", err)
	}
	// Hold the segment-20 encoder alive until the init.mp4 waiter has observed
	// it in followRung and attached to its encoderRun; otherwise a fast reap
	// would let followRung take the idle path without testing live-run
	// classification.
	deadline := time.Now().Add(window)
	for {
		sessions.mu.Lock()
		h := sessions.sessions[key]
		attached := h != nil && h.proc != nil && h.baseSegment == 20 && h.run != nil && h.run.waiting.Load() > 0
		sessions.mu.Unlock()
		if attached {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("init.mp4 finished before the segment-20 encoder exited: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("init.mp4 waiter never attached to the segment-20 encoder")
		}
		time.Sleep(time.Millisecond)
	}
	if _, err := releaseSeg20.Write([]byte{0}); err != nil {
		t.Fatalf("release seg20 encoder: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("init.mp4 after its encoder was replaced: %v", err)
	}
	if elapsed := time.Since(begin); elapsed >= window {
		t.Fatalf("init.mp4 took %v, want well inside its %v budget", elapsed, window)
	}
	transcoder.mu.Lock()
	starts := append([]int(nil), transcoder.starts...)
	transcoder.mu.Unlock()
	if !slices.Equal(starts, []int{0, 20, 0}) {
		t.Fatalf("starts = %v, want [0 20 0]", starts)
	}
}

// TestEnsureRungFollowDoesNotReplaceLiveEncoder covers the followRung gap in
// CORE-1256: if another request starts a live encoder between followRung's
// lock release and ensureRung's lock acquisition, ensureRung(..., true) must
// return errFollowLive without starting or replacing the live encoder.
func TestEnsureRungFollowDoesNotReplaceLiveEncoder(t *testing.T) {
	t.Parallel()
	g := governor.New()
	transcoder := &fakeTranscoder{holdChild: true}
	sessions := newTestSessions(t, transcoder, t.TempDir(), nil)
	sessions.SetGovernor(g)
	defer sessions.Close()
	key := SessionKey{SessionID: "session-follow-live", MediaID: "media-follow-live"}

	// Start a live encoder at segment 20 so segment 0 lies outside its window
	// and a non-follow ensureRung call would replace it.
	if _, err := filePath720(sessions, key, "720p/seg00020.m4s"); err != nil {
		t.Fatalf("seg20 start: %v", err)
	}
	session := registeredSession(t, sessions, key)
	rung, ok := session.rung("720p")
	if !ok {
		t.Fatal("720p rung missing from session ladder")
	}
	sessions.mu.Lock()
	liveProc := session.proc
	liveRun := session.run
	sessions.mu.Unlock()
	if liveProc == nil || liveRun == nil {
		t.Fatal("expected a live encoder after seg20 start")
	}
	started := transcoder.startCount()

	run, err := sessions.ensureRung(context.Background(), key, session, rung, 0, filepath.Join(session.dir, rung.ID, "seg00000.m4s"), true)
	if !errors.Is(err, errFollowLive) {
		t.Fatalf("ensureRung err = %v, want errFollowLive", err)
	}
	if run != nil {
		t.Fatalf("ensureRung run = %v, want nil", run)
	}
	if got := transcoder.startCount(); got != started {
		t.Fatalf("transcode starts = %d, want %d (follower replaced a live encoder)", got, started)
	}
	sessions.mu.Lock()
	sameLive := session.proc == liveProc && session.run == liveRun && session.baseSegment == 20
	sessions.mu.Unlock()
	if !sameLive {
		t.Fatal("follower disturbed the session's live encoder")
	}
	if got := g.ActiveTranscodes(); got != 1 {
		t.Fatalf("ActiveTranscodes = %d, want 1", got)
	}
}

type hardwareScriptedTranscoder struct {
	scriptedTranscoder
	rendMu     sync.Mutex
	renditions []ffmpeg.Rendition
	policy     ffmpeg.EncodePolicy
}

func (h *hardwareScriptedTranscoder) EncodePolicy() ffmpeg.EncodePolicy {
	return h.policy
}

func (h *hardwareScriptedTranscoder) SupportsTranscodeCodecUnder(policy ffmpeg.EncodePolicy, codec string) bool {
	return codec == "hevc" && !policy.SoftwareOnly && !policy.H264Only
}

func (h *hardwareScriptedTranscoder) SoftwareH264Under(policy ffmpeg.EncodePolicy) bool {
	return policy.SoftwareOnly
}

func (h *hardwareScriptedTranscoder) StartHLS(ctx context.Context, src, dir string, rendition ffmpeg.Rendition) (*ffmpeg.HLSProcess, error) {
	return h.StartHLSSegments(ctx, src, dir, 0, segmentSeconds, rendition)
}

func (h *hardwareScriptedTranscoder) StartHLSSegments(ctx context.Context, src, dir string, startSegment, segmentSecs int, rendition ffmpeg.Rendition) (*ffmpeg.HLSProcess, error) {
	h.rendMu.Lock()
	h.renditions = append(h.renditions, rendition)
	h.rendMu.Unlock()
	return h.scriptedTranscoder.StartHLSSegments(ctx, src, dir, startSegment, segmentSecs, rendition)
}

type captureWarnHandler struct {
	mu       sync.Mutex
	warnings []string
}

func (c *captureWarnHandler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= slog.LevelWarn
}

func (c *captureWarnHandler) Handle(_ context.Context, r slog.Record) error {
	if r.Level == slog.LevelWarn {
		c.mu.Lock()
		c.warnings = append(c.warnings, r.Message)
		c.mu.Unlock()
	}
	return nil
}

func (c *captureWarnHandler) WithAttrs([]slog.Attr) slog.Handler { return c }
func (c *captureWarnHandler) WithGroup(string) slog.Handler      { return c }

func TestHardwareCrashFallsBackToSoftwareOnImmediateRestart(t *testing.T) {
	prevLogger := slog.Default()
	capture := &captureWarnHandler{}
	slog.SetDefault(slog.New(capture))
	t.Cleanup(func() { slog.SetDefault(prevLogger) })

	transcoder := &hardwareScriptedTranscoder{}
	transcoder.start = func(n int, dir string, startSegment int) []string {
		if n == 0 {
			return []string{"sh", "-c", "echo 'vf#0:0 enc0:0:h264_qsv crash' >&2; exit 254"}
		}
		writeArtifact(t, dir, "init.mp4", []byte("init"))
		writeArtifact(t, dir, fmt.Sprintf("seg%05d.m4s", startSegment), mediaSegment())
		return []string{"sleep", "60"}
	}
	sessions := newTestSessions(t, transcoder, t.TempDir(), nil)
	defer sessions.Close()
	key := SessionKey{SessionID: "session-hw-fallback", MediaID: "media-hw-fallback"}

	path, err := filePath720(sessions, key, "720p/seg00000.m4s")
	if err != nil {
		t.Fatalf("seg00000 after hardware crash: %v", err)
	}
	if filepath.Base(path) != "seg00000.m4s" {
		t.Fatalf("path = %q, want seg00000.m4s", path)
	}

	// A later far seek on the same session stays in software.
	if _, err := filePath720(sessions, key, "720p/seg00020.m4s"); err != nil {
		t.Fatalf("seg00020 seek after fallback: %v", err)
	}

	transcoder.rendMu.Lock()
	renditions := append([]ffmpeg.Rendition(nil), transcoder.renditions...)
	transcoder.rendMu.Unlock()
	if len(renditions) != 3 {
		t.Fatalf("starts = %d, want 3 (crashed hw attempt 0, sw restart attempt 1, sw seek)", len(renditions))
	}
	if p0, ok := renditions[0].PinnedEncodePolicy(); !ok || p0.SoftwareOnly || renditions[0].SoftwareForced() {
		t.Fatalf("attempt 0 = SoftwareForced=%v policy=%+v (%v), want hardware-enabled start", renditions[0].SoftwareForced(), p0, ok)
	}
	for i := 1; i < len(renditions); i++ {
		p, ok := renditions[i].PinnedEncodePolicy()
		if !renditions[i].SoftwareForced() || renditions[i].HWAccel() != "" || !ok || !p.SoftwareOnly {
			t.Fatalf("attempt %d = SoftwareForced=%v hwAccel=%q policy=%+v (%v), want pure software", i, renditions[i].SoftwareForced(), renditions[i].HWAccel(), p, ok)
		}
	}

	capture.mu.Lock()
	warnings := append([]string(nil), capture.warnings...)
	capture.mu.Unlock()
	fallbackLogs := 0
	for _, msg := range warnings {
		if msg == "hardware live transcode failed; falling back to software encode" {
			fallbackLogs++
		}
	}
	if fallbackLogs != 1 {
		t.Fatalf("fallback warning logs = %d (%v), want 1", fallbackLogs, warnings)
	}
}
