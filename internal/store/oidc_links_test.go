package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

func TestOIDCSubjectLinkLifecycleAndEnrollment(t *testing.T) {
	t.Parallel()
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
