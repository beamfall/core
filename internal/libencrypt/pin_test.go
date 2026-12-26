package libencrypt

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"
)

const (
	testPIN      = "482916"
	testPINPass  = "a long operator passphrase"
	testPINWrong = "000000"
)

// provisionPINLibrary provisions a passphrase-mode library (left Unsealed) and
// returns its DEK.
func provisionPINLibrary(t *testing.T, m *Manager) []byte {
	t.Helper()
	if _, err := m.Provision(testLib, UnsealModePassphrase, testPINPass); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	dek, err := m.DEK(testLib)
	if err != nil {
		t.Fatalf("DEK: %v", err)
	}
	return dek
}

func TestEnrollPINRequiresUnsealedLibrary(t *testing.T) {
	m, _ := newTestManager()
	provisionPINLibrary(t, m)
	m.Seal(testLib)
	if err := m.EnrollPIN(testLib, testPIN, testPINPass, ""); !errors.Is(err, ErrSealed) {
		t.Fatalf("EnrollPIN on a Sealed library = %v, want ErrSealed", err)
	}
	if err := m.EnrollPIN("never-provisioned", testPIN, testPINPass, ""); !errors.Is(err, ErrNotProvisioned) {
		t.Fatalf("EnrollPIN on an unprovisioned library = %v, want ErrNotProvisioned", err)
	}
}

func TestEnrollPINRejectsShortOrNonDigitPIN(t *testing.T) {
	m, _ := newTestManager()
	provisionPINLibrary(t, m)
	for _, pin := range []string{"", "12345", "12345a", "1234567890123", " 123456"} {
		if err := m.EnrollPIN(testLib, pin, testPINPass, ""); !errors.Is(err, ErrPINInvalid) {
			t.Fatalf("EnrollPIN(%q) = %v, want ErrPINInvalid", pin, err)
		}
	}
}

func TestUnlockWithPINRestoresTheSameDEK(t *testing.T) {
	m, _ := newTestManager()
	want := provisionPINLibrary(t, m)
	if err := m.EnrollPIN(testLib, testPIN, testPINPass, ""); err != nil {
		t.Fatalf("EnrollPIN: %v", err)
	}
	m.Seal(testLib)
	if err := m.UnlockWithPIN(testLib, testPIN); err != nil {
		t.Fatalf("UnlockWithPIN: %v", err)
	}
	got, err := m.DEK(testLib)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("DEK after PIN unlock = %x, %v; want the provisioned DEK", got, err)
	}
	status, err := m.PINStatus(testLib)
	if err != nil || status != (PINStatus{Enrolled: true, Armed: true, AttemptsRemaining: pinMaxAttempts}) {
		t.Fatalf("PINStatus = %+v, %v", status, err)
	}
}

func TestWrongPINCountsDownThrottlesAndWipesAtTheLimit(t *testing.T) {
	if pinMaxAttempts != 5 {
		t.Fatalf("pinMaxAttempts = %d, want 5 (CORE-3837 acceptance)", pinMaxAttempts)
	}
	m, store := newTestManager()
	provisionPINLibrary(t, m)
	if err := m.EnrollPIN(testLib, testPIN, testPINPass, ""); err != nil {
		t.Fatalf("EnrollPIN: %v", err)
	}
	now := time.Unix(1_800_000_000, 0)
	m.pin.now = func() time.Time { return now }
	m.Seal(testLib)
	for remaining := pinMaxAttempts - 1; remaining > 0; remaining-- {
		var incorrect *PINIncorrectError
		if err := m.UnlockWithPIN(testLib, testPINWrong); !errors.As(err, &incorrect) || incorrect.Remaining != remaining {
			t.Fatalf("wrong PIN = %v, want %d attempts remaining", err, remaining)
		}
		// The correct PIN is refused during the delay and does not reset it.
		if err := m.UnlockWithPIN(testLib, testPIN); !errors.Is(err, ErrPINThrottled) {
			t.Fatalf("attempt inside the delay = %v, want ErrPINThrottled", err)
		}
		now = now.Add(time.Minute)
	}
	if err := m.UnlockWithPIN(testLib, testPINWrong); !errors.Is(err, ErrPINLockedOut) {
		t.Fatalf("final wrong PIN = %v, want ErrPINLockedOut", err)
	}
	if !m.Sealed(testLib) {
		t.Fatal("library must stay Sealed after wrong PINs")
	}
	if err := m.UnlockWithPIN(testLib, testPIN); !errors.Is(err, ErrPINNotEnrolled) {
		t.Fatalf("correct PIN after lockout = %v, want ErrPINNotEnrolled", err)
	}
	if _, err := store.Secret(ownerRef(testLib, secretKindPIN)); err == nil {
		t.Fatal("lockout must erase the persisted PIN enrollment")
	}
	if err := m.PassphraseUnseal(testLib, testPINPass); err != nil {
		t.Fatalf("passphrase still unseals after a PIN lockout: %v", err)
	}
}

