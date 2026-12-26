package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Resumable camera-backup upload sessions (CORE-0087, ADR-0045 §2.11).
//
// A session stages one original as ciphertext chunk objects under
// backups/ingest/sessions/<library>/<id>/ (see backup_upload_stage.go), sealed
// under the library key as they stream in, and advances a durable
// committed_bytes cursor in the catalog only after a chunk's bytes have been
// hashed against the client's per-chunk sha256 and synced. Chunks past the
// cursor are never trusted: every touch removes them, so a crash or a dropped
// connection mid-chunk resumes from the last committed offset. Finalize
// decrypts the chunks back into BackupIngest, which re-hashes them against the
// declared sha256 before anything is imported. A sealed library key fails
// every write closed with ErrBackupKeyUnavailable.
const (
	// BackupUploadTTL is how long an untouched session survives. Every
	// committed chunk slides the deadline.
	BackupUploadTTL = 24 * time.Hour
	// BackupUploadMaxSize bounds one original.
	BackupUploadMaxSize int64 = 64 << 30
	// BackupUploadMaxChunk bounds one PUT body.
	BackupUploadMaxChunk int64 = 64 << 20
	// BackupUploadMaxOpenPerProfile bounds abandoned-session sprawl.
	BackupUploadMaxOpenPerProfile = 32

	backupUploadStateOpen     = "open"
	backupUploadStateComplete = "complete"
)

var (
	ErrBackupUploadNotFound         = errors.New("backup upload session not found")
	ErrBackupUploadOffsetConflict   = errors.New("backup upload chunk does not start at the committed offset")
	ErrBackupUploadChecksumMismatch = errors.New("backup upload chunk does not match its sha256")
	ErrBackupUploadIncomplete       = errors.New("backup upload is missing bytes")
	ErrBackupUploadDigestMismatch   = errors.New("backup upload bytes do not match the declared sha256")
	ErrBackupUploadTooLarge         = errors.New("backup upload is larger than the session limit")
	ErrBackupUploadTooMany          = errors.New("too many open backup upload sessions")
)

// BackupUploadSession is one resumable upload's durable state.
type BackupUploadSession struct {
	ID             string
	LibraryID      LibraryID
	ProfileID      ProfileID
	SHA256         string
	SizeBytes      int64
	ContentType    string
	CommittedBytes int64
	Complete       bool
	MediaID        MediaID
	CreatedAt      time.Time
	UpdatedAt      time.Time
	ExpiresAt      time.Time
	// Created is true when CreateBackupUpload made a new session rather than
	// returning an existing one.
	Created bool
	// Deduplicated is true when the original was already in the Library and
	// no bytes needed to move.
	Deduplicated bool
}

// BackupUploadCreate declares one original before its bytes are sent.
type BackupUploadCreate struct {
	LibraryID   LibraryID
	ProfileID   ProfileID
	SHA256      string
	SizeBytes   int64
	ContentType string
	Filter      LibraryFilter
}

// BackupUploadChunk is one contiguous byte range of a session.
type BackupUploadChunk struct {
	Offset int64
	Length int64
	// SHA256 is the lowercase hex digest of exactly these Length bytes.
	SHA256 string
	// Total, when non-zero, is the client's view of the session size and
	// must match it.
	Total int64
	Body  io.Reader
	// Encryptor seals the chunk at rest; it must implement BackupStagingCipher.
	Encryptor BackupIngestEncryptor
}

// BackupUploadFinalize carries the import metadata, supplied only when the
// bytes are complete so the catalog never holds it for an unfinished session.
type BackupUploadFinalize struct {
	Title     string
	Container string
	Codec     string
	Class     MediaClass
	ModTime   time.Time
	Filter    LibraryFilter
	Encryptor BackupIngestEncryptor
	// Inspect, when set, vets the staged bytes before ingest (for example an
	// image header check). An error discards the session: no retry can change
	// bytes that already match their declared sha256.
	Inspect func(io.Reader) error
	// PairingKey and PartRole pair the two halves of a Live Photo across
	// uploads (ADR-0045 amendment A.2.2).
	PairingKey string
	PartRole   string
}

const backupUploadColumns = `id, library_id, profile_id, sha256, size_bytes, content_type,
	committed_bytes, state, media_id, created_at_ms, updated_at_ms, expires_at_ms`

