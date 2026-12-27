// Package livetune tunes Live Sources (ADR-0244 D4). A tune resolves the Live
// Source's opaque locator through its plugin, opens the origin through the
// egress SSRF gate and pipes it into one FFmpeg session per (Live Source,
// rendition) that writes a sliding-window HLS playlist. Every viewer of that
// pair shares the session; it stops a grace period after the last viewer's
// last request. Nothing is teed or archived: segments older than the window
// are deleted as the encode runs and the session directory goes with it.
//
// The origin URL and its headers stay inside this package and the opener:
// no error, log line or response carries them.
package livetune

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/governor"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
)

// DefaultGrace is how long a session outlives its last viewer's last request.
const DefaultGrace = 60 * time.Second

// DefaultReadyTimeout bounds how long a playlist request waits for a new
// session's first segment.
const DefaultReadyTimeout = 20 * time.Second

var (
	// ErrTuneLimit is the typed refusal for a tune that would open more origin
	// sessions in a Library than its provider allows (LiveSource.MaxTunes).
	// Errors from Tune match it with errors.Is; *TuneLimitError carries the
	// limit.
	ErrTuneLimit = errors.New("livetune: concurrent tune limit reached")
	// ErrUnknownLocator reports that the provider no longer knows the Live
	// Source; the lineup needs a refresh.
	ErrUnknownLocator = errors.New("livetune: live source is no longer in the lineup")
	// ErrUnavailable reports that the origin could not be resolved, opened or
	// encoded. It is deliberately opaque: the cause may name the origin.
	ErrUnavailable = errors.New("livetune: live source unavailable")
	// ErrCapacity reports that a new session would exceed the server's
	// transcode cap, which live sessions share with playback transcodes.
	ErrCapacity = errors.New("livetune: transcode capacity reached")
	// ErrNoSession reports a request for a session that is not running.
	ErrNoSession = errors.New("livetune: no live session")
	// ErrClosed reports a tune after Close.
	ErrClosed = errors.New("livetune: closed")
)

// TuneLimitError is the refusal for a tune over the provider's limit.
type TuneLimitError struct {
	LibraryID store.LibraryID
	Limit     int
}

func (e *TuneLimitError) Error() string {
	return fmt.Sprintf("livetune: concurrent tune limit of %d reached", e.Limit)
}

// Is makes a *TuneLimitError match ErrTuneLimit.
func (e *TuneLimitError) Is(target error) bool { return target == ErrTuneLimit }

// Resolver resolves a Live Source locator to its origin through the owning
// plugin. It returns an error matching plugin.ErrUnknownLocator for a locator
// the provider no longer recognizes.
type Resolver interface {
	ResolveLive(ctx context.Context, libraryID store.LibraryID, locator string) (plugin.LiveOrigin, error)
}

// Opener opens a resolved origin through the egress gate. The body lives for
// as long as ctx does.
type Opener interface {
	OpenLive(ctx context.Context, origin plugin.LiveOrigin) (io.ReadCloser, error)
}

// Process is a running live encode.
type Process interface {
	Stop()
	Wait() error
}

// Encoder starts a live encode that reads input and writes a sliding-window
// playlist (ffmpeg.LivePlaylistName) into dir.
type Encoder interface {
	StartLive(ctx context.Context, input io.Reader, dir string, rendition ffmpeg.Rendition) (Process, error)
}

// FFmpegEncoder adapts the FFmpeg runner to Encoder.
func FFmpegEncoder(runner *ffmpeg.Runner) Encoder { return ffmpegEncoder{runner} }

type ffmpegEncoder struct{ runner *ffmpeg.Runner }

func (e ffmpegEncoder) StartLive(ctx context.Context, input io.Reader, dir string, rendition ffmpeg.Rendition) (Process, error) {
	return e.runner.StartLiveHLS(ctx, input, dir, rendition)
}

// Rendition names one live encode of a Live Source.
type Rendition string

const (
	// RenditionRemux copies the origin's video into fMP4 segments and
	// normalizes audio to stereo AAC.
	RenditionRemux Rendition = "remux"
	// RenditionH264 transcodes to 720p H.264 and stereo AAC through the
	// on-demand encoder ladder.
	RenditionH264 Rendition = "h264"
	// RenditionRemuxSurround is RenditionRemux with 5.1 E-AC-3 audio, for
	// clients that declare surround (CORE-4891).
	RenditionRemuxSurround Rendition = "remux-surround"
	// RenditionH264Surround is RenditionH264 with 5.1 E-AC-3 audio.
	RenditionH264Surround Rendition = "h264-surround"
)

