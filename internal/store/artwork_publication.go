package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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
	Data        []byte
}

func artworkPublicationKey(id MediaID, slot string) string {
	return artworkPublicationPrefix + ArtworkCandidateID(id, slot, "")
}

func (s *Store) commitArtworkPublication(ctx context.Context, catalog *sql.Tx, intent artworkPublication, publish ArtworkPublisher) error {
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
	if err := catalog.Commit(); err != nil {
		return err
	}
	if err := events.Commit(); err != nil {
		return err
	}
	return s.finishArtworkPublicationLocked(context.WithoutCancel(ctx), key, publish)
}

// RecoverArtworkPublications rolls forward committed picks before serving
// artwork. Any unapplied catalog transaction left no intent and changed no files.
func (s *Store) RecoverArtworkPublications(ctx context.Context, withArtworkLock func(context.Context, MediaID, string, func() error) error, publish ArtworkPublisher) error {
	intents, err := s.pendingArtworkPublications(ctx)
	if err != nil {
		return err
	}
	for _, intent := range intents {
		if err := withArtworkLock(ctx, intent.MediaID, intent.Slot, func() error {
			s.mu.Lock()
			defer s.mu.Unlock()
			if err := s.guardLocked(); err != nil {
				return err
			}
			return s.finishArtworkPublicationLocked(ctx, artworkPublicationKey(intent.MediaID, intent.Slot), publish)
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) pendingArtworkPublications(ctx context.Context) ([]artworkPublication, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	rows, err := s.catalogR.QueryContext(ctx, `SELECT json_extract(value, '$.MediaID'), json_extract(value, '$.Slot')
		FROM server_config WHERE key GLOB ? ORDER BY key`, artworkPublicationPrefix+"*")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var pending []artworkPublication
	for rows.Next() {
		var intent artworkPublication
		if err := rows.Scan(&intent.MediaID, &intent.Slot); err != nil {
			return nil, err
		}
		pending = append(pending, intent)
	}
	return pending, rows.Err()
}

func (s *Store) finishArtworkPublicationLocked(ctx context.Context, key string, publish ArtworkPublisher) error {
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var raw string
	if err := tx.QueryRowContext(ctx, `SELECT value FROM server_config WHERE key = ?`, key).Scan(&raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	var intent artworkPublication
	if err := json.Unmarshal([]byte(raw), &intent); err != nil {
		return err
	}
	if err := appendActivitySQL(ctx, s.eventsW, intent.Activity); err != nil {
		return err
	}
	// Never publish an older pick on top of a reverted, erased, or newly
	// protected item, even if its ID was reused while the intent was pending.
	var current bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM media m JOIN media_insert_seq i ON i.media_id = m.id
		JOIN library l ON l.id = m.library_id
		JOIN artwork_candidate a ON a.media_id = m.id
		JOIN media_field_provenance p ON p.media_id = m.id
		WHERE m.id = ? AND i.seq = ? AND l.id = ? AND l.encrypted = 0
		  AND m.trashed_at_ms IS NULL AND l.trashed_at_ms IS NULL
		  AND a.id = ? AND a.applied = 1 AND p.field = ? AND p.source = ?
	)`, intent.MediaID, intent.MediaSeq, intent.Activity.LibraryID, intent.CandidateID,
		ArtworkLockField(intent.Slot), MutationSourceManual).Scan(&current); err != nil {
		return err
	}
	if current {
		if err := publish(intent.MediaID, intent.Slot, intent.Data); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM server_config WHERE key = ?`, key); err != nil {
		return err
	}
	return tx.Commit()
}
