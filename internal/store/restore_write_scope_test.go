package store

import (
	"errors"
	"testing"
	"time"
)

// TestRestoreMediaRechecksLiveScope proves a trash restore resolves the
// caller's live Reveal, grants and credentials inside the write transaction,
// not the request-time snapshot (CORE-3164).
func TestRestoreMediaRechecksLiveScope(t *testing.T) {
	for _, name := range []string{
		"allowed", "Reveal exited", "Library revoked", "device revoked",
		"session expired", "Profile disabled", "Manager demoted",
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			st, _, _, drop, filter := mergeWriteScopeFixture(t, name == "Reveal exited")
			writeScopeOK(t, st.trashMediaAt(ctx, drop, LibraryFilter{AllLibraries: true, Revealed: true}, time.Now().UTC()))
			trashed, err := st.TrashedMediaList(ctx, filter)
			writeScopeOK(t, err)
			if len(trashed) != 1 || trashed[0].ID != drop {
				t.Fatalf("trash visible when the request authenticated = %#v, want %s", trashed, drop)
			}

			want := error(nil)
			switch name {
			case "Reveal exited":
				writeScopeOK(t, st.SetSessionRevealed(ctx, "session-manager", false))
			case "Library revoked":
				_, err := st.SetProfileLibraries(ctx, "profile-default", nil)
				writeScopeOK(t, err)
			case "device revoked":
				writeScopeOK(t, st.RevokeDevice(ctx, "device-mac"))
				want = ErrDeviceRevoked
			case "session expired":
				execWriteScopeSQL(t, st, `UPDATE auth_session SET expires_at_ms = 1 WHERE id = ?`, "session-manager")
				want = ErrSessionExpired
			case "Profile disabled":
				execWriteScopeSQL(t, st, `UPDATE profile SET disabled = 1 WHERE id = ?`, "profile-default")
				want = ErrProfileDisabled
			case "Manager demoted":
				_, err := st.SetDeviceRole(ctx, "device-mac", DeviceRoleViewer)
				writeScopeOK(t, err)
				want = errPlaneMediaNotFound
			}

			if name == "allowed" {
				writeScopeOK(t, st.RestoreMedia(ctx, drop, filter))
				assertMediaLive(t, st, drop)
				return
			}
			unchanged := assertWriteScopeUnchanged(t, st.catalogR, st.eventsR)
			err = st.RestoreMedia(ctx, drop, filter)
			switch {
			case want != nil && !errors.Is(err, want):
				t.Fatalf("RestoreMedia refusal = %v, want %v", err, want)
			case want == nil && (err == nil || err.Error() != "media not found"):
				t.Fatalf("RestoreMedia refusal = %v, want media not found", err)
			}
			unchanged()
		})
	}
}
