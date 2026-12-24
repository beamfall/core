package livetune

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/governor"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
)

const privateOriginURL = "https://origin.example/stream/7?token=PRIVATE-ORIGIN-MARK"

// fakeProvider is the Live Source provider: it resolves locators to origins.
type fakeProvider struct {
	mu       sync.Mutex
	origins  map[string]plugin.LiveOrigin
	resolved int
	err      error
}

func (p *fakeProvider) ResolveLive(_ context.Context, _ store.LibraryID, locator string) (plugin.LiveOrigin, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.resolved++
	if p.err != nil {
		return plugin.LiveOrigin{}, p.err
	}
	origin, ok := p.origins[locator]
	if !ok {
		return plugin.LiveOrigin{}, fmt.Errorf("tuner says %s: %w", privateOriginURL, plugin.ErrUnknownLocator)
	}
	return origin, nil
}

type fakeOpener struct {
	mu     sync.Mutex
	opened []plugin.LiveOrigin
	err    error
}

func (o *fakeOpener) OpenLive(_ context.Context, origin plugin.LiveOrigin) (io.ReadCloser, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.err != nil {
		return nil, o.err
	}
	o.opened = append(o.opened, origin)
	return io.NopCloser(strings.NewReader("mpegts")), nil
}

type fakeProcess struct {
	stop chan struct{}
	once sync.Once
}

func (p *fakeProcess) Stop()       { p.once.Do(func() { close(p.stop) }) }
func (p *fakeProcess) Wait() error { <-p.stop; return nil }

type fakeEncoder struct {
	mu      sync.Mutex
	started []string
	procs   []*fakeProcess
	windows []time.Duration
}

func (e *fakeEncoder) StartLive(_ context.Context, input io.Reader, dir string, rendition ffmpeg.Rendition) (Process, error) {
	if input == nil {
		return nil, errors.New("no input")
	}
	playlist := "#EXTM3U\n#EXT-X-MAP:URI=\"init.mp4\"\n#EXTINF:4.0,\nseg00000.m4s\n"
	if err := os.WriteFile(filepath.Join(dir, ffmpeg.LivePlaylistName), []byte(playlist), 0o600); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "seg00000.m4s"), []byte("segment"), 0o600); err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	p := &fakeProcess{stop: make(chan struct{})}
	e.started = append(e.started, dir)
	e.windows = append(e.windows, rendition.LiveWindow)
	e.procs = append(e.procs, p)
	return p, nil
}

func (e *fakeEncoder) starts() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.started)
}

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

