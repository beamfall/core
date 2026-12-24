package offlinepack

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Server-issued attestation challenges and durable verified device key
// registration (P1-9).
//
// An attestation challenge that is only the enrollment ID is static: a chain
// captured once replays forever. A device instead asks the server for a nonce
// (POST /api/pack/attestation-challenge), generates its device key with that
// nonce as the attestation challenge, and registers the verified key
// (POST /api/pack/device-key). The nonce is short-lived, single use and bound
// to the (enrollment, Session) that requested it. Once verified, the device
// public key is persisted so subsequent pack builds and retries do not need to
// replay an expiring attestation blob.

const (
	attestationChallengeLifetime = 5 * time.Minute
	attestationChallengeBytes    = 32
	// attestationChallengesPerEnrollment and attestationChallengesTotal bound
	// the outstanding nonces so churn cannot grow memory unboundedly.
	attestationChallengesPerEnrollment = 8
	attestationChallengesTotal         = 4096
)

// RegisteredDeviceKeyAttestation is the sentinel attestation value a client
// (or background build job) may pass after registering its hardware-attested
// key via POST /api/pack/device-key. MultiPlatformAttestationVerifier accepts
// it only when (enrollmentID, publicKey) matches a live record in its
// VerifiedDeviceKeyRegistry.
var RegisteredDeviceKeyAttestation = []byte("BFOP-registered-v1")

var (
	errAttestationChallengeThrottled = errors.New("too many outstanding attestation challenges")
	errAttestationChallengeInvalid   = errors.New("attestation challenge is not a live server-issued nonce")
)

type attestationChallengeEntry struct {
	nonce        [attestationChallengeBytes]byte
	enrollmentID string
	sessionID    string
	expires      time.Time
}

// AttestationChallenges issues and redeems attestation challenge nonces.
type AttestationChallenges struct {
	now func() time.Time

	mu      sync.Mutex
	entries map[[sha256.Size]byte]attestationChallengeEntry
}

// NewAttestationChallenges returns an issuer on the given clock (nil: time.Now).
func NewAttestationChallenges(now func() time.Time) *AttestationChallenges {
	if now == nil {
		now = time.Now
	}
	return &AttestationChallenges{now: now, entries: map[[sha256.Size]byte]attestationChallengeEntry{}}
}

func (c *AttestationChallenges) sweepLocked(now time.Time) {
	for key, entry := range c.entries {
		if !entry.expires.After(now) {
			delete(c.entries, key)
		}
	}
}

// Issue mints a nonce for enrollmentID in sessionID, returned base64url-encoded
// for transport. The attestation challenge is the decoded 32 bytes.
func (c *AttestationChallenges) Issue(enrollmentID, sessionID string) (string, time.Time, error) {
	if enrollmentID == "" || sessionID == "" {
		return "", time.Time{}, errAttestationChallengeInvalid
	}
	var nonce [attestationChallengeBytes]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", time.Time{}, err
	}
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sweepLocked(now)
	outstanding := 0
	for _, entry := range c.entries {
		if entry.enrollmentID == enrollmentID {
			outstanding++
		}
	}
	if outstanding >= attestationChallengesPerEnrollment || len(c.entries) >= attestationChallengesTotal {
		return "", time.Time{}, errAttestationChallengeThrottled
	}
	expires := now.Add(attestationChallengeLifetime)
	c.entries[sha256.Sum256(nonce[:])] = attestationChallengeEntry{
		nonce: nonce, enrollmentID: enrollmentID, sessionID: sessionID, expires: expires,
	}
	return base64.RawURLEncoding.EncodeToString(nonce[:]), expires, nil
}

// Redeem spends challenge for (enrollmentID, sessionID). A nonce presented for
// another enrollment or Session is refused and left alone, so a stranger who
// guesses nothing cannot burn someone else's live nonce.
func (c *AttestationChallenges) Redeem(challenge []byte, enrollmentID, sessionID string) error {
	if len(challenge) != attestationChallengeBytes || enrollmentID == "" || sessionID == "" {
		return errAttestationChallengeInvalid
	}
	key := sha256.Sum256(challenge)
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok || !entry.expires.After(now) {
		delete(c.entries, key)
		return errAttestationChallengeInvalid
	}
	if subtle.ConstantTimeCompare([]byte(entry.enrollmentID), []byte(enrollmentID)) != 1 ||
		subtle.ConstantTimeCompare([]byte(entry.sessionID), []byte(sessionID)) != 1 {
		return errAttestationChallengeInvalid
	}
	delete(c.entries, key)
	return nil
}