// Valid reports whether r names a known rendition.
func (r Rendition) Valid() bool {
	switch r {
	case RenditionRemux, RenditionH264, RenditionRemuxSurround, RenditionH264Surround:
		return true
	}
	return false
}

// Surround reports whether r carries 5.1 audio.
func (r Rendition) Surround() bool { return r == RenditionRemuxSurround || r == RenditionH264Surround }

// CopiesVideo reports whether r copies the origin's video rather than
// transcoding it.
func (r Rendition) CopiesVideo() bool { return r == RenditionRemux || r == RenditionRemuxSurround }

// WithSurround returns the rendition with r's video handling and surround
// audio when surround is true, or stereo audio when it is false.
func (r Rendition) WithSurround(surround bool) Rendition {
	remux := r.CopiesVideo()
	switch {
	case remux && surround:
		return RenditionRemuxSurround
	case remux:
		return RenditionRemux
	case surround:
		return RenditionH264Surround
	}
	return RenditionH264
}

func (r Rendition) ffmpeg() ffmpeg.Rendition {
	// A source with fewer channels is upmixed, as on-demand E-AC-3
	// transcodes of a source with an unknown layout already are.
	codec, channels := "aac", 2
	if r.Surround() {
		codec, channels = "eac3", 6
	}
	if r.CopiesVideo() {
		return ffmpeg.Rendition{CopyVideo: true, AudioCodec: codec, AudioChannels: channels}
	}
	return ffmpeg.Rendition{Height: 720, VideoCodec: "h264", VideoKbps: 4000, AudioCodec: codec, AudioChannels: channels}
}

// Options configures a Manager. Resolver, Opener, Encoder and Root are
// required.
type Options struct {
	Resolver Resolver
	Opener   Opener
	Encoder  Encoder
	// Governor, when set, holds a transcode lease for every running session,
	// so live sessions count toward realtime admission and pause background
	// generation exactly like on-demand transcodes.
	Governor *governor.Governor
	// Root is a directory owned by the Manager; anything already in it is a
	// crashed run's leftover and is removed.
	Root  string
	Grace time.Duration
	// Timeshift is how much of each live stream a session keeps behind the
	// live edge for pause and rewind (CORE-4449). Zero keeps the short
	// default window; the encoder bounds it at ffmpeg.MaxLiveWindow, so a
	// session's disk use stays bounded and its segments still go with it.
	Timeshift    time.Duration
	ReadyTimeout time.Duration
	Now          func() time.Time
	Logger       *slog.Logger
	// Capacity reports the transcode slots other encodes hold and the cap
	// live sessions share with them. A new session is refused with
	// ErrCapacity when it would not fit; joining one never is. Nil leaves
	// live sessions uncapped. It must not call back into the Manager.
	Capacity func() (used, limit int)
	// MakeRoom frees a slot held by an encode that ranks below live TV and
	// reports whether it did. Nil frees none.
	MakeRoom func(ctx context.Context) bool
}

// Key identifies one shared session.
type Key struct {
	MediaID   store.MediaID
	Rendition Rendition
}

// Tune asks for a Live Source on behalf of a viewer.
type Tune struct {
	Tuning    store.LiveTuning
	Rendition Rendition
	// Viewer identifies the viewer (an auth session) for sharing and idle
	// accounting.
	Viewer string
}

// Ticket describes the session a tune joined.
type Ticket struct {
	Key Key
	// Shared is true when the tune joined a session another viewer started.
	Shared bool
}

// Manager owns every live session.
type Manager struct {
	opts   Options
	base   context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu       sync.Mutex
	closed   bool
	sessions map[Key]*session
}

type session struct {
	key       Key
	libraryID store.LibraryID
	dir       string
	ready     chan struct{}
	startErr  error
	done      chan struct{}

	// Guarded by Manager.mu.
	viewers  map[string]time.Time
	lastSeen time.Time
	running  bool
	idle     bool

	proc   Process
	body   io.ReadCloser
	cancel context.CancelFunc
	lease  *governor.TranscodeLease
}

