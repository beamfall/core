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
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	liveSourceIdentityFile          = "live-source-identity.json"
	liveSourceIdentityFormat        = 1
	liveSourceIdentitySchema        = "provider-source-key/v1"
	liveSourceIdentityDomain        = "beamfall-live-source-identity/v1\x00"
	liveSourceIdentityKeyBytes      = 32
	liveSourceIdentityPublicIDBytes = 16
	liveSourceIdentityFileMax       = 8 << 10
	liveSourceIdentityMigrateMax    = 5000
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
	versions := []any{material.active.version}
	query := `
		SELECT EXISTS (
			SELECT 1 FROM live_source ls
			WHERE NOT EXISTS (
				SELECT 1 FROM live_source_identity_alias a
				WHERE a.media_id = ls.media_id AND a.key_version IN (`
	if material.previous != nil {
		query += "?, ?)"
		versions = append(versions, material.previous.version)
	} else {
		query += "?)"
	}
	query += "))"
	var unbound bool
	if err := s.catalogR.QueryRowContext(ctx, query, versions...).Scan(&unbound); err != nil || unbound {
		return liveSourceIdentityMaterial{}, ErrLiveSourceIdentityUnavailable
	}
	if err := s.validateLiveSourceIdentityAliases(ctx, material); err != nil {
		return liveSourceIdentityMaterial{}, ErrLiveSourceIdentityUnavailable
	}
	return material, nil
}

func (s *Store) validateLiveSourceIdentityAliases(ctx context.Context, material liveSourceIdentityMaterial) error {
	versions := []any{material.active.version}
	query := `
		SELECT ls.library_id, l.plugin_id, ls.source_key, a.key_version, a.identity
		FROM live_source_identity_alias a
		JOIN live_source ls ON ls.media_id = a.media_id
		JOIN library l ON l.id = ls.library_id
		WHERE a.key_version IN (`
	if material.previous != nil {
		query += "?, ?)"
		versions = append(versions, material.previous.version)
	} else {
		query += "?)"
	}
	rows, err := s.catalogR.QueryContext(ctx, query, versions...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var libraryID LibraryID
		var pluginID, sourceKey string
		var version int
		var stored []byte
		if err := rows.Scan(&libraryID, &pluginID, &sourceKey, &version, &stored); err != nil {
			return err
		}
		key := material.active
		if version != key.version {
			if material.previous == nil || version != material.previous.version {
				return ErrLiveSourceIdentityUnavailable
			}
			key = *material.previous
		}
		expected := liveSourceIdentity(key, material.scope, libraryID, pluginID, sourceKey)
		if !hmac.Equal(stored, expected[:]) {
			return ErrLiveSourceIdentityUnavailable
		}
	}
	return rows.Err()
}

func validLiveSourceIdentityScope(scope string) bool {
	if len(scope) != 64 || strings.ToLower(scope) != scope {
		return false
	}
	decoded, err := hex.DecodeString(scope)
	return err == nil && len(decoded) == 32
}

