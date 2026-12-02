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
// starting its own ffprobe; waiters counts them. The outcome is set when done
// closes.
type partProbeFlight struct {
	done    chan struct{}
	waiters int
	seconds float64
	outcome partProbeOutcome
}

// partProbeOutcome is how a Part probe ended.
type partProbeOutcome int

const (
	// partProbeDone: the probe ran against the captured generation; seconds
	// is its runtime, or 0 when it has none. Cached.
	partProbeDone partProbeOutcome = iota
	// partProbeCanceled: the leader's request ended first. It says nothing
	// about the file, so a live waiter probes again itself.
	partProbeCanceled
	// partProbeStale: the file changed under the probe, so the generation
	// every waiter captured is gone. Their attempt ends with the runtime
	// unknown rather than each re-probing a file it no longer describes.
	partProbeStale
)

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
		flight.waiters++
		return 0, flight, false
	}
	if c.flights == nil {
		c.flights = make(map[partDurationKey]*partProbeFlight)
	}
	flight = &partProbeFlight{done: make(chan struct{})}
	c.flights[key] = flight
	return 0, flight, true
}

// finish publishes a leader's result to its waiters. Only a completed probe
// is remembered.
func (c *partDurationCache) finish(key partDurationKey, flight *partProbeFlight, seconds float64, outcome partProbeOutcome, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.flights, key)
	if outcome == partProbeDone {
		if c.entries == nil || len(c.entries) >= partDurationCacheLimit {
			c.entries = make(map[partDurationKey]partDurationEntry)
		}
		c.entries[key] = partDurationEntry{seconds: seconds, at: now}
	}
	flight.seconds, flight.outcome = seconds, outcome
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

// partTiming is one Part file's probed runtime in seconds and its live size.
type partTiming struct {
	seconds float64
	size    int64
}

// deliverableParts returns parts with each Part's DurationSeconds and
// book-wide StartSeconds stamped (CORE-3636) when, and only when, every Part
// can be shown to direct-play for this client, so its selector is worth
// streaming. That needs an unencrypted Library, no selected subtitle track on
// a video item, a known runtime for every Part, and every later Part's own
// recorded codec evidence passing the same direct-play policy as the primary,
// bitrate included. Otherwise ok is false and the caller keeps the
// primary-only shape. primary is the negotiated primary file, which the
// decision itself judged on the Media row.
func (s *Service) deliverableParts(ctx context.Context, media store.Media, primary store.MediaFile, parts []PartInfo, profile CapabilityProfile, selectedSubtitleIndex *int, ov quirkOverlay) (_ []PartInfo, ok bool) {
	if len(parts) < 2 || s.selector == nil || s.sessions == nil {
		return nil, false
	}
	if media.Class != store.MediaClassAudio && (media.Class != store.MediaClassVideo || selectedSubtitleIndex != nil) {
		return nil, false
	}
	if encrypted, err := s.store.LibraryEncrypted(ctx, media.LibraryID); err != nil || encrypted {
		return nil, false
	}
	timings, ok := s.probePartTimings(ctx, parts)
	if !ok {
		return nil, false
	}
	for i, part := range parts {
		facts, file := media, part.file
		if part.file.ContentFingerprint != primary.ContentFingerprint {
			streams, err := s.store.MediaFileStreams(ctx, part.file.ContentFingerprint)
			if err != nil {
				return nil, false
			}
			facts, ok = laterPartFacts(media, part.file, streams)
			if !ok || unknownHeightBarred(facts, profile, true) {
				return nil, false
			}
			facts, file = withPartBitrate(facts, file, timings[i])
			if !directPlayEligible(facts, file, streams, profile, nil, ov) {
				return nil, false
			}
			continue
		}
		// The primary passed on the Media row; judge its bitrate again on its
		// own runtime, since a multi-Part row may carry the whole book's.
		streams, err := s.store.MediaFileStreams(ctx, part.file.ContentFingerprint)
		if err != nil {
			return nil, false
		}
		facts, file = withPartBitrate(facts, file, timings[i])
		if !directPlayEligible(facts, file, streams, profile, nil, ov) {
			return nil, false
		}
	}
	start := 0.0
	for i := range parts {
		duration := roundMillis(timings[i].seconds)
		offset := roundMillis(start)
		parts[i].DurationSeconds, parts[i].StartSeconds = &duration, &offset
		start += duration
	}
	return parts, true
}

// laterPartFacts describes a Part other than the primary from its own
// recorded streams. ok is false when the Part has no codec evidence of its
// own: a missing inventory must never inherit the primary's codec.
func laterPartFacts(media store.Media, file store.MediaFile, streams []store.MediaFileStream) (store.Media, bool) {
	facts := versionFacts(media, file, streams, false)
	if audioOnlyMedia(media) {
		audio, ok := firstAudioStream(streams)
		if !ok || audio.Codec == "" {
			return facts, false
		}
		facts.Codec = audio.Codec
		return facts, true
	}
	video, ok := primaryVideoStream(streams)
	return facts, ok && video.Codec != ""
}

