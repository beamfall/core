package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/beamfall/core/internal/config"
	"github.com/beamfall/core/internal/hostmetrics"
	"github.com/beamfall/core/internal/playback"
	"github.com/beamfall/core/internal/stalldiag"
	"github.com/beamfall/core/internal/store"
)

type fakeStallSessions struct {
	active []store.ActiveSession
	err    error
	filter store.LibraryFilter
}

func (f *fakeStallSessions) ActiveSessions(_ context.Context, _ time.Time, filter store.LibraryFilter) ([]store.ActiveSession, error) {
	f.filter = filter
	return f.active, f.err
}

type fakeStallHost []hostmetrics.Sample

func (f fakeStallHost) Samples() []hostmetrics.Sample { return f }

type fakeStallPlayback struct{}

func (fakeStallPlayback) PlayObservation(sessionID store.SessionID, _ store.MediaID) (playback.PlayObservation, bool) {
	if sessionID != "s1" {
		return playback.PlayObservation{}, false
	}
	return playback.PlayObservation{Method: "transcode", Bitrate: 8_000_000, Remote: true}, true
}

func (fakeStallPlayback) EncodeState(sessionID store.SessionID, _ store.MediaID) (playback.EncodeState, bool) {
	if sessionID != "s1" {
		return playback.EncodeState{}, false
	}
	return playback.EncodeState{Speed: 0.7, SpeedKnown: true, Lead: 4 * time.Second, LeadKnown: true}, true
}

func TestStallSamplerRecordsTick(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	rec := stalldiag.NewRecorder(stallRecorderConfig(config.StallDiagnosisConfig{Enabled: true, Interval: 15 * time.Second, Retention: time.Hour, UploadMbps: 20}))
	sessions := &fakeStallSessions{active: []store.ActiveSession{
		{SessionID: "s1", MediaID: "m1"},
		{SessionID: "s2", MediaID: "m2"},
	}}
	s := &stallSampler{
		recorder: rec,
		sessions: sessions,
		host: fakeStallHost{
			{CPUPercent: 10, CPUKnown: true},
			{CPUPercent: 92, CPUKnown: true, SentBytesPerSecond: 2_000_000},
		},
		playback: fakeStallPlayback{},
		now:      func() time.Time { return at },
	}
	s.sample(context.Background())

	if !sessions.filter.AllLibraries {
		t.Fatalf("sampler read sessions with filter %+v, want every Library", sessions.filter)
	}
	ticks := rec.Timeline(at).Ticks
	if len(ticks) != 1 {
		t.Fatalf("ticks = %d, want 1", len(ticks))
	}
	tk := ticks[0]
	if !tk.At.Equal(at) || !tk.Server.Known || !tk.Server.OK {
		t.Fatalf("tick time/server = %v %+v", tk.At, tk.Server)
	}
	if tk.Host.CPUPercent != 92 || !tk.Host.CPUKnown || tk.Host.SentBitsPerSecond != 16_000_000 || !tk.Host.SentKnown {
		t.Fatalf("host = %+v, want the newest sample in bits", tk.Host)
	}
	if len(tk.Streams) != 2 {
		t.Fatalf("streams = %+v", tk.Streams)
	}
	got := tk.Streams[0]
	want := stalldiag.StreamSample{
		Stream: stalldiag.StreamKey{SessionID: "s1", MediaID: "m1"}, Remote: true, Method: "transcode", BitsPerSecond: 8_000_000,
		EncodeSpeed: 0.7, EncodeSpeedKnown: true, EncodeLead: 4 * time.Second, EncodeLeadKnown: true,
	}
	if got != want {
		t.Fatalf("stream = %+v, want %+v", got, want)
	}
	if other := tk.Streams[1]; other.Method != "" || other.EncodeSpeedKnown {
		t.Fatalf("unobserved stream = %+v, want only its key", other)
	}
	if rec.Settings().UploadCapacity != 20e6 {
		t.Fatalf("upload capacity = %v, want 20 Mbps in bits", rec.Settings().UploadCapacity)
	}
}

func TestStallSamplerMarksFailedServerRead(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	rec := stalldiag.NewRecorder(stalldiag.DefaultConfig())
	s := &stallSampler{recorder: rec, sessions: &fakeStallSessions{err: errors.New("disk")}, now: func() time.Time { return at }}
	s.sample(context.Background())
	ticks := rec.Timeline(at).Ticks
	if len(ticks) != 1 || !ticks[0].Server.Known || ticks[0].Server.OK || ticks[0].Host.CPUKnown {
		t.Fatalf("ticks = %+v, want one failed server check and no host sample", ticks)
	}
}

func TestStallSamplerOffRecordsNothing(t *testing.T) {
	// Not parallel: it has a wall-clock limit that a loaded machine can miss.
	rec := stalldiag.NewRecorder(stallRecorderConfig(config.StallDiagnosisConfig{Enabled: false, Interval: 15 * time.Second, Retention: time.Hour}))
	s := &stallSampler{recorder: rec, sessions: &fakeStallSessions{}, now: time.Now}
	done := make(chan struct{})
	go func() {
		s.Run(context.Background()) // returns at once when off
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return with diagnosis off")
	}
	var nilSampler *stallSampler
	nilSampler.Run(context.Background())
}
