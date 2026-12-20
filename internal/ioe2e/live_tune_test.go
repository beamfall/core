//go:build io_e2e

package ioe2e

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/livetune"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
)

// loopingTSOrigin serves an MPEG-TS clip over and over, paced near real time,
// the way a tuner or IPTV head end serves a channel.
func loopingTSOrigin(t *testing.T, clip []byte, clipDuration time.Duration) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var opened atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		opened.Add(1)
		w.Header().Set("Content-Type", "video/mp2t")
		flusher, _ := w.(http.Flusher)
		for {
			if _, err := w.Write(clip); err != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(clipDuration / 2):
			}
		}
	}))
	t.Cleanup(origin.Close)
	return origin, &opened
}

type fixedOrigin struct{ origin plugin.LiveOrigin }

func (f fixedOrigin) ResolveLive(context.Context, store.LibraryID, string) (plugin.LiveOrigin, error) {
	return f.origin, nil
}

type gatedOpener struct{ engine *scrape.Engine }

func (o gatedOpener) OpenLive(ctx context.Context, origin plugin.LiveOrigin) (io.ReadCloser, error) {
	return o.engine.OpenLiveOrigin(ctx, origin.URL, nil)
}

// lockedBuffer collects log output written from session goroutines.
type lockedBuffer struct {
	mu  chan struct{}
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu <- struct{}{}
	defer func() { <-b.mu }()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu <- struct{}{}
	defer func() { <-b.mu }()
	return b.buf.String()
}