func TestPINAttemptWithMalformedInputCounts(t *testing.T) {
	m, _ := newTestManager()
	provisionPINLibrary(t, m)
	if err := m.EnrollPIN(testLib, testPIN, testPINPass, ""); err != nil {
		t.Fatalf("EnrollPIN: %v", err)
	}
	m.Seal(testLib)
	var incorrect *PINIncorrectError
	if err := m.UnlockWithPIN(testLib, "abc"); !errors.As(err, &incorrect) || incorrect.Remaining != pinMaxAttempts-1 {
		t.Fatalf("malformed PIN = %v, want a counted failure", err)
	}
}

func TestRewrapInvalidatesPIN(t *testing.T) {
	m, store := newTestManager()
	provisionPINLibrary(t, m)
	if err := m.EnrollPIN(testLib, testPIN, testPINPass, ""); err != nil {
		t.Fatalf("EnrollPIN: %v", err)
	}
	if _, err := m.Rewrap(testLib, UnsealModePassphrase, "a changed operator passphrase", func(RewrapCipher) error { return nil }); err != nil {
		t.Fatalf("Rewrap: %v", err)
	}
	if _, err := store.Secret(ownerRef(testLib, secretKindPIN)); err == nil {
		t.Fatal("a passphrase change must erase the PIN enrollment")
	}
	m.Seal(testLib)
	if err := m.UnlockWithPIN(testLib, testPIN); !errors.Is(err, ErrPINNotEnrolled) {
		t.Fatalf("PIN after passphrase change = %v, want ErrPINNotEnrolled", err)
	}
}

// TestFailedRewrapPreservesEnrolledPIN: a rotation that fails before commit
// leaves the old DEK in force, so the PIN enrolled under it must survive and
// still unlock the Library (CORE-5052).
func TestFailedRewrapPreservesEnrolledPIN(t *testing.T) {
	m, store := newTestManager()
	want := provisionPINLibrary(t, m)
	if err := m.EnrollPIN(testLib, testPIN, testPINPass, ""); err != nil {
		t.Fatalf("EnrollPIN: %v", err)
	}
	boom := errors.New("rewrite failed")
	if _, err := m.Rewrap(testLib, UnsealModePassphrase, "a changed operator passphrase", func(RewrapCipher) error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("Rewrap error = %v, want %v", err, boom)
	}
	if v, err := store.Secret(ownerRef(testLib, secretKindPIN)); err != nil || v == "" {
		t.Fatalf("a failed rewrap erased the PIN enrollment: %q, %v", v, err)
	}
	m.Seal(testLib)
	if err := m.UnlockWithPIN(testLib, testPIN); err != nil {
		t.Fatalf("UnlockWithPIN after a failed rewrap = %v, want success", err)
	}
	got, err := m.DEK(testLib)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("DEK after PIN unlock = %x, %v; want the unchanged DEK", got, err)
	}
}

