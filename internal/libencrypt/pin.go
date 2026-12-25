package libencrypt

// PIN unlock (CORE-3837). A PIN is low entropy, so it is never stored key
// material on its own and never leaves anything on disk that could unwrap a DEK
// (ADR-0045 §2.4: a stolen disk or the whole box carries no usable key material
// for a passphrase-mode Library).
//
//   - Enrolling a PIN needs an Unsealed passphrase-mode Library and the
//     passphrase or Recovery Key again, checked by unwrapping the bundle: an
//     unlocked Library or an admin session alone is not enough. Auto (KEK)
//     mode is refused, since a disk that holds the KEK would turn the stored
//     record into an offline PIN oracle. P = argon2id(PIN, salt) is
//     persisted only wrapped under a key derived from the Library DEK, so the
//     record is unreadable without the DEK it would unlock.
//   - The live unlock path is an in-memory "arm": the DEK wrapped under
//     HKDF(P || processSecret), where processSecret is 32 random bytes that
//     exist only in this process. A restart drops every arm; the next
//     passphrase or Recovery-Key unseal re-arms the enrolled PIN from the
//     DEK-wrapped record.
//   - Every wrong PIN is counted and throttled with an exponential delay. At
//     pinMaxAttempts the arm and the enrollment are erased, and only the full
//     passphrase or Recovery Key can unseal the Library again.
//   - A Rewrap (passphrase change or key rotation) and Erase drop the PIN.
//
// Accepted risk: while armed, the in-memory arm is only PIN-strength against a
// capture of this process's memory (a core dump or a debugger), because it
// holds the process secret next to the DEK wrapped under it. The DEK itself is
// in memory whenever the Library is unlocked, so such a capture already
// exposes an unlocked Library.

import (
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"sync"
	"time"
)

// pinMaxAttempts is the number of consecutive wrong PINs that erase the PIN.
const pinMaxAttempts = 5

// pinMinDigits / pinMaxDigits bound an accepted PIN (digits only).
const (
	pinMinDigits = 6
	pinMaxDigits = 12
)

const pinEnrollmentVersion = 1

// pinThrottleBase is the delay after the first wrong PIN; it doubles per miss.
const pinThrottleBase = time.Second

// PIN errors. None carries key material or the PIN.
var (
	// ErrPINInvalid rejects a PIN that is not 6 to 12 digits.
	ErrPINInvalid = fmt.Errorf("libencrypt: PIN must be %d to %d digits", pinMinDigits, pinMaxDigits)
	// ErrPINNotEnrolled means the Library has no PIN.
	ErrPINNotEnrolled = errors.New("libencrypt: no PIN is enrolled for this library")
	// ErrPINNotArmed means a PIN is enrolled but this process has not seen the
	// passphrase since it started, so the PIN cannot unseal yet.
	ErrPINNotArmed = errors.New("libencrypt: unseal with the passphrase once after a restart before using the PIN")
	// ErrPINThrottled is returned while the post-failure delay runs.
	ErrPINThrottled = errors.New("libencrypt: too many PIN attempts, wait before trying again")
	// ErrPINLockedOut is returned by the attempt that exhausts the limit; the
	// PIN has been erased.
	ErrPINLockedOut = errors.New("libencrypt: too many wrong PINs; the PIN was removed, unseal with the passphrase")
	// ErrPINNeedsPassphraseMode refuses a PIN on an auto (KEK) mode Library.
	ErrPINNeedsPassphraseMode = errors.New("libencrypt: a PIN needs a passphrase-mode library")
	// ErrPINCredentialRequired means EnrollPIN got neither a passphrase nor a
	// Recovery Key.
	ErrPINCredentialRequired = errors.New("libencrypt: the passphrase or Recovery Key is required to enroll a PIN")
)

// PINIncorrectError is a wrong PIN that still leaves attempts.
type PINIncorrectError struct{ Remaining int }

func (e *PINIncorrectError) Error() string {
	return fmt.Sprintf("libencrypt: incorrect PIN, %d attempts remaining", e.Remaining)
}

// PINStatus is the non-secret PIN state of one Library.
type PINStatus struct {
	Enrolled          bool
	Armed             bool
	AttemptsRemaining int
}

