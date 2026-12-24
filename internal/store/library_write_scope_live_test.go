package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// liveScopeCase names a policy change made between authentication (when the
// request filter was built) and the write. "control" changes nothing and
// proves each write succeeds with the same fixture, so a refusal in the other
// cases comes from the live scope and not from the setup.
var liveScopeCases = []string{"control", "Reveal exited", "Library revoked", "device revoked"}

type liveScopeFixture struct {
	st        *Store
	targets   []Media
	encrypted Media
	filter    func(LibraryWriteRequirements) LibraryFilter
	revoke    func()
	unchanged func(t *testing.T) func()
}

func newLiveScopeFixture(t *testing.T, name string) liveScopeFixture {
	t.Helper()
	ctx := t.Context()
	st, private := seededEncryptedMedia(t, "live-scope")
	t.Cleanup(func() { _ = st.Close() })
	targets := []Media{{ID: "media-archive", LibraryID: "library-archive"}, private}
	profile, session, device := ProfileID("profile-default"), SessionID("session-manager"), DeviceID("device-mac")
	libraries := []LibraryID{targets[0].LibraryID, targets[1].LibraryID}
	revealed := name == "Reveal exited"
	for _, library := range libraries {
		writeScopeOK(t, st.UpdateLibraryRestricted(ctx, library, revealed))
	}
	_, err := st.SetProfileLibraries(ctx, profile, libraries)
	writeScopeOK(t, err)
	writeScopeOK(t, st.SetSessionRevealed(ctx, session, revealed))
	writeScopeOK(t, st.SetSessionAdminUntil(ctx, session, time.Now().Add(time.Hour)))
	return liveScopeFixture{
		st:        st,
		targets:   targets,
		encrypted: private,
		filter: func(requirements LibraryWriteRequirements) LibraryFilter {
			return LibraryFilter{AllowedIDs: libraries, Revealed: revealed}.WithWriteScope(profile, session, requirements)
		},
		revoke: func() {
			switch name {
			case "Reveal exited":
				writeScopeOK(t, st.SetSessionRevealed(ctx, session, false))
			case "Library revoked":
				_, err := st.SetProfileLibraries(ctx, profile, nil)
				writeScopeOK(t, err)
			case "device revoked":
				writeScopeOK(t, st.RevokeDevice(ctx, device))
			}
		},
		unchanged: func(t *testing.T) func() {
			if name == "control" {
				return func() {}
			}
			return assertWriteScopeUnchanged(t, st.catalogR, st.encryptedDBs[private.LibraryID].reader, st.eventsR)
		},
	}
}

// checkLiveScopeResult requires success in the control case, ErrDeviceRevoked
// after a device revocation, and some refusal after a policy change.
func checkLiveScopeResult(t *testing.T, name, operation string, err error) {
	t.Helper()
	switch name {
	case "control":
		if err != nil {
			t.Errorf("%s control failed: %v", operation, err)
		}
	case "device revoked":
		if !errors.Is(err, ErrDeviceRevoked) {
			t.Errorf("%s after device revocation = %v, want ErrDeviceRevoked", operation, err)
		}
	default:
		if err == nil {
			t.Errorf("%s after %s committed, want a refusal", operation, name)
		}
	}
}

func TestLiveWriteScopeMarkers(t *testing.T) {
	for _, name := range liveScopeCases {
		t.Run(name, func(t *testing.T) {
			ctx, fx := t.Context(), newLiveScopeFixture(t, name)
			now := time.Now().UTC()
			// Markers reference catalog media, so only the shared plane carries them.
			targets := fx.targets[:1]
			setup := fx.filter(LibraryWriteManager)
			type markers struct{ update, remove, restore Marker }
			byTarget := map[MediaID]markers{}
			for _, target := range targets {
				var m markers
				var err error
				m.update, err = fx.st.CreateMarker(ctx, Marker{MediaID: target.ID, Title: "update", StartSeconds: 1}, setup, now)
				writeScopeOK(t, err)
				m.remove, err = fx.st.CreateMarker(ctx, Marker{MediaID: target.ID, Title: "remove", StartSeconds: 2}, setup, now)
				writeScopeOK(t, err)
				m.restore, err = fx.st.CreateMarker(ctx, Marker{MediaID: target.ID, Title: "restore", StartSeconds: 3}, setup, now)
				writeScopeOK(t, err)
				_, err = fx.st.DeleteMarker(ctx, m.restore.ID, setup)
				writeScopeOK(t, err)
				byTarget[target.ID] = m
			}
			filter := fx.filter(LibraryWriteManager)
			fx.revoke()
			unchanged := fx.unchanged(t)
			for _, target := range targets {
				m := byTarget[target.ID]
				_, err := fx.st.CreateMarker(ctx, Marker{MediaID: target.ID, Title: "create", StartSeconds: 4}, filter, now)
				checkLiveScopeResult(t, name, "create marker "+string(target.LibraryID), err)
				m.update.Title = "updated"
				_, err = fx.st.UpdateMarker(ctx, m.update, filter, now)
				checkLiveScopeResult(t, name, "update marker "+string(target.LibraryID), err)
				_, err = fx.st.DeleteMarker(ctx, m.remove.ID, filter)
				checkLiveScopeResult(t, name, "delete marker "+string(target.LibraryID), err)
				_, err = fx.st.RestoreMarker(ctx, m.restore.ID, filter, now)
				checkLiveScopeResult(t, name, "restore marker "+string(target.LibraryID), err)
			}
			unchanged()
		})
	}
}

