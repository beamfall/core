package backup

import (
	"bytes"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/hpke"
	"crypto/mlkem"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/beamfall/core/internal/libencrypt"
)

const (
	publicWrapKeySize             = 32
	hybridPublicWrapKeySize       = mlkem.EncapsulationKeySize768 + publicWrapKeySize
	publicWrapKeyFileName         = "backup-wrap-public.key"
	hybridPublicWrapKeyFileName   = "backup-wrap-hybrid-public.key"
	hybridPublicWrapKeyFileMagic  = "BPK2"
	hybridLegacyFence             = hybridPublicWrapKeyFileMagic + "\n"
	hybridPublicWrapKeyFileLength = len(hybridPublicWrapKeyFileMagic) + publicWrapKeySize + hybridPublicWrapKeySize
)

var wrapKeyDerivationInfo = []byte("beamfall backup x25519 recipient v2")
var hybridWrapKeyDerivationInfo = []byte("beamfall backup mlkem768-x25519 recipient v4")

// PublicWrapKey is the non-secret legacy X25519 recipient plus, when
// provisioned, the additive hybrid HPKE recipient used to seal backup DEKs.
// It is the only wrapping key material a running box needs to retain.
type PublicWrapKey struct {
	bytes     [publicWrapKeySize]byte
	hybrid    [hybridPublicWrapKeySize]byte
	hasHybrid bool
}

// ParsePublicWrapKey validates a raw X25519 public wrap key.
func ParsePublicWrapKey(raw []byte) (PublicWrapKey, error) {
	if len(raw) != publicWrapKeySize {
		return PublicWrapKey{}, fmt.Errorf("backup: public wrap key length %d, want %d", len(raw), publicWrapKeySize)
	}
	if _, err := ecdh.X25519().NewPublicKey(raw); err != nil {
		return PublicWrapKey{}, fmt.Errorf("backup: invalid public wrap key: %w", err)
	}
	var key PublicWrapKey
	copy(key.bytes[:], raw)
	return key, nil
}

// Bytes returns a copy of the raw public key bytes.
func (key PublicWrapKey) Bytes() []byte {
	return append([]byte(nil), key.bytes[:]...)
}

// String returns the public key in unpadded base64url form.
func (key PublicWrapKey) String() string {
	return base64.RawURLEncoding.EncodeToString(key.bytes[:])
}

// Fingerprint returns a short stable identifier suitable for archive labels.
func (key PublicWrapKey) Fingerprint() string {
	digest := sha256.Sum256(key.bytes[:])
	return base64.RawURLEncoding.EncodeToString(digest[:12])
}

// HasHybrid reports whether this public recipient also carries the additive
// ML-KEM-768 + X25519 HPKE recipient used by BBK1 v4. Legacy installations
// have only the X25519 recipient until the owner supplies the Backup Key for
// an explicit upgrade.
func (key PublicWrapKey) HasHybrid() bool { return key.hasHybrid }

// HybridBytes returns a copy of the hybrid HPKE recipient. It returns nil for
// a legacy-only public recipient.
func (key PublicWrapKey) HybridBytes() []byte {
	if !key.hasHybrid {
		return nil
	}
	return append([]byte(nil), key.hybrid[:]...)
}

// HybridFingerprint returns a stable non-secret identifier for the complete
// hybrid recipient. It is empty for a legacy-only public recipient.
func (key PublicWrapKey) HybridFingerprint() string {
	if !key.hasHybrid {
		return ""
	}
	digest := sha256.Sum256(key.hybrid[:])
	return base64.RawURLEncoding.EncodeToString(digest[:12])
}

// Equal reports whether both the legacy and optional hybrid recipient
// components are identical. Comparing String alone is insufficient because it
// intentionally retains the legacy X25519 serialization for compatibility.
func (key PublicWrapKey) Equal(other PublicWrapKey) bool {
	return key == other
}

// BackupKey is the user-held Recovery-Key-shaped credential for zero-knowledge
// backup. It is minted locally and normally shown once. The only
// server-side secret persistence permitted is the short-lived bootstrap escrow
// managed by BootstrapEscrow.
// A user with the ciphertext and this key can restore with no server, account,
// subscription, or Beamfall service alive.
//
// BackupKey wraps libencrypt.RecoveryKey: the same 256-bit Crockford-base32
// grouped, checksummed credential shape used for Encrypted-Library recovery.
// The type alias makes the backup API self-documenting.
type BackupKey struct {
	rk libencrypt.RecoveryKey
}

// MintBackupKey generates a fresh random 256-bit BackupKey. The Display string
// is shown once at provisioning and must be saved by the operator — it is not
// stored server-side in recoverable form ("you must save this" gate, ADR-0115 §4).
func MintBackupKey() (BackupKey, error) {
	rk, err := libencrypt.MintRecoveryKey()
	if err != nil {
		return BackupKey{}, err
	}
	return BackupKey{rk: rk}, nil
}

