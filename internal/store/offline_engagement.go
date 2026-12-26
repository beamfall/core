package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/beamfall/core/internal/serverrole"
)

// MaxOfflineEngagementBatch bounds one offline engagement replay call
// (ADR-0157 Amendment B7); clients split larger backlogs.
const MaxOfflineEngagementBatch = 500

// OfflineEngagementEvent is one play session of downloaded Media recorded on a
// Device while offline and replayed when it reconnects (CORE-3182).
// Progress carries the Profile, Media, Device, position and duration;
// PlayedAt is the wall-clock instant the position was observed.
type OfflineEngagementEvent struct {
	EventID   string
	Progress  PlaybackProgress
	Completed bool
	PlayedAt  time.Time
	Policy    ResumePolicy
}

// OfflineEngagementOutcome reports what one replayed event did. Duplicate is
// true when the event was already applied; BecameWatched when this event
// finished the Media and a play was counted, whether it was unwatched before or
// this finished a rewatch (CORE-5144). Erased is true
// when the event was ignored because the history it belongs to was erased at
// or after the instant it was played (CORE-3838); nothing is recorded for it.
// HistoryOff is true when the Media's Library keeps no watch history (CORE-5034);
// nothing is recorded then either.
type OfflineEngagementOutcome struct {
	Duplicate     bool
	Erased        bool
	HistoryOff    bool
	BecameWatched bool
}