type harness struct {
	m        *Manager
	provider *fakeProvider
	opener   *fakeOpener
	encoder  *fakeEncoder
	clock    *clock
	gov      *governor.Governor
	logs     *bytes.Buffer
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{
		provider: &fakeProvider{origins: map[string]plugin.LiveOrigin{
			"tuner/7": {URL: privateOriginURL, Headers: []plugin.OriginHeader{{Name: "X-Tuner-Key", Value: "SECRET-HEADER"}}},
			"tuner/8": {URL: "https://origin.example/stream/8"},
			"tuner/9": {URL: "https://origin.example/stream/9"},
		}},
		opener:  &fakeOpener{},
		encoder: &fakeEncoder{},
		clock:   &clock{now: time.Unix(1_800_000_000, 0)},
		gov:     governor.New(),
		logs:    &bytes.Buffer{},
	}
	m, err := New(Options{
		Resolver:     h.provider,
		Opener:       h.opener,
		Encoder:      h.encoder,
		Governor:     h.gov,
		Root:         filepath.Join(t.TempDir(), "live"),
		Grace:        60 * time.Second, // the 10 s background sweep reads the fake clock; tests also sweep by hand
		ReadyTimeout: time.Second,
		Now:          h.clock.Now,
		Logger:       slog.New(slog.NewTextHandler(syncWriter{w: h.logs}, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	h.m = m
	return h
}

type syncWriter struct{ w *bytes.Buffer }

var logMu sync.Mutex

func (s syncWriter) Write(p []byte) (int, error) {
	logMu.Lock()
	defer logMu.Unlock()
	return s.w.Write(p)
}

// logText reads the captured log under the lock its writer takes: a session's
// reaper logs after it has left the session map, so a test can still race it.
func (h *harness) logText() string {
	logMu.Lock()
	defer logMu.Unlock()
	return h.logs.String()
}

func (o *fakeOpener) openedOrigins() []plugin.LiveOrigin {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]plugin.LiveOrigin(nil), o.opened...)
}

func tuning(media, library, locator string, maxTunes int) store.LiveTuning {
	return store.LiveTuning{MediaID: store.MediaID(media), LibraryID: store.LibraryID(library), Locator: locator, MaxTunes: maxTunes}
}

func TestSecondViewerSharesTheSession(t *testing.T) {
	h := newHarness(t)
	first, err := h.m.Tune(t.Context(), Tune{Tuning: tuning("m7", "lib", "tuner/7", 0), Rendition: RenditionRemux, Viewer: "a"})
	if err != nil || first.Shared {
		t.Fatalf("first tune = %+v, %v", first, err)
	}
	second, err := h.m.Tune(t.Context(), Tune{Tuning: tuning("m7", "lib", "tuner/7", 0), Rendition: RenditionRemux, Viewer: "b"})
	if err != nil || !second.Shared || second.Key != first.Key {
		t.Fatalf("second tune = %+v, %v", second, err)
	}
	if got := h.encoder.starts(); got != 1 {
		t.Fatalf("encodes started = %d, want 1", got)
	}
	if opened := h.opener.openedOrigins(); len(opened) != 1 {
		t.Fatalf("origin opened %d times, want 1", len(opened))
	}
	if viewers, running := h.m.Viewers(first.Key); !running || viewers != 2 {
		t.Fatalf("viewers = %d running=%v, want 2 running", viewers, running)
	}
	if h.gov.ActiveTranscodes() != 1 {
		t.Fatalf("governor counts %d transcodes, want 1 live session", h.gov.ActiveTranscodes())
	}
	// Another rendition is its own encode of the same origin.
	if _, err := h.m.Tune(t.Context(), Tune{Tuning: tuning("m7", "lib", "tuner/7", 0), Rendition: RenditionH264, Viewer: "c"}); err != nil {
		t.Fatal(err)
	}
	if got := h.encoder.starts(); got != 2 {
		t.Fatalf("encodes started = %d, want 2", got)
	}
}

func TestTuneLimitRefusesNewSessionsButAdmitsJoins(t *testing.T) {
	h := newHarness(t)
	if _, err := h.m.Tune(t.Context(), Tune{Tuning: tuning("m7", "lib", "tuner/7", 1), Rendition: RenditionRemux, Viewer: "a"}); err != nil {
		t.Fatal(err)
	}
	_, err := h.m.Tune(t.Context(), Tune{Tuning: tuning("m8", "lib", "tuner/8", 1), Rendition: RenditionRemux, Viewer: "b"})
	var limit *TuneLimitError
	if !errors.Is(err, ErrTuneLimit) || !errors.As(err, &limit) || limit.Limit != 1 || limit.LibraryID != "lib" {
		t.Fatalf("over-limit tune err = %v, want *TuneLimitError{Limit: 1}", err)
	}
	if got := h.encoder.starts(); got != 1 {
		t.Fatalf("a refused tune started an encode: %d", got)
	}
	if h.provider.resolved != 1 {
		t.Fatalf("a refused tune resolved its origin: %d resolves", h.provider.resolved)
	}
	// Joining the running session opens no origin connection.
	if _, err := h.m.Tune(t.Context(), Tune{Tuning: tuning("m7", "lib", "tuner/7", 1), Rendition: RenditionRemux, Viewer: "b"}); err != nil {
		t.Fatalf("join over the limit: %v", err)
	}
	// The limit is per Library.
	if _, err := h.m.Tune(t.Context(), Tune{Tuning: tuning("m9", "other", "tuner/9", 1), Rendition: RenditionRemux, Viewer: "c"}); err != nil {
		t.Fatalf("other library: %v", err)
	}
}

func TestIdleSessionStopsAfterGraceAndFreesTheTuner(t *testing.T) {
	h := newHarness(t)
	ticket, err := h.m.Tune(t.Context(), Tune{Tuning: tuning("m7", "lib", "tuner/7", 1), Rendition: RenditionRemux, Viewer: "a"})
	if err != nil {
		t.Fatal(err)
	}
	dir := h.encoder.started[0]
	// A viewer's request inside the grace period keeps the session.
	h.clock.Advance(50 * time.Second)
	rec := httptest.NewRecorder()
	if err := h.m.Serve(rec, httptest.NewRequest(http.MethodGet, "/x", nil), ticket.Key, "a", "seg00000.m4s"); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("serve segment: %v code=%d", err, rec.Code)
	}
	h.clock.Advance(59 * time.Second)
	h.m.Sweep()
	if _, running := h.m.Viewers(ticket.Key); !running {
		t.Fatal("session stopped inside the grace period")
	}
	h.clock.Advance(time.Second)
	h.m.Sweep()
	waitFor(t, func() bool { return h.gov.ActiveTranscodes() == 0 })
	if _, running := h.m.Viewers(ticket.Key); running {
		t.Fatal("idle session still running after the grace period")
	}
	// reap releases the tuner lease before it removes the directory, so wait for the removal.
	waitFor(t, func() bool { _, err := os.Stat(dir); return os.IsNotExist(err) })
	rec = httptest.NewRecorder()
	if err := h.m.Serve(rec, httptest.NewRequest(http.MethodGet, "/x", nil), ticket.Key, "a", ffmpeg.LivePlaylistName); !errors.Is(err, ErrNoSession) {
		t.Fatalf("serve after stop = %v, want ErrNoSession", err)
	}
	// The stopped session no longer counts against the provider's limit.
	if _, err := h.m.Tune(t.Context(), Tune{Tuning: tuning("m8", "lib", "tuner/8", 1), Rendition: RenditionRemux, Viewer: "b"}); err != nil {
		t.Fatalf("tune after idle stop: %v", err)
	}
}

func TestServeOnlyWindowFiles(t *testing.T) {
	h := newHarness(t)
	ticket, err := h.m.Tune(t.Context(), Tune{Tuning: tuning("m7", "lib", "tuner/7", 0), Rendition: RenditionRemux, Viewer: "a"})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	if err := h.m.Serve(rec, httptest.NewRequest(http.MethodGet, "/x", nil), ticket.Key, "a", ffmpeg.LivePlaylistName); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/vnd.apple.mpegurl" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("playlist: code=%d headers=%v", rec.Code, rec.Header())
	}
	if !strings.Contains(rec.Body.String(), "seg00000.m4s") || strings.Contains(rec.Body.String(), "origin.example") {
		t.Fatalf("playlist body = %q", rec.Body.String())
	}
	for _, name := range []string{"../index.m3u8", "seg1.m4s", "index.m3u8.tmp", "live.m3u8"} {
		rec := httptest.NewRecorder()
		_ = h.m.Serve(rec, httptest.NewRequest(http.MethodGet, "/x", nil), ticket.Key, "a", name)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("serve %q code = %d, want 404", name, rec.Code)
		}
	}
	rec = httptest.NewRecorder()
	_ = h.m.Serve(rec, httptest.NewRequest(http.MethodGet, "/x", nil), ticket.Key, "a", "seg00001.m4s")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing segment code = %d, want 404", rec.Code)
	}
}

