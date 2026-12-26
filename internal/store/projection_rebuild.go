package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
)

const (
	playbackProjectionEventKind = "core.playback-progress.v1"

	playbackProjectionOperationProgress     = "progress"
	playbackProjectionOperationImport       = "import"
	playbackProjectionOperationMark         = "mark"
	playbackProjectionOperationVersionMerge = "merge-version"
	playbackProjectionOperationHideContinue = "hide-continue"
	// playbackProjectionOperationCombineParts carries a combined source
	// Media's resume state onto the combined Media's timeline (CORE-3137).
	playbackProjectionOperationCombineParts = "combine-parts"
)

type playbackProjectionEvent struct {
	Operation         string `json:"operation"`
	ProfileID         string `json:"profileId"`
	MediaID           string `json:"mediaId"`
	PositionSeconds   int    `json:"positionSeconds"`
	DurationSeconds   int    `json:"durationSeconds"`
	Watched           bool   `json:"watched"`
	UpdatedAtMS       int64  `json:"updatedAtMs"`
	PlayCount         int    `json:"playCount"`
	ExplicitCount     int    `json:"explicitCount"`
	LastPlayedAtMS    *int64 `json:"lastPlayedAtMs"`
	Provenance        string `json:"provenance"`
	OccurredAtMS      *int64 `json:"occurredAtMs"`
	ImportRunID       string `json:"importRunId"`
	ImportImporterID  string `json:"importImporterId"`
	ImportMatch       string `json:"importMatch"`
	EventTimeMS       *int64 `json:"eventTimeMs"`
	ChannelContext    bool   `json:"channelContext"`
	MergedFromMediaID string `json:"mergedFromMediaId,omitempty"`
	ContinueHidden    bool   `json:"continueHidden,omitempty"`
	// DeviceID and PlayMethod say which Device reported and how the server
	// delivered to it (CORE-1703); play history reads them. Older events
	// carry neither.
	DeviceID   string `json:"deviceId,omitempty"`
	PlayMethod string `json:"playMethod,omitempty"`
	// ReportedPositionSeconds is the position the client reported, kept even
	// when the stored position is zeroed (watched, or not resumable), so play
	// history can tell a paused heartbeat from playback (CORE-1703).
	ReportedPositionSeconds *int `json:"reportedPositionSeconds,omitempty"`
	// PlaybackID is the client's ID for the play the report belongs to, and
	// Paused is whether the player was paused when it reported, and PlayedMS
	// is the time the client has actually played under that ID (CORE-1703).
	// All absent on older events, imports and clients that do not send them.
	PlaybackID string `json:"playbackId,omitempty"`
	Paused     *bool  `json:"paused,omitempty"`
	PlayedMS   *int64 `json:"playedMs,omitempty"`
	// Rewatch marks an offline play of Media that was already watched when it
	// was replayed (CORE-5144, applyRewatchProjectionEvent). Watched then says
	// whether the rewatch finished, and a nil EventTimeMS that a later position
	// is stored.
	Rewatch bool `json:"rewatch,omitempty"`
	// UncountedFinish records a watched online report that added no play.
	// The report still participates in rebuilding the position and history.
	UncountedFinish bool `json:"uncountedFinish,omitempty"`
}

func appendPlaybackProjectionEvent(ctx context.Context, tx *sql.Tx, event playbackProjectionEvent) error {
	payload, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("encode playback projection event: %w", err)
	}
	id, err := randomEngagementEventID()
	if err != nil {
		return fmt.Errorf("create playback projection event ID: %w", err)
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO engagement_event(id, profile_id, media_id, kind, payload, occurred_at_ms, created_at_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, id, event.ProfileID, event.MediaID, playbackProjectionEventKind, string(payload),
		eventOccurredAtMS(event), event.UpdatedAtMS)
	if err != nil {
		return fmt.Errorf("append playback projection event: %w", err)
	}
	return nil
}

func eventOccurredAtMS(event playbackProjectionEvent) int64 {
	if event.OccurredAtMS != nil {
		return *event.OccurredAtMS
	}
	if event.LastPlayedAtMS != nil {
		return *event.LastPlayedAtMS
	}
	return event.UpdatedAtMS
}

