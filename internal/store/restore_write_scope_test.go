package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// mergeWriteScopeFixture seeds a two-member duplicate cluster in library-local
// and a scoped Manager caller (profile-default on session-manager) that can see
// both members when the request authenticates.
func mergeWriteScopeFixture(t *testing.T, revealed bool) (st *Store, root string, keep, drop MediaID, filter LibraryFilter) {
	t.Helper()
	st = openSeeded(t)
	ctx := t.Context()
	root = t.TempDir()
	writeScopeOK(t, st.SetLibraryRoots(ctx, "library-local", []string{root}))
	dup := "00000000cccc0042"
	keep = importFileOnDisk(t, st, "library-local", filepath.Join(root, "keep.mp4"), "Keep", dup)
	drop = importFileOnDisk(t, st, "library-local", filepath.Join(root, "drop.mp4"), "Drop", dup)
	writeScopeOK(t, st.UpdateLibraryRestricted(ctx, "library-local", revealed))
	_, err := st.SetProfileLibraries(ctx, "profile-default", []LibraryID{"library-local"})
	writeScopeOK(t, err)
	writeScopeOK(t, st.SetSessionRevealed(ctx, "session-manager", revealed))
	st.SetCertificationScales(map[string][]string{writeScopePlugin: {"low", "high"}})
	execWriteScopeSQL(t, st, `UPDATE library SET plugin_id = ? WHERE id = ?`, writeScopePlugin, "library-local")
	filter = LibraryFilter{AllowedIDs: []LibraryID{"library-local"}, Revealed: revealed}.
		WithWriteScope("profile-default", "session-manager", LibraryWriteManager)
	return st, root, keep, drop, filter
}

func assertMediaLive(t *testing.T, st *Store, ids ...MediaID) {
	t.Helper()
	all := LibraryFilter{AllLibraries: true, Revealed: true}
	for _, id := range ids {
		if _, err := st.Media(context.Background(), id, all); err != nil {
			t.Errorf("media %s is no longer live: %v", id, err)
		}
	}
}

// TestRestoreMediaRechecksLiveScope proves a trash restore resolves the
// caller's live Reveal, grants and credentials inside the write transaction,
// not the request-time snapshot (CORE-3164).
func TestRestoreMediaRechecksLiveScope(t *testing.T) {
	t.Parallel()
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