// ApplyOfflineEngagementEvent applies one offline engagement event exactly
// once per (Profile, Device, event ID). The ledger row, the playback projection
// event and its projection apply in one transaction, so a crash never applies
// an event without recording it or the reverse, and a projection rebuild
// reproduces the effect from the logged event.
//
// Merge rules (ADR-0157 B7): the position follows latest-timestamp-wins through
// the ordinary event-time guard; a completed event (or one past the class
// threshold) marks the Media watched whatever its timestamp; no offline event
// un-completes watched Media. Each finish is one play session and counts one
// play, unless the server already has that finish (offlineFinishKnownTx). An
// unfinished rewatch of watched Media keeps it watched and its plays, and
// stores where it stopped as the resume position when that is the latest
// position (CORE-5144).
func (s *Store) ApplyOfflineEngagementEvent(ctx context.Context, ev OfflineEngagementEvent) (OfflineEngagementOutcome, error) {
	if err := s.guardAuthority(serverrole.FaceEngagement); err != nil {
		return OfflineEngagementOutcome{}, err
	}
	if ev.EventID == "" {
		return OfflineEngagementOutcome{}, ValidationError("event ID is required")
	}
	if err := ValidatePlaybackID(ev.EventID); err != nil {
		return OfflineEngagementOutcome{}, ValidationError("invalid event ID")
	}
	if ev.PlayedAt.IsZero() || ev.PlayedAt.Unix() <= 0 {
		return OfflineEngagementOutcome{}, ValidationError("played-at time is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return OfflineEngagementOutcome{}, err
	}
	if err := s.ensureNotPlayerProfileLocked(ctx, ev.Progress.ProfileID); err != nil {
		return OfflineEngagementOutcome{}, err
	}
	// UnixMilli, not UnixNano: a far-future device clock must clamp, not
	// overflow past the bound below.
	now := s.serverNow().UnixMilli()
	// The replay ledger compares Device times. Only the projection and the
	// history erasure fence use the bounded server time.
	sentAt := ev.PlayedAt.UnixMilli()
	playedAt := sentAt
	if playedAt > now {
		// A fast device clock must not freeze the position ahead of the server.
		playedAt = now
	}
	progress := ev.Progress
	progress.EventTimeMS = playedAt
	progress.PlayCount = 0
	progress.ChannelContext = false
	// The event ID is the play's ID, so play history groups the session.
	progress.PlaybackID = ev.EventID
	event, err := s.newPlaybackProgressEventLocked(ctx, progress, ev.Completed, ev.Policy, EngagementProvenance{}, playedAt)
	if err != nil {
		return OfflineEngagementOutcome{}, err
	}
	off, err := s.mediaHistoryOffLocked(ctx, progress.MediaID)
	if err != nil {
		return OfflineEngagementOutcome{}, err
	}
	if off {
		// No ledger row either; it would itself be a trace of the play.
		return OfflineEngagementOutcome{HistoryOff: true}, nil
	}
	owner, err := s.historyWriteOwnerRead(ctx, progress.ProfileID)
	if err != nil {
		return OfflineEngagementOutcome{}, err
	}
	tx, err := s.eventsW.BeginTx(ctx, nil)
	if err != nil {
		return OfflineEngagementOutcome{}, err
	}
	defer tx.Rollback()
	if err := historyOwnerLiveTx(ctx, tx, owner); err != nil {
		return OfflineEngagementOutcome{}, err
	}
	// The event carries no history token, so its played-at time is what
	// fences it: a play observed before the Media was purged or the owner
	// deleted history must not bring that history back. The ledger row is
	// not written either; it would itself be a trace of the erased play.
	erased, err := unguardedReportErasedTx(ctx, tx, owner, progress.MediaID, playedAt)
	if err != nil {
		return OfflineEngagementOutcome{}, err
	}
	if erased {
		return OfflineEngagementOutcome{Erased: true}, nil
	}
	result, err := tx.ExecContext(ctx, `
		INSERT INTO offline_engagement_event(profile_id, device_id, event_id, media_id, played_at_ms, applied_at_ms)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(profile_id, device_id, event_id) DO NOTHING
	`, progress.ProfileID, string(progress.DeviceID), ev.EventID, progress.MediaID, sentAt, now)
	if err != nil {
		return OfflineEngagementOutcome{}, err
	}
	inserted, err := result.RowsAffected()
	if err != nil {
		return OfflineEngagementOutcome{}, err
	}
	if inserted == 0 {
		return OfflineEngagementOutcome{Duplicate: true}, nil
	}
	var priorWatched, priorChannel int
	var priorEventTime sql.NullInt64
	err = tx.QueryRowContext(ctx, `
		SELECT watched, channel_context, event_time_ms FROM playback_progress WHERE profile_id = ? AND media_id = ?
	`, progress.ProfileID, progress.MediaID).Scan(&priorWatched, &priorChannel, &priorEventTime)
	hasPrior := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return OfflineEngagementOutcome{}, err
	}
	priorTime := int64(0)
	if hasPrior {
		priorTime, err = priorPositionTimeMS(ctx, tx, progress.ProfileID, progress.MediaID, priorEventTime, priorChannel != 0)
		if err != nil {
			return OfflineEngagementOutcome{}, err
		}
	}
	if event.Watched && hasPrior && (priorWatched != 0 || priorTime > playedAt) {
		// Known already. On unwatched Media this is a finish a newer online
		// rewatch or an unwatched mark came after, which it must not undo.
		known, err := offlineFinishKnownTx(ctx, tx, progress, sentAt, playedAt)
		if err != nil {
			return OfflineEngagementOutcome{}, err
		}
		if known {
			return OfflineEngagementOutcome{}, tx.Commit()
		}
	}
	if priorWatched != 0 {
		// Completion is sticky: an offline event never un-completes watched
		// Media. What it can add is a play, a later position, or neither, and
		// then only the ledger row is kept.
		if priorTime > playedAt {
			if !event.Watched {
				return OfflineEngagementOutcome{}, tx.Commit()
			}
			// An older finish is a play, but leaves the latest position alone.
			event.EventTimeMS = nil
		}
		event.Rewatch = true
		if err := appendPlaybackProjectionEvent(ctx, tx, event); err != nil {
			return OfflineEngagementOutcome{}, err
		}
		if err := applyPlaybackProjectionEvent(ctx, tx, event); err != nil {
			return OfflineEngagementOutcome{}, err
		}
		if err := tx.Commit(); err != nil {
			return OfflineEngagementOutcome{}, err
		}
		return OfflineEngagementOutcome{BecameWatched: event.Watched}, nil
	}
	if hasPrior && !event.Watched && priorTime > playedAt {
		// Latest timestamp wins: a stale offline position changes nothing, not
		// the position and not the duration, so only the ledger row is kept.
		return OfflineEngagementOutcome{}, tx.Commit()
	}
	if event.Watched && hasPrior && priorTime > playedAt {
		// Completion wins whatever its timestamp: lift the event time to the
		// stored state's so the event-time guard lets it through and the
		// stored time never moves backward.
		lifted := priorTime
		event.EventTimeMS = &lifted
	}
	if err := appendPlaybackProjectionEvent(ctx, tx, event); err != nil {
		return OfflineEngagementOutcome{}, err
	}
	if err := applyPlaybackProjectionEvent(ctx, tx, event); err != nil {
		return OfflineEngagementOutcome{}, err
	}
	if err := tx.Commit(); err != nil {
		return OfflineEngagementOutcome{}, err
	}
	return OfflineEngagementOutcome{BecameWatched: event.Watched}, nil
}