// pinEnrollment is the persisted record: P wrapped under a DEK-derived key plus
// the non-secret argon2id parameters. It is useless without the DEK.
type pinEnrollment struct {
	Version        int    `json:"version"`
	Salt           []byte `json:"salt"`
	Argon2Time     uint32 `json:"argon2Time"`
	Argon2Memory   uint32 `json:"argon2Memory"`
	Argon2Threads  uint8  `json:"argon2Threads"`
	Argon2KeyLen   uint32 `json:"argon2KeyLen"`
	PINKeyUnderDEK []byte `json:"pinKeyUnderDek"`
}

// Bounds on the argon2id parameters read back from a stored enrollment, so an
// edited record cannot make every PIN attempt burn unbounded CPU or memory.
const (
	pinMaxArgon2Time    = 10
	pinMaxArgon2Memory  = 1 << 20 // KiB (1 GiB)
	pinMaxArgon2Threads = 16
)

// saneParams reports whether the stored KDF parameters and salt are within the
// bounds above (the argon2 minimum memory is 8 KiB per thread).
func (e pinEnrollment) saneParams() bool {
	return saneArgon2Params(e.Salt, e.params())
}

func saneArgon2Params(salt []byte, p Argon2Params) bool {
	return len(salt) == saltLen && p.KeyLen == dekLen &&
		p.Time >= 1 && p.Time <= pinMaxArgon2Time &&
		p.Threads >= 1 && p.Threads <= pinMaxArgon2Threads &&
		p.Memory >= 8*uint32(p.Threads) && p.Memory <= pinMaxArgon2Memory
}

func (e pinEnrollment) params() Argon2Params {
	return Argon2Params{Time: e.Argon2Time, Memory: e.Argon2Memory, Threads: e.Argon2Threads, KeyLen: e.Argon2KeyLen}
}

// pinArm is the in-memory unlock path for one Library.
type pinArm struct {
	enrollment  pinEnrollment
	dekUnderPIN []byte
	failures    int
	notBefore   time.Time
}

// pinState is the Manager's in-memory PIN state. secret is generated once per
// process and never persisted.
type pinState struct {
	mu     sync.Mutex
	secret []byte
	arms   map[string]*pinArm
	now    func() time.Time
}

func (s *pinState) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *pinState) processSecret() ([]byte, error) {
	if s.secret == nil {
		b, err := randomBytes(dekLen)
		if err != nil {
			return nil, err
		}
		s.secret = b
	}
	return s.secret, nil
}

// validPIN accepts 6 to 12 ASCII digits.
func validPIN(pin string) bool {
	if len(pin) < pinMinDigits || len(pin) > pinMaxDigits {
		return false
	}
	for i := 0; i < len(pin); i++ {
		if pin[i] < '0' || pin[i] > '9' {
			return false
		}
	}
	return true
}

// pinEnrollKey derives the key that wraps P at rest. It is bound to the DEK, so
// a Rewrap (fresh DEK) leaves an old record unreadable.
func pinEnrollKey(dek []byte, libraryID string) ([]byte, error) {
	return hkdf.Key(sha256.New, dek, nil, "beamfall-libencrypt-pin-enroll-v1:"+libraryID, dekLen)
}

// pinArmKey derives the in-memory wrap key from P and the process secret, so
// a copy of the arm alone (without this process's secret) is useless.
func pinArmKey(p, secret []byte, libraryID string) ([]byte, error) {
	ikm := make([]byte, 0, len(p)+len(secret))
	ikm = append(append(ikm, p...), secret...)
	defer zero(ikm)
	return hkdf.Key(sha256.New, ikm, nil, "beamfall-libencrypt-pin-arm-v1:"+libraryID, dekLen)
}

func (m *Manager) loadPINEnrollment(libraryID string) (pinEnrollment, bool, error) {
	raw, err := m.readOwnerSecret(libraryID, secretKindPIN)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return pinEnrollment{}, false, nil
		}
		return pinEnrollment{}, false, err
	}
	var e pinEnrollment
	if err := json.Unmarshal([]byte(raw), &e); err != nil || e.Version != pinEnrollmentVersion || !e.saneParams() {
		return pinEnrollment{}, false, ErrCorrupt
	}
	return e, true, nil
}

