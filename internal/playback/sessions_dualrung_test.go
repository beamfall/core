package playback

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/governor"
)

// liveProc is the session's live process and the rungs it emits.
func liveProc(s *Sessions, key SessionKey) (*ffmpeg.HLSProcess, string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session := s.sessions[key]
	return session.proc, session.currentRung, session.pairRung
}

// dualRungSource is a long, cheap H.264 + AAC source: long enough that the
// live process is still encoding when a test inspects it, and a 1280x720
// probe gives the session a 720p and 480p ladder.
func dualRungSource(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is required")
	}
	return makeGOPSource(t, "dual-rung.mp4", 2, 1, 600)
}

const dualRungSeconds = 600

func requireSegment(t *testing.T, path string) {
	t.Helper()
	if info, err := os.Stat(path); err != nil || info.Size() == 0 {
		t.Fatalf("segment %s: %v", path, err)
	}
}

// TestDualRungProductionRunnerEmitsBothRungsFromOneProcess drives the real
// runner (CORE-0025): the first 720p request starts one confined, uploaded
// process that also emits 480p, and a switch to 480p is served by that same
// process under the same governor lease.
func TestDualRungProductionRunnerEmitsBothRungsFromOneProcess(t *testing.T) {
	src := dualRungSource(t)
	g := governor.New()
	sessions := newTestSessions(t, ffmpeg.New(), t.TempDir(), nil)
	sessions.SetGovernor(g)
	defer sessions.Close()
	key := SessionKey{SessionID: "dual-rung", MediaID: "dual-rung-media"}

	first, err := sessions.FilePath(context.Background(), key, src, dualRungSeconds, 1280, 720, false, "720p/seg00000.m4s")
	if err != nil {
		t.Fatal(err)
	}
	requireSegment(t, first)
	proc, current, pair := liveProc(sessions, key)
	if proc == nil || current != "720p" || pair != "480p" {
		t.Fatalf("live process = %v rungs (%q, %q), want one process emitting 720p and 480p", proc != nil, current, pair)
	}
	if got := g.ActiveTranscodes(); got != 1 {
		t.Fatalf("ActiveTranscodes = %d, want 1", got)
	}

	switched, err := sessions.FilePath(context.Background(), key, src, dualRungSeconds, 1280, 720, false, "480p/seg00001.m4s")
	if err != nil {
		t.Fatal(err)
	}
	requireSegment(t, switched)
	requireSegment(t, filepath.Join(filepath.Dir(switched), "init.mp4"))
	after, current, pair := liveProc(sessions, key)
	if after != proc || current != "720p" || pair != "480p" {
		t.Fatalf("480p switch replaced the process (same=%v, rungs %q, %q)", after == proc, current, pair)
	}
	if got := g.ActiveTranscodes(); got != 1 {
		t.Fatalf("ActiveTranscodes after switch = %d, want 1", got)
	}
}

func TestHLSOnDemandSwitchesWithoutPairing(t *testing.T) {
	src := dualRungSource(t)
	g := governor.New()
	sessions, err := NewSessions(ffmpeg.New(), t.TempDir(), time.Now, WithHLSOnDemand(true))
	if err != nil {
		t.Fatal(err)
	}
	defer sessions.Close()
	sessions.SetScratchBudget(0, 1)
	sessions.SetGovernor(g)
	key := SessionKey{SessionID: "on-demand", MediaID: "on-demand-media"}
	get := func(name string) string {
		t.Helper()
		path, err := sessions.FilePath(t.Context(), key, src, dualRungSeconds, 1280, 720, false, name)
		if err != nil {
			t.Fatal(err)
		}
		requireSegment(t, path)
		return path
	}
	master, err := os.ReadFile(get("master.m3u8"))
	if err != nil {
		t.Fatal(err)
	}
	var previous *ffmpeg.HLSProcess
	for i, id := range []string{"720p", "480p"} {
		if !strings.Contains(string(master), id+"/") {
			t.Fatalf("missing %s in %s", id, master)
		}
		// Initialization and media uploads can complete independently.
		get(id + "/" + initSegmentName)
		get(fmt.Sprintf("%s/seg%05d.m4s", id, i))
		proc, current, pair := liveProc(sessions, key)
		if proc == nil || proc == previous || current != id || pair != "" {
			t.Fatalf("wanted new %s encoder alone, got current=%q pair=%q replaced=%v", id, current, pair, proc != previous)
		}
		if got := g.ActiveTranscodes(); got != 1 {
			t.Fatalf("active transcodes = %d, want 1", got)
		}
		previous = proc
	}
}

