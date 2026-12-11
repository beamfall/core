package store

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"time"
)

// PlaybackRenditionEvictReason says why the cache cleanup evicted a ready
// precomputed rendition (CORE-4029).
type PlaybackRenditionEvictReason string

const (
	// PlaybackRenditionEvictMediaGone: the Media was deleted or is in trash.
	PlaybackRenditionEvictMediaGone PlaybackRenditionEvictReason = "media-gone"
	// PlaybackRenditionEvictSourceGone: no present source file still has the
	// rendition's content fingerprint (the file changed or went missing past
	// the grace period).
	PlaybackRenditionEvictSourceGone PlaybackRenditionEvictReason = "source-gone"
	// PlaybackRenditionEvictSuperseded: a newer rendition of the same Media,
	// fingerprint and rung exists (a composed picture whose recipe or sidecar
	// changed mints a new rendition ID).
	PlaybackRenditionEvictSuperseded PlaybackRenditionEvictReason = "superseded"
	// PlaybackRenditionEvictWatched: a Profile watched the Media and no
	// Profile has it in progress or next up. Watched Media keep no transcode;
	// a rewatch regenerates it only from an explicit trigger.
	PlaybackRenditionEvictWatched PlaybackRenditionEvictReason = "watched"
	// PlaybackRenditionEvictIdle: not published or served within the idle TTL.
	PlaybackRenditionEvictIdle PlaybackRenditionEvictReason = "idle"
	// PlaybackRenditionEvictBudget: evicted to fit the cache budget.
	PlaybackRenditionEvictBudget PlaybackRenditionEvictReason = "budget"
)

// PlaybackRenditionCleanupPolicy bounds one cache cleanup pass.
type PlaybackRenditionCleanupPolicy struct {
	// MaxBytes is the ready-cache budget. Negative skips the budget pass.
	MaxBytes int64
	// IdleAfter evicts renditions not published or served for this long.
	// Zero disables idle expiry.
	IdleAfter time.Duration
	// SourceMissingGrace keeps a rendition whose source file is marked
	// missing for this long, so a share that is briefly offline does not
	// empty the cache. Zero evicts as soon as the source is missing.
	SourceMissingGrace time.Duration
	// InUseGrace protects renditions served this recently from every
	// cleanup reason, budget included, so a stream in progress is not pulled
	// from under its client.
	InUseGrace time.Duration
	Now        time.Time
}

// EvictedPlaybackRendition is one rendition a cleanup pass evicted. Its plane
// accepted the eviction, so the caller may remove its bytes.
type EvictedPlaybackRendition struct {
	PlaybackRendition
	Reason PlaybackRenditionEvictReason
}

type renditionCandidate struct {
	rendition  PlaybackRendition
	writer     *sql.DB
	plane      int
	mediaLive  bool
	sourceLive bool
}

