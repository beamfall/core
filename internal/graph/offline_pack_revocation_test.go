package graph

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/offlinepack"
	"github.com/beamfall/core/internal/store"
)

func TestGraphRevokeDeviceAndDisableProfileInvalidateOfflinePacks(t *testing.T) {
	t.Run("revokeDevice", func(t *testing.T) {
		handler, st, registry, svc := newOfflinePackHandlerWith(t, nil)
		registry.Register(offlinepack.BuildJobKind, func(ctx context.Context, job store.Job) (jobs.Result, error) {
			return jobs.Result{}, svc.RunBuildJob(ctx, st, job)
		})
		if err := st.EnrollDevice(t.Context(), store.Device{
			ID: "device-phone", Name: "Phone", Role: store.DeviceRoleViewer, SecretHash: "hash-phone",
		}, store.Session{
			ID: "session-phone", DeviceID: "device-phone", ProfileID: "profile-default",
		}); err != nil {
			t.Fatalf("EnrollDevice: %v", err)
		}
		registerOfflinePackSyncDevice(t, svc, "device-phone")
		info, err := handler.createOfflinePack(t.Context(), offlinePackSyncScope("device-phone"), offlinePackSyncRequest())
		if err != nil {
			t.Fatalf("createOfflinePack: %v", err)
		}
		pack, err := svc.Pack(t.Context(), store.OfflinePackID(info.ID), "profile-default")
		if err != nil {
			t.Fatal(err)
		}
		items, err := st.OfflinePackItems(t.Context(), pack.ID)
		if err != nil || len(items) == 0 {
			t.Fatalf("OfflinePackItems: %v", err)
		}
		packDir := filepath.Dir(items[0].CiphertextPath)
		if _, err := os.Stat(packDir); err != nil {
			t.Fatalf("pack dir missing before revoke: %v", err)
		}
		adminScope := auth.Scope{
			SessionID: "session-default", DeviceID: "device-tv", DeviceRole: store.DeviceRoleManager,
			ProfileID: "profile-default", Profile: store.ProfileAdult, AllLibraries: true, Admin: true,
		}
		if _, err := handler.revokeDevice(t.Context(), adminScope, request{Variables: map[string]any{"deviceID": "device-phone"}}); err != nil {
			t.Fatalf("revokeDevice: %v", err)
		}
		got, err := svc.Pack(t.Context(), pack.ID, "profile-default")
		if err != nil {
			t.Fatal(err)
		}
		if got.RevEnrollment != 2 {
			t.Fatalf("rev_enrollment = %d, want 2", got.RevEnrollment)
		}
		if _, err := os.Stat(packDir); !os.IsNotExist(err) {
			t.Fatalf("pack dir survived revokeDevice: %v", err)
		}
	})

	t.Run("revokeAllDevices", func(t *testing.T) {
		handler, st, registry, svc := newOfflinePackHandlerWith(t, nil)
		registry.Register(offlinepack.BuildJobKind, func(ctx context.Context, job store.Job) (jobs.Result, error) {
			return jobs.Result{}, svc.RunBuildJob(ctx, st, job)
		})
		if err := st.EnrollDevice(t.Context(), store.Device{
			ID: "device-phone", Name: "Phone", Role: store.DeviceRoleViewer, SecretHash: "hash-phone",
		}, store.Session{
			ID: "session-phone", DeviceID: "device-phone", ProfileID: "profile-default",
		}); err != nil {
			t.Fatalf("EnrollDevice: %v", err)
		}
		registerOfflinePackSyncDevice(t, svc, "device-phone")
		info, err := handler.createOfflinePack(t.Context(), offlinePackSyncScope("device-phone"), offlinePackSyncRequest())
		if err != nil {
			t.Fatalf("createOfflinePack: %v", err)
		}
		items, err := st.OfflinePackItems(t.Context(), store.OfflinePackID(info.ID))
		if err != nil || len(items) == 0 {
			t.Fatalf("OfflinePackItems: %v", err)
		}
		packDir := filepath.Dir(items[0].CiphertextPath)
		adminScope := auth.Scope{
			SessionID: "session-default", DeviceID: "device-tv", DeviceRole: store.DeviceRoleManager,
			ProfileID: "profile-default", Profile: store.ProfileAdult, AllLibraries: true, Admin: true,
		}
		if _, err := handler.revokeAllDevices(t.Context(), adminScope); err != nil {
			t.Fatalf("revokeAllDevices: %v", err)
		}
		got, err := svc.Pack(t.Context(), store.OfflinePackID(info.ID), "profile-default")
		if err != nil {
			t.Fatal(err)
		}
		if got.RevEnrollment != 2 {
			t.Fatalf("rev_enrollment = %d, want 2", got.RevEnrollment)
		}
		if _, err := os.Stat(packDir); !os.IsNotExist(err) {
			t.Fatalf("pack dir survived revokeAllDevices: %v", err)
		}
	})

	t.Run("disableProfile", func(t *testing.T) {
		handler, st, registry, svc := newOfflinePackHandlerWith(t, nil)
		registry.Register(offlinepack.BuildJobKind, func(ctx context.Context, job store.Job) (jobs.Result, error) {
			return jobs.Result{}, svc.RunBuildJob(ctx, st, job)
		})
		info, err := handler.createOfflinePack(t.Context(), offlinePackSyncScope("device-tv"), offlinePackSyncRequest())
		if err != nil {
			t.Fatalf("createOfflinePack: %v", err)
		}
		items, err := st.OfflinePackItems(t.Context(), store.OfflinePackID(info.ID))
		if err != nil || len(items) == 0 {
			t.Fatalf("OfflinePackItems: %v", err)
		}
		packDir := filepath.Dir(items[0].CiphertextPath)
		adminScope := auth.Scope{
			SessionID: "session-default", DeviceID: "device-tv", DeviceRole: store.DeviceRoleManager,
			ProfileID: "profile-default", Profile: store.ProfileAdult, AllLibraries: true, Admin: true,
		}
		if _, err := handler.updateProfile(t.Context(), adminScope, request{Variables: map[string]any{"profileID": "profile-default", "disabled": true}}); err != nil {
			t.Fatalf("updateProfile(disabled=true): %v", err)
		}
		got, err := svc.Pack(t.Context(), store.OfflinePackID(info.ID), "profile-default")
		if err != nil {
			t.Fatal(err)
		}
		if got.RevProfile != 2 {
			t.Fatalf("rev_profile = %d, want 2", got.RevProfile)
		}
		if _, err := os.Stat(packDir); !os.IsNotExist(err) {
			t.Fatalf("pack dir survived disableProfile: %v", err)
		}
	})
}

