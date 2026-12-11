package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const backupIngestMinFreeBytes int64 = 64 << 20

// backupIngestPlainTempPattern names plaintext scratch left by builds that
// staged uploads in the clear; startup still wipes any that remain.
const backupIngestPlainTempPattern = ".backup-upload-*.plain"

// backupIngestStagedSuffix ends an upload staged as ciphertext.
const backupIngestStagedSuffix = ".staged"

var (
	ErrBackupIngestPaused        = errors.New("backup ingest is paused")
	ErrBackupIngestQuotaExceeded = errors.New("backup ingest quota exceeded")
	ErrBackupIngestHeadroom      = errors.New("backup ingest disk headroom exhausted")
	// ErrBackupIngestFingerprintMismatch means the ingested bytes did not hash
	// to the request's ExpectedFingerprint; nothing was encrypted or imported.
	ErrBackupIngestFingerprintMismatch = errors.New("backup ingest bytes do not match the expected sha256")
	// ErrBackupKeyUnavailable means the library key is sealed or missing, so
	// upload bytes cannot be sealed at rest and nothing is staged.
	ErrBackupKeyUnavailable = errors.New("backup library key is unavailable")
	backupIngestSyncPayload = syncTree
	backupIngestSyncParents = syncCreatedParents
)

type BackupIngestEncryptor interface {
	EncryptFile(libraryID, plaintextPath, ciphertextPath string) error
}

// BackupStagingCipher streams media bytes into and out of the library's
// at-rest format (class media-bytes, bound to immutableObjectID, with a fresh
// per-object salt and nonce). Upload bytes reach disk only through it, so a
// backup upload never stages plaintext (CORE-0087). Implementations return an
// error wrapping ErrBackupKeyUnavailable while the library key is sealed or
// missing, and OpenMediaObject must not wait indefinitely for the library
// lease, because callers open it while another object write holds one.
type BackupStagingCipher interface {
	EncryptMediaObject(libraryID LibraryID, src io.Reader, ciphertextPath, immutableObjectID string) error
	OpenMediaObject(ctx context.Context, libraryID LibraryID, ciphertextPath, immutableObjectID string) (io.ReadCloser, error)
}

// backupStagedObjectPrefix marks the identity of bytes staged before their
// sha256 is known, so a staged object can never pass for a media object.
const backupStagedObjectPrefix = "staged:"

func backupStagingCipher(encryptor BackupIngestEncryptor) (BackupStagingCipher, error) {
	cipher, ok := encryptor.(BackupStagingCipher)
	if !ok {
		return nil, errors.New("backup encryptor cannot seal staged bytes at rest")
	}
	return cipher, nil
}

type BackupIngestPolicy struct {
	ProfileID  ProfileID
	LibraryID  LibraryID
	QuotaBytes int64
	Paused     bool
	UpdatedAt  time.Time
}

type BackupIngestRequest struct {
	LibraryID   LibraryID
	ProfileID   ProfileID
	Title       string
	Container   string
	Codec       string
	Class       MediaClass
	SizeBytes   int64
	ModTime     time.Time
	Filter      LibraryFilter
	Encryptor   BackupIngestEncryptor
	PlainReader io.Reader
	// ExpectedFingerprint, when set, is the lowercase hex sha256 the bytes
	// must hash to before anything is encrypted or imported (CORE-0087).
	ExpectedFingerprint string
	// SealDirect seals PlainReader straight to its media object under
	// ExpectedFingerprint, with no staging copy. Set it only when PlainReader
	// is local (staged chunks), since sealing holds the library lease for as
	// long as the reader takes; a mismatch removes what was written.
	SealDirect bool
	// PairingKey and PartRole pair the two halves of a Live Photo across
	// uploads (ADR-0045 amendment A.2.2): see pairBackupPart.
	PairingKey string
	PartRole   string
}

type BackupIngestResult struct {
	Media        Media
	File         MediaFile
	Deduplicated bool
	Fingerprint  string
}

