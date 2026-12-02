package playback

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
)

// partProbingTranscoder probes sub-second runtimes per path, counting probes
// and the most it ever ran at once.
type partProbingTranscoder struct {
	fakeTranscoder
	mu        sync.Mutex
	durations map[string]float64
	probes    map[string]int
	delay     time.Duration
	// block, when set, makes the next probe signal it and then run until its
	// context ends.
	block chan struct{}
	// hold, when set, makes the next probe signal held and then run until
	// hold closes, finishing normally.
	hold, held chan struct{}
	running    int
	peak       int
}

func (p *partProbingTranscoder) Probe(ctx context.Context, path string) (ffmpeg.Probe, error) {
	p.mu.Lock()
	p.probes[path]++
	p.running++
	p.peak = max(p.peak, p.running)
	seconds, block, hold, held := p.durations[path], p.block, p.hold, p.held
	p.block, p.hold = nil, nil
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.running--
		p.mu.Unlock()
	}()
	if block != nil {
		// A blocked probe runs until its request's context ends, like an
		// ffprobe killed with the request.
		close(block)
		<-ctx.Done()
		return ffmpeg.Probe{}, ctx.Err()
	}
	if hold != nil {
		close(held)
		<-hold
	}
	time.Sleep(p.delay)
	return ffmpeg.Probe{ExactDurationSeconds: seconds}, nil
}

func (p *partProbingTranscoder) runningProbes() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.running
}

func (p *partProbingTranscoder) probeCount(path string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.probes[path]
}

