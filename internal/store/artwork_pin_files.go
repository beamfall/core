package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	artworkPinAuditPrefix = "artwork.pin-audit:"
	artworkUndoFile       = ".manual-artwork-undo"
	// ArtworkStagingPrefix identifies private staging owned by one Media.
	ArtworkStagingPrefix = ".manual-artwork-stage-"
)

// ArtworkFileOperation identifies the shared catalog commit and the Media
// incarnation that owns its file changes.
type ArtworkFileOperation struct {
	ID              string
	MediaSequence   int64
	Slot            string
	CandidateID     string
	PriorAppliedIDs []string
}

// ArtworkFileApply installs the slot files after persisting the undo.
type ArtworkFileApply func(ArtworkFileOperation) (ArtworkFileSettle, error)

// ArtworkFileSettle retires the journal after a commit or restores its files
// after a rollback.
type ArtworkFileSettle func(committed bool) error

type artworkUndo struct {
	Operation ArtworkFileOperation
	Files     []artworkUndoFileEntry
}

type artworkUndoFileEntry struct {
	Name    string
	Data    []byte
	ModTime time.Time
}

// ArtworkUndoPending prevents other slot writers from overtaking a failed
// rollback. A successful pin retires the journal before releasing its lock.
func ArtworkUndoPending(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, artworkUndoFile))
	return !errors.Is(err, os.ErrNotExist)
}

// PrepareArtworkFileUndo persists the original slot files before publication.
// The artwork directory writer must be held until the journal is settled.
func PrepareArtworkFileUndo(dir string, operation ArtworkFileOperation, paths []string) (ArtworkFileSettle, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	journal := artworkUndo{Operation: operation}
	for _, path := range paths {
		file := artworkUndoFileEntry{Name: filepath.Base(path)}
		info, err := root.Lstat(file.Name)
		switch {
		case errors.Is(err, os.ErrNotExist):
		case err != nil:
			return nil, err
		case !info.Mode().IsRegular():
			return nil, &os.PathError{Op: "snapshot artwork", Path: path, Err: os.ErrInvalid}
		default:
			file.ModTime = info.ModTime()
			file.Data, err = root.ReadFile(file.Name)
			if err != nil {
				return nil, err
			}
		}
		journal.Files = append(journal.Files, file)
	}
	data, err := json.Marshal(journal)
	if err != nil {
		return nil, err
	}
	if err := replaceArtworkUndoFile(dir, artworkUndoFile, data, time.Time{}); err != nil {
		return nil, err
	}
	parent := filepath.Dir(dir)
	if err := errors.Join(syncDir(dir), syncDir(parent), syncDir(filepath.Dir(parent))); err != nil {
		return nil, err
	}
	return func(committed bool) error { return settleArtworkFiles(dir, journal, committed) }, nil
}

// replaceArtworkUndoFile syncs the bytes and original mtime before rename.
// The owner directory entry is synced by the caller before retiring recovery.
func replaceArtworkUndoFile(dir, name string, data []byte, mtime time.Time) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	f, err := os.CreateTemp(dir, ArtworkStagingPrefix)
	if err != nil {
		return err
	}
	tmp := filepath.Base(f.Name())
	defer root.Remove(tmp)
	defer f.Close()
	if _, err := f.Write(data); err != nil {
		return err
	}
	if !mtime.IsZero() {
		if err := os.Chtimes(f.Name(), mtime, mtime); err != nil {
			return err
		}
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return root.Rename(tmp, name)
}

func settleArtworkFiles(dir string, journal artworkUndo, committed bool) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if !committed {
		for _, file := range journal.Files {
			if !filepath.IsLocal(file.Name) || filepath.Base(file.Name) != file.Name || strings.HasPrefix(file.Name, ".") {
				return errors.New("invalid artwork undo filename")
			}
			if file.Data == nil {
				if err := root.Remove(file.Name); err != nil && !errors.Is(err, os.ErrNotExist) {
					return err
				}
			} else if err := replaceArtworkUndoFile(dir, file.Name, file.Data, file.ModTime); err != nil {
				return err
			}
		}
	}
	// Persist restored names before unlinking the only recovery copy.
	if err := syncDir(dir); err != nil {
		return err
	}
	if err := root.Remove(artworkUndoFile); err != nil {
		return err
	}
	return syncDir(dir)
}

func saveArtworkPinAudit(ctx context.Context, tx *sql.Tx, key string, activity ActivityEntry) error {
	data, err := json.Marshal(activity)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO server_config(key, value, updated_at_ms) VALUES (?, ?, ?)`,
		key, string(data), timeToMillis(activity.OccurredAt))
	return err
}

// recoverManualArtwork runs before serving or seeding artwork. An outbox
// record proves the catalog committed, even for a re-pin of the same candidate.
func (s *Store) recoverManualArtwork(ctx context.Context) error {
	root := filepath.Join(s.dataDir, "artwork")
	owners, err := os.ReadDir(root)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, owner := range owners {
		if !owner.IsDir() {
			continue
		}
		if err := s.recoverManualArtworkOwner(ctx, filepath.Join(root, owner.Name()), MediaID(owner.Name())); err != nil {
			return err
		}
	}
	rows, err := s.catalogW.QueryContext(ctx, `SELECT value FROM server_config WHERE key GLOB 'artwork.pin-audit:*'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		var activity ActivityEntry
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(raw), &activity); err != nil {
			return err
		}
		if err := appendActivitySQL(ctx, s.eventsW, activity); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = s.catalogW.ExecContext(ctx, `DELETE FROM server_config WHERE key GLOB 'artwork.pin-audit:*'`)
	return err
}

