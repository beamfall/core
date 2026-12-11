package auth

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// TestBeginAdminSessionLosesRaceWithOwnershipTransfer reproduces the CORE-0728
// ordering: the caller passes the owner check, an ownership transfer commits,
// and only then would the Admin Session window be written. BeginAdminSession
// must deny and leave the former owner's session without an admin window.
// feature:admin-session
func TestBeginAdminSessionLosesRaceWithOwnershipTransfer(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	now := time.Unix(2_600_000, 0).UTC()
	if err := st.SetAdminPassword(ctx, "right-password", now); err != nil {
		t.Fatal(err)
	}
	service := NewServiceWithClock(st, func() time.Time { return now })
	request := authenticatedRequest("session-manager", "device-mac", "dev-manager-secret")
	scope, err := service.ScopeFromRequest(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetProfileOwner(ctx, scope.ProfileID); err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateProfile(ctx, "Other Owner", store.ProfileAdult,
		store.LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}

	service.beforeAdminGrant = func() {
		if err := st.SetProfileOwner(ctx, other.ID); err != nil {
			t.Errorf("transfer: %v", err)
		}
	}
	if _, err := service.BeginAdminSession(ctx, scope, "right-password"); err != ErrAdminPassword {
		t.Fatalf("BeginAdminSession err = %v, want ErrAdminPassword after losing the race", err)
	}
	after, err := service.ScopeFromRequest(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if after.Admin || !after.AdminUntil.IsZero() {
		t.Fatalf("former owner holds an Admin Session after the transfer: %#v", after)
	}
}

// TestAdminReauthLimitSurvivesSessionRenewal: renewal mints a new session ID,
// so a session-keyed lane would hand a holder of a Manager browser's device
// credential a fresh guess budget per renewal. The lane is keyed by Profile,
// so the attempt after the budget is still throttled from the renewed session.
// feature:admin-session
func TestAdminReauthLimitSurvivesSessionRenewal(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	now := time.Unix(2_700_000, 0).UTC()
	if err := st.SetAdminPassword(ctx, "right-password", now); err != nil {
		t.Fatal(err)
	}
	service := NewServiceWithClock(st, func() time.Time { return now })
	scope, err := service.ScopeFromRequest(ctx, authenticatedRequest("session-manager", "device-mac", "dev-manager-secret"))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < adminBackoff.FreeAttempts; i++ {
		if _, err := service.BeginAdminSession(ctx, scope, "wrong"); err != ErrAdminPassword {
			t.Fatalf("attempt %d err = %v, want ErrAdminPassword", i, err)
		}
	}
	// The seeded session carries a far-future expiry, so the renewal must expire
	// later than it or renewal hands the seeded session back instead of minting.
	if _, err := st.RenewDeviceSession(ctx, scope.DeviceID, "session-renewed", time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	renewed, err := service.ScopeFromRequest(ctx, authenticatedRequest("session-renewed", "device-mac", "dev-manager-secret"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.BeginAdminSession(ctx, renewed, "right-password"); err != ErrAdminLocked {
		t.Fatalf("BeginAdminSession after renewal err = %v, want ErrAdminLocked", err)
	}
	if _, err := service.ChangeSignInSecurityMode(ctx, renewed, store.SignInSecurityStrict, "right-password"); err != ErrAdminLocked {
		t.Fatalf("ChangeSignInSecurityMode after renewal err = %v, want ErrAdminLocked", err)
	}
}

// TestChangeSignInSecurityModeLosesRaceWithOwnershipTransfer: the caller
// passes the owner and password checks, an ownership transfer commits, and
// only then would the mode be written. The store re-checks ownership in the
// write's transaction, so the switch is denied and the mode is unchanged.
// feature:admin-session
func TestChangeSignInSecurityModeLosesRaceWithOwnershipTransfer(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	now := time.Unix(2_900_000, 0).UTC()
	if err := st.SetAdminPassword(ctx, "right-password", now); err != nil {
		t.Fatal(err)
	}
	service := NewServiceWithClock(st, func() time.Time { return now })
	scope, err := service.ScopeFromRequest(ctx, authenticatedRequest("session-manager", "device-mac", "dev-manager-secret"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetProfileOwner(ctx, scope.ProfileID); err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateProfile(ctx, "Other Owner", store.ProfileAdult,
		store.LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	service.beforeModeWrite = func() {
		if err := st.SetProfileOwner(ctx, other.ID); err != nil {
			t.Errorf("transfer: %v", err)
		}
	}
	if _, err := service.ChangeSignInSecurityMode(ctx, scope, store.SignInSecurityStrict, "right-password"); err != ErrAdminPassword {
		t.Fatalf("ChangeSignInSecurityMode err = %v, want ErrAdminPassword after losing the race", err)
	}
	if mode, err := st.SignInSecurityMode(ctx); err != nil || mode != store.SignInSecurityHome {
		t.Fatalf("stored mode = (%q, %v), want home", mode, err)
	}
	if audit := signInSecurityAudit(t, st); len(audit) != 0 {
		t.Fatalf("lost race audited as a change: %+v", audit)
	}
}

// TestBeginAdminSessionLostRaceNotesRefusal (CORE-1087): an admin sign-in
// that loses the ownership-transfer race after the password check is a
// refused sign-in, so it must note the same decisive refusal as a non-owner.
// The note is what internal/server turns into the `auth refused` record and
// the beamfall_auth_refusals_total counter; it carries only closed-vocabulary
// fields, never the password or session.
// feature:admin-session
func TestBeginAdminSessionLostRaceNotesRefusal(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	now := time.Unix(2_650_000, 0).UTC()
	if err := st.SetAdminPassword(ctx, "right-password", now); err != nil {
		t.Fatal(err)
	}
	service := NewServiceWithClock(st, func() time.Time { return now })
	scope, err := service.ScopeFromRequest(ctx, authenticatedRequest("session-manager", "device-mac", "dev-manager-secret"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetProfileOwner(ctx, scope.ProfileID); err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateProfile(ctx, "Other Owner", store.ProfileAdult,
		store.LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}

	// Control: a won race notes nothing, so the note below is the lost race's.
	okCtx := WithRefusalNote(ctx)
	if _, err := service.BeginAdminSession(okCtx, scope, "right-password"); err != nil {
		t.Fatalf("control BeginAdminSession: %v", err)
	}
	if refusal, ok := RefusalFromContext(okCtx); ok {
		t.Fatalf("granted admin sign-in noted a refusal: %+v", refusal)
	}

	service.beforeAdminGrant = func() {
		if err := st.SetProfileOwner(ctx, other.ID); err != nil {
			t.Errorf("transfer: %v", err)
		}
	}
	noteCtx := WithRefusalNote(ctx)
	if _, err := service.BeginAdminSession(noteCtx, scope, "right-password"); err != ErrAdminPassword {
		t.Fatalf("BeginAdminSession err = %v, want ErrAdminPassword after losing the race", err)
	}
	refusal, ok := RefusalFromContext(noteCtx)
	want := Refusal{Operation: refusalOperationAdminSession, Reason: RefusalAdminPasswordRejected, Decisive: true}
	if !ok || refusal != want {
		t.Fatalf("lost-race refusal = (%+v, %v), want (%+v, true)", refusal, ok, want)
	}
	for _, field := range []string{refusal.Operation, string(refusal.Reason)} {
		if strings.Contains(field, "right-password") || strings.Contains(field, string(scope.SessionID)) {
			t.Fatalf("refusal note carries secret material: %+v", refusal)
		}
	}
}
