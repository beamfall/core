package store

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"testing"
	"time"
)

// mediaIDsForEntity is a test helper: the ids of the Media a visible Entity
// relates to, for asserting re-pointed entity→media relations.
func mediaIDsForEntity(t *testing.T, st *Store, id EntityID) []MediaID {
	t.Helper()
	items, err := st.MediaForEntity(context.Background(), id, LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatalf("MediaForEntity(%s): %v", id, err)
	}
	out := make([]MediaID, len(items))
	for i, item := range items {
		out[i] = item.ID
	}
	return out
}

// relatedEntityIDs is a test helper: the ids of the Entities the given Entity
// points at through one relation name, for asserting entity→entity re-points.
func relatedEntityIDs(t *testing.T, st *Store, from EntityID, relation string) []EntityID {
	t.Helper()
	related, err := st.RelatedEntities(context.Background(), from, relation, LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatalf("RelatedEntities(%s, %s): %v", from, relation, err)
	}
	out := make([]EntityID, len(related))
	for i, r := range related {
		out[i] = r.Entity.ID
	}
	return out
}

// TestMergeEntitiesRepointsRelationsAndDedupesCollisions covers acceptance (a):
// the loser's entity→media and entity→entity relations are re-pointed to the
// winner, and a relation that collides with one the winner already holds is
// deduped against the unique index (one row, not two).
func TestMergeEntitiesRepointsRelationsAndDedupesCollisions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)
	now := time.Now().UTC()

	// winner + loser of the same kind, plus a third entity that points AT the
	// loser (to exercise the inbound entity→entity re-point).
	for _, id := range []EntityID{"winner", "loser", "pointer"} {
		if err := st.UpsertEntity(ctx, widgetEntity(id, "library-local")); err != nil {
			t.Fatal(err)
		}
	}
	relations := []EntityRelation{
		// Collision: both winner and loser hold linked->media-alpha. Re-point
		// must dedupe to a single winner row.
		{FromEntityID: "winner", Name: "linked", ToMediaID: "media-alpha"},
		{FromEntityID: "loser", Name: "linked", ToMediaID: "media-alpha"},
		// Unique loser-only entity→entity relation — survives the re-point as a
		// winner row (loser -friend-> pointer becomes winner -friend-> pointer).
		{FromEntityID: "loser", Name: "friend", ToEntityID: "pointer"},
		// Inbound entity→entity: pointer -child-> loser becomes -child-> winner.
		{FromEntityID: "pointer", Name: "child", ToEntityID: "loser"},
	}
	for _, r := range relations {
		if err := st.UpsertEntityRelation(ctx, r); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := st.MergeEntities(ctx, "winner", "loser", LibraryFilter{AllLibraries: true}, now); err != nil {
		t.Fatalf("MergeEntities: %v", err)
	}

	// Winner relates to media-alpha exactly once — the collision deduped.
	if got := mediaIDsForEntity(t, st, "winner"); len(got) != 1 || got[0] != "media-alpha" {
		t.Fatalf("winner media = %v, want [media-alpha] (collision deduped)", got)
	}

	// The loser's outbound entity→entity relation re-pointed onto the winner.
	if ids := relatedEntityIDs(t, st, "winner", "friend"); len(ids) != 1 || ids[0] != "pointer" {
		t.Fatalf("winner friend = %v, want [pointer]", ids)
	}

	// The inbound entity→entity relation now lands on the winner.
	if ids := relatedEntityIDs(t, st, "pointer", "child"); len(ids) != 1 || ids[0] != "winner" {
		t.Fatalf("pointer child = %v, want [winner]", ids)
	}
}

