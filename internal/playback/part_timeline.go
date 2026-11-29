package playback

import (
	"context"
	"math"
	"sync"
	"time"

	"github.com/beamfall/core/internal/store"
)

const (
	// partProbeParallelism bounds the concurrent ffprobe runs one playbackInfo
	// starts to time a multi-Part Version's Parts.
	partProbeParallelism = 4
	// partDurationCacheLimit caps the remembered Part runtimes; the cache
	// resets when it fills.
	partDurationCacheLimit = 4096
)

// partDurationKey identifies one file generation: the same bytes at the same
// path, size and modification time have the same runtime.
type partDurationKey struct {
	fingerprint, path string
	size, modTimeMS   int64
}

type partDurationEntry struct {
	seconds float64
	at      time.Time
}

// partDurationCache remembers probed Part runtimes so a book is probed once,
// not on every playbackInfo. A miss (failed probe, no duration) is retried
// after durationProbeMissTTL.
type partDurationCache struct {
	mu      sync.Mutex
	entries map[partDurationKey]partDurationEntry
}

func (c *partDurationCache) get(key partDurationKey, now time.Time) (float64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok || entry.seconds <= 0 && now.Sub(entry.at) >= durationProbeMissTTL {
		return 0, false
	}
	return entry.seconds, true
}

func (c *partDurationCache) put(key partDurationKey, seconds float64, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil || len(c.entries) >= partDurationCacheLimit {
		c.entries = make(map[partDurationKey]partDurationEntry)
	}
	c.entries[key] = partDurationEntry{seconds: seconds, at: now}
}

// stampPartTimeline sets each Part's DurationSeconds and book-wide
// StartSeconds (CORE-3636) so a client can play a multi-Part Version as one
// timeline. Runtimes come from an on-demand probe of each Part's file, cached
// per file generation. A Part whose runtime is unknown carries neither field,
// and every later Part loses StartSeconds, since its offset is then unknown.
// An Encrypted Library's files are never probed, matching probedDuration.
// Mutates parts in place and returns them.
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
	var wg sync.WaitGroup
	slots := make(chan struct{}, partProbeParallelism)
	for i := range parts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			durations[i] = s.partDuration(ctx, prober, parts[i].file)
		}()
	}
	wg.Wait()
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

// partDuration is one Part file's unrounded runtime in seconds, or 0 when it
// cannot be probed.
func (s *Service) partDuration(ctx context.Context, prober durationProber, file store.MediaFile) float64 {
	if file.Path == "" || ctx.Err() != nil {
		return 0
	}
	key := partDurationKey{fingerprint: file.ContentFingerprint, path: file.Path, size: file.SizeBytes, modTimeMS: file.ModTime.UnixMilli()}
	if seconds, ok := s.partDurations.get(key, s.now()); ok {
		return seconds
	}
	probeCtx, cancel := context.WithTimeout(ctx, durationProbeTimeout)
	defer cancel()
	probe, err := prober.Probe(probeCtx, file.Path)
	if ctx.Err() != nil {
		return 0
	}
	seconds := 0.0
	if err == nil {
		seconds = probe.ExactDurationSeconds
		if seconds <= 0 {
			seconds = float64(probe.DurationSeconds)
		}
	}
	s.partDurations.put(key, max(seconds, 0), s.now())
	return max(seconds, 0)
}

// roundMillis rounds seconds to the millisecond, so summed offsets carry no
// float noise on the wire.
func roundMillis(seconds float64) float64 {
	return math.Round(seconds*1000) / 1000
}