// TestLiveTuneJourney tunes a looping MPEG-TS origin through the egress gate
// into the real FFmpeg live HLS packager, plays the live playlist and a
// segment, shares the session with a second viewer, and stops it once both
// viewers go idle past the grace period (ADR-0244 D4).
//
// io:ffmpeg-start-live-hls
func TestLiveTuneJourney(t *testing.T) {
	runner := newRunner(t)
	clip, err := os.ReadFile(fixtures(t).Path("bars_mpegts"))
	if err != nil {
		t.Fatal(err)
	}
	origin, opened := loopingTSOrigin(t, clip, 2*time.Second)
	originURL := origin.URL + "/tuner-a/7?key=origin-secret"

	logs := &lockedBuffer{mu: make(chan struct{}, 1)}
	const grace = 2 * time.Second
	manager, err := livetune.New(livetune.Options{
		Resolver:     fixedOrigin{origin: plugin.LiveOrigin{URL: originURL}},
		Opener:       gatedOpener{engine: scrape.New(scrape.WithInsecureLoopback())},
		Encoder:      livetune.FFmpegEncoder(runner),
		Root:         filepath.Join(t.TempDir(), "live-sessions"),
		Grace:        grace,
		ReadyTimeout: 45 * time.Second,
		Logger:       slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = manager.Close() })

	tuning := store.LiveTuning{MediaID: "media-live-7", LibraryID: "library-live", Locator: "tuner-a/7", MaxTunes: 1}
	first, err := manager.Tune(ctx(t), livetune.Tune{Tuning: tuning, Rendition: livetune.RenditionH264, Viewer: "viewer-a"})
	if err != nil {
		t.Fatalf("first tune: %v", err)
	}
	if first.Shared {
		t.Fatal("first tune joined a session; want a new one")
	}

	playlist := serveLive(t, manager, first.Key, "viewer-a", ffmpeg.LivePlaylistName)
	if !strings.HasPrefix(playlist, "#EXTM3U") || strings.Contains(playlist, "#EXT-X-ENDLIST") {
		t.Fatalf("live playlist is not an open HLS window:\n%s", playlist)
	}
	segment := regexp.MustCompile(`(?m)^seg\d+\.m4s$`).FindString(playlist)
	if segment == "" {
		t.Fatalf("live playlist lists no media segment:\n%s", playlist)
	}
	if body := serveLive(t, manager, first.Key, "viewer-a", segment); len(body) == 0 {
		t.Fatalf("segment %s is empty", segment)
	}

	second, err := manager.Tune(ctx(t), livetune.Tune{Tuning: tuning, Rendition: livetune.RenditionH264, Viewer: "viewer-b"})
	if err != nil {
		t.Fatalf("second viewer tune (MaxTunes 1 must still admit a join): %v", err)
	}
	if !second.Shared || second.Key != first.Key {
		t.Fatalf("second viewer ticket = %+v; want the shared session %+v", second, first.Key)
	}
	if viewers, ok := manager.Viewers(first.Key); !ok || viewers != 2 {
		t.Fatalf("viewers = %d, %v; want 2", viewers, ok)
	}
	if got := serveLive(t, manager, second.Key, "viewer-b", ffmpeg.LivePlaylistName); !strings.HasPrefix(got, "#EXTM3U") {
		t.Fatalf("second viewer playlist:\n%s", got)
	}
	if n := opened.Load(); n != 1 {
		t.Fatalf("origin opened %d times; a shared session opens it once", n)
	}

	other := store.LiveTuning{MediaID: "media-live-9", LibraryID: "library-live", Locator: "tuner-a/9", MaxTunes: 1}
	if _, err := manager.Tune(ctx(t), livetune.Tune{Tuning: other, Rendition: livetune.RenditionH264, Viewer: "viewer-c"}); !errors.Is(err, livetune.ErrTuneLimit) {
		t.Fatalf("tune over the provider limit = %v; want the typed tune-limit refusal", err)
	}

	deadline := time.Now().Add(grace + 15*time.Second)
	for manager.Sessions() > 0 {
		if time.Now().After(deadline) {
			t.Fatalf("session still running %s after the last viewer went idle", grace+15*time.Second)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if strings.Contains(logs.String(), "origin-secret") || strings.Contains(logs.String(), origin.URL) {
		t.Fatalf("origin URL reached the log:\n%s", logs.String())
	}
}

func serveLive(t *testing.T, manager *livetune.Manager, key livetune.Key, viewer, name string) string {
	t.Helper()
	req := httptest.NewRequestWithContext(ctx(t), http.MethodGet, "/api/media/live/x/"+string(key.Rendition)+"/"+name, nil)
	rec := httptest.NewRecorder()
	if err := manager.Serve(rec, req, key, viewer, name); err != nil {
		t.Fatalf("serve %s: %v", name, err)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("serve %s: status %d: %s", name, rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

// TestLiveTuneSurroundJourney packages a surround rendition through the real
// FFmpeg live HLS packager and probes its init and first segment for 5.1
// E-AC-3 audio (CORE-4891).
//
// io:ffmpeg-start-live-hls
func TestLiveTuneSurroundJourney(t *testing.T) {
	runner := newRunner(t)
	clip, err := os.ReadFile(fixtures(t).Path("bars_mpegts"))
	if err != nil {
		t.Fatal(err)
	}
	logs := &lockedBuffer{mu: make(chan struct{}, 1)}
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(logs.String())
		}
	})
	origin, _ := loopingTSOrigin(t, clip, 2*time.Second)
	manager, err := livetune.New(livetune.Options{
		Resolver: fixedOrigin{origin: plugin.LiveOrigin{URL: origin.URL + "/tuner-a/7"}},
		Opener:   gatedOpener{engine: scrape.New(scrape.WithInsecureLoopback())},
		Encoder:  livetune.FFmpegEncoder(runner),
		Root:     filepath.Join(t.TempDir(), "live-sessions"),
		// Long enough that a slow encoder start is not reaped as idle.
		Grace:        30 * time.Second,
		ReadyTimeout: 45 * time.Second,
		Logger:       slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = manager.Close() })

	tuning := store.LiveTuning{MediaID: "media-live-7", LibraryID: "library-live", Locator: "tuner-a/7", MaxTunes: 2}
	for _, rendition := range []livetune.Rendition{livetune.RenditionRemuxSurround, livetune.RenditionH264Surround} {
		ticket, err := manager.Tune(ctx(t), livetune.Tune{Tuning: tuning, Rendition: rendition, Viewer: "viewer-" + string(rendition)})
		if err != nil {
			t.Fatalf("%s tune: %v", rendition, err)
		}
		playlist := serveLive(t, manager, ticket.Key, "viewer-"+string(rendition), ffmpeg.LivePlaylistName)
		segment := regexp.MustCompile(`(?m)^seg\d+\.m4s$`).FindString(playlist)
		if segment == "" {
			t.Fatalf("%s playlist lists no media segment:\n%s", rendition, playlist)
		}
		media := serveLive(t, manager, ticket.Key, "viewer-"+string(rendition), ffmpeg.LiveInitName) +
			serveLive(t, manager, ticket.Key, "viewer-"+string(rendition), segment)
		path := filepath.Join(t.TempDir(), "surround.mp4")
		if err := os.WriteFile(path, []byte(media), 0o600); err != nil {
			t.Fatal(err)
		}
		probe, err := runner.Probe(ctx(t), path)
		if err != nil {
			t.Fatalf("%s probe: %v", rendition, err)
		}
		var audio *ffmpeg.ProbeStream
		for i := range probe.Streams {
			if probe.Streams[i].Type == "audio" {
				audio = &probe.Streams[i]
				break
			}
		}
		if audio == nil || audio.Codec != "eac3" || audio.Channels != 6 {
			t.Fatalf("%s audio = %+v, want 6-channel eac3", rendition, audio)
		}
	}
}
