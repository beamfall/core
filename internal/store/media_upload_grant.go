package store

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"path/filepath"
	"strings"
	"time"
)

// Device upload grants (CORE-3807) let one enrolled device's session keep
// staging and committing media uploads after its Admin Session window lapses,
// so a long background import does not stop at the 15-minute mark. A grant is
// minted from an Admin Session for that same session, and admits only:
// creating, resuming and committing uploads it staged itself, into one
// Library, inside one folder prefix under that Library's root, never replacing
// an existing file. Encrypted and Custodial Libraries cannot hold a grant.
// Only the SHA-256 of the 256-bit secret is stored; rows are never deleted.
const (
	mediaUploadGrantPrefix = "bfug_"
	// DefaultMediaUploadGrantTTL is a grant's lifetime when the mint names none.
	DefaultMediaUploadGrantTTL = 30 * 24 * time.Hour
	// MaxMediaUploadGrantTTL caps a grant's lifetime.
	MaxMediaUploadGrantTTL = 90 * 24 * time.Hour
)

// ErrMediaUploadGrantInvalid is the single refusal for a grant token that is
// malformed, unknown, revoked, expired or presented by another session, so a
// caller learns nothing about which check failed.
var ErrMediaUploadGrantInvalid = errors.New("store: upload grant is not valid")

// MediaUploadGrant is one device upload grant, without its secret.
type MediaUploadGrant struct {
	ID         string
	LibraryID  LibraryID
	PathPrefix string
	SessionID  SessionID
	DeviceID   DeviceID
	DeviceName string
	ProfileID  ProfileID
	CreatedAt  time.Time
	ExpiresAt  time.Time
	LastUsedAt time.Time
	RevokedAt  time.Time
}

// Active reports whether the grant is neither revoked nor expired at now.
func (g MediaUploadGrant) Active(now time.Time) bool {
	return g.RevokedAt.IsZero() && now.Before(g.ExpiresAt)
}

// MediaUploadGrantRequest names what a new grant is bound to.
type MediaUploadGrantRequest struct {
	LibraryID  LibraryID
	PathPrefix string
	SessionID  SessionID
	DeviceID   DeviceID
	ProfileID  ProfileID
	// TTL is the grant's lifetime; zero means DefaultMediaUploadGrantTTL.
	TTL time.Duration
}

// CreateMediaUploadGrant mints a grant for req's session. The Library must be
// visible through filter, have a root, and be neither Encrypted nor Custodial.
// The returned token is the only time the secret leaves the store; callers
// must never log it.
func (s *Store) CreateMediaUploadGrant(ctx context.Context, req MediaUploadGrantRequest, filter LibraryFilter, now time.Time) (MediaUploadGrant, string, error) {
	if req.SessionID == "" || req.DeviceID == "" || req.ProfileID == "" {
		return MediaUploadGrant{}, "", ValidationError("an upload grant needs an enrolled device session")
	}
	prefix, err := cleanUploadRelativeDir(req.PathPrefix)
	if err != nil {
		return MediaUploadGrant{}, "", err
	}
	if prefix == "" {
		return MediaUploadGrant{}, "", ValidationError("an upload grant needs a folder prefix")
	}
	ttl := req.TTL
	if ttl == 0 {
		ttl = DefaultMediaUploadGrantTTL
	}
	if ttl < 0 || ttl > MaxMediaUploadGrantTTL {
		return MediaUploadGrant{}, "", ValidationError("upload grant lifetime is out of range")
	}
	var idBytes [8]byte
	var secretBytes [32]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		return MediaUploadGrant{}, "", err
	}
	if _, err := rand.Read(secretBytes[:]); err != nil {
		return MediaUploadGrant{}, "", err
	}
	grant := MediaUploadGrant{
		ID: hex.EncodeToString(idBytes[:]), LibraryID: req.LibraryID, PathPrefix: prefix,
		SessionID: req.SessionID, DeviceID: req.DeviceID, ProfileID: req.ProfileID,
		CreatedAt: now.UTC(), ExpiresAt: now.Add(ttl).UTC(),
	}
	secret := hex.EncodeToString(secretBytes[:])
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return MediaUploadGrant{}, "", err
	}
	if _, err := s.visibleLibraryRootsLocked(ctx, req.LibraryID, filter); err != nil {
		return MediaUploadGrant{}, "", err
	}
	if err := s.rejectGrantLibraryLocked(ctx, req.LibraryID); err != nil {
		return MediaUploadGrant{}, "", err
	}
	if _, err := s.catalogW.ExecContext(ctx, `
		INSERT INTO media_upload_grant(id, secret_hash, library_id, path_prefix, session_id,
			device_id, profile_id, created_at_ms, expires_at_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		grant.ID, hashAPITokenSecret(secret), string(grant.LibraryID), grant.PathPrefix,
		string(grant.SessionID), string(grant.DeviceID), string(grant.ProfileID),
		timeToMillis(grant.CreatedAt), timeToMillis(grant.ExpiresAt)); err != nil {
		return MediaUploadGrant{}, "", err
	}
	return grant, mediaUploadGrantPrefix + grant.ID + "_" + secret, nil
}

const mediaUploadGrantColumns = `g.id, g.library_id, g.path_prefix, g.session_id, g.device_id,
	COALESCE(d.name, ''), g.profile_id, g.created_at_ms, g.expires_at_ms, g.last_used_at_ms, g.revoked_at_ms`

// MediaUploadGrants lists every grant, newest first, without secret material.
func (s *Store) MediaUploadGrants(ctx context.Context) ([]MediaUploadGrant, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	rows, err := s.catalogR.QueryContext(ctx, `SELECT `+mediaUploadGrantColumns+`
		FROM media_upload_grant g LEFT JOIN device d ON d.id = g.device_id
		ORDER BY g.created_at_ms DESC, g.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	grants := []MediaUploadGrant{}
	for rows.Next() {
		grant, err := scanMediaUploadGrant(rows)
		if err != nil {
			return nil, err
		}
		grants = append(grants, grant)
	}
	return grants, rows.Err()
}

