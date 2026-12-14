package store

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
	"time"
)

// StationMediaEngagement holds the acting Profile's playback signals for one
// visible Media item used by Station ranking and Smart Station presets.
type StationMediaEngagement struct {
	MediaID         MediaID
	PlayCount       int
	LastPlayedAt    time.Time
	UpdatedAt       time.Time
	PositionSeconds int
	DurationSeconds int
	Completed       bool
	EarlySkip       bool
}

// stationEarlySkipSeconds is the threshold under which an unfinished partial
// play counts as an early-skip soft-negative signal.
const stationEarlySkipSeconds = 20

// StationEngagement returns the acting Profile's engagement signals for the
// subset of ids visible under filter. Hidden or Sealed Media IDs are omitted.
func (s *Store) StationEngagement(ctx context.Context, profileID ProfileID, filter LibraryFilter, ids []MediaID) (map[MediaID]StationMediaEngagement, error) {
	out := make(map[MediaID]StationMediaEngagement, len(ids))
	if profileID == "" || len(ids) == 0 {
		return out, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	visible, err := s.visibleMediaBatchSQL(ctx, ids, filter)
	if err != nil {
		return nil, err
	}
	if len(visible) == 0 {
		return out, nil
	}
	visibleIDs := make([]MediaID, 0, len(visible))
	for id := range visible {
		visibleIDs = append(visibleIDs, id)
	}
	for start := 0; start < len(visibleIDs); start += engagementChunkSize {
		chunk := visibleIDs[start:min(start+engagementChunkSize, len(visibleIDs))]
		args := make([]any, 0, len(chunk)+1)
		args = append(args, profileID)
		for _, id := range chunk {
			args = append(args, id)
		}
		// #nosec G202 -- only generated placeholders are interpolated; IDs are bound args.
		rows, err := s.eventsR.QueryContext(ctx, `
			SELECT media_id, position_seconds, duration_seconds, watched, play_count, last_played_at_ms, updated_at_ms
			FROM playback_progress
			WHERE profile_id = ? AND media_id IN (`+sqlPlaceholders(len(chunk))+`)
		`, args...)
		if err != nil {
			return nil, err
		}
		if err := scanStationEngagementRows(rows, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ProfilePlayedMedia returns up to limit of the acting Profile's played or
// completed Media that are currently visible under filter, newest-played first.
func (s *Store) ProfilePlayedMedia(ctx context.Context, profileID ProfileID, filter LibraryFilter, limit int) ([]StationMediaEngagement, map[MediaID]Media, error) {
	if profileID == "" || limit <= 0 {
		return nil, map[MediaID]Media{}, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, nil, err
	}
	scanLimit := min(max(limit*4, 200), 2000)
	rows, err := s.eventsR.QueryContext(ctx, `
		SELECT media_id, position_seconds, duration_seconds, watched, play_count, last_played_at_ms, updated_at_ms
		FROM playback_progress
		WHERE profile_id = ? AND (play_count > 0 OR watched = 1)
		ORDER BY COALESCE(last_played_at_ms, updated_at_ms) DESC, media_id
		LIMIT ?
	`, profileID, scanLimit)
	if err != nil {
		return nil, nil, err
	}
	rawList := make([]StationMediaEngagement, 0, min(scanLimit, 256))
	rawIDs := make([]MediaID, 0, min(scanLimit, 256))
	defer rows.Close()
	for rows.Next() {
		sig, err := scanOneStationEngagement(rows)
		if err != nil {
			return nil, nil, err
		}
		rawList = append(rawList, sig)
		rawIDs = append(rawIDs, sig.MediaID)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	visible, err := s.visibleMediaBatchSQL(ctx, rawIDs, filter)
	if err != nil {
		return nil, nil, err
	}
	out := make([]StationMediaEngagement, 0, min(limit, len(visible)))
	for _, sig := range rawList {
		if _, ok := visible[sig.MediaID]; !ok {
			continue
		}
		out = append(out, sig)
		if len(out) == limit {
			break
		}
	}
	return out, visible, nil
}

func scanStationEngagementRows(rows *sql.Rows, into map[MediaID]StationMediaEngagement) error {
	defer rows.Close()
	for rows.Next() {
		sig, err := scanOneStationEngagement(rows)
		if err != nil {
			return err
		}
		into[sig.MediaID] = sig
	}
	return rows.Err()
}

func scanOneStationEngagement(rows *sql.Rows) (StationMediaEngagement, error) {
	var id MediaID
	var pos, dur, watched, playCount int
	var lastPlayedMS sql.NullInt64
	var updatedMS int64
	if err := rows.Scan(&id, &pos, &dur, &watched, &playCount, &lastPlayedMS, &updatedMS); err != nil {
		return StationMediaEngagement{}, err
	}
	sig := StationMediaEngagement{
		MediaID:         id,
		PlayCount:       playCount,
		UpdatedAt:       millisToTime(updatedMS),
		PositionSeconds: pos,
		DurationSeconds: dur,
		Completed:       watched != 0,
	}
	if lastPlayedMS.Valid && lastPlayedMS.Int64 > 0 {
		sig.LastPlayedAt = millisToTime(lastPlayedMS.Int64)
	} else if playCount > 0 || sig.Completed {
		sig.LastPlayedAt = sig.UpdatedAt
	}
	if !sig.Completed && sig.PlayCount == 0 && pos > 0 && pos < stationEarlySkipSeconds && (dur == 0 || dur >= 25) {
		sig.EarlySkip = true
	}
	return sig, nil
}

// MediaEmbeddings returns stored embedding vectors of kind for the subset of ids
// currently visible under filter.
func (s *Store) MediaEmbeddings(ctx context.Context, filter LibraryFilter, kind EmbeddingKind, ids []MediaID) (map[MediaID][]float32, error) {
	if kind == "" || len(ids) == 0 {
		return map[MediaID][]float32{}, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	return s.embeddingsForMediaLocked(ctx, ids, filter, kind)
}

// MediaNumericFields reads requested numeric MediaField values (both real-typed
// and numeric text-typed) for the subset of ids visible under filter.
func (s *Store) MediaNumericFields(ctx context.Context, filter LibraryFilter, ids []MediaID, names []string) (map[MediaID]map[string]float64, error) {
	out := make(map[MediaID]map[string]float64)
	if len(ids) == 0 || len(names) == 0 {
		return out, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	visible, err := s.visibleMediaBatchSQL(ctx, ids, filter)
	if err != nil {
		return nil, err
	}
	if len(visible) == 0 {
		return out, nil
	}
	byPlane := make(map[*sql.DB][]MediaID)
	for id := range visible {
		plane, err := s.catalogPlaneForMediaLocked(ctx, id)
		if err != nil {
			continue
		}
		byPlane[plane.reader] = append(byPlane[plane.reader], id)
	}
	namePlaceholders := sqlPlaceholders(len(names))
	nameArgs := make([]any, len(names))
	for i, name := range names {
		nameArgs[i] = strings.ToLower(strings.TrimSpace(name))
	}
	for db, planeIDs := range byPlane {
		for start := 0; start < len(planeIDs); start += engagementChunkSize {
			chunk := planeIDs[start:min(start+engagementChunkSize, len(planeIDs))]
			idPlaceholders := sqlPlaceholders(len(chunk))
			args := make([]any, 0, len(chunk)+len(nameArgs))
			for _, id := range chunk {
				args = append(args, id)
			}
			args = append(args, nameArgs...)
			// #nosec G202 -- only generated placeholders are interpolated; IDs and field names are bound args.
			realRows, err := db.QueryContext(ctx, `
				SELECT media_id, LOWER(field), value
				FROM media_field_real
				WHERE media_id IN (`+idPlaceholders+`) AND LOWER(field) IN (`+namePlaceholders+`)
			`, args...)
			if err != nil {
				return nil, err
			}
			if err := scanMediaNumericRealRows(realRows, out); err != nil {
				return nil, err
			}
			// #nosec G202 -- only generated placeholders are interpolated; IDs and field names are bound args.
			textRows, err := db.QueryContext(ctx, `
				SELECT media_id, LOWER(field), value
				FROM media_field_text
				WHERE media_id IN (`+idPlaceholders+`) AND LOWER(field) IN (`+namePlaceholders+`)
			`, args...)
			if err != nil {
				return nil, err
			}
			if err := scanMediaNumericTextRows(textRows, out); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

func scanMediaNumericRealRows(rows *sql.Rows, out map[MediaID]map[string]float64) error {
	defer rows.Close()
	for rows.Next() {
		var id MediaID
		var field string
		var value float64
		if err := rows.Scan(&id, &field, &value); err != nil {
			return err
		}
		m := out[id]
		if m == nil {
			m = make(map[string]float64)
			out[id] = m
		}
		m[field] = value
	}
	return rows.Err()
}

func scanMediaNumericTextRows(rows *sql.Rows, out map[MediaID]map[string]float64) error {
	defer rows.Close()
	for rows.Next() {
		var id MediaID
		var field, raw string
		if err := rows.Scan(&id, &field, &raw); err != nil {
			return err
		}
		value, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		if err != nil {
			continue
		}
		m := out[id]
		if m == nil {
			m = make(map[string]float64)
			out[id] = m
		}
		if _, exists := m[field]; !exists {
			m[field] = value
		}
	}
	return rows.Err()
}
