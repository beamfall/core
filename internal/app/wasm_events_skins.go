package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/beamfall/core/internal/graph"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/theme"
	sdk "github.com/beamfall/plugin-sdk"
)

const (
	defaultWASMEventQueueCap    = 256
	defaultWASMEventCallTimeout = 10 * time.Second
	defaultWASMEventWarnEvery   = 10 * time.Second
	defaultWASMEventPollEvery   = 2 * time.Second
	defaultWASMEventBatchLimit  = 256
)

// wasmEventItem is one Reveal-checked plugin event awaiting bounded dispatch.
type wasmEventItem struct {
	Event      string
	MediaID    string
	LibraryID  store.LibraryID
	ProfileID  string
	Payload    map[string]any
	OccurredAt time.Time
}

// wasmEventSubscriberChecker reports loaded WASM addons subscribed to an event.
type wasmEventSubscriberChecker interface {
	EventSubscribers(event string) []sdk.ID
}

// wasmEventCatalog is the read surface wasmOutboxEventSource polls.
// *store.Store satisfies it.
type wasmEventCatalog interface {
	LatestEventSeq(ctx context.Context) (int64, error)
	ReadEventOutbox(ctx context.Context, afterSeq int64, limit int) ([]store.OutboxEvent, error)
	Media(ctx context.Context, id store.MediaID, filter store.LibraryFilter) (store.Media, error)
	LibraryVisible(ctx context.Context, id store.LibraryID, filter store.LibraryFilter) (bool, error)
	ActiveSessions(ctx context.Context, now time.Time, filter store.LibraryFilter) ([]store.ActiveSession, error)
}

// wasmEventQueue dispatches plugin events through a bounded buffered channel
// and one consumer so callers never block and shutdown drains pending work
// within the caller's deadline.
type wasmEventQueue struct {
	dispatch    func(ctx context.Context, item wasmEventItem)
	subscribers wasmEventSubscriberChecker
	logger      *slog.Logger
	ch          chan wasmEventItem
	dropped     atomic.Uint64

	mu            sync.Mutex
	started       bool
	closed        bool
	cancelWorkers context.CancelFunc
	wg            sync.WaitGroup

	warnMu   sync.Mutex
	lastWarn time.Time
}

func newWASMEventQueue(dispatcher *wasmEventDispatcher, logger *slog.Logger) *wasmEventQueue {
	var subs wasmEventSubscriberChecker
	var dispatch func(ctx context.Context, item wasmEventItem)
	if dispatcher != nil {
		if dispatcher.host != nil {
			subs = dispatcher.host
		}
		dispatch = func(ctx context.Context, item wasmEventItem) {
			dispatcher.DispatchEventAt(ctx, item.Event, item.OccurredAt, item.MediaID, item.LibraryID, item.ProfileID, item.Payload)
		}
	}
	return newWASMEventQueueWithDispatch(defaultWASMEventQueueCap, subs, dispatch, logger)
}