// TestMergeEntitiesTrashesLoserRestorable covers acceptance (b): the loser is
// trashed (invisible to the read path, never hard-deleted) and UndoBatch
// restores it to live state.
func TestMergeEntitiesTrashesLoserRestorable(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)
	now := time.Now().UTC()

	for _, id := range []EntityID{"winner", "loser"} {
		if err := st.UpsertEntity(ctx, widgetEntity(id, "library-local")); err != nil {
			t.Fatal(err)
		}
	}
	batch, err := st.MergeEntities(ctx, "winner", "loser", LibraryFilter{AllLibraries: true}, now)
	if err != nil {
		t.Fatalf("MergeEntities: %v", err)
	}

	// Loser is trashed: the reveal-filtered read can no longer see it, but the
	// row still exists (no hard delete).
	if _, err := st.Entity(ctx, "loser", LibraryFilter{AllLibraries: true}); err == nil {
		t.Fatal("trashed loser still visible to Entity()")
	}
	var trashed int64
	if scanErr := st.catalogR.QueryRowContext(ctx,
		`SELECT trashed_at_ms FROM entity WHERE id = ?`, "loser").Scan(&trashed); scanErr != nil {
		t.Fatalf("loser row missing after merge (hard-deleted?): %v", scanErr)
	}
	if trashed == 0 {
		t.Fatal("loser not marked trashed")
	}

	// Undo restores the loser to live state.
	if _, err := st.UndoBatch(ctx, batch.ID, LibraryFilter{AllLibraries: true}, time.Now().UTC()); err != nil {
		t.Fatalf("UndoBatch: %v", err)
	}
	if _, err := st.Entity(ctx, "loser", LibraryFilter{AllLibraries: true}); err != nil {
		t.Fatalf("loser not restored after undo: %v", err)
	}
}

// TestMergeEntitiesUndoFullyReverses covers acceptance (c): one batch-undo
// restores BOTH entities' relation sets exactly as they were before the merge,
// including the deduped collision and the dropped self-loop case.
func TestMergeEntitiesUndoFullyReverses(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)
	now := time.Now().UTC()

	for _, id := range []EntityID{"winner", "loser", "pointer"} {
		if err := st.UpsertEntity(ctx, widgetEntity(id, "library-local")); err != nil {
			t.Fatal(err)
		}
	}
	relations := []EntityRelation{
		// Writers are journaled too (CORE-3152): undo restores a scraper's own
		// rows owned, so its later cleanup still recognises them.
		{FromEntityID: "winner", Name: "linked", ToMediaID: "media-alpha", Writer: "scraper:demo/item"},
		{FromEntityID: "loser", Name: "linked", ToMediaID: "media-alpha", Writer: "scraper:demo/other"}, // collision
		{FromEntityID: "loser", Name: "friend", ToEntityID: "pointer"},                                  // loser-only, re-points
		{FromEntityID: "pointer", Name: "child", ToEntityID: "loser"},                                   // inbound, re-points
		// A relation between winner and loser becomes a self-loop on re-point and
		// is dropped on apply — undo must restore it too.
		{FromEntityID: "winner", Name: "sibling", ToEntityID: "loser"},
	}
	for _, r := range relations {
		if err := st.UpsertEntityRelation(ctx, r); err != nil {
			t.Fatal(err)
		}
	}

	before := snapshotRelations(t, st)

	batch, err := st.MergeEntities(ctx, "winner", "loser", LibraryFilter{AllLibraries: true}, now)
	if err != nil {
		t.Fatalf("MergeEntities: %v", err)
	}
	if _, err := st.UndoBatch(ctx, batch.ID, LibraryFilter{AllLibraries: true}, time.Now().UTC()); err != nil {
		t.Fatalf("UndoBatch: %v", err)
	}

	after := snapshotRelations(t, st)
	if before != after {
		t.Fatalf("relations not fully reversed by undo:\n before=%q\n after =%q", before, after)
	}
	// And the loser is live again.
	if _, err := st.Entity(ctx, "loser", LibraryFilter{AllLibraries: true}); err != nil {
		t.Fatalf("loser not restored: %v", err)
	}
}

