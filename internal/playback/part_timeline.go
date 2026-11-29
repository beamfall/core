package playback

import (
	"context"
	"math"
	"sync"
	"time"

	"github.com/beamfall/core/internal/store"
)

const (
	// partProbeParallelism bounds the ffprobe runs the whole service has in
	// flight to time multi-Part Versions' Parts, across every playbackInfo.
	partProbeParallelism = 4
	// partDurationCacheLimit caps the remembered Part runtimes; the cache
	// resets when it fills.
	partDurationCacheLimit = 4096
)

// partDurationKey identifies one file generation: the live stat identity of
// the file at path, as the single-file duration probe keys it.
type partDurationKey struct {
	path, generation string
}

type partDurationEntry struct {
	seconds float64
	at      time.Time
}

// partProbeFlight is one in-flight probe of a file generation. Every request
// that needs the same generation while it runs waits for it instead of
// starting its own ffprobe.
type partProbeFlight struct {
	done    chan struct{}
	seconds float64
}

// partDurationCache remembers probed Part runtimes so a book is probed once,
// not on every playbackInfo. A miss (failed probe, no duration) is retried
// after durationProbeMissTTL. It also holds the service-wide probe slots and
// the in-flight probes, so concurrent requests share both.
type partDurationCache struct {
	mu      sync.Mutex
	entries map[partDurationKey]partDurationEntry
	flights map[partDurationKey]*partProbeFlight
	slots   chan struct{}
}

// begin returns a cached runtime (flight nil), or the flight to wait on. leader
// reports that the caller created the flight and must run the probe and
// finish it.
func (c *partDurationCache) begin(key partDurationKey, now time.Time) (seconds float64, flight *partProbeFlight, leader bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry, ok := c.entries[key]; ok && (entry.seconds > 0 || now.Sub(entry.at) < durationProbeMissTTL) {
		return entry.seconds, nil, false
	}
	if flight := c.flights[key]; flight != nil {
		return 0, flight, false
	}
	if c.flights == nil {
		c.flights = make(map[partDurationKey]*partProbeFlight)
	}
	flight = &partProbeFlight{done: make(chan struct{})}
	c.flights[key] = flight
	return 0, flight, true
}

// finish publishes a leader's result to its waiters and, when cacheable,
// remembers it.
func (c *partDurationCache) finish(key partDurationKey, flight *partProbeFlight, seconds float64, cacheable bool, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.flights, key)
	if cacheable {
		if c.entries == nil || len(c.entries) >= partDurationCacheLimit {
			c.entries = make(map[partDurationKey]partDurationEntry)
		}
		c.entries[key] = partDurationEntry{seconds: seconds, at: now}
	}
	flight.seconds = seconds
	close(flight.done)
}

