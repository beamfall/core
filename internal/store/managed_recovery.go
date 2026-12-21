package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const managedRestoreSuffix = ".restore-pending"

var errManagedReference = errors.New("invalid managed ingest reference")

// A library can change custody after ingest. Inspect every restored encrypted
// plane and recognize the reserved content-addressed layout, never the old mount.
func (s *Store) rebindManagedIngest(ctx context.Context, id LibraryID, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Copy sidecars reference the old path without ON UPDATE CASCADE.
	if _, err = tx.ExecContext(ctx, "PRAGMA defer_foreign_keys = ON"); err != nil {
		return err
	}
	for _, copyPath := range []bool{false, true} {
		if err = s.resolveManagedRows(ctx, id, tx, copyPath); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) resolveManagedRows(ctx context.Context, id LibraryID, tx *sql.Tx, copyPath bool) error {
	// Include trashed items and every companion. A bounded keyset scan avoids
	// updating a table under an active SQLite cursor. Path changes preserve rowid.
	const primary = `SELECT rowid,path,content_fingerprint FROM media_file WHERE rowid>? ORDER BY rowid LIMIT 512`
	const copies = `SELECT rowid,path,content_fingerprint FROM media_file_copy WHERE rowid>? ORDER BY rowid LIMIT 512`
	query := primary
	if copyPath {
		query = copies
	}
	var last int64
	type change struct {
		row       int64
		old, dest string
	}
	for {
		rows, err := tx.QueryContext(ctx, query, last)
		if err != nil {
			return err
		}
		var updates []change
		count := 0
		for rows.Next() {
			var path, fp string
			if err = rows.Scan(&last, &path, &fp); err != nil {
				return errors.Join(err, rows.Close())
			}
			count++
			if !isManagedObjectPath(path) {
				continue
			}
			dest, e := s.managedDestination(id, path, fp)
			if e != nil {
				return errors.Join(e, rows.Close())
			}
			if path != dest {
				updates = append(updates, change{last, path, dest})
			}
		}
		if err = rows.Err(); err != nil {
			return errors.Join(err, rows.Close())
		}
		if err = rows.Close(); err != nil {
			return err
		}
		for _, u := range updates {
			if copyPath {
				if _, err = tx.ExecContext(ctx, "UPDATE media_file_copy SET path=? WHERE rowid=?", u.dest, u.row); err != nil {
					return err
				}
				if _, err = tx.ExecContext(ctx, "UPDATE media_file_copy_sidecar SET path=? WHERE path=?", u.dest, u.old); err != nil {
					return err
				}
			} else if _, err = tx.ExecContext(ctx, "UPDATE media_file SET path=? WHERE rowid=?", u.dest, u.row); err != nil {
				return err
			}
		}
		if count < 512 {
			return nil
		}
	}
}

// External directories can contain the same words. Only a reserved object
// filename at the exact library/shard depth identifies an ingest candidate.
func isManagedObjectPath(path string) bool {
	if !strings.HasSuffix(path, ".libencrypt") {
		return false
	}
	parts := strings.Split(strings.ReplaceAll(path, `\`, "/"), "/")
	n := len(parts)
	if n < 6 || parts[n-5] != "backups" || parts[n-4] != "ingest" {
		return false
	}
	_, valid := normalizeBackupUploadSHA256(strings.TrimSuffix(parts[n-1], ".libencrypt"))
	return valid
}
func (s *Store) managedDestination(id LibraryID, prior, fp string) (string, error) {
	digest, ok := normalizeBackupUploadSHA256(strings.TrimPrefix(fp, "sha256:"))
	if !ok || fp != "sha256:"+digest {
		return "", errManagedReference
	}
	dest := s.backupIngestCiphertextPath(id, digest)
	rel, err := filepath.Rel(s.dataDir, dest)
	if err != nil || !filepath.IsLocal(rel) || !strings.HasSuffix(strings.ReplaceAll(prior, `\`, "/"), "/"+filepath.ToSlash(rel)) {
		return "", errManagedReference
	}
	// The separately restored object tree may still be incomplete. Missing
	// objects remain local references, never a reason to consult old paths.
	if ensureOperationalDestinationSafe(s.dataDir, rel) != nil {
		return "", errManagedReference
	}
	info, err := os.Lstat(dest)
	if errors.Is(err, os.ErrNotExist) {
		return dest, nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return "", errManagedReference
	}
	return dest, nil
}