func TestLiveWriteScopeManagedPaths(t *testing.T) {
	for _, name := range liveScopeCases {
		t.Run(name, func(t *testing.T) {
			ctx, fx := t.Context(), newLiveScopeFixture(t, name)
			now := time.Now().UTC()
			library := LibraryID("library-archive")
			root, err := filepath.EvalSymlinks(t.TempDir())
			writeScopeOK(t, err)
			writeScopeOK(t, fx.st.SetLibraryRoots(ctx, library, []string{root}))
			importFileOnDisk(t, fx.st, library, filepath.Join(root, "batch.mp4"), "Batch", "00000000eeee3808")
			for _, file := range []string{"rename.txt", "move.txt", "delete.txt", "trashed.txt"} {
				writeScopeOK(t, os.WriteFile(filepath.Join(root, file), []byte(file), 0o600))
			}
			writeScopeOK(t, os.Mkdir(filepath.Join(root, "destination"), 0o750))
			setup := fx.filter(LibraryWriteManager)
			trash, err := fx.st.DeleteManagedPath(ctx, library, filepath.Join(root, "trashed.txt"), setup, now)
			writeScopeOK(t, err)
			filter := fx.filter(LibraryWriteManager)
			fx.revoke()
			unchanged := fx.unchanged(t)
			before := managedTree(t, root)

			_, err = fx.st.CreateManagedFolder(ctx, library, root, "created", filter)
			checkLiveScopeResult(t, name, "create folder", err)
			_, err = fx.st.RenameManagedPath(ctx, library, filepath.Join(root, "rename.txt"), "renamed.txt", filter)
			checkLiveScopeResult(t, name, "rename", err)
			_, err = fx.st.BatchRenameManagedPaths(ctx, library, []ManagedPathRename{{Path: filepath.Join(root, "batch.mp4"), Name: "batched.mp4"}}, filter, now)
			checkLiveScopeResult(t, name, "batch rename", err)
			_, err = fx.st.MoveManagedPath(ctx, library, filepath.Join(root, "move.txt"), filepath.Join(root, "destination"), filter)
			checkLiveScopeResult(t, name, "move", err)
			_, err = fx.st.DeleteManagedPath(ctx, library, filepath.Join(root, "delete.txt"), filter, now)
			checkLiveScopeResult(t, name, "delete", err)
			_, err = fx.st.RestoreManagedPath(ctx, library, trash.TrashID, filter, now)
			checkLiveScopeResult(t, name, "restore", err)
			_, err = fx.st.OrganizeApply(ctx, library, "{title}", filter, now)
			checkLiveScopeResult(t, name, "organize apply", err)

			unchanged()
			if after := managedTree(t, root); name != "control" && after != before {
				t.Errorf("refused managed writes touched the filesystem:\nbefore %s\nafter  %s", before, after)
			}
		})
	}
}

// managedTree lists every path under root so a test can prove a refused
// managed write never reached the filesystem.
func managedTree(t *testing.T, root string) string {
	t.Helper()
	var tree string
	writeScopeOK(t, filepath.WalkDir(root, func(path string, _ os.DirEntry, err error) error {
		tree += path + "\n"
		return err
	}))
	return tree
}

func TestLiveWriteScopeCollections(t *testing.T) {
	for _, name := range liveScopeCases {
		t.Run(name, func(t *testing.T) {
			ctx, fx := t.Context(), newLiveScopeFixture(t, name)
			now := time.Now().UTC()
			setup := fx.filter(0)
			type pair struct{ empty, full, private Collection }
			byTarget := map[MediaID]pair{}
			for _, target := range fx.targets {
				var p pair
				var err error
				p.empty, err = fx.st.CreateCollection(ctx, Collection{LibraryID: target.LibraryID, Name: "empty"}, now)
				writeScopeOK(t, err)
				p.private, err = fx.st.CreateCollection(ctx, Collection{LibraryID: target.LibraryID, Name: "private", OwnerProfileID: "profile-default"}, now)
				writeScopeOK(t, err)
				p.full, err = fx.st.CreateCollection(ctx, Collection{LibraryID: target.LibraryID, Name: "full"}, now)
				writeScopeOK(t, err)
				_, err = fx.st.AddCollectionMedia(ctx, p.full.ID, []MediaID{target.ID}, setup, now)
				writeScopeOK(t, err)
				byTarget[target.ID] = p
			}
			filter := fx.filter(0)
			owner := fx.filter(0)
			owner.ViewerProfileID = "profile-default"
			fx.revoke()
			unchanged := fx.unchanged(t)
			for _, target := range fx.targets {
				p := byTarget[target.ID]
				_, err := fx.st.AddCollectionMedia(ctx, p.empty.ID, []MediaID{target.ID}, filter, now)
				checkLiveScopeResult(t, name, "add collection media "+string(target.LibraryID), err)
				_, err = fx.st.ReorderCollectionMedia(ctx, p.full.ID, []MediaID{target.ID}, filter, now)
				checkLiveScopeResult(t, name, "reorder collection media "+string(target.LibraryID), err)
				_, err = fx.st.SetCollectionShares(ctx, p.private.ID, CollectionShares{Ambient: true}, owner, now)
				checkLiveScopeResult(t, name, "set collection shares "+string(target.LibraryID), err)
				_, err = fx.st.RemoveCollectionMedia(ctx, p.full.ID, []MediaID{target.ID}, filter, now)
				checkLiveScopeResult(t, name, "remove collection media "+string(target.LibraryID), err)
			}
			unchanged()
		})
	}
}