func newWASMEventQueueWithDispatch(
	capacity int,
	subs wasmEventSubscriberChecker,
	dispatch func(ctx context.Context, item wasmEventItem),
	logger *slog.Logger,
) *wasmEventQueue {
	if capacity <= 0 {
		capacity = defaultWASMEventQueueCap
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &wasmEventQueue{
		dispatch:    dispatch,
		subscribers: subs,
		logger:      logger,
		ch:          make(chan wasmEventItem, capacity),
	}
}

// Start launches the dispatch worker. It is safe to call more than once.
func (q *wasmEventQueue) Start(ctx context.Context) {
	if q == nil {
		return
	}
	q.mu.Lock()
	if q.started || q.closed {
		q.mu.Unlock()
		return
	}
	baseCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	q.started = true
	q.cancelWorkers = cancel
	// A second consumer could deliver a new start before the previous stop.
	q.wg.Add(1)
	go func() {
		defer q.wg.Done()
		for item := range q.ch {
			if baseCtx.Err() != nil {
				return
			}
			if q.dispatch == nil {
				continue
			}
			q.dispatch(baseCtx, item)
		}
	}()
	q.mu.Unlock()
}

// Stop closes the queue, drains buffered events up to ctx's deadline, and waits
// for all worker goroutines to exit cleanly.
func (q *wasmEventQueue) Stop(ctx context.Context) error {
	if q == nil {
		return nil
	}
	q.mu.Lock()
	if !q.closed {
		q.closed = true
		close(q.ch)
	}
	cancel := q.cancelWorkers
	q.mu.Unlock()

	done := make(chan struct{})
	go func() {
		q.wg.Wait()
		close(done)
	}()

	// Reserve the last tenth of the deadline for in-flight calls to unwind.
	// App's worker join bound still guards a non-cooperative subscriber.
	drainCtx := ctx
	if deadline, ok := ctx.Deadline(); ok {
		var stop context.CancelFunc
		drainCtx, stop = context.WithDeadline(ctx, deadline.Add(-time.Until(deadline)/10))
		defer stop()
	}
	select {
	case <-done:
		if cancel != nil {
			cancel()
		}
		return nil
	case <-drainCtx.Done():
		if cancel != nil {
			cancel()
		}
		select {
		case <-done:
			return drainCtx.Err()
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Enqueue attempts a non-blocking write to the bounded queue. When full or
// closed it drops the event, increments the dropped counter, and emits a
// throttled warning without blocking the caller.
func (q *wasmEventQueue) Enqueue(item wasmEventItem) bool {
	if q == nil {
		return false
	}
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return false
	}
	select {
	case q.ch <- item:
		q.mu.Unlock()
		return true
	default:
		q.mu.Unlock()
	}

	total := q.dropped.Add(1)
	now := time.Now()
	q.warnMu.Lock()
	shouldWarn := q.lastWarn.IsZero() || now.Sub(q.lastWarn) >= defaultWASMEventWarnEvery
	if shouldWarn {
		q.lastWarn = now
	}
	q.warnMu.Unlock()
	if shouldWarn && q.logger != nil {
		q.logger.Warn("WASM event queue full; dropping event",
			"event", item.Event,
			"dropped_total", total,
		)
	}
	return false
}

// Dropped returns the total number of events dropped because the queue was full.
func (q *wasmEventQueue) Dropped() uint64 {
	if q == nil {
		return 0
	}
	return q.dropped.Load()
}

// Pending returns the number of events currently buffered in the queue.
func (q *wasmEventQueue) Pending() int {
	if q == nil {
		return 0
	}
	return len(q.ch)
}

func (q *wasmEventQueue) hasSubscribers(event string) bool {
	if q == nil || q.subscribers == nil {
		return false
	}
	return len(q.subscribers.EventSubscribers(event)) > 0
}

// Watched implements graph.WatchedObserver without spawning unbounded goroutines.
func (q *wasmEventQueue) Watched(t graph.WatchedTransition) {
	if q == nil || !q.hasSubscribers("playback.watched") {
		return
	}
	payload := map[string]any{
		"mediaID":   string(t.MediaID),
		"libraryID": string(t.LibraryID),
		"class":     string(t.Class),
		"title":     t.Title,
		"year":      t.Year,
		"watchedAt": t.WatchedAt.UTC().Format(time.RFC3339),
	}
	q.Enqueue(wasmEventItem{
		Event:      "playback.watched",
		MediaID:    string(t.MediaID),
		LibraryID:  t.LibraryID,
		ProfileID:  string(t.ProfileID),
		Payload:    payload,
		OccurredAt: t.WatchedAt.UTC(),
	})
}

type wasmSessionSnapshot struct {
	row   store.ActiveSession
	media store.Media
}

var wasmUnrevealedFilter = store.LibraryFilter{AllLibraries: true, Revealed: false}

// wasmOutboxEventSource polls outbox spine events and active-session transitions
// for WASM addons even when zero webhook endpoints are configured. It skips all
// store reads when no addon subscribes to the corresponding event, seeds cursors
// to the current tail on startup so restarts never replay history, and enforces
// Revealed: false plus !sealedPredicate(libraryID) before enqueueing any event.
type wasmOutboxEventSource struct {
	catalog      wasmEventCatalog
	subscribers  wasmEventSubscriberChecker
	queue        *wasmEventQueue
	sealed       func(store.LibraryID) bool
	logger       *slog.Logger
	pollInterval time.Duration
	batchLimit   int
	now          func() time.Time

	loopGuard *wasmEventLoopGuard

	mu       sync.Mutex
	seeded   bool
	cursor   int64
	sessions map[string]wasmSessionSnapshot
	primed   bool
}

func newWASMOutboxEventSource(
	catalog wasmEventCatalog,
	subscribers wasmEventSubscriberChecker,
	queue *wasmEventQueue,
	sealed func(store.LibraryID) bool,
	logger *slog.Logger,
) *wasmOutboxEventSource {
	if logger == nil {
		logger = slog.Default()
	}
	return &wasmOutboxEventSource{
		catalog:      catalog,
		subscribers:  subscribers,
		queue:        queue,
		sealed:       sealed,
		logger:       logger,
		pollInterval: defaultWASMEventPollEvery,
		batchLimit:   defaultWASMEventBatchLimit,
		now:          time.Now,
	}
}

func (s *wasmOutboxEventSource) isSealed(id store.LibraryID) bool {
	return id != "" && s.sealed != nil && s.sealed(id)
}

func (s *wasmOutboxEventSource) hasSubscribers(event string) bool {
	return s != nil && s.subscribers != nil && len(s.subscribers.EventSubscribers(event)) > 0
}

func (s *wasmOutboxEventSource) anyOutboxSubscriber() bool {
	return s.hasSubscribers("media.added") ||
		s.hasSubscribers("media.updated") ||
		s.hasSubscribers("media.removed") ||
		s.hasSubscribers("library.scanned")
}

func (s *wasmOutboxEventSource) anyPlaybackSubscriber() bool {
	return s.hasSubscribers("playback.started") || s.hasSubscribers("playback.stopped")
}

func (s *wasmOutboxEventSource) libraryPermitted(ctx context.Context, id store.LibraryID) bool {
	visible, err := s.libraryVisibility(ctx, id)
	return err == nil && visible
}

func (s *wasmOutboxEventSource) libraryVisibility(ctx context.Context, id store.LibraryID) (bool, error) {
	if id == "" || s.isSealed(id) || s.catalog == nil {
		return false, nil
	}
	return s.catalog.LibraryVisible(ctx, id, wasmUnrevealedFilter)
}

// SeedTail moves the outbox cursor to the current tail so startup never replays history.
func (s *wasmOutboxEventSource) SeedTail(ctx context.Context) error {
	if s == nil || s.catalog == nil {
		return nil
	}
	seq, err := s.catalog.LatestEventSeq(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if seq > s.cursor {
		s.cursor = seq
	}
	s.seeded = true
	s.mu.Unlock()
	s.loopGuard.releaseThrough(seq)
	return nil
}

// Run seeds the outbox cursor to tail and polls until ctx is cancelled.
func (s *wasmOutboxEventSource) Run(ctx context.Context) {
	if s == nil || s.catalog == nil || s.queue == nil {
		return
	}
	if err := s.SeedTail(ctx); err != nil && ctx.Err() == nil && s.logger != nil {
		s.logger.WarnContext(ctx, "WASM outbox event source initial seed failed", "error", err)
	}
	ticker := time.NewTicker(s.pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.PollOnce(ctx); err != nil && ctx.Err() == nil && s.logger != nil {
				s.logger.WarnContext(ctx, "WASM outbox event source poll failed", "error", err)
			}
		}
	}
}

// PollOnce runs one poll step across outbox spine events and active playback sessions.
func (s *wasmOutboxEventSource) PollOnce(ctx context.Context) error {
	if s == nil || s.catalog == nil || s.queue == nil {
		return nil
	}
	outboxWanted := s.anyOutboxSubscriber()
	playbackWanted := s.anyPlaybackSubscriber()
	if !outboxWanted && !playbackWanted {
		s.mu.Lock()
		s.seeded = false
		s.cursor = 0
		s.sessions = nil
		s.primed = false
		s.mu.Unlock()
		s.loopGuard.releaseThrough(math.MaxInt64)
		return nil
	}
	if outboxWanted {
		s.mu.Lock()
		seeded := s.seeded
		s.mu.Unlock()
		if !seeded {
			if err := s.SeedTail(ctx); err != nil {
				return err
			}
		}
		if err := s.pollOutbox(ctx); err != nil {
			return err
		}
	} else {
		s.mu.Lock()
		s.seeded = false
		s.cursor = 0
		s.mu.Unlock()
		s.loopGuard.releaseThrough(math.MaxInt64)
	}
	if playbackWanted {
		return s.pollPlayback(ctx)
	}
	s.mu.Lock()
	s.sessions = nil
	s.primed = false
	s.mu.Unlock()
	return nil
}

func (s *wasmOutboxEventSource) pollOutbox(ctx context.Context) error {
	for {
		s.mu.Lock()
		after := s.cursor
		s.mu.Unlock()

		events, err := s.catalog.ReadEventOutbox(ctx, after, s.batchLimit)
		if errors.Is(err, store.ErrEventCursorTooOld) {
			if s.logger != nil {
				s.logger.WarnContext(ctx, "WASM outbox event cursor expired; reseeding to tail", "cursor", after)
			}
			s.mu.Lock()
			s.seeded = false
			s.cursor = 0
			s.mu.Unlock()
			return s.SeedTail(ctx)
		}
		if err != nil {
			return err
		}
		if len(events) == 0 {
			return nil
		}
		for _, ev := range events {
			if err := s.handleOutboxEvent(ctx, ev); err != nil {
				return err
			}
			s.mu.Lock()
			if ev.Seq > s.cursor {
				s.cursor = ev.Seq
			}
			s.mu.Unlock()
		}
		if len(events) < s.batchLimit {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
}

func (s *wasmOutboxEventSource) handleOutboxEvent(ctx context.Context, ev store.OutboxEvent) error {
	switch ev.Kind {
	case store.MediaEventCreated:
		return s.emitMediaEvent(ctx, "media.added", ev)
	case store.MediaEventUpdated:
		return s.emitMediaEvent(ctx, "media.updated", ev)
	case store.MediaEventDeleted:
		return s.emitMediaRemoved(ctx, ev)
	case "library.scanned", "library.scan":
		return s.emitLibraryScannedOutbox(ctx, ev)
	default:
		return nil
	}
}

func (s *wasmOutboxEventSource) emitMediaEvent(ctx context.Context, eventName string, ev store.OutboxEvent) error {
	releaseIfUpdated := func() {
		if eventName == "media.updated" {
			s.loopGuard.releaseSeq(ev.Seq)
		}
	}
	if !s.hasSubscribers(eventName) {
		releaseIfUpdated()
		return nil
	}
	mediaID := strings.TrimSpace(ev.AggregateID)
	if mediaID == "" {
		releaseIfUpdated()
		return nil
	}
	m, err := s.catalog.Media(ctx, store.MediaID(mediaID), wasmUnrevealedFilter)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Hidden, restricted, or gone: fail closed.
		releaseIfUpdated()
		return nil
	}
	if !s.libraryPermitted(ctx, m.LibraryID) {
		releaseIfUpdated()
		return nil
	}
	if !s.queue.Enqueue(wasmEventItem{
		Event:      eventName,
		MediaID:    string(m.ID),
		LibraryID:  m.LibraryID,
		OccurredAt: ev.OccurredAt.UTC(),
		Payload: map[string]any{
			"mediaID":   string(m.ID),
			"libraryID": string(m.LibraryID),
			"title":     m.Title,
			"year":      m.Year,
			"class":     string(m.Class),
			"seq":       ev.Seq,
		},
	}) {
		releaseIfUpdated()
	}
	return nil
}

func (s *wasmOutboxEventSource) emitMediaRemoved(ctx context.Context, ev store.OutboxEvent) error {
	if !s.hasSubscribers("media.removed") {
		return nil
	}
	mediaID := strings.TrimSpace(ev.AggregateID)
	if mediaID == "" || len(ev.Payload) == 0 {
		return nil
	}
	var payload store.MediaDeletedPayload
	if err := json.Unmarshal(ev.Payload, &payload); err != nil || payload.LibraryID == "" {
		return nil
	}
	if !s.libraryPermitted(ctx, payload.LibraryID) {
		return nil
	}
	s.queue.Enqueue(wasmEventItem{
		Event:      "media.removed",
		MediaID:    mediaID,
		LibraryID:  payload.LibraryID,
		OccurredAt: ev.OccurredAt.UTC(),
		Payload: map[string]any{
			"mediaID":   mediaID,
			"libraryID": string(payload.LibraryID),
			"seq":       ev.Seq,
		},
	})
	return nil
}

func (s *wasmOutboxEventSource) emitLibraryScannedOutbox(ctx context.Context, ev store.OutboxEvent) error {
	if !s.hasSubscribers("library.scanned") {
		return nil
	}
	var body map[string]any
	if len(ev.Payload) > 0 {
		_ = json.Unmarshal(ev.Payload, &body)
	}
	libID := store.LibraryID(strings.TrimSpace(ev.AggregateID))
	if libID == "" && body != nil {
		if raw, ok := body["libraryID"].(string); ok {
			libID = store.LibraryID(strings.TrimSpace(raw))
		}
	}
	if !s.libraryPermitted(ctx, libID) {
		return nil
	}
	if body == nil {
		body = map[string]any{}
	}
	body["libraryID"] = string(libID)
	body["seq"] = ev.Seq
	s.queue.Enqueue(wasmEventItem{
		Event:      "library.scanned",
		LibraryID:  libID,
		OccurredAt: ev.OccurredAt.UTC(),
		Payload:    body,
	})
	return nil
}

// NotifyLibraryScanned enqueues a Reveal- and seal-checked "library.scanned"
// event for callers (e.g. scan completion hooks) since the outbox does not
// emit a scan-completion row directly.
func (s *wasmOutboxEventSource) NotifyLibraryScanned(ctx context.Context, libraryID store.LibraryID, payload map[string]any) bool {
	if s == nil || s.queue == nil || !s.hasSubscribers("library.scanned") {
		return false
	}
	if !s.libraryPermitted(ctx, libraryID) {
		return false
	}
	body := make(map[string]any, len(payload)+1)
	for k, v := range payload {
		body[k] = v
	}
	body["libraryID"] = string(libraryID)
	return s.queue.Enqueue(wasmEventItem{
		Event:      "library.scanned",
		LibraryID:  libraryID,
		OccurredAt: s.now().UTC(),
		Payload:    body,
	})
}

func (snap wasmSessionSnapshot) event(name string, now time.Time) wasmEventItem {
	return wasmEventItem{
		Event:      name,
		MediaID:    string(snap.media.ID),
		LibraryID:  snap.media.LibraryID,
		ProfileID:  string(snap.row.ProfileID),
		OccurredAt: now,
		Payload: map[string]any{
			"sessionID":   string(snap.row.SessionID),
			"mediaID":     string(snap.media.ID),
			"libraryID":   string(snap.media.LibraryID),
			"title":       snap.media.Title,
			"year":        snap.media.Year,
			"class":       string(snap.media.Class),
			"profileName": snap.row.ProfileName,
			"deviceName":  snap.row.DeviceName,
		},
	}
}

func (s *wasmOutboxEventSource) pollPlayback(ctx context.Context) error {
	now := s.now().UTC()
	rows, err := s.catalog.ActiveSessions(ctx, now, wasmUnrevealedFilter)
	if err != nil {
		return err
	}

	s.mu.Lock()
	previous := s.sessions
	primed := s.primed
	s.mu.Unlock()

	current := make(map[string]wasmSessionSnapshot, len(rows))
	hidden := make(map[string]bool)
	var lookupErr error
	for _, row := range rows {
		key := string(row.SessionID) + "|" + string(row.MediaID)
		if strings.TrimSpace(row.Title) == "" {
			hidden[key] = true
			continue
		}
		visible, err := s.libraryVisibility(ctx, row.LibraryID)
		if err == nil && !visible {
			hidden[key] = true
			continue
		}
		// A tie reports an arbitrary Profile. Keep the last confirmed snapshot
		// until both visibility and attribution are known.
		if err != nil || row.ProfileTied || row.ProfileID == "" {
			if err != nil {
				lookupErr = err
			}
			if prev, ok := previous[key]; ok {
				current[key] = prev
			}
			continue
		}
		if prev, ok := previous[key]; ok {
			current[key] = wasmSessionSnapshot{row: row, media: prev.media}
			continue
		}
		m, mErr := s.catalog.Media(ctx, row.MediaID, wasmUnrevealedFilter)
		if mErr != nil {
			continue
		}
		visible, err = s.libraryVisibility(ctx, m.LibraryID)
		if err != nil {
			lookupErr = err
			continue
		}
		if !visible {
			continue
		}
		current[key] = wasmSessionSnapshot{row: row, media: m}
	}

	if primed {
		starts := s.hasSubscribers("playback.started")
		stops := s.hasSubscribers("playback.stopped")
		// A media switch changes the key, so finish ended items before starts.
		pendingStop := make(map[store.SessionID]bool)
		if stops {
			for _, key := range sortedSessionKeys(previous) {
				if _, still := current[key]; still || hidden[key] {
					continue
				}
				snap := previous[key]
				_, visible, visErr := s.visibleSessionMedia(ctx, snap)
				if visErr != nil {
					current[key] = snap
					pendingStop[snap.row.SessionID] = true
					lookupErr = visErr
					continue
				}
				if !visible {
					continue
				}
				s.queue.Enqueue(snap.event("playback.stopped", now))
			}
		}
		for _, key := range sortedSessionKeys(current) {
			snap := current[key]
			prev, existed := previous[key]
			if pendingStop[snap.row.SessionID] {
				// Retry the transition together, without delaying other sessions.
				if existed {
					current[key] = prev
				} else {
					delete(current, key)
				}
				continue
			}
			if existed {
				if prev.row.ProfileID == snap.row.ProfileID {
					continue
				}
				// A profile switch ends the old playback before starting the new one.
				// Recheck visibility once for both events and retry them together.
				media, visible, err := s.visibleSessionMedia(ctx, prev)
				if err != nil {
					current[key] = prev
					lookupErr = err
					continue
				}
				if !visible {
					delete(current, key)
					hidden[key] = true
					continue
				}
				snap.media = media
				current[key] = snap
				if stops {
					s.queue.Enqueue(prev.event("playback.stopped", now))
				}
			}
			if starts {
				s.queue.Enqueue(snap.event("playback.started", now))
			}
		}
	}

	s.mu.Lock()
	s.sessions = current
	s.primed = true
	s.mu.Unlock()
	return lookupErr
}

func (s *wasmOutboxEventSource) visibleSessionMedia(ctx context.Context, snap wasmSessionSnapshot) (store.Media, bool, error) {
	if s.isSealed(snap.row.LibraryID) || s.isSealed(snap.media.LibraryID) {
		return store.Media{}, false, nil
	}
	m, err := s.catalog.Media(ctx, snap.row.MediaID, wasmUnrevealedFilter)
	var notFound store.ValidationError
	if errors.As(err, &notFound) {
		return store.Media{}, false, nil
	}
	if err != nil {
		return store.Media{}, false, err
	}
	visible, err := s.libraryVisibility(ctx, m.LibraryID)
	if err != nil || !visible || strings.TrimSpace(m.Title) == "" {
		return store.Media{}, false, err
	}
	return m, true, nil
}

func sortedSessionKeys(m map[string]wasmSessionSnapshot) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// --- .bfp Skin Pack -> ADR-0231 Schema v3 Theme Resolution ---

var bfpSkinCamelToRole = map[string]string{
	"bgRoot":          "bg-root",
	"bgSurface":       "bg-surface",
	"bgRaised":        "bg-raised",
	"bgOverlay":       "bg-overlay",
	"lineSoft":        "line-soft",
	"borderStrong":    "border-strong",
	"textMuted":       "text-muted",
	"accentInk":       "accent-ink",
	"accentOnLight":   "accent-on-light",
	"focusRing":       "focus-ring",
	"stateDirect":     "state-direct",
	"stateRemote":     "state-remote",
	"stateRestricted": "state-restricted",
	"stateWarning":    "state-warning",
	"stateDanger":     "state-danger",
}

func mapBFPSkinToken(name string) (string, bool) {
	if mapped, ok := bfpSkinCamelToRole[name]; ok {
		return mapped, true
	}
	if slices.Contains(theme.Roles, name) {
		return name, true
	}
	return "", false
}

func clampThemeName(name string) string {
	const maxRunes = 64
	name = strings.TrimSpace(name)
	if utf8.RuneCountInString(name) <= maxRunes {
		return name
	}
	runes := []rune(name)
	return strings.TrimSpace(string(runes[:maxRunes]))
}

// bfpSkinToThemeDocument converts a validated .bfp skin declaration into a
// canonical ADR-0231 Schema v3 theme document validated by internal/theme.
func bfpSkinToThemeDocument(pluginID string, skin plugin.BFPManifestSkin) (string, error) {
	_ = pluginID
	if skin.Mode != "dark" && skin.Mode != "light" {
		return "", fmt.Errorf("bfp skin %q: unsupported mode %q", skin.ID, skin.Mode)
	}
	overrides := make(map[string]string, len(skin.Tokens))
	for rawKey, rawVal := range skin.Tokens {
		role, ok := mapBFPSkinToken(strings.TrimSpace(rawKey))
		if !ok {
			continue
		}
		val := strings.ToLower(strings.TrimSpace(rawVal))
		if val == "" {
			continue
		}
		overrides[role] = val
	}
	if len(overrides) == 0 {
		return "", fmt.Errorf("bfp skin %q: no recognized ADR-0231 color roles", skin.ID)
	}
	docObj := map[string]any{
		"schema_version": theme.SchemaVersion,
		"color_overrides": map[string]map[string]string{
			skin.Mode: overrides,
		},
	}
	if name := clampThemeName(skin.Name); name != "" {
		docObj["name"] = name
	}
	raw, err := json.Marshal(docObj)
	if err != nil {
		return "", err
	}
	decoded, err := theme.Decode(raw)
	if err != nil {
		return "", err
	}
	if err := theme.Validate(decoded); err != nil {
		return "", err
	}
	return string(raw), nil
}

type cachedBFPSkin struct {
	pluginID string
	entry    graph.PluginSkinEntry
}

// bfpSkinCatalog caches an immutable, sorted snapshot of parsed .bfp skins
// refreshed atomically on hot reload so request-time theme reads never race
// Inventory.Apply or reparse plugin archives.
type bfpSkinCatalog struct {
	mu    sync.RWMutex
	skins []cachedBFPSkin
}

func newBFPSkinCatalog(inventory *plugin.Inventory) *bfpSkinCatalog {
	c := &bfpSkinCatalog{}
	c.Refresh(inventory)
	return c
}

func parseBFPSkinSnapshot(inventory *plugin.Inventory) []cachedBFPSkin {
	if inventory == nil {
		return nil
	}
	var parsed []cachedBFPSkin
	seen := make(map[string]bool)
	for _, entry := range inventory.ActiveEntries() {
		if !plugin.IsBFP(entry.Artifact) {
			continue
		}
		pkg, err := plugin.ParseBFP(entry.Artifact)
		if err != nil {
			continue
		}
		if !sdk.CompatibleWithSDK(pkg.Bundle, sdk.Version) {
			continue
		}
		pid := string(pkg.Bundle.ID)
		for _, skin := range pkg.Manifest.Skins {
			doc, err := bfpSkinToThemeDocument(pid, skin)
			if err != nil {
				continue
			}
			id := graph.PluginSkinIDPrefix + pid + ":" + skin.ID
			if seen[id] {
				continue
			}
			seen[id] = true
			parsed = append(parsed, cachedBFPSkin{
				pluginID: pid,
				entry: graph.PluginSkinEntry{
					ID:       id,
					Document: doc,
				},
			})
		}
	}
	sort.Slice(parsed, func(i, j int) bool { return parsed[i].entry.ID < parsed[j].entry.ID })
	return parsed
}

func (c *bfpSkinCatalog) Refresh(inventory *plugin.Inventory) {
	if c == nil {
		return
	}
	snap := parseBFPSkinSnapshot(inventory)
	c.mu.Lock()
	c.skins = snap
	c.mu.Unlock()
}

func (c *bfpSkinCatalog) ActiveEntries(ctx context.Context, st *store.Store) ([]graph.PluginSkinEntry, error) {
	if c == nil {
		return nil, nil
	}
	overrides := map[string]bool{}
	if st != nil {
		ov, err := st.PluginActivations(ctx)
		if err != nil {
			return nil, err
		}
		overrides = ov
	}
	c.mu.RLock()
	snap := c.skins
	c.mu.RUnlock()
	var out []graph.PluginSkinEntry
	for _, item := range snap {
		if active, hasOverride := overrides[item.pluginID]; hasOverride && !active {
			continue
		}
		out = append(out, item.entry)
	}
	return out, nil
}

// activeBFPSkinEntries enumerates all valid skins declared by active, enabled,
// SDK-compatible .bfp packages in the plugin inventory.
func activeBFPSkinEntries(ctx context.Context, inventory *plugin.Inventory, st *store.Store) ([]graph.PluginSkinEntry, error) {
	return newBFPSkinCatalog(inventory).ActiveEntries(ctx, st)
}