// ParseBackupKey decodes a BackupKey from its display string. It is lenient on
// input: case-insensitive, ignores hyphens/spaces, maps Crockford look-alikes.
// A wrong or truncated key fails with libencrypt.ErrUnwrap (same as a wrong
// Recovery Key — no information about why the parse failed, invariant #5).
func ParseBackupKey(s string) (BackupKey, error) {
	rk, err := libencrypt.ParseRecoveryKey(s)
	if err != nil {
		return BackupKey{}, err
	}
	return BackupKey{rk: rk}, nil
}

// Display returns the grouped, checksummed, human-readable display string (e.g.
// "ABCDE-FGHJK-…-CKSM"). This is what the operator saves at provisioning time.
func (bk BackupKey) Display() string { return bk.rk.Display }

// Bytes returns a copy of the raw 32-byte secret. Callers must not persist or
// log it and may zero the returned copy after use.
func (bk BackupKey) Bytes() []byte { return append([]byte(nil), bk.rk.Bytes()...) }

// PublicWrapKey deterministically derives domain-separated legacy X25519 and
// hybrid ML-KEM-768 + X25519 public recipients from the user-held BackupKey.
// Private key material exists only in this call.
func (bk BackupKey) PublicWrapKey() (PublicWrapKey, error) {
	private, err := bk.x25519PrivateKey()
	if err != nil {
		return PublicWrapKey{}, err
	}
	public, err := ParsePublicWrapKey(private.PublicKey().Bytes())
	if err != nil {
		return PublicWrapKey{}, err
	}
	hybridPrivate, err := bk.hybridPrivateKey()
	if err != nil {
		return PublicWrapKey{}, err
	}
	hybridPublic := hybridPrivate.PublicKey().Bytes()
	if len(hybridPublic) != hybridPublicWrapKeySize {
		return PublicWrapKey{}, fmt.Errorf("backup: hybrid public wrap key length %d, want %d", len(hybridPublic), hybridPublicWrapKeySize)
	}
	copy(public.hybrid[:], hybridPublic)
	public.hasHybrid = true
	return public, nil
}

func (bk BackupKey) x25519PrivateKey() (*ecdh.PrivateKey, error) {
	secret := bk.Bytes()
	if len(secret) != 32 {
		return nil, libencrypt.ErrUnwrap
	}
	defer zero(secret)
	derived, err := hkdf.Key(sha256.New, secret, nil, string(wrapKeyDerivationInfo), 32)
	if err != nil {
		return nil, fmt.Errorf("backup: derive X25519 key: %w", err)
	}
	defer zero(derived)
	private, err := ecdh.X25519().NewPrivateKey(derived)
	if err != nil {
		return nil, fmt.Errorf("backup: derive X25519 key: %w", err)
	}
	return private, nil
}

func (bk BackupKey) hybridPrivateKey() (hpke.PrivateKey, error) {
	secret := bk.Bytes()
	if len(secret) != 32 {
		return nil, libencrypt.ErrUnwrap
	}
	defer zero(secret)
	ikm, err := hkdf.Key(sha256.New, secret, nil, string(hybridWrapKeyDerivationInfo), 32)
	if err != nil {
		return nil, fmt.Errorf("backup: derive hybrid recipient IKM: %w", err)
	}
	defer zero(ikm)
	private, err := hpke.MLKEM768X25519().DeriveKeyPair(ikm)
	if err != nil {
		return nil, fmt.Errorf("backup: derive hybrid recipient: %w", err)
	}
	return private, nil
}

// StorePublicWrapKey atomically stores each public recipient file in dataDir.
// The directory and files are owner-only; no BackupKey or private key is
// persisted. Legacy-only recipients retain their historical serialization;
// hybrid recipients fence that filename so legacy-only binaries fail closed.
func StorePublicWrapKey(dataDir string, key PublicWrapKey) (string, error) {
	if dataDir == "" {
		return "", errors.New("backup: data directory is required")
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return "", fmt.Errorf("backup: create wrap-key directory: %w", err)
	}
	if err := os.Chmod(dataDir, 0o700); err != nil { //nolint:gosec // directories require execute permission; 0700 is owner-only
		return "", fmt.Errorf("backup: secure wrap-key directory: %w", err)
	}
	path := filepath.Join(dataDir, publicWrapKeyFileName)
	hybridPath := filepath.Join(dataDir, hybridPublicWrapKeyFileName)
	encoded := []byte(key.String() + "\n")
	if key.hasHybrid {
		// Fence binaries that predate hybrid recipients. They would otherwise
		// ignore the additive hybrid file, parse the unchanged legacy file, and
		// silently resume classical-only writes after an operator rollback.
		encoded = []byte(hybridLegacyFence + key.String() + "\n")
		hybridDisk := make([]byte, 0, hybridPublicWrapKeyFileLength)
		hybridDisk = append(hybridDisk, hybridPublicWrapKeyFileMagic...)
		hybridDisk = append(hybridDisk, key.bytes[:]...)
		hybridDisk = append(hybridDisk, key.hybrid[:]...)
		if err := storeOwnerOnlyFile(dataDir, hybridPath, ".backup-wrap-hybrid-public-*", hybridDisk); err != nil {
			return "", fmt.Errorf("backup: install hybrid public wrap key: %w", err)
		}
		// Publish and durably order the hybrid file before replacing the legacy
		// recipient. A crash or later legacy-file failure then leaves either the
		// old consistent pair or a mismatched pair that LoadPublicWrapKey rejects;
		// it cannot silently turn a requested hybrid install into legacy-only
		// operation.
		if err := syncDirectory(dataDir); err != nil {
			return "", fmt.Errorf("backup: sync hybrid public wrap key: %w", err)
		}
	} else if _, err := os.Lstat(hybridPath); err == nil {
		return "", errors.New("backup: refusing to replace a hybrid recipient with a legacy-only recipient")
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("backup: inspect hybrid public wrap key: %w", err)
	}
	if err := storeOwnerOnlyFile(dataDir, path, ".backup-wrap-public-*", encoded); err != nil {
		return "", fmt.Errorf("backup: install public wrap key: %w", err)
	}
	if err := syncDirectory(dataDir); err != nil {
		return "", fmt.Errorf("backup: sync public wrap-key directory: %w", err)
	}
	return path, nil
}

