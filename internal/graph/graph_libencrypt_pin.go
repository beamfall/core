package graph

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/libencrypt"
	"github.com/beamfall/core/internal/store"
)

// pinLibEncryptManager is the optional PIN unlock surface (CORE-3837). The
// PIN never replaces the passphrase or Recovery Key: it re-opens a library
// that was unlocked with one of them since the server started, because the
// PIN arm lives only in server memory (ADR-0045 §2.4 keeps a stolen disk
// free of usable key material). Detected by type assertion so managers
// without PIN support keep working.
type pinLibEncryptManager interface {
	EnrollPIN(libraryID, pin, passphrase, recoveryKey string) error
	UnlockWithPINPrepared(libraryID, pin string, prepare func(libencrypt.OperationCipher) error) error
	RemovePIN(libraryID string) error
	PINStatus(libraryID string) (libencrypt.PINStatus, error)
}

func (h *Handler) pinManager() (pinLibEncryptManager, bool) {
	if h.libEncrypt == nil {
		return nil, false
	}
	m, ok := h.libEncrypt.(pinLibEncryptManager)
	return m, ok
}

func (h *Handler) fillPINStatus(info *EncryptedLibraryStatusInfo) {
	m, ok := h.pinManager()
	if !ok || !info.Provisioned {
		return
	}
	st, err := m.PINStatus(info.LibraryID)
	if err != nil || !st.Enrolled {
		return
	}
	info.PinEnrolled = true
	info.PinArmed = st.Armed
	info.PinAttemptsRemaining = st.AttemptsRemaining
}

// pinLibrary runs the checks every PIN field shares: a PIN-capable manager,
// a libraryID visible to the caller's scope (a hidden or other-profile
// library is "unknown library", like the passphrase unseal), and a
// provisioned library.
func (h *Handler) pinLibrary(ctx context.Context, scope auth.Scope, req request) (pinLibEncryptManager, string, error) {
	m, ok := h.pinManager()
	if !ok {
		return nil, "", clientError("encrypted-library key management is unavailable on this server")
	}
	libraryID := trimmedVariable(req, "libraryID")
	if libraryID == "" {
		return nil, "", clientError("libraryID is required")
	}
	if _, ok, err := h.encryptedLibrary(ctx, scope, libraryID); err != nil {
		return nil, "", err
	} else if !ok {
		return nil, "", clientError("unknown library")
	}
	if !h.libEncrypt.Provisioned(libraryID) {
		return nil, "", clientError("library is not provisioned")
	}
	return m, libraryID, nil
}

func pinVariable(req request) (string, error) {
	v := newVars(req)
	pin, _ := v.String("pin")
	if err := v.Err(); err != nil {
		return "", err
	}
	if pin == "" {
		return "", clientError("pin is required")
	}
	return pin, nil
}

// enrollLibraryPin sets or replaces the PIN of an unlocked passphrase-mode
// library. Admin-Session-gated like unsealEncryptedLibrary, and it needs the
// passphrase or Recovery Key again: an unlocked library alone is not enough.
func (h *Handler) enrollLibraryPIN(ctx context.Context, scope auth.Scope, req request) (EncryptedLibraryStatusInfo, error) {
	m, libraryID, err := h.pinLibrary(ctx, scope, req)
	if err != nil {
		return EncryptedLibraryStatusInfo{}, err
	}
	pin, err := pinVariable(req)
	if err != nil {
		return EncryptedLibraryStatusInfo{}, err
	}
	v := newVars(req)
	passphrase, _ := v.String("passphrase")
	recoveryKey, _ := v.String("recoveryKey")
	if err := v.Err(); err != nil {
		return EncryptedLibraryStatusInfo{}, err
	}
	recoveryKey = strings.TrimSpace(recoveryKey)
	if passphrase == "" && recoveryKey == "" {
		return EncryptedLibraryStatusInfo{}, clientError("passphrase or recoveryKey is required to enroll a PIN")
	}
	if h.encryptedLibraryStatus(libraryID).Sealed {
		return EncryptedLibraryStatusInfo{}, clientError("unlock the library before enrolling a PIN")
	}
	if err := m.EnrollPIN(libraryID, pin, passphrase, recoveryKey); err != nil {
		return EncryptedLibraryStatusInfo{}, pinClientError(err)
	}
	if err := h.logActivity(ctx, scope, store.ActivityConfigUpdate, "encrypted-library-pin-enroll", "", store.LibraryID(libraryID)); err != nil {
		return EncryptedLibraryStatusInfo{}, err
	}
	return h.encryptedLibraryStatus(libraryID), nil
}

