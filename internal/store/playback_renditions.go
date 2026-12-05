package store

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strings"
	"time"
)

type PlaybackRenditionID string
type PlaybackRenditionKind string
type PlaybackRenditionStatus string

const (
	PlaybackRenditionKindHLS PlaybackRenditionKind = "hls"

	PlaybackRenditionGenerating PlaybackRenditionStatus = "generating"
	PlaybackRenditionReady      PlaybackRenditionStatus = "ready"
	PlaybackRenditionFailed     PlaybackRenditionStatus = "failed"
	PlaybackRenditionEvicted    PlaybackRenditionStatus = "evicted"
)

var (
	ErrPlaybackRenditionGenerationStale = errors.New("playback rendition generation is stale")
	ErrPlaybackRenditionInputStale      = errors.New("playback rendition input is stale")
	ErrPlaybackRenditionNotFound        = errors.New("playback rendition not found")
)

// PlaybackRendition is a disposable server-derived playback cache object,
// never a user-owned Media File Version.
type PlaybackRendition struct {
	ID                 PlaybackRenditionID
	MediaID            MediaID
	ContentFingerprint string
	Kind               PlaybackRenditionKind
	Status             PlaybackRenditionStatus
	RungID             string
	Codec              string
	Height             int
	Bandwidth          int
	Path               string
	SizeBytes          int64
	CreatedAt          time.Time
	LastUsedAt         time.Time
}

func validatePlaybackRendition(r PlaybackRendition) error {
	if r.ID == "" {
		return errors.New("playback rendition ID is required")
	}
	if r.MediaID == "" {
		return errors.New("media ID is required")
	}
	if r.ContentFingerprint == "" {
		return errors.New("content fingerprint is required")
	}
	if r.Kind != PlaybackRenditionKindHLS {
		return errors.New("unknown playback rendition kind")
	}
	switch r.Status {
	case PlaybackRenditionGenerating, PlaybackRenditionReady, PlaybackRenditionFailed, PlaybackRenditionEvicted:
	default:
		return errors.New("unknown playback rendition status")
	}
	if r.RungID == "" {
		return errors.New("playback rendition rung is required")
	}
	if r.Codec == "" {
		return errors.New("playback rendition codec is required")
	}
	if r.Height < 0 || r.Bandwidth < 0 || r.SizeBytes < 0 {
		return errors.New("playback rendition numeric fields must be non-negative")
	}
	if r.Path == "" {
		return errors.New("playback rendition path is required")
	}
	if r.CreatedAt.IsZero() || r.LastUsedAt.IsZero() {
		return errors.New("playback rendition timestamps are required")
	}
	return nil
}