// CleanPlaybackRenditionCache is the self-cleaning pass of the precomputed
// rendition cache (ADR-0057, CORE-4029). Across the shared catalog and every
// Unsealed Encrypted Library DB it evicts ready renditions whose Media is gone
// or trashed, whose source fingerprint no longer names a present file, that a
// newer rendition of the same Media, fingerprint and rung supersedes, or that
// sat idle past the TTL; then, if the cache is still over budget, it evicts by
// value: renditions of Media some Profile finished first, then ordinary ones,
// and last those of Media a Profile is part-way through or has as next up,
// least recently used first within each class.
//
// Rows are only marked evicted (with the same generation CAS the budget
// eviction uses), never deleted, so a generation in flight cannot be revived
// and a composed sweep does not re-render a picture it already retired.
func (s *Store) CleanPlaybackRenditionCache(ctx context.Context, policy PlaybackRenditionCleanupPolicy) ([]EvictedPlaybackRendition, error) {
	if policy.IdleAfter < 0 || policy.SourceMissingGrace < 0 || policy.InUseGrace < 0 {
		return nil, errors.New("playback rendition cleanup durations must be non-negative")
	}
	now := policy.Now.UTC()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	candidates, err := s.renditionCandidatesLocked(ctx, now.Add(-policy.SourceMissingGrace))
	if err != nil {
		return nil, err
	}
	values, err := s.renditionMediaValuesLocked(ctx)
	if err != nil {
		return nil, err
	}
	reasons := selfCleanReasons(candidates, values, policy, now)
	var evicted []EvictedPlaybackRendition
	remaining := make([]renditionCandidate, 0, len(candidates))
	for i, c := range candidates {
		reason, ok := reasons[i]
		if !ok {
			// A rendition being served keeps its bytes even over budget;
			// the next pass evicts it once the stream is done.
			if now.Sub(c.rendition.LastUsedAt) >= policy.InUseGrace {
				remaining = append(remaining, c)
			}
			continue
		}
		done, err := evictRenditionCandidate(ctx, c, now)
		if err != nil {
			return evicted, err
		}
		if done {
			r := c.rendition
			r.Status, r.LastUsedAt = PlaybackRenditionEvicted, now
			evicted = append(evicted, EvictedPlaybackRendition{PlaybackRendition: r, Reason: reason})
		}
	}
	if policy.MaxBytes < 0 {
		return evicted, nil
	}
	budget, err := s.evictCandidatesOverBudgetLocked(ctx, remaining, values, policy.MaxBytes, now)
	return append(evicted, budget...), err
}

// EvictWatchedPlaybackRenditions drops every ready rendition of one Media
// once it is watched (CORE-4029): when some Profile has watched it and no
// Profile has it in progress or next up. Otherwise it evicts nothing, so one
// Profile finishing never pulls a rendition from under another Profile part
// way through. A rendition served within inUseGrace is kept for the hourly
// pass, so a Profile that only just started it (no progress yet) is not cut
// off. Repeating it is harmless: rows already evicted are not ready and are
// skipped.
func (s *Store) EvictWatchedPlaybackRenditions(ctx context.Context, mediaID MediaID, inUseGrace time.Duration, now time.Time) ([]EvictedPlaybackRendition, error) {
	if inUseGrace < 0 {
		return nil, errors.New("playback rendition in-use grace must be non-negative")
	}
	now = now.UTC()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	values, err := s.renditionMediaValuesLocked(ctx)
	if err != nil {
		return nil, err
	}
	if values[mediaID] != renditionValueSpent {
		return nil, nil
	}
	candidates, err := s.renditionCandidatesLocked(ctx, now)
	if err != nil {
		return nil, err
	}
	var evicted []EvictedPlaybackRendition
	for _, c := range candidates {
		if c.rendition.MediaID != mediaID || now.Sub(c.rendition.LastUsedAt) < inUseGrace {
			continue
		}
		done, err := evictRenditionCandidate(ctx, c, now)
		if err != nil {
			return evicted, err
		}
		if done {
			r := c.rendition
			r.Status, r.LastUsedAt = PlaybackRenditionEvicted, now
			evicted = append(evicted, EvictedPlaybackRendition{PlaybackRendition: r, Reason: PlaybackRenditionEvictWatched})
		}
	}
	return evicted, nil
}