// armPINLocked installs the in-memory arm for libraryID. Caller holds the
// exclusive library lease and owns p and dek (it zeroes them).
func (m *Manager) armPINLocked(libraryID string, e pinEnrollment, p, dek []byte) error {
	m.pin.mu.Lock()
	defer m.pin.mu.Unlock()
	secret, err := m.pin.processSecret()
	if err != nil {
		return err
	}
	key, err := pinArmKey(p, secret, libraryID)
	if err != nil {
		return err
	}
	defer zero(key)
	wrapped, err := aeadWrap(key, dek)
	if err != nil {
		return err
	}
	if m.pin.arms == nil {
		m.pin.arms = map[string]*pinArm{}
	}
	m.pin.arms[libraryID] = &pinArm{enrollment: e, dekUnderPIN: wrapped}
	return nil
}

// EnrollPIN sets (or replaces) the Library's PIN. The Library must be an
// Unsealed passphrase-mode Library, and the caller must present the passphrase
// or the Recovery Key (a non-empty recoveryKey wins), which must unwrap the
// active DEK. A wrong credential fails with ErrUnwrap.
func (m *Manager) EnrollPIN(libraryID, pin, passphrase, recoveryKey string) error {
	if !validPIN(pin) {
		return ErrPINInvalid
	}
	if passphrase == "" && recoveryKey == "" {
		return ErrPINCredentialRequired
	}
	release := m.acquireLibrary(libraryID)
	defer release()
	bundle, err := m.loadBundle(libraryID)
	if err != nil {
		return err
	}
	if bundle.Mode != UnsealModePassphrase {
		return ErrPINNeedsPassphraseMode
	}
	key, err := m.copyActiveKeyLocked(libraryID)
	if err != nil {
		return err
	}
	defer zero(key.dek)
	var proof []byte
	if recoveryKey != "" {
		proof, err = recoveryDEK(bundle, recoveryKey)
	} else {
		proof, err = passphraseDEK(bundle, passphrase)
	}
	if err != nil {
		return err
	}
	defer zero(proof)
	if !constantTimeEqual(proof, key.dek) {
		return ErrUnwrap
	}
	salt, err := randomBytes(saltLen)
	if err != nil {
		return err
	}
	e := pinEnrollment{
		Version: pinEnrollmentVersion, Salt: salt,
		Argon2Time: m.argon2.Time, Argon2Memory: m.argon2.Memory,
		Argon2Threads: m.argon2.Threads, Argon2KeyLen: m.argon2.KeyLen,
	}
	p := derivePassphraseKey(pin, salt, e.params())
	defer zero(p)
	enrollKey, err := pinEnrollKey(key.dek, libraryID)
	if err != nil {
		return err
	}
	defer zero(enrollKey)
	if e.PINKeyUnderDEK, err = aeadWrap(enrollKey, p); err != nil {
		return err
	}
	raw, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if err := m.writeOwnerSecret(libraryID, secretKindPIN, string(raw)); err != nil {
		return err
	}
	return m.armPINLocked(libraryID, e, p, key.dek)
}

// rearmPINLocked re-creates the in-memory arm after a full unseal (passphrase,
// Recovery Key or KEK), resetting the failure count. A record that the current
// DEK cannot open belongs to a retired key generation and is cleared. Errors
// never fail the unseal that triggered the re-arm: the PIN is a convenience.
func (m *Manager) rearmPINLocked(libraryID string) {
	e, ok, err := m.loadPINEnrollment(libraryID)
	if err != nil || !ok {
		if errors.Is(err, ErrCorrupt) {
			_ = m.clearPINLocked(libraryID)
		}
		return
	}
	key, err := m.copyActiveKeyLocked(libraryID)
	if err != nil {
		return
	}
	defer zero(key.dek)
	enrollKey, err := pinEnrollKey(key.dek, libraryID)
	if err != nil {
		return
	}
	defer zero(enrollKey)
	p, err := aeadUnwrap(enrollKey, e.PINKeyUnderDEK)
	if err != nil {
		_ = m.clearPINLocked(libraryID)
		return
	}
	defer zero(p)
	_ = m.armPINLocked(libraryID, e, p, key.dek)
}

// dropPINArm forgets the in-memory arm (the enrollment record is untouched).
func (m *Manager) dropPINArm(libraryID string) {
	m.pin.mu.Lock()
	delete(m.pin.arms, libraryID)
	m.pin.mu.Unlock()
}

// clearPINLocked drops the arm and erases the enrollment record. An absent
// record needs no write.
func (m *Manager) clearPINLocked(libraryID string) error {
	m.dropPINArm(libraryID)
	if _, err := m.secrets.Secret(ownerRef(libraryID, secretKindPIN)); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return m.writeOwnerSecret(libraryID, secretKindPIN, "")
}