// withPartBitrate makes estimatedSourceBitrate read a Part's average bitrate
// from its fractional runtime and live size: one second's worth of bytes,
// rounded up, so the estimate never falls below the true average.
func withPartBitrate(facts store.Media, file store.MediaFile, timing partTiming) (store.Media, store.MediaFile) {
	facts.DurationSeconds = 1
	file.SizeBytes = int64(math.Ceil(float64(timing.size) / timing.seconds))
	return facts, file
}

// probePartTimings is every Part's runtime and live size, or ok false when
// any runtime is unknown or ctx ends first. Runtimes are cached per file
// generation and probed under a service-wide limit; concurrent requests
// share one probe per generation, and a probe goroutine starts only once it
// holds a slot. A waiter whose leader's request ended probes again itself;
// a file that changed under a probe ends the attempt with its runtime unknown.
// The probes this request starts are canceled and have exited before it
// returns, so the Library operation it holds outlives them. Encrypted
// Libraries are never probed (deliverableParts checks first).
func (s *Service) probePartTimings(ctx context.Context, parts []PartInfo) ([]partTiming, bool) {
	prober, ok := s.sessions.transcoder.(durationProber)
	if !ok {
		return nil, false
	}
	timings := make([]partTiming, len(parts))
	sources := make([]sourceCapture, len(parts))
	pending := make([]int, 0, len(parts))
	for i := range parts {
		source := captureSource(parts[i].file.Path, nil, s.sessions.statSource)
		if parts[i].file.Path == "" || source.generation == "" || !source.info.Mode().IsRegular() {
			return nil, false
		}
		sources[i], timings[i].size = source, source.info.Size()
		pending = append(pending, i)
	}
	probeCtx, cancel := context.WithCancel(ctx)
	var owned sync.WaitGroup
	defer owned.Wait()
	defer cancel()
	type wait struct {
		part   int
		flight *partProbeFlight
		led    bool
	}
	for len(pending) > 0 {
		var waits []wait
		for _, i := range pending {
			if ctx.Err() != nil {
				return nil, false
			}
			key := partDurationKey{path: sources[i].path, generation: sources[i].generation}
			seconds, flight, leader := s.partDurations.begin(key, s.now())
			if flight == nil {
				if seconds <= 0 {
					return nil, false
				}
				timings[i].seconds = seconds
				continue
			}
			waits = append(waits, wait{part: i, flight: flight, led: leader})
			if !leader {
				continue
			}
			if err := s.partDurations.acquire(ctx); err != nil {
				s.partDurations.finish(key, flight, 0, s.partProbeEnded(sources[i]), s.now())
				return nil, false
			}
			owned.Add(1)
			go func() {
				defer owned.Done()
				defer s.partDurations.release()
				seconds, outcome := s.probePartDuration(probeCtx, prober, sources[i])
				s.partDurations.finish(key, flight, seconds, outcome, s.now())
			}()
		}
		pending = pending[:0]
		for _, w := range waits {
			select {
			case <-w.flight.done:
			case <-ctx.Done():
				return nil, false
			}
			switch {
			case w.flight.outcome == partProbeCanceled && !w.led:
				pending = append(pending, w.part)
			case w.flight.outcome != partProbeDone || w.flight.seconds <= 0:
				return nil, false
			default:
				timings[w.part].seconds = w.flight.seconds
			}
		}
	}
	return timings, true
}

// probePartDuration is one Part file's unrounded runtime in seconds, or 0 when
// it cannot be probed, and how the probe ended: stale when the file changed
// while it was probed, else canceled when the request ended first.
func (s *Service) probePartDuration(ctx context.Context, prober durationProber, source sourceCapture) (float64, partProbeOutcome) {
	probeCtx, cancel := context.WithTimeout(ctx, durationProbeTimeout)
	defer cancel()
	probe, err := prober.Probe(probeCtx, source.path)
	if outcome := s.partProbeEnded(source); outcome == partProbeStale || ctx.Err() != nil {
		return 0, outcome
	}
	seconds := 0.0
	if err == nil {
		seconds = probe.ExactDurationSeconds
		if seconds <= 0 {
			seconds = float64(probe.DurationSeconds)
		}
	}
	return max(seconds, 0), partProbeDone
}

// partProbeEnded is how a flight for source ends without a runtime: stale
// once the file has changed, which wins over its request ending, so no
// waiter retries a generation that is already gone; canceled otherwise.
func (s *Service) partProbeEnded(source sourceCapture) partProbeOutcome {
	if !source.matches(captureSource(source.path, nil, s.sessions.statSource)) {
		return partProbeStale
	}
	return partProbeCanceled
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

// roundMillis rounds seconds to the millisecond, so summed offsets carry no
// float noise on the wire.
func roundMillis(seconds float64) float64 {
	return math.Round(seconds*1000) / 1000
}