// Unlinking an OIDC subject revokes its Devices in the store, so the server
// releases each one through the path revokeDevice uses.
func TestReleaseRevokedDeviceAfterOIDCUnlink(t *testing.T) {
	handler, st, registry, svc := newOfflinePackHandlerWith(t, nil)
	registry.Register(offlinepack.BuildJobKind, func(ctx context.Context, job store.Job) (jobs.Result, error) {
		return jobs.Result{}, svc.RunBuildJob(ctx, st, job)
	})
	terminator := &deviceTerminator{}
	handler.SetTranscodeTerminator(terminator)
	const subject = "oidc_release_0123456789"
	if err := st.LinkOIDCSubject(t.Context(), subject, "profile-default"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.EnrollOIDCSignInDevice(t.Context(), subject, store.Device{
		ID: "device-sso", Name: "Browser", SecretHash: "hash-sso",
	}, "session-sso", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	registerOfflinePackSyncDevice(t, svc, "device-sso")
	info, err := handler.createOfflinePack(t.Context(), offlinePackSyncScope("device-sso"), offlinePackSyncRequest())
	if err != nil {
		t.Fatalf("createOfflinePack: %v", err)
	}
	items, err := st.OfflinePackItems(t.Context(), store.OfflinePackID(info.ID))
	if err != nil || len(items) == 0 {
		t.Fatalf("OfflinePackItems: %v", err)
	}
	packDir := filepath.Dir(items[0].CiphertextPath)
	if _, err := os.Stat(packDir); err != nil {
		t.Fatalf("pack dir missing before unlink: %v", err)
	}
	_, revoked, err := st.UnlinkOIDCSubjectWithOptions(t.Context(), subject, true)
	if err != nil || !slices.Equal(revoked, []store.DeviceID{"device-sso"}) {
		t.Fatalf("UnlinkOIDCSubjectWithOptions = %v, %v", revoked, err)
	}
	if aborted := handler.ReleaseRevokedDevice(t.Context(), revoked[0]); aborted != 1 {
		t.Fatalf("transcodes stopped = %d, want 1", aborted)
	}
	if !slices.Equal(terminator.devices, revoked) {
		t.Fatalf("terminated Devices = %v, want %v", terminator.devices, revoked)
	}
	if _, err := os.Stat(packDir); !os.IsNotExist(err) {
		t.Fatalf("pack dir survived the release: %v", err)
	}
}

type deviceTerminator struct {
	fakeTerminator
	devices []store.DeviceID
}

func (d *deviceTerminator) TerminateDevice(id store.DeviceID) int {
	d.devices = append(d.devices, id)
	return 1
}