func scanBackupUpload(scanner interface{ Scan(dest ...any) error }) (BackupUploadSession, error) {
	var session BackupUploadSession
	var state string
	var createdMS, updatedMS, expiresMS int64
	if err := scanner.Scan(&session.ID, &session.LibraryID, &session.ProfileID, &session.SHA256,
		&session.SizeBytes, &session.ContentType, &session.CommittedBytes, &state, &session.MediaID,
		&createdMS, &updatedMS, &expiresMS); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return BackupUploadSession{}, ErrBackupUploadNotFound
		}
		return BackupUploadSession{}, err
	}
	session.Complete = state == backupUploadStateComplete
	session.CreatedAt = millisToTime(createdMS)
	session.UpdatedAt = millisToTime(updatedMS)
	session.ExpiresAt = millisToTime(expiresMS)
	return session, nil
}

func normalizeBackupUploadSHA256(value string) (string, bool) {
	value = strings.ToLower(strings.TrimSpace(value))
	if len(value) != sha256.Size*2 {
		return "", false
	}
	if _, err := hex.DecodeString(value); err != nil {
		return "", false
	}
	return value, true
}

func validBackupUploadID(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil && strings.ToLower(id) == id
}

func backupUploadLockKey(id string) string { return "backup-upload:" + id }

func (s *Store) backupUploadLibraryDir(libraryID LibraryID) string {
	return filepath.Join(s.backupUploadRoot(), safeLibraryPathComponent(libraryID))
}

func (s *Store) backupUploadRoot() string {
	return filepath.Join(s.dataDir, "backups", "ingest", "sessions")
}

// CreateBackupUpload opens a session for one original, or returns the
// existing one for the same (library, profile, sha256, size) so a client that
// lost its session ID resumes instead of restarting. An original already in
// the Library comes back complete and Deduplicated with no session to fill.
func (s *Store) CreateBackupUpload(ctx context.Context, req BackupUploadCreate, now time.Time) (BackupUploadSession, error) {
	if req.ProfileID == "" {
		return BackupUploadSession{}, ValidationError("profile-bound backup key is required")
	}
	if req.LibraryID == "" {
		return BackupUploadSession{}, ValidationError("library ID is required")
	}
	digest, ok := normalizeBackupUploadSHA256(req.SHA256)
	if !ok {
		return BackupUploadSession{}, ValidationError("sha256 must be 64 hex characters")
	}
	if req.SizeBytes <= 0 {
		return BackupUploadSession{}, ValidationError("size must be positive")
	}
	if req.SizeBytes > BackupUploadMaxSize {
		return BackupUploadSession{}, ErrBackupUploadTooLarge
	}
	contentType, err := normalizeBackupUploadContentType(req.ContentType)
	if err != nil {
		return BackupUploadSession{}, err
	}
	if s.dataDir == "" {
		return BackupUploadSession{}, errors.New("backup upload requires a data dir")
	}
	if err := s.SweepBackupUploads(ctx, now); err != nil {
		return BackupUploadSession{}, err
	}

	// A concurrent create can insert the identity between the lookup and
	// createMu; looking again then resumes the session it made.
	for attempt := 0; ; attempt++ {
		session, err := s.createBackupUploadOnce(ctx, req, digest, contentType, now)
		if !errors.Is(err, errBackupUploadIdentityMoved) {
			return session, err
		}
		if attempt == 2 {
			return BackupUploadSession{}, ErrBackupUploadOffsetConflict
		}
	}
}

// errBackupUploadIdentityMoved reports that a session for the identity
// appeared or changed after createBackupUploadOnce looked it up.
var errBackupUploadIdentityMoved = errors.New("backup upload identity changed during create")

// backupUploadBeforeCreateLock runs between reading priorID and taking
// backupUploadCreateMu in createBackupUploadOnce; tests set it to exercise a
// concurrent session creation racing with deduplication.
var backupUploadBeforeCreateLock = func() {}

