package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestOperatorRelationConcurrentHydrationAndRestart(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := migratedDataDir(t)
	st, err := Open(ctx, dir, Options{SeedDevelopmentData: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	filter := LibraryFilter{AllLibraries: true}
	operator := Entity{ID: "operator", Kind: "widget", LibraryID: "library-local", Title: "Operator"}
	derived := Entity{ID: "derived", Kind: "widget", LibraryID: "library-local", Title: "Derived"}
	for _, entity := range []Entity{operator, derived} {
		if err := st.EnsureEntity(ctx, entity); err != nil {
			t.Fatal(err)
		}
	}
	relation := EntityRelation{FromEntityID: operator.ID, ToMediaID: "media-alpha", Name: "member", Cardinality: "one", Attributes: map[string]string{"index": "3"}}
	hydrated := EntityRelation{FromEntityID: derived.ID, ToMediaID: relation.ToMediaID, Name: relation.Name, Cardinality: "one"}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 12 {
			if err := st.ReplaceMediaRelations(ctx, relation.ToMediaID, []EntityRelation{hydrated}); err != nil {
				t.Error(err)
				return
			}
			if err := st.UpsertHydratedEntityRelation(ctx, hydrated); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		_, err := st.SetOperatorMediaRelation(ctx, relation, Entity{}, filter, ActivityEntry{
			OperationID: "concurrent-operator-relation", ProfileID: "profile-default", OccurredAt: time.Now(),
		})
		if err != nil {
			t.Error(err)
		}
	}()
	wg.Wait()
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = Open(ctx, dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	// Even an additive writer missing cardinality honors the persisted lock.
	hydrated.Cardinality = ""
	if err := st.UpsertHydratedEntityRelation(ctx, hydrated); err != nil {
		t.Fatal(err)
	}
	rows, err := st.EntitiesForMedia(ctx, relation.ToMediaID, relation.Name, filter)
	if err != nil || len(rows) != 1 || rows[0].Entity.ID != operator.ID || !rows[0].OperatorLocked || rows[0].Attributes["index"] != "3" {
		t.Fatalf("rehydrated rows = %+v, %v", rows, err)
	}
}

func TestOperatorRelationAuditRecoversAfterPublicationFailure(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := openSeeded(t)
	filter := LibraryFilter{AllLibraries: true}
	entity := widgetEntity("entity-audit", "library-local")
	if err := st.EnsureEntity(ctx, entity); err != nil {
		t.Fatal(err)
	}
	if _, err := st.eventsW.ExecContext(ctx, `
		CREATE TEMP TRIGGER reject_relation_activity BEFORE INSERT ON activity_entry
		WHEN NEW.action = 'media.relation.set'
		BEGIN SELECT RAISE(FAIL, 'injected activity publication failure'); END
	`); err != nil {
		t.Fatal(err)
	}
	row := EntityRelation{FromEntityID: entity.ID, ToMediaID: "media-alpha", Name: "member"}
	event := ActivityEntry{OperationID: "deferred-activity", ProfileID: "profile-default", OccurredAt: time.Now()}
	if _, err := st.SetOperatorMediaRelation(ctx, row, Entity{}, filter, event); err != nil {
		t.Fatal(err)
	}
	var pending bool
	if err := st.catalogR.QueryRowContext(ctx, `
		SELECT pending_activity IS NOT NULL FROM media_relation_activity WHERE operation_id = ?
	`, event.OperationID).Scan(&pending); err != nil || !pending {
		t.Fatalf("publication was not deferred: pending=%v err=%v", pending, err)
	}
	if _, err := st.eventsW.ExecContext(ctx, `DROP TRIGGER reject_relation_activity`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		entries, err := st.ActivityEntries(ctx, ActivityQuery{Filter: filter})
		if err != nil {
			t.Fatal(err)
		}
		matches := 0
		for _, entry := range entries {
			if entry.OperationID == event.OperationID {
				matches++
				change := entry.MediaRelationChange
				if entry.ProfileID != event.ProfileID || change == nil || len(change.Before) != 0 ||
					len(change.After) != 1 || change.After[0].EntityID != entity.ID || change.After[0].LockedAtMS == nil {
					t.Fatalf("recovered activity = %+v, change = %+v", entry, change)
				}
			}
		}
		if matches != 1 {
			t.Fatalf("found %d copies of deferred activity", matches)
		}
	}
}

func TestOperatorRelationSurvivesEncryptedSeal(t *testing.T) {
	ctx := t.Context()
	st, media := seededEncryptedMedia(t, "operator-relation")
	defer st.Close()
	filter := LibraryFilter{AllLibraries: true, Revealed: true}
	entity := Entity{ID: "private-relation-entity", Kind: "widget", Title: "Private Group"}
	row := EntityRelation{FromEntityID: entity.ID, ToMediaID: media.ID, Name: "member", Cardinality: "one", Attributes: map[string]string{"private": "private value"}}
	if _, err := st.SetOperatorMediaRelation(ctx, row, entity, filter, ActivityEntry{
		OperationID: "encrypted-relation-activity", ProfileID: "profile-default", OccurredAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	var leaked bool
	if err := st.catalogR.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM media_relation_activity WHERE media_id = ?)`, media.ID).Scan(&leaked); err != nil || leaked {
		t.Fatalf("shared catalog leaked recovery rows: %v, %v", leaked, err)
	}
	var entryID int64
	var target string
	if err := st.eventsR.QueryRowContext(ctx, `SELECT id, target_id FROM activity_entry WHERE operation_id = 'encrypted-relation-activity'`).Scan(&entryID, &target); err != nil || target != "" {
		t.Fatalf("shared activity indexed private target %q, %v", target, err)
	}
	cipher := copyEncryptedLibraryDBCipher{}
	if err := st.SealEncryptedLibraryDB(ctx, media.LibraryID, cipher); err != nil {
		t.Fatal(err)
	}
	entry, err := st.ActivityByID(ctx, entryID, filter)
	if err != nil || entry.MediaRelationChange != nil {
		t.Fatalf("sealed recovery read = %+v, %v", entry, err)
	}
	if err := st.UnsealEncryptedLibraryDB(ctx, media.LibraryID, cipher); err != nil {
		t.Fatal(err)
	}
	rows, err := st.EntitiesForMedia(ctx, media.ID, "member", filter)
	if err != nil || len(rows) != 1 || !rows[0].OperatorLocked || rows[0].Entity.ID != entity.ID {
		t.Fatalf("unsealed relations = %+v, %v", rows, err)
	}
	entry, err = st.ActivityByID(ctx, entryID, filter)
	if err != nil || entry.MediaRelationChange == nil || len(entry.MediaRelationChange.After) != 1 ||
		entry.MediaRelationChange.After[0].Attributes["private"] != "private value" {
		t.Fatalf("unsealed activity = %+v, %v", entry, err)
	}
}

func TestOperatorRelationRemovalSurvivesMergeUndo(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	filter := LibraryFilter{AllLibraries: true}
	for _, id := range []EntityID{"merge-winner", "merge-loser"} {
		if err := st.UpsertEntity(ctx, widgetEntity(id, "library-local")); err != nil {
			t.Fatal(err)
		}
	}
	row := EntityRelation{FromEntityID: "merge-loser", ToMediaID: "media-alpha", Name: "member"}
	if err := st.UpsertEntityRelation(ctx, row); err != nil {
		t.Fatal(err)
	}
	batch, err := st.MergeEntities(ctx, "merge-winner", "merge-loser", filter, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	row.FromEntityID = "merge-winner"
	if err := st.RemoveOperatorMediaRelation(ctx, row, filter, ActivityEntry{
		OperationID: "remove-after-merge", ProfileID: "profile-default", OccurredAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UndoBatch(ctx, batch.ID, filter, time.Now()); !errors.Is(err, ErrOperatorRelationUndoConflict) {
		t.Fatalf("undo error = %v, want operator conflict", err)
	}
	rows, err := st.EntitiesForMedia(ctx, row.ToMediaID, row.Name, filter)
	if err != nil || len(rows) != 0 {
		t.Fatalf("removed relation returned: %+v, %v", rows, err)
	}
}

// TestOperatorRelationRechecksRestrictionInsideWrite restricts a Library after
// the visibility pre-check and before the write transaction opens. The write
// must refuse, for either endpoint, on both catalog planes and both verbs.
func TestOperatorRelationRechecksRestrictionInsideWrite(t *testing.T) {
	ctx := t.Context()
	filter := LibraryFilter{AllLibraries: true}
	restrictInWindow := func(st *Store, library LibraryID) {
		st.operatorRelationWriteHook = func() {
			// The hook runs under the store read lock, so write directly.
			if _, err := st.catalogW.ExecContext(ctx, `UPDATE library SET is_restricted = 1 WHERE id = ?`, library); err != nil {
				t.Fatal(err)
			}
		}
	}
	write := func(st *Store, row EntityRelation, entity Entity, remove bool, op string) error {
		event := ActivityEntry{OperationID: op, ProfileID: "profile-default", OccurredAt: time.Now()}
		if remove {
			return st.RemoveOperatorMediaRelation(ctx, row, filter, event)
		}
		_, err := st.SetOperatorMediaRelation(ctx, row, entity, filter, event)
		return err
	}
	for _, remove := range []bool{false, true} {
		verb := "set "
		if remove {
			verb = "remove "
		}
		t.Run(verb+"shared media endpoint", func(t *testing.T) {
			st := openSeeded(t)
			entity := widgetEntity("restricted-media-entity", "library-local")
			if err := st.EnsureEntity(ctx, entity); err != nil {
				t.Fatal(err)
			}
			row := EntityRelation{FromEntityID: entity.ID, ToMediaID: "media-alpha", Name: "member"}
			if err := st.UpsertEntityRelation(ctx, row); err != nil {
				t.Fatal(err)
			}
			restrictInWindow(st, "library-local")
			if err := write(st, row, Entity{}, remove, "restricted-media"); err == nil {
				t.Fatal("write committed after its Media's Library was restricted")
			}
			assertRelationRows(t, st, row, 1, false)
		})
		t.Run(verb+"shared entity endpoint", func(t *testing.T) {
			st := openSeeded(t)
			if err := st.UpdateLibraryRestricted(ctx, "library-archive", false); err != nil {
				t.Fatal(err)
			}
			entity := widgetEntity("restricted-source-entity", "library-archive")
			if err := st.EnsureEntity(ctx, entity); err != nil {
				t.Fatal(err)
			}
			row := EntityRelation{FromEntityID: entity.ID, ToMediaID: "media-alpha", Name: "member"}
			if err := st.UpsertEntityRelation(ctx, row); err != nil {
				t.Fatal(err)
			}
			restrictInWindow(st, "library-archive")
			if err := write(st, row, Entity{}, remove, "restricted-entity"); err == nil {
				t.Fatal("write committed after its Entity's Library was restricted")
			}
			assertRelationRows(t, st, row, 1, false)
		})
		t.Run(verb+"encrypted plane", func(t *testing.T) {
			st, media := seededEncryptedMedia(t, "restricted-relation")
			defer st.Close()
			entity := Entity{ID: "restricted-private-entity", Kind: "widget", Title: "Private"}
			row := EntityRelation{FromEntityID: entity.ID, ToMediaID: media.ID, Name: "member"}
			if remove {
				if _, err := st.SetOperatorMediaRelation(ctx, row, entity, filter, ActivityEntry{
					OperationID: "restricted-encrypted-seed", ProfileID: "profile-default", OccurredAt: time.Now(),
				}); err != nil {
					t.Fatal(err)
				}
			}
			restrictInWindow(st, media.LibraryID)
			if err := write(st, row, entity, remove, "restricted-encrypted"); err == nil {
				t.Fatal("encrypted write committed after its Library was restricted")
			}
			want := 0
			if remove {
				want = 1
			}
			// A refused removal keeps the seeded operator lock.
			assertRelationRows(t, st, row, want, remove)
		})
	}
}

func assertRelationRows(t *testing.T, st *Store, row EntityRelation, want int, locked bool) {
	t.Helper()
	st.operatorRelationWriteHook = nil
	rows, err := st.EntitiesForMedia(t.Context(), row.ToMediaID, row.Name, LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil || len(rows) != want {
		t.Fatalf("relation rows = %+v, %v; want %d", rows, err, want)
	}
	for _, got := range rows {
		if got.OperatorLocked != locked {
			t.Fatalf("refused write changed the operator lock: %+v", got)
		}
	}
}

// TestMergedRelationLeavesScraperCleanup (CORE-3131): a merge re-points the
// loser's scraper link to the winner as the operator's row, so the scraper's
// cleanup keeps it; undo restores the scraper's row and its cleanup.
func TestMergedRelationLeavesScraperCleanup(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	filter := LibraryFilter{AllLibraries: true}
	const scraper = "scraper:demo/item"
	for _, id := range []EntityID{"merge-winner", "merge-loser"} {
		if err := st.UpsertEntity(ctx, widgetEntity(id, "library-local")); err != nil {
			t.Fatal(err)
		}
	}
	row := EntityRelation{FromEntityID: "merge-loser", ToMediaID: "media-alpha", Name: "member", Writer: scraper}
	if err := st.UpsertEntityRelation(ctx, row); err != nil {
		t.Fatal(err)
	}
	batch, err := st.MergeEntities(ctx, "merge-winner", "merge-loser", filter, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	member := []WrittenRelation{{Kind: "widget", Name: "member"}}
	if err := st.RemoveWrittenMediaRelations(ctx, row.ToMediaID, scraper, member); err != nil {
		t.Fatal(err)
	}
	rows, err := st.EntitiesForMedia(ctx, row.ToMediaID, row.Name, filter)
	if err != nil || len(rows) != 1 || rows[0].Entity.ID != "merge-winner" {
		t.Fatalf("merged row after scraper cleanup = %+v, %v; want the winner kept", rows, err)
	}
	if _, err := st.UndoBatch(ctx, batch.ID, filter, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.RemoveWrittenMediaRelations(ctx, row.ToMediaID, scraper, member); err != nil {
		t.Fatal(err)
	}
	if rows, err = st.EntitiesForMedia(ctx, row.ToMediaID, row.Name, filter); err != nil || len(rows) != 0 {
		t.Fatalf("restored row after scraper cleanup = %+v, %v; want the scraper's row removed", rows, err)
	}
}

// TestHydratedRelationWrittenReportsLock (CORE-3131): the reporting upsert
// says false when an operator's lock kept the derived link out and true for
// a written Media or Entity link.
func TestHydratedRelationWrittenReportsLock(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	filter := LibraryFilter{AllLibraries: true}
	for _, id := range []EntityID{"operator", "derived"} {
		if err := st.UpsertEntity(ctx, widgetEntity(id, "library-local")); err != nil {
			t.Fatal(err)
		}
	}
	derived := EntityRelation{FromEntityID: "derived", ToMediaID: "media-alpha", Name: "member", Cardinality: "one"}
	if written, err := st.UpsertHydratedEntityRelationWritten(ctx, derived); err != nil || !written {
		t.Fatalf("unlocked write = %t, %v; want written", written, err)
	}
	if _, err := st.SetOperatorMediaRelation(ctx, EntityRelation{
		FromEntityID: "operator", ToMediaID: derived.ToMediaID, Name: derived.Name, Cardinality: "one",
	}, Entity{}, filter, ActivityEntry{OperationID: "lock-written", ProfileID: "profile-default", OccurredAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if written, err := st.UpsertHydratedEntityRelationWritten(ctx, derived); err != nil || written {
		t.Fatalf("locked write = %t, %v; want blocked", written, err)
	}
	parent := EntityRelation{FromEntityID: "derived", ToEntityID: "operator", Name: "parent"}
	if written, err := st.UpsertHydratedEntityRelationWritten(ctx, parent); err != nil || !written {
		t.Fatalf("entity write = %t, %v; want written", written, err)
	}
}

func TestOperatorEntityPrefixUsesTitleIndex(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	rows, err := st.catalogR.QueryContext(t.Context(), `
		EXPLAIN QUERY PLAN
		SELECT id, library_id, kind, title FROM entity
		WHERE library_id = ? AND kind = ? AND title LIKE ? ESCAPE '\'
		  AND trashed_at_ms IS NULL
		ORDER BY title COLLATE NOCASE, id LIMIT ?`, "library-local", "series", "north%", 50)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, auxiliary int
		var detail string
		if err := rows.Scan(&id, &parent, &auxiliary, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	details := strings.Join(plan, "\n")
	if !strings.Contains(details, "entity_library_kind_live_title_idx (library_id=? AND kind=? AND title>? AND title<?)") || strings.Contains(details, "TEMP B-TREE") {
		t.Fatalf("expected a Library-scoped ordered title prefix seek, query plan:\n%s", details)
	}
}

func TestOperatorEntityPrefixMergesPublicLibraryIndexStreams(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	statement, args := entityNameWindow([]LibraryID{"library-local", "library-archive"}, "series", "north%", 50, 0)
	rows, err := st.catalogR.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+statement, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, auxiliary int
		var detail string
		if err := rows.Scan(&id, &parent, &auxiliary, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	details := strings.Join(plan, "\n")
	const seek = "entity_library_kind_live_title_idx (library_id=? AND kind=? AND title>? AND title<?)"
	if strings.Count(details, seek) != 2 || strings.Contains(details, "TEMP B-TREE") {
		t.Fatalf("expected two ordered Library-local title seeks merged without a temporary sort, query plan:\n%s", details)
	}
}

func TestOperatorEntityPrefixScopesBeforeTitleSeekAndMergesPages(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	const kind = "operator-prefix-fixture"
	if _, err := st.catalogW.ExecContext(ctx, `
		WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i + 1 FROM n WHERE i < 10000)
		INSERT INTO entity(id, library_id, kind, title)
		SELECT printf('hidden-prefix-%05d', i), 'library-archive', ?, printf('Needle %05d', i)
		FROM n`, kind); err != nil {
		t.Fatal(err)
	}
	for _, entity := range []Entity{
		{ID: "visible-prefix-z", LibraryID: "library-local", Kind: kind, Title: "Needle 99999"},
		{ID: "merge-local", LibraryID: "library-local", Kind: kind, Title: "Needle 00000"},
		{ID: "merge-archive", LibraryID: "library-archive", Kind: kind, Title: "Needle 00000"},
	} {
		if err := st.UpsertEntity(ctx, entity); err != nil {
			t.Fatal(err)
		}
	}

	visible, err := st.SearchEntitiesByName(ctx, LibraryFilter{AllowedIDs: []LibraryID{"library-local"}}, kind, "needle", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(visible) != 2 || visible[0].ID != "merge-local" || visible[1].ID != "visible-prefix-z" {
		t.Fatalf("visible prefix page = %+v, want only the two local Entities in title order", visible)
	}

	merged, err := st.SearchEntitiesByName(ctx, LibraryFilter{
		AllowedIDs: []LibraryID{"library-local", "library-archive"}, Revealed: true,
	}, kind, "needle 0000", 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(merged) != 3 || merged[0].ID != "merge-archive" || merged[1].ID != "merge-local" || merged[2].ID != "hidden-prefix-00001" {
		t.Fatalf("merged prefix page = %+v, want the global top three across bounded Library pages", merged)
	}
}

func TestOperatorEntityPrefixDuplicateOrderIsDeterministic(t *testing.T) {
	t.Parallel()
	a := Entity{ID: "shared", LibraryID: "library-a", Title: "Same"}
	b := Entity{ID: "shared", LibraryID: "library-b", Title: "same"}
	if got := compareEntitySearchOrder(a, b); got >= 0 {
		t.Fatalf("compareEntitySearchOrder(a, b) = %d, want library-a first", got)
	}
	if got := compareEntitySearchOrder(b, a); got <= 0 {
		t.Fatalf("compareEntitySearchOrder(b, a) = %d, want library-b last", got)
	}
}

func TestOperatorEntityPrefixEscapesWildcardsAndCancels(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	const kind = "operator-prefix-literal"
	for _, entity := range []Entity{
		{ID: "literal-percent", LibraryID: "library-local", Kind: kind, Title: "Needle% Literal"},
		{ID: "wildcard-bystander", LibraryID: "library-local", Kind: kind, Title: "NeedleX Bystander"},
	} {
		if err := st.UpsertEntity(ctx, entity); err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.SearchEntitiesByName(ctx, LibraryFilter{AllowedIDs: []LibraryID{"library-local"}}, kind, "needle%", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "literal-percent" {
		t.Fatalf("literal wildcard prefix = %+v, want literal-percent only", got)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := st.SearchEntitiesByName(canceled, LibraryFilter{AllLibraries: true}, kind, "needle", 50); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled prefix search error = %v, want context.Canceled", err)
	}
}

func TestOperatorEntityPrefixReclaimsSparsePlaneQuota(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	const kind = "operator-prefix-skew"
	allowed := make([]LibraryID, 0, 101)
	for i := range 101 {
		libraryID := LibraryID(fmt.Sprintf("library-skew-%03d", i))
		allowed = append(allowed, libraryID)
		if _, err := st.catalogW.ExecContext(ctx,
			"INSERT INTO library(id, title, is_restricted) VALUES (?, ?, 0)",
			libraryID, fmt.Sprintf("Skew %03d", i)); err != nil {
			t.Fatal(err)
		}
	}
	dense := allowed[len(allowed)-1]
	if _, err := st.catalogW.ExecContext(ctx, `
		WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i + 1 FROM n WHERE i < 100)
		INSERT INTO entity(id, library_id, kind, title)
		SELECT printf('skew-%03d', i), ?, ?, printf('Needle %03d', i) FROM n`, dense, kind); err != nil {
		t.Fatal(err)
	}

	got, err := st.SearchEntitiesByName(ctx, LibraryFilter{AllowedIDs: allowed}, kind, "needle", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 50 || got[0].ID != "skew-001" || got[49].ID != "skew-050" {
		t.Fatalf("adaptive skew page = %d [%v..%v], want 50 [skew-001..skew-050]", len(got), got[0].ID, got[len(got)-1].ID)
	}
}

func TestOperatorEntityPrefixMergesDenseManyLibraryChunks(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	const (
		kind           = "operator-prefix-dense"
		libraryCount   = 100
		rowsPerLibrary = 100
	)
	allowed := make([]LibraryID, libraryCount)
	tx, err := st.catalogW.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for library := range libraryCount {
		libraryID := LibraryID(fmt.Sprintf("library-dense-%03d", library))
		allowed[library] = libraryID
		if _, err := tx.ExecContext(ctx, `INSERT INTO library(id, title, is_restricted) VALUES (?, ?, 0)`, libraryID, fmt.Sprintf("Dense %03d", library)); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, `
			WITH RECURSIVE n(i) AS (VALUES(0) UNION ALL SELECT i + 1 FROM n WHERE i + 1 < ?)
			INSERT INTO entity(id, library_id, kind, title)
			SELECT printf('dense-%03d-%03d', ?, i), ?, ?, printf('Needle %03d %03d', i, ?)
			FROM n`, rowsPerLibrary, library, libraryID, kind, library); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	merge := newEntityNameMergeQuery(st.catalogR, allowed, kind, "needle%")
	first, err := merge(ctx, 0, 17)
	if err != nil {
		t.Fatal(err)
	}
	second, err := merge(ctx, 17, 17)
	if err != nil {
		t.Fatal(err)
	}
	mergedPages := append(first.Rows, second.Rows...)
	for i, entity := range mergedPages {
		want := EntityID(fmt.Sprintf("dense-%03d-000", i))
		if entity.ID != want {
			t.Fatalf("dense incremental merge row %d = %s, want %s", i, entity.ID, want)
		}
	}

	got, err := st.SearchEntitiesByName(ctx, LibraryFilter{AllowedIDs: allowed}, kind, "needle", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 50 {
		t.Fatalf("dense chunk merge page = %d, want 50", len(got))
	}
	for i, entity := range got {
		want := EntityID(fmt.Sprintf("dense-%03d-000", i))
		if entity.ID != want {
			t.Fatalf("dense chunk merge row %d = %s, want %s", i, entity.ID, want)
		}
	}
}

// TestOperatorEntityPrefixChunksPastSQLiteBindLimit is a construction-safety
// test, not a latency benchmark. Executing a search across all 40,000 Libraries
// would intentionally read one head from each of the 1,250 bounded streams.
func TestOperatorEntityPrefixChunksPastSQLiteBindLimit(t *testing.T) {
	t.Parallel()
	const libraryCount = 40_000 // exceeds modernc SQLite's 32,766 bind-variable ceiling
	libraries := make([]LibraryID, libraryCount)
	for i := range libraries {
		libraries[i] = LibraryID(fmt.Sprintf("library-bind-%05d", i))
	}
	chunks := entityNameLibraryChunks(libraries)
	wantChunks := (libraryCount + entityNameMergeLibraries - 1) / entityNameMergeLibraries
	if len(chunks) != wantChunks {
		t.Fatalf("chunks = %d, want %d", len(chunks), wantChunks)
	}
	for i, chunk := range chunks {
		if len(chunk) == 0 || len(chunk) > entityNameMergeLibraries {
			t.Fatalf("chunk %d width = %d, want 1..%d", i, len(chunk), entityNameMergeLibraries)
		}
		statement, args := entityNameWindow(chunk, "actor", "needle%", 1, 0)
		if strings.Contains(statement, " IN (") || strings.Contains(statement, "TEMP") {
			t.Fatalf("chunk %d uses an unbounded query: %s", i, statement)
		}
		if len(args) > entityNameMergeLibraries*3+2 {
			t.Fatalf("chunk %d bind count = %d, want <= %d", i, len(args), entityNameMergeLibraries*3+2)
		}
	}
}

// BenchmarkOperatorEntityPrefixHiddenVolume guards the privacy/performance
// property behind the Library-first index: matching titles in a Library the
// caller cannot see are outside the seek range, so they do not grow request
// work. Compare the two sub-benchmarks with a fixed benchtime.
func BenchmarkOperatorEntityPrefixHiddenVolume(b *testing.B) {
	for _, hidden := range []int{0, 100000} {
		b.Run(fmt.Sprintf("hidden=%d", hidden), func(b *testing.B) {
			ctx := context.Background()
			st, err := OpenOwner(ctx, migratedDataDir(b), Options{SeedDevelopmentData: true})
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() { _ = st.Close() })
			const kind = "operator-prefix-benchmark"
			if hidden > 0 {
				if _, err := st.catalogW.ExecContext(ctx, `
					WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i + 1 FROM n WHERE i < ?)
					INSERT INTO entity(id, library_id, kind, title)
					SELECT printf('hidden-bench-%06d', i), 'library-archive', ?, printf('Needle %06d', i)
					FROM n`, hidden, kind); err != nil {
					b.Fatal(err)
				}
			}
			if err := st.UpsertEntity(ctx, Entity{
				ID: "visible-bench", LibraryID: "library-local", Kind: kind, Title: "Needle ZZZ",
			}); err != nil {
				b.Fatal(err)
			}
			filter := LibraryFilter{AllowedIDs: []LibraryID{"library-local"}}
			b.ResetTimer()
			for range b.N {
				rows, err := st.SearchEntitiesByName(ctx, filter, kind, "needle", 50)
				if err != nil || len(rows) != 1 || rows[0].ID != "visible-bench" {
					b.Fatalf("search = %+v, %v", rows, err)
				}
			}
		})
	}
}

// BenchmarkOperatorEntityPrefixPublicLibraries guards the physical-plane
// property: plaintext Library count may grow, but prefix search uses bounded
// ordered index streams instead of scheduling one query per Library or sorting
// the whole matching set.
func BenchmarkOperatorEntityPrefixPublicLibraries(b *testing.B) {
	for _, libraryCount := range []int{1, 100} {
		b.Run(fmt.Sprintf("libraries=%d", libraryCount), func(b *testing.B) {
			ctx := context.Background()
			st, err := OpenOwner(ctx, migratedDataDir(b), Options{SeedDevelopmentData: true})
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() { _ = st.Close() })
			allowed := make([]LibraryID, libraryCount)
			tx, err := st.catalogW.BeginTx(ctx, nil)
			if err != nil {
				b.Fatal(err)
			}
			for i := range libraryCount {
				libraryID := LibraryID(fmt.Sprintf("library-prefix-bench-%03d", i))
				allowed[i] = libraryID
				if _, err := tx.ExecContext(ctx, `INSERT INTO library(id, title, is_restricted) VALUES (?, ?, 0)`, libraryID, fmt.Sprintf("Prefix benchmark %03d", i)); err != nil {
					_ = tx.Rollback()
					b.Fatal(err)
				}
				if _, err := tx.ExecContext(ctx, `
					WITH RECURSIVE n(row_number) AS (VALUES(0) UNION ALL SELECT row_number + 1 FROM n WHERE row_number < 99)
					INSERT INTO entity(id, library_id, kind, title)
					SELECT printf('prefix-bench-%03d-%03d', ?, row_number), ?, 'operator-prefix-benchmark', printf('Needle %03d %03d', row_number, ?)
					FROM n`, i, libraryID, i); err != nil {
					_ = tx.Rollback()
					b.Fatal(err)
				}
			}
			if err := tx.Commit(); err != nil {
				b.Fatal(err)
			}
			filter := LibraryFilter{AllowedIDs: allowed}
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				rows, err := st.SearchEntitiesByName(ctx, filter, "operator-prefix-benchmark", "needle", 50)
				if err != nil || len(rows) != 50 {
					b.Fatalf("search = %d, %v", len(rows), err)
				}
				for position, row := range rows {
					want := EntityID(fmt.Sprintf("prefix-bench-%03d-%03d", position%libraryCount, position/libraryCount))
					if row.ID != want {
						b.Fatalf("search row %d = %s, want %s", position, row.ID, want)
					}
				}
			}
		})
	}
}