func (s *Store) UpsertPlaybackRendition(ctx context.Context, r PlaybackRendition) error {
	if err := validatePlaybackRendition(r); err != nil {
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	plane, err := s.playbackRenditionPlaneForMediaLocked(ctx, r.MediaID)
	if err != nil {
		return err
	}
	_, err = plane.writer.ExecContext(ctx, `
		INSERT INTO playback_rendition(
			id, media_id, content_fingerprint, kind, status, rung_id, codec,
			height, bandwidth, path, size_bytes, created_at_ms, last_used_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			media_id = excluded.media_id,
			content_fingerprint = excluded.content_fingerprint,
			kind = excluded.kind,
			status = excluded.status,
			rung_id = excluded.rung_id,
			codec = excluded.codec,
			height = excluded.height,
			bandwidth = excluded.bandwidth,
			path = excluded.path,
			size_bytes = excluded.size_bytes,
			created_at_ms = excluded.created_at_ms,
			last_used_at_ms = excluded.last_used_at_ms
	`, r.ID, r.MediaID, r.ContentFingerprint, r.Kind, r.Status, r.RungID, r.Codec, r.Height, r.Bandwidth, r.Path, r.SizeBytes, timeToMillis(r.CreatedAt.UTC()), timeToMillis(r.LastUsedAt.UTC()))
	return err
}

// StartPlaybackRenditionGeneration installs one monotonic publication epoch.
// It returns the compare-and-swap token every later state transition must carry
// plus the prior artifact path for post-publication cleanup. Concurrent or
// replacement starts serialize in SQLite; even equal or backwards caller
// clocks advance the existing epoch by one.
func (s *Store) StartPlaybackRenditionGeneration(ctx context.Context, r PlaybackRendition, jobID JobID, leaseOwner string) (int64, string, error) {
	if r.Status != PlaybackRenditionGenerating {
		return 0, "", errors.New("playback rendition generation must start as generating")
	}
	if err := validatePlaybackRendition(r); err != nil {
		return 0, "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.guardLocked(); err != nil {
		return 0, "", err
	}
	if err := s.verifyPlaybackRenditionJobLeaseLocked(ctx, jobID, leaseOwner); err != nil {
		return 0, "", err
	}
	plane, err := s.playbackRenditionPlaneForMediaLocked(ctx, r.MediaID)
	if err != nil {
		return 0, "", err
	}
	tx, err := plane.writer.BeginTx(ctx, nil)
	if err != nil {
		return 0, "", err
	}
	defer tx.Rollback()

	generation := timeToMillis(r.CreatedAt.UTC())
	var previous int64
	var previousPath string
	err = tx.QueryRowContext(ctx, `SELECT created_at_ms, path FROM playback_rendition WHERE id = ?`, r.ID).Scan(&previous, &previousPath)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, "", err
	}
	if generation <= previous {
		generation = previous + 1
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO playback_rendition(
			id, media_id, content_fingerprint, kind, status, rung_id, codec,
			height, bandwidth, path, size_bytes, created_at_ms, last_used_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			media_id = excluded.media_id,
			content_fingerprint = excluded.content_fingerprint,
			kind = excluded.kind,
			status = excluded.status,
			rung_id = excluded.rung_id,
			codec = excluded.codec,
			height = excluded.height,
			bandwidth = excluded.bandwidth,
			size_bytes = 0,
			created_at_ms = excluded.created_at_ms,
			last_used_at_ms = excluded.last_used_at_ms
	`, r.ID, r.MediaID, r.ContentFingerprint, r.Kind, r.Status, r.RungID, r.Codec,
		r.Height, r.Bandwidth, r.Path, generation, generation)
	if err != nil {
		return 0, "", err
	}
	if err := tx.Commit(); err != nil {
		return 0, "", err
	}
	if s.liveRenditionGenerations == nil {
		s.liveRenditionGenerations = make(map[PlaybackRenditionID]int64)
	}
	s.liveRenditionGenerations[r.ID] = generation
	return generation, previousPath, nil
}

// PublishPlaybackRenditionGeneration makes a verified immutable artifact
// visible only while its job lease, source input, and rendition epoch are
// current. The exclusive Store lock linearizes source replacement with the
// source predicate and ready-row CAS in one catalog transaction.
func (s *Store) PublishPlaybackRenditionGeneration(ctx context.Context, r PlaybackRendition, sourcePath string, generation int64, jobID JobID, leaseOwner string) error {
	if r.Status != PlaybackRenditionReady {
		return errors.New("playback rendition publication must be ready")
	}
	if err := validatePlaybackRendition(r); err != nil {
		return err
	}
	if generation <= 0 {
		return errors.New("playback rendition generation is required")
	}
	if strings.TrimSpace(sourcePath) == "" {
		return errors.New("playback rendition source path is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	if err := s.verifyPlaybackRenditionJobLeaseLocked(ctx, jobID, leaseOwner); err != nil {
		return err
	}
	plane, err := s.playbackRenditionPlaneForMediaLocked(ctx, r.MediaID)
	if err != nil {
		return err
	}
	tx, err := plane.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var sourceExists int
	err = tx.QueryRowContext(ctx, `
		SELECT 1 FROM media_file
		WHERE media_id = ? AND content_fingerprint = ? AND path = ? AND missing_at_ms IS NULL
	`, r.MediaID, r.ContentFingerprint, sourcePath).Scan(&sourceExists)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrPlaybackRenditionInputStale
	}
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `
		UPDATE playback_rendition
		SET status = ?, path = ?, size_bytes = ?, last_used_at_ms = ?
		WHERE id = ? AND status = ? AND created_at_ms = ? AND content_fingerprint = ?
	`, PlaybackRenditionReady, r.Path, r.SizeBytes, timeToMillis(r.LastUsedAt.UTC()),
		r.ID, PlaybackRenditionGenerating, generation, r.ContentFingerprint)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 1 {
		return ErrPlaybackRenditionGenerationStale
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.forgetLiveRenditionGenerationLocked(r.ID, generation)
	return nil
}

// verifyPlaybackRenditionJobLeaseLocked is the lease half of the precompute
// publication transaction. Callers hold s.mu exclusively, which serializes the
// events-database lease predicate with CancelJob/lease recovery and the catalog
// generation write even though the two SQLite files cannot share a transaction.
func (s *Store) verifyPlaybackRenditionJobLeaseLocked(ctx context.Context, id JobID, leaseOwner string) error {
	if id == "" {
		return errors.New("job ID is required")
	}
	leaseOwner = strings.TrimSpace(leaseOwner)
	if leaseOwner == "" {
		return errors.New("job lease owner is required")
	}
	var one int
	err := s.eventsR.QueryRowContext(ctx,
		`SELECT 1 FROM job WHERE id = ?`+jobLiveLeaseClause,
		id, leaseOwner, timeToMillis(leaseNow()),
	).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrJobLeaseLost
	}
	return err
}

// FailPlaybackRenditionGeneration fails only the named epoch. A stale cleanup
// can therefore never overwrite a replacement generation's state. The run's
// in-process claim is dropped even when the row is unreachable (its Library is
// Sealed), so the next Unseal's stale-generation sweep fails the row instead.
func (s *Store) FailPlaybackRenditionGeneration(ctx context.Context, id PlaybackRenditionID, generation int64, now time.Time) error {
	if id == "" || generation <= 0 {
		return errors.New("playback rendition ID and generation are required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.forgetLiveRenditionGenerationLocked(id, generation)
	if err := s.guardLocked(); err != nil {
		return err
	}
	plane, err := s.playbackRenditionPlaneLocked(ctx, id)
	if errors.Is(err, ErrPlaybackRenditionNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = plane.writer.ExecContext(ctx, `
		UPDATE playback_rendition
		SET status = ?, size_bytes = 0, last_used_at_ms = ?
		WHERE id = ? AND status = ? AND created_at_ms = ?
	`, PlaybackRenditionFailed, timeToMillis(now.UTC()), id, PlaybackRenditionGenerating, generation)
	return err
}

// RestorePlaybackRenditionGeneration atomically returns a rejected replacement
// to its previously Ready artifact. The failed generation's epoch remains on
// the row so a later generation cannot reuse its compare-and-swap token.
func (s *Store) RestorePlaybackRenditionGeneration(ctx context.Context, previous PlaybackRendition, sourcePath string, generation int64, jobID JobID, leaseOwner string, allow func() error, now time.Time) error {
	if previous.Status != PlaybackRenditionReady {
		return errors.New("previous playback rendition must be ready")
	}
	if err := validatePlaybackRendition(previous); err != nil {
		return err
	}
	if generation <= 0 {
		return errors.New("playback rendition generation is required")
	}
	if strings.TrimSpace(sourcePath) == "" {
		return errors.New("playback rendition source path is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	if err := s.verifyPlaybackRenditionJobLeaseLocked(ctx, jobID, leaseOwner); err != nil {
		return err
	}
	// allow is the caller's non-Store revocation predicate (for example an
	// Encrypted Library's Sealed state). It runs while the Store lock still
	// serializes this restoration with publication and job transitions.
	if allow != nil {
		if err := allow(); err != nil {
			return err
		}
	}
	plane, err := s.playbackRenditionPlaneLocked(ctx, previous.ID)
	if err != nil {
		return err
	}
	tx, err := plane.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var sourceExists int
	err = tx.QueryRowContext(ctx, `
		SELECT 1 FROM media_file
		WHERE media_id = ? AND content_fingerprint = ? AND path = ? AND missing_at_ms IS NULL
	`, previous.MediaID, previous.ContentFingerprint, sourcePath).Scan(&sourceExists)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrPlaybackRenditionInputStale
	}
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `
		UPDATE playback_rendition
		SET media_id = ?, content_fingerprint = ?, kind = ?, status = ?,
			rung_id = ?, codec = ?, height = ?, bandwidth = ?, path = ?,
			size_bytes = ?, created_at_ms = ?, last_used_at_ms = ?
		WHERE id = ? AND status = ? AND created_at_ms = ?
	`, previous.MediaID, previous.ContentFingerprint, previous.Kind, PlaybackRenditionReady,
		previous.RungID, previous.Codec, previous.Height, previous.Bandwidth, previous.Path,
		previous.SizeBytes, generation, timeToMillis(now.UTC()), previous.ID,
		PlaybackRenditionGenerating, generation)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 1 {
		return ErrPlaybackRenditionGenerationStale
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.forgetLiveRenditionGenerationLocked(previous.ID, generation)
	return nil
}

// forgetLiveRenditionGenerationLocked drops the in-process claim on id when it
// still names generation; a newer run's claim is left alone.
func (s *Store) forgetLiveRenditionGenerationLocked(id PlaybackRenditionID, generation int64) {
	if s.liveRenditionGenerations[id] == generation {
		delete(s.liveRenditionGenerations, id)
	}
}

// FailStalePlaybackRenditionGenerations fails every generating rendition row,
// in the shared catalog and each Unsealed Encrypted Library DB, that no run in
// this process owns. Those rows were left by a server that stopped mid-run;
// left alone they count as generating in PlaybackRenditionCacheHealth forever.
// Startup calls it before job workers resume (CORE-2054).
func (s *Store) FailStalePlaybackRenditionGenerations(ctx context.Context, now time.Time) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.guardLocked(); err != nil {
		return 0, err
	}
	total := 0
	for _, plane := range s.playbackRenditionPlanesLocked() {
		failed, err := s.failStalePlaybackRenditionGenerationsLocked(ctx, plane, now)
		total += failed
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

// failStalePlaybackRenditionGenerationsLocked fails plane's generating rows
// that no live in-process run owns. Each write carries the observed epoch, so
// a generation started concurrently is never clobbered. Callers hold s.mu
// exclusively, which orders the sweep against Start and the live-claim map.
func (s *Store) failStalePlaybackRenditionGenerationsLocked(ctx context.Context, plane catalogPlane, now time.Time) (int, error) {
	type staleGeneration struct {
		id         PlaybackRenditionID
		generation int64
	}
	rows, err := plane.writer.QueryContext(ctx, `
		SELECT id, created_at_ms FROM playback_rendition WHERE status = ?
	`, PlaybackRenditionGenerating)
	if err != nil {
		return 0, err
	}
	var stale []staleGeneration
	for rows.Next() {
		var g staleGeneration
		if err := rows.Scan(&g.id, &g.generation); err != nil {
			_ = rows.Close()
			return 0, err
		}
		if live, ok := s.liveRenditionGenerations[g.id]; ok && live == g.generation {
			continue
		}
		stale = append(stale, g)
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	failed := 0
	for _, g := range stale {
		result, err := plane.writer.ExecContext(ctx, `
			UPDATE playback_rendition
			SET status = ?, size_bytes = 0, last_used_at_ms = ?
			WHERE id = ? AND status = ? AND created_at_ms = ?
		`, PlaybackRenditionFailed, timeToMillis(now.UTC()), g.id, PlaybackRenditionGenerating, g.generation)
		if err != nil {
			return failed, err
		}
		changed, err := result.RowsAffected()
		if err != nil {
			return failed, err
		}
		failed += int(changed)
	}
	if failed > 0 && s.logger != nil {
		s.logger.InfoContext(ctx, "failed playback rendition generations left generating by an earlier server process or a Seal",
			"count", failed, "encryptedLibrary", plane.encrypted)
	}
	return failed, nil
}

// ReadyPlaybackRenditionPaths returns the immutable generation directories
// referenced by ready rows in the shared catalog and every Unsealed Encrypted
// Library DB. Startup residue recovery uses this allowlist and never trusts
// unreferenced directory names.
func (s *Store) ReadyPlaybackRenditionPaths(ctx context.Context) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	var paths []string
	for _, plane := range s.playbackRenditionPlanesLocked() {
		planePaths, err := readyPlaybackRenditionPathsFrom(ctx, plane.reader)
		if err != nil {
			return nil, err
		}
		paths = append(paths, planePaths...)
	}
	return paths, nil
}

func readyPlaybackRenditionPathsFrom(ctx context.Context, reader *sql.DB) ([]string, error) {
	rows, err := reader.QueryContext(ctx, `SELECT path FROM playback_rendition WHERE status = ?`, PlaybackRenditionReady)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var paths []string
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return nil, err
		}
		paths = append(paths, path)
	}
	return paths, rows.Err()
}

func (s *Store) ReadyPlaybackRenditions(ctx context.Context, mediaID MediaID, filter LibraryFilter) ([]PlaybackRendition, error) {
	if mediaID == "" {
		return nil, errors.New("media ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	if _, err := s.visibleMediaSQL(ctx, mediaID, filter); err != nil {
		return nil, nil
	}
	plane, err := s.playbackRenditionPlaneForMediaLocked(ctx, mediaID)
	if err != nil {
		return nil, nil
	}
	rows, err := plane.reader.QueryContext(ctx, `
		SELECT id, media_id, content_fingerprint, kind, status, rung_id, codec,
		       height, bandwidth, path, size_bytes, created_at_ms, last_used_at_ms
		FROM playback_rendition
		WHERE media_id = ? AND status = ?
		ORDER BY height DESC, bandwidth DESC, id
	`, mediaID, PlaybackRenditionReady)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanPlaybackRenditions(rows)
}

func (s *Store) PlaybackRendition(ctx context.Context, id PlaybackRenditionID, filter LibraryFilter) (PlaybackRendition, error) {
	if id == "" {
		return PlaybackRendition{}, errors.New("playback rendition ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return PlaybackRendition{}, err
	}
	r, err := s.playbackRenditionSQL(ctx, id)
	if err != nil {
		return PlaybackRendition{}, err
	}
	if _, err := s.visibleMediaSQL(ctx, r.MediaID, filter); err != nil {
		return PlaybackRendition{}, err
	}
	return r, nil
}

func (s *Store) RecordPlaybackRenditionUse(ctx context.Context, id PlaybackRenditionID, now time.Time) error {
	if id == "" {
		return errors.New("playback rendition ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	plane, err := s.playbackRenditionPlaneLocked(ctx, id)
	if errors.Is(err, ErrPlaybackRenditionNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = plane.writer.ExecContext(ctx,
		`UPDATE playback_rendition SET last_used_at_ms = ? WHERE id = ?`,
		timeToMillis(now.UTC()), id,
	)
	return err
}

// PlaybackRenditionCacheStats is the cache-health snapshot ADR-0057 requires
// the Console to surface: how many ready precomputed-rendition cache objects
// exist and the total disk they occupy. It is derived purely from the cache
// rows (server-owned, disposable), never from user Library Versions.
type PlaybackRenditionCacheStats struct {
	Ready      int
	Generating int
	Failed     int
	Evicted    int
	ReadyBytes int64
}

// PlaybackRenditionCacheHealth reports the precomputed-rendition cache health
// across every Media (ADR-0057 §"cache health visibility") in the shared
// catalog and every Unsealed Encrypted Library DB: per-status counts
// plus the on-disk bytes the ready cache objects occupy, the input the
// disk-budget eviction governs. Cache objects are not Reveal-filtered because
// they are server-owned derivatives, not Library content — but the operator
// surface that calls this is Admin-Session gated.
func (s *Store) PlaybackRenditionCacheHealth(ctx context.Context) (PlaybackRenditionCacheStats, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return PlaybackRenditionCacheStats{}, err
	}
	var stats PlaybackRenditionCacheStats
	for _, plane := range s.playbackRenditionPlanesLocked() {
		if err := addPlaybackRenditionCacheStats(ctx, plane.reader, &stats); err != nil {
			return PlaybackRenditionCacheStats{}, err
		}
	}
	return stats, nil
}

func addPlaybackRenditionCacheStats(ctx context.Context, reader *sql.DB, stats *PlaybackRenditionCacheStats) error {
	rows, err := reader.QueryContext(ctx, `
		SELECT status, COUNT(*), COALESCE(SUM(size_bytes), 0)
		FROM playback_rendition
		GROUP BY status
	`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var status PlaybackRenditionStatus
		var count int
		var bytes int64
		if err := rows.Scan(&status, &count, &bytes); err != nil {
			return err
		}
		switch status {
		case PlaybackRenditionReady:
			stats.Ready += count
			stats.ReadyBytes += bytes
		case PlaybackRenditionGenerating:
			stats.Generating += count
		case PlaybackRenditionFailed:
			stats.Failed += count
		case PlaybackRenditionEvicted:
			stats.Evicted += count
		}
	}
	return rows.Err()
}

// EvictPlaybackRenditionsOverBudget evicts the least recently used ready
// renditions, across the shared catalog and every Unsealed Encrypted Library
// DB, until the ready bytes fit maxBytes. A row is reported only when its own
// plane accepted the eviction, so a row republished or failed meanwhile is never
// handed to the caller for deletion.
func (s *Store) EvictPlaybackRenditionsOverBudget(ctx context.Context, maxBytes int64, now time.Time) ([]PlaybackRendition, error) {
	if maxBytes < 0 {
		return nil, errors.New("playback rendition budget must be non-negative")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	type candidate struct {
		rendition PlaybackRendition
		writer    *sql.DB
	}
	var candidates []candidate
	var total int64
	for _, plane := range s.playbackRenditionPlanesLocked() {
		rows, err := plane.reader.QueryContext(ctx, `
			SELECT id, media_id, content_fingerprint, kind, status, rung_id, codec,
			       height, bandwidth, path, size_bytes, created_at_ms, last_used_at_ms
			FROM playback_rendition
			WHERE status = ?
		`, PlaybackRenditionReady)
		if err != nil {
			return nil, err
		}
		ready, err := scanPlaybackRenditions(rows)
		_ = rows.Close()
		if err != nil {
			return nil, err
		}
		for _, r := range ready {
			total += r.SizeBytes
			candidates = append(candidates, candidate{rendition: r, writer: plane.writer})
		}
	}
	if total <= maxBytes {
		return nil, nil
	}
	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i].rendition, candidates[j].rendition
		if !a.LastUsedAt.Equal(b.LastUsedAt) {
			return a.LastUsedAt.Before(b.LastUsedAt)
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.Before(b.CreatedAt)
		}
		return a.ID < b.ID
	})
	var evicted []PlaybackRendition
	for _, c := range candidates {
		if total <= maxBytes {
			break
		}
		r := c.rendition
		result, err := c.writer.ExecContext(ctx, `
			UPDATE playback_rendition SET status = ?, last_used_at_ms = ?
			WHERE id = ? AND status = ? AND created_at_ms = ?
		`, PlaybackRenditionEvicted, timeToMillis(now.UTC()), r.ID, PlaybackRenditionReady, timeToMillis(r.CreatedAt))
		if err != nil {
			return evicted, err
		}
		changed, err := result.RowsAffected()
		if err != nil {
			return evicted, err
		}
		if changed != 1 {
			continue
		}
		total -= r.SizeBytes
		r.Status = PlaybackRenditionEvicted
		r.LastUsedAt = now.UTC()
		evicted = append(evicted, r)
	}
	return evicted, nil
}

// playbackRenditionPlanesLocked lists every plane that can hold rendition rows:
// the shared catalog first, then each Unsealed registered Encrypted Library DB.
// A Sealed Library's rows are unreachable by construction.
func (s *Store) playbackRenditionPlanesLocked() []catalogPlane {
	planes := []catalogPlane{{writer: s.catalogW, reader: s.catalogR}}
	ids := make([]LibraryID, 0, len(s.encryptedDBs))
	for id, db := range s.encryptedDBs {
		if db != nil && db.state == "unsealed-registered" && db.reader != nil && db.writer != nil {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		db := s.encryptedDBs[id]
		planes = append(planes, catalogPlane{libraryID: id, encrypted: true, writer: db.writer, reader: db.reader})
	}
	return planes
}

// playbackRenditionPlaneForMediaLocked is the plane that owns mediaID's rows:
// an Encrypted Library's renditions live beside its Media in its own DB, so the
// Media, fingerprint and path join never reaches the shared catalog.
func (s *Store) playbackRenditionPlaneForMediaLocked(ctx context.Context, mediaID MediaID) (catalogPlane, error) {
	plane, err := s.catalogPlaneForMediaLocked(ctx, mediaID)
	if err != nil {
		return catalogPlane{}, errors.New("media not found")
	}
	return plane, nil
}

// playbackRenditionPlaneLocked finds the plane holding rendition id.
func (s *Store) playbackRenditionPlaneLocked(ctx context.Context, id PlaybackRenditionID) (catalogPlane, error) {
	for _, plane := range s.playbackRenditionPlanesLocked() {
		var one int
		err := plane.reader.QueryRowContext(ctx, `SELECT 1 FROM playback_rendition WHERE id = ?`, id).Scan(&one)
		if err == nil {
			return plane, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return catalogPlane{}, err
		}
	}
	return catalogPlane{}, ErrPlaybackRenditionNotFound
}

func (s *Store) playbackRenditionSQL(ctx context.Context, id PlaybackRenditionID) (PlaybackRendition, error) {
	plane, err := s.playbackRenditionPlaneLocked(ctx, id)
	if err != nil {
		return PlaybackRendition{}, err
	}
	row := plane.reader.QueryRowContext(ctx, `
		SELECT id, media_id, content_fingerprint, kind, status, rung_id, codec,
		       height, bandwidth, path, size_bytes, created_at_ms, last_used_at_ms
		FROM playback_rendition
		WHERE id = ?
	`, id)
	r, err := scanPlaybackRendition(row)
	if errors.Is(err, sql.ErrNoRows) {
		return PlaybackRendition{}, ErrPlaybackRenditionNotFound
	}
	return r, err
}

type playbackRenditionScanner interface {
	Scan(dest ...any) error
}

func scanPlaybackRendition(scanner playbackRenditionScanner) (PlaybackRendition, error) {
	var r PlaybackRendition
	var createdMS, lastUsedMS int64
	err := scanner.Scan(&r.ID, &r.MediaID, &r.ContentFingerprint, &r.Kind, &r.Status, &r.RungID, &r.Codec, &r.Height, &r.Bandwidth, &r.Path, &r.SizeBytes, &createdMS, &lastUsedMS)
	if err != nil {
		return PlaybackRendition{}, err
	}
	r.CreatedAt = millisToTime(createdMS)
	r.LastUsedAt = millisToTime(lastUsedMS)
	return r, nil
}

func scanPlaybackRenditions(rows *sql.Rows) ([]PlaybackRendition, error) {
	var out []PlaybackRendition
	for rows.Next() {
		r, err := scanPlaybackRendition(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