// removeLibraryPin deletes the PIN enrollment and its in-memory arm. It is
// idempotent and works sealed or unlocked, so a lost PIN can always be
// withdrawn.
func (h *Handler) removeLibraryPIN(ctx context.Context, scope auth.Scope, req request) (EncryptedLibraryStatusInfo, error) {
	m, libraryID, err := h.pinLibrary(ctx, scope, req)
	if err != nil {
		return EncryptedLibraryStatusInfo{}, err
	}
	if err := m.RemovePIN(libraryID); err != nil {
		return EncryptedLibraryStatusInfo{}, pinClientError(err)
	}
	if err := h.logActivity(ctx, scope, store.ActivityConfigUpdate, "encrypted-library-pin-remove", "", store.LibraryID(libraryID)); err != nil {
		return EncryptedLibraryStatusInfo{}, err
	}
	return h.encryptedLibraryStatus(libraryID), nil
}

// unlockLibraryWithPin unseals a library with its PIN. The DB unseal and the
// audit entry run inside the manager's prepare step, as for the passphrase
// unseal, so a failed DB open leaves the library sealed. Wrong PINs are
// audited; the fifth in a row removes the PIN.
func (h *Handler) unlockLibraryWithPIN(ctx context.Context, scope auth.Scope, req request) (EncryptedLibraryStatusInfo, error) {
	m, libraryID, err := h.pinLibrary(ctx, scope, req)
	if err != nil {
		return EncryptedLibraryStatusInfo{}, err
	}
	pin, err := pinVariable(req)
	if err != nil {
		return EncryptedLibraryStatusInfo{}, err
	}
	prepare := func(cipher libencrypt.OperationCipher) error {
		if h.encryptedLibraryDBLifecycle != nil {
			if err := h.encryptedLibraryDBLifecycle.UnsealEncryptedLibraryDB(ctx, store.LibraryID(libraryID), operationDBCipher{cipher: cipher}); err != nil {
				return err
			}
		}
		return h.logActivity(ctx, scope, store.ActivityConfigUpdate, "encrypted-library-pin-unseal", "", store.LibraryID(libraryID))
	}
	if err := m.UnlockWithPINPrepared(libraryID, pin, prepare); err != nil {
		var incorrect *libencrypt.PINIncorrectError
		switch {
		case errors.As(err, &incorrect):
			h.auditPINRefusal(ctx, scope, "encrypted-library-pin-failure", libraryID)
		case errors.Is(err, libencrypt.ErrPINLockedOut):
			h.auditPINRefusal(ctx, scope, "encrypted-library-pin-lockout", libraryID)
		}
		return EncryptedLibraryStatusInfo{}, pinClientError(err)
	}
	return h.encryptedLibraryStatus(libraryID), nil
}

// auditPINRefusal records a wrong PIN. The refusal is already decided, so an
// audit write failure must not turn it into a different error.
func (h *Handler) auditPINRefusal(ctx context.Context, scope auth.Scope, targetType, libraryID string) {
	_ = h.logActivity(ctx, scope, store.ActivityConfigUpdate, targetType, "", store.LibraryID(libraryID))
}

// pinClientError maps libencrypt PIN errors to client-safe messages. None of
// them reveals the PIN, its length or any key material.
func pinClientError(err error) error {
	var incorrect *libencrypt.PINIncorrectError
	switch {
	case errors.As(err, &incorrect):
		return clientError(fmt.Sprintf("incorrect PIN; %d attempts remaining", incorrect.Remaining))
	case errors.Is(err, libencrypt.ErrPINLockedOut):
		return clientError("incorrect PIN; the PIN was removed, unlock with the passphrase")
	case errors.Is(err, libencrypt.ErrPINThrottled):
		return clientError("PIN unlock throttled")
	case errors.Is(err, libencrypt.ErrPINNotEnrolled):
		return clientError("no PIN is enrolled for this library")
	case errors.Is(err, libencrypt.ErrPINNotArmed):
		return clientError("unlock with the passphrase once before using the PIN")
	case errors.Is(err, libencrypt.ErrPINInvalid):
		return clientError("pin must be 6 to 12 digits")
	case errors.Is(err, libencrypt.ErrPINNeedsPassphraseMode):
		return clientError("a PIN needs a passphrase-mode library")
	case errors.Is(err, libencrypt.ErrPINCredentialRequired):
		return clientError("passphrase or recoveryKey is required to enroll a PIN")
	case errors.Is(err, libencrypt.ErrSealed):
		return clientError("unlock the library before enrolling a PIN")
	}
	return unsealClientError(err)
}