func storeOwnerOnlyFile(dataDir, path, pattern string, contents []byte) error {
	tmp, err := os.CreateTemp(dataDir, pattern)
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(contents); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// LoadPublicWrapKey loads the public-only recipient key from dataDir.
func LoadPublicWrapKey(dataDir string) (PublicWrapKey, error) {
	raw, err := os.ReadFile(filepath.Join(dataDir, publicWrapKeyFileName)) //nolint:gosec // fixed filename beneath operator-selected data dir
	if err != nil {
		return PublicWrapKey{}, fmt.Errorf("backup: read public wrap key: %w", err)
	}
	encoded := bytesTrimSpace(raw)
	hybridRequired := bytes.HasPrefix(encoded, []byte(hybridLegacyFence))
	if hybridRequired {
		encoded = bytesTrimSpace(encoded[len(hybridLegacyFence):])
	}
	decoded, err := base64.RawURLEncoding.DecodeString(string(encoded))
	if err != nil {
		return PublicWrapKey{}, fmt.Errorf("backup: decode public wrap key: %w", err)
	}
	key, err := ParsePublicWrapKey(decoded)
	if err != nil {
		return PublicWrapKey{}, err
	}
	hybridDisk, err := os.ReadFile(filepath.Join(dataDir, hybridPublicWrapKeyFileName)) //nolint:gosec // fixed filename beneath operator-selected data dir
	if errors.Is(err, os.ErrNotExist) {
		if hybridRequired {
			return PublicWrapKey{}, errors.New("backup: hybrid public wrap key file is missing")
		}
		return key, nil
	}
	if err != nil {
		return PublicWrapKey{}, fmt.Errorf("backup: read hybrid public wrap key: %w", err)
	}
	if len(hybridDisk) != hybridPublicWrapKeyFileLength || string(hybridDisk[:len(hybridPublicWrapKeyFileMagic)]) != hybridPublicWrapKeyFileMagic {
		return PublicWrapKey{}, errors.New("backup: invalid hybrid public wrap key file")
	}
	offset := len(hybridPublicWrapKeyFileMagic)
	if !bytes.Equal(hybridDisk[offset:offset+publicWrapKeySize], key.bytes[:]) {
		return PublicWrapKey{}, errors.New("backup: hybrid public wrap key does not match legacy recipient")
	}
	hybridRaw := hybridDisk[offset+publicWrapKeySize:]
	if _, err := hpke.MLKEM768X25519().NewPublicKey(hybridRaw); err != nil {
		return PublicWrapKey{}, fmt.Errorf("backup: invalid hybrid public wrap key: %w", err)
	}
	copy(key.hybrid[:], hybridRaw)
	key.hasHybrid = true
	return key, nil
}

// UpgradePublicWrapKey installs the hybrid recipient derived from key without
// changing the existing legacy recipient. It is an explicit, non-destructive
// migration for installations provisioned before BBK1 v4.
func UpgradePublicWrapKey(dataDir string, key BackupKey) (string, error) {
	current, err := LoadPublicWrapKey(dataDir)
	if err != nil {
		return "", err
	}
	upgraded, err := key.PublicWrapKey()
	if err != nil {
		return "", err
	}
	if !bytes.Equal(current.bytes[:], upgraded.bytes[:]) {
		return "", errors.New("backup: supplied key does not match installed public recipient")
	}
	return StorePublicWrapKey(dataDir, upgraded)
}

func bytesTrimSpace(raw []byte) []byte {
	start, end := 0, len(raw)
	for start < end && (raw[start] == ' ' || raw[start] == '\n' || raw[start] == '\r' || raw[start] == '\t') {
		start++
	}
	for end > start && (raw[end-1] == ' ' || raw[end-1] == '\n' || raw[end-1] == '\r' || raw[end-1] == '\t') {
		end--
	}
	return raw[start:end]
}

func zero(b []byte) {
	for i := range b {
		b[i] = 0
	}
}