func readLiveSourceIdentityFile(path string) (liveSourceIdentityKeyFile, error) {
	dirInfo, err := os.Lstat(filepath.Dir(path))
	if err != nil {
		return liveSourceIdentityKeyFile{}, err
	}
	if !dirInfo.IsDir() || dirInfo.Mode().Perm()&0o077 != 0 {
		return liveSourceIdentityKeyFile{}, ErrLiveSourceIdentityUnavailable
	}
	info, err := os.Lstat(path)
	if err != nil {
		return liveSourceIdentityKeyFile{}, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || info.Size() <= 0 || info.Size() > liveSourceIdentityFileMax {
		return liveSourceIdentityKeyFile{}, ErrLiveSourceIdentityUnavailable
	}
	f, err := os.Open(path) // #nosec G304 -- fixed file beneath the Store's validated data directory.
	if err != nil {
		return liveSourceIdentityKeyFile{}, err
	}
	defer f.Close()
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
	data, err := json.Marshal(file)
	if err != nil {
		return liveSourceIdentityKeyFile{}, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- fixed file beneath data-dir/secrets.
	if err != nil {
		return liveSourceIdentityKeyFile{}, err
	}
	writeErr := writeSyncClose(f, append(data, '\n'))
	if writeErr != nil {
		_ = os.Remove(path)
		return liveSourceIdentityKeyFile{}, writeErr
	}
	if err := syncDir(dir); err != nil {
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
		var size [4]byte
		binary.BigEndian.PutUint32(size[:], uint32(len(field)))
		_, _ = mac.Write(size[:])
		_, _ = mac.Write([]byte(field))
	}
	var identity [sha256.Size]byte
	copy(identity[:], mac.Sum(nil))
	return identity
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
	tmp, err := os.CreateTemp(dir, ".live-source-identity-*.tmp")
	if err != nil {
		return ErrLiveSourceIdentityUnavailable
	}
	tmpName := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return ErrLiveSourceIdentityUnavailable
	}
	if err := writeSyncClose(tmp, append(data, '\n')); err != nil {
		_ = os.Remove(tmpName)
		return ErrLiveSourceIdentityUnavailable
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return ErrLiveSourceIdentityUnavailable
	}
	if err := syncDir(dir); err != nil {
		return ErrLiveSourceIdentityUnavailable
	}
	return nil
}

// BeginLiveSourceIdentityRotation creates one new active generation and keeps
// the old active generation as the single bounded dual-read predecessor.
func (s *Store) BeginLiveSourceIdentityRotation(ctx context.Context) (LiveSourceIdentityRotation, error) {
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
	var raw [liveSourceIdentityKeyBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return LiveSourceIdentityRotation{}, ErrLiveSourceIdentityUnavailable
	}
	previous := material.persisted.Active
	material.persisted.Previous = &previous
	material.persisted.Active = liveSourceIdentityKey{
		Version: previous.Version + 1,
		Key:     base64.RawStdEncoding.EncodeToString(raw[:]),
	}
	if err := persistLiveSourceIdentityFile(filepath.Join(s.dataDir, "secrets", liveSourceIdentityFile), material.persisted); err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	return LiveSourceIdentityRotation{ActiveVersion: previous.Version + 1, PreviousVersion: previous.Version}, nil
}

// MigrateLiveSourceIdentities adds at most limit active-generation aliases.
func (s *Store) MigrateLiveSourceIdentities(ctx context.Context, limit int) (LiveSourceIdentityRotation, error) {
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
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `
		SELECT ls.media_id, ls.library_id, l.plugin_id, ls.source_key
		FROM live_source ls JOIN library l ON l.id = ls.library_id
		WHERE NOT EXISTS (
			SELECT 1 FROM live_source_identity_alias a
			WHERE a.media_id = ls.media_id AND a.key_version = ?
		)
		ORDER BY ls.media_id LIMIT ?
	`, material.active.version, limit)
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
	if err := rows.Close(); err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	for _, item := range batch {
		identity := liveSourceIdentity(material.active, material.scope, item.libraryID, item.pluginID, item.sourceKey)
		if err := insertLiveSourceIdentityAliasTx(ctx, tx, item.id, material.active.version, identity); err != nil {
			return LiveSourceIdentityRotation{}, err
		}
	}
	var more bool
	if err := tx.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM live_source ls WHERE NOT EXISTS (
				SELECT 1 FROM live_source_identity_alias a
				WHERE a.media_id = ls.media_id AND a.key_version = ?
			)
		)
	`, material.active.version).Scan(&more); err != nil {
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
	material.persisted.Previous = nil
	if err := persistLiveSourceIdentityFile(filepath.Join(s.dataDir, "secrets", liveSourceIdentityFile), material.persisted); err != nil {
		return LiveSourceIdentityRotation{}, err
	}
	// The secret is already retired. Stale aliases reveal no provider input and
	// are harmless if cleanup fails; a later maintenance pass can delete them.
	if _, err := s.catalogW.ExecContext(ctx,
		"DELETE FROM live_source_identity_alias WHERE key_version = ?", previousVersion); err != nil {
		return LiveSourceIdentityRotation{}, fmt.Errorf("retired live source identity alias cleanup: %w", err)
	}
	return LiveSourceIdentityRotation{ActiveVersion: material.active.version}, nil
}