// RevokeMediaUploadGrant revokes a grant at once; the next verify refuses it.
// Revoking an already revoked grant keeps its first revocation time.
func (s *Store) RevokeMediaUploadGrant(ctx context.Context, id string, now time.Time) (MediaUploadGrant, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return MediaUploadGrant{}, ValidationError("upload grant ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return MediaUploadGrant{}, err
	}
	result, err := s.catalogW.ExecContext(ctx, `
		UPDATE media_upload_grant
		SET revoked_at_ms = CASE WHEN revoked_at_ms = 0 THEN ? ELSE revoked_at_ms END
		WHERE id = ?`, timeToMillis(now), id)
	if err := jobMutationResult(result, err, ValidationError("upload grant not found")); err != nil {
		return MediaUploadGrant{}, err
	}
	return scanMediaUploadGrant(s.catalogR.QueryRowContext(ctx, `SELECT `+mediaUploadGrantColumns+`
		FROM media_upload_grant g LEFT JOIN device d ON d.id = g.device_id WHERE g.id = ?`, id))
}

// VerifyMediaUploadGrant resolves a presented grant token for the session,
// device and Profile presenting it. Every failure is ErrMediaUploadGrantInvalid.
// A successful verify stamps the grant's last use.
func (s *Store) VerifyMediaUploadGrant(ctx context.Context, token string, sessionID SessionID, deviceID DeviceID, profileID ProfileID, now time.Time) (MediaUploadGrant, error) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(token), mediaUploadGrantPrefix)
	id, secret, found := strings.Cut(rest, "_")
	if !ok || !found || len(id) != 16 || len(secret) != 64 || !isLowerHex(id) || !isLowerHex(secret) {
		return MediaUploadGrant{}, ErrMediaUploadGrantInvalid
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return MediaUploadGrant{}, err
	}
	var storedHash string
	err := s.catalogR.QueryRowContext(ctx, `SELECT secret_hash FROM media_upload_grant WHERE id = ?`, id).Scan(&storedHash)
	if errors.Is(err, sql.ErrNoRows) {
		subtle.ConstantTimeCompare([]byte(hashAPITokenSecret("")), []byte(hashAPITokenSecret(secret)))
		return MediaUploadGrant{}, ErrMediaUploadGrantInvalid
	}
	if err != nil {
		return MediaUploadGrant{}, err
	}
	if subtle.ConstantTimeCompare([]byte(storedHash), []byte(hashAPITokenSecret(secret))) != 1 {
		return MediaUploadGrant{}, ErrMediaUploadGrantInvalid
	}
	grant, err := scanMediaUploadGrant(s.catalogR.QueryRowContext(ctx, `SELECT `+mediaUploadGrantColumns+`
		FROM media_upload_grant g LEFT JOIN device d ON d.id = g.device_id WHERE g.id = ?`, id))
	if err != nil {
		return MediaUploadGrant{}, err
	}
	if !grant.Active(now) || grant.SessionID != sessionID || grant.DeviceID != deviceID || grant.ProfileID != profileID {
		return MediaUploadGrant{}, ErrMediaUploadGrantInvalid
	}
	if _, err := s.catalogW.ExecContext(ctx, `UPDATE media_upload_grant SET last_used_at_ms = ? WHERE id = ?`, timeToMillis(now), id); err != nil {
		return MediaUploadGrant{}, err
	}
	grant.LastUsedAt = now.UTC()
	return grant, nil
}

