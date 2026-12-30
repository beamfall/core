package graph

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/libencrypt"
	"github.com/beamfall/core/internal/store/storetest"
)

const (
	pinStatusFields = `{ sealed pinEnrolled pinArmed pinAttemptsRemaining }`
	enrollPINMut    = `mutation E($libraryID: ID!, $pin: String!, $passphrase: String, $recoveryKey: String) { enrollLibraryPin(libraryID: $libraryID, pin: $pin, passphrase: $passphrase, recoveryKey: $recoveryKey) ` + pinStatusFields + ` }`
	unlockPINMut    = `mutation U($libraryID: ID!, $pin: String!) { unlockLibraryWithPin(libraryID: $libraryID, pin: $pin) ` + pinStatusFields + ` }`
	removePINMut    = `mutation R($libraryID: ID!) { removeLibraryPin(libraryID: $libraryID) ` + pinStatusFields + ` }`
	sealLibMut      = `mutation S($libraryID: ID!) { sealEncryptedLibrary(libraryID: $libraryID) { sealed } }`
	unsealLibMut    = `mutation P($libraryID: ID!, $passphrase: String) { unsealEncryptedLibrary(libraryID: $libraryID, passphrase: $passphrase) { sealed } }`
)

func pinStatus(t *testing.T, rec *httptest.ResponseRecorder, field string) EncryptedLibraryStatusInfo {
	t.Helper()
	var resp struct {
		Data   map[string]EncryptedLibraryStatusInfo `json:"data"`
		Errors []struct{ Message string }            `json:"errors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode %s: %v; body = %s", field, err, rec.Body.String())
	}
	if len(resp.Errors) != 0 {
		t.Fatalf("%s errors = %#v", field, resp.Errors)
	}
	return resp.Data[field]
}

func requireGraphError(t *testing.T, rec *httptest.ResponseRecorder, want string) {
	t.Helper()
	if !bytes.Contains(rec.Body.Bytes(), []byte(want)) {
		t.Fatalf("want error %q; body = %s", want, rec.Body.String())
	}
}

// newPINTestLibrary provisions a passphrase-mode library and leaves it
// unsealed with an Admin Session open for authorizeManager.
func newPINTestLibrary(t *testing.T) (*Handler, *libencrypt.Manager, string) {
	t.Helper()
	return newPINTestLibraryInMode(t, "passphrase")
}

// newPINTestLibraryInMode is newPINTestLibrary with the given unseal mode.
func newPINTestLibraryInMode(t *testing.T, mode string) (*Handler, *libencrypt.Manager, string) {
	t.Helper()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	mgr := libencrypt.NewManagerWithParams(newMemSecretStore(), libencrypt.TestArgon2Params)
	handler.SetLibEncrypt(mgr)
	libID := newEncryptedLibrary(t, st)
	openManagerAdminSession(t, st)
	provision := `mutation P($libraryID: ID!, $unsealMode: String, $passphrase: String) { provisionEncryptedLibrary(libraryID: $libraryID, unsealMode: $unsealMode, passphrase: $passphrase) { recoveryKey } }`
	rec := postGraphQL(t, handler, authorizeManager, provision, map[string]any{"libraryID": libID, "unsealMode": mode, "passphrase": pinTestPassphrase})
	if bytes.Contains(rec.Body.Bytes(), []byte(`"errors"`)) {
		t.Fatalf("provision: %s", rec.Body.String())
	}
	return handler, mgr, libID
}

const pinTestPassphrase = "operator unlock passphrase"

// TestLibraryPINLifecycleOverGraphQL covers enroll-needs-unlocked, a PIN
// unlock, the wrong-PIN countdown and throttle, and removal (CORE-3837).
func TestLibraryPINLifecycleOverGraphQL(t *testing.T) {
	// Not parallel: the lockout runs on the wall clock.
	handler, mgr, libID := newPINTestLibrary(t)
	lib := map[string]any{"libraryID": libID}
	withPIN := func(pin string) map[string]any { return map[string]any{"libraryID": libID, "pin": pin} }
	enrollVars := func(pin, passphrase string) map[string]any {
		return map[string]any{"libraryID": libID, "pin": pin, "passphrase": passphrase}
	}

	postGraphQL(t, handler, authorizeManager, sealLibMut, lib)
	requireGraphError(t, postGraphQL(t, handler, authorizeManager, enrollPINMut, enrollVars("246810", pinTestPassphrase)), "unlock the library before enrolling a PIN")

	postGraphQL(t, handler, authorizeManager, unsealLibMut, map[string]any{"libraryID": libID, "passphrase": pinTestPassphrase})
	requireGraphError(t, postGraphQL(t, handler, authorizeManager, enrollPINMut, enrollVars("12ab56", pinTestPassphrase)), "pin must be 6 to 12 digits")
	// An unlocked library and an admin session are not enough: the passphrase
	// (or Recovery Key) must be presented again and must be right.
	requireGraphError(t, postGraphQL(t, handler, authorizeManager, enrollPINMut, withPIN("246810")), "passphrase or recoveryKey is required to enroll a PIN")
	requireGraphError(t, postGraphQL(t, handler, authorizeManager, enrollPINMut, enrollVars("246810", "not the passphrase")), "incorrect passphrase or recovery key")
	if status, _ := mgr.PINStatus(libID); status.Enrolled {
		t.Fatalf("refused enrolls left a PIN: %+v", status)
	}
	enrolled := pinStatus(t, postGraphQL(t, handler, authorizeManager, enrollPINMut, enrollVars("246810", pinTestPassphrase)), "enrollLibraryPin")
	if !enrolled.PinEnrolled || !enrolled.PinArmed || enrolled.PinAttemptsRemaining != 5 {
		t.Fatalf("after enroll = %+v", enrolled)
	}
	if strings.Contains(postGraphQL(t, handler, authorizeManager, `{ encryptedLibraryStatus(libraryID: "`+libID+`") { pinEnrolled } }`, nil).Body.String(), "246810") {
		t.Fatal("status leaked the PIN")
	}

	postGraphQL(t, handler, authorizeManager, sealLibMut, lib)
	if got := pinStatus(t, postGraphQL(t, handler, authorizeManager, unlockPINMut, withPIN("246810")), "unlockLibraryWithPin"); got.Sealed || mgr.Sealed(libID) {
		t.Fatalf("PIN unlock left the library sealed: %+v", got)
	}

	postGraphQL(t, handler, authorizeManager, sealLibMut, lib)
	requireGraphError(t, postGraphQL(t, handler, authorizeManager, unlockPINMut, withPIN("135790")), "incorrect PIN; 4 attempts remaining")
	if !mgr.Sealed(libID) {
		t.Fatal("a wrong PIN unsealed the library")
	}
	// The next attempt lands inside the one-second back-off.
	requireGraphError(t, postGraphQL(t, handler, authorizeManager, unlockPINMut, withPIN("246810")), "PIN unlock throttled")

	removed := pinStatus(t, postGraphQL(t, handler, authorizeManager, removePINMut, lib), "removeLibraryPin")
	if removed.PinEnrolled || removed.PinArmed {
		t.Fatalf("after remove = %+v", removed)
	}
	requireGraphError(t, postGraphQL(t, handler, authorizeManager, unlockPINMut, withPIN("246810")), "no PIN is enrolled for this library")
}

// TestLibraryPINFieldsNeedAnAdminSession: a viewer session cannot enroll,
// use or remove a PIN.
func TestLibraryPINFieldsNeedAnAdminSession(t *testing.T) {
	t.Parallel()
	handler, mgr, libID := newPINTestLibrary(t)
	for _, mut := range []string{enrollPINMut, unlockPINMut, removePINMut} {
		rec := postGraphQL(t, handler, authorizeViewer, mut, map[string]any{"libraryID": libID, "pin": "246810"})
		if !bytes.Contains(rec.Body.Bytes(), []byte(`"errors"`)) {
			t.Fatalf("viewer ran %s: %s", mut, rec.Body.String())
		}
	}
	if st, err := mgr.PINStatus(libID); err != nil || st.Enrolled {
		t.Fatalf("viewer enrolled a PIN: %+v, %v", st, err)
	}
}

// TestLibraryPINRefusesHiddenAndOtherProfileLibraries: a restricted library
// outside the caller's scope is an "unknown library" for every PIN field.
func TestLibraryPINRefusesHiddenAndOtherProfileLibraries(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	handler.SetLibEncrypt(libencrypt.NewManagerWithParams(newMemSecretStore(), libencrypt.TestArgon2Params))
	lib, err := st.CreateLibrary(t.Context(), "Private Vault", true, "", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryBacking(t.Context(), lib.ID, true, true); err != nil {
		t.Fatal(err)
	}
	req := request{Variables: map[string]any{"libraryID": string(lib.ID), "pin": "246810"}}
	calls := map[string]func(auth.Scope) error{
		"enroll": func(s auth.Scope) error { _, err := handler.enrollLibraryPIN(t.Context(), s, req); return err },
		"unlock": func(s auth.Scope) error { _, err := handler.unlockLibraryWithPIN(t.Context(), s, req); return err },
		"remove": func(s auth.Scope) error { _, err := handler.removeLibraryPIN(t.Context(), s, req); return err },
	}
	scopes := map[string]auth.Scope{
		"unrevealed":    {ProfileID: "profile-default", AllLibraries: true},
		"other profile": {ProfileID: "profile-managed"},
	}
	for name, call := range calls {
		for scopeName, scope := range scopes {
			if err := call(scope); err == nil || err.Error() != "unknown library" {
				t.Errorf("%s with %s scope = %v, want unknown library", name, scopeName, err)
			}
		}
		// The revealed owner gets past visibility to the provisioning check.
		if err := call(managerScope()); err == nil || err.Error() != "library is not provisioned" {
			t.Errorf("%s with the revealed owner = %v", name, err)
		}
	}
}

// TestLibraryPINRefusesAutoModeLibrary: a KEK (auto) mode library cannot take a
// PIN, since a disk holding the KEK would make the stored record an offline
// PIN oracle (CORE-3837).
func TestLibraryPINRefusesAutoModeLibrary(t *testing.T) {
	t.Parallel()
	handler, mgr, libID := newPINTestLibraryInMode(t, "auto")
	rec := postGraphQL(t, handler, authorizeManager, enrollPINMut, map[string]any{"libraryID": libID, "pin": "246810", "passphrase": pinTestPassphrase})
	requireGraphError(t, rec, "a PIN needs a passphrase-mode library")
	requireGraphError(t, rec, string(ErrorCodeConflict))
	if status, _ := mgr.PINStatus(libID); status.Enrolled {
		t.Fatalf("auto-mode library took a PIN: %+v", status)
	}
}