// partFiles writes one real file per name, so Part runtimes key on the live
// file generation.
func partFiles(t *testing.T, names ...string) []string {
	t.Helper()
	dir := t.TempDir()
	var paths []string
	for _, name := range names {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	return paths
}

func partsFor(paths []string) []PartInfo {
	var parts []PartInfo
	for i, path := range paths {
		parts = append(parts, PartInfo{Ordinal: i, file: store.MediaFile{Path: path, ContentFingerprint: path}})
	}
	return parts
}

// awaitFlightWaiters returns once the in-flight probe of path's current
// generation has n waiters joined.
func awaitFlightWaiters(t *testing.T, service *Service, path string, n int) {
	t.Helper()
	key := partDurationKey{path: path, generation: captureSource(path, nil, service.sessions.statSource).generation}
	deadline := time.Now().Add(10 * time.Second)
	for {
		service.partDurations.mu.Lock()
		flight := service.partDurations.flights[key]
		joined := flight != nil && flight.waiters >= n
		service.partDurations.mu.Unlock()
		if joined {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no flight for %s with %d waiters", path, n)
		}
		time.Sleep(time.Millisecond)
	}
}

func partTimelineService(t *testing.T, prober *partProbingTranscoder) *Service {
	t.Helper()
	service, _, _ := capabilityTestService(t)
	sessions := newTestSessions(t, prober, t.TempDir(), nil)
	service.SetSessions(sessions)
	return service
}

// TestProbePartTimingsCachesRuntimesAndAnUnknownPartWithholdsAll covers
// CORE-3636: Part runtimes are probed once per file generation and cached,
// a Part whose runtime is unknown leaves the whole timing unknown, and a miss
// is reprobed only after durationProbeMissTTL.
func TestProbePartTimingsCachesRuntimesAndAnUnknownPartWithholdsAll(t *testing.T) {
	paths := partFiles(t, "1.mp3", "2.mp3", "3.mp3")
	prober := &partProbingTranscoder{
		// Keep the unknown Part last so it cannot cancel either known probe
		// before its runtime is cached.
		durations: map[string]float64{paths[0]: 10.0004, paths[1]: 20.25},
		probes:    map[string]int{},
	}
	service := partTimelineService(t, prober)
	now := time.Unix(1000, 0)
	service.now = func() time.Time { return now }

	if timings, ok := service.probePartTimings(t.Context(), partsFor(paths)); ok {
		t.Fatalf("timings = %v, want unknown while the last Part has no runtime", timings)
	}
	known := partsFor(paths[:2])
	timings, ok := service.probePartTimings(t.Context(), known)
	if !ok || timings[0].seconds != 10.0004 || timings[1].seconds != 20.25 || timings[0].size != int64(len("1.mp3")) {
		t.Fatalf("timings = %v/%v, want the probed runtimes and live sizes", timings, ok)
	}
	service.probePartTimings(t.Context(), partsFor(paths))
	if prober.probeCount(paths[0]) != 1 || prober.probeCount(paths[1]) != 1 || prober.probeCount(paths[2]) != 1 {
		t.Fatalf("probes = %v, want each Part probed once while cached", prober.probes)
	}
	now = now.Add(durationProbeMissTTL)
	service.probePartTimings(t.Context(), partsFor(paths))
	if prober.probeCount(paths[0]) != 1 || prober.probeCount(paths[1]) != 1 || prober.probeCount(paths[2]) != 2 {
		t.Fatalf("probes = %v, want only the missed Part reprobed after the miss TTL", prober.probes)
	}
}

// TestProbePartTimingsReprobesAReplacedPart covers CORE-3636: a Part file
// replaced in place is a new generation, so its cached runtime is not reused.
func TestProbePartTimingsReprobesAReplacedPart(t *testing.T) {
	paths := partFiles(t, "1.mp3", "2.mp3")
	prober := &partProbingTranscoder{durations: map[string]float64{paths[0]: 5, paths[1]: 7}, probes: map[string]int{}}
	service := partTimelineService(t, prober)
	service.probePartTimings(t.Context(), partsFor(paths))

	if err := os.WriteFile(paths[1], []byte("a longer replacement recording"), 0o600); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(paths[1], later, later); err != nil {
		t.Fatal(err)
	}
	prober.mu.Lock()
	prober.durations[paths[1]] = 9.5
	prober.mu.Unlock()
	timings, ok := service.probePartTimings(t.Context(), partsFor(paths))
	if !ok || timings[1].seconds != 9.5 || timings[1].size != int64(len("a longer replacement recording")) {
		t.Fatalf("replaced Part timing = %v/%v, want the new file's 9.5s and size", timings, ok)
	}
	if prober.probeCount(paths[0]) != 1 || prober.probeCount(paths[1]) != 2 {
		t.Fatalf("probes = %v, want only the replaced Part reprobed", prober.probes)
	}
}

// TestProbePartTimingsSharesProbesAcrossRequests covers CORE-3636: however
// many playbackInfo requests time Parts at once, the service runs at most
// partProbeParallelism probes, and requests needing the same file share one.
func TestProbePartTimingsSharesProbesAcrossRequests(t *testing.T) {
	var names []string
	for i := range 12 {
		names = append(names, fmt.Sprintf("%02d.mp3", i))
	}
	paths := partFiles(t, names...)
	prober := &partProbingTranscoder{durations: map[string]float64{}, probes: map[string]int{}, delay: 20 * time.Millisecond}
	for _, path := range paths {
		prober.durations[path] = 60
	}
	service := partTimelineService(t, prober)
	books := [][]string{paths[:6], paths[6:], paths[:6], paths[6:], paths[3:9]}
	var wg sync.WaitGroup
	for _, book := range books {
		wg.Go(func() {
			timings, ok := service.probePartTimings(t.Context(), partsFor(book))
			if !ok {
				t.Error("timings unknown, want every Part timed")
				return
			}
			for i, timing := range timings {
				if timing.seconds != 60 {
					t.Errorf("Part %d runtime = %v, want 60", i, timing.seconds)
				}
			}
		})
	}
	wg.Wait()
	for _, path := range paths {
		if got := prober.probeCount(path); got != 1 {
			t.Fatalf("%s probed %d times, want once across concurrent requests", filepath.Base(path), got)
		}
	}
	if prober.peak > partProbeParallelism {
		t.Fatalf("peak concurrent probes = %d, want at most %d service-wide", prober.peak, partProbeParallelism)
	}
}

// TestProbePartTimingsWaiterRetriesACanceledLeader covers CORE-3636: when the
// request leading a shared probe ends, its flight publishes nothing about the
// file; a live waiter probes again and gets the real runtime, never zero, and
// no zero is cached.
func TestProbePartTimingsWaiterRetriesACanceledLeader(t *testing.T) {
	paths := partFiles(t, "1.mp3", "2.mp3")
	started := make(chan struct{})
	prober := &partProbingTranscoder{durations: map[string]float64{paths[0]: 30, paths[1]: 40}, probes: map[string]int{}, block: started}
	service := partTimelineService(t, prober)
	parts := partsFor(paths[:1])

	leaderCtx, cancelLeader := context.WithCancel(t.Context())
	leaderDone := make(chan bool)
	go func() {
		_, ok := service.probePartTimings(leaderCtx, parts)
		leaderDone <- ok
	}()
	<-started
	waiterDone := make(chan []partTiming)
	go func() {
		timings, ok := service.probePartTimings(t.Context(), parts)
		if !ok {
			timings = nil
		}
		waiterDone <- timings
	}()
	// The waiter has joined the leader's flight before the leader is canceled.
	awaitFlightWaiters(t, service, paths[0], 1)
	cancelLeader()
	if <-leaderDone {
		t.Fatal("canceled leader reported timings, want unknown")
	}
	timings := <-waiterDone
	if len(timings) != 1 || timings[0].seconds != 30 {
		t.Fatalf("waiter timings = %v, want the real 30s runtime after retrying", timings)
	}
	if got := prober.probeCount(paths[0]); got != 2 {
		t.Fatalf("probes = %d, want the waiter to probe again after the leader ended", got)
	}
	service.partDurations.mu.Lock()
	entry := service.partDurations.entries[partDurationKey{path: paths[0], generation: captureSource(paths[0], nil, service.sessions.statSource).generation}]
	service.partDurations.mu.Unlock()
	if entry.seconds != 30 {
		t.Fatalf("cached runtime = %v, want 30 (a canceled probe caches nothing)", entry.seconds)
	}
}

// TestProbePartTimingsEndsTheAttemptWhenThePartChangesUnderTheProbe covers
// CORE-3636: when a Part's file is replaced while its shared probe runs, the
// generation every request captured is gone, so the leader and its waiters
// all end with the timing unknown (selectors withheld) after that one probe,
// instead of each waiter re-probing the replaced file in turn.
func TestProbePartTimingsEndsTheAttemptWhenThePartChangesUnderTheProbe(t *testing.T) {
	paths := partFiles(t, "1.mp3")
	hold, held := make(chan struct{}), make(chan struct{})
	prober := &partProbingTranscoder{durations: map[string]float64{paths[0]: 30}, probes: map[string]int{}, hold: hold, held: held}
	service := partTimelineService(t, prober)
	parts := partsFor(paths)

	const requests = 3
	results := make(chan bool, requests)
	go func() {
		_, ok := service.probePartTimings(t.Context(), parts)
		results <- ok
	}()
	<-held
	for range requests - 1 {
		go func() {
			_, ok := service.probePartTimings(t.Context(), parts)
			results <- ok
		}()
	}
	awaitFlightWaiters(t, service, paths[0], requests-1)
	if err := os.WriteFile(paths[0], []byte("a replacement recording"), 0o600); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(paths[0], later, later); err != nil {
		t.Fatal(err)
	}
	close(hold)
	for range requests {
		if <-results {
			t.Fatal("a request timed a Part that changed under its probe, want unknown")
		}
	}
	if got := prober.probeCount(paths[0]); got != 1 {
		t.Fatalf("probes = %d, want the one stale probe and no waiter re-probing", got)
	}
}

// TestProbePartTimingsStaleWinsOverACanceledLeader covers CORE-3636: when the
// leading request ends after its Part's file was replaced, the flight ends
// stale rather than canceled, so its waiter does not retry the generation it
// captured and probe the replaced file a second time.
func TestProbePartTimingsStaleWinsOverACanceledLeader(t *testing.T) {
	paths := partFiles(t, "1.mp3")
	started := make(chan struct{})
	prober := &partProbingTranscoder{durations: map[string]float64{paths[0]: 30}, probes: map[string]int{}, block: started}
	service := partTimelineService(t, prober)
	parts := partsFor(paths)

	leaderCtx, cancelLeader := context.WithCancel(t.Context())
	results := make(chan bool, 2)
	go func() {
		_, ok := service.probePartTimings(leaderCtx, parts)
		results <- ok
	}()
	<-started
	go func() {
		_, ok := service.probePartTimings(t.Context(), parts)
		results <- ok
	}()
	awaitFlightWaiters(t, service, paths[0], 1)
	if err := os.WriteFile(paths[0], []byte("a replacement recording"), 0o600); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(paths[0], later, later); err != nil {
		t.Fatal(err)
	}
	cancelLeader()
	for range 2 {
		if <-results {
			t.Fatal("a request timed a Part that changed under its probe, want unknown")
		}
	}
	if got := prober.probeCount(paths[0]); got != 1 {
		t.Fatalf("probes = %d, want the one probe and no waiter retrying the gone generation", got)
	}
}

// TestProbePartTimingsWaitsForItsProbesOnCancel covers CORE-3636: a request
// that ends mid-probe cancels the probes it started and returns only once
// they have exited, so the Library operation it holds outlives them.
func TestProbePartTimingsWaitsForItsProbesOnCancel(t *testing.T) {
	paths := partFiles(t, "1.mp3", "2.mp3")
	started := make(chan struct{})
	prober := &partProbingTranscoder{durations: map[string]float64{paths[1]: 5}, probes: map[string]int{}, block: started, delay: 50 * time.Millisecond}
	service := partTimelineService(t, prober)
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		<-started
		cancel()
	}()
	if timings, ok := service.probePartTimings(ctx, partsFor(paths)); ok {
		t.Fatalf("timings = %v, want unknown after cancellation", timings)
	}
	if got := prober.runningProbes(); got != 0 {
		t.Fatalf("running probes after return = %d, want 0", got)
	}
}

