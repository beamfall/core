package playback

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
)

// partProbingTranscoder probes sub-second runtimes per path, counting probes.
type partProbingTranscoder struct {
	fakeTranscoder
	mu        sync.Mutex
	durations map[string]float64
	probes    map[string]int
}

func (p *partProbingTranscoder) Probe(_ context.Context, path string) (ffmpeg.Probe, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.probes[path]++
	return ffmpeg.Probe{ExactDurationSeconds: p.durations[path]}, nil
}

func (p *partProbingTranscoder) probeCount(path string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.probes[path]
}

// TestStampPartTimelineStopsOffsetsAtAnUnknownPart covers CORE-3636: Part
// runtimes are probed once per file and summed into book-wide starts, and a
// Part whose runtime is unknown leaves every later start unknown.
func TestStampPartTimelineStopsOffsetsAtAnUnknownPart(t *testing.T) {
	service, _, _ := capabilityTestService(t)
	prober := &partProbingTranscoder{
		durations: map[string]float64{"/books/1.mp3": 10.0004, "/books/3.mp3": 20.25},
		probes:    map[string]int{},
	}
	sessions := newTestSessions(t, prober, t.TempDir(), nil)
	defer sessions.Close()
	service.SetSessions(sessions)
	now := time.Unix(1000, 0)
	service.now = func() time.Time { return now }
	media := store.Media{LibraryID: "library-local", Class: store.MediaClassAudio}
	newParts := func() []PartInfo {
		var parts []PartInfo
		for i, path := range []string{"/books/1.mp3", "/books/2.mp3", "/books/3.mp3"} {
			parts = append(parts, PartInfo{Ordinal: i, file: store.MediaFile{Path: path, ContentFingerprint: path}})
		}
		return parts
	}

	parts := service.stampPartTimeline(t.Context(), media, newParts())
	if parts[0].DurationSeconds == nil || *parts[0].DurationSeconds != 10 || parts[0].StartSeconds == nil || *parts[0].StartSeconds != 0 {
		t.Fatalf("Part 0 timeline = %v/%v, want 10/0", parts[0].DurationSeconds, parts[0].StartSeconds)
	}
	if parts[1].DurationSeconds != nil || parts[1].StartSeconds != nil {
		t.Fatalf("unknown Part 1 timeline = %v/%v, want neither", parts[1].DurationSeconds, parts[1].StartSeconds)
	}
	if parts[2].DurationSeconds == nil || *parts[2].DurationSeconds != 20.25 || parts[2].StartSeconds != nil {
		t.Fatalf("Part 2 timeline = %v/%v, want duration 20.25 and no start", parts[2].DurationSeconds, parts[2].StartSeconds)
	}

	service.stampPartTimeline(t.Context(), media, newParts())
	if prober.probeCount("/books/1.mp3") != 1 || prober.probeCount("/books/2.mp3") != 1 {
		t.Fatalf("probes = %v, want each Part probed once while cached", prober.probes)
	}
	now = now.Add(durationProbeMissTTL)
	service.stampPartTimeline(t.Context(), media, newParts())
	if prober.probeCount("/books/1.mp3") != 1 || prober.probeCount("/books/2.mp3") != 2 {
		t.Fatalf("probes = %v, want only the missed Part reprobed after the miss TTL", prober.probes)
	}
}