func applyPlaybackProjectionEvent(ctx context.Context, tx *sql.Tx, event playbackProjectionEvent) error {
	switch event.Operation {
	case playbackProjectionOperationProgress:
		return applyProgressProjectionEvent(ctx, tx, event)
	case playbackProjectionOperationImport:
		return applyImportedPlayProjectionEvent(ctx, tx, event)
	case playbackProjectionOperationMark:
		return applyMarkProjectionEvent(ctx, tx, event)
	case playbackProjectionOperationCombineParts:
		return applyCombinePartsProjectionEvent(ctx, tx, event)
	case playbackProjectionOperationVersionMerge:
		return applyVersionMergeProjectionEvent(ctx, tx, event)
	case playbackProjectionOperationHideContinue:
		return applyHideContinueProjectionEvent(ctx, tx, event)
	default:
		return fmt.Errorf("unknown playback projection operation %q", event.Operation)
	}
}

// applyVersionMergeProjectionEvent copies a merged Media's progress onto the
// survivor. A new survivor row keeps the merged row's Continue Watching
// removal; an existing one keeps its own.
func applyVersionMergeProjectionEvent(ctx context.Context, tx *sql.Tx, event playbackProjectionEvent) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO playback_progress(profile_id, media_id, position_seconds, duration_seconds, watched, updated_at_ms,
		  play_count, last_played_at_ms, provenance, occurred_at_ms, import_run_id, import_importer_id,
		  import_match_method, event_time_ms, channel_context, continue_hidden)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(profile_id, media_id) DO UPDATE SET
		  play_count = playback_progress.play_count + excluded.play_count,
		  last_played_at_ms = CASE
		    WHEN playback_progress.last_played_at_ms IS NULL OR excluded.last_played_at_ms > playback_progress.last_played_at_ms
		    THEN excluded.last_played_at_ms ELSE playback_progress.last_played_at_ms END
	`, event.ProfileID, event.MediaID, event.PositionSeconds, event.DurationSeconds,
		boolToInt(event.Watched), event.UpdatedAtMS, event.PlayCount, event.LastPlayedAtMS,
		event.Provenance, event.OccurredAtMS, nullString(event.ImportRunID), nullString(event.ImportImporterID),
		nullString(event.ImportMatch), event.EventTimeMS, boolToInt(event.ChannelContext),
		boolToInt(event.ContinueHidden))
	return err
}

// applyCombinePartsProjectionEvent writes the resume state a Part combine
// computed for the combined Media. The event holds the merged values, so it
// replaces the row's playback state outright and replays the same way.
func applyCombinePartsProjectionEvent(ctx context.Context, tx *sql.Tx, event playbackProjectionEvent) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO playback_progress(profile_id, media_id, position_seconds, duration_seconds, watched, updated_at_ms,
		  play_count, last_played_at_ms, provenance, occurred_at_ms, import_run_id, import_importer_id,
		  import_match_method, event_time_ms, channel_context, continue_hidden)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(profile_id, media_id) DO UPDATE SET
		  position_seconds = excluded.position_seconds,
		  duration_seconds = excluded.duration_seconds,
		  watched = excluded.watched,
		  updated_at_ms = excluded.updated_at_ms,
		  play_count = excluded.play_count,
		  last_played_at_ms = excluded.last_played_at_ms,
		  continue_hidden = excluded.continue_hidden
	`, event.ProfileID, event.MediaID, event.PositionSeconds, event.DurationSeconds,
		boolToInt(event.Watched), event.UpdatedAtMS, event.PlayCount, event.LastPlayedAtMS,
		event.Provenance, event.OccurredAtMS, nullString(event.ImportRunID), nullString(event.ImportImporterID),
		nullString(event.ImportMatch), event.EventTimeMS, boolToInt(event.ChannelContext),
		boolToInt(event.ContinueHidden))
	return err
}