func TestOriginNeverReachesErrorsOrLogs(t *testing.T) {
	cases := map[string]func(h *harness){
		"open fails": func(h *harness) {
			h.opener.err = fmt.Errorf("dial %s: refused (key SECRET-HEADER)", privateOriginURL)
		},
		"provider fails": func(h *harness) {
			h.provider.err = fmt.Errorf("provider could not reach %s", privateOriginURL)
		},
		"invalid origin": func(h *harness) {
			h.provider.origins["tuner/7"] = plugin.LiveOrigin{URL: privateOriginURL, Headers: []plugin.OriginHeader{{Name: "Host", Value: "SECRET-HEADER"}}}
		},
	}
	for name, breakIt := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			breakIt(h)
			_, err := h.m.Tune(t.Context(), Tune{Tuning: tuning("m7", "lib", "tuner/7", 0), Rendition: RenditionRemux, Viewer: "a"})
			if !errors.Is(err, ErrUnavailable) {
				t.Fatalf("err = %v, want ErrUnavailable", err)
			}
			assertNoSecret(t, err.Error(), h.logText())
			rec := httptest.NewRecorder()
			WriteTuneError(rec, err)
			assertNoSecret(t, rec.Body.String())
			if h.m.Sessions() != 0 || h.gov.ActiveTranscodes() != 0 {
				t.Fatalf("failed tune left %d sessions, %d transcodes", h.m.Sessions(), h.gov.ActiveTranscodes())
			}
		})
	}
	t.Run("unknown locator", func(t *testing.T) {
		h := newHarness(t)
		_, err := h.m.Tune(t.Context(), Tune{Tuning: tuning("m6", "lib", "tuner/gone", 0), Rendition: RenditionRemux, Viewer: "a"})
		if !errors.Is(err, ErrUnknownLocator) {
			t.Fatalf("err = %v, want ErrUnknownLocator", err)
		}
		assertNoSecret(t, err.Error(), h.logText())
	})
	t.Run("running session", func(t *testing.T) {
		h := newHarness(t)
		if _, err := h.m.Tune(t.Context(), Tune{Tuning: tuning("m7", "lib", "tuner/7", 0), Rendition: RenditionRemux, Viewer: "a"}); err != nil {
			t.Fatal(err)
		}
		if got := h.opener.openedOrigins(); len(got) != 1 || got[0].URL != privateOriginURL || len(got[0].Headers) != 1 {
			t.Fatalf("opener got %v, want the resolved origin", got)
		}
		h.clock.Advance(time.Minute)
		h.m.Sweep()
		waitFor(t, func() bool { return strings.Contains(h.logText(), "live session stopped") })
		assertNoSecret(t, h.logText())
	})
}

