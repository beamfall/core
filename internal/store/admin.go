package store

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// ErrNoAdminPassword means no server admin password has been set yet (first
// run). Distinct from a mismatch so wiring can offer the first-run set path
// without leaking, to a network caller, whether a password exists.
var ErrNoAdminPassword = errors.New("no admin password set")

// ErrAdminPasswordMismatch means the supplied admin password did not verify.
var ErrAdminPasswordMismatch = errors.New("admin password mismatch")

// MinAdminPasswordLength is the fewest characters (Unicode code points) a new
// admin password may have (CORE-1601). It is enforced only where a password is
// set, never on verify, so an older shorter password keeps working until it is
// next changed.
const MinAdminPasswordLength = 8

// ErrAdminPasswordTooShort is the one client-safe refusal for a new admin
// password below MinAdminPasswordLength.
var ErrAdminPasswordTooShort = ValidationError("Admin password must be at least " + strconv.Itoa(MinAdminPasswordLength) + " characters.")

// validateNewAdminPassword applies the rules every new admin password must meet,
// whatever path sets it (setup, Console, reset command, environment).
func validateNewAdminPassword(password string) error {
	if strings.TrimSpace(password) == "" {
		return ValidationError("admin password is required")
	}
	if utf8.RuneCountInString(password) < MinAdminPasswordLength {
		return ErrAdminPasswordTooShort
	}
	return nil
}

// adminCredentialID is the single-row key: one server, one admin password
// (ADR-0007 §4 — household appliance, not enterprise).
const adminCredentialID = "server"

// The admin password is a human-chosen secret (low entropy relative to a
// random token), so a leaked catalog.db must not expose it to an offline
// brute force. It is salted with a random value and stretched with argon2id,
// reusing the reveal-PIN verifier parameters (internal/store/reveal.go). The
// scheme tag lets a future KDF migration verify-and-upgrade in place.
const adminArgon2Prefix = revealArgon2Prefix

// hashAdminPassword derives the scheme-tagged argon2id verifier for password
// under salt. The salt is stored alongside in admin_credential.password_salt.
func hashAdminPassword(ctx context.Context, password string, salt []byte) string {
	key := deriveCredentialKey(ctx, password, salt, revealArgon2Time, revealArgon2Memory, revealArgon2Threads, revealArgon2KeyLen)
	return adminArgon2Prefix + hex.EncodeToString(key)
}

// CheckCredentialDecoy spends the same Argon2id work as an admin password or
// Profile entry PIN check without reading or accepting any stored credential.
func CheckCredentialDecoy(ctx context.Context, credential string) {
	_ = checkCredentialDecoy(ctx, credential)
}

func checkCredentialDecoy(ctx context.Context, credential string) error {
	_, err := deriveCredentialKeyBounded(ctx, credential, nil, revealArgon2Time, revealArgon2Memory, revealArgon2Threads, revealArgon2KeyLen)
	return err
}

// seedAdminCredentialTx writes the server admin-credential verifier inside an
// open seed transaction with a caller-supplied (fixed) salt, so the seeded
// verifier is reproducible across re-seeds. It is used only by the seed path
// (acceptance profile) to plant a known admin password on a non-production
// host — never the random-salt SetAdminPassword. The plaintext password never
// leaves this function; only the salted argon2id verifier is stored.
func seedAdminCredentialTx(ctx context.Context, tx *sql.Tx, password string, salt []byte, now time.Time) error {
	if strings.TrimSpace(password) == "" {
		return ValidationError("admin password is required")
	}
	if len(salt) == 0 {
		return ValidationError("admin salt is required")
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO admin_credential(id, password_hash, password_salt, updated_at_ms)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			password_hash = excluded.password_hash,
			password_salt = excluded.password_salt,
			updated_at_ms = excluded.updated_at_ms`,
		adminCredentialID, hashAdminPassword(ctx, password, salt), salt, timeToMillis(now))
	return err
}

// SetAdminPassword stores the server admin password verifier. Each call mints
// a fresh random salt and clears every open Admin Session window: password
// rotation/reset must force owner re-auth before any stale Console authority
// can continue. Reset is the same write from a
// filesystem-local caller; first-run setup makes the same write inside its
// own transaction (BootstrapOwner). The plaintext password never leaves this
// function.
func (s *Store) SetAdminPassword(ctx context.Context, password string, now time.Time) error {
	credential, err := newAdminCredential(ctx, password)
	if err != nil {
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := credential.writeTx(ctx, tx, now); err != nil {
		return err
	}
	return tx.Commit()
}

// adminCredential is a new admin password's random-salt argon2id verifier,
// derived before any write transaction opens so the KDF never holds the
// writer. It carries no plaintext.
type adminCredential struct {
	verifier string
	salt     []byte
}

// newAdminCredential validates password as a new admin password and derives
// its verifier under a fresh random salt.
func newAdminCredential(ctx context.Context, password string) (adminCredential, error) {
	if err := validateNewAdminPassword(password); err != nil {
		return adminCredential{}, err
	}
	salt := make([]byte, revealSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return adminCredential{}, err
	}
	return adminCredential{verifier: hashAdminPassword(ctx, password, salt), salt: salt}, nil
}

// writeTx stores the verifier inside tx and clears every open Admin Session
// window, as every password set or reset must.
func (c adminCredential) writeTx(ctx context.Context, tx *sql.Tx, now time.Time) error {
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO admin_credential(id, password_hash, password_salt, updated_at_ms)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			password_hash = excluded.password_hash,
			password_salt = excluded.password_salt,
			updated_at_ms = excluded.updated_at_ms`,
		adminCredentialID, c.verifier, c.salt, timeToMillis(now)); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE auth_session SET admin_until_ms = NULL`)
	return err
}

// CreateFirstAdminPassword stores the first server admin password and opens the
// caller's Admin Session window until `until`, in one transaction (CORE-1132).
// It writes only while the caller still qualifies and no password exists: session
// is an unexpired enrolled session bound to profile on a non-revoked Manager
// Device, and profile is the designated owner or, with no owner designated, an
// adult (the rule SetSignInSecurityModeAsOwner applies). The insert never
// replaces a password, so two racing first sets cannot both win. It reports
// false, writing nothing, when the caller does not qualify or a password
// already exists; the plaintext never leaves this function.
func (s *Store) CreateFirstAdminPassword(ctx context.Context, session SessionID, profile ProfileID, password string, now, until time.Time) (bool, error) {
	if session == "" || profile == "" {
		return false, ValidationError("session and profile are required")
	}
	if err := validateNewAdminPassword(password); err != nil {
		return false, err
	}
	salt := make([]byte, revealSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return false, err
	}
	// The KDF runs before the write transaction so the writer is not held for it.
	verifier := hashAdminPassword(ctx, password, salt)
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var qualifies int
	if err := tx.QueryRowContext(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM auth_session AS s
			JOIN device AS d ON d.id = s.device_id
			JOIN profile AS p ON p.id = s.profile_id
			WHERE s.id = ? AND s.profile_id = ?
				AND (s.kind = ? OR s.kind IS NULL OR s.kind = '')
				AND (s.expires_at_ms IS NULL OR s.expires_at_ms > ?)
				AND d.revoked = 0 AND d.role = ?
				AND p.kind = ?
				AND (p.is_owner = 1 OR NOT EXISTS (SELECT 1 FROM profile WHERE is_owner = 1)))`,
		session, profile, SessionKindEnrolled, timeToMillis(now), DeviceRoleManager, ProfileAdult,
	).Scan(&qualifies); err != nil || qualifies == 0 {
		return false, err
	}
	inserted, err := tx.ExecContext(ctx, `
		INSERT INTO admin_credential(id, password_hash, password_salt, updated_at_ms)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(id) DO NOTHING`,
		adminCredentialID, verifier, salt, timeToMillis(now))
	if err != nil {
		return false, err
	}
	if n, err := inserted.RowsAffected(); err != nil || n == 0 {
		return false, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE auth_session SET admin_until_ms = ? WHERE id = ?`, timeToMillis(until), session); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// AdminPasswordSet reports whether a server admin password exists. Used by
// first-run wiring (do we bootstrap from env / present the setup wizard?) — never
// exposed to a network caller as a presence oracle.
func (s *Store) AdminPasswordSet(ctx context.Context) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	var present int
	if err := s.catalogR.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM admin_credential WHERE id = ?`, adminCredentialID).Scan(&present); err != nil {
		return false, err
	}
	return present > 0, nil
}

