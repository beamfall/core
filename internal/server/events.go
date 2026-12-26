package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

// EventStore is the SSE surface's slice of the store (interface at the
// consumer, ADR-0016): the append-only outbox read, the reveal-filtered Media
// lookup that gates create/update events, and the Library-visibility check that
// gates deletion events (whose Media row is already gone, so a live read would
// drop them — see eventPermitted).
type EventStore interface {
	ReadEventOutbox(ctx context.Context, afterSeq int64, limit int) ([]store.OutboxEvent, error)
	Media(ctx context.Context, id store.MediaID, filter store.LibraryFilter) (store.Media, error)
	LibraryVisible(ctx context.Context, id store.LibraryID, filter store.LibraryFilter) (bool, error)
	// EventOutboxChanged returns a channel closed by the next committed outbox
	// write. Taken before a read and waited on after it, it never misses a write.
	EventOutboxChanged() <-chan struct{}
}

// GroupSyncSubscriber delivers ephemeral Conductor group.sync signals in memory
// to active /api/events SSE streams without touching the SQLite outbox.
type GroupSyncSubscriber interface {
	Subscribe() (<-chan store.GroupSyncPayload, func())
}

// SetGroupSyncHub wires the in-memory group.sync pub/sub hub for /api/events.
func (s *Server) SetGroupSyncHub(hub GroupSyncSubscriber) {
	s.groupSyncHub = hub
}

// eventFallbackPollInterval is how long an idle stream waits before it reads
// the outbox without having been woken. Streams are woken by the store's
// commit signal (EventOutboxChanged), so this read only catches an event from
// a writer that cannot signal: another process on the same data directory.
const eventFallbackPollInterval = 30 * time.Second

// eventBatchLimit bounds how many outbox rows one poll reads, so a reader that
// reconnects far behind the tail catches up in bounded steps instead of one
// unbounded query.
const eventBatchLimit = 256

// eventKeepaliveInterval is how long a stream may go without writing before it
// sends an SSE comment frame. Idle streams through the relay or an operator's
// reverse proxy are otherwise dropped silently, and the failed write is how the
// handler learns its peer is gone. The stream wakes when the frame is due, so
// 10 s keeps the observed gap under 15 s.
const eventKeepaliveInterval = 10 * time.Second

// eventScopeRecheckInterval bounds how long a stream trusts its cached Scope
// while idle. The Scope is always re-derived before a batch of events is
// filtered (see eventStream), so this only bounds how long a revoked or expired
// session's idle stream stays open without delivering anything.
const eventScopeRecheckInterval = 5 * time.Second

// eventStreamsPerPrincipal caps concurrently open streams per session, API
// token or scoped key.
const eventStreamsPerPrincipal = 8

type beforeEventEmit func(context.Context) (store.ProfileID, store.LibraryFilter, error)

// eventStreamState tracks open event streams for the per-principal cap and
// the open-streams gauge. The duration and resolver fields are test seams; zero
// values mean the package defaults and auth.Service.ScopeFromRequest.
type eventStreamState struct {
	mu        sync.Mutex
	perKey    map[string]int
	open      int
	keepalive time.Duration
	recheck   time.Duration
	fallback  time.Duration
	resolve   func(context.Context, *http.Request) (auth.Scope, error)
	shutdown  chan struct{}
	closed    bool
}

func (e *eventStreamState) shutdownChan() <-chan struct{} {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.shutdown == nil {
		e.shutdown = make(chan struct{})
	}
	return e.shutdown
}

func (e *eventStreamState) close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return
	}
	e.closed = true
	if e.shutdown == nil {
		e.shutdown = make(chan struct{})
	}
	close(e.shutdown)
}

// CloseEventStreams signals every active /api/events and /v1/events SSE stream
// to exit immediately. Register this with http.Server.RegisterOnShutdown so
// long-lived idle event streams do not hold Shutdown until the forced-close
// bound, while normal in-flight HTTP requests still drain gracefully.
//
// The close is permanent: once called, this Server refuses new event streams
// for the rest of its life. That matches App.Run, which cannot be called twice
// on one App, so there is no restart path that would need streams again.
func (s *Server) CloseEventStreams() {
	s.eventStreams.close()
}