// renditionCandidatesLocked reads every ready rendition with whether its
// Media is live (present, not trashed) and whether a source file with its
// fingerprint is present or went missing after missingSince.
func (s *Store) renditionCandidatesLocked(ctx context.Context, missingSince time.Time) ([]renditionCandidate, error) {
	var out []renditionCandidate
	for i, plane := range s.playbackRenditionPlanesLocked() {
		rows, err := plane.reader.QueryContext(ctx, `
			SELECT r.id, r.media_id, r.content_fingerprint, r.kind, r.status, r.rung_id, r.codec,
			       r.height, r.bandwidth, r.path, r.size_bytes, r.created_at_ms, r.last_used_at_ms,
			       EXISTS (SELECT 1 FROM media m WHERE m.id = r.media_id AND m.trashed_at_ms IS NULL),
			       EXISTS (SELECT 1 FROM media_file f
			               WHERE f.media_id = r.media_id AND f.content_fingerprint = r.content_fingerprint
			                 AND (f.missing_at_ms IS NULL OR f.missing_at_ms > ?))
			FROM playback_rendition r
			WHERE r.status = ?
		`, timeToMillis(missingSince), PlaybackRenditionReady)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var c renditionCandidate
			var createdMS, lastUsedMS int64
			r := &c.rendition
			if err := rows.Scan(&r.ID, &r.MediaID, &r.ContentFingerprint, &r.Kind, &r.Status, &r.RungID, &r.Codec,
				&r.Height, &r.Bandwidth, &r.Path, &r.SizeBytes, &createdMS, &lastUsedMS, &c.mediaLive, &c.sourceLive); err != nil {
				_ = rows.Close()
				return nil, err
			}
			r.CreatedAt, r.LastUsedAt = millisToTime(createdMS), millisToTime(lastUsedMS)
			c.writer, c.plane = plane.writer, i
			out = append(out, c)
		}
		err = rows.Err()
		_ = rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// selfCleanReasons picks, by candidate index, the renditions a pass retires
// regardless of budget. A rendition served within InUseGrace is never picked.
func selfCleanReasons(candidates []renditionCandidate, values map[MediaID]int, policy PlaybackRenditionCleanupPolicy, now time.Time) map[int]PlaybackRenditionEvictReason {
	type groupKey struct {
		plane       int
		media       MediaID
		fingerprint string
		rung        string
	}
	newest := map[groupKey]int{}
	for i, c := range candidates {
		k := groupKey{c.plane, c.rendition.MediaID, c.rendition.ContentFingerprint, c.rendition.RungID}
		j, ok := newest[k]
		if !ok || newerRendition(c.rendition, candidates[j].rendition) {
			newest[k] = i
		}
	}
	reasons := map[int]PlaybackRenditionEvictReason{}
	for i, c := range candidates {
		r := c.rendition
		if now.Sub(r.LastUsedAt) < policy.InUseGrace {
			continue
		}
		k := groupKey{c.plane, r.MediaID, r.ContentFingerprint, r.RungID}
		switch {
		case !c.mediaLive:
			reasons[i] = PlaybackRenditionEvictMediaGone
		case !c.sourceLive:
			reasons[i] = PlaybackRenditionEvictSourceGone
		case newest[k] != i:
			reasons[i] = PlaybackRenditionEvictSuperseded
		case values[r.MediaID] == renditionValueSpent:
			reasons[i] = PlaybackRenditionEvictWatched
		case policy.IdleAfter > 0 && now.Sub(r.LastUsedAt) >= policy.IdleAfter:
			reasons[i] = PlaybackRenditionEvictIdle
		}
	}
	return reasons
}

func newerRendition(a, b PlaybackRendition) bool {
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.After(b.CreatedAt)
	}
	return a.ID > b.ID
}

