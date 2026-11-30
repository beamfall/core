package store

import (
	"database/sql"
	"errors"
	"testing"
	"time"
)

const writeScopePlugin = "write-scope-test"

var writeScopeFields = []MediaField{{Name: "summary", Type: EntityFieldText, Text: "Edited"}}

func writeScopeOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestLibraryWriteScopeRefusals(t *testing.T) {
	for _, name := range []string{
		"Reveal exited", "Library revoked", "Media grant revoked", "ceiling tightened", "device revoked",
		"session expired", "Profile disabled", "session ended", "Profile switched", "Manager demoted", "adult changed",
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			st, private := seededEncryptedMedia(t, "scoped-write")
			t.Cleanup(func() { _ = st.Close() })
			targets := []Media{{ID: "media-archive", LibraryID: "library-archive"}, private}
			profile, session, device := ProfileID("profile-default"), SessionID("session-manager"), DeviceID("device-mac")
			requirements := LibraryWriteManager
			if name == "Media grant revoked" {
				profile, session, device = "profile-managed", "session-managed", "device-tv"
				_, err := st.SetDeviceRole(ctx, device, DeviceRoleManager)
				writeScopeOK(t, err)
			}
			libraries := []LibraryID{targets[0].LibraryID, targets[1].LibraryID}
			revealed := name == "Reveal exited"
			for _, library := range libraries {
				writeScopeOK(t, st.UpdateLibraryRestricted(ctx, library, revealed))
			}
			_, err := st.SetProfileLibraries(ctx, profile, libraries)
			writeScopeOK(t, err)
			writeScopeOK(t, st.SetSessionRevealed(ctx, session, revealed))
			st.SetCertificationScales(map[string][]string{writeScopePlugin: {"low", "high"}})
			filter := LibraryFilter{AllowedIDs: libraries, Revealed: revealed}

			for _, target := range targets {
				execWriteScopeSQL(t, st, `UPDATE library SET plugin_id = ? WHERE id = ?`, writeScopePlugin, target.LibraryID)
				writeScopeOK(t, st.SetMediaFields(ctx, target.ID, []MediaField{{Name: certificationField, Type: EntityFieldText, Text: "high"}}))
				entity := widgetEntity(EntityID(target.ID), target.LibraryID)
				writeScopeOK(t, st.UpsertEntity(ctx, entity))
				writeScopeOK(t, st.UpsertEntityRelation(ctx, EntityRelation{FromEntityID: entity.ID, ToMediaID: target.ID, Name: "member"}))
			}
			if name == "ceiling tightened" || name == "Media grant revoked" {
				ceiling := ProfileCertificationCeiling{PluginID: writeScopePlugin, Ceiling: "high"}
				if name == "Media grant revoked" {
					ceiling.Ceiling = "low"
					execWriteScopeSQL(t, st, `INSERT INTO access_grant (id, profile_id, media_id, created_at_ms, updated_at_ms)
						VALUES ('write-grant', ?, ?, 0, 0)`, profile, targets[0].ID)
					// The shared grant table cannot reference a private row.
					// Include its ID only in the request snapshot to prove it
					// cannot exempt a private target from the live ceiling.
					filter.GrantedMediaIDs = []MediaID{targets[0].ID, targets[1].ID}
				}
				p, err := st.SetProfileCertificationCeiling(ctx, profile, ceiling)
				writeScopeOK(t, err)
				filter.Certification = st.CertificationConstraints(p.CertificationCeilings)
			}
			if name == "adult changed" {
				requirements |= LibraryWriteAdult
			}
			filter = filter.WithWriteScope(profile, session, requirements)
			for _, target := range targets {
				_, err := st.Media(ctx, target.ID, filter)
				writeScopeOK(t, err)
			}

			var want error = errPlaneMediaNotFound
			switch name {
			case "Reveal exited":
				writeScopeOK(t, st.SetSessionRevealed(ctx, session, false))
			case "Library revoked":
				_, err := st.SetProfileLibraries(ctx, profile, nil)
				writeScopeOK(t, err)
			case "Media grant revoked":
				writeScopeOK(t, st.RevokeAccessGrant(ctx, profile, targets[0].ID))
			case "ceiling tightened":
				_, err := st.SetProfileCertificationCeiling(ctx, profile, ProfileCertificationCeiling{PluginID: writeScopePlugin, Ceiling: "low"})
				writeScopeOK(t, err)
			case "device revoked":
				writeScopeOK(t, st.RevokeDevice(ctx, device))
				want = ErrDeviceRevoked
			case "session expired":
				execWriteScopeSQL(t, st, `UPDATE auth_session SET expires_at_ms = 1 WHERE id = ?`, session)
				want = ErrSessionExpired
			case "Profile disabled":
				execWriteScopeSQL(t, st, `UPDATE profile SET disabled = 1 WHERE id = ?`, profile)
				want = ErrProfileDisabled
			case "session ended":
				execWriteScopeSQL(t, st, `DELETE FROM auth_session WHERE id = ?`, session)
				want = ErrSessionNotFound
			case "Profile switched":
				execWriteScopeSQL(t, st, `UPDATE auth_session SET profile_id = 'profile-managed' WHERE id = ?`, session)
				want = ErrSessionProfileMismatch
			case "Manager demoted":
				_, err := st.SetDeviceRole(ctx, device, DeviceRoleViewer)
				writeScopeOK(t, err)
			case "adult changed":
				execWriteScopeSQL(t, st, `UPDATE profile SET kind = 'managed' WHERE id = ?`, profile)
			}

			unchanged := assertWriteScopeUnchanged(t, st.catalogR, st.encryptedDBs[private.LibraryID].reader, st.eventsR)
			now := time.Now().UTC()
			for _, target := range targets {
				t.Run(string(target.LibraryID), func(t *testing.T) {
					relation := EntityRelation{FromEntityID: EntityID(target.ID), ToMediaID: target.ID, Name: "member"}
					activity := ActivityEntry{OperationID: "scoped-write", OccurredAt: now}
					_, lockErr := st.SetMediaFieldLock(ctx, target.ID, "summary", true, filter)
					_, bulkErr := st.BulkEditApply(ctx, []MediaID{target.ID}, writeScopeFields, filter, now)
					_, setErr := st.SetOperatorMediaRelation(ctx, relation, Entity{}, filter, activity)
					relationWant := want
					switch name {
					case "Reveal exited", "Library revoked", "Media grant revoked", "ceiling tightened":
						relationWant = ValidationError("unknown media")
					}
					for _, result := range []struct {
						operation string
						got, want error
					}{
						{"field lock", lockErr, want},
						{"bulk edit", bulkErr, want},
						{"relation set", setErr, relationWant},
						{"relation remove", st.RemoveOperatorMediaRelation(ctx, relation, filter, activity), relationWant},
						{"trash", st.TrashMedia(ctx, target.ID, filter), want},
					} {
						if !errors.Is(result.got, result.want) {
							t.Errorf("%s refusal = %v, want %v", result.operation, result.got, result.want)
						}
					}
				})
			}
			unchanged()
		})
	}
}