// acquire takes one of the service-wide probe slots, or fails when ctx ends
// first.
func (c *partDurationCache) acquire(ctx context.Context) error {
	c.mu.Lock()
	if c.slots == nil {
		c.slots = make(chan struct{}, partProbeParallelism)
	}
	slots := c.slots
	c.mu.Unlock()
	select {
	case slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *partDurationCache) release() { <-c.slots }

// stampPartTimeline sets each Part's DurationSeconds and book-wide
// StartSeconds (CORE-3636) so a client can play a multi-Part Version as one
// timeline. Runtimes come from an on-demand probe of each Part's file, cached
// per file generation and shared by concurrent requests; a probe goroutine
// starts only once it holds a service-wide slot. A Part whose runtime is
// unknown carries neither field, and every later Part loses StartSeconds,
// since its offset is then unknown. An Encrypted Library's files are never
// probed, matching probedDuration. Mutates parts in place and returns them.
func (s *Service) stampPartTimeline(ctx context.Context, media store.Media, parts []PartInfo) []PartInfo {
	if len(parts) < 2 || s.sessions == nil || media.Class != store.MediaClassVideo && media.Class != store.MediaClassAudio {
		return parts
	}
	prober, ok := s.sessions.transcoder.(durationProber)
	if !ok {
		return parts
	}
	if encrypted, err := s.store.LibraryEncrypted(ctx, media.LibraryID); err != nil || encrypted {
		return parts
	}
	durations := make([]float64, len(parts))
	flights := make([]*partProbeFlight, len(parts))
	for i := range parts {
		source := captureSource(parts[i].file.Path, nil, s.sessions.statSource)
		if parts[i].file.Path == "" || source.generation == "" || !source.info.Mode().IsRegular() {
			continue
		}
		key := partDurationKey{path: source.path, generation: source.generation}
		seconds, flight, leader := s.partDurations.begin(key, s.now())
		if flight == nil {
			durations[i] = seconds
			continue
		}
		flights[i] = flight
		if !leader {
			continue
		}
		if err := s.partDurations.acquire(ctx); err != nil {
			s.partDurations.finish(key, flight, 0, false, s.now())
			continue
		}
		go func() {
			defer s.partDurations.release()
			seconds, cacheable := s.probePartDuration(ctx, prober, source)
			s.partDurations.finish(key, flight, seconds, cacheable, s.now())
		}()
	}
	for i, flight := range flights {
		if flight == nil {
			continue
		}
		select {
		case <-flight.done:
			durations[i] = flight.seconds
		case <-ctx.Done():
			return parts
		}
	}
	start, known := 0.0, true
	for i, seconds := range durations {
		if seconds <= 0 {
			known = false
			continue
		}
		duration := roundMillis(seconds)
		parts[i].DurationSeconds = &duration
		if known {
			offset := roundMillis(start)
			parts[i].StartSeconds = &offset
		}
		start += duration
	}
	return parts
}

// probePartDuration is one Part file's unrounded runtime in seconds, or 0 when
// it cannot be probed. cacheable is false when the request ended or the file
// changed while it was probed, so the result says nothing about the captured
// generation.
func (s *Service) probePartDuration(ctx context.Context, prober durationProber, source sourceCapture) (float64, bool) {
	probeCtx, cancel := context.WithTimeout(ctx, durationProbeTimeout)
	defer cancel()
	probe, err := prober.Probe(probeCtx, source.path)
	if ctx.Err() != nil || !source.matches(captureSource(source.path, nil, s.sessions.statSource)) {
		return 0, false
	}
	seconds := 0.0
	if err == nil {
		seconds = probe.ExactDurationSeconds
		if seconds <= 0 {
			seconds = float64(probe.DurationSeconds)
		}
	}
	return max(seconds, 0), true
}

// partsRuntimeSeconds is the summed runtime of the Parts whose runtime is
// known, rounded up to whole seconds, or 0 when none is.
func partsRuntimeSeconds(parts []PartInfo) int {
	total := 0.0
	for _, part := range parts {
		if part.DurationSeconds != nil {
			total += *part.DurationSeconds
		}
	}
	return int(math.Ceil(total))
}

// partsDirectPlayable reports whether every Part of a multi-Part Version
// direct-plays for this client (CORE-3636), each judged on its own file,
// streams and runtime: a later Part could carry a codec the client or a quirk
// denies, or exceed a bitrate cap the primary fits. Part selectors are only
// worth issuing when all of them pass. The primary file, which the decision
// itself judged on the Media row, is not judged again.
func (s *Service) partsDirectPlayable(ctx context.Context, media store.Media, primary store.MediaFile, parts []PartInfo, profile CapabilityProfile, ov quirkOverlay) (bool, error) {
	for _, part := range parts {
		if part.file.ContentFingerprint == primary.ContentFingerprint {
			continue
		}
		streams, err := s.store.MediaFileStreams(ctx, part.file.ContentFingerprint)
		if err != nil {
			return false, err
		}
		facts := versionFacts(media, part.file, streams, false)
		// An audio item's codec is its audio codec, which is the Part's own.
		if audio, ok := firstAudioStream(streams); ok && audioOnlyMedia(facts) && audio.Codec != "" {
			facts.Codec = audio.Codec
		}
		facts.DurationSeconds = 0
		if part.DurationSeconds != nil {
			facts.DurationSeconds = int(math.Ceil(*part.DurationSeconds))
		}
		if unknownHeightBarred(facts, profile, true) || !directPlayEligible(facts, part.file, streams, profile, nil, ov) {
			return false, nil
		}
	}
	return true, nil
}

// roundMillis rounds seconds to the millisecond, so summed offsets carry no
// float noise on the wire.
func roundMillis(seconds float64) float64 {
	return math.Round(seconds*1000) / 1000
}