func (s *Store) createBackupUploadOnce(ctx context.Context, req BackupUploadCreate, digest, contentType string, now time.Time) (BackupUploadSession, error) {
	// Take a resumed session's lock first and createMu second, the order
	// session lock, createMu, s.mu. Waiting on a session lock (a chunk still
	// in flight) must never happen under createMu, which would stall every
	// profile's creates behind one slow client. The identity is checked again
	// under createMu below.
	priorID, err := s.backupUploadIdentity(ctx, req.LibraryID, req.ProfileID, digest, req.SizeBytes)
	if err != nil {
		return BackupUploadSession{}, err
	}
	if priorID != "" {
		unlock := lockMediaUpload(backupUploadLockKey(priorID))
		defer unlock()
	}
	backupUploadBeforeCreateLock()
	s.backupUploadCreateMu.Lock()
	defer s.backupUploadCreateMu.Unlock()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return BackupUploadSession{}, err
	}
	library, err := s.backupIngestLibraryLocked(ctx, req.LibraryID, req.Filter)
	if err != nil {
		return BackupUploadSession{}, err
	}
	if !library.Custodial || !library.Encrypted {
		return BackupUploadSession{}, ValidationError("backup upload requires a custodial encrypted library")
	}
	policy, err := s.backupIngestPolicyLocked(ctx, req.ProfileID, req.LibraryID)
	if err != nil {
		return BackupUploadSession{}, err
	}
	if policy.Paused {
		return BackupUploadSession{}, ErrBackupIngestPaused
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, req.LibraryID)
	if err != nil {
		return BackupUploadSession{}, err
	}

	existing, err := scanBackupUpload(s.catalogR.QueryRowContext(ctx, `SELECT `+backupUploadColumns+`
		FROM backup_upload_session
		WHERE library_id = ? AND profile_id = ? AND sha256 = ? AND size_bytes = ?`,
		req.LibraryID, req.ProfileID, digest, req.SizeBytes))
	if err != nil && !errors.Is(err, ErrBackupUploadNotFound) {
		return BackupUploadSession{}, err
	}
	found := err == nil
	nowMS := timeToMillis(now)
	expiresMS := timeToMillis(now.Add(BackupUploadTTL))

	if found && existing.ID != priorID {
		return BackupUploadSession{}, errBackupUploadIdentityMoved
	}
	mediaID, err := backupUploadExistingMedia(ctx, plane.reader, digest, req.SizeBytes)
	if err != nil {
		return BackupUploadSession{}, err
	}
	if mediaID != "" {
		return s.markBackupUploadDeduplicatedLocked(ctx, existing, found, req, digest, contentType, mediaID, now)
	}
	if found {
		if existing.Complete {
			// The ingested original was removed since; start the bytes over.
			if _, err := s.catalogW.ExecContext(ctx, `UPDATE backup_upload_session
				SET state = 'open', media_id = '', committed_bytes = 0, content_type = ?,
				    updated_at_ms = ?, expires_at_ms = ?
				WHERE id = ?`, contentType, nowMS, expiresMS, existing.ID); err != nil {
				return BackupUploadSession{}, err
			}
			if err := os.RemoveAll(s.backupUploadStageDir(existing.LibraryID, existing.ID)); err != nil {
				return BackupUploadSession{}, err
			}
		} else {
			if _, err := s.catalogW.ExecContext(ctx, `UPDATE backup_upload_session
				SET updated_at_ms = ?, expires_at_ms = ? WHERE id = ?`, nowMS, expiresMS, existing.ID); err != nil {
				return BackupUploadSession{}, err
			}
		}
		session, err := s.backupUploadLocked(ctx, req.LibraryID, req.ProfileID, existing.ID)
		if err != nil {
			return BackupUploadSession{}, err
		}
		return s.reconcileBackupUploadPartLocked(ctx, session)
	}

	var openCount int
	if err := s.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM backup_upload_session
		WHERE profile_id = ? AND state = 'open'`, req.ProfileID).Scan(&openCount); err != nil {
		return BackupUploadSession{}, err
	}
	if openCount >= BackupUploadMaxOpenPerProfile {
		return BackupUploadSession{}, ErrBackupUploadTooMany
	}
	if policy.QuotaBytes > 0 {
		currentBytes, err := backupIngestLibraryBytes(ctx, plane.reader)
		if err != nil {
			return BackupUploadSession{}, err
		}
		var reserved int64
		if err := s.catalogR.QueryRowContext(ctx, `SELECT COALESCE(SUM(size_bytes), 0)
			FROM backup_upload_session WHERE library_id = ? AND state = 'open'`, req.LibraryID).Scan(&reserved); err != nil {
			return BackupUploadSession{}, err
		}
		if currentBytes+reserved+req.SizeBytes > policy.QuotaBytes {
			return BackupUploadSession{}, ErrBackupIngestQuotaExceeded
		}
	}
	if err := s.backupIngestHasHeadroom(req.SizeBytes); err != nil {
		return BackupUploadSession{}, err
	}

	var idBytes [16]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		return BackupUploadSession{}, err
	}
	id := hex.EncodeToString(idBytes[:])
	if _, err := s.catalogW.ExecContext(ctx, `INSERT INTO backup_upload_session
		(id, library_id, profile_id, sha256, size_bytes, content_type, committed_bytes, state,
		 media_id, created_at_ms, updated_at_ms, expires_at_ms)
		VALUES (?, ?, ?, ?, ?, ?, 0, 'open', '', ?, ?, ?)`,
		id, req.LibraryID, req.ProfileID, digest, req.SizeBytes, contentType, nowMS, nowMS, expiresMS); err != nil {
		return BackupUploadSession{}, err
	}
	session, err := s.backupUploadLocked(ctx, req.LibraryID, req.ProfileID, id)
	if err != nil {
		return BackupUploadSession{}, err
	}
	session.Created = true
	return session, nil
}

// backupUploadIdentity returns the ID of the session that already holds this
// original's identity, or "".
func (s *Store) backupUploadIdentity(ctx context.Context, libraryID LibraryID, profileID ProfileID, digest string, size int64) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return "", err
	}
	var id string
	err := s.catalogR.QueryRowContext(ctx, `SELECT id FROM backup_upload_session
		WHERE library_id = ? AND profile_id = ? AND sha256 = ? AND size_bytes = ?`,
		libraryID, profileID, digest, size).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// markBackupUploadDeduplicatedLocked records an original that is already in
// the Library. The caller holds s.mu and, for an existing row, its session lock.
func (s *Store) markBackupUploadDeduplicatedLocked(ctx context.Context, existing BackupUploadSession, found bool, req BackupUploadCreate, digest, contentType string, mediaID MediaID, now time.Time) (BackupUploadSession, error) {
	nowMS := timeToMillis(now)
	expiresMS := timeToMillis(now.Add(BackupUploadTTL))
	id := existing.ID
	if found {
		if _, err := s.catalogW.ExecContext(ctx, `UPDATE backup_upload_session
			SET state = 'complete', media_id = ?, committed_bytes = size_bytes,
			    updated_at_ms = ?, expires_at_ms = ?
			WHERE id = ?`, mediaID, nowMS, expiresMS, id); err != nil {
			return BackupUploadSession{}, err
		}
		if err := os.RemoveAll(s.backupUploadStageDir(existing.LibraryID, id)); err != nil {
			return BackupUploadSession{}, err
		}
	} else {
		var idBytes [16]byte
		if _, err := rand.Read(idBytes[:]); err != nil {
			return BackupUploadSession{}, err
		}
		id = hex.EncodeToString(idBytes[:])
		if _, err := s.catalogW.ExecContext(ctx, `INSERT INTO backup_upload_session
			(id, library_id, profile_id, sha256, size_bytes, content_type, committed_bytes, state,
			 media_id, created_at_ms, updated_at_ms, expires_at_ms)
			VALUES (?, ?, ?, ?, ?, ?, ?, 'complete', ?, ?, ?, ?)`,
			id, req.LibraryID, req.ProfileID, digest, req.SizeBytes, contentType, req.SizeBytes,
			mediaID, nowMS, nowMS, expiresMS); err != nil {
			return BackupUploadSession{}, err
		}
	}
	session, err := s.backupUploadLocked(ctx, req.LibraryID, req.ProfileID, id)
	if err != nil {
		return BackupUploadSession{}, err
	}
	session.Deduplicated = true
	return session, nil
}

// backupUploadExistingMedia finds an already-ingested original by content.
func backupUploadExistingMedia(ctx context.Context, db *sql.DB, digest string, size int64) (MediaID, error) {
	var mediaID MediaID
	err := db.QueryRowContext(ctx, `SELECT media_id FROM media_file
		WHERE content_fingerprint = ? AND size_bytes = ? AND missing_at_ms IS NULL
		ORDER BY media_id LIMIT 1`, "sha256:"+digest, size).Scan(&mediaID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return mediaID, err
}

func normalizeBackupUploadContentType(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 255 {
		return "", ValidationError("contentType is required")
	}
	mediaType, _, err := mime.ParseMediaType(value)
	if err != nil || !strings.Contains(mediaType, "/") {
		return "", ValidationError("contentType must be a media type")
	}
	return mediaType, nil
}

func (s *Store) backupUploadLocked(ctx context.Context, libraryID LibraryID, profileID ProfileID, id string) (BackupUploadSession, error) {
	if !validBackupUploadID(id) {
		return BackupUploadSession{}, ErrBackupUploadNotFound
	}
	return scanBackupUpload(s.catalogR.QueryRowContext(ctx, `SELECT `+backupUploadColumns+`
		FROM backup_upload_session WHERE id = ? AND library_id = ? AND profile_id = ?`,
		id, libraryID, profileID))
}

// reconcileBackupUploadPartLocked makes the staged chunks and the cursor
// agree: chunks past the cursor were never acknowledged and are removed, and a
// gap below the cursor (a chunk lost on disk) pulls the cursor back to the end
// of the contiguous prefix so the client resends what is missing. The caller
// holds the session lock.
func (s *Store) reconcileBackupUploadPartLocked(ctx context.Context, session BackupUploadSession) (BackupUploadSession, error) {
	if session.Complete {
		return session, nil
	}
	parts, err := listBackupUploadParts(s.backupUploadStageDir(session.LibraryID, session.ID))
	if err != nil {
		return BackupUploadSession{}, err
	}
	contiguous := int64(0)
	for _, part := range parts {
		if part.offset == contiguous && part.offset+part.length <= session.CommittedBytes {
			contiguous += part.length
			continue
		}
		if err := os.Remove(part.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return BackupUploadSession{}, err
		}
	}
	if contiguous < session.CommittedBytes {
		if _, err := s.catalogW.ExecContext(ctx, `UPDATE backup_upload_session
			SET committed_bytes = ? WHERE id = ? AND state = 'open'`, contiguous, session.ID); err != nil {
			return BackupUploadSession{}, err
		}
		session.CommittedBytes = contiguous
	}
	return session, nil
}

// BackupUpload reports a session's committed offset so a client can resume.
func (s *Store) BackupUpload(ctx context.Context, libraryID LibraryID, profileID ProfileID, id string, now time.Time) (BackupUploadSession, error) {
	if !validBackupUploadID(id) {
		return BackupUploadSession{}, ErrBackupUploadNotFound
	}
	unlock := lockMediaUpload(backupUploadLockKey(id))
	defer unlock()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return BackupUploadSession{}, err
	}
	session, err := s.backupUploadLocked(ctx, libraryID, profileID, id)
	if err != nil {
		return BackupUploadSession{}, err
	}
	if !session.ExpiresAt.After(now) {
		return BackupUploadSession{}, ErrBackupUploadNotFound
	}
	return s.reconcileBackupUploadPartLocked(ctx, session)
}

// AppendBackupUploadChunk commits one chunk. A chunk must start exactly at
// the committed offset; a chunk wholly inside the committed range is an
// idempotent retry when its bytes match what is staged and a conflict
// otherwise. Any failure leaves the cursor where it was.
func (s *Store) AppendBackupUploadChunk(ctx context.Context, libraryID LibraryID, profileID ProfileID, id string, chunk BackupUploadChunk, now time.Time) (BackupUploadSession, error) {
	chunkDigest, ok := normalizeBackupUploadSHA256(chunk.SHA256)
	if !ok {
		return BackupUploadSession{}, ValidationError("chunk sha256 must be 64 hex characters")
	}
	if chunk.Body == nil || chunk.Length <= 0 || chunk.Offset < 0 {
		return BackupUploadSession{}, ValidationError("chunk range is required")
	}
	if chunk.Length > BackupUploadMaxChunk {
		return BackupUploadSession{}, ErrBackupUploadTooLarge
	}
	if !validBackupUploadID(id) {
		return BackupUploadSession{}, ErrBackupUploadNotFound
	}
	if chunk.Encryptor == nil {
		return BackupUploadSession{}, errors.New("backup encryptor is required")
	}
	cipher, err := backupStagingCipher(chunk.Encryptor)
	if err != nil {
		return BackupUploadSession{}, err
	}
	unlock := lockMediaUpload(backupUploadLockKey(id))
	defer unlock()

	session, err := s.openBackupUploadForWrite(ctx, libraryID, profileID, id, now)
	if err != nil {
		return BackupUploadSession{}, err
	}
	if chunk.Total != 0 && chunk.Total != session.SizeBytes {
		return session, ValidationError("chunk total does not match the session size")
	}
	// Compare without adding so a hostile offset near MaxInt64 cannot wrap
	// the end negative and pass as an already committed range.
	if chunk.Offset > session.SizeBytes-chunk.Length {
		return session, ValidationError("chunk extends past the declared size")
	}
	dir := s.backupUploadStageDir(libraryID, id)
	end := chunk.Offset + chunk.Length
	switch {
	case end <= session.CommittedBytes:
		return s.verifyCommittedBackupUploadChunk(ctx, cipher, session, chunk, chunkDigest, now)
	case chunk.Offset != session.CommittedBytes:
		return session, ErrBackupUploadOffsetConflict
	}
	// The spool and the sealed chunk coexist until the spool is removed.
	if err := s.backupIngestHasHeadroom(2 * chunk.Length); err != nil {
		return session, err
	}
	if err := writeBackupUploadPart(cipher, libraryID, dir, id, chunk, chunkDigest); err != nil {
		return session, err
	}
	path := filepath.Join(dir, backupUploadPartName(chunk.Offset, chunk.Length))
	nowMS := timeToMillis(now)
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		_ = os.Remove(path)
		return session, err
	}
	result, err := s.catalogW.ExecContext(ctx, `UPDATE backup_upload_session
		SET committed_bytes = ?, updated_at_ms = ?, expires_at_ms = ?
		WHERE id = ? AND state = 'open' AND committed_bytes = ?`,
		end, nowMS, timeToMillis(now.Add(BackupUploadTTL)), id, session.CommittedBytes)
	if err == nil {
		var n int64
		if n, err = result.RowsAffected(); err == nil && n != 1 {
			err = ErrBackupUploadOffsetConflict
		}
	}
	if err != nil {
		_ = os.Remove(path)
		return session, err
	}
	return s.backupUploadLocked(ctx, libraryID, profileID, id)
}

// openBackupUploadForWrite loads an open, unexpired session and reconciles
// its staged file. The caller holds the session lock; s.mu is released on
// return so chunk bodies stream without blocking the store.
func (s *Store) openBackupUploadForWrite(ctx context.Context, libraryID LibraryID, profileID ProfileID, id string, now time.Time) (BackupUploadSession, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return BackupUploadSession{}, err
	}
	session, err := s.backupUploadLocked(ctx, libraryID, profileID, id)
	if err != nil {
		return BackupUploadSession{}, err
	}
	if !session.ExpiresAt.After(now) {
		return BackupUploadSession{}, ErrBackupUploadNotFound
	}
	if session.Complete {
		return session, ErrBackupUploadOffsetConflict
	}
	return s.reconcileBackupUploadPartLocked(ctx, session)
}

func (s *Store) verifyCommittedBackupUploadChunk(ctx context.Context, cipher BackupStagingCipher, session BackupUploadSession, chunk BackupUploadChunk, chunkDigest string, now time.Time) (BackupUploadSession, error) {
	bodyHash := sha256.New()
	read, err := io.Copy(bodyHash, io.LimitReader(chunk.Body, chunk.Length+1))
	if err != nil {
		return session, err
	}
	if read != chunk.Length {
		return session, ValidationError(fmt.Sprintf("chunk carried %d bytes, range declares %d", read, chunk.Length))
	}
	if hex.EncodeToString(bodyHash.Sum(nil)) != chunkDigest {
		return session, ErrBackupUploadChecksumMismatch
	}
	parts, err := listBackupUploadParts(s.backupUploadStageDir(session.LibraryID, session.ID))
	if err != nil {
		return session, err
	}
	stagedHash := sha256.New()
	if err := readBackupUploadRange(ctx, cipher, session.LibraryID, session.ID, parts, chunk.Offset, chunk.Length, stagedHash); err != nil {
		return session, err
	}
	if !bytes.Equal(stagedHash.Sum(nil), bodyHash.Sum(nil)) {
		return session, ErrBackupUploadOffsetConflict
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return session, err
	}
	if _, err := s.catalogW.ExecContext(ctx, `UPDATE backup_upload_session
		SET updated_at_ms = ?, expires_at_ms = ? WHERE id = ? AND state = 'open'`,
		timeToMillis(now), timeToMillis(now.Add(BackupUploadTTL)), session.ID); err != nil {
		return session, err
	}
	return s.backupUploadLocked(ctx, session.LibraryID, session.ProfileID, session.ID)
}

// FinalizeBackupUpload ingests a fully committed session. The staged bytes
// must hash to the declared sha256; a mismatch discards the session, since no
// resumable state can repair it. Finalizing a complete session returns it
// unchanged.
func (s *Store) FinalizeBackupUpload(ctx context.Context, libraryID LibraryID, profileID ProfileID, id string, fin BackupUploadFinalize, now time.Time) (BackupUploadSession, error) {
	if !validBackupUploadID(id) {
		return BackupUploadSession{}, ErrBackupUploadNotFound
	}
	unlock := lockMediaUpload(backupUploadLockKey(id))
	defer unlock()
	session, err := s.openBackupUploadForWrite(ctx, libraryID, profileID, id, now)
	if session.Complete && errors.Is(err, ErrBackupUploadOffsetConflict) {
		return session, nil
	}
	if err != nil {
		return session, err
	}
	if session.CommittedBytes != session.SizeBytes {
		return session, ErrBackupUploadIncomplete
	}
	if fin.Encryptor == nil {
		return session, errors.New("backup encryptor is required")
	}
	cipher, err := backupStagingCipher(fin.Encryptor)
	if err != nil {
		return session, err
	}
	// Every byte is committed: finish the ingest even if the client hangs up,
	// so a retried finalize finds a complete session instead of redoing it.
	work := context.WithoutCancel(ctx)
	parts, err := listBackupUploadParts(s.backupUploadStageDir(libraryID, id))
	if err != nil {
		return session, err
	}
	if fin.Inspect != nil {
		if err := inspectBackupUploadParts(work, cipher, libraryID, id, parts, fin.Inspect); err != nil {
			// Only a content rejection is final. A transient failure (the
			// library lease, I/O) keeps the bytes so finalize can be retried.
			var validationErr ValidationError
			if !errors.As(err, &validationErr) {
				return session, err
			}
			if discardErr := s.discardBackupUpload(work, session); discardErr != nil {
				return session, errors.Join(err, discardErr)
			}
			return session, err
		}
	}
	part := newBackupUploadPartReader(work, cipher, libraryID, id, parts)
	result, ingestErr := s.BackupIngest(work, BackupIngestRequest{
		LibraryID:           libraryID,
		ProfileID:           profileID,
		Title:               fin.Title,
		Container:           fin.Container,
		Codec:               fin.Codec,
		Class:               fin.Class,
		SizeBytes:           session.SizeBytes,
		ModTime:             fin.ModTime,
		Filter:              fin.Filter,
		Encryptor:           fin.Encryptor,
		PlainReader:         part,
		ExpectedFingerprint: session.SHA256,
		SealDirect:          true,
		PairingKey:          fin.PairingKey,
		PartRole:            fin.PartRole,
	})
	_ = part.Close()
	if errors.Is(ingestErr, ErrBackupIngestFingerprintMismatch) {
		if err := s.discardBackupUpload(work, session); err != nil {
			return session, err
		}
		return session, ErrBackupUploadDigestMismatch
	}
	if ingestErr != nil {
		return session, ingestErr
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return session, err
	}
	if _, err := s.catalogW.ExecContext(work, `UPDATE backup_upload_session
		SET state = 'complete', media_id = ?, updated_at_ms = ?, expires_at_ms = ?
		WHERE id = ?`, result.Media.ID, timeToMillis(now), timeToMillis(now.Add(BackupUploadTTL)), id); err != nil {
		return session, err
	}
	if err := os.RemoveAll(s.backupUploadStageDir(libraryID, id)); err != nil {
		return session, err
	}
	finished, err := s.backupUploadLocked(work, libraryID, profileID, id)
	if err != nil {
		return session, err
	}
	finished.Deduplicated = result.Deduplicated
	return finished, nil
}

func inspectBackupUploadParts(ctx context.Context, cipher BackupStagingCipher, libraryID LibraryID, id string, parts []backupUploadPart, inspect func(io.Reader) error) error {
	reader := newBackupUploadPartReader(ctx, cipher, libraryID, id, parts)
	defer reader.Close()
	return inspect(reader)
}

// CancelBackupUpload drops a session and wipes its staged bytes.
func (s *Store) CancelBackupUpload(ctx context.Context, libraryID LibraryID, profileID ProfileID, id string) error {
	if !validBackupUploadID(id) {
		return ErrBackupUploadNotFound
	}
	unlock := lockMediaUpload(backupUploadLockKey(id))
	defer unlock()
	defer mediaUploadLocks.Delete(backupUploadLockKey(id))
	s.mu.RLock()
	session, err := s.backupUploadLocked(ctx, libraryID, profileID, id)
	if guardErr := s.guardLocked(); guardErr != nil {
		err = guardErr
	}
	s.mu.RUnlock()
	if err != nil {
		return err
	}
	return s.discardBackupUpload(ctx, session)
}

// discardBackupUpload deletes a session row and its staged bytes. The caller
// holds the session lock and not s.mu.
func (s *Store) discardBackupUpload(ctx context.Context, session BackupUploadSession) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	if err := os.RemoveAll(s.backupUploadStageDir(session.LibraryID, session.ID)); err != nil {
		return err
	}
	_, err := s.catalogW.ExecContext(ctx, `DELETE FROM backup_upload_session WHERE id = ?`, session.ID)
	return err
}

// SweepBackupUploads deletes expired sessions with their staged bytes, and
// staged files no session row owns once they are older than the TTL. Create
// runs it on every call and a full backup leaves one complete row per
// re-offered original, so the scan names both states to stay on the
// (state, expires_at_ms) index instead of walking the table.
func (s *Store) SweepBackupUploads(ctx context.Context, now time.Time) error {
	if s.dataDir == "" {
		return nil
	}
	s.mu.RLock()
	if err := s.guardLocked(); err != nil {
		s.mu.RUnlock()
		return err
	}
	rows, err := s.catalogR.QueryContext(ctx, `SELECT `+backupUploadColumns+`
		FROM backup_upload_session
		WHERE state IN ('open', 'complete') AND expires_at_ms <= ?`, timeToMillis(now))
	if err != nil {
		s.mu.RUnlock()
		return err
	}
	var expired []BackupUploadSession
	for rows.Next() {
		session, err := scanBackupUpload(rows)
		if err != nil {
			_ = rows.Close()
			s.mu.RUnlock()
			return err
		}
		expired = append(expired, session)
	}
	err = errors.Join(rows.Err(), rows.Close())
	s.mu.RUnlock()
	if err != nil {
		return err
	}
	var errs []error
	for _, session := range expired {
		errs = append(errs, s.sweepExpiredBackupUpload(ctx, session, now))
	}
	errs = append(errs, s.sweepOrphanBackupUploadParts(ctx, now))
	return errors.Join(errs...)
}

func (s *Store) sweepExpiredBackupUpload(ctx context.Context, session BackupUploadSession, now time.Time) error {
	unlock := lockMediaUpload(backupUploadLockKey(session.ID))
	defer unlock()
	defer mediaUploadLocks.Delete(backupUploadLockKey(session.ID))
	s.mu.RLock()
	current, err := s.backupUploadLocked(ctx, session.LibraryID, session.ProfileID, session.ID)
	if guardErr := s.guardLocked(); guardErr != nil {
		err = guardErr
	}
	s.mu.RUnlock()
	if errors.Is(err, ErrBackupUploadNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if current.ExpiresAt.After(now) {
		return nil // a chunk slid the deadline after the scan
	}
	return s.discardBackupUpload(ctx, current)
}

func (s *Store) sweepOrphanBackupUploadParts(ctx context.Context, now time.Time) error {
	matches, err := filepath.Glob(filepath.Join(s.backupUploadRoot(), "*", "*"))
	if err != nil {
		return err
	}
	var errs []error
	for _, path := range matches {
		id := filepath.Base(path)
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || !validBackupUploadID(id) || now.Sub(info.ModTime()) < BackupUploadTTL {
			continue
		}
		s.mu.RLock()
		if guardErr := s.guardLocked(); guardErr != nil {
			s.mu.RUnlock()
			return guardErr
		}
		var owned int
		err = s.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM backup_upload_session WHERE id = ?`, id).Scan(&owned)
		s.mu.RUnlock()
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if owned == 0 {
			if err := os.RemoveAll(path); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}