// acquire reserves a stream slot for key, reporting false when key already
// holds limit open streams.
func (e *eventStreamState) acquire(key string, limit int) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.perKey == nil {
		e.perKey = map[string]int{}
	}
	if e.perKey[key] >= limit {
		return false
	}
	e.perKey[key]++
	e.open++
	return true
}

func (e *eventStreamState) release(key string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.perKey[key] <= 1 {
		delete(e.perKey, key)
	} else {
		e.perKey[key]--
	}
	e.open--
}

// openStreams is the number of currently open event streams.
func (e *eventStreamState) openStreams() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.open
}

// eventStreamKey names the principal a stream counts against. Each credential
// kind gets its own namespace so ids cannot collide across kinds.
func eventStreamKey(scope auth.Scope) string {
	switch {
	case scope.APIKeyID != "":
		return "key:" + scope.APIKeyID
	case scope.APITokenID != "":
		return "token:" + scope.APITokenID
	default:
		return "session:" + string(scope.SessionID)
	}
}

func (s *Server) eventScope(ctx context.Context, r *http.Request) (auth.Scope, error) {
	if s.eventStreams.resolve != nil {
		return s.eventStreams.resolve(ctx, r)
	}
	return s.auth.ScopeFromRequest(ctx, r)
}

func (s *Server) eventKeepalive() time.Duration {
	if s.eventStreams.keepalive > 0 {
		return s.eventStreams.keepalive
	}
	return eventKeepaliveInterval
}

func (s *Server) eventFallbackPoll() time.Duration {
	if s.eventStreams.fallback > 0 {
		return s.eventStreams.fallback
	}
	return eventFallbackPollInterval
}

func (s *Server) eventScopeRecheck() time.Duration {
	if s.eventStreams.recheck > 0 {
		return s.eventStreams.recheck
	}
	return eventScopeRecheckInterval
}

// SetEvents wires the SSE surface's store. The /api/events route is always
// mounted (the Reveal registry's completeness invariant — no surface escapes
// it); without a wired store the handler reports the stream unavailable rather
// than serving an unfiltered firehose.
func (s *Server) SetEvents(events EventStore) {
	s.events = events
}

// EventStreamObserver hears when a session's event stream opens and closes.
// Watch Party presence uses it to remove a member whose tab closed without
// leaving (CORE-1763). Only session streams are reported; developer keys and
// admin tokens are not party members.
type EventStreamObserver interface {
	EventStreamOpened(session store.SessionID)
	EventStreamClosed(session store.SessionID)
}

// EventStreamHeartbeatObserver is an optional extension of EventStreamObserver
// notified when a session's event stream flushes a keepalive or event frame,
// driving player-display presence heartbeats (ADR-0240 D9).
type EventStreamHeartbeatObserver interface {
	EventStreamHeartbeat(session store.SessionID)
}

// PlayerControllerEventStore is the optional slice of EventStore used to
// evaluate Player Profile controller membership live per SSE event delivery.
type PlayerControllerEventStore interface {
	IsPlayerController(ctx context.Context, playerProfileID, callerProfileID store.ProfileID) (bool, error)
}

// PartyScreenEventStore is the optional slice of EventStore used to verify
// active screen ownership on SSE subscriptions and party stage events.
type PartyScreenEventStore interface {
	PartyScreenOwnedBySession(ctx context.Context, screenID string, authSessionID store.SessionID) (bool, error)
}

// SetEventStreamObserver wires the observer told about session event streams.
func (s *Server) SetEventStreamObserver(observer EventStreamObserver) {
	s.streamObserver = observer
}

