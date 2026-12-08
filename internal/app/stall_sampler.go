package app

import (
	"context"
	"time"

	"github.com/beamfall/core/internal/config"
	"github.com/beamfall/core/internal/hostmetrics"
	"github.com/beamfall/core/internal/playback"
	"github.com/beamfall/core/internal/stalldiag"
	"github.com/beamfall/core/internal/store"
)

// stallSessionSource is the store read the stall sampler times and walks.
type stallSessionSource interface {
	ActiveSessions(ctx context.Context, now time.Time, filter store.LibraryFilter) ([]store.ActiveSession, error)
}

// stallHostSource is the host metrics ring the sampler reads the newest
// sample from.
type stallHostSource interface {
	Samples() []hostmetrics.Sample
}

// stallPlaybackSource is the playback service's held decision and encoder
// state for one stream.
type stallPlaybackSource interface {
	PlayObservation(sessionID store.SessionID, mediaID store.MediaID) (playback.PlayObservation, bool)
	EncodeState(sessionID store.SessionID, mediaID store.MediaID) (playback.EncodeState, bool)
}

// stallSampler records one stall diagnosis tick per interval: host CPU and
// upload, how the server answered a store read, and each live stream's
// method, bitrate and encoder state (CORE-3842). Everything stays in the
// bounded in-memory recorder; nothing leaves the server.
type stallSampler struct {
	recorder *stalldiag.Recorder
	sessions stallSessionSource
	host     stallHostSource
	playback stallPlaybackSource
	now      func() time.Time
}

// stallRecorderConfig maps the bootstrap settings onto the recorder's.
func stallRecorderConfig(c config.StallDiagnosisConfig) stalldiag.Config {
	return stalldiag.Config{
		Enabled:        c.Enabled,
		Interval:       c.Interval,
		Retention:      c.Retention,
		UploadCapacity: c.UploadMbps * 1e6,
	}
}

// serverReadTimeout bounds the timed store read so a wedged store shows as a
// failed check instead of stalling the sampler.
const serverReadTimeout = 10 * time.Second

// Run samples until ctx ends. It returns at once when diagnosis is off.
func (s *stallSampler) Run(ctx context.Context) {
	if s == nil {
		return
	}
	cfg := s.recorder.Config()
	if !cfg.Enabled {
		return
	}
	ticker := time.NewTicker(cfg.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.sample(ctx)
		}
	}
}

func (s *stallSampler) sample(ctx context.Context) {
	now := s.now()
	tick := stalldiag.Tick{At: now}

	readCtx, cancel := context.WithTimeout(ctx, serverReadTimeout)
	started := time.Now()
	active, err := s.sessions.ActiveSessions(readCtx, now, store.LibraryFilter{AllLibraries: true, Revealed: true})
	latency := time.Since(started)
	cancel()
	if ctx.Err() != nil {
		return // shutting down; a cancelled read is not a server failure
	}
	tick.Server = stalldiag.Server{Known: true, OK: err == nil, Latency: latency}

	if s.host != nil {
		if samples := s.host.Samples(); len(samples) > 0 {
			last := samples[len(samples)-1]
			tick.Host = stalldiag.Host{
				CPUPercent:        last.CPUPercent,
				CPUKnown:          last.CPUKnown,
				SentBitsPerSecond: last.SentBytesPerSecond * 8,
				SentKnown:         true,
			}
		}
	}

	for _, a := range active {
		stream := stalldiag.StreamSample{Stream: stalldiag.StreamKey{SessionID: string(a.SessionID), MediaID: string(a.MediaID)}}
		if s.playback != nil {
			if seen, ok := s.playback.PlayObservation(a.SessionID, a.MediaID); ok {
				stream.Method, stream.BitsPerSecond, stream.Remote = seen.Method, seen.Bitrate, seen.Remote
			}
			if enc, ok := s.playback.EncodeState(a.SessionID, a.MediaID); ok {
				stream.EncodeSpeed, stream.EncodeSpeedKnown = enc.Speed, enc.SpeedKnown
				stream.EncodeLead, stream.EncodeLeadKnown = enc.Lead, enc.LeadKnown
				stream.EncoderPaused = enc.Paused
			}
		}
		tick.Streams = append(tick.Streams, stream)
	}
	s.recorder.Record(tick)
}