// reportedLastPlayed is when the play a report counts happened. A backdated
// import never moves a later last-played time back.
const reportedLastPlayed = `
	CASE WHEN excluded.occurred_at_ms IS NOT NULL
	  AND playback_progress.last_played_at_ms > excluded.last_played_at_ms
	THEN playback_progress.last_played_at_ms ELSE excluded.last_played_at_ms END`

// applyProgressProjectionEvent applies one playback report. A report that
// moves the resume position clears continue_hidden, so playing an item again
// returns it to Continue Watching; a repeat of the same position (a paused
// player's heartbeat) leaves a removal in place. A partial Channel play leaves
// a resume point from direct playback alone (ADR-0214 B).
func applyProgressProjectionEvent(ctx context.Context, tx *sql.Tx, event playbackProjectionEvent) error {
	if event.Rewatch {
		return applyRewatchProjectionEvent(ctx, tx, event)
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO playback_progress(profile_id, media_id, position_seconds, duration_seconds, watched, updated_at_ms, play_count, last_played_at_ms, provenance, occurred_at_ms, import_run_id, import_importer_id, import_match_method, event_time_ms, channel_context)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(profile_id, media_id) DO UPDATE SET
		  position_seconds = CASE WHEN (`+progressAdvancedPredicate+`) THEN excluded.position_seconds ELSE playback_progress.position_seconds END,
		  duration_seconds = CASE WHEN (`+channelGrazePredicate+`) THEN playback_progress.duration_seconds ELSE excluded.duration_seconds END,
		  play_count = CASE WHEN ? > 0 THEN MAX(playback_progress.play_count, excluded.play_count) ELSE play_count + (CASE WHEN excluded.watched = 1 AND playback_progress.watched = 0 AND (`+progressAdvancedPredicate+`) THEN 1 ELSE 0 END) END,
		  last_played_at_ms = CASE WHEN (? > 0 AND excluded.play_count > playback_progress.play_count) THEN (`+reportedLastPlayed+`) WHEN excluded.watched = 1 AND playback_progress.watched = 0 AND (`+progressAdvancedPredicate+`) THEN (`+reportedLastPlayed+`) ELSE last_played_at_ms END,
		  watched = CASE WHEN (`+progressAdvancedPredicate+`) THEN excluded.watched ELSE playback_progress.watched END,
		  updated_at_ms = CASE WHEN (`+progressAdvancedPredicate+`) THEN excluded.updated_at_ms ELSE playback_progress.updated_at_ms END,
		  event_time_ms = CASE WHEN (`+progressAdvancedPredicate+`) THEN excluded.event_time_ms ELSE playback_progress.event_time_ms END,
		  channel_context = CASE WHEN (`+progressAdvancedPredicate+`) THEN excluded.channel_context ELSE playback_progress.channel_context END,
		  continue_hidden = CASE WHEN (`+progressAdvancedPredicate+`) AND excluded.position_seconds <> playback_progress.position_seconds THEN 0 ELSE playback_progress.continue_hidden END,
		  provenance = excluded.provenance,
		  occurred_at_ms = excluded.occurred_at_ms,
		  import_run_id = excluded.import_run_id,
		  import_importer_id = excluded.import_importer_id,
		  import_match_method = excluded.import_match_method
	`, event.ProfileID, event.MediaID, event.PositionSeconds, event.DurationSeconds,
		boolToInt(event.Watched), event.UpdatedAtMS, event.PlayCount, event.LastPlayedAtMS,
		event.Provenance, event.OccurredAtMS, nullString(event.ImportRunID),
		nullString(event.ImportImporterID), nullString(event.ImportMatch), event.EventTimeMS,
		boolToInt(event.ChannelContext), event.ExplicitCount, event.ExplicitCount)
	return err
}

// applyRewatchProjectionEvent applies an offline play of watched Media. The
// Media stays watched. A finished rewatch adds one play, and never moves the
// last-played time back; a rewatch no later position supersedes sets the resume
// position, which a finish clears, and with it the row's provenance: the position
// is a native play's, whatever import set the one before.
func applyRewatchProjectionEvent(ctx context.Context, tx *sql.Tx, event playbackProjectionEvent) error {
	if event.Watched {
		if _, err := tx.ExecContext(ctx, `
			UPDATE playback_progress
			SET play_count = play_count + 1,
			    last_played_at_ms = MAX(COALESCE(last_played_at_ms, 0), ?)
			WHERE profile_id = ? AND media_id = ?
		`, event.UpdatedAtMS, event.ProfileID, event.MediaID); err != nil {
			return err
		}
	}
	if event.EventTimeMS == nil {
		return nil
	}
	_, err := tx.ExecContext(ctx, `
		UPDATE playback_progress
		SET position_seconds = ?, duration_seconds = ?, updated_at_ms = ?, event_time_ms = ?,
		    channel_context = 0, continue_hidden = 0,
		    provenance = ?, occurred_at_ms = ?, import_run_id = ?, import_importer_id = ?, import_match_method = ?
		WHERE profile_id = ? AND media_id = ?
	`, event.PositionSeconds, event.DurationSeconds, event.UpdatedAtMS, *event.EventTimeMS,
		event.Provenance, event.OccurredAtMS, nullString(event.ImportRunID), nullString(event.ImportImporterID),
		nullString(event.ImportMatch), event.ProfileID, event.MediaID)
	return err
}

func applyImportedPlayProjectionEvent(ctx context.Context, tx *sql.Tx, event playbackProjectionEvent) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO playback_progress(profile_id, media_id, position_seconds, duration_seconds, watched, updated_at_ms, play_count, last_played_at_ms, provenance, occurred_at_ms, import_run_id, import_importer_id, import_match_method)
		VALUES (?, ?, 0, 0, 0, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(profile_id, media_id) DO UPDATE SET
		  play_count = MAX(playback_progress.play_count, excluded.play_count),
		  last_played_at_ms = CASE
		    WHEN excluded.last_played_at_ms IS NOT NULL
		      AND (playback_progress.last_played_at_ms IS NULL OR excluded.last_played_at_ms > playback_progress.last_played_at_ms)
		    THEN excluded.last_played_at_ms
		    ELSE playback_progress.last_played_at_ms END,
		  updated_at_ms = excluded.updated_at_ms,
		  provenance = excluded.provenance,
		  occurred_at_ms = CASE
		    WHEN excluded.occurred_at_ms IS NOT NULL
		      AND (playback_progress.occurred_at_ms IS NULL OR excluded.occurred_at_ms > playback_progress.occurred_at_ms)
		    THEN excluded.occurred_at_ms
		    ELSE playback_progress.occurred_at_ms END,
		  import_run_id = CASE WHEN (`+importPlayAdvancedPredicate+`) THEN excluded.import_run_id ELSE playback_progress.import_run_id END,
		  import_importer_id = CASE WHEN (`+importPlayAdvancedPredicate+`) THEN excluded.import_importer_id ELSE playback_progress.import_importer_id END,
		  import_match_method = CASE WHEN (`+importPlayAdvancedPredicate+`) THEN excluded.import_match_method ELSE playback_progress.import_match_method END
	`, event.ProfileID, event.MediaID, event.UpdatedAtMS, event.PlayCount,
		event.LastPlayedAtMS, event.Provenance, event.OccurredAtMS,
		nullString(event.ImportRunID), nullString(event.ImportImporterID),
		nullString(event.ImportMatch))
	return err
}

