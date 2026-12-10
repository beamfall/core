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

	staged, err := s.stageBackupIngest(stagingCipher, req.LibraryID, req.PlainReader, req.SizeBytes)
	if err != nil {
		return BackupIngestResult{}, err
	}
	defer wipeAndRemove(staged.path)
	fingerprint, actualSize := staged.fingerprint, staged.size
	if actualSize != req.SizeBytes {
		return BackupIngestResult{}, ValidationError("backup size does not match bytes")
	}
	if req.ExpectedFingerprint != "" && fingerprint != req.ExpectedFingerprint {
		return BackupIngestResult{}, ErrBackupIngestFingerprintMismatch
	}

	ciphertextPath := s.backupIngestCiphertextPath(req.LibraryID, fingerprint)
	deduplicated := false
	createdCiphertext := false
	if _, err := os.Stat(ciphertextPath); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(ciphertextPath), 0o700); err != nil {
			return BackupIngestResult{}, err
		}
		cipherTmp, err := os.CreateTemp(filepath.Dir(ciphertextPath), "."+filepath.Base(ciphertextPath)+".*.partial")
		if err != nil {
			return BackupIngestResult{}, err
		}
		cipherTmpPath := cipherTmp.Name()
		if err := cipherTmp.Close(); err != nil {
			os.Remove(cipherTmpPath)
			return BackupIngestResult{}, err
		}
		if err := os.Remove(cipherTmpPath); err != nil {
			return BackupIngestResult{}, err
		}
		defer os.Remove(cipherTmpPath)
		if err := sealStagedBackupIngest(ctx, stagingCipher, req.LibraryID, staged, cipherTmpPath); err != nil {
			return BackupIngestResult{}, err
		}
		if err := os.Rename(cipherTmpPath, ciphertextPath); err != nil {
			return BackupIngestResult{}, err
		}
		createdCiphertext = true
	} else if err != nil {
		return BackupIngestResult{}, err
	} else {
		deduplicated = true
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

// backupIngestStaged is one upload sealed at rest under a staged identity
// while its sha256 was still unknown.
type backupIngestStaged struct {
	path        string
	objectID    string
	fingerprint string
	size        int64
}

// stageBackupIngest seals the upload bytes into the working directory as they
// stream in, hashing the plaintext on the way, so they never reach disk in
// the clear. It reads at most one byte past expectedSize to detect a body
// longer than declared.
func (s *Store) stageBackupIngest(cipher BackupStagingCipher, libraryID LibraryID, r io.Reader, expectedSize int64) (backupIngestStaged, error) {
	dir := s.backupIngestWorkingDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return backupIngestStaged{}, err
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return backupIngestStaged{}, err
	}
	name := hex.EncodeToString(nonce[:])
	staged := backupIngestStaged{
		path:     filepath.Join(dir, ".backup-upload-"+name+backupIngestStagedSuffix),
		objectID: backupStagedObjectPrefix + "backup-ingest/" + name,
	}
	limit := expectedSize
	if limit < math.MaxInt64 {
		limit++
	}
	hash := sha256.New()
	counter := &byteCounter{}
	src := io.TeeReader(io.LimitReader(r, limit), io.MultiWriter(hash, counter))
	if err := cipher.EncryptMediaObject(libraryID, src, staged.path, staged.objectID); err != nil {
		_ = os.Remove(staged.path)
		return backupIngestStaged{}, err
	}
	staged.fingerprint = hex.EncodeToString(hash.Sum(nil))
	staged.size = counter.n
	return staged, nil
}

// sealStagedBackupIngest re-seals staged bytes under their media identity
// (sha256:<fingerprint>). Decryption authenticates every frame and the
// plaintext is re-hashed, so a staged object that changed on disk fails here.
func sealStagedBackupIngest(ctx context.Context, cipher BackupStagingCipher, libraryID LibraryID, staged backupIngestStaged, ciphertextPath string) error {
	plain, err := cipher.OpenMediaObject(ctx, libraryID, staged.path, staged.objectID)
	if err != nil {
		return err
	}
	defer plain.Close()
	hash := sha256.New()
	counter := &byteCounter{}
	src := io.TeeReader(plain, io.MultiWriter(hash, counter))
	if err := cipher.EncryptMediaObject(libraryID, src, ciphertextPath, "sha256:"+staged.fingerprint); err != nil {
		return err
	}
	if counter.n != staged.size || hex.EncodeToString(hash.Sum(nil)) != staged.fingerprint {
		_ = os.Remove(ciphertextPath)
		return errors.New("staged backup bytes changed before they were sealed")
	}
	return nil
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
