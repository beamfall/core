package store

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/beamfall/core/internal/serverrole"
)

const (
	liveSourceIdentityFile           = "live-source-identity.json"
	liveSourceIdentityFormat         = 1
	liveSourceIdentitySchema         = "provider-source-key/v1"
	liveSourceIdentityDomain         = "beamfall-live-source-identity/v1\x00"
	liveSourceIdentityKeyCheckDomain = "beamfall-live-source-identity/key-check/v1\x00"
	liveSourceIdentityKeyBytes       = 32
	liveSourceIdentityPublicIDBytes  = 16
	liveSourceIdentityFileMax        = 8 << 10
	liveSourceIdentityMigrateMax     = 5000
)

var (
	// ErrLiveSourceIdentityUnavailable is deliberately fixed and contains no
	// key, provider input, scope or filesystem path.
	ErrLiveSourceIdentityUnavailable = errors.New("live source identity material unavailable")
	// ErrLiveSourceIdentityRotationState reports an invalid lifecycle step.
	ErrLiveSourceIdentityRotationState = errors.New("live source identity rotation state does not permit this operation")
)

type liveSourceIdentityKey struct {
	Version int    `json:"version"`
	Key     string `json:"key"`
}

type liveSourceIdentityKeyFile struct {
	Format   int                    `json:"format"`
	Scope    string                 `json:"serverScope"`
	Active   liveSourceIdentityKey  `json:"active"`
	Previous *liveSourceIdentityKey `json:"previous,omitempty"`
}

type liveSourceIdentityMaterial struct {
	scope     string
	active    liveSourceIdentityDecodedKey
	previous  *liveSourceIdentityDecodedKey
	persisted liveSourceIdentityKeyFile
}

type liveSourceIdentityDecodedKey struct {
	version int
	key     [liveSourceIdentityKeyBytes]byte
}

// LiveSourceIdentityRotation reports a bounded migration's public lifecycle
// state. It never contains scope, aliases or key material.
type LiveSourceIdentityRotation struct {
	ActiveVersion   int
	PreviousVersion int
	Migrated        int
	More            bool
}

func (s *Store) liveSourceIdentityMaterial(ctx context.Context) (liveSourceIdentityMaterial, error) {
	var scope string
	if err := s.catalogR.QueryRowContext(ctx,
		"SELECT server_scope FROM live_source_identity_scope WHERE singleton = 1").Scan(&scope); err != nil {
		return liveSourceIdentityMaterial{}, ErrLiveSourceIdentityUnavailable
	}
	if !validLiveSourceIdentityScope(scope) {
		return liveSourceIdentityMaterial{}, ErrLiveSourceIdentityUnavailable
	}
	path := filepath.Join(s.dataDir, "secrets", liveSourceIdentityFile)
	file, err := readLiveSourceIdentityFile(path)
	if errors.Is(err, os.ErrNotExist) {
		var rows int
		if countErr := s.catalogR.QueryRowContext(ctx, "SELECT count(*) FROM live_source").Scan(&rows); countErr != nil || rows != 0 {
			return liveSourceIdentityMaterial{}, ErrLiveSourceIdentityUnavailable
		}
		file, err = createLiveSourceIdentityFile(path, scope)
		if errors.Is(err, os.ErrExist) {
			file, err = readLiveSourceIdentityFile(path)
		}
	}
	if err != nil {
		return liveSourceIdentityMaterial{}, ErrLiveSourceIdentityUnavailable
	}
	material, err := decodeLiveSourceIdentityFile(file, scope)
	if err != nil {
		return liveSourceIdentityMaterial{}, ErrLiveSourceIdentityUnavailable
	}
	if err := s.validateLiveSourceIdentityKeys(ctx, material); err != nil {
		return liveSourceIdentityMaterial{}, ErrLiveSourceIdentityUnavailable
	}
	return material, nil
}