// New builds a Manager and starts its idle sweep.
func New(opts Options) (*Manager, error) {
	if opts.Resolver == nil || opts.Opener == nil || opts.Encoder == nil {
		return nil, errors.New("livetune: resolver, opener and encoder are required")
	}
	if opts.Root == "" || !filepath.IsAbs(opts.Root) {
		return nil, errors.New("livetune: root must be an absolute directory")
	}
	if opts.Grace <= 0 {
		opts.Grace = DefaultGrace
	}
	if opts.ReadyTimeout <= 0 {
		opts.ReadyTimeout = DefaultReadyTimeout
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	if err := os.RemoveAll(opts.Root); err != nil {
		return nil, fmt.Errorf("livetune: clearing session root: %w", err)
	}
	if err := os.MkdirAll(opts.Root, 0o700); err != nil {
		return nil, fmt.Errorf("livetune: creating session root: %w", err)
	}
	base, cancel := context.WithCancel(context.Background())
	m := &Manager{opts: opts, base: base, cancel: cancel, sessions: map[Key]*session{}}
	m.wg.Add(1)
	go m.sweepLoop(min(max(opts.Grace/6, 100*time.Millisecond), 10*time.Second))
	return m, nil
}

// Tune joins the running session for the Live Source and rendition, or starts
// one. A new session is refused with *TuneLimitError when the Library already
// has Tuning.MaxTunes sessions; joining a running session opens no origin
// connection and is never refused.
func (m *Manager) Tune(ctx context.Context, t Tune) (Ticket, error) {
	for range makeRoomTries {
		ticket, err := m.tune(ctx, t)
		if !errors.Is(err, ErrCapacity) || m.opts.MakeRoom == nil || !m.opts.MakeRoom(ctx) {
			return ticket, err
		}
	}
	return m.tune(ctx, t)
}

// makeRoomTries bounds how often one tune frees a slot; another encode can take
// it before the tune does.
const makeRoomTries = 3

func (m *Manager) tune(ctx context.Context, t Tune) (Ticket, error) {
	if !t.Rendition.Valid() {
		return Ticket{}, fmt.Errorf("livetune: unknown rendition %q", t.Rendition)
	}
	key := Key{MediaID: t.Tuning.MediaID, Rendition: t.Rendition}
	// Read the shared cap before taking mu: the counter takes its own lock.
	used, limit := 0, 0
	if m.opts.Capacity != nil {
		used, limit = m.opts.Capacity()
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return Ticket{}, ErrClosed
	}
	if s := m.sessions[key]; s != nil {
		m.touchLocked(s, t.Viewer)
		m.mu.Unlock()
		if err := s.waitStarted(ctx); err != nil {
			return Ticket{}, err
		}
		return Ticket{Key: key, Shared: true}, nil
	}
	if limit := t.Tuning.MaxTunes; limit > 0 && m.libraryCountLocked(t.Tuning.LibraryID) >= limit {
		m.mu.Unlock()
		m.opts.Logger.Info("live tune refused: concurrent tune limit", "media_id", t.Tuning.MediaID, "library_id", t.Tuning.LibraryID, "limit", limit)
		return Ticket{}, &TuneLimitError{LibraryID: t.Tuning.LibraryID, Limit: limit}
	}
	if limit > 0 && used+len(m.sessions) >= limit {
		m.mu.Unlock()
		m.opts.Logger.Info("live tune refused: transcode capacity", "media_id", t.Tuning.MediaID, "limit", limit)
		return Ticket{}, ErrCapacity
	}
	s := &session{
		key:       key,
		libraryID: t.Tuning.LibraryID,
		ready:     make(chan struct{}),
		done:      make(chan struct{}),
		viewers:   map[string]time.Time{},
	}
	m.touchLocked(s, t.Viewer)
	m.sessions[key] = s
	m.mu.Unlock()

	err := m.start(ctx, s, t.Tuning)
	m.mu.Lock()
	if err != nil {
		if m.sessions[key] == s {
			delete(m.sessions, key)
		}
		s.startErr = err
		m.mu.Unlock()
		close(s.ready)
		close(s.done)
		return Ticket{}, err
	}
	s.running = true
	if m.closed {
		// Close ran while this session started: it never saw it running, so
		// reap it here rather than leave an encode behind.
		m.mu.Unlock()
		close(s.ready)
		s.proc.Stop()
		m.reap(s)
		return Ticket{}, ErrClosed
	}
	m.wg.Add(1)
	m.mu.Unlock()
	close(s.ready)
	go m.supervise(s)
	m.opts.Logger.Info("live session started", "media_id", key.MediaID, "rendition", string(key.Rendition))
	return Ticket{Key: key}, nil
}

// start resolves, opens and encodes. Every failure is reported as an opaque
// sentinel and logged by stage only: the causes can carry the origin.
func (m *Manager) start(ctx context.Context, s *session, tuning store.LiveTuning) error {
	fail := func(stage string, err error) error {
		m.opts.Logger.Warn("live tune failed", "media_id", tuning.MediaID, "stage", stage)
		return err
	}
	origin, err := m.opts.Resolver.ResolveLive(ctx, tuning.LibraryID, tuning.Locator)
	if errors.Is(err, plugin.ErrUnknownLocator) {
		return fail("resolve", ErrUnknownLocator)
	}
	if err != nil {
		return fail("resolve", ErrUnavailable)
	}
	if origin.Validate() != nil {
		return fail("validate", ErrUnavailable)
	}
	sessionCtx, cancel := context.WithCancel(m.base)
	body, err := m.opts.Opener.OpenLive(sessionCtx, origin)
	if err != nil {
		cancel()
		return fail("open", ErrUnavailable)
	}
	dir, err := os.MkdirTemp(m.opts.Root, "live-")
	if err != nil {
		cancel()
		_ = body.Close()
		return fail("scratch", ErrUnavailable)
	}
	var lease *governor.TranscodeLease
	if m.opts.Governor != nil {
		lease = m.opts.Governor.BeginTranscode()
	}
	rendition := s.key.Rendition.ffmpeg()
	rendition.LiveWindow = m.opts.Timeshift
	proc, err := m.opts.Encoder.StartLive(sessionCtx, body, dir, rendition)
	if err != nil {
		if lease != nil {
			lease.Release()
		}
		cancel()
		_ = body.Close()
		_ = os.RemoveAll(dir)
		return fail("encode", ErrUnavailable)
	}
	s.dir, s.proc, s.body, s.cancel, s.lease = dir, proc, body, cancel, lease
	return nil
}

// supervise reaps a session's encode, whether it was stopped or the origin
// ended, and releases everything the session held.
func (m *Manager) supervise(s *session) {
	defer m.wg.Done()
	m.reap(s)
}

func (m *Manager) reap(s *session) {
	err := s.proc.Wait()
	s.cancel()
	_ = s.body.Close()
	if s.lease != nil {
		s.lease.Release()
	}
	_ = os.RemoveAll(s.dir)
	m.mu.Lock()
	if m.sessions[s.key] == s {
		delete(m.sessions, s.key)
	}
	idle := s.idle
	s.running = false
	m.mu.Unlock()
	close(s.done)
	switch {
	case idle:
		m.opts.Logger.Info("live session stopped: no viewers", "media_id", s.key.MediaID, "rendition", string(s.key.Rendition))
	case err != nil:
		m.opts.Logger.Warn("live session ended", "media_id", s.key.MediaID, "rendition", string(s.key.Rendition), "error", err)
	default:
		m.opts.Logger.Info("live session ended: origin closed", "media_id", s.key.MediaID, "rendition", string(s.key.Rendition))
	}
}

func (m *Manager) touchLocked(s *session, viewer string) {
	now := m.opts.Now()
	s.lastSeen = now
	if viewer != "" {
		s.viewers[viewer] = now
	}
}

func (m *Manager) libraryCountLocked(libraryID store.LibraryID) int {
	n := 0
	for _, s := range m.sessions {
		if s.libraryID == libraryID {
			n++
		}
	}
	return n
}

func (s *session) waitStarted(ctx context.Context) error {
	select {
	case <-s.ready:
		return s.startErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Sweep stops every running session whose last request is older than the
// grace period, and forgets viewers who have been quiet that long.
func (m *Manager) Sweep() {
	now := m.opts.Now()
	var stale []*session
	m.mu.Lock()
	for key, s := range m.sessions {
		for viewer, seen := range s.viewers {
			if now.Sub(seen) >= m.opts.Grace {
				delete(s.viewers, viewer)
			}
		}
		if s.running && now.Sub(s.lastSeen) >= m.opts.Grace {
			s.idle = true
			delete(m.sessions, key)
			stale = append(stale, s)
		}
	}
	m.mu.Unlock()
	for _, s := range stale {
		s.proc.Stop()
	}
}

func (m *Manager) sweepLoop(interval time.Duration) {
	defer m.wg.Done()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-m.base.Done():
			return
		case <-ticker.C:
			m.Sweep()
		}
	}
}

// Viewers reports how many viewers a running session has had within the
// grace period, and whether it is running.
func (m *Manager) Viewers(key Key) (int, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[key]
	if s == nil || !s.running {
		return 0, false
	}
	return len(s.viewers), true
}

// Sessions reports how many sessions are starting or running.
func (m *Manager) Sessions() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sessions)
}

// Close stops every session and waits for them to be reaped.
func (m *Manager) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	var running []*session
	for key, s := range m.sessions {
		if s.running {
			running = append(running, s)
			delete(m.sessions, key)
		}
	}
	m.mu.Unlock()
	for _, s := range running {
		s.proc.Stop()
	}
	m.cancel()
	m.wg.Wait()
	return os.RemoveAll(m.opts.Root)
}