func TestLibraryWriteScopeHoldsPolicyThroughCommit(t *testing.T) {
	for _, plane := range []string{"shared", "encrypted"} {
		for _, change := range []string{"Reveal exit", "device revocation", "Library revocation"} {
			t.Run(plane+"/"+change, func(t *testing.T) {
				ctx := t.Context()
				st, target := seededEncryptedMedia(t, "scoped-commit")
				t.Cleanup(func() { _ = st.Close() })
				if plane == "shared" {
					target = Media{ID: "media-archive", LibraryID: "library-archive"}
				}
				writeScopeOK(t, st.UpdateLibraryRestricted(ctx, target.LibraryID, true))
				writeScopeOK(t, st.SetSessionRevealed(ctx, "session-manager", true))
				filter := (LibraryFilter{AllowedIDs: []LibraryID{target.LibraryID}, Revealed: true}).
					WithWriteScope("profile-default", "session-manager", LibraryWriteManager|LibraryWriteAdult)

				paused, resume := make(chan struct{}), make(chan struct{})
				st.libraryWriteCommitHook = func() { close(paused); <-resume }
				wrote, changed := make(chan error, 1), make(chan error, 1)
				go func() {
					_, err := st.SetMediaFieldLock(ctx, target.ID, "summary", true, filter)
					wrote <- err
				}()
				select {
				case <-paused:
				case err := <-wrote:
					t.Fatalf("write never reached precommit: %v", err)
				case <-time.After(5 * time.Second):
					close(resume)
					t.Fatal("write timed out before precommit")
				}
				started := make(chan struct{})
				go func() {
					close(started)
					switch change {
					case "Reveal exit":
						changed <- st.SetSessionRevealed(ctx, "session-manager", false)
					case "device revocation":
						changed <- st.RevokeDevice(ctx, "device-mac")
					case "Library revocation":
						_, err := st.SetProfileLibraries(ctx, "profile-default", nil)
						changed <- err
					}
				}()
				<-started
				select {
				case err := <-changed:
					close(resume)
					<-wrote
					t.Fatalf("policy changed before the catalog write committed: %v", err)
				case <-time.After(50 * time.Millisecond):
				}
				close(resume)
				writeScopeOK(t, <-wrote)
				writeScopeOK(t, <-changed)
				st.libraryWriteCommitHook = nil
				if _, err := st.SetMediaFieldLock(ctx, target.ID, "summary", false, filter); err == nil {
					t.Fatal("a later write was allowed")
				}
				locks, err := st.MediaFieldLocks(ctx, target.ID, LibraryFilter{AllLibraries: true, Revealed: true})
				writeScopeOK(t, err)
				if !fieldLocked(locks, "summary") {
					t.Fatal("the committed lock was lost")
				}
			})
		}
	}
}