// validateLiveSourceIdentityKeys anchors each protected generation to a
// constant-size catalog verifier. A missing verifier is recoverable only
// before that generation has emitted an alias (the crash window between an
// atomic key-file replacement and its catalog write).
func (s *Store) validateLiveSourceIdentityKeys(ctx context.Context, material liveSourceIdentityMaterial) error {
	keys := []liveSourceIdentityDecodedKey{material.active}
	if material.previous != nil {
		keys = append(keys, *material.previous)
	}
	for _, key := range keys {
		expected := liveSourceIdentityKeyCheck(key, material.scope)
		var stored []byte
		err := s.catalogR.QueryRowContext(ctx,
			"SELECT key_check FROM live_source_identity_key WHERE key_version = ?", key.version).Scan(&stored)
		if errors.Is(err, sql.ErrNoRows) {
			var aliases int
			if countErr := s.catalogR.QueryRowContext(ctx,
				"SELECT count(*) FROM live_source_identity_alias WHERE key_version = ?", key.version).Scan(&aliases); countErr != nil || aliases != 0 {
				return ErrLiveSourceIdentityUnavailable
			}
			var recoverable bool
			if key.version == 1 {
				var sources int
				if countErr := s.catalogR.QueryRowContext(ctx, "SELECT count(*) FROM live_source").Scan(&sources); countErr != nil {
					return ErrLiveSourceIdentityUnavailable
				}
				recoverable = sources == 0
			} else if checkErr := s.catalogR.QueryRowContext(ctx, `
				SELECT EXISTS (
					SELECT 1 FROM live_source_identity_migration WHERE key_version = ?
				)
			`, key.version).Scan(&recoverable); checkErr != nil {
				return ErrLiveSourceIdentityUnavailable
			}
			if !recoverable {
				return ErrLiveSourceIdentityUnavailable
			}
			if _, err := s.catalogW.ExecContext(ctx, `
				INSERT INTO live_source_identity_key(key_version, key_check) VALUES (?, ?)
				ON CONFLICT(key_version) DO NOTHING
			`, key.version, expected[:]); err != nil {
				return ErrLiveSourceIdentityUnavailable
			}
			err = s.catalogR.QueryRowContext(ctx,
				"SELECT key_check FROM live_source_identity_key WHERE key_version = ?", key.version).Scan(&stored)
		}
		if err != nil || !hmac.Equal(stored, expected[:]) {
			return ErrLiveSourceIdentityUnavailable
		}
	}
	return nil
}

func validLiveSourceIdentityScope(scope string) bool {
	if len(scope) != 64 || strings.ToLower(scope) != scope {
		return false
	}
	decoded, err := hex.DecodeString(scope)
	return err == nil && len(decoded) == 32 && subtle.ConstantTimeCompare(decoded, make([]byte, 32)) != 1
}