// offlineFinishKnownTx reports whether the server already holds the play an
// offline finish at playedAt belongs to, for Media that is watched. Offline
// finishes are separate plays of their own, in whatever order Devices deliver
// them, except one at the same instant: that is one play resent by a Device
// that came back under another ID. A finish the same Device played online, or one
// marked by hand, at or after playedAt may be this very play (the report arrived
// but its answer did not, or the viewer marked it before the Device synced), so
// it is not counted again. Another Device's dated finish is a play of its own.
// Imports log finishes without a play here, so they never count. An online finish is dated by the event time its client sent, since the
// report can arrive long after the play, but never later than its arrival.
// sentAt is the Device's own time and playedAt that time held to the server's
// clock; when they differ an equal instant is meaningless.
//
// A watched report from the same Device within a quarter of the Media's length
// is the same play too: it passed the threshold there and ended here, and no
// second viewing fits between them. Both times are the Device's own, so a clock
// that is off does not matter.
func offlineFinishKnownTx(ctx context.Context, tx *sql.Tx, progress PlaybackProgress, sentAt, playedAt int64) (bool, error) {
	var known bool
	err := tx.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM engagement_event e
			LEFT JOIN offline_engagement_event o
			  ON o.profile_id = e.profile_id AND o.media_id = e.media_id
			  AND o.device_id = COALESCE(json_extract(e.payload, '$.deviceId'), '')
			  AND o.event_id = json_extract(e.payload, '$.playbackId')
			WHERE e.profile_id = ? AND e.media_id = ? AND e.kind = ?
			  AND json_extract(e.payload, '$.operation') IN (?, ?)
			  AND json_extract(e.payload, '$.watched') = 1
			  AND COALESCE(json_extract(e.payload, '$.uncountedFinish'), 0) = 0
			  AND COALESCE(json_extract(e.payload, '$.provenance'), '') = ''
			  AND (CASE WHEN o.event_id IS NULL
			      THEN MIN(COALESCE(json_extract(e.payload, '$.eventTimeMs'), e.occurred_at_ms), e.occurred_at_ms) >= ?
			        AND (json_extract(e.payload, '$.eventTimeMs') = ? OR json_extract(e.payload, '$.eventTimeMs') IS NULL
			          OR COALESCE(json_extract(e.payload, '$.deviceId'), '') IN ('', ?))
			      ELSE NOT ? AND o.played_at_ms = ? END
			    OR (json_extract(e.payload, '$.operation') = ?
			      AND COALESCE(json_extract(e.payload, '$.deviceId'), '') = ?
			      AND ABS(COALESCE(o.played_at_ms, json_extract(e.payload, '$.eventTimeMs'), e.occurred_at_ms) - ?) < ?))
		)
	`, progress.ProfileID, progress.MediaID, playbackProjectionEventKind,
		playbackProjectionOperationProgress, playbackProjectionOperationMark,
		playedAt, sentAt, string(progress.DeviceID), sentAt != playedAt, playedAt,
		playbackProjectionOperationProgress, string(progress.DeviceID), sentAt, int64(progress.DurationSeconds)*1000/4).Scan(&known)
	return known, err
}

// priorPositionTimeMS is when the stored position was set: its event time, or,
// for a report that carried none, when the server received the latest native
// report that set it. Imports and version merges are not counted: they log a
// time without setting the position from a play here. Nor are Channel plays
// when the position came from direct playback, which they leave alone. With no
// such report the position is undated and the offline event wins, as a timed
// online report beats an untimed row (positionAdvancedPredicate).
func priorPositionTimeMS(ctx context.Context, tx *sql.Tx, profileID ProfileID, mediaID MediaID, eventTime sql.NullInt64, channel bool) (int64, error) {
	if eventTime.Valid {
		return eventTime.Int64, nil
	}
	var positioned sql.NullInt64
	err := tx.QueryRowContext(ctx, `
		SELECT MAX(created_at_ms) FROM engagement_event
		WHERE profile_id = ? AND media_id = ? AND kind = ?
		  AND json_extract(payload, '$.operation') IN (?, ?)
		  AND (? OR COALESCE(json_extract(payload, '$.channelContext'), 0) = 0)
	`, profileID, mediaID, playbackProjectionEventKind,
		playbackProjectionOperationProgress, playbackProjectionOperationMark, channel).Scan(&positioned)
	if err != nil {
		return 0, err
	}
	return positioned.Int64, nil
}