// TestDualRungThirdRungReplacesTheProcess requests a rung the dual-rung
// process does not emit (CORE-0025): the old process is stopped and its lease
// released, exactly one new process holds one lease, and its argv carries the
// new rung and its upward pair.
func TestDualRungThirdRungReplacesTheProcess(t *testing.T) {
	src := dualRungSource(t)
	real, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is required")
	}
	argvLog := filepath.Join(t.TempDir(), "argv.log")
	bin := t.TempDir()
	script := "#!/bin/sh\nprintf '#start' >>'" + argvLog + "'\nfor a in \"$@\"; do printf ' %s' \"$a\"; done >>'" + argvLog + "'\necho >>'" + argvLog + "'\nexec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "ffmpeg"), []byte(script), 0o700); err != nil { // #nosec G306 -- the test's own executable wrapper
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	g := governor.New()
	sessions := newTestSessions(t, ffmpeg.New(), t.TempDir(), nil)
	sessions.SetGovernor(g)
	defer sessions.Close()
	key := SessionKey{SessionID: "dual-rung-third", MediaID: "dual-rung-third-media"}

	// A 1080p request pairs 1080p with 720p; 480p is the third rung.
	first, err := sessions.FilePath(context.Background(), key, src, dualRungSeconds, 1920, 1080, false, "1080p/seg00000.m4s")
	if err != nil {
		t.Fatal(err)
	}
	requireSegment(t, first)
	old, current, pair := liveProc(sessions, key)
	if old == nil || current != "1080p" || pair != "720p" {
		t.Fatalf("first process = %v rungs (%q, %q), want 1080p paired with 720p", old != nil, current, pair)
	}
	if got := g.ActiveTranscodes(); got != 1 {
		t.Fatalf("ActiveTranscodes before the switch = %d, want 1", got)
	}

	// The neighbour rung is a file switch on the same process.
	if _, err := sessions.FilePath(context.Background(), key, src, dualRungSeconds, 1920, 1080, false, "720p/seg00001.m4s"); err != nil {
		t.Fatal(err)
	}
	if same, _, _ := liveProc(sessions, key); same != old {
		t.Fatal("the paired rung replaced the process")
	}

	third, err := sessions.FilePath(context.Background(), key, src, dualRungSeconds, 1920, 1080, false, "480p/seg00000.m4s")
	if err != nil {
		t.Fatal(err)
	}
	requireSegment(t, third)
	// Running only reports a started child, so the stop is the owner's
	// request, joined through Wait.
	if !old.StopRequested() {
		t.Fatal("the old dual-rung process was not asked to stop on the third-rung switch")
	}
	exited := make(chan struct{})
	go func() { _ = old.Wait(); close(exited) }()
	select {
	case <-exited:
	case <-time.After(10 * time.Second):
		t.Fatal("the old dual-rung process is still alive after the third-rung switch")
	}
	replacement, current, pair := liveProc(sessions, key)
	if replacement == nil || replacement == old || current != "480p" || pair != "720p" {
		t.Fatalf("replacement = %v (new=%v), rungs (%q, %q), want a new process emitting 480p paired with 720p", replacement != nil, replacement != old, current, pair)
	}
	if got := g.ActiveTranscodes(); got != 1 {
		t.Fatalf("ActiveTranscodes after the third-rung switch = %d, want 1 lease", got)
	}

	logged, err := os.ReadFile(argvLog) // #nosec G304 -- the test's own scratch file
	if err != nil {
		t.Fatal(err)
	}
	var launches []string
	for _, line := range strings.Split(string(logged), "\n") {
		if strings.HasPrefix(line, "#start") && strings.Contains(line, "-i") {
			launches = append(launches, line)
		}
	}
	if len(launches) < 2 {
		t.Fatalf("encoder launches = %d, want the dual-rung process and its replacement:\n%s", len(launches), logged)
	}
	// The argv names rungs by their scale height and bitrate, not by ID.
	last := launches[len(launches)-1]
	for _, want := range []string{`scale=-2:min(ih\,480)[v0]`, `scale=-2:min(ih\,720)[v1]`, "-maxrate 1500k", "-maxrate 4000k"} {
		if !strings.Contains(last, want) {
			t.Fatalf("replacement argv lacks %q (480p with its 720p pair): %s", want, last)
		}
	}
	if strings.Contains(last, `min(ih\,1080)`) || strings.Contains(last, "-maxrate 8000k") {
		t.Fatalf("replacement argv still carries the old 1080p rung: %s", last)
	}
}

// TestDualRungProductionRunnerLowestRungPairsUpward pairs the lowest rung
// with the rung above it.
func TestDualRungProductionRunnerLowestRungPairsUpward(t *testing.T) {
	src := dualRungSource(t)
	sessions := newTestSessions(t, ffmpeg.New(), t.TempDir(), nil)
	defer sessions.Close()
	key := SessionKey{SessionID: "dual-rung-low", MediaID: "dual-rung-low-media"}

	path, err := sessions.FilePath(context.Background(), key, src, dualRungSeconds, 1280, 720, false, "480p/seg00000.m4s")
	if err != nil {
		t.Fatal(err)
	}
	requireSegment(t, path)
	if proc, current, pair := liveProc(sessions, key); proc == nil || current != "480p" || pair != "720p" {
		t.Fatalf("live process = %v rungs (%q, %q), want 480p paired with 720p", proc != nil, current, pair)
	}
}