// TestPartBitrateUsesTheFractionalRuntime covers CORE-3636: a Part's bitrate
// is judged on its exact runtime, so a 1.1s Part over the cap is refused
// even though a whole-second runtime would have halved its estimate.
func TestPartBitrateUsesTheFractionalRuntime(t *testing.T) {
	profile := CapabilityProfile{
		Containers:  []string{"mp4"},
		VideoCodecs: []VideoCodecCap{{Codec: "h264", MaxBitrate: 8_000_000}},
	}
	media := store.Media{Class: store.MediaClassVideo, Container: "mp4", Codec: "h264", VideoHeight: 720}
	streams := []store.MediaFileStream{{Index: 0, Type: "video", Codec: "h264"}}
	// 1,375,000 bytes over 1.1s is 10 Mb/s; over a rounded-up 2s it would
	// read as 5.5 Mb/s, under the cap.
	facts, file := withPartBitrate(media, store.MediaFile{}, partTiming{seconds: 1.1, size: 1_375_000})
	if got := estimatedSourceBitrate(facts, file); got != 10_000_000 {
		t.Fatalf("bitrate = %d, want 10000000", got)
	}
	if directPlayEligible(facts, file, streams, profile, nil, quirkOverlay{}) {
		t.Fatal("1.1s Part at 10 Mb/s direct-plays under an 8 Mb/s cap, want refused")
	}
	facts, file = withPartBitrate(media, store.MediaFile{}, partTiming{seconds: 1.1, size: 1_000_000})
	if !directPlayEligible(facts, file, streams, profile, nil, quirkOverlay{}) {
		t.Fatal("1.1s Part at 7.3 Mb/s refused under an 8 Mb/s cap, want direct play")
	}
}
