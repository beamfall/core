package store

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/beamfall/core/internal/serverrole"
)

// OriginBinding is the permanent owner of a rootless library. A disconnected
// node never releases its library to another machine.
func (s *Store) OriginBinding(ctx context.Context, library LibraryID) (string, string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return "", "", err
	}
	var node, pin string
	err := s.catalogR.QueryRowContext(ctx, "SELECT node_id,node_pin FROM origin_library WHERE library_id=?", library).Scan(&node, &pin)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	return node, pin, err
}

func (s *Store) BindOrigin(ctx context.Context, library LibraryID, node, pin string) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	result, err := s.catalogW.ExecContext(ctx, `
 INSERT INTO origin_library(library_id,node_id,node_pin)
 SELECT id,?,? FROM library WHERE id=? AND encrypted=0 AND trashed_at_ms IS NULL
 AND NOT EXISTS (SELECT 1 FROM library_roots WHERE library_id=?)
 AND NOT EXISTS (SELECT 1 FROM media WHERE library_id=?)`, node, pin, library, library, library)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil || n != 1 {
		return errors.New("origin requires an empty rootless library")
	}
	return nil
}

// PublishOrigin reconciles a complete index in one catalog transaction.
// Disconnection alone is never interpreted as an empty index.
func (s *Store) PublishOrigin(ctx context.Context, id LibraryID, node, build string, items []ImportMediaFile) error {
	if err := s.guardAuthority(serverrole.FaceCatalogRow); err != nil {
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, id)
	if err != nil {
		return err
	}
	if plane.encrypted {
		return errors.New("unsupported origin library")
	}
	tx, err := plane.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var one int
	if err = tx.QueryRowContext(ctx, `SELECT 1 FROM origin_library o JOIN library l ON l.id=o.library_id JOIN nodehost_node n ON n.id=o.node_id WHERE o.library_id=? AND o.node_id=? AND n.state='active' AND json_extract(CAST(n.document_json AS TEXT),'$.BuildID')=? AND l.trashed_at_ms IS NULL AND NOT EXISTS(SELECT 1 FROM library_roots WHERE library_id=l.id)`, id, node, build).Scan(&one); err != nil {
		return err
	}
	now := time.Now().UTC()
	rows, err := tx.QueryContext(ctx, `UPDATE media_file SET missing_at_ms=? WHERE path GLOB 'origin://*' AND media_id IN (SELECT id FROM media WHERE library_id=?) AND missing_at_ms IS NULL RETURNING media_id`, timeToMillis(now), id)
	if err != nil {
		return err
	}
	removed := make(map[MediaID]bool)
	for rows.Next() {
		var mid MediaID
		if err := rows.Scan(&mid); err != nil {
			_ = rows.Close()
			return err
		}
		removed[mid] = true
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	type change struct {
		id        MediaID
		created   bool
		displaced []MediaID
	}
	changes := make([]change, 0, len(items))
	for _, item := range items {
		if item.LibraryID != id || validateImportMediaFile(item) != nil {
			return errors.New("invalid origin library")
		}
		media, _, created, displaced, err := s.importMediaFileTx(ctx, plane, tx, item, now, 0, 0)
		if err != nil {
			return err
		}
		delete(removed, media.ID)
		for _, mid := range displaced {
			delete(removed, mid)
		}
		changes = append(changes, change{media.ID, created, displaced})
	}
	for mid := range removed {
		var visible bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM media_file WHERE media_id=? AND missing_at_ms IS NULL)", mid).Scan(&visible); err != nil {
			return err
		}
		if visible {
			delete(removed, mid)
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	// A peer disconnect after commit must not cancel catalog notifications.
	// As in emitImportLocked, the separate events DB is best effort. A failed
	// push is reconciled by reading the catalog, never by rolling back the import.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	for mid := range removed {
		if err := s.appendMediaEventLocked(ctx, MediaEventDeleted, mid, mediaDeletedPayload(id), now); err != nil {
			slog.Warn("media outbox event append failed", "kind", MediaEventDeleted, "media", mid, "error", err)
		}
	}
	for _, c := range changes {
		s.emitImportLocked(ctx, id, c.id, c.created, c.displaced, now)
	}
	return nil
}