func TestLiveWriteScopeCurationAndAITags(t *testing.T) {
	for _, name := range liveScopeCases {
		t.Run(name, func(t *testing.T) {
			ctx, fx := t.Context(), newLiveScopeFixture(t, name)
			now := time.Now().UTC()
			for _, target := range fx.targets {
				entity := widgetEntity(EntityID(target.ID), target.LibraryID)
				writeScopeOK(t, fx.st.UpsertEntity(ctx, entity))
				writeScopeOK(t, fx.st.UpsertEntityRelation(ctx, EntityRelation{FromEntityID: entity.ID, ToMediaID: target.ID, Name: "member"}))
			}
			archive := fx.targets[0]
			writeScopeOK(t, fx.st.ProposePendingAITag(ctx, PendingAITag{
				ID: "live-scope-tag", MediaID: archive.ID, TagKind: "mood", Value: "noir", ProposedBy: "ai",
			}))
			rule, err := fx.st.CreateRetentionRule(ctx, RetentionRule{
				Enabled:         true,
				TargetLibraryID: archive.LibraryID, GraceDays: 2, RevealedAtAuthoring: true,
			}, now)
			writeScopeOK(t, err)
			_, _, err = fx.st.ApplyRetentionRules(ctx, now)
			writeScopeOK(t, err)
			manager, admin := fx.filter(LibraryWriteManager), fx.filter(LibraryWriteAdmin)
			fx.revoke()
			unchanged := fx.unchanged(t)
			for _, target := range fx.targets {
				relation := EntityRelation{FromEntityID: EntityID(target.ID), ToMediaID: target.ID, Name: "member"}
				checkLiveScopeResult(t, name, "place relation "+string(target.LibraryID),
					fx.st.PlaceEntityRelation(ctx, relation, 0, manager))
			}
			checkLiveScopeResult(t, name, "promote AI tag", fx.st.PromotePendingAITag(ctx, "live-scope-tag", admin))
			checkLiveScopeResult(t, name, "retention hold",
				fx.st.SetRetentionCandidateHold(ctx, rule.ID, archive.ID, true, manager, now))
			unchanged()
		})
	}
}

func TestLiveWriteScopeProfileState(t *testing.T) {
	for _, name := range liveScopeCases {
		t.Run(name, func(t *testing.T) {
			ctx, fx := t.Context(), newLiveScopeFixture(t, name)
			profile := ProfileID("profile-default")
			writeScopeOK(t, fx.st.CreateNotification(ctx, Notification{
				ID: "live-scope-notice", RecipientProfileID: profile, Kind: NotificationSystem,
				Title: "notice", LibraryID: fx.targets[0].LibraryID, CreatedAt: time.Now().UTC(),
			}))
			filter := fx.filter(0)
			fx.revoke()
			unchanged := fx.unchanged(t)
			for _, target := range fx.targets {
				item := ItemTarget{MediaID: target.ID}
				suffix := " " + string(target.LibraryID)
				checkLiveScopeResult(t, name, "favorite"+suffix, fx.st.SetMediaFavorite(ctx, profile, target.ID, true, filter))
				_, err := fx.st.SetItemWatched(ctx, profile, item, true, filter)
				checkLiveScopeResult(t, name, "watched"+suffix, err)
				checkLiveScopeResult(t, name, "watchlisted"+suffix, fx.st.SetItemWatchlisted(ctx, profile, item, true, filter))
				checkLiveScopeResult(t, name, "rating"+suffix, fx.st.SetItemRating(ctx, profile, item, 4, filter))
				_, err = fx.st.SetContinueWatchingHidden(ctx, profile, target.ID, true, filter)
				checkLiveScopeResult(t, name, "continue watching hidden"+suffix, err)
			}
			found, err := fx.st.MarkNotificationRead(ctx, "live-scope-notice", profile, filter)
			if err == nil && !found {
				err = errors.New("notification not found")
			}
			checkLiveScopeResult(t, name, "mark notification read", err)
			unchanged()
		})
	}
}