// RemovePIN erases the Library's PIN. Removing an absent PIN is success.
func (m *Manager) RemovePIN(libraryID string) error {
	release := m.acquireLibrary(libraryID)
	defer release()
	return m.clearPINLocked(libraryID)
}

// UnlockWithPIN unseals a Sealed Library with its PIN.
func (m *Manager) UnlockWithPIN(libraryID, pin string) error {
	return m.UnlockWithPINPrepared(libraryID, pin, nil)
}

// UnlockWithPINPrepared is UnlockWithPIN with the same prepare hook as the
// other unseal paths (the encrypted DB unseal runs inside the lease). An
// already-Unsealed Library is a no-op.
func (m *Manager) UnlockWithPINPrepared(libraryID, pin string, prepare func(OperationCipher) error) error {
	release := m.acquireLibrary(libraryID)
	defer release()
	bundle, err := m.loadBundle(libraryID)
	if err != nil {
		return err
	}
	if !m.sealedLocked(libraryID) {
		return nil
	}
	arm, err := m.pinArmForAttemptLocked(libraryID)
	if err != nil {
		return err
	}
	if !validPIN(pin) {
		return m.pinFailureLocked(libraryID, arm)
	}
	m.pin.mu.Lock()
	secret, err := m.pin.processSecret()
	m.pin.mu.Unlock()
	if err != nil {
		return err
	}
	p := derivePassphraseKey(pin, arm.enrollment.Salt, arm.enrollment.params())
	defer zero(p)
	key, err := pinArmKey(p, secret, libraryID)
	if err != nil {
		return err
	}
	defer zero(key)
	dek, err := aeadUnwrap(key, arm.dekUnderPIN)
	if err != nil {
		return m.pinFailureLocked(libraryID, arm)
	}
	m.pin.mu.Lock()
	arm.failures, arm.notBefore = 0, time.Time{}
	m.pin.mu.Unlock()
	m.storeDEK(libraryID, dek, bundle.atRestFormat())
	if err := m.runUnsealPrepareLocked(libraryID, prepare); err != nil {
		m.sealLocked(libraryID)
		return err
	}
	return nil
}

// pinArmForAttemptLocked returns the arm when an attempt may run now. The
// persisted enrollment must still exist: erasing it disables the PIN at once.
func (m *Manager) pinArmForAttemptLocked(libraryID string) (*pinArm, error) {
	_, enrolled, err := m.loadPINEnrollment(libraryID)
	if err != nil {
		return nil, err
	}
	m.pin.mu.Lock()
	defer m.pin.mu.Unlock()
	arm := m.pin.arms[libraryID]
	switch {
	case !enrolled:
		delete(m.pin.arms, libraryID)
		return nil, ErrPINNotEnrolled
	case arm == nil:
		return nil, ErrPINNotArmed
	case m.pin.clock().Before(arm.notBefore):
		return nil, ErrPINThrottled
	}
	return arm, nil
}

// pinFailureLocked counts a wrong PIN: it sets the exponential delay, and at
// the limit erases the arm and the enrollment.
func (m *Manager) pinFailureLocked(libraryID string, arm *pinArm) error {
	m.pin.mu.Lock()
	arm.failures++
	failures := arm.failures
	if failures < pinMaxAttempts {
		arm.notBefore = m.pin.clock().Add(pinThrottleBase << (failures - 1))
	}
	m.pin.mu.Unlock()
	if failures >= pinMaxAttempts {
		if err := m.clearPINLocked(libraryID); err != nil {
			return errors.Join(ErrPINLockedOut, err)
		}
		return ErrPINLockedOut
	}
	return &PINIncorrectError{Remaining: pinMaxAttempts - failures}
}

// PINStatus reports whether a PIN is enrolled and usable in this process.
func (m *Manager) PINStatus(libraryID string) (PINStatus, error) {
	release := m.acquireLibraryShared(libraryID)
	defer release()
	_, enrolled, err := m.loadPINEnrollment(libraryID)
	if err != nil {
		return PINStatus{}, err
	}
	m.pin.mu.Lock()
	defer m.pin.mu.Unlock()
	arm := m.pin.arms[libraryID]
	status := PINStatus{Enrolled: enrolled, Armed: enrolled && arm != nil}
	if status.Armed {
		status.AttemptsRemaining = pinMaxAttempts - arm.failures
	}
	return status, nil
}