// rebuildEngagementProjections replays the frozen canonical log in insertion
// order into playback_progress and verifies the result before committing it.
// It is deliberately internal until operator-facing reconciliation and
// reporting are built.
//
// The replay runs through the live appliers against the real table inside
// one transaction, so it sees the same constraints, defaults and conflict
// rules as a live write. Every existing row must come back identical on every
// column; a missing or different row means the log cannot reproduce it (a
// legacy row, or a live write whose effect depended on state the log does not
// hold), and the rebuild is refused. The refusal rolls the transaction back,
// so no row changes. Pairs the log holds but the table lost are restored.
func (s *Store) rebuildEngagementProjections(ctx context.Context) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	return withMemoryTempStore(ctx, s.eventsW, func(conn *sql.Conn) error {
		return replayPlaybackProjection(ctx, conn)
	})
}

// withMemoryTempStore runs fn on a dedicated connection with
// temp_store=MEMORY, so the rebuild's snapshot table and its EXCEPT never
// spill Profile IDs or playback history into the system temp directory,
// outside the protected database directory. The previous setting is restored
// before the connection goes back to the pool; a connection that cannot be
// restored is discarded instead.
func withMemoryTempStore(ctx context.Context, db *sql.DB, fn func(*sql.Conn) error) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var prior int
	if err := conn.QueryRowContext(ctx, `PRAGMA temp_store`).Scan(&prior); err != nil {
		return fmt.Errorf("read temp_store: %w", err)
	}
	// Register the restore before the setter: a cancelled setter can still
	// have applied MEMORY, and that connection must not reach the pool.
	defer func() {
		if _, err := conn.ExecContext(context.WithoutCancel(ctx), fmt.Sprintf("PRAGMA temp_store = %d", prior)); err != nil {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
	}()
	if _, err := conn.ExecContext(ctx, `PRAGMA temp_store = MEMORY`); err != nil {
		return fmt.Errorf("set temp_store: %w", err)
	}
	var mode int
	if err := conn.QueryRowContext(ctx, `PRAGMA temp_store`).Scan(&mode); err != nil {
		return fmt.Errorf("read temp_store: %w", err)
	}
	if mode != sqliteTempStoreMemory {
		return fmt.Errorf("temp_store is %d on the rebuild connection, want %d (MEMORY)", mode, sqliteTempStoreMemory)
	}
	return fn(conn)
}

