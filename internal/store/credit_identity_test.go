package store

import (
	"slices"
	"testing"
)

func TestVerifiedCreditSearchAndPage(t *testing.T) {
	st := openSeeded(t)
	registerWidgetIndexes(t, st)
	ctx := t.Context()
	for _, fixture := range []struct {
		id    EntityID
		lib   LibraryID
		key   string
		media MediaID
	}{
		{"entity-local-credit", "library-local", "provider:credit:1", "media-alpha"},
		{"entity-archive-credit", "library-archive", "provider:credit:1", "media-archive"},
		{"entity-other-credit", "library-local", "provider:credit:2", ""},
		{"entity-unresolved-credit", "library-local", "", ""},
	} {
		entity := widgetEntity(fixture.id, fixture.lib)
		entity.Title = "Alex Example"
		if fixture.key != "" {
			entity.Fields = []EntityField{{Name: CreditIdentityField, Type: EntityFieldText, Text: fixture.key}}
		}
		if err := st.UpsertEntity(ctx, entity); err != nil {
			t.Fatal(err)
		}
		if fixture.media != "" {
			if err := st.UpsertEntityRelation(ctx, EntityRelation{FromEntityID: fixture.id, Name: "linked", ToMediaID: fixture.media}); err != nil {
				t.Fatal(err)
			}
		}
	}

	archive, err := st.Media(ctx, "media-archive", LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, revealed := range []bool{false, true} {
		filter := LibraryFilter{AllLibraries: true, Revealed: revealed}
		found, err := st.SourceItems(ctx, filter, SourceQuery{
			Kind: "entity-media", EntityID: "entity-local-credit", Query: archive.Title,
		})
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(sourceItemIDs(found), "media-archive") != revealed {
			t.Errorf("credit search revealed=%t: %v", revealed, sourceItemIDs(found))
		}
	}

	for _, revealed := range []bool{false, true} {
		filter := LibraryFilter{AllLibraries: true, Revealed: revealed}
		hits, err := st.SearchBrowsableEntities(ctx, filter, "Alex Example", 50, nil)
		if err != nil {
			t.Fatal(err)
		}
		hitIDs := sourceItemIDs(hits)
		if len(hits) != 3 || !slices.Contains(hitIDs, "entity-other-credit") || !slices.Contains(hitIDs, "entity-unresolved-credit") {
			t.Fatalf("search should keep distinct and unresolved identities: %v", hitIDs)
		}
		if err := st.AnnotateEngagement(ctx, "profile-default", filter, hits, nil); err != nil {
			t.Fatal(err)
		}
		for _, hit := range hits {
			if hit.ID == "entity-other-credit" || hit.ID == "entity-unresolved-credit" {
				continue
			}
			if hit.Engagement == nil || hit.Engagement.TotalCount != 1+boolToInt(revealed) {
				t.Errorf("revealed=%t: incorrect Search credit count: %+v", revealed, hit.Engagement)
			}
			credits, err := st.MediaForEntityPage(ctx, EntityID(hit.ID), filter)
			if err != nil {
				t.Fatal(err)
			}
			ids := sourceItemIDs(credits)
			if !slices.Contains(ids, "media-alpha") || slices.Contains(ids, "media-archive") != revealed || len(ids) != 1+boolToInt(revealed) {
				t.Errorf("revealed=%t: credits %v", revealed, ids)
			}
		}
	}
}