// RedeemMatch finds and atomically spends the first live nonce bound to
// (enrollmentID, sessionID) for which match(nonce) returns true. Used by Apple
// App Attest, where the leaf certificate carries SHA256(authData || clientDataHash)
// rather than echoing the challenge bytes in plaintext.
func (c *AttestationChallenges) RedeemMatch(enrollmentID, sessionID string, match func(nonce []byte) bool) error {
	if enrollmentID == "" || sessionID == "" || match == nil {
		return errAttestationChallengeInvalid
	}
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sweepLocked(now)
	for key, entry := range c.entries {
		if subtle.ConstantTimeCompare([]byte(entry.enrollmentID), []byte(enrollmentID)) != 1 ||
			subtle.ConstantTimeCompare([]byte(entry.sessionID), []byte(sessionID)) != 1 {
			continue
		}
		if match(entry.nonce[:]) {
			delete(c.entries, key)
			return nil
		}
	}
	return errAttestationChallengeInvalid
}

type attestationSessionKey struct{}

// WithAttestationSession records the Session registering a device key, so a
// verifier configured with Challenges can bind the nonce to it.
func WithAttestationSession(ctx context.Context, sessionID string) context.Context {
	return context.WithValue(ctx, attestationSessionKey{}, sessionID)
}

func attestationSession(ctx context.Context) string {
	sessionID, _ := ctx.Value(attestationSessionKey{}).(string)
	return sessionID
}

// VerifiedDeviceKey records one hardware-attested device key binding persisted
// after ephemeral challenge verification.
type VerifiedDeviceKey struct {
	EnrollmentID         string    `json:"enrollment_id"`
	PublicKey            []byte    `json:"public_key"`
	DeviceKeyThumbprint  string    `json:"device_key_thumbprint"`
	Platform             string    `json:"platform,omitempty"`
	VerifiedAt           time.Time `json:"verified_at"`
	CertNotAfter         time.Time `json:"cert_not_after,omitempty"`
	AndroidSerials       []string  `json:"android_serials,omitempty"`
	AndroidApplicationID []byte    `json:"android_application_id,omitempty"`
	AndroidRoot          []byte    `json:"android_root,omitempty"`
	Software             bool      `json:"software,omitempty"`
	AppleIdentity        []byte    `json:"apple_identity,omitempty"`
	CustomEvidence       []byte    `json:"custom_evidence,omitempty"`
}

// Only the registration endpoint requests this evidence. It is committed
// together with the key only after challenge redemption succeeds.
type registrationEvidenceKey struct{}

func (rec VerifiedDeviceKey) clone() VerifiedDeviceKey {
	rec.PublicKey = bytes.Clone(rec.PublicKey)
	rec.AndroidSerials = append([]string(nil), rec.AndroidSerials...)
	rec.AndroidApplicationID = bytes.Clone(rec.AndroidApplicationID)
	rec.AndroidRoot = bytes.Clone(rec.AndroidRoot)
	rec.AppleIdentity = bytes.Clone(rec.AppleIdentity)
	rec.CustomEvidence = bytes.Clone(rec.CustomEvidence)
	return rec
}

// VerifiedDeviceKeyRegistry persists verified device keys across server
// restarts in an HMAC-authenticated file (when Path and Key are configured) or
// in memory only (when Path is empty).
type VerifiedDeviceKeyRegistry struct {
	path string
	key  []byte

	mu      sync.RWMutex
	records map[string]VerifiedDeviceKey
}

type persistedDeviceKeys struct {
	V       int                          `json:"v"`
	Records map[string]VerifiedDeviceKey `json:"records"`
	MAC     []byte                       `json:"mac"`
}

// errVerifiedDeviceKeysRejected marks a store that was read but cannot be
// trusted, so reading it again would not help.
var errVerifiedDeviceKeysRejected = errors.New("verified device key store rejected")

// OpenVerifiedDeviceKeyRegistry is NewVerifiedDeviceKeyRegistry for startup: a
// store that is malformed or fails its integrity check (corrupt, or written
// under a key since lost) is moved aside, never deleted, and an empty
// disk-backed registry takes its place; devices then register again. aside is
// where it went. Errors reading or moving the file are returned and leave it in
// place.
func OpenVerifiedDeviceKeyRegistry(path string, key []byte) (reg *VerifiedDeviceKeyRegistry, aside string, err error) {
	reg, err = NewVerifiedDeviceKeyRegistry(path, key)
	if !errors.Is(err, errVerifiedDeviceKeysRejected) {
		return reg, "", err
	}
	aside = fmt.Sprintf("%s.rejected-%d", path, time.Now().UnixNano())
	if renameErr := os.Rename(path, aside); renameErr != nil {
		return nil, "", errors.Join(err, renameErr)
	}
	reg, err = NewVerifiedDeviceKeyRegistry(path, key)
	return reg, aside, err
}

