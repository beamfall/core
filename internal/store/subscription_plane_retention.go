package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// planeRetentionEligible is the Library-eligibility condition on an Encrypted
// Library's plane: the plane holds only its own Library, and the caller checks
// that Library is live in catalog.db before querying it.
const planeRetentionEligible = `1 = 1`

// applyPlaneSubscriptionRetention applies each unsealed Encrypted Library's
// Subscription retention on its own plane (CORE-3811). Recoverable trash is a
// shared-plane feature, so a download that retention removes is retired: its
// file row is marked missing and its ciphertext object deleted. The entry's
// Media stays file-less and its receipt stays seen, so it is not fetched again.
func (s *Store) applyPlaneSubscriptionRetention(ctx context.Context, now time.Time) (int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return 0, err
	}
	retired := 0
	for _, plane := range s.unsealedEncryptedPlanesLocked() {
		var live int
		if err := s.catalogR.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM library WHERE id = ? AND trashed_at_ms IS NULL
		`, plane.libraryID).Scan(&live); err != nil {
			return retired, err
		}
		if live == 0 {
			continue
		}
		candidates, err := subscriptionRetentionCandidatesSQL(ctx, plane.reader, planeRetentionEligible)
		if err != nil {
			return retired, err
		}
		for _, id := range candidates {
			ok, err := s.retirePlaneSubscriptionDownloadLocked(ctx, plane, id, now)
			if err != nil {
				return retired, err
			}
			if ok {
				retired++
			}
		}
	}
	return retired, nil
}

// retirePlaneSubscriptionDownloadLocked retires the downloaded ciphertext of
// one Media when retention still permits it. Only objects under the Library's
// subscription directory are touched. Callers hold s.mu.
func (s *Store) retirePlaneSubscriptionDownloadLocked(ctx context.Context, plane catalogPlane, id MediaID, now time.Time) (bool, error) {
	if _, ok, err := subscriptionRetentionPermits(ctx, plane.reader, s.eventsR, id, planeRetentionEligible); err != nil || !ok {
		return false, err
	}
	dir := filepath.Join(s.dataDir, "subscriptions", safeLibraryPathComponent(plane.libraryID)) + string(filepath.Separator)
	tx, err := plane.writer.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT id, path FROM media_file WHERE media_id = ? AND missing_at_ms IS NULL`, id)
	if err != nil {
		return false, err
	}
	var fileIDs, paths []string
	for rows.Next() {
		var fileID, path string
		if err := rows.Scan(&fileID, &path); err != nil {
			_ = rows.Close()
			return false, err
		}
		if strings.HasPrefix(path, dir) {
			fileIDs, paths = append(fileIDs, fileID), append(paths, path)
		}
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}
	if len(fileIDs) == 0 {
		return false, nil
	}
	for _, fileID := range fileIDs {
		if _, err := tx.ExecContext(ctx, `UPDATE media_file SET missing_at_ms = ? WHERE id = ?`, now.UnixMilli(), fileID); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	// Each downloaded entry has its own object, so nothing else refers to it.
	for _, path := range paths {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return true, err
		}
	}
	return true, nil
}
