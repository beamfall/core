package store

import (
	"context"
	"testing"
	"time"
)

// TestSimilarEntitiesRanksBySharedNeighbors pins CORE-3100: same-kind
// Entities rank by the neighbors they share with the Entity, counting a
// neighbor reached directly (a shared container pointing at both) and one
// reached through Media (a category on both Entities' Media), with trashed and
// other-kind Entities left out and a hidden Entity unreadable.
func TestSimilarEntitiesRanksBySharedNeighbors(t *testing.T) {
	ctx := context.Background()
	st := openSeeded(t)
	second, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
		LibraryID: "library-local", Path: "/media/local/second.mp3", Title: "Second",
		Container: "mp3", Codec: "mp3", ContentFingerprint: "fp-similar-second",
	})
	if err != nil {
		t.Fatal(err)
	}
	upsert := func(id EntityID, library LibraryID, kind, title string) {
		t.Helper()
		if err := st.UpsertEntity(ctx, Entity{ID: id, LibraryID: library, Kind: kind, Title: title}); err != nil {
			t.Fatal(err)
		}
	}
	relate := func(rel EntityRelation) {
		t.Helper()
		if err := st.UpsertEntityRelation(ctx, rel); err != nil {
			t.Fatal(err)
		}
	}
	upsert("anchor", "library-local", "performer", "Anchor")
	upsert("two-shared", "library-local", "performer", "Zed")
	upsert("one-shared", "library-local", "performer", "Alpha")
	upsert("unrelated", "library-local", "performer", "Unrelated")
	upsert("trashed", "library-local", "performer", "Trashed")
	upsert("record", "library-local", "record", "Shared Record")
	upsert("category", "library-local", "category", "Category")
	upsert("hidden", "library-archive", "performer", "Hidden")
	// anchor: on media-alpha (category), on record. two-shared: on the record
	// and on second (category). one-shared: on media-alpha with the anchor,
	// so it shares the category only. trashed shares the category too.
	relate(EntityRelation{FromEntityID: "anchor", Name: "on", ToMediaID: "media-alpha"})
	relate(EntityRelation{FromEntityID: "category", Name: "classifies", ToMediaID: "media-alpha"})
	relate(EntityRelation{FromEntityID: "category", Name: "classifies", ToMediaID: second.ID})
	relate(EntityRelation{FromEntityID: "record", Name: "by", ToEntityID: "anchor"})
	relate(EntityRelation{FromEntityID: "record", Name: "by", ToEntityID: "two-shared"})
	relate(EntityRelation{FromEntityID: "two-shared", Name: "on", ToMediaID: second.ID})
	relate(EntityRelation{FromEntityID: "one-shared", Name: "on", ToMediaID: "media-alpha"})
	relate(EntityRelation{FromEntityID: "trashed", Name: "on", ToMediaID: second.ID})
	filter := LibraryFilter{AllLibraries: true}
	if err := st.TrashEntity(ctx, "trashed", filter, time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}

	got, err := st.SimilarEntities(ctx, "anchor", filter, 0)
	if err != nil {
		t.Fatal(err)
	}
	var ids []MediaID
	for _, item := range got {
		if item.Kind != "entity" || item.LibraryID != "library-local" {
			t.Fatalf("item = %#v, want an entity card in library-local", item)
		}
		ids = append(ids, item.ID)
	}
	if len(ids) != 2 || ids[0] != "two-shared" || ids[1] != "one-shared" {
		t.Fatalf("similar = %v, want [two-shared one-shared]", ids)
	}

	limited, err := st.SimilarEntities(ctx, "anchor", filter, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(limited) != 1 || limited[0].ID != "two-shared" {
		t.Fatalf("limited = %#v, want only two-shared", limited)
	}

	if _, err := st.SimilarEntities(ctx, "hidden", filter, 0); err == nil {
		t.Fatal("restricted Library's Entity readable without reveal")
	}
}