func readLiveSourceIdentityFile(path string) (liveSourceIdentityKeyFile, error) {
	dir := filepath.Dir(path)
	dirInfo, err := os.Lstat(dir)
	if err != nil {
		return liveSourceIdentityKeyFile{}, err
	}
	if !dirInfo.IsDir() || dirInfo.Mode().Perm()&0o077 != 0 {
		return liveSourceIdentityKeyFile{}, ErrLiveSourceIdentityUnavailable
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return liveSourceIdentityKeyFile{}, err
	}
	defer root.Close()
	name := filepath.Base(path)
	info, err := root.Lstat(name)
	if err != nil {
		return liveSourceIdentityKeyFile{}, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || info.Size() <= 0 || info.Size() > liveSourceIdentityFileMax {
		return liveSourceIdentityKeyFile{}, ErrLiveSourceIdentityUnavailable
	}
	f, err := root.OpenFile(name, os.O_RDONLY, 0)
	if err != nil {
		return liveSourceIdentityKeyFile{}, err
	}
	defer f.Close()
	openedInfo, err := f.Stat()
	if err != nil || !os.SameFile(info, openedInfo) {
		return liveSourceIdentityKeyFile{}, ErrLiveSourceIdentityUnavailable
	}
	decoder := json.NewDecoder(io.LimitReader(f, liveSourceIdentityFileMax+1))
	decoder.DisallowUnknownFields()
	var file liveSourceIdentityKeyFile
	if err := decoder.Decode(&file); err != nil {
		return liveSourceIdentityKeyFile{}, ErrLiveSourceIdentityUnavailable
	}
	if decoder.Decode(&struct{}{}) != io.EOF {
		return liveSourceIdentityKeyFile{}, ErrLiveSourceIdentityUnavailable
	}
	return file, nil
}

func createLiveSourceIdentityFile(path, scope string) (liveSourceIdentityKeyFile, error) {
	var raw [liveSourceIdentityKeyBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return liveSourceIdentityKeyFile{}, err
	}
	file := liveSourceIdentityKeyFile{
		Format: liveSourceIdentityFormat,
		Scope:  scope,
		Active: liveSourceIdentityKey{Version: 1, Key: base64.RawStdEncoding.EncodeToString(raw[:])},
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return liveSourceIdentityKeyFile{}, err
	}
	dirInfo, err := os.Lstat(dir)
	if err != nil || !dirInfo.IsDir() || dirInfo.Mode().Perm()&0o077 != 0 {
		return liveSourceIdentityKeyFile{}, ErrLiveSourceIdentityUnavailable
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return liveSourceIdentityKeyFile{}, err
	}
	defer root.Close()
	data, err := json.Marshal(file)
	if err != nil {
		return liveSourceIdentityKeyFile{}, err
	}
	f, err := root.OpenFile(filepath.Base(path), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return liveSourceIdentityKeyFile{}, err
	}
	writeErr := writeSyncClose(f, append(data, '\n'))
	if writeErr != nil {
		_ = root.Remove(filepath.Base(path))
		return liveSourceIdentityKeyFile{}, writeErr
	}
	if err := syncIdentityRoot(root); err != nil {
		return liveSourceIdentityKeyFile{}, err
	}
	return file, nil
}

func writeSyncClose(f *os.File, data []byte) error {
	w := bufio.NewWriter(f)
	if _, err := w.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := w.Flush(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func decodeLiveSourceIdentityFile(file liveSourceIdentityKeyFile, scope string) (liveSourceIdentityMaterial, error) {
	if file.Format != liveSourceIdentityFormat || file.Scope != scope {
		return liveSourceIdentityMaterial{}, ErrLiveSourceIdentityUnavailable
	}
	active, err := decodeLiveSourceIdentityKey(file.Active)
	if err != nil {
		return liveSourceIdentityMaterial{}, err
	}
	material := liveSourceIdentityMaterial{scope: scope, active: active, persisted: file}
	if file.Previous != nil {
		previous, err := decodeLiveSourceIdentityKey(*file.Previous)
		maxInt := int(^uint(0) >> 1)
		adjacent := previous.version == active.version-1 || active.version < maxInt && previous.version == active.version+1
		if err != nil || !adjacent {
			return liveSourceIdentityMaterial{}, ErrLiveSourceIdentityUnavailable
		}
		material.previous = &previous
	}
	return material, nil
}

func decodeLiveSourceIdentityKey(encoded liveSourceIdentityKey) (liveSourceIdentityDecodedKey, error) {
	if encoded.Version <= 0 {
		return liveSourceIdentityDecodedKey{}, ErrLiveSourceIdentityUnavailable
	}
	raw, err := base64.RawStdEncoding.DecodeString(encoded.Key)
	if err != nil || len(raw) != liveSourceIdentityKeyBytes {
		return liveSourceIdentityDecodedKey{}, ErrLiveSourceIdentityUnavailable
	}
	if subtle.ConstantTimeCompare(raw, make([]byte, liveSourceIdentityKeyBytes)) == 1 {
		return liveSourceIdentityDecodedKey{}, ErrLiveSourceIdentityUnavailable
	}
	var key [liveSourceIdentityKeyBytes]byte
	copy(key[:], raw)
	return liveSourceIdentityDecodedKey{version: encoded.Version, key: key}, nil
}

func liveSourceIdentity(key liveSourceIdentityDecodedKey, scope string, libraryID LibraryID, pluginID, sourceKey string) [sha256.Size]byte {
	mac := hmac.New(sha256.New, key.key[:])
	_, _ = mac.Write([]byte(liveSourceIdentityDomain))
	for _, field := range []string{scope, string(libraryID), pluginID, liveSourceIdentitySchema, sourceKey} {
		_, _ = io.WriteString(mac, strconv.Itoa(len(field)))
		_, _ = mac.Write([]byte{0})
		_, _ = mac.Write([]byte(field))
	}
	var identity [sha256.Size]byte
	copy(identity[:], mac.Sum(nil))
	return identity
}

func liveSourceIdentityKeyCheck(key liveSourceIdentityDecodedKey, scope string) [sha256.Size]byte {
	mac := hmac.New(sha256.New, key.key[:])
	_, _ = mac.Write([]byte(liveSourceIdentityKeyCheckDomain))
	for _, field := range []string{scope, strconv.Itoa(key.version)} {
		_, _ = io.WriteString(mac, strconv.Itoa(len(field)))
		_, _ = mac.Write([]byte{0})
		_, _ = mac.Write([]byte(field))
	}
	var check [sha256.Size]byte
	copy(check[:], mac.Sum(nil))
	return check
}

func liveSourceMediaID(identity [sha256.Size]byte) MediaID {
	return MediaID("media-live-" + hex.EncodeToString(identity[:liveSourceIdentityPublicIDBytes]))
}

func resolveLiveSourceIdentityTx(ctx context.Context, tx *sql.Tx, material liveSourceIdentityMaterial, libraryID LibraryID, pluginID, sourceKey string) (MediaID, error) {
	activeIdentity := liveSourceIdentity(material.active, material.scope, libraryID, pluginID, sourceKey)
	id, found, err := liveSourceIdentityAliasTx(ctx, tx, material.active.version, activeIdentity, libraryID, pluginID, sourceKey)
	if err != nil {
		return "", err
	}
	if found {
		return id, nil
	}
	if material.previous != nil {
		previousIdentity := liveSourceIdentity(*material.previous, material.scope, libraryID, pluginID, sourceKey)
		id, found, err = liveSourceIdentityAliasTx(ctx, tx, material.previous.version, previousIdentity, libraryID, pluginID, sourceKey)
		if err != nil {
			return "", err
		}
		if found {
			if err := insertLiveSourceIdentityAliasTx(ctx, tx, id, material.active.version, activeIdentity); err != nil {
				return "", err
			}
			return id, nil
		}
	}
	var existing MediaID
	err = tx.QueryRowContext(ctx,
		"SELECT media_id FROM live_source WHERE library_id = ? AND source_key = ?", libraryID, sourceKey).Scan(&existing)
	if err == nil || !errors.Is(err, sql.ErrNoRows) {
		return "", ErrLiveSourceIdentityUnavailable
	}
	id = liveSourceMediaID(activeIdentity)
	var occupied int
	err = tx.QueryRowContext(ctx, "SELECT 1 FROM media WHERE id = ?", id).Scan(&occupied)
	if err == nil || !errors.Is(err, sql.ErrNoRows) {
		return "", ErrLiveSourceIdentityUnavailable
	}
	return id, nil
}

func liveSourceIdentityAliasTx(ctx context.Context, tx *sql.Tx, version int, identity [sha256.Size]byte, libraryID LibraryID, pluginID, sourceKey string) (MediaID, bool, error) {
	var id MediaID
	var gotLibrary LibraryID
	var gotPlugin, gotKey string
	err := tx.QueryRowContext(ctx, `
		SELECT a.media_id, ls.library_id, l.plugin_id, ls.source_key
		FROM live_source_identity_alias a
		JOIN live_source ls ON ls.media_id = a.media_id
		JOIN library l ON l.id = ls.library_id
		WHERE a.key_version = ? AND a.identity = ?
	`, version, identity[:]).Scan(&id, &gotLibrary, &gotPlugin, &gotKey)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil || gotLibrary != libraryID || gotPlugin != pluginID || gotKey != sourceKey {
		return "", false, ErrLiveSourceIdentityUnavailable
	}
	return id, true, nil
}

func insertLiveSourceIdentityAliasTx(ctx context.Context, tx *sql.Tx, id MediaID, version int, identity [sha256.Size]byte) error {
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO live_source_identity_alias(media_id, key_version, identity) VALUES (?, ?, ?)
		ON CONFLICT(media_id, key_version) DO NOTHING
	`, id, version, identity[:]); err != nil {
		return ErrLiveSourceIdentityUnavailable
	}
	var stored []byte
	if err := tx.QueryRowContext(ctx,
		"SELECT identity FROM live_source_identity_alias WHERE media_id = ? AND key_version = ?", id, version).Scan(&stored); err != nil || !hmac.Equal(stored, identity[:]) {
		return ErrLiveSourceIdentityUnavailable
	}
	return nil
}

func persistLiveSourceIdentityFile(path string, file liveSourceIdentityKeyFile) error {
	data, err := json.Marshal(file)
	if err != nil {
		return ErrLiveSourceIdentityUnavailable
	}
	dir := filepath.Dir(path)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return ErrLiveSourceIdentityUnavailable
	}
	defer root.Close()
	info, err := root.Lstat(filepath.Base(path))
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		return ErrLiveSourceIdentityUnavailable
	}
	var suffix [12]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return ErrLiveSourceIdentityUnavailable
	}
	tmpName := ".live-source-identity-" + hex.EncodeToString(suffix[:]) + ".tmp"
	tmp, err := root.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return ErrLiveSourceIdentityUnavailable
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = root.Remove(tmpName)
		return ErrLiveSourceIdentityUnavailable
	}
	if err := writeSyncClose(tmp, append(data, '\n')); err != nil {
		_ = root.Remove(tmpName)
		return ErrLiveSourceIdentityUnavailable
	}
	if err := root.Rename(tmpName, filepath.Base(path)); err != nil {
		_ = root.Remove(tmpName)
		return ErrLiveSourceIdentityUnavailable
	}
	if err := syncIdentityRoot(root); err != nil {
		return ErrLiveSourceIdentityUnavailable
	}
	return nil
}

func syncIdentityRoot(root *os.Root) error {
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	if err := dir.Sync(); err != nil {
		_ = dir.Close()
		return err
	}
	return dir.Close()
}

// BeginLiveSourceIdentityRotation creates one new active generation and keeps
// the old active generation as the single bounded dual-read predecessor.
func (s *Store) BeginLiveSourceIdentityRotation(ctx context.Context) (LiveSourceIdentityRotation, error) {
	if err := s.guardAuthority(serverrole.FaceCatalogRow); err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	s.liveIdentityMu.Lock()
	defer s.liveIdentityMu.Unlock()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	material, err := s.liveSourceIdentityMaterial(ctx)
	if err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	if material.previous != nil || material.active.version == int(^uint(0)>>1) {
		return LiveSourceIdentityRotation{}, ErrLiveSourceIdentityRotationState
	}
	nextVersion := material.active.version + 1
	// A crash before the new key file is published may leave only these
	// non-authoritative rows. A crash after retirement published its key file
	// but before the catalog transaction committed may also leave aliases for a
	// now-unreachable nextVersion. No file generation names it, so all three
	// row types are safe to clear atomically before reusing the version.
	cleanupTx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	defer cleanupTx.Rollback()
	if _, err := cleanupTx.ExecContext(ctx,
		"DELETE FROM live_source_identity_alias WHERE key_version = ?", nextVersion); err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	if _, err := cleanupTx.ExecContext(ctx,
		"DELETE FROM live_source_identity_key WHERE key_version = ?", nextVersion); err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	if _, err := cleanupTx.ExecContext(ctx,
		"DELETE FROM live_source_identity_migration WHERE key_version = ?", nextVersion); err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	if err := cleanupTx.Commit(); err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	var raw [liveSourceIdentityKeyBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return LiveSourceIdentityRotation{}, ErrLiveSourceIdentityUnavailable
	}
	previous := material.persisted.Active
	material.persisted.Previous = &previous
	material.persisted.Active = liveSourceIdentityKey{
		Version: nextVersion,
		Key:     base64.RawStdEncoding.EncodeToString(raw[:]),
	}
	// Create the cursor before publishing the key file. If file persistence
	// fails, this unused row is harmless and the next begin reuses it.
	if _, err := s.catalogW.ExecContext(ctx, `
		INSERT INTO live_source_identity_migration(key_version, cursor_media_id, complete)
		VALUES (?, '', 0)
		ON CONFLICT(key_version) DO NOTHING
	`, nextVersion); err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	if err := persistLiveSourceIdentityFile(filepath.Join(s.dataDir, "secrets", liveSourceIdentityFile), material.persisted); err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	newKey := liveSourceIdentityDecodedKey{version: nextVersion, key: raw}
	check := liveSourceIdentityKeyCheck(newKey, material.scope)
	if _, err := s.catalogW.ExecContext(ctx,
		"INSERT INTO live_source_identity_key(key_version, key_check) VALUES (?, ?)", nextVersion, check[:]); err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	return LiveSourceIdentityRotation{ActiveVersion: nextVersion, PreviousVersion: previous.Version}, nil
}

// MigrateLiveSourceIdentities adds at most limit active-generation aliases.
func (s *Store) MigrateLiveSourceIdentities(ctx context.Context, limit int) (LiveSourceIdentityRotation, error) {
	if err := s.guardAuthority(serverrole.FaceCatalogRow); err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	if limit < 1 || limit > liveSourceIdentityMigrateMax {
		return LiveSourceIdentityRotation{}, ValidationError("live source identity migration limit must be between 1 and 5000")
	}
	s.liveIdentityMu.Lock()
	defer s.liveIdentityMu.Unlock()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	material, err := s.liveSourceIdentityMaterial(ctx)
	if err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	if material.previous == nil {
		return LiveSourceIdentityRotation{}, ErrLiveSourceIdentityRotationState
	}
	// The higher version is the rotation's new generation even after an
	// operator rolls back to the predecessor. Continuing that same cursor while
	// rolled back makes recovery/roll-forward possible without changing Media
	// IDs or re-reading the whole catalog.
	target := material.active
	if material.previous.version > target.version {
		target = *material.previous
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO live_source_identity_migration(key_version, cursor_media_id, complete)
		VALUES (?, '', 0)
		ON CONFLICT(key_version) DO NOTHING
	`, target.version); err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	var cursor string
	var complete bool
	if err := tx.QueryRowContext(ctx, `
		SELECT cursor_media_id, complete
		FROM live_source_identity_migration WHERE key_version = ?
	`, target.version).Scan(&cursor, &complete); err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	if complete {
		return LiveSourceIdentityRotation{
			ActiveVersion: material.active.version, PreviousVersion: material.previous.version,
		}, nil
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT ls.media_id, ls.library_id, l.plugin_id, ls.source_key
		FROM live_source ls JOIN library l ON l.id = ls.library_id
		WHERE ls.media_id > ?
		ORDER BY ls.media_id LIMIT ?
	`, cursor, limit+1)
	if err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	type row struct {
		id        MediaID
		libraryID LibraryID
		pluginID  string
		sourceKey string
	}
	var batch []row
	for rows.Next() {
		var item row
		if err := rows.Scan(&item.id, &item.libraryID, &item.pluginID, &item.sourceKey); err != nil {
			_ = rows.Close()
			return LiveSourceIdentityRotation{}, err
		}
		batch = append(batch, item)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return LiveSourceIdentityRotation{}, err
	}
	if err := rows.Close(); err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	more := len(batch) > limit
	if more {
		batch = batch[:limit]
	}
	for _, item := range batch {
		identity := liveSourceIdentity(target, material.scope, item.libraryID, item.pluginID, item.sourceKey)
		if err := insertLiveSourceIdentityAliasTx(ctx, tx, item.id, target.version, identity); err != nil {
			return LiveSourceIdentityRotation{}, err
		}
	}
	if len(batch) > 0 {
		cursor = string(batch[len(batch)-1].id)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE live_source_identity_migration
		SET cursor_media_id = ?, complete = ?
		WHERE key_version = ?
	`, cursor, !more, target.version); err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	if err := tx.Commit(); err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	return LiveSourceIdentityRotation{
		ActiveVersion: material.active.version, PreviousVersion: material.previous.version,
		Migrated: len(batch), More: more,
	}, nil
}

// RollbackLiveSourceIdentityRotation swaps the active and previous generations.
func (s *Store) RollbackLiveSourceIdentityRotation(ctx context.Context) (LiveSourceIdentityRotation, error) {
	if err := s.guardAuthority(serverrole.FaceCatalogRow); err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	s.liveIdentityMu.Lock()
	defer s.liveIdentityMu.Unlock()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	material, err := s.liveSourceIdentityMaterial(ctx)
	if err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	if material.previous == nil {
		return LiveSourceIdentityRotation{}, ErrLiveSourceIdentityRotationState
	}
	var missing bool
	if err := s.catalogR.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM live_source ls WHERE NOT EXISTS (
				SELECT 1 FROM live_source_identity_alias a
				WHERE a.media_id = ls.media_id AND a.key_version = ?
			)
		)
	`, material.previous.version).Scan(&missing); err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	if missing {
		return LiveSourceIdentityRotation{}, ErrLiveSourceIdentityRotationState
	}
	oldActive := material.persisted.Active
	material.persisted.Active = *material.persisted.Previous
	material.persisted.Previous = &oldActive
	if err := persistLiveSourceIdentityFile(filepath.Join(s.dataDir, "secrets", liveSourceIdentityFile), material.persisted); err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	return LiveSourceIdentityRotation{ActiveVersion: material.persisted.Active.Version, PreviousVersion: oldActive.Version}, nil
}

// RetirePreviousLiveSourceIdentity removes the prior key only after all Live
// Sources have an alias for the active generation.
func (s *Store) RetirePreviousLiveSourceIdentity(ctx context.Context) (LiveSourceIdentityRotation, error) {
	if err := s.guardAuthority(serverrole.FaceCatalogRow); err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	s.liveIdentityMu.Lock()
	defer s.liveIdentityMu.Unlock()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	material, err := s.liveSourceIdentityMaterial(ctx)
	if err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	if material.previous == nil {
		return LiveSourceIdentityRotation{}, ErrLiveSourceIdentityRotationState
	}
	var missing bool
	if err := s.catalogR.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM live_source ls WHERE NOT EXISTS (
				SELECT 1 FROM live_source_identity_alias a
				WHERE a.media_id = ls.media_id AND a.key_version = ?
			)
		)
	`, material.active.version).Scan(&missing); err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	if missing {
		return LiveSourceIdentityRotation{}, ErrLiveSourceIdentityRotationState
	}
	previousVersion := material.previous.version
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	defer tx.Rollback()
	// Delete aliases inside a still-rollbackable transaction before destroying
	// the previous secret. A DELETE or file-write failure therefore retains a
	// complete rollback generation. If cancellation races the final commit,
	// the idempotent cleanup below uses a non-cancelled context; at worst stale
	// aliases remain, never orphaned Media IDs or dependent rows.
	if _, err := tx.ExecContext(ctx,
		"DELETE FROM live_source_identity_alias WHERE key_version = ?", previousVersion); err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	if _, err := tx.ExecContext(ctx,
		"DELETE FROM live_source_identity_key WHERE key_version = ?", previousVersion); err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	if _, err := tx.ExecContext(ctx,
		"DELETE FROM live_source_identity_migration WHERE key_version = ?", previousVersion); err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	if s.liveIdentityRetireHook != nil {
		s.liveIdentityRetireHook()
	}
	material.persisted.Previous = nil
	if err := persistLiveSourceIdentityFile(filepath.Join(s.dataDir, "secrets", liveSourceIdentityFile), material.persisted); err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	if err := tx.Commit(); err != nil {
		_ = tx.Rollback()
		cleanupCtx := context.WithoutCancel(ctx)
		if _, cleanupErr := s.catalogW.ExecContext(cleanupCtx,
			"DELETE FROM live_source_identity_alias WHERE key_version = ?", previousVersion); cleanupErr != nil {
			return LiveSourceIdentityRotation{}, fmt.Errorf("retired live source identity alias cleanup: %w", cleanupErr)
		}
		if _, cleanupErr := s.catalogW.ExecContext(cleanupCtx,
			"DELETE FROM live_source_identity_key WHERE key_version = ?", previousVersion); cleanupErr != nil {
			return LiveSourceIdentityRotation{}, fmt.Errorf("retired live source identity key cleanup: %w", cleanupErr)
		}
		if _, cleanupErr := s.catalogW.ExecContext(cleanupCtx,
			"DELETE FROM live_source_identity_migration WHERE key_version = ?", previousVersion); cleanupErr != nil {
			return LiveSourceIdentityRotation{}, fmt.Errorf("retired live source identity cursor cleanup: %w", cleanupErr)
		}
	}
	return LiveSourceIdentityRotation{ActiveVersion: material.active.version}, nil
}
