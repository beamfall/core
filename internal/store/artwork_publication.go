package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const artworkPublicationPrefix = "artwork.publication:"

// ArtworkPublisher installs normalized slot bytes with the artwork directory
// lock held. It must be safe to retry after interruption and must not call the Store.
type ArtworkPublisher func(MediaID, string, []byte) error

type artworkPublication struct {
	MediaID     MediaID
	Slot        string
	CandidateID string
	MediaSeq    int64
	Activity    ActivityEntry
}

func artworkPublicationKey(id MediaID, slot string) string {
	return artworkPublicationPrefix + ArtworkCandidateID(id, slot, "")
}

func (s *Store) commitArtworkPublication(ctx context.Context, catalog *sql.Tx, intent artworkPublication, staged []byte, publish ArtworkPublisher) error {
	if err := catalog.QueryRowContext(ctx, `SELECT seq FROM media_insert_seq WHERE media_id = ?`, intent.MediaID).Scan(&intent.MediaSeq); err != nil {
		return err
	}
	data, err := json.Marshal(intent)
	if err != nil {
		return err
	}
	key := artworkPublicationKey(intent.MediaID, intent.Slot)
	if _, err := catalog.ExecContext(ctx, `INSERT INTO server_config(key, value, updated_at_ms) VALUES (?, ?, ?)`,
		key, string(data), timeToMillis(intent.Activity.OccurredAt)); err != nil {
		return err
	}

	// Check the audit insert before committing the catalog. Neither the audit
	// nor the files become visible before the pin and its recovery record.
	events, err := s.eventsW.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer events.Rollback()
	if err := appendActivitySQL(ctx, events, intent.Activity); err != nil {
		return err
	}
	if err := s.stageArtworkPublication(intent, staged); err != nil {
		return err
	}
	if err := catalog.Commit(); err != nil {
		return err
	}
	if err := events.Commit(); err != nil {
		return err
	}
	return s.finishArtworkPublicationLocked(context.WithoutCancel(ctx), key, publish)
}

// RecoverArtworkPublications rolls forward committed picks before serving
// artwork. Failed slots stay unavailable and can be retried independently.
func (s *Store) RecoverArtworkPublications(ctx context.Context, withArtworkLock func(context.Context, MediaID, string, func() error) error, publish ArtworkPublisher) error {
	keys, err := s.pendingArtworkPublicationKeys(ctx)
	if err != nil {
		return err
	}
	for _, key := range keys {
		if err := s.recoverArtworkPublication(ctx, key, withArtworkLock, publish); err != nil {
			s.logger.WarnContext(ctx, "artwork publication recovery failed", "publication", key, "error", err)
		}
	}
	return nil
}

func (s *Store) recoverArtworkPublication(ctx context.Context, key string, withArtworkLock func(context.Context, MediaID, string, func() error) error, publish ArtworkPublisher) error {
	var id MediaID
	var slot string
	err := s.catalogR.QueryRowContext(ctx, `SELECT json_extract(value, '$.MediaID'), json_extract(value, '$.Slot')
		FROM server_config WHERE key = ?`, key).Scan(&id, &slot)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if artworkPublicationKey(id, slot) != key {
		return errors.New("invalid artwork publication identity")
	}
	return withArtworkLock(ctx, id, slot, func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if err := s.guardLocked(); err != nil {
			return err
		}
		return s.finishArtworkPublicationLocked(ctx, key, publish)
	})
}

func (s *Store) pendingArtworkPublicationKeys(ctx context.Context) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	rows, err := s.catalogR.QueryContext(ctx, `SELECT key FROM server_config WHERE key GLOB ? ORDER BY key`, artworkPublicationPrefix+"*")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var pending []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		pending = append(pending, key)
	}
	return pending, rows.Err()
}

