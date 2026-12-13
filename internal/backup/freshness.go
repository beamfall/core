package backup

import (
	"context"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Freshness errors (#231). They are distinct so an operator can tell a rollback
// from a lost or damaged receipt.
var (
	// ErrFreshnessMismatch means the stored object is not the generation the
	// local receipt vouches for: a rolled-back, replaced or downgraded envelope.
	ErrFreshnessMismatch = errors.New("backup: stored envelope does not match the freshness receipt")
	// ErrReceiptMissing means no receipt exists for the backup ID, so a checked
	// restore cannot tell a fresh object from an old one.
	ErrReceiptMissing = errors.New("backup: no freshness receipt for this backup ID; restore historically or adopt the current object")
	// ErrReceiptTampered means the receipt failed authentication.
	ErrReceiptTampered = errors.New("backup: freshness receipt failed authentication")
)

// Freshness reports how a restore treated rollback detection.
type Freshness string

const (
	FreshnessChecked   Freshness = "checked"
	FreshnessUnchecked Freshness = "unchecked"
)

const receiptVersion = 1

var receiptMACInfo = "beamfall backup freshness receipt v1"

// Receipt is the trusted, locally persisted record of the newest backup
// generation for one backup ID. It never lives in the bucket.
type Receipt struct {
	Version        int    `json:"version"`
	BackupID       string `json:"backupID"`
	Generation     uint64 `json:"generation"`
	EnvelopeSHA256 string `json:"envelopeSHA256"`
	MinVersion     int    `json:"minVersion"`
	Adopted        bool   `json:"adopted,omitempty"`
	MAC            string `json:"mac"`
}

// ReceiptStore persists receipts outside the replaceable bucket object.
type ReceiptStore interface {
	// Load returns the stored receipt bytes, or ok=false when none exists.
	Load(ctx context.Context, backupID string) (data []byte, ok bool, err error)
	Save(ctx context.Context, backupID string, data []byte) error
}

// FileReceiptStore keeps one 0600 file per backup ID under Dir.
type FileReceiptStore struct{ Dir string }

func (f FileReceiptStore) path(backupID string) string {
	sum := sha256.Sum256([]byte(backupID))
	return filepath.Join(f.Dir, hex.EncodeToString(sum[:])+".json")
}

func (f FileReceiptStore) Load(_ context.Context, backupID string) ([]byte, bool, error) {
	data, err := os.ReadFile(f.path(backupID))
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("backup: read freshness receipt: %w", err)
	}
	return data, true, nil
}

func (f FileReceiptStore) Save(_ context.Context, backupID string, data []byte) error {
	if err := os.MkdirAll(f.Dir, 0o700); err != nil {
		return fmt.Errorf("backup: create receipt dir: %w", err)
	}
	tmp, err := os.CreateTemp(f.Dir, ".receipt-*")
	if err != nil {
		return fmt.Errorf("backup: write freshness receipt: %w", err)
	}
	defer os.Remove(tmp.Name()) //nolint:errcheck // best-effort cleanup; success renames it away
	if _, err := tmp.Write(data); err != nil {
		tmp.Close() //nolint:errcheck,gosec // write error is returned
		return fmt.Errorf("backup: write freshness receipt: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close() //nolint:errcheck,gosec // sync error is returned
		return fmt.Errorf("backup: sync freshness receipt: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("backup: close freshness receipt: %w", err)
	}
	if err := os.Rename(tmp.Name(), f.path(backupID)); err != nil {
		return fmt.Errorf("backup: commit freshness receipt: %w", err)
	}
	return nil
}

// receiptMACKey derives the receipt authentication key from the public wrap
// key, so the backing-up host (which holds no secret) and a restoring operator
// (who derives the same public key from the Backup Key) agree on it. The MAC
// detects a damaged or hand-edited receipt; the receipt's trust comes from
// being local state the bucket attacker cannot write.
func receiptMACKey(pub PublicWrapKey) ([]byte, error) {
	ikm := append([]byte(pub.String()), pub.HybridBytes()...)
	return hkdf.Key(sha256.New, ikm, nil, receiptMACInfo, 32)
}

func (r Receipt) signedBytes() []byte {
	return fmt.Appendf(nil, "%d|%s|%d|%s|%d|%t", r.Version, r.BackupID, r.Generation, r.EnvelopeSHA256, r.MinVersion, r.Adopted)
}

func sealReceipt(pub PublicWrapKey, r Receipt) ([]byte, error) {
	key, err := receiptMACKey(pub)
	if err != nil {
		return nil, err
	}
	r.Version = receiptVersion
	mac := hmac.New(sha256.New, key)
	mac.Write(r.signedBytes())
	r.MAC = hex.EncodeToString(mac.Sum(nil))
	return json.Marshal(r)
}

func openReceipt(pub PublicWrapKey, backupID string, data []byte) (Receipt, error) {
	var r Receipt
	if err := json.Unmarshal(data, &r); err != nil {
		return Receipt{}, ErrReceiptTampered
	}
	key, err := receiptMACKey(pub)
	if err != nil {
		return Receipt{}, err
	}
	mac := hmac.New(sha256.New, key)
	mac.Write(r.signedBytes())
	got, decErr := hex.DecodeString(r.MAC)
	if decErr != nil || !hmac.Equal(got, mac.Sum(nil)) || r.Version != receiptVersion || r.BackupID != backupID {
		return Receipt{}, ErrReceiptTampered
	}
	return r, nil
}

// FreshnessConfig turns on receipts for a Service.
type FreshnessConfig struct {
	Store ReceiptStore
	// Recipient is the public wrap key the backups are sealed to.
	Recipient PublicWrapKey
}

// WithFreshness returns the Service configured to write and, on Restore, check
// freshness receipts. Without it the Service behaves statelessly as before.
func (s *Service) WithFreshness(cfg FreshnessConfig) *Service {
	c := *s
	c.fresh = &cfg
	return &c
}

// loadReceipt returns the verified receipt, or ok=false when none exists.
func (s *Service) loadReceipt(ctx context.Context, backupID string) (Receipt, bool, error) {
	data, ok, err := s.fresh.Store.Load(ctx, backupID)
	if err != nil || !ok {
		return Receipt{}, false, err
	}
	r, err := openReceipt(s.fresh.Recipient, backupID, data)
	return r, err == nil, err
}

// recordReceipt advances the receipt after a confirmed bucket write.
func (s *Service) recordReceipt(ctx context.Context, backupID, digest string, version int, adopted bool) error {
	prior, ok, err := s.loadReceipt(ctx, backupID)
	if err != nil {
		return err
	}
	next := Receipt{BackupID: backupID, Generation: 1, EnvelopeSHA256: digest, MinVersion: version, Adopted: adopted}
	if ok {
		next.Generation = prior.Generation + 1
		next.MinVersion = max(prior.MinVersion, version)
	}
	data, err := sealReceipt(s.fresh.Recipient, next)
	if err != nil {
		return err
	}
	return s.fresh.Store.Save(ctx, backupID, data)
}

// digestEnvelope copies one BBK1 envelope from src to sink and returns the
// SHA-256 of exactly the bytes copied and the envelope version byte.
func digestEnvelope(ctx context.Context, src io.Reader, sink io.Writer) (digest string, version int, err error) {
	head := make([]byte, bbk1HeaderFixed)
	if _, err := io.ReadFull(src, head); err != nil || string(head[:4]) != bbk1Magic {
		return "", 0, ErrCorrupt
	}
	h := sha256.New()
	w := io.MultiWriter(h, sink)
	if _, err := w.Write(head); err != nil {
		return "", 0, fmt.Errorf("backup: spool ciphertext: %w", err)
	}
	if _, err := copyContext(ctx, w, src); err != nil {
		return "", 0, fmt.Errorf("backup: read ciphertext: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), int(head[4]), nil
}

// requireReceipt returns the verified receipt for backupID, or
// ErrReceiptMissing when none exists.
func (s *Service) requireReceipt(ctx context.Context, backupID string) (Receipt, error) {
	r, ok, err := s.loadReceipt(ctx, backupID)
	if err != nil {
		return Receipt{}, err
	}
	if !ok {
		return Receipt{}, ErrReceiptMissing
	}
	return r, nil
}

// vouchesFor reports whether an envelope with this digest and version byte is
// the generation the receipt records.
func (r Receipt) vouchesFor(digest string, version int) error {
	if version < r.MinVersion || digest != r.EnvelopeSHA256 {
		return fmt.Errorf("%w (receipt generation %d)", ErrFreshnessMismatch, r.Generation)
	}
	return nil
}

// newSpool creates a private (0600, O_EXCL) temporary file for staging
// ciphertext before it is verified and decrypted. cleanup closes and removes it.
func newSpool() (*os.File, func(), error) {
	spool, err := os.CreateTemp("", "beamfall-restore-*")
	if err != nil {
		return nil, nil, fmt.Errorf("backup: create restore spool: %w", err)
	}
	cleanup := func() {
		spool.Close()           //nolint:errcheck,gosec // read-only use; nothing to flush
		os.Remove(spool.Name()) //nolint:errcheck,gosec // best-effort removal of a private temp file
	}
	return spool, cleanup, nil
}

// spoolEnvelope reads the stored envelope for backupID exactly once into a
// private temporary file and returns it rewound, with the digest and version
// of those bytes. Verification and decryption both use the spooled bytes, so a
// bucket object replaced between the two cannot be decrypted unverified
// (CORE-3964). The caller must call the returned cleanup.
func (s *Service) spoolEnvelope(ctx context.Context, backupID string) (spool *os.File, digest string, version int, cleanup func(), err error) {
	rc, err := s.bucket.Get(ctx, bucketKey(backupID))
	if err != nil {
		return nil, "", 0, nil, fmt.Errorf("backup: get ciphertext: %w", err)
	}
	defer rc.Close()
	spool, cleanup, err = newSpool()
	if err != nil {
		return nil, "", 0, nil, err
	}
	digest, version, err = digestEnvelope(ctx, rc, spool)
	if err == nil {
		_, err = spool.Seek(0, io.SeekStart)
	}
	if err != nil {
		cleanup()
		return nil, "", 0, nil, err
	}
	return spool, digest, version, cleanup, nil
}

// restoreChecked verifies the stored object against the receipt and decrypts
// the same bytes it verified; no plaintext is written unless they match.
func (s *Service) restoreChecked(ctx context.Context, key BackupKey, backupID string, dst io.Writer) error {
	r, err := s.requireReceipt(ctx, backupID)
	if err != nil {
		return err
	}
	spool, digest, version, cleanup, err := s.spoolEnvelope(ctx, backupID)
	if err != nil {
		return err
	}
	defer cleanup()
	if err := r.vouchesFor(digest, version); err != nil {
		return err
	}
	_, err = inspectEnvelope(key, backupID, spool, dst)
	return err
}

// RestoreHistorical restores any valid envelope without consulting the
// receipt. It is the explicit operator-intent path for restoring an older
// generation or recovering after the receipt state was lost; it needs only the
// Backup Key and the ciphertext.
func (s *Service) RestoreHistorical(ctx context.Context, key BackupKey, backupID string, dst io.Writer) (Freshness, error) {
	return FreshnessUnchecked, s.restoreUnchecked(ctx, key, backupID, dst)
}

// AdoptCurrent verifies that the stored object decrypts under key and records
// it as the trusted generation, for use after receipt state was lost. It does
// not prove the object is the newest one, so the receipt is marked adopted.
func (s *Service) AdoptCurrent(ctx context.Context, key BackupKey, backupID string) error {
	if s.fresh == nil {
		return errors.New("backup: freshness receipts are not configured")
	}
	defer s.ids.lock(backupID)()
	spool, digest, version, cleanup, err := s.spoolEnvelope(ctx, backupID)
	if err != nil {
		return err
	}
	defer cleanup()
	if _, err := inspectEnvelope(key, backupID, spool, io.Discard); err != nil {
		return err
	}
	return s.recordReceipt(ctx, backupID, digest, version, true)
}