// VerifyAdminPassword checks a presented admin password against the stored
// verifier in constant time. ErrNoAdminPassword (none set) and
// ErrAdminPasswordMismatch (wrong) are distinct so first-run wiring can branch;
// the network re-auth path must collapse both into one generic failure so a
// caller learns nothing about whether a password exists. Throttling and audit
// are the caller's responsibility, as with reveal/pairing.
func (s *Store) VerifyAdminPassword(ctx context.Context, password string) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	var hash string
	var salt []byte
	err := s.catalogR.QueryRowContext(ctx,
		`SELECT password_hash, password_salt FROM admin_credential WHERE id = ?`, adminCredentialID).Scan(&hash, &salt)
	if errors.Is(err, sql.ErrNoRows) {
		// Spend the KDF anyway so an unset password costs the same as a wrong
		// one — no timing oracle distinguishing "not set" from "wrong".
		if kdfErr := checkCredentialDecoy(ctx, password); kdfErr != nil {
			return kdfErr
		}
		return ErrNoAdminPassword
	}
	if err != nil {
		return err
	}
	key, err := deriveCredentialKeyBounded(ctx, password, salt, revealArgon2Time, revealArgon2Memory, revealArgon2Threads, revealArgon2KeyLen)
	if err != nil {
		return err
	}
	want := adminArgon2Prefix + hex.EncodeToString(key)
	if subtle.ConstantTimeCompare([]byte(hash), []byte(want)) != 1 {
		return ErrAdminPasswordMismatch
	}
	return nil
}

// AdminCredentialStamp identifies the stored admin credential (hash, salt and
// update time) so a caller can read it before verifying a password and have a
// later transaction refuse if a reset replaced the credential in between. It
// is empty when no password is set.
func (s *Store) AdminCredentialStamp(ctx context.Context) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return "", err
	}
	return adminCredentialStampQ(ctx, s.catalogR)
}

type stampRowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func adminCredentialStampQ(ctx context.Context, q stampRowQuerier) (string, error) {
	var hash string
	var salt []byte
	var at int64
	err := q.QueryRowContext(ctx,
		`SELECT password_hash, password_salt, updated_at_ms FROM admin_credential WHERE id = ?`, adminCredentialID).Scan(&hash, &salt, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s:%x:%d", hash, salt, at), nil
}

// SetSessionAdminUntil stamps (or clears, with the zero time) the admin
// authorization window on a session row — the one server-side switch the
// Admin Session reads from, mirroring SetSessionRevealed for the Reveal
// contract. Every Console-op read re-derives admin authorization from this
// timestamp, so expiry and revocation are immediate.
func (s *Store) SetSessionAdminUntil(ctx context.Context, id SessionID, until time.Time) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	var arg any
	if !until.IsZero() {
		arg = timeToMillis(until)
	}
	result, err := s.catalogW.ExecContext(ctx,
		`UPDATE auth_session SET admin_until_ms = ? WHERE id = ?`, arg, id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return errors.New("session not found")
	}
	return nil
}