// ArtworkPublicationPending hides slot bytes until the committed pin has
// finished replacing its image and derivatives. A read failure hides the slot.
func (s *Store) ArtworkPublicationPending(ctx context.Context, id MediaID, slot string) bool {
	var pending bool
	err := s.catalogR.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM server_config WHERE key = ?)`,
		artworkPublicationKey(id, slot)).Scan(&pending)
	return err != nil || pending
}

func (s *Store) finishArtworkPublicationLocked(ctx context.Context, key string, publish ArtworkPublisher) error {
	var raw string
	if err := s.catalogR.QueryRowContext(ctx, `SELECT value FROM server_config WHERE key = ?`, key).Scan(&raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	var record struct {
		artworkPublication
		// Older journals stored the normalized image inline.
		Data []byte
	}
	if err := json.Unmarshal([]byte(raw), &record); err != nil {
		return err
	}
	intent := record.artworkPublication
	// Trash preserves the identity of the pick. Finish it while the slot is
	// hidden so restoring the Media or Library exposes the committed image.
	var encrypted bool
	err := s.catalogR.QueryRowContext(ctx, `
		SELECT l.encrypted FROM media m JOIN media_insert_seq i ON i.media_id = m.id
		JOIN library l ON l.id = m.library_id
		JOIN artwork_candidate a ON a.media_id = m.id
		WHERE m.id = ? AND i.seq = ? AND l.id = ? AND a.id = ? AND a.applied = 1
	`, intent.MediaID, intent.MediaSeq, intent.Activity.LibraryID, intent.CandidateID).Scan(&encrypted)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	current := err == nil
	if len(record.Data) != 0 {
		if current && !encrypted {
			if err := s.stageArtworkPublication(intent, record.Data); err != nil {
				return err
			}
		}
		if err := s.scrubLegacyArtworkPayloadsLocked(ctx, key, intent.Activity.LibraryID); err != nil {
			return err
		}
	}
	if err := appendActivitySQL(ctx, s.eventsW, intent.Activity); err != nil {
		return err
	}
	// A flagged Library can still cancel provisioning. Keep suppressing the
	// old image while its Media and pending pick remain on the shared plane.
	if encrypted {
		return nil
	}
	if current {
		// #nosec G304 -- the path uses hashes of server-owned identifiers.
		data, err := os.ReadFile(s.artworkPublicationPath(intent))
		if err != nil {
			return err
		}
		if err := publish(intent.MediaID, intent.Slot, data); err != nil {
			return err
		}
	}
	if _, err := s.catalogW.ExecContext(ctx, `DELETE FROM server_config WHERE key = ?`, key); err != nil {
		return err
	}
	if err := os.Remove(s.artworkPublicationPath(intent)); err != nil && !errors.Is(err, os.ErrNotExist) {
		s.logger.WarnContext(ctx, "remove staged artwork publication", "publication", key, "error", err)
	}
	return nil
}

func (s *Store) artworkPublicationDir(id LibraryID) string {
	return filepath.Join(s.dataDir, "artwork-publications", ArtworkCandidateID(MediaID(id), "", ""))
}

func (s *Store) artworkPublicationPath(intent artworkPublication) string {
	name := strings.TrimPrefix(artworkPublicationKey(intent.MediaID, intent.Slot), artworkPublicationPrefix)
	return filepath.Join(s.artworkPublicationDir(intent.Activity.LibraryID), name)
}

func (s *Store) stageArtworkPublication(intent artworkPublication, staged []byte) error {
	dir := s.artworkPublicationDir(intent.Activity.LibraryID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := writeFileSync0600(s.artworkPublicationPath(intent), staged); err != nil {
		return err
	}
	return errors.Join(syncDir(dir), syncDir(filepath.Dir(dir)), syncDir(s.dataDir))
}

// clearPlaintextArtworkPublicationsLocked discards staged derivatives before a
// Library enters the protected plane. Its intents still suppress affected slots
// if the transition fails. Successful transitions let recovery retire them.
func (s *Store) clearPlaintextArtworkPublicationsLocked(ctx context.Context, libraryID LibraryID) error {
	if err := s.scrubLegacyArtworkPayloadsLocked(ctx, artworkPublicationPrefix+"*", libraryID); err != nil {
		return err
	}
	dir := s.artworkPublicationDir(libraryID)
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := syncDir(filepath.Dir(dir)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (s *Store) scrubLegacyArtworkPayloadsLocked(ctx context.Context, keyPattern string, libraryID LibraryID) error {
	// Older journals put the image directly in the catalog. Strip those bytes
	// with secure_delete and drain the WAL before clearing the stage directory.
	const legacy = `key GLOB ? AND CASE WHEN json_valid(value) THEN
		json_extract(value, '$.Activity.LibraryID') = ? AND json_type(value, '$.Data') = 'text' END`
	var pending bool
	if err := s.catalogW.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM server_config WHERE `+legacy+`)`,
		keyPattern, libraryID).Scan(&pending); err != nil {
		return err
	}
	if pending {
		err := s.runEvacuationDeletesLocked(ctx, []evacuationPlan{{deleteRows: func(ctx context.Context, tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE server_config SET value = json_remove(value, '$.Data') WHERE `+legacy,
				keyPattern, libraryID)
			return err
		}}})
		if err != nil {
			return err
		}
	}
	// Also drain an interrupted cleanup whose SQL update already committed.
	var busy, frames, checkpointed int
	if err := s.catalogW.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &frames, &checkpointed); err != nil {
		return err
	}
	if busy != 0 {
		return fmt.Errorf("checkpoint shared catalog before artwork cleanup: %d of %d WAL frames", checkpointed, frames)
	}
	return nil
}