func TestCloseStopsEverySession(t *testing.T) {
	h := newHarness(t)
	for _, media := range []string{"m7", "m8"} {
		if _, err := h.m.Tune(t.Context(), Tune{Tuning: tuning(media, "lib", "tuner/"+media[1:], 0), Rendition: RenditionRemux, Viewer: "a"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.m.Close(); err != nil {
		t.Fatal(err)
	}
	if h.gov.ActiveTranscodes() != 0 {
		t.Fatalf("close left %d transcodes", h.gov.ActiveTranscodes())
	}
	if _, err := os.Stat(h.m.opts.Root); !os.IsNotExist(err) {
		t.Fatalf("close left the session root: %v", err)
	}
	if _, err := h.m.Tune(t.Context(), Tune{Tuning: tuning("m7", "lib", "tuner/7", 0), Rendition: RenditionRemux}); !errors.Is(err, ErrClosed) {
		t.Fatalf("tune after close = %v", err)
	}
}

func assertNoSecret(t *testing.T, texts ...string) {
	t.Helper()
	for _, text := range texts {
		for _, secret := range []string{privateOriginURL, "PRIVATE-ORIGIN-MARK", "SECRET-HEADER", "origin.example", "/stream/7"} {
			if strings.Contains(text, secret) {
				t.Fatalf("%q leaks %q", text, secret)
			}
		}
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestTranscodeCapRefusesNewSessionsButAdmitsJoins(t *testing.T) {
	h := newHarness(t)
	var mu sync.Mutex
	playbackSlots := 1
	h.m.opts.Capacity = func() (int, int) { mu.Lock(); defer mu.Unlock(); return playbackSlots, 2 }
	if _, err := h.m.Tune(t.Context(), Tune{Tuning: tuning("m7", "lib", "tuner/7", 0), Rendition: RenditionRemux, Viewer: "a"}); err != nil {
		t.Fatal(err)
	}
	// One playback slot plus one live session fill a cap of two.
	if _, err := h.m.Tune(t.Context(), Tune{Tuning: tuning("m8", "lib", "tuner/8", 0), Rendition: RenditionRemux, Viewer: "b"}); !errors.Is(err, ErrCapacity) {
		t.Fatalf("over-cap tune err = %v, want ErrCapacity", err)
	}
	if got := h.encoder.starts(); got != 1 || h.provider.resolved != 1 {
		t.Fatalf("a refused tune started %d encodes and %d resolves, want 1 and 1", got, h.provider.resolved)
	}
	if _, err := h.m.Tune(t.Context(), Tune{Tuning: tuning("m7", "lib", "tuner/7", 0), Rendition: RenditionRemux, Viewer: "b"}); err != nil {
		t.Fatalf("join at the cap: %v", err)
	}
	mu.Lock()
	playbackSlots = 0
	mu.Unlock()
	if _, err := h.m.Tune(t.Context(), Tune{Tuning: tuning("m8", "lib", "tuner/8", 0), Rendition: RenditionRemux, Viewer: "b"}); err != nil {
		t.Fatalf("tune after a playback slot freed: %v", err)
	}
}

func TestTimeshiftWindowReachesTheEncoder(t *testing.T) {
	h := newHarness(t)
	h.m.opts.Timeshift = 45 * time.Minute
	if _, err := h.m.Tune(t.Context(), Tune{Tuning: tuning("m7", "lib", "tuner/7", 0), Rendition: RenditionRemux, Viewer: "a"}); err != nil {
		t.Fatal(err)
	}
	h.encoder.mu.Lock()
	defer h.encoder.mu.Unlock()
	if len(h.encoder.windows) != 1 || h.encoder.windows[0] != 45*time.Minute {
		t.Fatalf("encoder windows = %v, want [45m]", h.encoder.windows)
	}
}

func TestRenditionAudio(t *testing.T) {
	cases := []struct {
		rendition Rendition
		copyVideo bool
		codec     string
		channels  int
	}{
		{RenditionRemux, true, "aac", 2},
		{RenditionH264, false, "aac", 2},
		{RenditionRemuxSurround, true, "eac3", 6},
		{RenditionH264Surround, false, "eac3", 6},
	}
	for _, tc := range cases {
		if !tc.rendition.Valid() {
			t.Fatalf("%q is not valid", tc.rendition)
		}
		got := tc.rendition.ffmpeg()
		if got.CopyVideo != tc.copyVideo || got.AudioCodec != tc.codec || got.AudioChannels != tc.channels {
			t.Errorf("%q = copyVideo %v %s/%d, want %v %s/%d", tc.rendition, got.CopyVideo, got.AudioCodec, got.AudioChannels, tc.copyVideo, tc.codec, tc.channels)
		}
		if back := tc.rendition.WithSurround(!tc.rendition.Surround()).WithSurround(tc.rendition.Surround()); back != tc.rendition {
			t.Errorf("%q round-trips through WithSurround as %q", tc.rendition, back)
		}
	}
	if Rendition("surround").Valid() || Rendition("").Valid() {
		t.Fatal("unknown rendition accepted")
	}
}

func TestTuneAsksForRoomBeforeRefusing(t *testing.T) {
	h := newHarness(t)
	used, guests := 2, 1
	h.m.opts.Capacity = func() (int, int) { return used, 2 }
	h.m.opts.MakeRoom = func(context.Context) bool {
		if guests == 0 {
			return false
		}
		guests--
		used--
		return true
	}
	if _, err := h.m.Tune(t.Context(), Tune{Tuning: tuning("m7", "lib", "tuner/7", 0), Rendition: RenditionRemux, Viewer: "a"}); err != nil {
		t.Fatalf("tune with a guest in the way: %v", err)
	}
	if _, err := h.m.Tune(t.Context(), Tune{Tuning: tuning("m8", "lib", "tuner/8", 0), Rendition: RenditionRemux, Viewer: "b"}); !errors.Is(err, ErrCapacity) {
		t.Fatalf("tune with no guest left = %v, want ErrCapacity", err)
	}
}