// events streams the reveal-filtered event outbox as Server-Sent Events.
// It is an EventFanout Reveal surface: every Media-scoped event is
// resolved through the caller's LibraryFilter before it is written, so an
// event for restricted Media never reaches an unrevealed session — the same
// reveal boundary the JSON read surfaces enforce, applied to a long-lived
// delivery channel. Job-scoped events carry no library content (a job status
// is not catalog content) and are always delivered.
//
// The stream first drains the backlog the client has not seen (cursor via the
// Last-Event-ID header or the ?after= query), then tails for new events until
// the client disconnects.
func (s *Server) eventStream(w http.ResponseWriter, r *http.Request, beforeEmit beforeEventEmit, cacheControl string) {
	// Gate the handshake: an invalid session is rejected with a 401 before any
	// stream headers are written. The resolved Scope seeds the loop's cache; the
	// loop re-derives it before filtering any events, so reveal/revocation/expiry
	// changes still take effect before the next delivery.
	scope, err := s.eventScope(r.Context(), r)
	if err != nil {
		writeScopeError(w, r, err, "invalid session")
		return
	}
	// Per-route scope enforcement: a scoped developer key must
	// carry events-subscribe to open the SSE stream. Session- and admin-token-
	// authenticated callers carry no API scopes and are unaffected — their
	// existing session/Reveal gating is the whole authorization for them.
	if scope.IsScopedKey() && !scope.HasAPIScope(store.ScopeEventsSubscribe) {
		writeError(w, r, http.StatusForbidden, "API key missing required scope: events-subscribe")
		return
	}
	if s.events == nil {
		writeError(w, r, http.StatusServiceUnavailable, "event stream unavailable")
		return
	}
	requestedScreenID := strings.TrimSpace(r.URL.Query().Get("screenID"))
	if requestedScreenID != "" {
		ps, ok := s.events.(PartyScreenEventStore)
		if !ok || scope.SessionID == "" {
			writeError(w, r, http.StatusNotFound, "screen not found")
			return
		}
		owned, err := ps.PartyScreenOwnedBySession(r.Context(), requestedScreenID, scope.SessionID)
		if err != nil || !owned {
			writeError(w, r, http.StatusNotFound, "screen not found")
			return
		}
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		// No streaming transport (should not happen on the production server);
		// fail loudly rather than buffer the whole stream.
		writeError(w, r, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	shutdownCh := s.eventStreams.shutdownChan()
	select {
	case <-shutdownCh:
		writeError(w, r, http.StatusServiceUnavailable, "server shutting down")
		return
	default:
	}

	key := eventStreamKey(scope)
	if !s.eventStreams.acquire(key, eventStreamsPerPrincipal) {
		writeError(w, r, http.StatusTooManyRequests, "too many open event streams for this session")
		return
	}
	defer s.eventStreams.release(key)
	if s.streamObserver != nil && scope.SessionID != "" && scope.APIKeyID == "" && scope.APITokenID == "" {
		s.streamObserver.EventStreamOpened(scope.SessionID)
		defer s.streamObserver.EventStreamClosed(scope.SessionID)
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", cacheControl)
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	cursor := resumeCursor(r)
	ctx, cancelStream := context.WithCancel(r.Context())
	defer cancelStream()
	go func() {
		select {
		case <-shutdownCh:
			cancelStream()
		case <-ctx.Done():
		}
	}()
	keepalive := s.eventKeepalive()
	recheck := s.eventScopeRecheck()
	fallback := s.eventFallbackPoll()
	lastWrite := time.Now()
	scopeCheckedAt := lastWrite
	// The stream sleeps until the store signals a committed outbox write or the
	// next deadline (Scope re-check, keepalive, fallback read) comes due.
	timer := time.NewTimer(fallback)
	defer timer.Stop()
	var syncCh <-chan store.GroupSyncPayload
	if s.groupSyncHub != nil {
		ch, unsub := s.groupSyncHub.Subscribe()
		defer unsub()
		syncCh = ch
	}
	// fresh marks a Scope derived during the current pass: the periodic
	// re-check's. The handshake's Scope is not fresh: the header flush can block
	// long enough for a revocation, so the first backlog re-derives it too.
	fresh := false
	refreshScope := func() error {
		next, err := s.eventScope(ctx, r)
		if err != nil {
			return err
		}
		scope, scopeCheckedAt, fresh = next, time.Now(), true
		return nil
	}
	// currentScope is what drainEvents filters with. Re-deriving here, only when
	// the outbox has something to deliver, keeps the ADR-0004 Reveal contract on
	// this long-lived transport — a relock, revocation, expiry or
	// access-schedule change is seen before the next event is written — while
	// an idle stream reads nothing between deadlines. A session that can no longer resolve
	// a Scope ends the stream.
	currentScope := func() (store.ProfileID, store.LibraryFilter, error) {
		if !fresh {
			if err := refreshScope(); err != nil {
				return "", store.LibraryFilter{}, err
			}
		}
		return scope.ProfileID, scope.LibraryFilter(), nil
	}

	for {
		// Take the signal before reading: a write that commits after the read
		// below has already closed this channel, so the wait cannot miss it.
		changed := s.events.EventOutboxChanged()

		next, wrote, err := s.drainEventsForSession(ctx, w, flusher, cursor, beforeEmit, currentScope, func() (store.SessionID, store.LibraryFilter, string) {
			return scope.SessionID, scope.PlaybackFilter(), requestedScreenID
		})
		fresh = false
		if err != nil {
			var readErr *eventOutboxReadError
			if errors.As(err, &readErr) && !errors.Is(readErr.err, context.Canceled) && !errors.Is(readErr.err, context.DeadlineExceeded) {
				slog.ErrorContext(ctx, "event stream outbox read failed", "handler", "/api/events", "cursor", cursor, "error", err)
			}
			return // store error or client gone: end the stream
		}
		cursor = next
		readAt := time.Now()
		if wrote {
			lastWrite = readAt
			s.notifyStreamHeartbeat(scope)
		}

		// Wait for a write, or for the fallback read to come due. The Scope
		// re-check and the keepalive come due in between without reading the
		// outbox, so an idle stream costs no outbox reads beyond the fallback.
		for woken := false; !woken; {
			now := time.Now()
			// An idle stream still re-checks its Scope periodically, so a revoked
			// or expired session's stream ends rather than staying open.
			if now.Sub(scopeCheckedAt) >= recheck {
				if err := refreshScope(); err != nil {
					return
				}
				fresh = false
			}
			if now.Sub(lastWrite) >= keepalive {
				if err := writeKeepalive(w, flusher); err != nil {
					return // peer gone: release the handler
				}
				lastWrite = now
				s.notifyStreamHeartbeat(scope)
			}
			if now.Sub(readAt) >= fallback {
				break
			}
			timer.Reset(min(scopeCheckedAt.Add(recheck).Sub(now), lastWrite.Add(keepalive).Sub(now), readAt.Add(fallback).Sub(now)))
			select {
			case <-ctx.Done():
				return
			case <-changed:
				woken = true
			case payload := <-syncCh:
				if err := refreshScope(); err != nil {
					return
				}
				fresh = false
				if scope.ProfileID == "" || payload.ProfileID != scope.ProfileID {
					continue
				}
				if payload.Item != "" {
					if _, err := s.events.Media(ctx, payload.Item, scope.LibraryFilter()); err != nil {
						continue
					}
				}
				raw, err := json.Marshal(payload)
				if err != nil {
					continue
				}
				if err := writeSSEEvent(w, store.OutboxEvent{
					AggregateType: store.OutboxAggregateGroup,
					AggregateID:   payload.GroupID,
					Kind:          store.GroupSyncKind,
					Payload:       raw,
				}); err != nil {
					return
				}
				flusher.Flush()
				lastWrite = time.Now()
				s.notifyStreamHeartbeat(scope)
			case <-timer.C:
			}
		}
	}
}

// drainEvents writes every currently-pending, reveal-permitted event after
// cursor and returns the new cursor. Filtered-out events still advance the
// cursor (so a relocked session does not re-examine them forever) but are never
// written — a hidden event is indistinguishable from no event.
func (s *Server) drainEvents(ctx context.Context, w http.ResponseWriter, flusher http.Flusher, profileID store.ProfileID, filter store.LibraryFilter, cursor int64, beforeEmit beforeEventEmit) (int64, error) {
	next, _, err := s.drainEventsWith(ctx, w, flusher, cursor, beforeEmit, func() (store.ProfileID, store.LibraryFilter, error) {
		return profileID, filter, nil
	})
	return next, err
}

// drainEventsWith is drainEvents with the subscriber's Profile and filter
// resolved lazily: scope is called once, and only when the outbox read finds
// something to act on, so an empty poll costs exactly one store read. It also
// reports whether anything was written.
func (s *Server) drainEventsWith(ctx context.Context, w http.ResponseWriter, flusher http.Flusher, cursor int64, beforeEmit beforeEventEmit, scope func() (store.ProfileID, store.LibraryFilter, error)) (int64, bool, error) {
	return s.drainEventsForSession(ctx, w, flusher, cursor, beforeEmit, scope, nil)
}

func (s *Server) drainEventsForSession(
	ctx context.Context,
	w http.ResponseWriter,
	flusher http.Flusher,
	cursor int64,
	beforeEmit beforeEventEmit,
	scope func() (store.ProfileID, store.LibraryFilter, error),
	sessionExtras func() (store.SessionID, store.LibraryFilter, string),
) (int64, bool, error) {
	wrote := false
	resolved := false
	var profileID store.ProfileID
	var filter store.LibraryFilter
	var sessionID store.SessionID
	var playbackFilter store.LibraryFilter
	var requestedScreenID string
	resolve := func() error {
		if resolved {
			return nil
		}
		var err error
		profileID, filter, err = scope()
		if err == nil && sessionExtras != nil {
			sessionID, playbackFilter, requestedScreenID = sessionExtras()
		} else {
			playbackFilter = filter
			playbackFilter.PlaybackGate = true
		}
		resolved = err == nil
		return err
	}
	for {
		events, err := s.events.ReadEventOutbox(ctx, cursor, eventBatchLimit)
		if err != nil {
			if errors.Is(err, store.ErrEventCursorTooOld) {
				if err := resolve(); err != nil {
					return cursor, wrote, err
				}
				if beforeEmit != nil {
					if _, _, err := beforeEmit(ctx); err != nil {
						return cursor, wrote, err
					}
				}
				if err := writeFullRefreshEvent(w); err != nil {
					return cursor, wrote, err
				}
				flusher.Flush()
				// The client must replace its local state before it can resume.
				// End this connection after the one-shot instruction; retaining the
				// stale cursor would emit the same full-refresh event every poll.
				return cursor, true, store.ErrEventCursorTooOld
			}
			return cursor, wrote, &eventOutboxReadError{err: err}
		}
		if len(events) == 0 {
			return cursor, wrote, nil
		}
		if err := resolve(); err != nil {
			return cursor, wrote, err
		}
		for _, event := range events {
			cursor = event.Seq
			currentProfileID := profileID
			currentFilter := filter
			currentPlaybackFilter := playbackFilter
			if beforeEmit != nil {
				currentProfileID, currentFilter, err = beforeEmit(ctx)
				if err != nil {
					return cursor, wrote, err
				}
				currentPlaybackFilter = currentFilter
				currentPlaybackFilter.PlaybackGate = true
			}
			delivered, permitted := s.filterEventForSession(ctx, event, sessionID, currentProfileID, currentFilter, currentPlaybackFilter, requestedScreenID)
			if !permitted {
				continue
			}
			if err := writeSSEEvent(w, delivered); err != nil {
				return cursor, wrote, err
			}
			wrote = true
		}
		flusher.Flush()
		if len(events) < eventBatchLimit {
			return cursor, wrote, nil
		}
	}
}

type eventOutboxReadError struct {
	err error
}

func (e *eventOutboxReadError) Error() string {
	return "event stream outbox read failed: " + e.err.Error()
}

func (e *eventOutboxReadError) Unwrap() error {
	return e.err
}

// eventPermitted reports whether event may reach a session with this filter.
// Every non-Media aggregate carries no catalog content and is always permitted.
//
// Media-scoped events split by kind because a deletion's Media row is gone:
//   - media.deleted is gated by the deleted Media's Library (carried in the
//     event payload, store-written): the event reaches a session only when that
//     Library is visible under the filter (its AllowedIDs allow-list AND the
//     restricted-Library reveal guard). A live Media read here would resolve the
//     now-trashed row to not-found and silently drop every deletion. Filtering by
//     Library preserves Reveal — a deletion in a restricted Library never reaches
//     an unrevealed session — without re-reading the gone row, and an empty or
//     unknown LibraryID fails closed (LibraryVisible returns false), so the
//     deletion stream is never an existence oracle for a hidden Library.
//   - every other Media event (created/updated) is gated through the reveal-
//     filtered live Media read: a hidden or unknown id both resolve to not-found,
//     so the stream cannot be used as an existence oracle for hidden Media.
//
// Session-control events are the cross-device transport channel:
// a command one device issued against another's session. They are gated on TWO
// axes, both fail-closed:
//   - Profile: the event reaches a subscriber only when the subscriber's
//     Profile equals the target session's Profile (carried in the payload,
//     store-written). A different-Profile subscriber — even on the same SSE
//     stream — never observes the command, so cross-device control can never
//     cross a Profile boundary (the hard same-Profile constraint).
//   - Reveal: when the command names a Media (skip/pause/resume of an active
//     playback), that Media is reveal-filtered through the subscriber's live
//     filter exactly like a created/updated event — a command for restricted
//     Media never reaches an unrevealed subscriber, so the transport channel is
//     not a reveal side-channel. Each entry of playingMediaIDs (the receiver's
//     anchor set) is filtered the same way. A command with no Media (none
//     resolved at issue time) skips the Media read and rides only the Profile gate.
func (s *Server) notifyStreamHeartbeat(scope auth.Scope) {
	if s.streamObserver == nil || scope.SessionID == "" || scope.APIKeyID != "" || scope.APITokenID != "" {
		return
	}
	if hb, ok := s.streamObserver.(EventStreamHeartbeatObserver); ok {
		hb.EventStreamHeartbeat(scope.SessionID)
	}
}

func (s *Server) eventPermitted(ctx context.Context, event store.OutboxEvent, profileID store.ProfileID, filter store.LibraryFilter) bool {
	_, permitted := s.filterEvent(ctx, event, profileID, filter)
	return permitted
}

func (s *Server) filterEvent(ctx context.Context, event store.OutboxEvent, profileID store.ProfileID, filter store.LibraryFilter) (store.OutboxEvent, bool) {
	pb := filter
	pb.PlaybackGate = true
	return s.filterEventForSession(ctx, event, "", profileID, filter, pb, "")
}

func (s *Server) filterEventForSession(ctx context.Context, event store.OutboxEvent, sessionID store.SessionID, profileID store.ProfileID, filter, playbackFilter store.LibraryFilter, requestedScreenID string) (store.OutboxEvent, bool) {
	if event.AggregateType == store.OutboxAggregateParty {
		var payload store.PartyStageEventPayload
		if err := json.Unmarshal(event.Payload, &payload); err != nil {
			return event, false
		}
		if sessionID == "" || profileID == "" || payload.AuthSessionID != sessionID || payload.ProfileID != profileID {
			return event, false
		}
		if requestedScreenID != "" && payload.ScreenID != requestedScreenID {
			return event, false
		}
		if payload.Action != store.PartyStageActionReleased {
			ps, ok := s.events.(PartyScreenEventStore)
			if !ok {
				return event, false
			}
			owned, err := ps.PartyScreenOwnedBySession(ctx, payload.ScreenID, sessionID)
			if err != nil || !owned {
				return event, false
			}
		}
		if payload.MediaID != "" {
			if _, err := s.events.Media(ctx, payload.MediaID, playbackFilter); err != nil {
				payload.MediaID = ""
				raw, err := json.Marshal(payload)
				if err != nil {
					return event, false
				}
				event.Payload = raw
			}
		}
		return event, true
	}
	if event.AggregateType == store.OutboxAggregateSession {
		var payload store.SessionControlPayload
		if err := json.Unmarshal(event.Payload, &payload); err != nil {
			return event, false // malformed payload — fail closed, never over-deliver
		}
		if profileID == "" {
			return event, false
		}
		if payload.ProfileID == profileID {
			// Same-Profile gate: every Media the command names, the receiver's
			// anchor set included, must be visible to this subscriber.
			named := payload.PlayingMediaIDs
			if payload.MediaID != "" {
				named = append([]store.MediaID{payload.MediaID}, named...)
			}
			for _, mediaID := range named {
				if _, err := s.events.Media(ctx, mediaID, filter); err != nil {
					return event, false
				}
			}
			return event, true
		}
		// Cross-Profile gate (ADR-0240 D4, D6): only live controllers of a
		// Player Profile may observe its session-control events, and any
		// Media outside the observing controller's LibraryFilter is redacted
		// per D6 ("Private item" without MediaID / PlayingMediaIDs).
		pc, ok := s.events.(PlayerControllerEventStore)
		if !ok {
			return event, false
		}
		isCtrl, err := pc.IsPlayerController(ctx, payload.ProfileID, profileID)
		if err != nil || !isCtrl {
			return event, false
		}
		redacted := false
		if payload.MediaID != "" {
			if _, err := s.events.Media(ctx, payload.MediaID, filter); err != nil {
				payload.MediaID = ""
				redacted = true
			}
		}
		if len(payload.PlayingMediaIDs) > 0 {
			visiblePlaying := make([]store.MediaID, 0, len(payload.PlayingMediaIDs))
			for _, mediaID := range payload.PlayingMediaIDs {
				if _, err := s.events.Media(ctx, mediaID, filter); err == nil {
					visiblePlaying = append(visiblePlaying, mediaID)
				} else {
					redacted = true
				}
			}
			payload.PlayingMediaIDs = visiblePlaying
		}
		if redacted {
			payload.PrivateItem = true
			raw, err := json.Marshal(payload)
			if err != nil {
				return event, false
			}
			event.Payload = raw
		}
		return event, true
	}
	if event.AggregateType == store.OutboxAggregateGroup {
		// Group Conductor sync signals are Profile-gated: each row names one
		// Profile (a Watch Party writes one row per member Profile, CORE-1677),
		// and a different-Profile subscriber — or a non-Profile context (admin
		// token / unbound scoped key) — never observes it, so multi-room sync can
		// never cross a Profile boundary. This is the §7 same-Profile gate the §8
		// channel reuses, fail-closed. A signal whose anchor names a Media item is
		// also reveal-filtered like a session-control command, so an unrevealed
		// session on a member Profile never learns a restricted item's identity.
		var payload store.GroupSyncPayload
		if err := json.Unmarshal(event.Payload, &payload); err != nil {
			return event, false // malformed payload — fail closed, never over-deliver
		}
		if profileID == "" || payload.ProfileID != profileID {
			return event, false
		}
		if payload.Item == "" {
			return event, true
		}
		if _, err := s.events.Media(ctx, payload.Item, filter); err != nil {
			return event, false
		}
		return event, true
	}
	if event.AggregateType == store.OutboxAggregateExtension {
		// Parental extension-request outcome (ADR-0039 §2.3 step 6) is Profile-gated
		// only — it names no Media (invariant #5: the payload carries only the
		// request id, the managed Profile, and the resolved status), so the Profile
		// gate is the whole delivery authorization. A different-Profile subscriber —
		// or a non-Profile context (admin token / unbound scoped key) — never
		// observes another Profile's extension outcome, fail-closed.
		var payload store.ExtensionEventPayload
		if err := json.Unmarshal(event.Payload, &payload); err != nil {
			return event, false // malformed payload — fail closed, never over-deliver
		}
		return event, profileID != "" && payload.ProfileID == profileID
	}
	if event.AggregateType == store.OutboxAggregateInvalidation {
		// Server-initiated client-cache invalidation is
		// Profile-gated only — it names no Media (invariant #5: the payload carries
		// the affected Profile and a content-free Reason hint), so the Profile gate
		// is the whole delivery authorization. Without this explicit branch the
		// catch-all below would deliver it to EVERY session (over-delivery), so the
		// gate is load-bearing: a different-Profile subscriber — or a non-Profile
		// context (admin token / unbound scoped key) — never observes another
		// Profile's invalidation, fail-closed.
		var payload store.InvalidationPayload
		if err := json.Unmarshal(event.Payload, &payload); err != nil {
			return event, false // malformed payload — fail closed, never over-deliver
		}
		return event, profileID != "" && payload.ProfileID == profileID
	}
	if event.AggregateType == store.OutboxAggregateNotification {
		// Inbox signals are gated by profile and, for private messages, device.
		var payload store.NotificationEventPayload
		if err := json.Unmarshal(event.Payload, &payload); err != nil {
			return event, false
		}
		if payload.ExpiresAtMS != 0 && (payload.ExpiresAtMS <= time.Now().UnixMilli() || filter.InboxDeviceID == "") {
			return event, false
		}
		return event, profileID != "" && payload.ProfileID == profileID && (payload.DeviceID == "" || payload.DeviceID == filter.InboxDeviceID)
	}
	if event.AggregateType == store.OutboxAggregateBackup {
		// Scheduled-backup outcomes are operator signals for webhooks
		// (ADR-0192 §6); the admin console reads backup status through the
		// graph. Without this branch the catch-all below would hand them to
		// every session, so they are withheld from SSE, fail-closed.
		return event, false
	}
	if event.AggregateType == "job" {
		// Content-free job status signals carry no Media or Profile secrets.
		return event, true
	}
	if event.AggregateType != store.OutboxAggregateMedia {
		return event, false
	}
	if event.Kind == store.MediaEventDeleted {
		var payload store.MediaDeletedPayload
		if err := json.Unmarshal(event.Payload, &payload); err != nil {
			return event, false // malformed payload — fail closed, never over-deliver
		}
		visible, err := s.events.LibraryVisible(ctx, payload.LibraryID, filter)
		if err != nil {
			return event, false
		}
		return event, visible
	}
	if _, err := s.events.Media(ctx, store.MediaID(event.AggregateID), filter); err != nil {
		return event, false
	}
	return event, true
}

// resumeCursor reads the reconnection cursor: the SSE standard Last-Event-ID
// header (set automatically by EventSource on reconnect) wins, then the
// ?after= query for first connections. An unparsable value means "from the
// start" (0), never an error.
func resumeCursor(r *http.Request) int64 {
	raw := r.Header.Get("Last-Event-ID")
	if raw == "" {
		raw = r.URL.Query().Get("after")
	}
	seq, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || seq < 0 {
		return 0
	}
	return seq
}

// writeSSEEvent serializes one outbox event in the text/event-stream framing:
// an id: line (the resume cursor), an event: type, and a single JSON data:
// line. The payload is the event's own JSON, wrapped so the kind and subject
// travel with it.
type sseEventEnvelope struct {
	Kind          string          `json:"kind"`
	AggregateType string          `json:"aggregateType"`
	AggregateID   string          `json:"aggregateID"`
	OccurredAt    time.Time       `json:"occurredAt"`
	Payload       json.RawMessage `json:"payload"`
}

// writeKeepalive writes an SSE comment frame, which every EventSource client
// ignores, and flushes it. The flush error is what reveals a peer that is gone;
// a writer chain without a reportable flush falls back to the plain Flusher.
func writeKeepalive(w http.ResponseWriter, flusher http.Flusher) error {
	if _, err := w.Write([]byte(": keepalive\n\n")); err != nil {
		return err
	}
	err := http.NewResponseController(w).Flush()
	if errors.Is(err, http.ErrNotSupported) {
		flusher.Flush()
		return nil
	}
	return err
}

func writeFullRefreshEvent(w http.ResponseWriter) error {
	if _, err := w.Write([]byte("event: client.fullRefresh\n")); err != nil {
		return err
	}
	_, err := w.Write([]byte("data: {\"reason\":\"cursor-too-old\"}\n\n"))
	return err
}

const maxPooledSSEBufferBytes = 256 << 10

var sseEventBufferPool = sync.Pool{
	New: func() any {
		return new(bytes.Buffer)
	},
}

func writeSSEEvent(w http.ResponseWriter, event store.OutboxEvent) error {
	payload := event.Payload
	if len(payload) == 0 {
		payload = []byte("{}")
	}
	buf := sseEventBufferPool.Get().(*bytes.Buffer)
	buf.Reset()
	defer func() {
		if buf.Cap() <= maxPooledSSEBufferBytes {
			buf.Reset()
			sseEventBufferPool.Put(buf)
		}
	}()
	buf.WriteString("id: ")
	var seqBuf [20]byte
	buf.Write(strconv.AppendInt(seqBuf[:0], event.Seq, 10))
	buf.WriteString("\nevent: ")
	buf.WriteString(event.Kind)
	buf.WriteString("\ndata: ")
	if err := json.NewEncoder(buf).Encode(sseEventEnvelope{
		Kind:          event.Kind,
		AggregateType: event.AggregateType,
		AggregateID:   event.AggregateID,
		OccurredAt:    event.OccurredAt,
		Payload:       json.RawMessage(payload),
	}); err != nil {
		return err
	}
	buf.WriteByte('\n')
	_, err := w.Write(buf.Bytes())
	return err
}