// NewVerifiedDeviceKeyRegistry opens or initializes a verified device key
// registry. When path is non-empty and len(key) >= 16, records are loaded from
// disk if the HMAC validates and written atomically (0600) on every change.
func NewVerifiedDeviceKeyRegistry(path string, key []byte) (*VerifiedDeviceKeyRegistry, error) {
	reg := &VerifiedDeviceKeyRegistry{
		path:    path,
		key:     append([]byte(nil), key...),
		records: map[string]VerifiedDeviceKey{},
	}
	if reg.diskEnabled() {
		if err := reg.load(); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	return reg, nil
}

func (r *VerifiedDeviceKeyRegistry) diskEnabled() bool {
	return r != nil && r.path != "" && len(r.key) >= 16
}

func (r *VerifiedDeviceKeyRegistry) computeMAC(v int, payload []byte) []byte {
	mac := hmac.New(sha256.New, r.key)
	fmt.Fprintf(mac, "beamfall-verified-device-keys\x00%d\x00", v)
	_, _ = mac.Write(payload)
	return mac.Sum(nil)
}

func (r *VerifiedDeviceKeyRegistry) load() error {
	raw, err := os.ReadFile(r.path)
	if err != nil {
		return err
	}
	var doc persistedDeviceKeys
	if err := json.Unmarshal(raw, &doc); err != nil || doc.V != 1 {
		return fmt.Errorf("%w: malformed", errVerifiedDeviceKeysRejected)
	}
	canonical, err := json.Marshal(doc.Records)
	if err != nil {
		return err
	}
	if !hmac.Equal(doc.MAC, r.computeMAC(doc.V, canonical)) {
		return fmt.Errorf("%w: integrity check failed", errVerifiedDeviceKeysRejected)
	}
	if doc.Records != nil {
		r.records = doc.Records
	}
	return nil
}

func (r *VerifiedDeviceKeyRegistry) saveLocked() error {
	if !r.diskEnabled() {
		return nil
	}
	canonical, err := json.Marshal(r.records)
	if err != nil {
		return err
	}
	doc := persistedDeviceKeys{
		V:       1,
		Records: r.records,
		MAC:     r.computeMAC(1, canonical),
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(r.path), 0o700); err != nil {
		return err
	}
	return WriteFileDurably(r.path, out)
}

// WriteFileDurably replaces path with an owner-only file holding data: a crash
// leaves either the old content or all of the new.
func WriteFileDurably(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+strings.TrimPrefix(filepath.Base(path), ".")+"-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }() // nothing left once renamed
	_, writeErr := tmp.Write(data)
	if writeErr == nil {
		writeErr = tmp.Sync()
	}
	if err := errors.Join(writeErr, tmp.Close()); err != nil {
		return err
	}
	if err := os.Chmod(name, 0o600); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	return syncDir(filepath.Dir(path))
}

// syncDir makes the entries of dir durable.
func syncDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil // a directory handle cannot be flushed
	}
	f, err := os.Open(dir) // #nosec G304 -- a server-owned directory
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// Register persists a verified device key binding for rec.EnrollmentID.
func (r *VerifiedDeviceKeyRegistry) Register(rec VerifiedDeviceKey) error {
	if r == nil || rec.EnrollmentID == "" || len(rec.PublicKey) == 0 {
		return errors.New("enrollment ID and public key are required")
	}
	kid, err := DeviceKID(rec.PublicKey)
	if err != nil {
		return err
	}
	rec.DeviceKeyThumbprint = kid
	rec = rec.clone()
	r.mu.Lock()
	defer r.mu.Unlock()
	prev, hadPrev := r.records[rec.EnrollmentID]
	r.records[rec.EnrollmentID] = rec
	if err := r.saveLocked(); err != nil {
		if hadPrev {
			r.records[rec.EnrollmentID] = prev
		} else {
			delete(r.records, rec.EnrollmentID)
		}
		return err
	}
	return nil
}

// Lookup returns the persisted verified device key for enrollmentID, if any.
func (r *VerifiedDeviceKeyRegistry) Lookup(enrollmentID string) (VerifiedDeviceKey, bool) {
	if r == nil || enrollmentID == "" {
		return VerifiedDeviceKey{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	rec, ok := r.records[enrollmentID]
	if !ok {
		return VerifiedDeviceKey{}, false
	}
	return rec.clone(), true
}

// IsVerified reports whether (enrollmentID, publicKey) matches a persisted
// verified registration.
func (r *VerifiedDeviceKeyRegistry) IsVerified(enrollmentID string, publicKey []byte) bool {
	rec, ok := r.Lookup(enrollmentID)
	return ok && len(publicKey) > 0 && bytes.Equal(rec.PublicKey, publicKey)
}

// Revoke removes enrollmentID's verified device key binding from memory and disk.
func (r *VerifiedDeviceKeyRegistry) Revoke(enrollmentID string) error {
	if r == nil || enrollmentID == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	prev, existed := r.records[enrollmentID]
	if !existed {
		return nil
	}
	delete(r.records, enrollmentID)
	if err := r.saveLocked(); err != nil {
		r.records[enrollmentID] = prev
		return err
	}
	return nil
}