func TestLibraryWriteScopeTrashRefusesUnmovedRows(t *testing.T) {
	st, private := seededEncryptedMedia(t, "no-trash")
	t.Cleanup(func() { _ = st.Close() })
	ctx := t.Context()
	filter := (LibraryFilter{AllLibraries: true, Revealed: true}).WithWriteScope("profile-default", "session-revealed", 0)
	for _, id := range []MediaID{"media-archive", private.ID} {
		_, err := st.Media(ctx, id, filter)
		writeScopeOK(t, err)
	}
	execWriteScopeSQL(t, st, `CREATE TRIGGER ignore_test_trash BEFORE UPDATE OF trashed_at_ms ON media
		WHEN OLD.id = 'media-archive' BEGIN SELECT RAISE(IGNORE); END`)
	tx, err := st.catalogW.BeginTx(ctx, nil)
	writeScopeOK(t, err)
	moved, err := setMediaTrashedAt(ctx, tx, "media-archive", time.Now())
	writeScopeOK(t, tx.Rollback())
	if err != nil || moved {
		t.Fatalf("zero-row trigger fixture moved = %t, error = %v", moved, err)
	}
	unchanged := assertWriteScopeUnchanged(t, st.catalogR, st.encryptedDBs[private.LibraryID].reader, st.eventsR)
	for _, id := range []MediaID{"media-archive", private.ID} {
		if err := st.TrashMedia(t.Context(), id, filter); !errors.Is(err, errPlaneMediaNotFound) {
			t.Errorf("TrashMedia(%s) = %v, want refusal", id, err)
		}
	}
	unchanged()
}

