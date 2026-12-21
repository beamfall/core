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

// A sealed snapshot cannot be edited at restore time. Resolve only the
// reserved ingest namespace in custodial encrypted catalogs before opening
// readers. Never probe the old host, even if its mount is still reachable.
func (s *Store) rebindManagedIngest(ctx context.Context, id LibraryID, db *sql.DB) error {
	var managed bool
	if err := s.catalogR.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM library WHERE id=? AND custodial=1 AND encrypted=1)", id).Scan(&managed); err != nil || !managed {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = s.resolveManagedRows(ctx, id, tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) resolveManagedRows(ctx context.Context, id LibraryID, tx *sql.Tx) error {
	// Include trashed items and every companion. A bounded keyset scan avoids
	// updating a table under an active SQLite cursor.
	var last string
	type change struct{ key, path string }
	for {
		rows, err := tx.QueryContext(ctx, `SELECT id,path,content_fingerprint FROM media_file
            WHERE id > ? AND (instr(path,'/backups/ingest/') OR instr(path,'\backups\ingest\'))
            ORDER BY id LIMIT 512`, last)
		if err != nil {
			return err
		}
		var updates []change
		count := 0
		for rows.Next() {
			var path, fp string
			if err = rows.Scan(&last, &path, &fp); err != nil {
				rows.Close()
				return err
			}
			count++
			dest, e := s.managedDestination(id, path, fp)
			if e != nil {
				rows.Close()
				return e
			}
			if path != dest {
				updates = append(updates, change{last, dest})
			}
		}
		if err = rows.Err(); err != nil {
			rows.Close()
			return err
		}
		if err = rows.Close(); err != nil {
			return err
		}
		for _, u := range updates {
			if _, err = tx.ExecContext(ctx, "UPDATE media_file SET path=? WHERE id=?", u.path, u.key); err != nil {
				return err
			}
		}
		if count < 512 {
			return nil
		}
	}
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