// TestMergeEntitiesUndoSkipsPurgedEnds: a Media or Entity purged after the
// merge has no relation to restore, and must not block the rest of the undo.
func TestMergeEntitiesUndoSkipsPurgedEnds(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)
	all := LibraryFilter{AllLibraries: true}

	for _, id := range []EntityID{"winner", "loser", "purged"} {
		if err := st.UpsertEntity(ctx, widgetEntity(id, "library-local")); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range []EntityRelation{
		{FromEntityID: "winner", Name: "linked", ToMediaID: "media-alpha"},
		{FromEntityID: "loser", Name: "linked", ToMediaID: "media-alpha"},
		{FromEntityID: "loser", Name: "linked", ToMediaID: "media-archive"},
		{FromEntityID: "loser", Name: "friend", ToEntityID: "purged"},
		{FromEntityID: "purged", Name: "child", ToEntityID: "loser"},
	} {
		if err := st.UpsertEntityRelation(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	batch, err := st.MergeEntities(ctx, "winner", "loser", all, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`DELETE FROM media WHERE id = 'media-archive'`,
		`DELETE FROM entity WHERE id = 'purged'`,
	} {
		if _, err := st.catalogW.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.UndoBatch(ctx, batch.ID, all, time.Now().UTC()); err != nil {
		t.Fatalf("UndoBatch: %v", err)
	}
	for _, id := range []EntityID{"winner", "loser"} {
		if got := mediaIDsForEntity(t, st, id); len(got) != 1 || got[0] != "media-alpha" {
			t.Fatalf("%s media = %v, want only media-alpha", id, got)
		}
	}
}

// TestAuditUndoEntityMergePreservesThirdParty pins CORE-0743: when the loser's
// first relation points at an unrelated Entity T, Undo must still reverse only
// the loser/winner pair (the winner is journaled, not inferred) and leave every
// one of T's own relations untouched.
func TestAuditUndoEntityMergePreservesThirdParty(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)

	for _, id := range []EntityID{"winner", "loser", "third"} {
		if err := st.UpsertEntity(ctx, widgetEntity(id, "library-local")); err != nil {
			t.Fatal(err)
		}
	}
	relations := []EntityRelation{
		// The loser's only relation points at the third party, so the old
		// inference picked "third" as the winner.
		{FromEntityID: "loser", Name: "friend", ToEntityID: "third"},
		// Third-party media relations unrelated to the merge.
		{FromEntityID: "third", Name: "linked", ToMediaID: "media-alpha"},
		{FromEntityID: "third", Name: "linked", ToMediaID: "media-archive"},
		{FromEntityID: "winner", Name: "linked", ToMediaID: "media-alpha"},
	}
	for _, r := range relations {
		if err := st.UpsertEntityRelation(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	before := snapshotRelations(t, st)

	batch, err := st.MergeEntities(ctx, "winner", "loser", LibraryFilter{AllLibraries: true}, time.Now().UTC())
	if err != nil {
		t.Fatalf("MergeEntities: %v", err)
	}
	if _, err := st.UndoBatch(ctx, batch.ID, LibraryFilter{AllLibraries: true}, time.Now().UTC()); err != nil {
		t.Fatalf("UndoBatch: %v", err)
	}

	if after := snapshotRelations(t, st); before != after {
		t.Fatalf("undo did not restore relations exactly:\n before=%q\n after =%q", before, after)
	}
	var thirdRows int
	if err := st.catalogR.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM entity_relation WHERE from_entity_id = 'third' AND to_media_id IS NOT NULL`).Scan(&thirdRows); err != nil {
		t.Fatal(err)
	}
	if thirdRows != 2 {
		t.Fatalf("third-party media relations = %d, want its two unrelated rows intact", thirdRows)
	}
	if _, err := st.Entity(ctx, "loser", LibraryFilter{AllLibraries: true}); err != nil {
		t.Fatalf("loser not restored: %v", err)
	}
}

// TestUndoEntityMergeRefusesJournalWithoutWinner pins CORE-0743's legacy path: a
// merge journal written before the winner was recorded is refused with a
// validation error and Undo changes nothing (no guessed winner).
func TestUndoEntityMergeRefusesJournalWithoutWinner(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)

	for _, id := range []EntityID{"winner", "loser", "third"} {
		if err := st.UpsertEntity(ctx, widgetEntity(id, "library-local")); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range []EntityRelation{
		{FromEntityID: "loser", Name: "friend", ToEntityID: "third"},
		{FromEntityID: "third", Name: "linked", ToMediaID: "media-alpha"},
	} {
		if err := st.UpsertEntityRelation(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	batch, err := st.MergeEntities(ctx, "winner", "loser", LibraryFilter{AllLibraries: true}, time.Now().UTC())
	if err != nil {
		t.Fatalf("MergeEntities: %v", err)
	}

	// Rewrite the journal into the pre-CORE-0743 shape: no winner field.
	var priorState string
	if err := st.catalogR.QueryRowContext(ctx,
		`SELECT prior_state FROM op_batch_entity_item WHERE batch_id = ?`, batch.ID).Scan(&priorState); err != nil {
		t.Fatal(err)
	}
	var legacy map[string]json.RawMessage
	if err := json.Unmarshal([]byte(priorState), &legacy); err != nil {
		t.Fatal(err)
	}
	if _, ok := legacy["winner"]; !ok {
		t.Fatalf("merge journal does not record the winner: %s", priorState)
	}
	delete(legacy, "winner")
	rewritten, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.catalogW.ExecContext(ctx,
		`UPDATE op_batch_entity_item SET prior_state = ? WHERE batch_id = ?`, string(rewritten), batch.ID); err != nil {
		t.Fatal(err)
	}

	merged := snapshotRelations(t, st)
	_, err = st.UndoBatch(ctx, batch.ID, LibraryFilter{AllLibraries: true}, time.Now().UTC())
	if _, ok := err.(ValidationError); !ok {
		t.Fatalf("UndoBatch on a winnerless journal = %T %v, want ValidationError", err, err)
	}
	if after := snapshotRelations(t, st); after != merged {
		t.Fatalf("refused undo mutated relations:\n merged=%q\n after =%q", merged, after)
	}
	if _, err := st.Entity(ctx, "loser", LibraryFilter{AllLibraries: true}); err == nil {
		t.Fatal("refused undo restored the loser")
	}
	var undoneAt int64
	if err := st.catalogR.QueryRowContext(ctx,
		`SELECT undone_at_ms FROM op_batch WHERE id = ?`, batch.ID).Scan(&undoneAt); err != nil {
		t.Fatal(err)
	}
	if undoneAt != 0 {
		t.Fatal("refused undo marked the batch undone")
	}
}

// snapshotRelations returns a stable string of every entity_relation row, for
// before/after equality across an apply+undo cycle.
func snapshotRelations(t *testing.T, st *Store) string {
	t.Helper()
	rows, err := st.catalogR.QueryContext(context.Background(), `
		SELECT from_entity_id, relation,
		       COALESCE(to_entity_id, ''), COALESCE(to_media_id, ''),
		       COALESCE(attributes, ''), COALESCE(sort_order, -1), COALESCE(writer, '')
		FROM entity_relation
		ORDER BY from_entity_id, relation, to_entity_id, to_media_id
	`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out string
	for rows.Next() {
		var from, rel, toE, toM, attrs, writer string
		var sort int64
		if err := rows.Scan(&from, &rel, &toE, &toM, &attrs, &sort, &writer); err != nil {
			t.Fatal(err)
		}
		out += from + "|" + rel + "|" + toE + "|" + toM + "|" + attrs + "|" + strconv.FormatInt(sort, 10) + "|" + writer + "\n"
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestMergeEntitiesUndoKeepsSearchOptOut: undoing a merge brings the loser back
// to search only when its Kind opted in, as every other write does.
func TestMergeEntitiesUndoKeepsSearchOptOut(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := openSeeded(t)
	filter := LibraryFilter{AllLibraries: true}
	if err := st.RegisterEntityKindPolicies(ctx, []EntityKindPolicy{{Kind: "gizmo", FullTextSearchable: true}}); err != nil {
		t.Fatal(err)
	}
	for kind, want := range map[string]int{"gizmo": 1, "gadget": 0} {
		winner, loser := EntityID(kind+"-winner"), EntityID(kind+"-loser")
		for id, title := range map[EntityID]string{winner: "Harbor", loser: "Beacon " + kind} {
			if err := st.UpsertEntity(ctx, Entity{ID: id, LibraryID: "library-local", Kind: kind, Title: title}); err != nil {
				t.Fatal(err)
			}
		}
		batch, err := st.MergeEntities(ctx, winner, loser, filter, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.UndoBatch(ctx, batch.ID, filter, time.Now()); err != nil {
			t.Fatal(err)
		}
		items, err := st.SearchEntities(ctx, filter, "Beacon "+kind, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(items) != want {
			t.Errorf("search for the restored %s = %#v, want %d", kind, items, want)
		}
	}
}

// TestTrashEntityHidesAndRestoreBrings covers the standalone trash/restore
// store methods: TrashEntity hides an Entity from the read path without
// hard-deleting it, and RestoreEntity (which sees past the read-path trash
// filter) brings it back.
func TestTrashEntityHidesAndRestoreBrings(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)

	if err := st.UpsertEntity(ctx, widgetEntity("solo", "library-local")); err != nil {
		t.Fatal(err)
	}
	if err := st.TrashEntity(ctx, "solo", LibraryFilter{AllLibraries: true}, time.Now().UTC()); err != nil {
		t.Fatalf("TrashEntity: %v", err)
	}
	if _, err := st.Entity(ctx, "solo", LibraryFilter{AllLibraries: true}); err == nil {
		t.Fatal("trashed entity still visible")
	}
	// Trashing an already-trashed / now-invisible entity is "not found" (the
	// read-path visibility check fails before the update).
	if err := st.TrashEntity(ctx, "solo", LibraryFilter{AllLibraries: true}, time.Now().UTC()); err == nil {
		t.Fatal("re-trash of hidden entity unexpectedly succeeded")
	}
	if err := st.RestoreEntity(ctx, "solo", LibraryFilter{AllLibraries: true}); err != nil {
		t.Fatalf("RestoreEntity: %v", err)
	}
	if _, err := st.Entity(ctx, "solo", LibraryFilter{AllLibraries: true}); err != nil {
		t.Fatalf("entity not visible after restore: %v", err)
	}
}

// TestMergeEntitiesDifferentKindErrors covers acceptance (d): merging entities
// of different Kinds is a validation error and mutates nothing.
func TestMergeEntitiesDifferentKindErrors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)

	winner := widgetEntity("winner", "library-local") // kind "widget"
	loser := widgetEntity("loser", "library-local")
	loser.Kind = "gadget"
	if err := st.UpsertEntity(ctx, winner); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertEntity(ctx, loser); err != nil {
		t.Fatal(err)
	}

	_, err := st.MergeEntities(ctx, "winner", "loser", LibraryFilter{AllLibraries: true}, time.Now().UTC())
	if err == nil {
		t.Fatal("different-kind merge accepted")
	}
	if _, ok := err.(ValidationError); !ok {
		t.Fatalf("error type = %T, want ValidationError: %v", err, err)
	}
	// Loser untouched (still live).
	if _, err := st.Entity(ctx, "loser", LibraryFilter{AllLibraries: true}); err != nil {
		t.Fatalf("loser mutated by a rejected merge: %v", err)
	}
}

// TestMergeEntitiesTrashedExcludedFromListing covers acceptance (e): a trashed
// (merged-away) loser is absent from EntitiesByKind and the entity-items Source.
func TestMergeEntitiesTrashedExcludedFromListing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)
	now := time.Now().UTC()

	for _, id := range []EntityID{"winner", "loser"} {
		if err := st.UpsertEntity(ctx, widgetEntity(id, "library-local")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.MergeEntities(ctx, "winner", "loser", LibraryFilter{AllLibraries: true}, now); err != nil {
		t.Fatalf("MergeEntities: %v", err)
	}

	entities, err := st.EntitiesByKind(ctx, "library-local", "widget", LibraryFilter{AllLibraries: true}, EntityKindOptions{}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entities {
		if e.ID == "loser" {
			t.Fatalf("trashed loser present in EntitiesByKind: %#v", entities)
		}
	}
	if len(entities) != 1 || entities[0].ID != "winner" {
		t.Fatalf("EntitiesByKind = %#v, want only winner", entities)
	}

	// entity-items Source likewise hides the trashed loser.
	items := mustSourceItems(t, st, LibraryFilter{AllLibraries: true}, SourceQuery{Kind: "entity-items", EntityKind: "widget"})
	for _, item := range items {
		if item.ID == "loser" {
			t.Fatalf("trashed loser present in entity-items Source: %#v", items)
		}
	}
}

func TestMergeEntitiesUndoOutOfOrderRefusedUntilLatestUndone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	filter := LibraryFilter{AllLibraries: true}

	t.Run("fan-in merges into same winner", func(t *testing.T) {
		st := openSeeded(t)
		now := time.Now().UTC()
		for _, id := range []EntityID{"a", "b", "c"} {
			if err := st.UpsertEntity(ctx, widgetEntity(id, "library-local")); err != nil {
				t.Fatal(err)
			}
		}
		for i, pair := range []struct {
			entity EntityID
			path   string
		}{
			{"a", "/media/local/fanin-a.mp4"},
			{"b", "/media/local/fanin-b.mp4"},
			{"c", "/media/local/fanin-c.mp4"},
		} {
			m, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
				LibraryID: "library-local", Path: pair.path, Title: string(pair.entity),
				Container: "mp4", Codec: "h264", Class: MediaClassVideo,
				ContentFingerprint: "sha256:fanin-" + string(rune('1'+i)),
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := st.UpsertEntityRelation(ctx, EntityRelation{FromEntityID: pair.entity, Name: "contains", ToMediaID: m.ID}); err != nil {
				t.Fatal(err)
			}
		}

		b1, err := st.MergeEntities(ctx, "c", "a", filter, now)
		if err != nil {
			t.Fatalf("merge a->c: %v", err)
		}
		b2, err := st.MergeEntities(ctx, "c", "b", filter, now.Add(time.Second))
		if err != nil {
			t.Fatalf("merge b->c: %v", err)
		}

		if _, err := st.UndoBatch(ctx, b1.ID, filter, now.Add(2*time.Second)); !errors.Is(err, ErrLaterEntityMergeUndoConflict) {
			t.Fatalf("out-of-order undo b1 = %v, want %v", err, ErrLaterEntityMergeUndoConflict)
		}
		// Reverse order (b2 then b1) succeeds and restores every entity's single relation.
		if _, err := st.UndoBatch(ctx, b2.ID, filter, now.Add(3*time.Second)); err != nil {
			t.Fatalf("undo b2: %v", err)
		}
		if _, err := st.UndoBatch(ctx, b1.ID, filter, now.Add(4*time.Second)); err != nil {
			t.Fatalf("undo b1 after b2: %v", err)
		}
		for _, id := range []EntityID{"a", "b", "c"} {
			if got := mediaIDsForEntity(t, st, id); len(got) != 1 {
				t.Fatalf("entity %s media = %v, want 1", id, got)
			}
		}
	})

	t.Run("chain merges A into B then B into C", func(t *testing.T) {
		st := openSeeded(t)
		now := time.Now().UTC()
		for _, id := range []EntityID{"a", "b", "c"} {
			if err := st.UpsertEntity(ctx, widgetEntity(id, "library-local")); err != nil {
				t.Fatal(err)
			}
		}
		for i, pair := range []struct {
			entity EntityID
			path   string
		}{
			{"a", "/media/local/chain-a.mp4"},
			{"b", "/media/local/chain-b.mp4"},
			{"c", "/media/local/chain-c.mp4"},
		} {
			m, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
				LibraryID: "library-local", Path: pair.path, Title: string(pair.entity),
				Container: "mp4", Codec: "h264", Class: MediaClassVideo,
				ContentFingerprint: "sha256:chain-" + string(rune('1'+i)),
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := st.UpsertEntityRelation(ctx, EntityRelation{FromEntityID: pair.entity, Name: "contains", ToMediaID: m.ID}); err != nil {
				t.Fatal(err)
			}
		}

		b1, err := st.MergeEntities(ctx, "b", "a", filter, now)
		if err != nil {
			t.Fatalf("merge a->b: %v", err)
		}
		b2, err := st.MergeEntities(ctx, "c", "b", filter, now.Add(time.Second))
		if err != nil {
			t.Fatalf("merge b->c: %v", err)
		}

		if _, err := st.UndoBatch(ctx, b1.ID, filter, now.Add(2*time.Second)); !errors.Is(err, ErrLaterEntityMergeUndoConflict) {
			t.Fatalf("out-of-order chain undo b1 = %v, want %v", err, ErrLaterEntityMergeUndoConflict)
		}
		if _, err := st.UndoBatch(ctx, b2.ID, filter, now.Add(3*time.Second)); err != nil {
			t.Fatalf("undo b2: %v", err)
		}
		if _, err := st.UndoBatch(ctx, b1.ID, filter, now.Add(4*time.Second)); err != nil {
			t.Fatalf("undo b1 after b2: %v", err)
		}
		for _, id := range []EntityID{"a", "b", "c"} {
			if got := mediaIDsForEntity(t, st, id); len(got) != 1 {
				t.Fatalf("entity %s media = %v, want 1", id, got)
			}
		}
	})

	t.Run("related entity merge a->b then merge a->c then merge b->d", func(t *testing.T) {
		st := openSeeded(t)
		now := time.Now().UTC()
		for _, id := range []EntityID{"a", "b", "c", "d"} {
			if err := st.UpsertEntity(ctx, widgetEntity(id, "library-local")); err != nil {
				t.Fatal(err)
			}
		}
		if err := st.UpsertEntityRelation(ctx, EntityRelation{FromEntityID: "a", Name: "linked", ToEntityID: "b"}); err != nil {
			t.Fatal(err)
		}
		b1, err := st.MergeEntities(ctx, "c", "a", filter, now)
		if err != nil {
			t.Fatalf("merge a->c: %v", err)
		}
		b2, err := st.MergeEntities(ctx, "d", "b", filter, now.Add(time.Second))
		if err != nil {
			t.Fatalf("merge b->d: %v", err)
		}
		if _, err := st.UndoBatch(ctx, b1.ID, filter, now.Add(2*time.Second)); !errors.Is(err, ErrLaterEntityMergeUndoConflict) {
			t.Fatalf("out-of-order related merge undo b1 = %v, want %v", err, ErrLaterEntityMergeUndoConflict)
		}
		if _, err := st.UndoBatch(ctx, b2.ID, filter, now.Add(3*time.Second)); err != nil {
			t.Fatalf("undo b2: %v", err)
		}
		if _, err := st.UndoBatch(ctx, b1.ID, filter, now.Add(4*time.Second)); err != nil {
			t.Fatalf("undo b1 after b2: %v", err)
		}
		if got := relatedEntityIDs(t, st, "a", "linked"); len(got) != 1 || got[0] != "b" {
			t.Fatalf("a linked = %v, want [b]", got)
		}
		if got := relatedEntityIDs(t, st, "c", "linked"); len(got) != 0 {
			t.Fatalf("c linked = %v, want empty", got)
		}
	})

	t.Run("purged winner still allows undoing surviving loser", func(t *testing.T) {
		st := openSeeded(t)
		now := time.Now().UTC()
		for _, id := range []EntityID{"winner", "loser"} {
			if err := st.UpsertEntity(ctx, widgetEntity(id, "library-local")); err != nil {
				t.Fatal(err)
			}
		}
		b1, err := st.MergeEntities(ctx, "winner", "loser", filter, now)
		if err != nil {
			t.Fatalf("merge: %v", err)
		}
		if _, err := st.catalogW.ExecContext(ctx, `DELETE FROM entity WHERE id = ?`, "winner"); err != nil {
			t.Fatal(err)
		}
		if _, err := st.UndoBatch(ctx, b1.ID, filter, now.Add(time.Second)); err != nil {
			t.Fatalf("undo with purged winner = %v, want nil", err)
		}
		if _, err := st.Entity(ctx, "loser", filter); err != nil {
			t.Fatalf("loser not restored after undo with purged winner: %v", err)
		}
	})

	t.Run("disjoint merges sharing an untouched neighbor undo in either order", func(t *testing.T) {
		st := openSeeded(t)
		now := time.Now().UTC()
		for _, id := range []EntityID{"a", "b", "c", "d", "x"} {
			if err := st.UpsertEntity(ctx, widgetEntity(id, "library-local")); err != nil {
				t.Fatal(err)
			}
		}
		if err := st.UpsertEntityRelation(ctx, EntityRelation{FromEntityID: "a", Name: "linked", ToEntityID: "x"}); err != nil {
			t.Fatal(err)
		}
		if err := st.UpsertEntityRelation(ctx, EntityRelation{FromEntityID: "b", Name: "linked", ToEntityID: "x"}); err != nil {
			t.Fatal(err)
		}
		b1, err := st.MergeEntities(ctx, "c", "a", filter, now)
		if err != nil {
			t.Fatalf("merge a->c: %v", err)
		}
		b2, err := st.MergeEntities(ctx, "d", "b", filter, now.Add(time.Second))
		if err != nil {
			t.Fatalf("merge b->d: %v", err)
		}
		if _, err := st.UndoBatch(ctx, b1.ID, filter, now.Add(2*time.Second)); err != nil {
			t.Fatalf("undo b1 sharing untouched neighbor x = %v, want nil", err)
		}
		if got := relatedEntityIDs(t, st, "a", "linked"); len(got) != 1 || got[0] != "x" {
			t.Fatalf("a linked = %v, want [x]", got)
		}
		if got := relatedEntityIDs(t, st, "d", "linked"); len(got) != 1 || got[0] != "x" {
			t.Fatalf("d linked = %v, want [x]", got)
		}
		if _, err := st.UndoBatch(ctx, b2.ID, filter, now.Add(3*time.Second)); err != nil {
			t.Fatalf("undo b2: %v", err)
		}
		if got := relatedEntityIDs(t, st, "b", "linked"); len(got) != 1 || got[0] != "x" {
			t.Fatalf("b linked = %v, want [x]", got)
		}
	})
}