// TestPINNeedsPassphraseAfterRestart: a fresh process over the same secure
// store (everything on disk) cannot unlock with the PIN until the passphrase
// re-arms it, and then the enrolled PIN works without re-enrolling.
func TestPINNeedsPassphraseAfterRestart(t *testing.T) {
	m, store := newTestManager()
	want := provisionPINLibrary(t, m)
	if err := m.EnrollPIN(testLib, testPIN, testPINPass, ""); err != nil {
		t.Fatalf("EnrollPIN: %v", err)
	}
	raw, err := store.Secret(ownerRef(testLib, secretKindPIN))
	if err != nil || strings.Contains(raw, testPIN) {
		t.Fatalf("persisted enrollment = %q, %v; want a record without the PIN", raw, err)
	}
	restarted := NewManagerWithParams(store, TestArgon2Params)
	if status, _ := restarted.PINStatus(testLib); !status.Enrolled || status.Armed {
		t.Fatalf("PINStatus after restart = %+v, want enrolled and not armed", status)
	}
	if err := restarted.UnlockWithPIN(testLib, testPIN); !errors.Is(err, ErrPINNotArmed) {
		t.Fatalf("PIN after restart = %v, want ErrPINNotArmed", err)
	}
	if !restarted.Sealed(testLib) {
		t.Fatal("restart must leave the passphrase library Sealed")
	}
	if err := restarted.PassphraseUnseal(testLib, testPINPass); err != nil {
		t.Fatalf("PassphraseUnseal: %v", err)
	}
	restarted.Seal(testLib)
	if err := restarted.UnlockWithPIN(testLib, testPIN); err != nil {
		t.Fatalf("PIN after the passphrase re-armed it: %v", err)
	}
	if got, _ := restarted.DEK(testLib); !bytes.Equal(got, want) {
		t.Fatal("re-armed PIN unlocked a different DEK")
	}
}

func TestRemovePINAndEraseDropTheEnrollment(t *testing.T) {
	m, store := newTestManager()
	provisionPINLibrary(t, m)
	if err := m.EnrollPIN(testLib, testPIN, testPINPass, ""); err != nil {
		t.Fatalf("EnrollPIN: %v", err)
	}
	if err := m.RemovePIN(testLib); err != nil {
		t.Fatalf("RemovePIN: %v", err)
	}
	m.Seal(testLib)
	if err := m.UnlockWithPIN(testLib, testPIN); !errors.Is(err, ErrPINNotEnrolled) {
		t.Fatalf("PIN after RemovePIN = %v, want ErrPINNotEnrolled", err)
	}
	if err := m.PassphraseUnseal(testLib, testPINPass); err != nil {
		t.Fatalf("PassphraseUnseal: %v", err)
	}
	if err := m.EnrollPIN(testLib, testPIN, testPINPass, ""); err != nil {
		t.Fatalf("re-EnrollPIN: %v", err)
	}
	if err := m.Erase(testLib); err != nil {
		t.Fatalf("Erase: %v", err)
	}
	if _, err := store.Secret(ownerRef(testLib, secretKindPIN)); err == nil {
		t.Fatal("Erase must remove the PIN enrollment")
	}
}

func TestEnrollPINRequiresTheCurrentPassphraseOrRecoveryKey(t *testing.T) {
	m, _ := newTestManager()
	rk, err := m.Provision(testLib, UnsealModePassphrase, testPINPass)
	if err != nil {
		t.Fatalf("Provision: %v", err)
	}
	if err := m.EnrollPIN(testLib, testPIN, "", ""); !errors.Is(err, ErrPINCredentialRequired) {
		t.Fatalf("EnrollPIN without a credential = %v, want ErrPINCredentialRequired", err)
	}
	if err := m.EnrollPIN(testLib, testPIN, "not the passphrase", ""); !errors.Is(err, ErrUnwrap) {
		t.Fatalf("EnrollPIN with a wrong passphrase = %v, want ErrUnwrap", err)
	}
	if status, _ := m.PINStatus(testLib); status.Enrolled {
		t.Fatalf("PINStatus after refused enrolls = %+v, want not enrolled", status)
	}
	if err := m.EnrollPIN(testLib, testPIN, "", rk.Display); err != nil {
		t.Fatalf("EnrollPIN with the Recovery Key: %v", err)
	}
	m.Seal(testLib)
	if err := m.UnlockWithPIN(testLib, testPIN); err != nil {
		t.Fatalf("UnlockWithPIN after a Recovery-Key enroll: %v", err)
	}
}

func TestEnrollPINRefusesAutoModeLibrary(t *testing.T) {
	m, _ := newTestManager()
	if _, err := m.Provision(testLib, UnsealModeAuto, ""); err != nil {
		t.Fatalf("Provision auto: %v", err)
	}
	if err := m.EnrollPIN(testLib, testPIN, testPINPass, ""); !errors.Is(err, ErrPINNeedsPassphraseMode) {
		t.Fatalf("EnrollPIN on an auto-mode library = %v, want ErrPINNeedsPassphraseMode", err)
	}
}