func (s *Store) SetBackupIngestPolicy(ctx context.Context, policy BackupIngestPolicy) error {
	if policy.ProfileID == "" {
		return ValidationError("profile ID is required")
	}
	if policy.LibraryID == "" {
		return ValidationError("library ID is required")
	}
	if policy.QuotaBytes < 0 {
		return ValidationError("quota bytes cannot be negative")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	if _, err := s.catalogW.ExecContext(ctx, `
		INSERT INTO backup_ingest_policy(profile_id, library_id, quota_bytes, paused, updated_at_ms)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(profile_id, library_id) DO UPDATE SET
		  quota_bytes = excluded.quota_bytes,
		  paused = excluded.paused,
		  updated_at_ms = excluded.updated_at_ms
	`, policy.ProfileID, policy.LibraryID, policy.QuotaBytes, boolToInt(policy.Paused), timeToMillis(policy.UpdatedAt)); err != nil {
		return err
	}
	return nil
}

func (s *Store) BackupIngestStatus(ctx context.Context, profileID ProfileID, libraryID LibraryID) (BackupIngestPolicy, error) {
	if profileID == "" || libraryID == "" {
		return BackupIngestPolicy{}, ValidationError("profile ID and library ID are required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return BackupIngestPolicy{}, err
	}
	return s.backupIngestPolicyLocked(ctx, profileID, libraryID)
}

func (s *Store) BackupIngest(ctx context.Context, req BackupIngestRequest) (BackupIngestResult, error) {
	if req.ProfileID == "" {
		return BackupIngestResult{}, ValidationError("profile-bound backup key is required")
	}
	if req.LibraryID == "" {
		return BackupIngestResult{}, ValidationError("library ID is required")
	}
	if req.PlainReader == nil {
		return BackupIngestResult{}, ValidationError("backup bytes are required")
	}
	if req.Encryptor == nil {
		return BackupIngestResult{}, errors.New("backup encryptor is required")
	}
	stagingCipher, cipherErr := backupStagingCipher(req.Encryptor)
	if cipherErr != nil {
		return BackupIngestResult{}, cipherErr
	}
	if req.SizeBytes <= 0 {
		return BackupIngestResult{}, ValidationError("backup size is required")
	}
	if err := normalizeBackupPairing(&req); err != nil {
		return BackupIngestResult{}, err
	}

	s.backupIngestMu.Lock()
	defer s.backupIngestMu.Unlock()

	s.mu.RLock()
	if err := s.guardLocked(); err != nil {
		s.mu.RUnlock()
		return BackupIngestResult{}, err
	}
	library, err := s.backupIngestLibraryLocked(ctx, req.LibraryID, req.Filter)
	if err != nil {
		s.mu.RUnlock()
		return BackupIngestResult{}, err
	}
	if !library.Custodial || !library.Encrypted {
		s.mu.RUnlock()
		return BackupIngestResult{}, ValidationError("backup ingest requires a custodial encrypted library")
	}
	policy, err := s.backupIngestPolicyLocked(ctx, req.ProfileID, req.LibraryID)
	if err != nil {
		s.mu.RUnlock()
		return BackupIngestResult{}, err
	}
	if policy.Paused {
		s.mu.RUnlock()
		return BackupIngestResult{}, ErrBackupIngestPaused
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, req.LibraryID)
	if err != nil {
		s.mu.RUnlock()
		return BackupIngestResult{}, err
	}
	currentBytes, err := backupIngestLibraryBytes(ctx, plane.reader)
	if err != nil {
		s.mu.RUnlock()
		return BackupIngestResult{}, err
	}
	if policy.QuotaBytes > 0 && currentBytes+req.SizeBytes > policy.QuotaBytes {
		s.mu.RUnlock()
		return BackupIngestResult{}, ErrBackupIngestQuotaExceeded
	}
	if err := s.backupIngestHasHeadroom(req.SizeBytes); err != nil {
		s.mu.RUnlock()
		return BackupIngestResult{}, err
	}
	s.mu.RUnlock()

	var (
		fingerprint       string
		ciphertextPath    string
		deduplicated      bool
		createdCiphertext bool
	)
	if req.SealDirect {
		fingerprint, ciphertextPath, deduplicated, createdCiphertext, err = s.sealBackupIngestDirect(stagingCipher, req)
	} else {
		fingerprint, ciphertextPath, deduplicated, createdCiphertext, err = s.sealBackupIngestSpooled(stagingCipher, req)
	}
	if err != nil {
		return BackupIngestResult{}, err
	}
	if err := backupIngestSyncPayload(ciphertextPath); err != nil {
		if createdCiphertext {
			_ = os.Remove(ciphertextPath)
		}
		return BackupIngestResult{}, fmt.Errorf("sync backup ingest ciphertext: %w", err)
	}
	if err := backupIngestSyncParents(s.dataDir, filepath.Dir(ciphertextPath)); err != nil {
		if createdCiphertext {
			_ = os.Remove(ciphertextPath)
		}
		return BackupIngestResult{}, fmt.Errorf("sync backup ingest directories: %w", err)
	}

	// A paired part pairs only when this upload mints its Media; a replay
	// lands on whatever already holds the bytes (see pairBackupPart).
	fresh := false
	if req.PairingKey != "" {
		fresh, err = s.backupIngestFingerprintFresh(ctx, req.LibraryID, "sha256:"+fingerprint)
		if err != nil {
			if createdCiphertext {
				_ = os.Remove(ciphertextPath)
			}
			return BackupIngestResult{}, err
		}
	}
	media, file, err := s.ImportMediaFile(ctx, ImportMediaFile{
		LibraryID:          req.LibraryID,
		Path:               ciphertextPath,
		Title:              firstNonEmpty(strings.TrimSpace(req.Title), "Uploaded Media"),
		Container:          firstNonEmpty(strings.TrimSpace(req.Container), "bin"),
		Codec:              strings.TrimSpace(req.Codec),
		Class:              req.Class,
		ContentFingerprint: "sha256:" + fingerprint,
		SizeBytes:          req.SizeBytes,
		ModTime:            req.ModTime,
	})
	if err != nil {
		if createdCiphertext {
			_ = os.Remove(ciphertextPath)
		}
		return BackupIngestResult{}, err
	}
	if req.PairingKey != "" {
		// The bytes are durable and catalogued from here on, so a pairing
		// failure keeps the ciphertext: a retry dedups onto the single Media.
		media, file, err = s.pairBackupPart(ctx, media, file, req, fresh)
		if err != nil {
			return BackupIngestResult{}, fmt.Errorf("pair backup part: %w", err)
		}
	}
	return BackupIngestResult{
		Media:        media,
		File:         file,
		Deduplicated: deduplicated,
		Fingerprint:  "sha256:" + fingerprint,
	}, nil
}

func (s *Store) backupIngestPolicyLocked(ctx context.Context, profileID ProfileID, libraryID LibraryID) (BackupIngestPolicy, error) {
	var policy BackupIngestPolicy
	var paused int
	var updatedMS int64
	err := s.catalogR.QueryRowContext(ctx, `
		SELECT quota_bytes, paused, updated_at_ms
		FROM backup_ingest_policy
		WHERE profile_id = ? AND library_id = ?
	`, profileID, libraryID).Scan(&policy.QuotaBytes, &paused, &updatedMS)
	if errors.Is(err, sql.ErrNoRows) {
		return BackupIngestPolicy{ProfileID: profileID, LibraryID: libraryID}, nil
	}
	if err != nil {
		return BackupIngestPolicy{}, err
	}
	policy.ProfileID = profileID
	policy.LibraryID = libraryID
	policy.Paused = paused != 0
	policy.UpdatedAt = millisToTime(updatedMS)
	return policy, nil
}

func (s *Store) backupIngestLibraryLocked(ctx context.Context, libraryID LibraryID, filter LibraryFilter) (Library, error) {
	libraries, err := loadLibraries(ctx, s.catalogR)
	if err != nil {
		return Library{}, err
	}
	for _, library := range libraries {
		if library.ID == libraryID && libraryVisible(library, filter) {
			return library, nil
		}
	}
	return Library{}, ValidationError("unknown library")
}

func backupIngestLibraryBytes(ctx context.Context, db *sql.DB) (int64, error) {
	var total int64
	err := db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(size_bytes), 0)
		FROM media_file
		WHERE missing_at_ms IS NULL
	`).Scan(&total)
	return total, err
}

func (s *Store) backupIngestHasHeadroom(sizeBytes int64) error {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(s.dataDir, &stat); err != nil {
		return err
	}
	free := int64(stat.Bavail) * int64(stat.Bsize)
	if free-sizeBytes < backupIngestMinFreeBytes {
		return ErrBackupIngestHeadroom
	}
	return nil
}

// sealBackupIngestSpooled spools bytes whose sha256 is not yet known, then
// seals them under sha256:<fingerprint>. The spool needs no library lease,
// and the seal reads it at disk speed.
func (s *Store) sealBackupIngestSpooled(cipher BackupStagingCipher, req BackupIngestRequest) (fingerprint, ciphertextPath string, deduplicated, created bool, err error) {
	dir := s.backupIngestWorkingDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", false, false, err
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", "", false, false, err
	}
	// The startup sweep removes a spool a crash left behind by this name.
	path := filepath.Join(dir, ".backup-upload-"+hex.EncodeToString(nonce[:])+backupIngestStagedSuffix)
	limit := req.SizeBytes
	if limit < math.MaxInt64 {
		limit++
	}
	hash := sha256.New()
	counter := &byteCounter{}
	spool, err := writeBackupSpool(path, io.TeeReader(io.LimitReader(req.PlainReader, limit), io.MultiWriter(hash, counter)))
	if err != nil {
		return "", "", false, false, err
	}
	defer spool.remove()
	fingerprint = hex.EncodeToString(hash.Sum(nil))
	if counter.n != req.SizeBytes {
		return "", "", false, false, ValidationError("backup size does not match bytes")
	}
	if req.ExpectedFingerprint != "" && fingerprint != req.ExpectedFingerprint {
		return "", "", false, false, ErrBackupIngestFingerprintMismatch
	}
	ciphertextPath, deduplicated, created, err = s.sealBackupIngestObject(req.LibraryID, fingerprint, func(tmpPath string) error {
		plain, err := spool.open()
		if err != nil {
			return err
		}
		defer plain.Close()
		return cipher.EncryptMediaObject(req.LibraryID, plain, tmpPath, "sha256:"+fingerprint)
	})
	return fingerprint, ciphertextPath, deduplicated, created, err
}

// sealBackupIngestDirect seals local bytes whose sha256 the caller already
// knows straight to their media object, hashing on the way. Bytes that do not
// match leave nothing behind. When the object already exists the bytes are
// only hashed, so a dedup still proves the caller holds the same original.
func (s *Store) sealBackupIngestDirect(cipher BackupStagingCipher, req BackupIngestRequest) (fingerprint, ciphertextPath string, deduplicated, created bool, err error) {
	fingerprint = req.ExpectedFingerprint
	if fingerprint == "" {
		return "", "", false, false, errors.New("a direct backup seal needs the expected sha256")
	}
	limit := req.SizeBytes
	if limit < math.MaxInt64 {
		limit++
	}
	hash := sha256.New()
	counter := &byteCounter{}
	src := io.TeeReader(io.LimitReader(req.PlainReader, limit), io.MultiWriter(hash, counter))
	verify := func() error {
		if counter.n != req.SizeBytes {
			return ValidationError("backup size does not match bytes")
		}
		if hex.EncodeToString(hash.Sum(nil)) != fingerprint {
			return ErrBackupIngestFingerprintMismatch
		}
		return nil
	}
	ciphertextPath = s.backupIngestCiphertextPath(req.LibraryID, fingerprint)
	if _, statErr := os.Stat(ciphertextPath); statErr == nil {
		if _, err := io.Copy(io.Discard, src); err != nil {
			return "", "", false, false, err
		}
		if err := verify(); err != nil {
			return "", "", false, false, err
		}
		return fingerprint, ciphertextPath, true, false, nil
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return "", "", false, false, statErr
	}
	ciphertextPath, deduplicated, created, err = s.sealBackupIngestObject(req.LibraryID, fingerprint, func(tmpPath string) error {
		if err := cipher.EncryptMediaObject(req.LibraryID, src, tmpPath, "sha256:"+fingerprint); err != nil {
			return err
		}
		return verify()
	})
	return fingerprint, ciphertextPath, deduplicated, created, err
}

// sealBackupIngestObject writes the media object for fingerprint through seal
// into a temp path and renames it into place. An object that already exists
// is a dedup and seal is not called.
func (s *Store) sealBackupIngestObject(libraryID LibraryID, fingerprint string, seal func(tmpPath string) error) (path string, deduplicated, created bool, err error) {
	path = s.backupIngestCiphertextPath(libraryID, fingerprint)
	if _, err := os.Stat(path); err == nil {
		return path, true, false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", false, false, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", false, false, err
	}
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", false, false, err
	}
	tmpPath := filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+"."+hex.EncodeToString(nonce[:])+".partial")
	defer os.Remove(tmpPath)
	if err := seal(tmpPath); err != nil {
		return "", false, false, err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return "", false, false, err
	}
	return path, false, true, nil
}

type byteCounter struct{ n int64 }

func (c *byteCounter) Write(p []byte) (int, error) {
	c.n += int64(len(p))
	return len(p), nil
}

func (s *Store) backupIngestWorkingDir() string {
	return filepath.Join(s.dataDir, "backups", "ingest", "working")
}

func (s *Store) sweepBackupIngestPlainScratch() error {
	dir := s.backupIngestWorkingDir()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		// Match the fixed scratch patterns against the filename, not its
		// parent path: legacy plaintext scratch and ciphertext staged uploads.
		plain, _ := filepath.Match(backupIngestPlainTempPattern, entry.Name())
		staged, _ := filepath.Match(".backup-upload-*"+backupIngestStagedSuffix, entry.Name())
		if entry.IsDir() || (!plain && !staged) {
			continue
		}
		if err := wipeAndRemove(filepath.Join(dir, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) backupIngestCiphertextPath(libraryID LibraryID, fingerprint string) string {
	prefix := fingerprint
	if len(prefix) > 2 {
		prefix = prefix[:2]
	}
	return filepath.Join(s.dataDir, "backups", "ingest", safeLibraryPathComponent(libraryID), prefix, fingerprint+".libencrypt")
}

func wipeAndRemove(path string) error {
	if path == "" {
		return nil
	}
	info, err := os.Lstat(path)
	if err == nil && info.Mode().IsRegular() {
		if f, openErr := os.OpenFile(path, os.O_WRONLY|syscall.O_NOFOLLOW, 0); openErr == nil {
			_, _ = io.CopyN(f, zeroReader{}, info.Size())
			_ = f.Close()
		}
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 0
	}
	return len(p), nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func backupIngestFingerprintForTest(body []byte) string {
	sum := sha256.Sum256(body)
	return fmt.Sprintf("sha256:%s", hex.EncodeToString(sum[:]))
}