// TestDualRungProductionRunnerFallsBackWhenPairUploadFails breaks the pair
// rung's upload: the paired process fails, the session turns pairing off,
// and the next encoder serves the requested rung alone.
func TestDualRungProductionRunnerFallsBackWhenPairUploadFails(t *testing.T) {
	src := dualRungSource(t)
	sessions := newTestSessions(t, ffmpeg.New(), t.TempDir(), nil)
	defer sessions.Close()
	key := SessionKey{SessionID: "dual-rung-fallback", MediaID: "dual-rung-fallback-media"}

	first, err := sessions.FilePath(context.Background(), key, src, dualRungSeconds, 1280, 720, false, "720p/seg00000.m4s")
	if err != nil {
		t.Fatal(err)
	}
	proc, _, pair := liveProc(sessions, key)
	if proc == nil || pair != "480p" {
		t.Fatalf("first process pair = %q, want 480p", pair)
	}
	proc.Stop()
	waitForNoLiveProc(t, sessions, key)

	// Nothing can be published into a missing rung dir, so the restarted
	// process's 480p upload fails.
	rungDir := filepath.Dir(first)
	if err := os.RemoveAll(filepath.Join(filepath.Dir(rungDir), "480p")); err != nil {
		t.Fatal(err)
	}
	const far = "720p/seg00040.m4s"
	var served string
	deadline := time.Now().Add(30 * time.Second)
	for served == "" {
		path, err := sessions.FilePath(context.Background(), key, src, dualRungSeconds, 1280, 720, false, far)
		if err == nil {
			served = path
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("720p after a failed pair upload: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	requireSegment(t, served)
	sessions.mu.Lock()
	pairOff := sessions.sessions[key].pairOff
	sessions.mu.Unlock()
	if !pairOff {
		t.Fatal("pairOff = false after the pair upload failed")
	}
	if proc, current, pair := liveProc(sessions, key); proc != nil && (current != "720p" || pair != "") {
		t.Fatalf("restarted process rungs (%q, %q), want 720p alone", current, pair)
	}
}

func waitForNoLiveProc(t *testing.T, s *Sessions, key SessionKey) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if proc, _, _ := liveProc(s, key); proc == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("live process was not reaped")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestSegmentMemoryEvictsPairRungBehindPlayhead releases the pair rung's
// memory-held segments with the served rung's: a two-rung process uploads
// both, and the viewer fetches only one.
func TestSegmentMemoryEvictsPairRungBehindPlayhead(t *testing.T) {
	t.Parallel()
	sessions, _, mem := newMemorySessions(t, 1<<20, 1<<20, 30)
	key := SessionKey{SessionID: "session-default", MediaID: "media-alpha"}
	openSegment(t, sessions, key, 0)
	sessions.mu.Lock()
	h := sessions.sessions[key]
	h.pairRung = "480p" // as a paired start records it
	pairDir := filepath.Join(h.mediaDir(), "480p")
	sessions.mu.Unlock()
	for i := range 30 {
		if _, err := mem.Put(filepath.Dir(pairDir), filepath.Join(pairDir, fmt.Sprintf("seg%05d.m4s", i)), []byte("m4s")); err != nil {
			t.Fatal(err)
		}
	}
	for segment := 1; segment < 20; segment++ {
		openSegment(t, sessions, key, segment)
	}
	keep := 19 - memoryRewindSegments
	if mem.Has(filepath.Join(pairDir, fmt.Sprintf("seg%05d.m4s", keep-1))) {
		t.Fatalf("pair segment %d behind the rewind window is still held", keep-1)
	}
	if !mem.Has(filepath.Join(pairDir, fmt.Sprintf("seg%05d.m4s", keep))) {
		t.Fatalf("pair segment %d inside the rewind window was released", keep)
	}
}

type depthProber []ffmpeg.ProbeStream

func (p depthProber) Probe(context.Context, string) (ffmpeg.Probe, error) {
	return ffmpeg.Probe{Streams: p}, nil
}

func TestLiveHEVCDepthRecoveryPreservesSessionIdentity(t *testing.T) {
	signal := VideoSignal{Codec: "hevc", Profile: "Main 10", ColorTransfer: "smpte2084", DoViProfile: 8, DoViBLCompatID: 1}
	stream := ffmpeg.ProbeStream{Type: "video", Codec: "hevc", Profile: "Main 10", BitDepth: 10}
	session := &hlsSession{sourceVideo: signal, burnSubtitleIndex: -1}
	session.verifiedVideoDepth = probeMissingVideoDepth(t.Context(), depthProber{stream}, "sample.mkv", signal)
	session = promoteReservation(&hlsSession{}, session)
	if session.rendition(Rung{Codec: "h264"}).SourceVideoBitDepth != 10 || session.sourceVideo != signal {
		t.Fatal("expected verified depth on the encoder only")
	}
	for _, p := range []depthProber{{stream, stream}, {{Type: "video", AttachedPicture: true}, stream}, {{Type: "video", Codec: "hevc", Profile: "Main", BitDepth: 10}}} {
		if probeMissingVideoDepth(t.Context(), p, "sample.mkv", signal) != 0 {
			t.Fatal("accepted ambiguous or mismatched video")
		}
	}
}
