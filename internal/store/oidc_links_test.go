package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

func TestOIDCSubjectLinkLifecycleAndEnrollment(t *testing.T) {
	ctx := context.Background()
	st := openSeeded(t)

	const subjectAlpha = "oidc:v1:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	const subjectBeta = "oidc:v1:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

	// Invalid subject keys are rejected.
	if err := st.LinkOIDCSubject(ctx, "short", "profile-default"); err == nil {
		t.Fatal("expected short subject key to fail")
	}

	// Unknown profile is rejected.
	if err := st.LinkOIDCSubject(ctx, subjectAlpha, "profile-missing"); err == nil {
		t.Fatal("expected unknown profile link to fail")
	}

	// Link owner/adult profile and confirm idempotency + conflict detection.
	if err := st.LinkOIDCSubject(ctx, subjectAlpha, "profile-default"); err != nil {
		t.Fatalf("LinkOIDCSubject(alpha): %v", err)
	}
	if err := st.LinkOIDCSubject(ctx, subjectAlpha, "profile-default"); err != nil {
		t.Fatalf("idempotent LinkOIDCSubject(alpha): %v", err)
	}
	if err := st.LinkOIDCSubject(ctx, subjectAlpha, "profile-managed"); !errors.Is(err, ErrOIDCSubjectAlreadyLinked) {
		t.Fatalf("conflict LinkOIDCSubject error = %v, want ErrOIDCSubjectAlreadyLinked", err)
	}

	// Link second subject to managed profile and list sorted per-profile subjects.
	if err := st.LinkOIDCSubject(ctx, subjectBeta, "profile-managed"); err != nil {
		t.Fatalf("LinkOIDCSubject(beta): %v", err)
	}
	if subjects, err := st.OIDCSubjectsForProfile(ctx, "profile-default"); err != nil || !slices.Equal(subjects, []string{subjectAlpha}) {
		t.Fatalf("OIDCSubjectsForProfile(default) = %v, %v; want [%s]", subjects, err, subjectAlpha)
	}
	if got, err := st.LookupOIDCSubjectProfile(ctx, subjectAlpha); err != nil || got.ID != "profile-default" {
		t.Fatalf("LookupOIDCSubjectProfile(alpha) = %+v, %v", got, err)
	}

	// Owner profile enrollment receives DeviceRoleManager (if IsOwner) or Viewer otherwise,
	// and never mints an active AdminUntil window.
	ownerProf, err := st.Profile(ctx, "profile-default")
	if err != nil {
		t.Fatalf("Profile(default): %v", err)
	}
	now := time.Unix(1_700_000_000, 0).UTC()
	prof, sess, err := st.EnrollOIDCSignInDevice(ctx, subjectAlpha, Device{
		ID:         "dev-oidc-alpha",
		Name:       "Browser SSO",
		SecretHash: HashDeviceSecret("oidc-test-secret-alpha"), // #nosec G101 -- test fixture
	}, "sess-oidc-alpha", now)
	if err != nil {
		t.Fatalf("EnrollOIDCSignInDevice(alpha): %v", err)
	}
	if prof.ID != "profile-default" || sess.ProfileID != "profile-default" {
		t.Fatalf("enrolled profile/session = %s / %s", prof.ID, sess.ProfileID)
	}
	if !sess.AdminUntil.IsZero() {
		t.Fatalf("OIDC enrollment unexpectedly granted AdminUntil=%v", sess.AdminUntil)
	}
	wantOwnerRole := DeviceRoleViewer
	if ownerProf.IsOwner && ownerProf.Kind == ProfileAdult {
		wantOwnerRole = DeviceRoleManager
	}
	devAlpha, err := st.Device(ctx, "dev-oidc-alpha")
	if err != nil {
		t.Fatalf("Device(dev-oidc-alpha): %v", err)
	}
	if devAlpha.Role != wantOwnerRole {
		t.Fatalf("owner OIDC device role = %q, want %q", devAlpha.Role, wantOwnerRole)
	}

	// Managed profile enrollment must receive DeviceRoleViewer and zero AdminUntil.
	_, managedSess, err := st.EnrollOIDCSignInDevice(ctx, subjectBeta, Device{
		ID:         "dev-oidc-beta",
		Name:       "Managed Browser",
		Role:       DeviceRoleManager,                         // caller attempt to elevate must be ignored
		SecretHash: HashDeviceSecret("oidc-test-secret-beta"), // #nosec G101 -- test fixture
	}, "sess-oidc-beta", now)
	if err != nil {
		t.Fatalf("EnrollOIDCSignInDevice(beta): %v", err)
	}
	if !managedSess.AdminUntil.IsZero() {
		t.Fatalf("managed OIDC enrollment granted AdminUntil=%v", managedSess.AdminUntil)
	}
	devBeta, err := st.Device(ctx, "dev-oidc-beta")
	if err != nil {
		t.Fatalf("Device(dev-oidc-beta): %v", err)
	}
	if devBeta.Role != DeviceRoleViewer {
		t.Fatalf("managed OIDC device role = %q, want %q", devBeta.Role, DeviceRoleViewer)
	}

	// Privacy deletion removes all linked OIDC subjects for the target profile.
	if err := st.DeleteProfileFootprint(ctx, "profile-managed"); err != nil {
		t.Fatalf("DeleteProfileFootprint(profile-managed): %v", err)
	}
	if _, err := st.LookupOIDCSubjectProfile(ctx, subjectBeta); !errors.Is(err, ErrOIDCSubjectNotFound) {
		t.Fatalf("post-delete LookupOIDCSubjectProfile(beta) error = %v, want ErrOIDCSubjectNotFound", err)
	}
	if subjects, err := st.OIDCSubjectsForProfile(ctx, "profile-managed"); err != nil || len(subjects) != 0 {
		t.Fatalf("post-delete OIDCSubjectsForProfile(managed) = %v, %v; want empty", subjects, err)
	}

	// Explicit unlink removes alpha link and second unlink reports false.
	removed, err := st.UnlinkOIDCSubject(ctx, subjectAlpha)
	if err != nil || !removed {
		t.Fatalf("UnlinkOIDCSubject(alpha) = %v, %v; want true, nil", removed, err)
	}
	removedAgain, err := st.UnlinkOIDCSubject(ctx, subjectAlpha)
	if err != nil || removedAgain {
		t.Fatalf("second UnlinkOIDCSubject(alpha) = %v, %v; want false, nil", removedAgain, err)
	}
	if _, _, err := st.EnrollOIDCSignInDevice(ctx, subjectAlpha, Device{
		ID:         "dev-oidc-missing",
		Name:       "Browser",
		SecretHash: HashDeviceSecret("oidc-test-secret-missing"), // #nosec G101 -- test fixture
	}, "sess-oidc-missing", now); !errors.Is(err, ErrOIDCSubjectNotFound) {
		t.Fatalf("unlinked EnrollOIDCSignInDevice error = %v, want ErrOIDCSubjectNotFound", err)
	}
}

