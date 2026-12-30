package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/argon2"
)

func waitForProfileEntryPINVerifier(t *testing.T, st *Store, id ProfileID) string {
	t.Helper()
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	retry := time.NewTicker(time.Millisecond)
	defer retry.Stop()

	for {
		var verifier string
		err := st.catalogR.QueryRowContext(t.Context(),
			`SELECT value FROM server_config WHERE key = ?`, profileEntryPINConfigKey(id)).Scan(&verifier)
		if err == nil {
			return verifier
		}
		if !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("read entry PIN verifier: %v", err)
		}
		select {
		case <-retry.C:
		case <-timeout.C:
			t.Fatalf("entry PIN verifier for %s was not committed within 5s", id)
		case <-t.Context().Done():
			t.Fatalf("wait for entry PIN verifier: %v", t.Context().Err())
		}
	}
}

func TestSetProfileEntryPINEnrollmentPolicy(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	testPINEnrollmentPolicy(t, st.SetProfileEntryPIN, st.VerifyProfileEntryPIN)
}

func testPINEnrollmentPolicy(t *testing.T, set, verify func(context.Context, ProfileID, string) error) {
	t.Helper()
	ctx := t.Context()
	const profileID = "profile-default"
	if err := set(ctx, profileID, "2468"); err != nil {
		t.Fatalf("enroll four-digit PIN: %v", err)
	}
	for _, pin := range []string{"", "7", "é9a", "1111", "aaaa", "1234", "4321", "98765", "١٢٣٤", "ab-4"} {
		if err := set(ctx, profileID, pin); !errors.Is(err, invalidEnrollmentPIN) {
			t.Errorf("rotate to %q: got %v, want enrollment ValidationError", pin, err)
		}
	}
	if err := verify(ctx, profileID, "2468"); err != nil {
		t.Fatalf("verify prior PIN after rejected rotations: %v", err)
	}
	for _, pin := range []string{"Ab42x7", "7890", "12٣5", "é9aβ"} {
		if err := set(ctx, profileID, pin); err != nil {
			t.Fatalf("rotate to %q: %v", pin, err)
		}
		if err := verify(ctx, profileID, pin); err != nil {
			t.Fatalf("verify rotated PIN %q: %v", pin, err)
		}
	}
}