func (s *Store) recoverManualArtworkOwner(ctx context.Context, dir string, id MediaID) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ArtworkStagingPrefix) {
			if err := os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil {
				return err
			}
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, artworkUndoFile)) // #nosec G304 -- fixed file in the server-owned artwork directory.
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var journal artworkUndo
	if err := json.Unmarshal(data, &journal); err != nil {
		return err
	}
	var current, committed bool
	err = s.catalogW.QueryRowContext(ctx, `SELECT
		EXISTS(SELECT 1 FROM media_insert_seq i JOIN media m ON i.media_id = m.id
			JOIN library l ON l.id = m.library_id WHERE i.media_id = ? AND i.seq = ? AND l.encrypted = 0),
		EXISTS(SELECT 1 FROM server_config WHERE key = ?)`,
		id, journal.Operation.MediaSequence, artworkPinAuditPrefix+journal.Operation.ID).Scan(&current, &committed)
	if err != nil {
		return err
	}
	if !current {
		// The Media was purged, replaced, or moved behind encryption. An
		// unfinished plaintext directory cannot belong to that incarnation.
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
		return syncDir(filepath.Dir(dir))
	}
	want := journal.Operation.PriorAppliedIDs
	if committed {
		want = []string{journal.Operation.CandidateID}
	}
	applied, err := appliedArtworkCandidateIDs(ctx, s.catalogW, id, journal.Operation.Slot)
	if err != nil {
		return err
	}
	if !slices.Equal(applied, want) {
		// A later revert or selection superseded the journal while its
		// filesystem writer was blocked. Evict instead of replaying it.
		if err := removeDiscardedArtworkSlot(s.dataDir, id, journal.Operation.Slot); err != nil {
			return err
		}
		committed = true
	}
	return settleArtworkFiles(dir, journal, committed)
}

func (s *Store) stageManualArtwork(ctx context.Context, apply ArtworkCandidateApply, write func() error) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return 0, err
	}
	catalog, closeWrite, err := beginCatalogPolicyTx(ctx, s.catalogW)
	if err != nil {
		return 0, err
	}
	defer closeWrite()
	filter := LibraryFilter{AllLibraries: true}
	if apply.Filter != nil {
		filter, err = s.liveLibraryWriteFilter(ctx, catalog, *apply.Filter)
		if err != nil {
			return 0, err
		}
	}
	if _, err := visibleSharedMediaForWriteTx(ctx, catalog, apply.MediaID, filter); err != nil {
		return 0, err
	}
	var sequence int64
	if err := catalog.QueryRowContext(ctx, `SELECT seq FROM media_insert_seq WHERE media_id = ?`, apply.MediaID).Scan(&sequence); err != nil {
		return 0, err
	}
	return sequence, write()
}

func removeDiscardedArtworkSlot(dataDir string, id MediaID, slot string) error {
	if !filepath.IsLocal(string(id)) || filepath.Base(string(id)) != string(id) ||
		!filepath.IsLocal(slot) || filepath.Base(slot) != slot || strings.Contains(slot, ".") {
		return errors.New("invalid discarded artwork slot identity")
	}
	dir := filepath.Join(dataDir, "artwork", string(id))
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		// Keep sidecar locks so ordinary re-import can restore curated artwork.
		if strings.HasPrefix(entry.Name(), slot+".") && !strings.HasSuffix(entry.Name(), ".lock") {
			if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil {
				return fmt.Errorf("evict discarded artwork: %w", err)
			}
		}
	}
	return syncDir(dir)
}

// Earlier builds left discarded intents as a read mask after deleting their
// staged payload. Evict the masked bytes before removing the mask. Refuse
// other legacy forms before migrations could back up inline plaintext.
func (s *Store) retireDiscardedArtworkPublications(ctx context.Context) error {
	var hasConfig bool
	if err := s.catalogW.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM sqlite_schema WHERE type = 'table' AND name = 'server_config'
	)`).Scan(&hasConfig); err != nil || !hasConfig {
		return err
	}
	rows, err := s.catalogW.QueryContext(ctx, `SELECT key, value FROM server_config
		WHERE key GLOB 'artwork.publication:*' OR key GLOB 'artwork.scrub:*'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type discardedPublication struct {
		key       string
		MediaID   MediaID
		Slot      string
		Discarded bool
		Data      json.RawMessage
		Activity  ActivityEntry
	}
	var discarded []discardedPublication
	for rows.Next() {
		var record discardedPublication
		var raw string
		if err := rows.Scan(&record.key, &raw); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(raw), &record); err != nil || !record.Discarded ||
			(len(record.Data) != 0 && string(record.Data) != "null") ||
			record.Activity.OperationID == "" || record.Activity.Action != ActivityArtworkPin ||
			record.key != "artwork.publication:"+ArtworkCandidateID(record.MediaID, record.Slot, "") {
			return errors.New("catalog contains unfinished artwork from a development build")
		}
		discarded = append(discarded, record)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, record := range discarded {
		if err := removeDiscardedArtworkSlot(s.dataDir, record.MediaID, record.Slot); err != nil {
			return err
		}
		if err := appendActivitySQL(ctx, s.eventsW, record.Activity); err != nil {
			return err
		}
		if _, err := s.catalogW.ExecContext(ctx, `DELETE FROM server_config WHERE key = ?`, record.key); err != nil {
			return err
		}
	}
	return nil
}
