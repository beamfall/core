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
	running   int
	peak      int
}

func (p *partProbingTranscoder) Probe(_ context.Context, path string) (ffmpeg.Probe, error) {
	p.mu.Lock()
	p.probes[path]++
	p.running++
	p.peak = max(p.peak, p.running)
	seconds := p.durations[path]
	p.mu.Unlock()
	time.Sleep(p.delay)
	p.mu.Lock()
	p.running--
	p.mu.Unlock()
	return ffmpeg.Probe{ExactDurationSeconds: seconds}, nil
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

func partTimelineService(t *testing.T, prober *partProbingTranscoder) *Service {
	t.Helper()
	service, _, _ := capabilityTestService(t)
	sessions := newTestSessions(t, prober, t.TempDir(), nil)
	service.SetSessions(sessions)
	return service
}

// TestStampPartTimelineStopsOffsetsAtAnUnknownPart covers CORE-3636: Part
// runtimes are probed once per file and summed into book-wide starts, and a
// Part whose runtime is unknown leaves every later start unknown.
func TestStampPartTimelineStopsOffsetsAtAnUnknownPart(t *testing.T) {
	paths := partFiles(t, "1.mp3", "2.mp3", "3.mp3")
	prober := &partProbingTranscoder{
		durations: map[string]float64{paths[0]: 10.0004, paths[2]: 20.25},
		probes:    map[string]int{},
	}
	service := partTimelineService(t, prober)
	now := time.Unix(1000, 0)
	service.now = func() time.Time { return now }
	media := store.Media{LibraryID: "library-local", Class: store.MediaClassAudio}

	parts := service.stampPartTimeline(t.Context(), media, partsFor(paths))
	if parts[0].DurationSeconds == nil || *parts[0].DurationSeconds != 10 || parts[0].StartSeconds == nil || *parts[0].StartSeconds != 0 {
		t.Fatalf("Part 0 timeline = %v/%v, want 10/0", parts[0].DurationSeconds, parts[0].StartSeconds)
	}
	if parts[1].DurationSeconds != nil || parts[1].StartSeconds != nil {
		t.Fatalf("unknown Part 1 timeline = %v/%v, want neither", parts[1].DurationSeconds, parts[1].StartSeconds)
	}
	if parts[2].DurationSeconds == nil || *parts[2].DurationSeconds != 20.25 || parts[2].StartSeconds != nil {
		t.Fatalf("Part 2 timeline = %v/%v, want duration 20.25 and no start", parts[2].DurationSeconds, parts[2].StartSeconds)
	}
	if got := partsRuntimeSeconds(parts); got != 31 {
		t.Fatalf("known runtime = %d, want 31 (10 + 20.25, rounded up)", got)
	}

	service.stampPartTimeline(t.Context(), media, partsFor(paths))
	if prober.probeCount(paths[0]) != 1 || prober.probeCount(paths[1]) != 1 {
		t.Fatalf("probes = %v, want each Part probed once while cached", prober.probes)
	}
	now = now.Add(durationProbeMissTTL)
	service.stampPartTimeline(t.Context(), media, partsFor(paths))
	if prober.probeCount(paths[0]) != 1 || prober.probeCount(paths[1]) != 2 {
		t.Fatalf("probes = %v, want only the missed Part reprobed after the miss TTL", prober.probes)
	}
}

// TestStampPartTimelineReprobesAReplacedPart covers CORE-3636: a Part file
// replaced in place is a new generation, so its cached runtime is not reused.
func TestStampPartTimelineReprobesAReplacedPart(t *testing.T) {
	paths := partFiles(t, "1.mp3", "2.mp3")
	prober := &partProbingTranscoder{durations: map[string]float64{paths[0]: 5, paths[1]: 7}, probes: map[string]int{}}
	service := partTimelineService(t, prober)
	media := store.Media{LibraryID: "library-local", Class: store.MediaClassAudio}
	service.stampPartTimeline(t.Context(), media, partsFor(paths))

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
	parts := service.stampPartTimeline(t.Context(), media, partsFor(paths))
	if parts[1].DurationSeconds == nil || *parts[1].DurationSeconds != 9.5 {
		t.Fatalf("replaced Part runtime = %v, want the new file's 9.5", parts[1].DurationSeconds)
	}
	if prober.probeCount(paths[0]) != 1 || prober.probeCount(paths[1]) != 2 {
		t.Fatalf("probes = %v, want only the replaced Part reprobed", prober.probes)
	}
}

// TestStampPartTimelineSharesProbesAcrossRequests covers CORE-3636: however
// many playbackInfo requests time Parts at once, the service runs at most
// partProbeParallelism probes, and requests needing the same file share one.
func TestStampPartTimelineSharesProbesAcrossRequests(t *testing.T) {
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
	media := store.Media{LibraryID: "library-local", Class: store.MediaClassAudio}
	books := [][]string{paths[:6], paths[6:], paths[:6], paths[6:], paths[3:9]}
	var wg sync.WaitGroup
	for _, book := range books {
		wg.Go(func() {
			parts := service.stampPartTimeline(t.Context(), media, partsFor(book))
			for i, part := range parts {
				if part.StartSeconds == nil || *part.StartSeconds != float64(60*i) {
					t.Errorf("Part %d start = %v, want %d", i, part.StartSeconds, 60*i)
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
