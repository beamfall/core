package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const (
	SubscriptionStagePrefix        = ".ingest-"
	SubscriptionStageSeparator     = "--"
	SubscriptionStageSuffix        = ".staged"
	SubscriptionStagePartialSuffix = ".partial"
)

// SubscriptionStageOwner is the staging namespace of one Subscription.
func SubscriptionStageOwner(subscriptionID SubscriptionID) string {
	sum := sha256.Sum256([]byte(subscriptionID))
	return hex.EncodeToString(sum[:16])
}

// SubscriptionStageKey hashes the exact GUID bytes inside the Subscription's namespace.
func SubscriptionStageKey(subscriptionID SubscriptionID, guid string) string {
	sum := sha256.Sum256([]byte(guid))
	return SubscriptionStageOwner(subscriptionID) + "." + hex.EncodeToString(sum[:])
}

// SubscriptionStageName encodes the publication destination in the staging filename.
func SubscriptionStageName(key, targetBase, suffix string) string {
	return SubscriptionStagePrefix + key + SubscriptionStageSeparator + targetBase + suffix
}

// DiscardSubscriptionStaging removes every partial download and staged
// payload Subscription id owns in root. Both hold plaintext enclosure bytes. A
// root that is empty or missing has none, and artifacts other Subscriptions
// own stay put.
func DiscardSubscriptionStaging(root string, id SubscriptionID) error {
	if strings.TrimSpace(root) == "" {
		return nil
	}
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	owner := SubscriptionStagePrefix + SubscriptionStageOwner(id) + "."
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() || !ownedStageArtifact(name, owner) {
			continue
		}
		if err := os.Remove(filepath.Join(root, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// ownedStageArtifact reports whether name is a staging artifact whose key
// starts with owner (prefix, owner tag and dot) and carries a full GUID digest.
func ownedStageArtifact(name, owner string) bool {
	rest, ok := strings.CutPrefix(name, owner)
	if !ok {
		return false
	}
	if trimmed, partial := strings.CutSuffix(rest, SubscriptionStagePartialSuffix); partial {
		rest = trimmed
	} else if trimmed, staged := strings.CutSuffix(rest, SubscriptionStageSuffix); staged {
		rest = trimmed
	} else {
		return false
	}
	digest, base, found := strings.Cut(rest, SubscriptionStageSeparator)
	if !found || base == "" {
		return false
	}
	decoded, err := hex.DecodeString(digest)
	return err == nil && len(decoded) == sha256.Size && hex.EncodeToString(decoded) == digest
}

// discardEncryptedLibrarySubscriptionStagingLocked removes the plaintext feed
// staging of every Encrypted Library Subscription (CORE-3811): the rows such a
// Library left in catalog.db and the rows on each unsealed plane. Staging is
// written only while a Library is plaintext, so any that remains was written
// before the Library turned Encrypted or by a download that turned Encrypted
// part-way. libraryID limits catalog.db to one Library; "" means all. A
// Sealed plane's rows wait for its next unseal or sweep. Callers hold s.mu.
func (s *Store) discardEncryptedLibrarySubscriptionStagingLocked(ctx context.Context, libraryID LibraryID) error {
	rows, err := s.catalogR.QueryContext(ctx, `
		SELECT s.id, s.root FROM subscription s JOIN library l ON l.id = s.library_id
		WHERE l.encrypted = 1 AND (? = '' OR s.library_id = ?)
	`, libraryID, libraryID)
	if err != nil {
		return err
	}
	err = discardStagingRows(rows)
	for _, plane := range s.unsealedEncryptedPlanesLocked() {
		planeRows, queryErr := plane.reader.QueryContext(ctx, `SELECT id, root FROM subscription`)
		if queryErr != nil {
			err = errors.Join(err, queryErr)
			continue
		}
		err = errors.Join(err, discardStagingRows(planeRows))
	}
	return err
}

// discardStagingRows runs DiscardSubscriptionStaging for each (id, root) row
// and closes rows.
func discardStagingRows(rows *sql.Rows) error {
	type owned struct {
		id   SubscriptionID
		root string
	}
	var subscriptions []owned
	for rows.Next() {
		var row owned
		if err := rows.Scan(&row.id, &row.root); err != nil {
			return errors.Join(err, rows.Close())
		}
		subscriptions = append(subscriptions, row)
	}
	err := errors.Join(rows.Err(), rows.Close())
	for _, row := range subscriptions {
		err = errors.Join(err, DiscardSubscriptionStaging(row.root, row.id))
	}
	return err
}

// SweepEncryptedLibrarySubscriptionStaging repeats the discard
// SetLibraryBacking runs when a Library turns Encrypted, so staging an
// interrupted discard or a download that finished afterwards left behind does
// not stay on disk. The periodic maintenance sweep calls it.
func (s *Store) SweepEncryptedLibrarySubscriptionStaging(ctx context.Context) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	return s.discardEncryptedLibrarySubscriptionStagingLocked(ctx, "")
}

// bindStagedSubscriptionEntryTx handles a scan after the publish link survived
// a rolled-back transaction. The acknowledged stage must share the visible
// inode before the scan can record a binding.
func bindStagedSubscriptionEntryTx(ctx context.Context, tx *sql.Tx, libraryID LibraryID, path string) (MediaID, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT s.id, s.root, se.guid, se.media_id
		FROM subscription s
		JOIN subscription_seen_entry r ON r.subscription_id = s.id
		JOIN subscription_entry se ON se.subscription_id = r.subscription_id AND se.guid = r.guid
		JOIN media m ON m.id = se.media_id
		WHERE s.library_id = ? AND m.library_id = ? AND m.trashed_at_ms IS NULL
		  AND r.path = '' AND r.seen_at_ms > 0 AND se.download_state = 'queued' AND se.download_path = ''
		  AND NOT EXISTS (SELECT 1 FROM media_file f
		    WHERE f.media_id = se.media_id AND f.missing_at_ms IS NULL AND f.provisional = 0)
	`, libraryID, libraryID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	dir, base := filepath.Dir(path), filepath.Base(path)
	var visible os.FileInfo
	for rows.Next() {
		var id SubscriptionID
		var root, guid string
		var mediaID MediaID
		if err := rows.Scan(&id, &root, &guid, &mediaID); err != nil {
			return "", err
		}
		// Compare directories by identity, not spelling: a case-insensitive
		// volume reaches one directory under several names.
		if !sameDirectory(root, dir) {
			continue
		}
		if visible == nil {
			visible, err = os.Lstat(path)
			if err != nil || !visible.Mode().IsRegular() {
				return "", nil
			}
		}
		stage := filepath.Join(dir, SubscriptionStageName(SubscriptionStageKey(id, guid), base, SubscriptionStageSuffix))
		if info, err := os.Lstat(stage); err != nil || !os.SameFile(visible, info) {
			continue
		}
		if err := rows.Close(); err != nil {
			return "", err
		}
		_, err := tx.ExecContext(ctx, `
			UPDATE subscription_entry SET download_path = ? WHERE subscription_id = ? AND guid = ?
		`, path, id, guid)
		return mediaID, err
	}
	return "", rows.Err()
}

func sameDirectory(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ai, err := os.Stat(a)
	if err != nil {
		return false
	}
	bi, err := os.Stat(b)
	return err == nil && os.SameFile(ai, bi)
}
