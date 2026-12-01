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

// TestMergeApplyRechecksLiveScope proves a duplicate merge resolves the
// caller's live Reveal, grants, ceilings and credentials inside the write
// transaction, not the request-time snapshot (CORE-3164, CORE-3768).
func TestMergeApplyRechecksLiveScope(t *testing.T) {
	for _, name := range []string{
		"Reveal exited", "Library revoked", "ceiling tightened", "device revoked",
		"session expired", "Profile disabled", "Manager demoted",
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			st, _, keep, drop, filter := mergeWriteScopeFixture(t, name == "Reveal exited")
			if _, err := st.Media(ctx, keep, filter); err != nil {
				t.Fatalf("keep not visible when the request authenticated: %v", err)
			}

			want := error(ValidationError("unknown library"))
			switch name {
			case "Reveal exited":
				writeScopeOK(t, st.SetSessionRevealed(ctx, "session-manager", false))
			case "Library revoked":
				_, err := st.SetProfileLibraries(ctx, "profile-default", nil)
				writeScopeOK(t, err)
			case "ceiling tightened":
				for _, id := range []MediaID{keep, drop} {
					writeScopeOK(t, st.SetMediaFields(ctx, id, []MediaField{{Name: certificationField, Type: EntityFieldText, Text: "high"}}))
				}
				_, err := st.SetProfileCertificationCeiling(ctx, "profile-default", ProfileCertificationCeiling{PluginID: writeScopePlugin, Ceiling: "low"})
				writeScopeOK(t, err)
				want = ValidationError("keep media is not part of a duplicate cluster")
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

			unchanged := assertWriteScopeUnchanged(t, st.catalogR, st.eventsR)
			_, err := st.MergeApply(ctx, "library-local", keep, filter, time.Now().UTC())
			if !errors.Is(err, want) {
				t.Fatalf("MergeApply refusal = %v, want %v", err, want)
			}
			unchanged()
			assertMediaLive(t, st, keep, drop)
		})
	}
}

// TestMergeApplyScopedCallerLeavesHiddenMembers proves a scoped caller merges
// the cluster it can see and leaves a member above its live ceiling alone.
func TestMergeApplyScopedCallerLeavesHiddenMembers(t *testing.T) {
	ctx := t.Context()
	st, root, keep, drop, filter := mergeWriteScopeFixture(t, false)
	hidden := importFileOnDisk(t, st, "library-local", filepath.Join(root, "hidden.mp4"), "Hidden", "00000000cccc0042")
	for id, rating := range map[MediaID]string{keep: "low", drop: "low", hidden: "high"} {
		writeScopeOK(t, st.SetMediaFields(ctx, id, []MediaField{{Name: certificationField, Type: EntityFieldText, Text: rating}}))
	}
	_, err := st.SetProfileCertificationCeiling(ctx, "profile-default", ProfileCertificationCeiling{PluginID: writeScopePlugin, Ceiling: "low"})
	writeScopeOK(t, err)

	batch, err := st.MergeApply(ctx, "library-local", keep, filter, time.Now().UTC())
	writeScopeOK(t, err)
	if batch.Affected != 1 {
		t.Fatalf("scoped merge batch = %#v, want only the visible duplicate trashed", batch)
	}
	assertMediaLive(t, st, keep, hidden)
	if _, err := st.Media(ctx, drop, LibraryFilter{AllLibraries: true, Revealed: true}); err == nil {
		t.Fatal("visible duplicate was not trashed")
	}
}
