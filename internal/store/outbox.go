package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// OutboxEvent is one row of the append-only event outbox (the realtime spine
// for the SSE event stream, ADR-0040). Seq is the monotonic cursor a long-lived
// reader resumes from. AggregateType/AggregateID identify the subject: "job"
// events carry no content (a job status is not library content), while "media"
// events carry the affected Media id so the SSE surface can reveal-filter them
// (a restricted-Media event never reaches an unrevealed session).
type OutboxEvent struct {
	Seq           int64
	OccurredAt    time.Time
	Kind          string
	AggregateType string
	AggregateID   string
	Payload       []byte
}

// OutboxAggregateMedia is the AggregateType for events whose AggregateID is a
// Media id; the SSE surface resolves these through the caller's reveal filter.
const OutboxAggregateMedia = "media"

// ErrEventCursorTooOld means the caller's outbox cursor predates the retained
// tail; clients must discard local incremental state and perform a full refresh.
var ErrEventCursorTooOld = errors.New("event outbox cursor too old")

// OutboxAggregateSession is the AggregateType for cross-device session-control
// events: a transport command (skip/pause/resume) one device
// issues against another device's active session in the SAME Profile. The
// AggregateID is the TARGET session id. Unlike a "media" event, the SSE surface
// gates these by BOTH the subscriber's Profile (a session-control event reaches
// only same-Profile subscribers — the payload carries the target Profile) AND
// the target Media's Reveal (a command for restricted Media never reaches an
// unrevealed subscriber). The playing/target device receives the command on its
// existing event channel and remains the transport executor; the controlling
// device is a stateless remote (ADR-0035 §7 — "not Beam").
const OutboxAggregateSession = "session"

// outboxNotifier wakes event-outbox readers when a write commits, so a
// long-lived reader waits on a channel instead of polling the table. It is a
// broadcast: every waiter holds the same channel, and a commit closes it. With
// no waiter there is no channel and a notify does nothing.
type outboxNotifier struct {
	mu sync.Mutex
	ch chan struct{}
}

func (n *outboxNotifier) wait() <-chan struct{} {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.ch == nil {
		n.ch = make(chan struct{})
	}
	return n.ch
}

func (n *outboxNotifier) notify() {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.ch != nil {
		close(n.ch)
		n.ch = nil
	}
}

// EventOutboxChanged returns a channel that is closed once an outbox write
// commits after this call. A reader takes the channel BEFORE it reads the
// outbox and waits on it afterwards, so a write that lands between the read
// and the wait is never missed. The signal is in-process only: a reader keeps
// a slow fallback read for a writer that cannot signal (another process on the
// same data directory).
func (s *Store) EventOutboxChanged() <-chan struct{} {
	return s.outbox.wait()
}

// commitOutboxTx commits an events.db transaction that wrote outbox rows and
// wakes the readers. A transaction that turned out to write none costs a
// reader one empty read.
func (s *Store) commitOutboxTx(tx *sql.Tx) error {
	if err := tx.Commit(); err != nil {
		return err
	}
	s.outbox.notify()
	return nil
}

// appendOutboxRow inserts one outbox row outside a transaction and wakes the
// readers.
func (s *Store) appendOutboxRow(ctx context.Context, occurredAtMS int64, kind, aggregateType string, aggregateID any, payload string) error {
	if _, err := s.eventsW.ExecContext(ctx,
		"INSERT INTO event_outbox(occurred_at_ms, kind, aggregate_type, aggregate_id, payload_json) VALUES (?, ?, ?, ?, ?)",
		occurredAtMS, kind, aggregateType, aggregateID, payload,
	); err != nil {
		return err
	}
	s.outbox.notify()
	return nil
}

