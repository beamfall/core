package store

import (
	"database/sql"
	"testing"
	"time"
)

// Capture the authenticated filter before changing policy, then invoke the same
// store entry points as GraphQL. data_version on each pinned reader detects any
// commit, including a batch marked undone or an audit/outbox-only change.
func TestScopedMutationsRecheckLiveLibraryAccess(t *testing.T) {
	const (
		profileID = "profile-default"
		sessionID = "session-revealed"
		winner    = "scope-winner"
		loser     = "scope-loser"
	)
	full := LibraryFilter{AllLibraries: true, Revealed: true}
	edit := []MediaField{{Name: "genre", Type: EntityFieldText, Text: "edited"}}
	for _, target := range []struct {
		family    string
		encrypted bool
	}{
		{"field lock", false}, {"trash", false}, {"entity merge", false},
		{"entity merge undo", false}, {"bulk edit apply", false},
		{"bulk edit undo", false}, {"version merge undo", false},
		{"relation set", false}, {"relation remove", false},
		{"field lock", true}, {"trash", true}, {"bulk edit apply", true},
		{"relation set", true}, {"relation remove", true},
	} {
		family := target.family
		name := family
		if target.encrypted {
			name += " encrypted"
		}
		for _, change := range []string{"exit Reveal", "revoke Library grant"} {
			t.Run(name+"/"+change, func(t *testing.T) {
				ctx := t.Context()
				now := time.Now().UTC()
				libraryID := LibraryID("library-archive")
				mediaID := MediaID("media-archive")
				relation := EntityRelation{FromEntityID: winner, ToMediaID: "media-alpha", Name: "member"}
				var st *Store
				if target.encrypted {
					var media Media
					st, media = seededEncryptedMedia(t, "write-scope")
					t.Cleanup(func() { _ = st.Close() })
					libraryID, mediaID = media.LibraryID, media.ID
					relation.ToMediaID = mediaID
					if err := st.UpdateLibraryRestricted(ctx, libraryID, true); err != nil {
						t.Fatal(err)
					}
				} else {
					st = openSeeded(t)
				}
				var batchID string
				switch family {
				case "entity merge", "entity merge undo", "relation set", "relation remove":
					for _, entity := range []Entity{
						widgetEntity(winner, libraryID),
						widgetEntity(loser, "library-local"),
					} {
						if err := st.UpsertEntity(ctx, entity); err != nil {
							t.Fatal(err)
						}
					}
				}
				entry := ActivityEntry{OperationID: "scope-relation", ProfileID: profileID, OccurredAt: now}
				switch family {
				case "entity merge undo":
					batch, err := st.MergeEntities(ctx, winner, loser, full, now)
					if err != nil || batch.Affected != 1 {
						t.Fatalf("prepare entity merge: %+v, %v", batch, err)
					}
					batchID = batch.ID
				case "bulk edit undo":
					batch, err := st.BulkEditApply(ctx, []MediaID{mediaID}, edit, full, now)
					if err != nil || batch.Affected != 1 {
						t.Fatalf("prepare bulk edit: %+v, %v", batch, err)
					}
					batchID = batch.ID
				case "version merge undo":
					libraryID = "library-local"
					keep, drop, _, _ := splitTitle(t, st)
					insertRawQueueRow(t, st, profileID, 0, drop)
					result, err := st.MergeSplitVersions(ctx, libraryID, []MediaID{keep, drop}, now)
					if err != nil || len(result.Merged) != 1 {
						t.Fatalf("prepare version merge: %+v, %v", result, err)
					}
					if err := st.UpdateLibraryRestricted(ctx, libraryID, true); err != nil {
						t.Fatal(err)
					}
					batchID = result.BatchID
				case "relation remove":
					if err := st.UpsertEntityRelation(ctx, relation); err != nil {
						t.Fatal(err)
					}
				}

				session, err := st.Session(ctx, sessionID)
				if err != nil || !session.Revealed {
					t.Fatalf("session preflight: %+v, %v", session, err)
				}
				profile, err := st.Profile(ctx, session.ProfileID)
				if err != nil {
					t.Fatal(err)
				}
				filter := LibraryFilter{
					AllowedIDs: profile.Library, Revealed: session.Revealed,
				}.WithWriteScope(profile.ID, session.ID)
				visible, err := st.LibraryVisible(ctx, libraryID, filter)
				if err != nil || !visible {
					t.Fatalf("Library must be visible at authentication: %v, %v", visible, err)
				}
				switch change {
				case "exit Reveal":
					if err := st.SetSessionRevealed(ctx, session.ID, false); err != nil {
						t.Fatal(err)
					}
				case "revoke Library grant":
					remaining := []LibraryID{"library-local"}
					if libraryID == "library-local" {
						remaining = []LibraryID{"library-archive"}
					}
					if _, err := st.SetProfileLibraries(ctx, profile.ID, remaining); err != nil {
						t.Fatal(err)
					}
				}
				assertCatalogUnchanged := assertNoDatabaseCommit(t, st.catalogR)
				assertEventsUnchanged := assertNoDatabaseCommit(t, st.eventsR)
				if target.encrypted {
					assertPrivateUnchanged := assertNoDatabaseCommit(t, st.encryptedDBs[libraryID].reader)
					defer assertPrivateUnchanged("encrypted catalog")
				}
				undoNow := now.Add(time.Minute)
				switch family {
				case "field lock":
					_, err = st.SetMediaFieldLock(ctx, mediaID, "summary", true, filter)
				case "trash":
					err = st.TrashMedia(ctx, mediaID, filter)
				case "entity merge":
					_, err = st.MergeEntities(ctx, winner, loser, filter, now)
				case "entity merge undo", "version merge undo", "bulk edit undo":
					_, err = st.UndoBatch(ctx, batchID, filter, undoNow)
				case "bulk edit apply":
					// A still-visible Media must not be changed as a partial batch.
					_, err = st.BulkEditApply(ctx, []MediaID{"media-alpha", mediaID}, edit, filter, now)
				case "relation set":
					_, err = st.SetOperatorMediaRelation(ctx, relation, Entity{}, filter, entry)
				case "relation remove":
					err = st.RemoveOperatorMediaRelation(ctx, relation, filter, entry)
				}
				if err == nil {
					t.Error("mutation did not refuse the stale scope")
				}
				if err != nil && err.Error() != "media not found" && err.Error() != "entity not found" &&
					err.Error() != "unknown media" && err.Error() != "unknown entity" && err.Error() != "batch not found" {
					t.Errorf("unexpected refusal: %v", err)
				}
				assertCatalogUnchanged("catalog")
				assertEventsUnchanged("events")
			})
		}
	}
}

func assertNoDatabaseCommit(t *testing.T, db *sql.DB) func(string) {
	t.Helper()
	ctx := t.Context()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	version := func() int {
		var v int
		if err := conn.QueryRowContext(ctx, "PRAGMA data_version").Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	before := version()
	return func(plane string) {
		t.Helper()
		if after := version(); after != before {
			t.Errorf("%s changed after refusal: data_version %d -> %d", plane, before, after)
		}
	}
}