func TestVerifyProfileEntryPINAcceptsPrePolicyPIN(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	const pin, profileID = "7", "profile-default"
	verifier, err := newProfileEntryPINVerifier(pin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.catalogW.ExecContext(ctx, `UPDATE server_config SET value = ? WHERE key = ?`,
		verifier, profileEntryPINConfigKey(profileID)); err != nil {
		t.Fatalf("seed pre-policy verifier: %v", err)
	}
	if err := st.VerifyProfileEntryPIN(ctx, profileID, pin); err != nil {
		t.Fatalf("verify pre-policy PIN: %v", err)
	}
}

func TestProfileEntryPINIsSaltedAndIndependentFromReveal(t *testing.T) {
	// Not parallel: it has a wall-clock limit that a loaded machine can miss.
	st := openSeeded(t)
	ctx := context.Background()
	all := LibraryFilter{Revealed: true, AllLibraries: true}

	a, err := st.CreateProfile(ctx, "Entry Alpha", ProfileAdult, all)
	if err != nil {
		t.Fatalf("CreateProfile Alpha: %v", err)
	}
	b, err := st.CreateProfile(ctx, "Entry Bravo", ProfileAdult, all)
	if err != nil {
		t.Fatalf("CreateProfile Bravo: %v", err)
	}
	const revealPIN, entryPIN = "4231", "5180"
	if err := st.SetProfileRevealPIN(ctx, a.ID, revealPIN); err != nil {
		t.Fatalf("SetProfileRevealPIN: %v", err)
	}
	for _, id := range []ProfileID{a.ID, b.ID} {
		if err := st.SetProfileEntryPIN(ctx, id, entryPIN); err != nil {
			t.Fatalf("SetProfileEntryPIN(%s): %v", id, err)
		}
	}

	va := waitForProfileEntryPINVerifier(t, st, a.ID)
	vb := waitForProfileEntryPINVerifier(t, st, b.ID)
	if !strings.HasPrefix(va, profileEntryPINArgon2Prefix) {
		t.Fatalf("entry PIN verifier %q is not Argon2-tagged", va)
	}
	if va == vb {
		t.Fatalf("same entry PIN produced identical verifiers %q; want per-Profile salts", va)
	}
	assertProfileEntryPINVerifierHashes(t, va, entryPIN)
	if err := st.VerifyProfileEntryPIN(ctx, a.ID, entryPIN); err != nil {
		t.Fatalf("VerifyProfileEntryPIN correct PIN: %v", err)
	}
	if err := st.VerifyProfileEntryPIN(ctx, a.ID, revealPIN); !errors.Is(err, ErrProfileEntryPINMismatch) {
		t.Fatalf("Reveal PIN verified as entry PIN: %v", err)
	}
	if err := st.VerifyRevealPIN(ctx, a.ID, entryPIN); !errors.Is(err, ErrRevealPINMismatch) {
		t.Fatalf("entry PIN verified as Reveal PIN: %v", err)
	}
}

// assertProfileEntryPINVerifierHashes checks the verifier holds exactly a salt
// and the Argon2id hash of pin, decoded field by field, so a chance run of PIN
// digits inside the random hex cannot fail it (CORE-0986).
func assertProfileEntryPINVerifierHashes(t *testing.T, verifier, pin string) {
	t.Helper()
	encoded, tagged := strings.CutPrefix(verifier, profileEntryPINArgon2Prefix)
	saltHex, hashHex, paired := strings.Cut(encoded, "$")
	if !tagged || !paired {
		t.Fatalf("entry PIN verifier %q is not prefix+salt$hash", verifier)
	}
	salt, saltErr := hex.DecodeString(saltHex)
	hash, hashErr := hex.DecodeString(hashHex)
	if saltErr != nil || hashErr != nil || len(salt) != profileEntryPINSaltLen || len(hash) != profileEntryPINArgon2KeyLen {
		t.Fatalf("entry PIN verifier %q does not carry a %d-byte salt and %d-byte hash", verifier, profileEntryPINSaltLen, profileEntryPINArgon2KeyLen)
	}
	want := argon2.IDKey([]byte(pin), salt,
		profileEntryPINArgon2Time,
		profileEntryPINArgon2Memory,
		profileEntryPINArgon2Threads,
		profileEntryPINArgon2KeyLen,
	)
	if !bytes.Equal(hash, want) {
		t.Fatal("entry PIN verifier does not store the Argon2id hash of the PIN")
	}
}

func TestProfileEntryPINVerifyFailsClosedWithoutVerifier(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	adult, err := st.CreateProfile(ctx, "No Entry PIN", ProfileAdult, LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}

	if err := st.VerifyProfileEntryPIN(ctx, "profile-default", "1234"); !errors.Is(err, ErrProfileEntryPINMismatch) {
		t.Fatalf("seed Reveal PIN verified as independent entry PIN: %v", err)
	}
	if err := st.VerifyProfileEntryPIN(ctx, "profile-default", developmentProfileEntryPIN); err != nil {
		t.Fatalf("independent seed entry PIN failed: %v", err)
	}
	// Integration sign-in verifies through VerifyProfileEntryPIN, so it must
	// keep refusing an adult Profile with no entry PIN (CORE-2581).
	for _, pin := range []string{"", "1234"} {
		if err := st.VerifyProfileEntryPIN(ctx, adult.ID, pin); !errors.Is(err, ErrNoProfileEntryPIN) {
			t.Fatalf("adult without verifier, pin %q = %v, want ErrNoProfileEntryPIN", pin, err)
		}
	}
	if err := st.VerifyProfileEntryPIN(ctx, "profile-managed", "anything"); !errors.Is(err, ErrNoProfileEntryPIN) {
		t.Fatalf("managed entry verification = %v, want ErrNoProfileEntryPIN", err)
	}
	if err := st.SetProfileEntryPIN(ctx, "profile-managed", "1234"); !errors.Is(err, ErrNoProfileEntryPIN) {
		t.Fatalf("managed entry PIN setup with a weak PIN = %v, want ErrNoProfileEntryPIN", err)
	}
}

func TestMalformedProfileEntryPINRejectsSwitchWithoutDerivation(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := WithCredentialDerivationObserver(t.Context(), func(CredentialDerivation) {
		t.Error("malformed verifier reached Argon2id")
	})
	const profileID = "profile-default"
	result, err := st.catalogW.ExecContext(ctx, `UPDATE server_config SET value = 'invalid' WHERE key = ?`, profileEntryPINConfigKey(profileID))
	if err != nil {
		t.Fatal(err)
	}
	if rows, err := result.RowsAffected(); err != nil || rows != 1 {
		t.Fatalf("malformed verifier fixture updated %d rows: %v", rows, err)
	}
	if err := st.VerifyProfileEntryPIN(ctx, profileID, developmentProfileEntryPIN); !errors.Is(err, ErrMalformedProfileEntryPIN) {
		t.Fatalf("verify malformed PIN returned %v", err)
	}
	if err := st.SetSessionProfileWithEntryPIN(ctx, "session-managed", profileID, developmentProfileEntryPIN); err != ErrProfileEntryPINMismatch {
		t.Fatalf("switch with malformed PIN verifier returned %v", err)
	}
	if session, err := st.Session(ctx, "session-managed"); err != nil || session.ProfileID != "profile-managed" {
		t.Fatalf("session after refused switch = %+v, %v", session, err)
	}
}

// TestSetSessionProfileWithEntryPINOpensAdultWithoutPIN pins the owner
// decision of 2026-11-18 (CORE-2581): an adult Profile with no entry PIN opens
// without one, from any Profile, ignoring a supplied PIN, and still relocks.
func TestSetSessionProfileWithEntryPINOpensAdultWithoutPIN(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	adult, err := st.CreateProfile(ctx, "No Entry PIN", ProfileAdult, LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.catalogW.ExecContext(ctx,
		`UPDATE auth_session SET admin_until_ms = ? WHERE id = ?`, time.Now().Add(time.Hour).UnixMilli(), SessionID("session-revealed")); err != nil {
		t.Fatalf("seed admin session: %v", err)
	}

	if err := st.SetSessionProfileWithEntryPIN(ctx, "session-revealed", adult.ID, ""); err != nil {
		t.Fatalf("PIN-less adult switch: %v", err)
	}
	after, err := st.Session(ctx, "session-revealed")
	if err != nil {
		t.Fatalf("Session after switch: %v", err)
	}
	if after.ProfileID != adult.ID || after.Revealed || !after.AdminUntil.IsZero() {
		t.Fatalf("PIN-less switch did not rebind and relock: %+v", after)
	}

	if err := st.SetSessionProfileWithEntryPIN(ctx, "session-managed", adult.ID, "9999"); err != nil {
		t.Fatalf("PIN-less adult switch with a stray PIN: %v", err)
	}
	if session, err := st.Session(ctx, "session-managed"); err != nil || session.ProfileID != adult.ID {
		t.Fatalf("Session after stray-PIN switch = %+v, %v", session, err)
	}
}

func TestProfileEntryPINsSetReportsOnlyAdultsWithAPIN(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	open, err := st.CreateProfile(ctx, "Open Adult", ProfileAdult, LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	locked, err := st.CreateProfile(ctx, "Locked Adult", ProfileAdult, LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetProfileEntryPIN(ctx, locked.ID, "4242"); err != nil {
		t.Fatal(err)
	}
	set, err := st.ProfileEntryPINsSet(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !set[locked.ID] || !set["profile-default"] {
		t.Fatalf("PIN set map %v misses an adult with a PIN", set)
	}
	if set[open.ID] || set["profile-managed"] {
		t.Fatalf("PIN set map %v reports a Profile without a PIN", set)
	}
}

func TestSetSessionProfileWithEntryPINIsAtomicAndRelocks(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	target, err := st.CreateProfile(ctx, "Entry Target", ProfileAdult, LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	if err := st.SetProfileEntryPIN(ctx, target.ID, "4242"); err != nil {
		t.Fatalf("SetProfileEntryPIN: %v", err)
	}
	if _, err := st.catalogW.ExecContext(ctx,
		`UPDATE auth_session SET admin_until_ms = ? WHERE id = ?`, time.Now().Add(time.Hour).UnixMilli(), SessionID("session-revealed")); err != nil {
		t.Fatalf("seed admin session: %v", err)
	}

	for _, pin := range []string{"", "0000"} {
		if err := st.SetSessionProfileWithEntryPIN(ctx, "session-revealed", target.ID, pin); !errors.Is(err, ErrProfileEntryPINMismatch) {
			t.Fatalf("rejected entry PIN %q = %v, want ErrProfileEntryPINMismatch", pin, err)
		}
	}
	before, err := st.Session(ctx, "session-revealed")
	if err != nil {
		t.Fatalf("Session after rejected switch: %v", err)
	}
	if before.ProfileID != "profile-default" || !before.Revealed || before.AdminUntil.IsZero() {
		t.Fatalf("rejected switch mutated session: %+v", before)
	}

	if err := st.SetSessionProfileWithEntryPIN(ctx, "session-revealed", target.ID, "4242"); err != nil {
		t.Fatalf("correct entry PIN switch: %v", err)
	}
	after, err := st.Session(ctx, "session-revealed")
	if err != nil {
		t.Fatalf("Session after switch: %v", err)
	}
	if after.ProfileID != target.ID || after.Revealed || !after.AdminUntil.IsZero() {
		t.Fatalf("successful switch did not atomically rebind/relock: %+v", after)
	}
}

func TestSetSessionProfileWithEntryPINAllowsManagedTargetWithoutPIN(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()

	if err := st.SetSessionProfileWithEntryPIN(ctx, "session-revealed", "profile-managed", ""); err != nil {
		t.Fatalf("managed target switch: %v", err)
	}
	session, err := st.Session(ctx, "session-revealed")
	if err != nil {
		t.Fatalf("Session: %v", err)
	}
	if session.ProfileID != "profile-managed" || session.Revealed {
		t.Fatalf("managed switch = %+v, want managed + relocked", session)
	}
}