// CreateMediaUploadUnderGrant opens an upload session in the grant's Library,
// marked as the grant's so only it can resume and commit it.
func (s *Store) CreateMediaUploadUnderGrant(ctx context.Context, grant MediaUploadGrant, fileName, relativeDir string, size int64, filter LibraryFilter, now time.Time) (MediaUpload, error) {
	return s.createMediaUpload(ctx, grant.LibraryID, fileName, relativeDir, size, filter, now, &grant)
}

// CommitMediaUploadUnderGrant places an upload the grant staged. destination
// is a folder relative to the grant's prefix under the Library's first root
// (empty means the prefix itself), or an absolute folder inside the prefix
// under any of its roots. A name conflict always keeps both files.
func (s *Store) CommitMediaUploadUnderGrant(ctx context.Context, grant MediaUploadGrant, id, destination string, filter LibraryFilter, now time.Time) (MediaUploadCommit, error) {
	return s.commitMediaUpload(ctx, id, destination, MediaUploadKeepBoth, filter, now, &grant)
}

// rejectGrantLibraryLocked refuses a Library a grant may not write to: an
// unknown, Encrypted or Custodial one.
func (s *Store) rejectGrantLibraryLocked(ctx context.Context, libraryID LibraryID) error {
	var encrypted, custodial bool
	err := s.catalogR.QueryRowContext(ctx, `SELECT encrypted, custodial FROM library WHERE id = ?`, libraryID).Scan(&encrypted, &custodial)
	if errors.Is(err, sql.ErrNoRows) {
		return ValidationError("unknown library")
	}
	if err != nil {
		return err
	}
	if encrypted || custodial {
		return ValidationError("upload grants are unavailable for encrypted or custodial libraries")
	}
	return nil
}

// grantDestinationLocked turns a grant commit's destination into an absolute
// folder: a relative one joins the prefix under the Library's first root.
func (s *Store) grantDestinationLocked(ctx context.Context, grant *MediaUploadGrant, destination string, filter LibraryFilter) (string, error) {
	destination = strings.TrimSpace(destination)
	if filepath.IsAbs(destination) {
		return destination, nil
	}
	sub, err := cleanUploadRelativeDir(destination)
	if err != nil {
		return "", err
	}
	roots, err := s.visibleLibraryRootsLocked(ctx, grant.LibraryID, filter)
	if err != nil {
		return "", err
	}
	return filepath.Join(roots[0], filepath.FromSlash(grant.PathPrefix), filepath.FromSlash(sub)), nil
}

// grantAdmitsFolder reports whether rel, a folder relative to a Library root,
// is the grant's prefix or inside it.
func grantAdmitsFolder(grant *MediaUploadGrant, rel string) bool {
	rel = filepath.ToSlash(rel)
	return rel == grant.PathPrefix || strings.HasPrefix(rel, grant.PathPrefix+"/")
}

func scanMediaUploadGrant(scanner interface{ Scan(dest ...any) error }) (MediaUploadGrant, error) {
	var grant MediaUploadGrant
	var createdAt, expiresAt, lastUsedAt, revokedAt int64
	if err := scanner.Scan(&grant.ID, &grant.LibraryID, &grant.PathPrefix, &grant.SessionID, &grant.DeviceID,
		&grant.DeviceName, &grant.ProfileID, &createdAt, &expiresAt, &lastUsedAt, &revokedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return MediaUploadGrant{}, ValidationError("upload grant not found")
		}
		return MediaUploadGrant{}, err
	}
	grant.CreatedAt = millisToTime(createdAt)
	grant.ExpiresAt = millisToTime(expiresAt)
	if lastUsedAt > 0 {
		grant.LastUsedAt = millisToTime(lastUsedAt)
	}
	if revokedAt > 0 {
		grant.RevokedAt = millisToTime(revokedAt)
	}
	return grant, nil
}