func TestUnlinkOIDCSubjectRevokesDevicesAndSessions(t *testing.T) {
	st := openSeeded(t)
	ctx := t.Context()
	now := time.Unix(1700000000, 0).UTC()
	subject := "oidc_sub_revoke_0123456789"
	if err := st.LinkOIDCSubject(ctx, subject, "profile-default"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.EnrollOIDCSignInDevice(ctx, subject, Device{
		ID:         "dev-oidc-revoke",
		Name:       "Browser",
		SecretHash: HashDeviceSecret("oidc-revoke-secret"),
	}, "sess-oidc-revoke", now); err != nil {
		t.Fatal(err)
	}
	pack, err := st.CreateOfflinePack(ctx, OfflinePack{
		ProfileID: "profile-default", DeviceID: "dev-oidc-revoke", DeviceEnrollmentID: "dev-oidc-revoke",
		TargetKind: "media", TargetRef: "media-alpha", State: OfflinePackReady,
	}, []OfflinePackItem{{MediaID: "media-alpha", SortOrder: 1}}, now)
	if err != nil {
		t.Fatal(err)
	}
	removed, revoked, err := st.UnlinkOIDCSubjectWithOptions(ctx, subject, true)
	if err != nil || !removed || !slices.Equal(revoked, []DeviceID{"dev-oidc-revoke"}) {
		t.Fatalf("UnlinkOIDCSubjectWithOptions = (%v, %v, %v), want (true, [dev-oidc-revoke], nil)", removed, revoked, err)
	}
	var isRevoked int
	if err := st.catalogR.QueryRowContext(ctx, `SELECT revoked FROM device WHERE id = ?`, "dev-oidc-revoke").Scan(&isRevoked); err != nil {
		t.Fatal(err)
	}
	if isRevoked != 1 {
		t.Fatalf("device revoked = %d, want 1", isRevoked)
	}
	var sessCount int
	if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM auth_session WHERE id = ?`, "sess-oidc-revoke").Scan(&sessCount); err != nil {
		t.Fatal(err)
	}
	if sessCount != 0 {
		t.Fatalf("auth_session count = %d, want 0", sessCount)
	}
	var revEnrollment int
	if err := st.catalogR.QueryRowContext(ctx, `SELECT rev_enrollment FROM offline_pack WHERE id = ?`, pack.ID).Scan(&revEnrollment); err != nil {
		t.Fatal(err)
	}
	if revEnrollment != 2 {
		t.Fatalf("offline pack rev_enrollment = %d, want 2 after its device was revoked", revEnrollment)
	}
}

func TestPairingCodeHashedAtRest(t *testing.T) {
	st := openSeeded(t)
	ctx := t.Context()
	now := time.Unix(1700000000, 0).UTC()
	plain := "PAIR-HASH-9876"
	if err := st.insertPairingCode(ctx, PairingCode{
		Code:       plain,
		ProfileID:  "profile-default",
		DeviceRole: DeviceRoleViewer,
		ExpiresAt:  now.Add(10 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	var rawStored int
	if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM pairing_code WHERE code = ?`, plain).Scan(&rawStored); err != nil {
		t.Fatal(err)
	}
	if rawStored != 0 {
		t.Fatalf("plaintext pairing code stored in DB (%d rows)", rawStored)
	}
	got, err := st.validPairingCode(ctx, plain, now)
	if err != nil || got.Code != plain {
		t.Fatalf("validPairingCode = (%+v, %v), want Code=%q", got, err, plain)
	}
	if _, err := st.consumePairingCodeSQL(ctx, plain, now); err != nil {
		t.Fatalf("consumePairingCodeSQL: %v", err)
	}
	if _, err := st.validPairingCode(ctx, plain, now); !errors.Is(err, ErrPairingCodeInvalid) {
		t.Fatalf("validPairingCode after consume = %v, want ErrPairingCodeInvalid", err)
	}
}
