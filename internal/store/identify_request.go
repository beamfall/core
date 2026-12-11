package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// ErrIdentifyRequestEncrypted reports that a Media item belongs to an
// Encrypted Library, whose identification requests are not kept in the shared
// catalog: the caller identifies it inline instead (CORE-1205).
var ErrIdentifyRequestEncrypted = errors.New("store: identification requests are not kept for an Encrypted Library")

// IdentifyRequest is one Media item a scan left for its Library's identify job
// (CORE-1205): the plugin that parsed it, the file's content fingerprint and
// the parse, as JSON, exactly as the scan would have passed them to the
// identification pipeline. Seq orders requests oldest first; recording the
// same Media again replaces its row with a new Seq.
type IdentifyRequest struct {
	Seq         int64
	MediaID     MediaID
	PluginID    string
	Fingerprint string
	Parsed      json.RawMessage
}

// QueueIdentifyRequest records req, replacing any earlier request for the
// same Media. A Media of an Encrypted Library is refused with
// ErrIdentifyRequestEncrypted.
func (s *Store) QueueIdentifyRequest(ctx context.Context, req IdentifyRequest, now time.Time) error {
	if req.MediaID == "" {
		return errors.New("media ID is required")
	}
	if req.PluginID == "" {
		return errors.New("plugin ID is required")
	}
	if !json.Valid(req.Parsed) {
		return errors.New("parsed media must be JSON")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, req.MediaID)
	if err != nil {
		return err
	}
	if plane.encrypted {
		return ErrIdentifyRequestEncrypted
	}
	_, err = plane.writer.ExecContext(ctx, `
		INSERT OR REPLACE INTO identify_request(media_id, plugin_id, fingerprint, parsed, queued_at_ms)
		VALUES (?, ?, ?, ?, ?)
	`, req.MediaID, req.PluginID, req.Fingerprint, string(req.Parsed), timeToMillis(now.UTC()))
	return err
}

// IdentifyRequests lists up to limit of a Library's pending identification
// requests for live Media, oldest first.
func (s *Store) IdentifyRequests(ctx context.Context, libraryID LibraryID, limit int) ([]IdentifyRequest, error) {
	if libraryID == "" {
		return nil, errors.New("library ID is required")
	}
	if limit <= 0 {
		return nil, errors.New("limit must be positive")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	rows, err := s.catalogR.QueryContext(ctx, `
		SELECT r.seq, r.media_id, r.plugin_id, r.fingerprint, r.parsed
		FROM identify_request r JOIN media m ON m.id = r.media_id
		WHERE m.library_id = ? AND m.trashed_at_ms IS NULL
		ORDER BY r.seq
		LIMIT ?
	`, libraryID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	requests := make([]IdentifyRequest, 0, limit)
	for rows.Next() {
		var req IdentifyRequest
		var parsed string
		if err := rows.Scan(&req.Seq, &req.MediaID, &req.PluginID, &req.Fingerprint, &parsed); err != nil {
			return nil, err
		}
		req.Parsed = json.RawMessage(parsed)
		requests = append(requests, req)
	}
	return requests, rows.Err()
}

// CountIdentifyRequests counts a Library's pending identification requests
// for live Media.
func (s *Store) CountIdentifyRequests(ctx context.Context, libraryID LibraryID) (int, error) {
	if libraryID == "" {
		return 0, errors.New("library ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return 0, err
	}
	var count int
	err := s.catalogR.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM identify_request r JOIN media m ON m.id = r.media_id
		WHERE m.library_id = ? AND m.trashed_at_ms IS NULL
	`, libraryID).Scan(&count)
	return count, err
}

// DeleteIdentifyRequest removes the request the identify job finished. It
// matches seq too, so a request the scan recorded again while the job worked
// on the older one stays for the next pass.
func (s *Store) DeleteIdentifyRequest(ctx context.Context, mediaID MediaID, seq int64) error {
	if mediaID == "" {
		return errors.New("media ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	_, err := s.catalogW.ExecContext(ctx,
		"DELETE FROM identify_request WHERE media_id = ? AND seq = ?", mediaID, seq)
	return err
}