// ReadEventOutbox returns up to limit outbox events with Seq greater than
// afterSeq, oldest first. It is the read half of the realtime event spine: a
// long-lived SSE reader reads with the last Seq it delivered, when
// EventOutboxChanged wakes it. Read-only;
// reveal filtering is the caller's concern (a "media" event is filtered through
// the session's LibraryFilter at delivery, never here — this read is unscoped
// like ListJobs, and the SSE handler is the reveal boundary).
func (s *Store) ReadEventOutbox(ctx context.Context, afterSeq int64, limit int) ([]OutboxEvent, error) {
	if limit <= 0 {
		limit = 100
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	if afterSeq > 0 {
		var minSeq sql.NullInt64
		if err := s.eventsR.QueryRowContext(ctx, "SELECT MIN(seq) FROM event_outbox").Scan(&minSeq); err != nil {
			return nil, err
		}
		if minSeq.Valid && afterSeq < minSeq.Int64-1 {
			return nil, ErrEventCursorTooOld
		}
	}
	rows, err := s.eventsR.QueryContext(ctx, `
		SELECT seq, occurred_at_ms, kind, aggregate_type, aggregate_id, payload_json
		FROM event_outbox
		WHERE seq > ?
		ORDER BY seq
		LIMIT ?
	`, afterSeq, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []OutboxEvent
	for rows.Next() {
		var event OutboxEvent
		var occurred int64
		var payload string
		if err := rows.Scan(&event.Seq, &occurred, &event.Kind, &event.AggregateType, &event.AggregateID, &payload); err != nil {
			return nil, err
		}
		event.OccurredAt = millisToTime(occurred)
		event.Payload = []byte(payload)
		events = append(events, event)
	}
	return events, rows.Err()
}

// ReadEventOutboxFiltered returns the next batch of outbox events after afterSeq
// that an Integration Worker holding event-subscribe may observe,
// Reveal-filtered through the worker's bound LibraryFilter. It reuses the same
// Reveal boundary the SSE surface enforces (server.eventPermitted), restricted to
// the worker-appropriate subset:
//
//   - Media events are reveal-gated: media.deleted by its payload Library (the
//     row is gone) via LibraryVisible; media.created/updated via a filtered Media
//     read. A hidden or unknown id fails closed, so the stream is never an
//     existence oracle for hidden content.
//   - Per-Profile device aggregates (session-control, group-sync, extension
//     outcomes) are DROPPED: those are device-subscriber signals gated on a
//     subscriber Profile a worker does not carry. A worker is not a device and
//     never executes cross-device transport, so it never receives them.
//   - Other content-free aggregates (e.g. library/job lifecycle) pass through.
//
// The cursor advances past every event (filtered or delivered), like the SSE
// drain, so a worker never re-examines a dropped event.
func (s *Store) ReadEventOutboxFiltered(ctx context.Context, afterSeq int64, limit int, filter LibraryFilter) ([]OutboxEvent, error) {
	events, err := s.ReadEventOutbox(ctx, afterSeq, limit)
	if err != nil {
		return nil, err
	}
	out := make([]OutboxEvent, 0, len(events))
	for _, event := range events {
		permitted, err := s.workerEventPermitted(ctx, event, filter)
		if err != nil {
			return nil, err
		}
		if permitted {
			out = append(out, event)
		}
	}
	return out, nil
}

// workerEventPermitted is the worker subset of server.eventPermitted. Per-Profile
// device aggregates are never delivered to a worker (fail closed); Media events
// are reveal-gated; everything else content-free passes.
func (s *Store) workerEventPermitted(ctx context.Context, event OutboxEvent, filter LibraryFilter) (bool, error) {
	switch event.AggregateType {
	case OutboxAggregateSession, OutboxAggregateGroup, OutboxAggregateExtension, OutboxAggregateParty, OutboxAggregateNotification:
		// Device-subscriber signals gated on a Profile/Session a worker does not carry.
		return false, nil
	case OutboxAggregateMedia:
		if event.Kind == MediaEventDeleted {
			var payload MediaDeletedPayload
			if err := json.Unmarshal(event.Payload, &payload); err != nil {
				return false, nil // malformed — fail closed
			}
			visible, err := s.LibraryVisible(ctx, payload.LibraryID, filter)
			if err != nil {
				return false, err
			}
			return visible, nil
		}
		if _, err := s.Media(ctx, MediaID(event.AggregateID), filter); err != nil {
			// Hidden or unknown id resolves to not-found: drop (no existence leak).
			return false, nil
		}
		return true, nil
	default:
		// Content-free aggregate (library/job lifecycle): no Reveal concern.
		return true, nil
	}
}

// Media outbox event kinds. The SSE surface delivers these to every
// session that can currently see the named Media; clients refetch the affected
// item (created/updated) or drop it (deleted) on receipt.
const (
	// MediaEventCreated fires when a scan first imports a Media row.
	MediaEventCreated = "media.created"
	// MediaEventUpdated fires when an existing Media's descriptive metadata or
	// scanned fields change.
	MediaEventUpdated = "media.updated"
	// MediaEventDeleted fires when a Media is trashed (soft-delete) or merged
	// away. A live Media read at delivery would resolve the now-trashed row to
	// not-found and drop the event, so a deletion event carries its Media's
	// LibraryID in the payload (MediaDeletedPayload) and the delivery side
	// (server.eventPermitted) reveal-filters it by that Library's restriction
	// instead of re-reading the gone row — preserving Reveal without an existence
	// leak (the LibraryID is store-written, never client input).
	MediaEventDeleted = "media.deleted"
)

// MediaDeletedPayload is the JSON body of a media.deleted outbox event. It
// carries the deleted Media's LibraryID so the SSE delivery side can reveal-
// filter the event by that Library's restriction without a live Media read (the
// row is trashed/gone by the time the event is delivered). The id is the same
// one stored as the deletion's content-identity; the field name "libraryID"
// matches the camelCase wire shape the SSE surface emits.
type MediaDeletedPayload struct {
	LibraryID LibraryID `json:"libraryID"`
}

// mediaDeletedPayload marshals a deletion event's library reference. The library
// id is always known to the deleting write path (it resolved or owned the Media
// before trashing it), so this never fails on real input; a marshal error
// returns nil, leaving the event payload empty (the delivery side then fails
// closed, dropping the event rather than over-delivering).
func mediaDeletedPayload(libraryID LibraryID) []byte {
	raw, err := json.Marshal(MediaDeletedPayload{LibraryID: libraryID})
	if err != nil {
		return nil
	}
	return raw
}

// AppendMediaEvent records a Media-scoped event in the outbox so realtime
// subscribers (the SSE surface, ADR-0040) learn that a Media changed. The event
// is reveal-relevant by construction: it names its Media in AggregateID, and the
// SSE surface delivers it only to sessions that can currently see that Media.
func (s *Store) AppendMediaEvent(ctx context.Context, kind string, mediaID MediaID, payload []byte, now time.Time) error {
	if kind == "" || mediaID == "" {
		return ValidationError("media event kind and media ID are required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	return s.appendMediaEventLocked(ctx, kind, mediaID, payload, now)
}

// appendMediaEventLocked is the lock-free body of AppendMediaEvent. Callers must
// already hold s.mu (read or better) and have passed guardLocked. The store's
// own catalog write paths call this AFTER their catalog.db transaction has
// COMMITTED, while still holding the read lock they acquired for the write.
//
// CROSS-DB ORDERING (deliberate): Media rows live in catalog.db and the
// event_outbox lives in events.db (separate SQLite files, separate pools), so a
// single atomic transaction across both is impossible. We emit the event only
// after the catalog write has committed — never inside the catalog tx — so an
// outbox row can never reference an uncommitted or rolled-back Media. The cost
// is a possible missed event (catalog commits, then the process dies before the
// outbox write): a client misses one live push but the next read/poll is
// correct. We prefer a missed event over a phantom one (an event for a Media
// that was never persisted). This mirrors the seed path (sqlite.go: catalog tx
// commits, then events tx) and is the inverse-safe sibling of the job path,
// where job_event and event_outbox are BOTH in events.db and so commit together
// in one tx (appendJobEventSQL).
func (s *Store) appendMediaEventLocked(ctx context.Context, kind string, mediaID MediaID, payload []byte, now time.Time) error {
	payloadJSON, err := validatedJSON(payload, "media event payload")
	if err != nil {
		return err
	}
	now = normalizeTime(now)
	return s.appendOutboxRow(ctx, timeToMillis(now), kind, OutboxAggregateMedia, mediaID, string(payloadJSON))
}

// appendMediaEventsLocked is the batched form of appendMediaEventLocked: it
// records the SAME Kind/Payload/OccurredAt for many Media at once, with one
// multi-row INSERT per bulkWriteChunkSize-sized chunk
// instead of one events-writer statement per Media. It carries the identical
// cross-DB-ordering contract as appendMediaEventLocked (callers must already
// hold s.mu, have passed guardLocked, and call this AFTER their catalog.db
// transaction has committed) — this only changes how many INSERT statements
// N events cost, never their column values or per-row semantics. A row's Seq
// still comes from event_outbox's own autoincrement rowid, assigned in the
// order the rows are listed within each multi-row INSERT, so the emitted
// order matches mediaIDs. mediaIDs empty is a no-op (no statement at all).
func (s *Store) appendMediaEventsLocked(ctx context.Context, kind string, mediaIDs []MediaID, payload []byte, now time.Time) error {
	_, err := s.appendMediaEventsWithSeqsLocked(ctx, kind, mediaIDs, payload, now)
	return err
}

func (s *Store) appendMediaEventsWithSeqsLocked(ctx context.Context, kind string, mediaIDs []MediaID, payload []byte, now time.Time) (map[int64]MediaID, error) {
	if len(mediaIDs) == 0 {
		return nil, nil
	}
	validated, err := validatedJSON(payload, "media event payload")
	if err != nil {
		return nil, err
	}
	now = normalizeTime(now)
	occurred := timeToMillis(now)
	payloadJSON := string(validated)
	seqs := make(map[int64]MediaID, len(mediaIDs))
	for start := 0; start < len(mediaIDs); start += bulkWriteChunkSize {
		chunk := mediaIDs[start:min(start+bulkWriteChunkSize, len(mediaIDs))]
		rowPlaceholders := make([]string, len(chunk))
		args := make([]any, 0, len(chunk)*5)
		for i, id := range chunk {
			rowPlaceholders[i] = "(?, ?, ?, ?, ?)"
			args = append(args, occurred, kind, OutboxAggregateMedia, id, payloadJSON)
		}
		//nolint:gosec // G202: values is joined literal "(?, ?, ?, ?, ?)" placeholder groups; all values bound via args.
		rows, err := s.eventsW.QueryContext(ctx, `
			INSERT INTO event_outbox(occurred_at_ms, kind, aggregate_type, aggregate_id, payload_json) VALUES `+strings.Join(rowPlaceholders, ", ")+` RETURNING seq, aggregate_id`,
			args...)
		if err != nil {
			return seqs, err
		}
		for rows.Next() {
			var seq int64
			var aggID string
			if scanErr := rows.Scan(&seq, &aggID); scanErr != nil {
				_ = rows.Close()
				return seqs, scanErr
			}
			seqs[seq] = MediaID(aggID)
		}
		if rowsErr := rows.Err(); rowsErr != nil {
			_ = rows.Close()
			return seqs, rowsErr
		}
		_ = rows.Close()
		s.outbox.notify()
	}
	return seqs, nil
}

// Session-control transport command vocabulary. The set is
// closed and generic (invariant #1) — no domain or media-kind verbs: a command
// names a transport axis, not what is playing. Clients ship this vocabulary
// compiled in and ignore an unknown verb, exactly like the Section/Source
// vocabularies.
//
//   - "pause" / "resume" / "stop" toggle or end transport.
//   - "skip-media" advances to the next/previous Media item; "skip-track"
//     advances within the current item's track list (audio session). Direction
//     ("next", the default, or "previous") rides in the payload.
//   - "seek" moves to an absolute PositionMs.
//   - "set-volume" sets Volume (0–100); "mute" / "unmute" toggle output.
//   - "select-audio-track" selects TrackID; "select-subtitle-track" selects
//     TrackID, or turns subtitles off when TrackID is empty.
//   - "play-media" starts MediaID on the target, optionally at PositionMs.
//   - "display-message" shows Text on the target.
//
// TrackID is the opaque track id the target already reported on its own
// playback surface; the server never interprets it.
const (
	SessionCommandPause               = "pause"
	SessionCommandResume              = "resume"
	SessionCommandStop                = "stop"
	SessionCommandSkipMedia           = "skip-media"
	SessionCommandSkipTrack           = "skip-track"
	SessionCommandSeek                = "seek"
	SessionCommandSetVolume           = "set-volume"
	SessionCommandMute                = "mute"
	SessionCommandUnmute              = "unmute"
	SessionCommandSelectAudioTrack    = "select-audio-track"
	SessionCommandSelectSubtitleTrack = "select-subtitle-track"
	SessionCommandPlayMedia           = "play-media"
	SessionCommandDisplayMessage      = "display-message"
	SessionCommandJoinGroup           = "join-group"
	SessionCommandLeaveGroup          = "leave-group"
)

// Skip directions carried by skip-media and skip-track.
const (
	SessionDirectionNext     = "next"
	SessionDirectionPrevious = "previous"
)

// Session-control argument bounds.
const (
	SessionControlMaxVolume      = 100
	SessionControlMaxTrackIDLen  = 128
	SessionControlMaxMessageRune = 256
	SessionControlMaxGroupIDLen  = 128
	// SessionControlMaxPositionMs bounds seek/play-media positions at 7 days,
	// far past any real Media and well inside int64 and JSON number precision.
	SessionControlMaxPositionMs = int64(7 * 24 * time.Hour / time.Millisecond)
)

var sessionControlCommands = map[string]bool{
	SessionCommandPause:               true,
	SessionCommandResume:              true,
	SessionCommandStop:                true,
	SessionCommandSkipMedia:           true,
	SessionCommandSkipTrack:           true,
	SessionCommandSeek:                true,
	SessionCommandSetVolume:           true,
	SessionCommandMute:                true,
	SessionCommandUnmute:              true,
	SessionCommandSelectAudioTrack:    true,
	SessionCommandSelectSubtitleTrack: true,
	SessionCommandPlayMedia:           true,
	SessionCommandDisplayMessage:      true,
	SessionCommandJoinGroup:           true,
	SessionCommandLeaveGroup:          true,
}

// SessionControlCommandValid reports whether command is a member of the closed
// session-control transport vocabulary. The graph layer validates the verb
// before authorizing, so an unknown verb is a client error, never an outbox row.
func SessionControlCommandValid(command string) bool {
	return sessionControlCommands[command]
}

// SessionControlCommands returns the closed vocabulary in a stable order, for
// docs and conformance checks.
func SessionControlCommands() []string {
	out := make([]string, 0, len(sessionControlCommands))
	for command := range sessionControlCommands {
		out = append(out, command)
	}
	sort.Strings(out)
	return out
}

// SessionControlArgs are the per-command arguments a controller supplies. Only
// the arguments the command takes may be set; ValidateSessionControlArgs
// rejects the rest, so the outbox never carries a stray field.
type SessionControlArgs struct {
	Direction  string
	PositionMs *int64
	Volume     *int
	TrackID    *string
	MediaID    MediaID
	Text       string
	// GroupID names the ambient group join-group and leave-group act on.
	GroupID string
}

// ValidateSessionControlArgs checks a command and its arguments against the
// closed vocabulary and returns the normalized arguments (skip direction
// defaulted to "next", subtitle-off TrackID made explicit). Every caller (the
// GraphQL mutation, the /v1 REST surface and the outbox writer) runs the same
// check, so the vocabulary has one definition.
func ValidateSessionControlArgs(command string, args SessionControlArgs) (SessionControlArgs, error) {
	if !sessionControlCommands[command] {
		return SessionControlArgs{}, ValidationError("unknown transport command")
	}
	var allowed struct{ direction, position, volume, track, media, text, group bool }
	switch command {
	case SessionCommandSkipMedia, SessionCommandSkipTrack:
		allowed.direction = true
		switch args.Direction {
		case "":
			args.Direction = SessionDirectionNext
		case SessionDirectionNext, SessionDirectionPrevious:
		default:
			return SessionControlArgs{}, ValidationError("direction must be next or previous")
		}
	case SessionCommandSeek:
		allowed.position = true
		if args.PositionMs == nil {
			return SessionControlArgs{}, ValidationError("seek requires positionMs")
		}
	case SessionCommandSetVolume:
		allowed.volume = true
		if args.Volume == nil {
			return SessionControlArgs{}, ValidationError("set-volume requires volume")
		}
		if *args.Volume < 0 || *args.Volume > SessionControlMaxVolume {
			return SessionControlArgs{}, ValidationError("volume must be between 0 and 100")
		}
	case SessionCommandSelectAudioTrack:
		allowed.track = true
		if args.TrackID == nil || *args.TrackID == "" {
			return SessionControlArgs{}, ValidationError("select-audio-track requires trackID")
		}
	case SessionCommandSelectSubtitleTrack:
		allowed.track = true
		if args.TrackID == nil {
			off := ""
			args.TrackID = &off
		}
	case SessionCommandPlayMedia:
		allowed.media, allowed.position = true, true
		if args.MediaID == "" {
			return SessionControlArgs{}, ValidationError("play-media requires mediaID")
		}
	case SessionCommandDisplayMessage:
		allowed.text = true
		if strings.TrimSpace(args.Text) == "" {
			return SessionControlArgs{}, ValidationError("display-message requires text")
		}
		if utf8.RuneCountInString(args.Text) > SessionControlMaxMessageRune || !utf8.ValidString(args.Text) {
			return SessionControlArgs{}, ValidationError("text must be at most 256 characters")
		}
		for _, r := range args.Text {
			if unicode.IsControl(r) {
				return SessionControlArgs{}, ValidationError("text must not contain control characters")
			}
		}
	case SessionCommandJoinGroup, SessionCommandLeaveGroup:
		allowed.group = true
		if args.GroupID == "" {
			return SessionControlArgs{}, ValidationError(command + " requires groupID")
		}
		if len(args.GroupID) > SessionControlMaxGroupIDLen || strings.TrimSpace(args.GroupID) != args.GroupID {
			return SessionControlArgs{}, ValidationError("groupID is invalid")
		}
	}
	if args.PositionMs != nil && (*args.PositionMs < 0 || *args.PositionMs > SessionControlMaxPositionMs) {
		return SessionControlArgs{}, ValidationError("positionMs is out of range")
	}
	if args.TrackID != nil && (len(*args.TrackID) > SessionControlMaxTrackIDLen || strings.TrimSpace(*args.TrackID) != *args.TrackID) {
		return SessionControlArgs{}, ValidationError("trackID is invalid")
	}
	if (args.Direction != "" && !allowed.direction) ||
		(args.PositionMs != nil && !allowed.position) ||
		(args.Volume != nil && !allowed.volume) ||
		(args.TrackID != nil && !allowed.track) ||
		(args.MediaID != "" && !allowed.media) ||
		(args.Text != "" && !allowed.text) ||
		(args.GroupID != "" && !allowed.group) {
		return SessionControlArgs{}, ValidationError(command + " does not take that argument")
	}
	return args, nil
}

// SessionControlKind is the single outbox Kind for every cross-device transport
// command. The specific verb travels in the payload, so one Kind
// covers the whole closed vocabulary and the SSE event:type line is stable.
const SessionControlKind = "session.control"

// SessionControlPayload is the JSON body of a session.control outbox event. It
// carries the issued transport Command, the controlling device's id (so the
// target can attribute the command — never authorize off it), and the
// MediaID/ProfileID the SSE delivery side reveal/Profile-filters on. ProfileID
// and MediaID are store-resolved at issue time from the TARGET session's active
// playback, never client input, so a controller cannot widen delivery past its
// own Profile or probe a hidden Media by spoofing the payload.
//
// The argument fields are additive within /v1 (ADR-0040): a target that
// predates a verb ignores it. For play-media, MediaID is the Media to start
// (authorized as visible to the controller at issue time); for every other
// verb it is the target's active Media. Either way the SSE surface
// reveal-filters delivery on it.
//
// PlayingMediaIDs, on every verb but play-media, lists each Media the target
// session held a live Stream Token for at issue time (a prefetched next item
// as well as the current one), all visible to the controller. It is the
// receiver's anchor: a transport command applies only while the receiver
// plays one of them. The SSE surface reveal-filters on every entry too, so the
// list never names a Media to a subscriber who cannot reveal it.
type SessionControlPayload struct {
	Command         string    `json:"command"`
	FromDevice      DeviceID  `json:"fromDevice,omitempty"`
	ProfileID       ProfileID `json:"profileID"`
	MediaID         MediaID   `json:"mediaID,omitempty"`
	PlayingMediaIDs []MediaID `json:"playingMediaIDs,omitempty"`
	PrivateItem     bool      `json:"privateItem,omitempty"`
	Direction       string    `json:"direction,omitempty"`
	PositionMs      *int64    `json:"positionMs,omitempty"`
	Volume          *int      `json:"volume,omitempty"`
	TrackID         *string   `json:"trackID,omitempty"`
	Text            string    `json:"text,omitempty"`
	GroupID         string    `json:"groupID,omitempty"`
}

// NewSessionControlPayload validates command and args and builds the outbox
// payload. mediaID is the reveal anchor: the target's active Media, or for
// play-media the Media to start (args.MediaID, which must match).
func NewSessionControlPayload(command string, args SessionControlArgs, from DeviceID, profile ProfileID, mediaID MediaID) (SessionControlPayload, error) {
	normalized, err := ValidateSessionControlArgs(command, args)
	if err != nil {
		return SessionControlPayload{}, err
	}
	if command == SessionCommandPlayMedia && mediaID != normalized.MediaID {
		return SessionControlPayload{}, ValidationError("play-media reveal anchor must be the started Media")
	}
	return SessionControlPayload{
		Command:    command,
		FromDevice: from,
		ProfileID:  profile,
		MediaID:    mediaID,
		Direction:  normalized.Direction,
		PositionMs: normalized.PositionMs,
		Volume:     normalized.Volume,
		TrackID:    normalized.TrackID,
		Text:       normalized.Text,
		GroupID:    normalized.GroupID,
	}, nil
}

func (p SessionControlPayload) args() SessionControlArgs {
	args := SessionControlArgs{
		Direction:  p.Direction,
		PositionMs: p.PositionMs,
		Volume:     p.Volume,
		TrackID:    p.TrackID,
		Text:       p.Text,
		GroupID:    p.GroupID,
	}
	if p.Command == SessionCommandPlayMedia {
		args.MediaID = p.MediaID
	}
	return args
}

// AppendSessionControlEvent records a cross-device transport command in the
// outbox. The AggregateID is the TARGET session id; the payload
// carries the verb plus the target's resolved Profile and Media so the SSE
// surface can Profile-gate and reveal-filter delivery WITHOUT a live read at
// delivery time (the issuing graph resolver already authorized same-Profile and
// reveal-visibility; the payload is the store-written record of that decision).
// The command is delivered identically regardless of which device issued it —
// the server is the single processor (ADR-0035 §7 — "processes them identically
// regardless of which authenticated device sent them"); the target/playing
// device, receiving it on its existing channel, remains the transport executor.
func (s *Store) AppendSessionControlEvent(ctx context.Context, target SessionID, payload SessionControlPayload, now time.Time) error {
	raw, err := sessionControlPayloadJSON(target, payload)
	if err != nil {
		return err
	}
	now = normalizeTime(now)
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	playerBound, err := s.playMediaTargetsPlayerLocked(ctx, target, payload)
	if err != nil {
		return err
	}
	tx, err := s.eventsW.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := appendSessionControlEventSQL(ctx, tx, target, raw, now); err != nil {
		return err
	}
	if _, err := incrementRendererSessionRevisionSQL(ctx, tx, target, now); err != nil {
		return err
	}
	if playerBound {
		if err := recordPlayerCommandedMediaSQL(ctx, tx, target, payload.MediaID, now); err != nil {
			return err
		}
	}
	return s.commitOutboxTx(tx)
}

// AppendSessionControlEventWithActivity records the transport command, bumps
// the target Renderer Session's monotonic revision, and records its activity
// audit row in one events.db transaction. Use it for control surfaces where
// publishing without the audit row or revision bump would create an incomplete
// trail.
func (s *Store) AppendSessionControlEventWithActivity(ctx context.Context, target SessionID, payload SessionControlPayload, activity ActivityEntry, now time.Time) error {
	raw, err := sessionControlPayloadJSON(target, payload)
	if err != nil {
		return err
	}
	now = normalizeTime(now)
	if activity.OccurredAt.IsZero() {
		activity.OccurredAt = now
	}
	if err := validateActivityEntry(&activity); err != nil {
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	playerBound, err := s.playMediaTargetsPlayerLocked(ctx, target, payload)
	if err != nil {
		return err
	}
	tx, err := s.eventsW.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := appendSessionControlEventSQL(ctx, tx, target, raw, now); err != nil {
		return err
	}
	if _, err := incrementRendererSessionRevisionSQL(ctx, tx, target, now); err != nil {
		return err
	}
	if playerBound {
		if err := recordPlayerCommandedMediaSQL(ctx, tx, target, payload.MediaID, now); err != nil {
			return err
		}
	}
	if err := appendActivitySQL(ctx, tx, activity); err != nil {
		return err
	}
	return s.commitOutboxTx(tx)
}

func sessionControlPayloadJSON(target SessionID, payload SessionControlPayload) ([]byte, error) {
	if target == "" {
		return nil, ValidationError("target session is required")
	}
	normalized, err := ValidateSessionControlArgs(payload.Command, payload.args())
	if err != nil {
		return nil, err
	}
	payload.Direction = normalized.Direction
	payload.TrackID = normalized.TrackID
	if payload.ProfileID == "" {
		return nil, ValidationError("session-control event is missing its Profile")
	}
	if payload.Command == SessionCommandPlayMedia && len(payload.PlayingMediaIDs) > 0 {
		return nil, ValidationError("play-media does not carry playingMediaIDs")
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return normalizeJSON(raw), nil
}

func appendSessionControlEventSQL(ctx context.Context, exec sqlExecer, target SessionID, payload []byte, now time.Time) error {
	now = normalizeTime(now)
	_, err := exec.ExecContext(ctx,
		"INSERT INTO event_outbox(occurred_at_ms, kind, aggregate_type, aggregate_id, payload_json) VALUES (?, ?, ?, ?, ?)",
		timeToMillis(now), SessionControlKind, OutboxAggregateSession, target, string(payload),
	)
	return err
}

// OutboxAggregateGroup is the AggregateType for Ambient Group Conductor sync
// signals. The AggregateID is the ephemeral group id. Like a
// session-control event these are Profile-gated at delivery (the payload carries
// the group's Profile, store-written) so a Conductor signal never crosses a
// Profile boundary; UNLIKE a media event they are NOT reveal-filtered on a Media
// id — the signal carries a queue position/anchor, and a group is already
// same-Profile-scoped at formation, so the Profile gate is the whole delivery
// authorization (the §8 sync channel reuses the §7 event substrate, no new
// transport). The Conductor's group membership itself lives in memory (the
// conductor package); the outbox carries only the broadcast, never group state.
const OutboxAggregateGroup = "group"

// GroupSyncKind is the single outbox Kind for every Group Conductor sync signal.
// The signal SHAPE (transition vs drift-correction) travels in the
// payload, so one Kind covers the whole channel and the SSE event:type line is
// stable, mirroring SessionControlKind.
const GroupSyncKind = "group.sync"

// Group Conductor sync-signal shapes. The set is closed and
// generic (invariant #1) — a signal names a sync mechanism, never what is
// playing. Clients ship this vocabulary compiled in and ignore an unknown shape,
// exactly like the Section/Source and session-control vocabularies.
const (
	// GroupSignalTransition is the {item, position, present_at} broadcast every
	// member converts to its own clock and releases at — the start/seek-together
	// signal (ADR-0035 §8 "Transition protocol"). A full drift re-sync (> 500 ms)
	// is also a transition: it re-anchors the member with a fresh present_at.
	GroupSignalTransition = "transition"
	// GroupSignalNudge is a ±0.1 % playback-rate micro-correction for a single
	// member that has drifted within the recoverable window (ADR-0035 §8 "Drift
	// correction"). It targets one member session (Session in the payload) so the
	// member ignores a nudge addressed to a peer.
	GroupSignalNudge = "nudge"
	// GroupSignalRoster is a Watch Party membership snapshot: the members'
	// display names plus the current anchor (item, position, present_at,
	// paused), sent when a party forms and whenever a member joins or leaves,
	// so a member who joined from an invite can see who is watching and land
	// on the live timeline (CORE-1677).
	GroupSignalRoster = "roster"
	// GroupSignalEnded tells every Watch Party member that the host ended the
	// party for everyone (CORE-1763). HostName names who ended it.
	GroupSignalEnded = "ended"
	// GroupSignalRequest tells the host of a host-only Watch Party that a member
	// asked to play, pause or seek, so the host can approve or decline it from
	// the player (CORE-1765). It is written only to the host's Profile.
	GroupSignalRequest = "request"
)

var groupSyncSignals = map[string]bool{
	GroupSignalTransition: true,
	GroupSignalNudge:      true,
	GroupSignalRoster:     true,
	GroupSignalEnded:      true,
	GroupSignalRequest:    true,
}

// GroupSyncPayload is the JSON body of a group.sync outbox event.
// ProfileID is the SSE delivery gate (store-written at issue time from the
// group's owning Profile, never client input, so a member cannot widen delivery
// past its own Profile). Signal selects the shape; the remaining fields are
// populated per shape:
//
//   - transition: Item, Position(ms), PresentAt(server NTP, ms) — every member
//     converts PresentAt via its own clock offset and releases at
//     PresentAt − own_render_latency. With Slides set it moves the slide
//     timeline instead (see Slides below) and Position is unused.
//   - nudge: Session (the one member it targets) + Rate (the signed ±0.1 %
//     playback-rate delta); a member ignores a nudge whose Session is not its own.
//   - roster: Members (display names) plus the transition fields for the
//     current anchor. A roster sent because the host left carries Handoff and
//     HostName (the new host's display name) on every row, and Host (the new
//     host's session) only on the row for the new host's Profile, so that
//     session learns it now drives the party (CORE-1763).
//   - ended: HostName, the display name of the host who ended the party.
//   - request: Request (the id the host round-trips to decide it), From (the
//     requesting member's display name), Session (the host session it is for)
//     and the requested Item, Position(ms) and Paused (CORE-1765).
//
// Paused accompanies a Watch Party transition or roster whose timeline holds at
// Position. A Watch Party is cross-Profile, so the surface writes one row per
// member Profile (each row's ProfileID is that member's). The SSE stream keeps
// its Profile gate and also reveal-filters a signal whose Item names Media, so
// an unrevealed member session never learns a restricted item's identity.
//
// Time fields are server-clock Unix milliseconds — the wire-stable encoding the
// member pairs with its calibrated clock offset; the conductor package works in
// time.Time/time.Duration and the surface converts at the boundary.
type GroupSyncPayload struct {
	GroupID     string    `json:"groupID"`
	ProfileID   ProfileID `json:"profileID"`
	Signal      string    `json:"signal"`
	Item        MediaID   `json:"item,omitempty"`
	PositionMS  int64     `json:"positionMS,omitempty"`
	PresentAtMS int64     `json:"presentAtMS,omitempty"`
	Session     SessionID `json:"session,omitempty"`
	Rate        float64   `json:"rate,omitempty"`
	Paused      bool      `json:"paused,omitempty"`
	Members     []string  `json:"members,omitempty"`
	Host        SessionID `json:"host,omitempty"`
	HostName    string    `json:"hostName,omitempty"`
	Handoff     bool      `json:"handoff,omitempty"`
	Request     string    `json:"request,omitempty"`
	From        string    `json:"from,omitempty"`
	// Lead marks a lead party's timeline (CORE-2243): the host session owns the
	// audio and every other member follows it muted. RatePermille is that
	// timeline's speed in thousandths of normal; zero means normal.
	Lead         bool `json:"lead,omitempty"`
	RatePermille int  `json:"ratePermille,omitempty"`
	// Slides marks a transition on the group's slide timeline (CORE-2989),
	// independent of its audio timeline: slide SlideIndex (showing Item, when
	// set) presents at PresentAt and slide SlideIndex+k at PresentAt +
	// k×IntervalMS, each change fading over FadeMS. Paused holds SlideIndex.
	// Queue is the opaque sequence descriptor the starting member supplied.
	Slides     bool   `json:"slides,omitempty"`
	SlideIndex int    `json:"slideIndex,omitempty"`
	IntervalMS int64  `json:"intervalMS,omitempty"`
	FadeMS     int64  `json:"fadeMS,omitempty"`
	Queue      string `json:"queue,omitempty"`
	// Hidden lists the items the remote hid from the slide sequence
	// (CORE-2990): members drop them before counting SlideIndex.
	Hidden []string `json:"hidden,omitempty"`
}

// GroupSyncSignalValid reports whether signal is a member of the closed
// Group-Conductor sync vocabulary. The surface validates the shape before
// appending, so an unknown shape is a programming error, never an outbox row.
func GroupSyncSignalValid(signal string) bool {
	return groupSyncSignals[signal]
}

// OutboxAggregateExtension is the AggregateType for parental extension-request
// outcome events (ADR-0039 §2.3 step 6). The AggregateID is the request id. The
// outcome (approved/denied/expired) is delivered to the managed Profile's active
// session over the SAME /api/events SSE the playback session lifecycle already
// rides. Like a group-sync event it is Profile-gated only — the payload carries
// the managed Profile (store-written from the request, never client input), so a
// different-Profile subscriber never observes another Profile's extension
// outcome. It is NOT reveal-filtered on a Media id: the outcome names no Media
// (the request carries only an opaque trigger source, invariant #5), so the
// Profile gate is the whole delivery authorization, fail-closed.
const OutboxAggregateExtension = "extension"

// ExtensionEventKind is the single outbox Kind for every extension-request
// outcome (ADR-0039 §2.3 step 6). The specific outcome travels in the payload's
// Status, so one Kind covers the whole lifecycle and the SSE event:type line is
// stable, mirroring SessionControlKind and GroupSyncKind.
const ExtensionEventKind = "extension.resolved"

// ExtensionEventPayload is the JSON body of an extension.resolved outbox event.
// RequestID is the opaque handle the managed client round-trips to fetch the
// outcome over the authenticated API (no content rides the event — invariant
// #5). ProfileID is the SSE delivery gate (the managed Profile, store-written at
// issue time, never client input). Status is the resolved lifecycle state
// (approved | denied | expired); GrantMinutes is the granted length on approve.
type ExtensionEventPayload struct {
	RequestID    string    `json:"requestID"`
	ProfileID    ProfileID `json:"profileID"`
	Status       string    `json:"status"`
	GrantMinutes int       `json:"grantMinutes,omitempty"`
}

// AppendExtensionEvent records an extension-request outcome in the outbox so the
// managed Profile's active session learns the result in real time (ADR-0039 §2.3
// step 6 — "delivered to the managed Profile's active Session via a server-sent
// event"). The AggregateID is the request id; the payload carries the managed
// Profile so the SSE surface Profile-gates delivery WITHOUT a live read, the same
// fail-closed gate the §7/§8 channels use. The Profile is set by the resolver
// from the request row, never client input, so an outcome can never cross a
// Profile boundary.
func (s *Store) AppendExtensionEvent(ctx context.Context, payload ExtensionEventPayload, now time.Time) error {
	if payload.RequestID == "" {
		return ValidationError("extension event request id is required")
	}
	if payload.ProfileID == "" {
		return ValidationError("extension event is missing its Profile")
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	now = normalizeTime(now)
	return s.appendOutboxRow(ctx, timeToMillis(now), ExtensionEventKind, OutboxAggregateExtension, payload.RequestID, string(normalizeJSON(raw)))
}

// OutboxAggregateInvalidation is the AggregateType for server-initiated
// client-cache invalidation signals (PANEL-17, ADR-0096 "invalidate on Library
// access change"). The AggregateID is the affected Profile id. It is the
// server's way to tell a STILL-CONNECTED session that its Reveal/access ceiling
// changed underneath it — e.g. a manager tightened a managed Profile's access
// schedule — so the client purges OS-owned caches that may now
// surface newly-restricted content (tvOS Top Shelf, CarPlay/Auto metadata, Cast
// receiver, Android Engage rows). Like the extension/group channels it is
// Profile-gated only (the payload carries the affected Profile, store-written):
// a different-Profile subscriber never observes another Profile's invalidation.
// It carries NO Media identity and NO titles (invariant #5) — only the Profile
// (the delivery gate) and a content-free Reason hint — so it is never a reveal
// side-channel. (A device whose own session was REVOKED is NOT reached this way:
// the SSE spine is poll-based, so a revoked device's next poll is auth-rejected
// before it can read any event; that purge is client-side on the auth failure.)
const OutboxAggregateInvalidation = "invalidation"

// InvalidationKind is the single outbox Kind for every client-cache invalidation
// signal. The specific Reason travels in the payload, so one Kind
// covers the channel and the SSE event:type line is stable, mirroring
// SessionControlKind / GroupSyncKind / ExtensionEventKind.
const InvalidationKind = "client.invalidate"

// Client-cache invalidation reasons. The set is closed and generic
// (invariant #1) — a reason names why a cache is stale, never what is playing.
// Clients ship this vocabulary compiled in and purge regardless of an unknown
// reason (the reason is an advisory hint, not an authorization input).
const (
	// InvalidationReasonAccessChanged fires when a Profile's access policy
	// (access schedule / enforced filter — ADR-0087) changed under it, so cached
	// OS surfaces may now surface newly out-of-policy content.
	InvalidationReasonAccessChanged = "access-changed"
	// InvalidationReasonLibraryRestrictionChanged fires when a Library's
	// restriction flag was toggled. Unlike a per-Profile ceiling
	// change it affects every Profile granted the Library, so the mutation
	// fans this reason out one-per-Profile (each event still Profile-gated and
	// content-free). The reason is identical in both directions — it never
	// names the Library or which way it moved, so it is not a reveal/existence
	// oracle (invariant #5).
	InvalidationReasonLibraryRestrictionChanged = "library-restriction-changed"
	// InvalidationReasonEngagementChanged fires when a Profile changed its own
	// watched, watchlist or rating state by an explicit action, so its other
	// sessions refresh the lists built from that state. It never names the item.
	InvalidationReasonEngagementChanged = "engagement-changed"
)

var invalidationReasons = map[string]bool{
	InvalidationReasonAccessChanged:             true,
	InvalidationReasonLibraryRestrictionChanged: true,
	InvalidationReasonEngagementChanged:         true,
}

// InvalidationReasonValid reports whether reason is a member of the closed
// invalidation-reason vocabulary. The caller validates before appending, so an
// unknown reason is a programming error, never an outbox row.
func InvalidationReasonValid(reason string) bool {
	return invalidationReasons[reason]
}

// InvalidationPayload is the JSON body of a client.invalidate outbox event.
// ProfileID is the SSE delivery gate (the affected Profile, store-written at
// issue time, never client input). Reason is the content-free advisory hint
// from the closed vocabulary. No Media id, no titles — invariant #5.
type InvalidationPayload struct {
	ProfileID ProfileID `json:"profileID"`
	Reason    string    `json:"reason"`
}

// AppendInvalidationEvent records a server-initiated client-cache invalidation
// in the outbox so the affected Profile's still-connected sessions purge OS-owned
// caches that may now surface newly-restricted content. The
// AggregateID is the affected Profile id; the payload carries the same Profile so
// the SSE surface Profile-gates delivery WITHOUT a live read — the same
// fail-closed gate the §7/§8/extension channels use. The Profile is set by the
// caller from the mutated record, never client input, so an invalidation can
// never cross a Profile boundary.
func (s *Store) AppendInvalidationEvent(ctx context.Context, payload InvalidationPayload, now time.Time) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	return s.appendInvalidationEventLocked(ctx, payload, now)
}

// appendInvalidationEventLocked requires s.mu and a successful guardLocked.
func (s *Store) appendInvalidationEventLocked(ctx context.Context, payload InvalidationPayload, now time.Time) error {
	if payload.ProfileID == "" {
		return ValidationError("invalidation event is missing its Profile")
	}
	if !invalidationReasons[payload.Reason] {
		return ValidationError("unknown invalidation reason")
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	now = normalizeTime(now)
	return s.appendOutboxRow(ctx, timeToMillis(now), InvalidationKind, OutboxAggregateInvalidation, string(payload.ProfileID), string(normalizeJSON(raw)))
}

// AppendGroupSyncEvent records a Group Conductor sync signal in the outbox.
// The AggregateID is the ephemeral group id; the payload carries
// the group's Profile so the SSE surface Profile-gates delivery WITHOUT a live
// read (group membership lives only in memory — there is nothing durable to read
// — so the Profile carried here is the delivery authorization, and it was set
// from the group's owning Profile at formation, same-Profile by construction).
// The signal is delivered to every same-Profile subscriber on the existing
// /api/events channel; a member acts on a transition addressed to its group and
// on a nudge addressed to its own session, ignoring the rest.
func (s *Store) AppendGroupSyncEvent(ctx context.Context, payload GroupSyncPayload, now time.Time) error {
	if payload.GroupID == "" {
		return ValidationError("group id is required")
	}
	if payload.ProfileID == "" {
		return ValidationError("group-sync event is missing its Profile")
	}
	if !groupSyncSignals[payload.Signal] {
		return ValidationError("unknown group sync signal")
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	now = normalizeTime(now)
	return s.appendOutboxRow(ctx, timeToMillis(now), GroupSyncKind, OutboxAggregateGroup, payload.GroupID, string(normalizeJSON(raw)))
}

// OutboxAggregateParty is the AggregateType for party stage screen lifecycle
// and sync signals (ADR-0240 D10). AggregateID is the screenID; the SSE
// surface delivers events only to the auth Session that owns screenID, and
// re-checks live host controller membership and Media eligibility before
// delivery.
const OutboxAggregateParty = "party"

// PartyStageEventKind is the single outbox Kind for party stage screen events.
const PartyStageEventKind = "party.stage"

const (
	PartyStageActionJoined   = "joined"
	PartyStageActionChanged  = "changed"
	PartyStageActionReleased = "released"
)

// PartyStageEventPayload is the JSON body of a party.stage outbox event.
type PartyStageEventPayload struct {
	PartySessionID string    `json:"partySessionID"`
	ScreenID       string    `json:"screenID"`
	AuthSessionID  SessionID `json:"authSessionID"`
	ProfileID      ProfileID `json:"profileID"`
	HostProfileID  ProfileID `json:"hostProfileID,omitempty"`
	DeviceID       DeviceID  `json:"deviceID,omitempty"`
	Action         string    `json:"action"`
	Reason         string    `json:"reason,omitempty"`
	MediaID        MediaID   `json:"mediaID,omitempty"`
	Lead           bool      `json:"lead,omitempty"`
}

func appendPartyStageEventSQL(ctx context.Context, exec sqlExecer, payload PartyStageEventPayload, nowMS int64) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = exec.ExecContext(ctx,
		"INSERT INTO event_outbox(occurred_at_ms, kind, aggregate_type, aggregate_id, payload_json) VALUES (?, ?, ?, ?, ?)",
		nowMS, PartyStageEventKind, OutboxAggregateParty, payload.ScreenID, string(normalizeJSON(raw)),
	)
	return err
}

// playMediaTargetsPlayerLocked reports whether payload is a play-media command
// addressed to a player-bound Session, whose Media must then be recorded for
// the walk-up-off read window (ADR-0240 D7).
func (s *Store) playMediaTargetsPlayerLocked(ctx context.Context, target SessionID, payload SessionControlPayload) (bool, error) {
	if payload.Command != SessionCommandPlayMedia || payload.MediaID == "" {
		return false, nil
	}
	return s.sessionDevicePlayerBoundLocked(ctx, target)
}

// OutboxAggregateNotification is the AggregateType for inbox-notification
// signals (CORE-2344). The AggregateID is the recipient Profile id. It rides a
// kind of its own, never client.invalidate: native clients purge OS caches on
// every invalidation, so a notification must not look like one. Profile-gated
// only and content-free (no notification id, title or Library).
const OutboxAggregateNotification = "notification"

// NotificationEventKind is the outbox Kind for "a notification was created".
const NotificationEventKind = "notification.created"

// NotificationEventPayload is the JSON body of a notification.created event.
// ProfileID is the recipient and the SSE delivery gate, store-written.
type NotificationEventPayload struct {
	DeviceID    DeviceID  `json:"deviceID,omitempty"`
	ExpiresAtMS int64     `json:"expiresAtMS,omitempty"`
	ProfileID   ProfileID `json:"profileID"`
}

// appendNotificationEventLocked requires s.mu and a successful guardLocked.
func (s *Store) appendNotificationEventLocked(ctx context.Context, profileID ProfileID, now time.Time) error {
	return s.appendInboxHintLocked(ctx, NotificationEventPayload{ProfileID: profileID}, now)
}
func (s *Store) appendInboxHintLocked(ctx context.Context, payload NotificationEventPayload, now time.Time) error {
	profileID := payload.ProfileID
	if profileID == "" {
		return ValidationError("notification event is missing its Profile")
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return s.appendOutboxRow(ctx, timeToMillis(normalizeTime(now)), NotificationEventKind, OutboxAggregateNotification, string(profileID), string(normalizeJSON(raw)))
}