// evictRenditionCandidate marks one candidate evicted only if it is still the
// same ready generation and nobody served it since it was read, so a stream
// that just fetched a segment keeps its bytes.
func evictRenditionCandidate(ctx context.Context, c renditionCandidate, now time.Time) (bool, error) {
	r := c.rendition
	result, err := c.writer.ExecContext(ctx, `
		UPDATE playback_rendition SET status = ?, last_used_at_ms = ?
		WHERE id = ? AND status = ? AND created_at_ms = ? AND last_used_at_ms = ?
	`, PlaybackRenditionEvicted, timeToMillis(now), r.ID, PlaybackRenditionReady, timeToMillis(r.CreatedAt), timeToMillis(r.LastUsedAt))
	if err != nil {
		return false, err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return changed == 1, nil
}

// Value classes for budget eviction, evicted lowest first.
const (
	renditionValueSpent  = iota + 1 // Media a Profile finished and nobody is part-way through
	renditionValueCold              // everything else
	renditionValueActive            // Media in progress or next up for a Profile
)

// evictCandidatesOverBudgetLocked evicts ready candidates by value class,
// then least recently used, until their bytes fit maxBytes.
// values may be nil, and is then read from watch state.
func (s *Store) evictCandidatesOverBudgetLocked(ctx context.Context, candidates []renditionCandidate, values map[MediaID]int, maxBytes int64, now time.Time) ([]EvictedPlaybackRendition, error) {
	var total int64
	for _, c := range candidates {
		total += c.rendition.SizeBytes
	}
	if total <= maxBytes {
		return nil, nil
	}
	if values == nil {
		var err error
		if values, err = s.renditionMediaValuesLocked(ctx); err != nil {
			return nil, err
		}
	}
	value := func(id MediaID) int {
		if v, ok := values[id]; ok {
			return v
		}
		return renditionValueCold
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i].rendition, candidates[j].rendition
		if va, vb := value(a.MediaID), value(b.MediaID); va != vb {
			return va < vb
		}
		if !a.LastUsedAt.Equal(b.LastUsedAt) {
			return a.LastUsedAt.Before(b.LastUsedAt)
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.Before(b.CreatedAt)
		}
		return a.ID < b.ID
	})
	var evicted []EvictedPlaybackRendition
	for _, c := range candidates {
		if total <= maxBytes {
			break
		}
		done, err := evictRenditionCandidate(ctx, c, now)
		if err != nil {
			return evicted, err
		}
		if !done {
			continue
		}
		total -= c.rendition.SizeBytes
		r := c.rendition
		r.Status, r.LastUsedAt = PlaybackRenditionEvicted, now
		evicted = append(evicted, EvictedPlaybackRendition{PlaybackRendition: r, Reason: PlaybackRenditionEvictBudget})
	}
	return evicted, nil
}

// renditionNextUpPerProfile bounds how many next-up Media per Profile and
// media class the budget eviction protects.
const renditionNextUpPerProfile = 25

// renditionMediaValuesLocked classifies Media by watch state across every
// Profile: in progress or next up is active, finished (and in progress for
// nobody) is spent. Media absent from the map are cold.
func (s *Store) renditionMediaValuesLocked(ctx context.Context) (map[MediaID]int, error) {
	rows, err := s.eventsR.QueryContext(ctx, `
		SELECT media_id,
		       MAX(CASE WHEN watched = 0 AND position_seconds >= ? THEN 1 ELSE 0 END),
		       MAX(watched)
		FROM playback_progress
		GROUP BY media_id
	`, resumeFloorSeconds)
	if err != nil {
		return nil, err
	}
	values := map[MediaID]int{}
	for rows.Next() {
		var id MediaID
		var inProgress, watched int
		if err := rows.Scan(&id, &inProgress, &watched); err != nil {
			_ = rows.Close()
			return nil, err
		}
		switch {
		case inProgress == 1:
			values[id] = renditionValueActive
		case watched == 1:
			values[id] = renditionValueSpent
		}
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return nil, err
	}
	profiles, err := s.catalogR.QueryContext(ctx, `SELECT id FROM profile`)
	if err != nil {
		return nil, err
	}
	var ids []ProfileID
	for profiles.Next() {
		var id ProfileID
		if err := profiles.Scan(&id); err != nil {
			_ = profiles.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	err = profiles.Err()
	_ = profiles.Close()
	if err != nil {
		return nil, err
	}
	filter := LibraryFilter{AllLibraries: true, Revealed: true}
	for _, profile := range ids {
		for _, class := range []MediaClass{MediaClassVideo, MediaClassAudio} {
			items, err := s.nextUpSQL(ctx, profile, filter, class, renditionNextUpPerProfile, 0)
			if err != nil {
				return nil, err
			}
			for _, item := range items {
				values[item.ID] = renditionValueActive
			}
		}
	}
	return values, nil
}