func TestLibraryWriteScopeExpiresAtFieldLockCommit(t *testing.T) {
	for _, plane := range []string{"shared", "encrypted"} {
		t.Run(plane, func(t *testing.T) {
			ctx := t.Context()
			st, target := seededEncryptedMedia(t, "expiring-write")
			t.Cleanup(func() { _ = st.Close() })
			if plane == "shared" {
				target = Media{ID: "media-archive", LibraryID: "library-archive"}
			}
			now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
			deadline := now.Add(time.Minute)
			st.now = func() time.Time { return now }
			execWriteScopeSQL(t, st, `UPDATE auth_session SET expires_at_ms = ? WHERE id = ?`,
				timeToMillis(deadline), "session-manager")
			readFilter := LibraryFilter{AllLibraries: true, Revealed: true}
			filter := readFilter.WithWriteScope("profile-default", "session-manager", LibraryWriteManager)
			writeScopeOK(t, st.SetSessionRevealed(ctx, "session-manager", true))
			locks, err := st.MediaFieldLocks(ctx, target.ID, readFilter)
			writeScopeOK(t, err)
			if fieldLocked(locks, "summary") {
				t.Fatal("fixture summary was already locked")
			}
			reached := false
			st.libraryWriteCommitHook = func() {
				reached = true
				now = deadline
			}
			if _, err := st.SetMediaFieldLock(ctx, target.ID, "summary", true, filter); !reached || !errors.Is(err, ErrSessionExpired) {
				t.Fatalf("precommit reached = %t, field lock error = %v, want session expiry", reached, err)
			}
			locks, err = st.MediaFieldLocks(ctx, target.ID, readFilter)
			writeScopeOK(t, err)
			if fieldLocked(locks, "summary") {
				t.Fatal("expired session committed the lock")
			}
		})
	}
}

func execWriteScopeSQL(t *testing.T, st *Store, query string, args ...any) {
	t.Helper()
	_, err := st.catalogW.ExecContext(t.Context(), query, args...)
	writeScopeOK(t, err)
}

func assertWriteScopeUnchanged(t *testing.T, databases ...*sql.DB) func() {
	t.Helper()
	version := func(conn *sql.Conn) int {
		var value int
		writeScopeOK(t, conn.QueryRowContext(t.Context(), "PRAGMA data_version").Scan(&value))
		return value
	}
	checks := make([]func(), 0, len(databases))
	for i, db := range databases {
		conn, err := db.Conn(t.Context())
		writeScopeOK(t, err)
		t.Cleanup(func() { _ = conn.Close() })
		before := version(conn)
		checks = append(checks, func() {
			if got := version(conn); got != before {
				t.Errorf("database %d committed during a refused write (version %d -> %d)", i, before, got)
			}
		})
	}
	return func() {
		for _, check := range checks {
			check()
		}
	}
}

func TestLibraryWriteScopeDoesNotGainRequestAccess(t *testing.T) {
	st, private := seededEncryptedMedia(t, "request-ceiling")
	t.Cleanup(func() { _ = st.Close() })
	ctx := t.Context()
	st.SetCertificationScales(map[string][]string{writeScopePlugin: {"low", "high"}})
	for _, target := range []Media{{ID: "media-archive", LibraryID: "library-archive"}, private} {
		writeScopeOK(t, st.UpdateLibraryRestricted(ctx, target.LibraryID, false))
		execWriteScopeSQL(t, st, `UPDATE library SET plugin_id = ? WHERE id = ?`, writeScopePlugin, target.LibraryID)
		writeScopeOK(t, st.SetMediaFields(ctx, target.ID, []MediaField{{Name: certificationField, Type: EntityFieldText, Text: "high"}}))
		filter := (LibraryFilter{
			AllowedIDs:    []LibraryID{target.LibraryID},
			Certification: []CertificationConstraint{{PluginID: writeScopePlugin, Allowed: []string{"low"}, Locked: true}},
		}).WithWriteScope("profile-default", "session-manager", LibraryWriteManager|LibraryWriteAdult)
		if _, err := st.SetMediaFieldLock(ctx, target.ID, "summary", true, filter); !errors.Is(err, errPlaneMediaNotFound) {
			t.Fatalf("field lock on %s returned %v with a stricter request ceiling", target.LibraryID, err)
		}
	}
}