// sqliteTempStoreMemory is PRAGMA temp_store's value for MEMORY.
const sqliteTempStoreMemory = 2

func replayPlaybackProjection(ctx context.Context, conn *sql.Conn) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	events, err := loadPlaybackProjectionEvents(ctx, tx)
	if err != nil {
		return err
	}
	for _, stmt := range []string{
		`DROP TABLE IF EXISTS temp.playback_progress_rebuild_base`,
		`CREATE TEMP TABLE playback_progress_rebuild_base AS SELECT * FROM playback_progress`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("snapshot playback_progress projection: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM playback_progress`); err != nil {
		return fmt.Errorf("clear playback_progress projection: %w", err)
	}
	for i, event := range events {
		if err := applyPlaybackProjectionEvent(ctx, tx, event); err != nil {
			return fmt.Errorf("rebuild playback_progress event %d: %w", i, err)
		}
	}
	// The snapshot has the table's own column list and one row per pair, so
	// each row EXCEPT leaves is a pair the replay changed or lost.
	var changed int
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM (
			SELECT * FROM temp.playback_progress_rebuild_base
			EXCEPT
			SELECT * FROM playback_progress
		)
	`).Scan(&changed); err != nil {
		return fmt.Errorf("verify playback_progress rebuild: %w", err)
	}
	if changed > 0 {
		return fmt.Errorf("playback_progress rebuild refused: replay would change %d existing rows", changed)
	}
	if _, err := tx.ExecContext(ctx, `DROP TABLE temp.playback_progress_rebuild_base`); err != nil {
		return fmt.Errorf("drop playback_progress snapshot: %w", err)
	}
	return tx.Commit()
}

func loadPlaybackProjectionEvents(ctx context.Context, tx *sql.Tx) ([]playbackProjectionEvent, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT payload
		FROM engagement_event
		WHERE kind = ?
		ORDER BY rowid
	`, playbackProjectionEventKind)
	if err != nil {
		return nil, fmt.Errorf("read playback projection events: %w", err)
	}
	defer rows.Close()
	var events []playbackProjectionEvent
	for rows.Next() {
		var payload sql.NullString
		if err := rows.Scan(&payload); err != nil {
			return nil, err
		}
		if !payload.Valid {
			return nil, errors.New("playback projection event has no payload")
		}
		var event playbackProjectionEvent
		if err := json.Unmarshal([]byte(payload.String), &event); err != nil {
			return nil, fmt.Errorf("decode playback projection event: %w", err)
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return events, nil
}
