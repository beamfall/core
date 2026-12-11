package graph

import (
	"reflect"
	"testing"
)

// TestSimilarEntitiesRanksPeopleBySharedCategories pins the
// similarEntities(entityID, limit) read (CORE-3100): people with no direct
// link to a category rank by the categories credited on their Media, as
// entity cards, most shared first, the Entity itself and other kinds left
// out, and limit honoured.
func TestSimilarEntitiesRanksPeopleBySharedCategories(t *testing.T) {
	f := newRelatedFixture(t, false)
	f.addMedia("self", "two", "three", "elsewhere")
	f.credit("genre-a", "genre", 0, "self", "two")
	f.credit("genre-b", "genre", 1, "self", "three")
	f.credit("genre-c", "genre", 2, "elsewhere")
	f.credit("anchor", "person", 0, "self")
	f.credit("both-genres", "person", 0, "two", "three")
	f.credit("one-genre", "person", 0, "two")
	f.credit("unrelated", "person", 0, "elsewhere")

	similar := func(limit int) []SourceItem {
		t.Helper()
		vars := map[string]any{"entityID": "anchor"}
		if limit > 0 {
			vars["limit"] = limit
		}
		return graphData[[]SourceItem](t, f.handler,
			`query($entityID:String!, $limit:Int) { similarEntities(entityID:$entityID, limit:$limit) { id kind title } }`, vars, "similarEntities")
	}
	var got []string
	for _, item := range similar(0) {
		got = append(got, item.Kind+":"+item.ID)
	}
	want := []string{"entity:both-genres", "entity:one-genre"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("similarEntities = %v, want %v", got, want)
	}
	if got := similar(1); len(got) != 1 || got[0].ID != "both-genres" {
		t.Fatalf("similarEntities(limit 1) = %#v, want only both-genres", got)
	}
}