func TestPINEnrollmentWithOutOfBoundsKDFParamsIsCleared(t *testing.T) {
	m, store := newTestManager()
	provisionPINLibrary(t, m)
	if err := m.EnrollPIN(testLib, testPIN, testPINPass, ""); err != nil {
		t.Fatalf("EnrollPIN: %v", err)
	}
	ref := ownerRef(testLib, secretKindPIN)
	raw, err := store.Secret(ref)
	if err != nil {
		t.Fatalf("Secret: %v", err)
	}
	tampered := strings.Replace(raw, `\"argon2Memory\":8,`, `\"argon2Memory\":4294967295,`, 1)
	if tampered == raw {
		t.Fatalf("enrollment %q has no argon2Memory field to tamper", raw)
	}
	if err := store.SetSecret(ref, tampered); err != nil {
		t.Fatalf("SetSecret: %v", err)
	}
	restarted := NewManagerWithParams(store, TestArgon2Params)
	if err := restarted.PassphraseUnseal(testLib, testPINPass); err != nil {
		t.Fatalf("PassphraseUnseal: %v", err)
	}
	if status, _ := restarted.PINStatus(testLib); status.Enrolled || status.Armed {
		t.Fatalf("PINStatus with out-of-bounds params = %+v, want the record cleared", status)
	}
}

// TestPINPersistsNoKeyMaterial: across enroll, a wrong PIN, a PIN unlock and a
// restart re-arm, the secure store (everything on disk) holds neither the DEK,
// P = argon2id(PIN), the key that wraps P, the process secret, the in-memory
// arm key nor the PIN-wrapped DEK, in any encoding (ADR-0045 §2.4).
func TestPINPersistsNoKeyMaterial(t *testing.T) {
	m, store := newTestManager()
	dek := provisionPINLibrary(t, m)
	if err := m.EnrollPIN(testLib, testPIN, testPINPass, ""); err != nil {
		t.Fatalf("EnrollPIN: %v", err)
	}
	e, ok, err := m.loadPINEnrollment(testLib)
	if err != nil || !ok {
		t.Fatalf("loadPINEnrollment = %v, %v; want the persisted record", ok, err)
	}
	p := derivePassphraseKey(testPIN, e.Salt, e.params())
	enrollKey, err := pinEnrollKey(dek, testLib)
	if err != nil {
		t.Fatalf("pinEnrollKey: %v", err)
	}
	// Not vacuous: the record holds P, but only wrapped under the DEK-bound key.
	if got, err := aeadUnwrap(enrollKey, e.PINKeyUnderDEK); err != nil || !bytes.Equal(got, p) {
		t.Fatalf("persisted PIN key does not unwrap to P under the DEK-bound key: %v", err)
	}
	inMemory := func(m *Manager) [][]byte {
		t.Helper()
		m.pin.mu.Lock()
		defer m.pin.mu.Unlock()
		arm := m.pin.arms[testLib]
		if arm == nil || len(m.pin.secret) == 0 {
			t.Fatal("expected an armed PIN with a process secret")
		}
		armKey, err := pinArmKey(p, m.pin.secret, testLib)
		if err != nil {
			t.Fatalf("pinArmKey: %v", err)
		}
		return [][]byte{dek, p, enrollKey, m.pin.secret, armKey, arm.dekUnderPIN}
	}
	assertNone := func(needles [][]byte) {
		t.Helper()
		for _, needle := range needles {
			assertSecretAbsent(t, store, needle)
		}
	}
	assertNone(inMemory(m)) // after enroll

	m.Seal(testLib)
	var incorrect *PINIncorrectError
	if err := m.UnlockWithPIN(testLib, testPINWrong); !errors.As(err, &incorrect) {
		t.Fatalf("wrong PIN = %v, want a counted failure", err)
	}
	m.pin.now = func() time.Time { return time.Now().Add(time.Hour) }
	if err := m.UnlockWithPIN(testLib, testPIN); err != nil {
		t.Fatalf("UnlockWithPIN: %v", err)
	}
	assertNone(inMemory(m)) // after a wrong PIN and a PIN unlock

	restarted := NewManagerWithParams(store, TestArgon2Params)
	if err := restarted.PassphraseUnseal(testLib, testPINPass); err != nil {
		t.Fatalf("PassphraseUnseal: %v", err)
	}
	assertNone(append(inMemory(m), inMemory(restarted)...)) // after a restart re-arm
}
