package store

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func widgetEntity(id EntityID, library LibraryID) Entity {
	return Entity{
		ID:        id,
		LibraryID: library,
		Kind:      "widget",
		Title:     "Widget " + string(id),
	}
}

func TestUpsertEntityRoundTripsAllFieldTypes(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	released := time.Date(2020, 3, 14, 15, 9, 26, 0, time.UTC)
	entity := widgetEntity("entity-one", "library-local")
	entity.Fields = []EntityField{
		{Name: "summary", Type: EntityFieldText, Text: "a sample widget"},
		{Name: "weight", Type: EntityFieldNumber, Number: 4.5},
		{Name: "active", Type: EntityFieldFlag, Flag: true},
		{Name: "released", Type: EntityFieldDate, Date: released},
		{Name: "homepage", Type: EntityFieldURL, Text: "https://example.com"},
	}
	if err := st.UpsertEntity(context.Background(), entity); err != nil {
		t.Fatal(err)
	}

	got, err := st.Entity(context.Background(), "entity-one", LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != "widget" || got.LibraryID != "library-local" || got.Title != "Widget entity-one" {
		t.Fatalf("entity round trip mismatch: %#v", got)
	}
	if len(got.Fields) != 5 {
		t.Fatalf("fields = %d, want 5: %#v", len(got.Fields), got.Fields)
	}
	byName := map[string]EntityField{}
	for _, field := range got.Fields {
		byName[field.Name] = field
	}
	if f := byName["summary"]; f.Type != EntityFieldText || f.Text != "a sample widget" {
		t.Fatalf("summary field = %#v", f)
	}
	if f := byName["weight"]; f.Type != EntityFieldNumber || f.Number != 4.5 {
		t.Fatalf("weight field = %#v", f)
	}
	if f := byName["active"]; f.Type != EntityFieldFlag || !f.Flag {
		t.Fatalf("active field = %#v", f)
	}
	if f := byName["released"]; f.Type != EntityFieldDate || !f.Date.Equal(released) {
		t.Fatalf("released field = %#v", f)
	}
	if f := byName["homepage"]; f.Type != EntityFieldURL || f.Text != "https://example.com" {
		t.Fatalf("homepage field = %#v", f)
	}

	// Re-upserting replaces the title and the full field set.
	entity.Title = "Renamed Widget"
	entity.Fields = []EntityField{{Name: "summary", Type: EntityFieldText, Text: "updated"}}
	if err := st.UpsertEntity(context.Background(), entity); err != nil {
		t.Fatal(err)
	}
	got, err = st.Entity(context.Background(), "entity-one", LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "Renamed Widget" || len(got.Fields) != 1 || got.Fields[0].Text != "updated" {
		t.Fatalf("entity after replace = %#v", got)
	}
}

// EnsureEntity creates a missing Entity and leaves an existing one, its title
// and its fields as they are.
func TestEnsureEntityKeepsExistingFields(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	created := widgetEntity("entity-new", "library-local")
	if err := st.EnsureEntity(ctx, created); err != nil {
		t.Fatal(err)
	}
	if got, err := st.Entity(ctx, "entity-new", LibraryFilter{AllLibraries: true}); err != nil || got.Title != created.Title {
		t.Fatalf("ensured entity = %#v, %v; want it created", got, err)
	}

	stored := widgetEntity("entity-one", "library-local")
	stored.Fields = []EntityField{{Name: "summary", Type: EntityFieldText, Text: "kept"}}
	if err := st.UpsertEntity(ctx, stored); err != nil {
		t.Fatal(err)
	}
	bare := widgetEntity("entity-one", "library-local")
	bare.Title = "Other Casing"
	if err := st.EnsureEntity(ctx, bare); err != nil {
		t.Fatal(err)
	}
	got, err := st.Entity(ctx, "entity-one", LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != stored.Title || len(got.Fields) != 1 || got.Fields[0].Text != "kept" {
		t.Fatalf("entity after ensure = %#v, want the stored title and field kept", got)
	}
}

// TestEnsureEntityRacingUpsertKeepsFields pins the insert-if-absent: field-less
// ensures racing a field-carrying upsert of the same Entity never erase its
// fields, whichever lands first.
func TestEnsureEntityRacingUpsertKeepsFields(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	for i := range 50 {
		id := EntityID(fmt.Sprintf("entity-race-%d", i))
		full := widgetEntity(id, "library-local")
		full.Fields = []EntityField{{Name: "summary", Type: EntityFieldText, Text: "kept"}}
		start := make(chan struct{})
		errs := make(chan error, 9)
		for range 8 {
			go func() { <-start; errs <- st.EnsureEntity(ctx, widgetEntity(id, "library-local")) }()
		}
		go func() { <-start; errs <- st.UpsertEntity(ctx, full) }()
		close(start)
		for range 9 {
			if err := <-errs; err != nil {
				t.Fatal(err)
			}
		}
		got, err := st.Entity(ctx, id, LibraryFilter{AllLibraries: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Fields) != 1 {
			t.Fatalf("iteration %d: fields = %#v, want the upserted summary kept", i, got.Fields)
		}
	}
}

func TestUpsertEntityValidation(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	cases := []Entity{
		{LibraryID: "library-local", Kind: "widget", Title: "x"},
		{ID: "entity-a", Kind: "widget", Title: "x"},
		{ID: "entity-a", LibraryID: "library-local", Title: "x"},
		{ID: "entity-a", LibraryID: "library-local", Kind: "widget"},
		{ID: "entity-a", LibraryID: "library-missing", Kind: "widget", Title: "x"},
		{ID: "entity-a", LibraryID: "library-local", Kind: "widget", Title: "x",
			Fields: []EntityField{{Name: "v", Type: "mystery"}}},
		{ID: "entity-a", LibraryID: "library-local", Kind: "widget", Title: "x",
			Fields: []EntityField{{Name: "v", Type: EntityFieldText}, {Name: "v", Type: EntityFieldFlag}}},
		{ID: "entity-a", LibraryID: "library-local", Kind: "widget", Title: "x",
			Fields: []EntityField{{Name: "v", Type: EntityFieldDate}}},
	}
	for i, entity := range cases {
		if err := st.UpsertEntity(context.Background(), entity); err == nil {
			t.Fatalf("case %d: invalid entity accepted: %#v", i, entity)
		}
	}
}

func TestEntityRevealFiltering(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	if err := st.UpsertEntity(context.Background(), widgetEntity("entity-hidden", "library-archive")); err != nil {
		t.Fatal(err)
	}

	hidden := LibraryFilter{AllLibraries: true}
	revealed := LibraryFilter{Revealed: true, AllLibraries: true}

	if _, err := st.Entity(context.Background(), "entity-hidden", hidden); err == nil {
		t.Fatal("restricted entity visible without reveal")
	}
	if _, err := st.Entity(context.Background(), "entity-hidden", revealed); err != nil {
		t.Fatal(err)
	}

	// The restricted Library itself reads as not found to an unrevealed scope.
	if _, err := st.EntitiesByKind(context.Background(), "library-archive", "widget", hidden, EntityKindOptions{}, 0, 0); err == nil {
		t.Fatal("restricted library listable without reveal")
	}
	entities, err := st.EntitiesByKind(context.Background(), "library-archive", "widget", revealed, EntityKindOptions{}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(entities) != 1 || entities[0].ID != "entity-hidden" {
		t.Fatalf("entities = %#v, want entity-hidden", entities)
	}

	// AllowedIDs narrows scope the same way it does for Media.
	scoped := LibraryFilter{AllowedIDs: []LibraryID{"library-local"}, Revealed: true}
	if _, err := st.Entity(context.Background(), "entity-hidden", scoped); err == nil {
		t.Fatal("entity outside allowed libraries visible")
	}
}

func TestEntitiesByKindOrdersByTitle(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	beta := widgetEntity("entity-beta", "library-local")
	beta.Title = "Beta"
	alpha := widgetEntity("entity-alpha", "library-local")
	alpha.Title = "Alpha"
	for _, entity := range []Entity{beta, alpha} {
		if err := st.UpsertEntity(context.Background(), entity); err != nil {
			t.Fatal(err)
		}
	}
	other := widgetEntity("entity-other-kind", "library-local")
	other.Kind = "gadget"
	if err := st.UpsertEntity(context.Background(), other); err != nil {
		t.Fatal(err)
	}

	entities, err := st.EntitiesByKind(context.Background(), "library-local", "widget", LibraryFilter{AllLibraries: true}, EntityKindOptions{}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(entities) != 2 || entities[0].Title != "Alpha" || entities[1].Title != "Beta" {
		t.Fatalf("entities = %#v, want Alpha then Beta", entities)
	}
}

func TestEntityMediaRelations(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	if err := st.UpsertEntity(context.Background(), widgetEntity("entity-a", "library-local")); err != nil {
		t.Fatal(err)
	}
	relation := EntityRelation{
		FromEntityID: "entity-a",
		Name:         "linked",
		ToMediaID:    "media-alpha",
		Attributes:   map[string]string{"role": "primary"},
	}
	if err := st.UpsertEntityRelation(context.Background(), relation); err != nil {
		t.Fatal(err)
	}

	related, err := st.EntitiesForMedia(context.Background(), "media-alpha", "linked", LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(related) != 1 || related[0].Entity.ID != "entity-a" {
		t.Fatalf("related = %#v, want entity-a", related)
	}
	if related[0].Attributes["role"] != "primary" {
		t.Fatalf("attributes = %#v, want role=primary", related[0].Attributes)
	}

	// Re-upserting the same row replaces attributes instead of duplicating.
	relation.Attributes = map[string]string{"role": "secondary"}
	if err := st.UpsertEntityRelation(context.Background(), relation); err != nil {
		t.Fatal(err)
	}
	related, err = st.EntitiesForMedia(context.Background(), "media-alpha", "linked", LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(related) != 1 || related[0].Attributes["role"] != "secondary" {
		t.Fatalf("related after re-upsert = %#v", related)
	}

	// An unknown relation name returns an empty list, not an error.
	none, err := st.EntitiesForMedia(context.Background(), "media-alpha", "unrelated", LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(none) != 0 {
		t.Fatalf("unexpected related entities: %#v", none)
	}

	items, err := st.MediaForEntity(context.Background(), "entity-a", LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ID != "media-alpha" || items[0].Kind != "media" {
		t.Fatalf("items = %#v, want media-alpha", items)
	}
}

func TestEntityRelationRevealFiltering(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	// One entity in the open Library, one in the restricted one; both relate
	// to Media on the other side of the reveal boundary.
	if err := st.UpsertEntity(context.Background(), widgetEntity("entity-open", "library-local")); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertEntity(context.Background(), widgetEntity("entity-hidden", "library-archive")); err != nil {
		t.Fatal(err)
	}
	relations := []EntityRelation{
		{FromEntityID: "entity-open", Name: "linked", ToMediaID: "media-alpha"},
		{FromEntityID: "entity-open", Name: "linked", ToMediaID: "media-archive"},
		{FromEntityID: "entity-hidden", Name: "linked", ToMediaID: "media-alpha"},
	}
	for _, relation := range relations {
		if err := st.UpsertEntityRelation(context.Background(), relation); err != nil {
			t.Fatal(err)
		}
	}
	hidden := LibraryFilter{AllLibraries: true}
	revealed := LibraryFilter{Revealed: true, AllLibraries: true}

	// Restricted entity never reaches an unrevealed caller, even via a
	// visible Media item.
	related, err := st.EntitiesForMedia(context.Background(), "media-alpha", "linked", hidden)
	if err != nil {
		t.Fatal(err)
	}
	if len(related) != 1 || related[0].Entity.ID != "entity-open" {
		t.Fatalf("related = %#v, want only entity-open", related)
	}
	related, err = st.EntitiesForMedia(context.Background(), "media-alpha", "linked", revealed)
	if err != nil {
		t.Fatal(err)
	}
	if len(related) != 2 {
		t.Fatalf("related revealed = %#v, want both entities", related)
	}

	// Restricted Media never reaches an unrevealed caller via its relations.
	items, err := st.MediaForEntity(context.Background(), "entity-open", hidden)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ID != "media-alpha" {
		t.Fatalf("items = %#v, want only media-alpha", items)
	}
	items, err = st.MediaForEntity(context.Background(), "entity-open", revealed)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("items revealed = %#v, want both media", items)
	}

	// Relations to restricted Media on a restricted entity stay unreachable.
	if _, err := st.MediaForEntity(context.Background(), "entity-hidden", hidden); err == nil {
		t.Fatal("restricted entity media listable without reveal")
	}
}

func TestEntityRelationRowsFiltersBeforePagination(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	for _, entity := range []Entity{
		{ID: "entity-page-source", LibraryID: "library-local", Kind: "container", Title: "Source"},
		{ID: "entity-page-visible-a", LibraryID: "library-local", Kind: "item", Title: "Visible A"},
		{ID: "entity-page-hidden-a", LibraryID: "library-archive", Kind: "item", Title: "Hidden A"},
		{ID: "entity-page-visible-b", LibraryID: "library-local", Kind: "item", Title: "Visible B"},
		{ID: "entity-page-hidden-b", LibraryID: "library-archive", Kind: "item", Title: "Hidden B"},
	} {
		if err := st.UpsertEntity(ctx, entity); err != nil {
			t.Fatal(err)
		}
	}
	for i, id := range []EntityID{
		"entity-page-hidden-a",
		"entity-page-visible-a",
		"entity-page-hidden-b",
		"entity-page-visible-b",
	} {
		order := i + 1
		if err := st.UpsertEntityRelation(ctx, EntityRelation{
			FromEntityID: "entity-page-source",
			Name:         "children",
			ToEntityID:   id,
			SortOrder:    &order,
		}); err != nil {
			t.Fatal(err)
		}
	}

	filter := LibraryFilter{AllLibraries: true}
	first, err := st.EntityRelationRows(ctx, "entity-page-source", "children", filter, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	second, err := st.EntityRelationRows(ctx, "entity-page-source", "children", filter, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 1 || first[0].ToEntity == nil || first[0].ToEntity.ID != "entity-page-visible-a" {
		t.Fatalf("first visible page = %#v, want visible-a", first)
	}
	if len(second) != 1 || second[0].ToEntity == nil || second[0].ToEntity.ID != "entity-page-visible-b" {
		t.Fatalf("second visible page = %#v, want visible-b", second)
	}
	all, err := st.EntityRelationRows(ctx, "entity-page-source", "children", filter, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].ToEntity.ID != first[0].ToEntity.ID || all[1].ToEntity.ID != second[0].ToEntity.ID {
		t.Fatalf("paged rows (%#v, %#v) differ from unpaged visible order %#v", first, second, all)
	}
}

func TestMediaRelationsFiltersCertificationBeforePagination(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	libraryID, ids := seedCertifiedLibrary(t, st, "relations", false, "high", "low", "mid")
	parent, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
		LibraryID:          libraryID,
		Path:               "/relations/parent.mp4",
		Title:              "Parent",
		Container:          "mp4",
		Codec:              "h264",
		ContentFingerprint: "relations-parent",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetMediaFields(ctx, parent.ID, []MediaField{{Name: "certification", Type: EntityFieldText, Text: "low"}}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []MediaID{ids["high"], ids["low"], ids["mid"]} {
		if err := st.LinkMediaRelation(ctx, id, MediaRelationExtraOf, parent.ID); err != nil {
			t.Fatal(err)
		}
	}
	filter := LibraryFilter{
		AllowedIDs:    []LibraryID{libraryID},
		Certification: []CertificationConstraint{{PluginID: "relations", Allowed: []string{"low", "mid"}}},
	}
	first, err := st.MediaRelationsOf(ctx, parent.ID, MediaRelationExtraOf, filter, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	second, err := st.MediaRelationsOf(ctx, parent.ID, MediaRelationExtraOf, filter, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 1 || len(second) != 1 {
		t.Fatalf("pages = %#v / %#v, want one visible relation each", first, second)
	}
	if first[0].ID == ids["high"] || second[0].ID == ids["high"] || first[0].ID == second[0].ID {
		t.Fatalf("certification-filtered pages = %#v / %#v", first, second)
	}
}

func TestEntityToEntityRelations(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	parent := widgetEntity("entity-parent", "library-local")
	parent.Kind = "bundle"
	if err := st.UpsertEntity(context.Background(), parent); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertEntity(context.Background(), widgetEntity("entity-child", "library-local")); err != nil {
		t.Fatal(err)
	}
	relation := EntityRelation{
		FromEntityID: "entity-parent",
		Name:         "linked",
		ToEntityID:   "entity-child",
		Attributes:   map[string]string{"position": "1"},
	}
	if err := st.UpsertEntityRelation(context.Background(), relation); err != nil {
		t.Fatal(err)
	}
	// Idempotent re-upsert with fresh attributes succeeds (unique per
	// from+name+target).
	relation.Attributes = map[string]string{"position": "2"}
	if err := st.UpsertEntityRelation(context.Background(), relation); err != nil {
		t.Fatal(err)
	}

	// Invalid shapes are rejected.
	bad := []EntityRelation{
		{FromEntityID: "entity-parent", Name: "linked"},
		{FromEntityID: "entity-parent", Name: "linked", ToEntityID: "entity-child", ToMediaID: "media-alpha"},
		{FromEntityID: "entity-parent", ToEntityID: "entity-child"},
		{FromEntityID: "entity-missing", Name: "linked", ToEntityID: "entity-child"},
		{FromEntityID: "entity-parent", Name: "linked", ToEntityID: "entity-missing"},
		{FromEntityID: "entity-parent", Name: "linked", ToMediaID: "media-missing"},
	}
	for i, relation := range bad {
		if err := st.UpsertEntityRelation(context.Background(), relation); err == nil {
			t.Fatalf("case %d: invalid relation accepted: %#v", i, relation)
		}
	}
}

func TestMediaForEntityOmitsTrashedMedia(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	if err := st.UpsertEntity(context.Background(), widgetEntity("entity-a", "library-local")); err != nil {
		t.Fatal(err)
	}
	relation := EntityRelation{FromEntityID: "entity-a", Name: "linked", ToMediaID: "media-alpha"}
	if err := st.UpsertEntityRelation(context.Background(), relation); err != nil {
		t.Fatal(err)
	}
	filter := LibraryFilter{Revealed: true, AllLibraries: true}
	if err := st.TrashMedia(context.Background(), "media-alpha", filter); err != nil {
		t.Fatal(err)
	}
	items, err := st.MediaForEntity(context.Background(), "entity-a", filter)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("trashed media still related: %#v", items)
	}
	if err := st.RestoreMedia(context.Background(), "media-alpha", filter); err != nil {
		t.Fatal(err)
	}
	items, err = st.MediaForEntity(context.Background(), "entity-a", filter)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("restored media missing from relations: %#v", items)
	}
}

func TestEntityItemsSourceRevealFiltered(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	visible := Entity{ID: "entity-visible", LibraryID: "library-local", Kind: "widget", Title: "Visible Widget"}
	hidden := Entity{ID: "entity-hidden", LibraryID: "library-archive", Kind: "widget", Title: "Hidden Widget"}
	for _, entity := range []Entity{visible, hidden} {
		if err := st.UpsertEntity(ctx, entity); err != nil {
			t.Fatal(err)
		}
	}

	items, err := st.SourceItems(ctx, LibraryFilter{AllLibraries: true}, SourceQuery{Kind: "entity-items", EntityKind: "widget"})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ID != "entity-visible" || items[0].Kind != "entity" {
		t.Fatalf("unrevealed entity items = %#v, want only the visible widget", items)
	}

	items, err = st.SourceItems(ctx, LibraryFilter{Revealed: true, AllLibraries: true}, SourceQuery{Kind: "entity-items", EntityKind: "widget"})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("revealed entity items = %#v, want both widgets", items)
	}

	items, err = st.SourceItems(ctx, LibraryFilter{AllLibraries: true}, SourceQuery{Kind: "entity-items"})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("entity items without a kind = %#v, want empty", items)
	}
}

func TestEntityItemsSourceBrowseRules(t *testing.T) {
	t.Parallel()
	st, lib, _ := relatedFixture(t)
	ctx := context.Background()
	other, err := st.CreateLibrary(ctx, "Other", false, "other", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RegisterEntityFieldIndexes(ctx, []EntityFieldIndex{
		{Kind: "maker", Field: "region", Type: EntityFieldText, Filterable: true},
	}); err != nil {
		t.Fatal(err)
	}
	region := EntityField{Name: "region", Type: EntityFieldText, Text: "north"}
	for _, entity := range []Entity{
		{ID: "group-maker", LibraryID: lib.ID, Kind: "maker", Title: "Bravo", Fields: []EntityField{region}},
		{ID: "combined-credit", LibraryID: lib.ID, Kind: "maker", Title: "Alpha, Delta", Fields: []EntityField{region}},
		{ID: "loose-credit", LibraryID: lib.ID, Kind: "maker", Title: "Charlie"},
		{ID: "other-maker", LibraryID: other.ID, Kind: "maker", Title: "Echo"},
		{ID: "unbound-maker", LibraryID: "library-local", Kind: "maker", Title: "Foxtrot"},
	} {
		if err := st.UpsertEntity(ctx, entity); err != nil {
			t.Fatal(err)
		}
	}
	upsertRelatedEntity(t, st, "box", lib.ID, "box", "Box")
	media := map[string]MediaID{}
	for _, name := range []string{"grouped", "loose"} {
		item, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
			LibraryID: lib.ID, Path: "/shelf/" + name + ".flac", Title: name,
			Container: "flac", Codec: "flac", Class: MediaClassAudio, ContentFingerprint: "fp-" + name,
		})
		if err != nil {
			t.Fatal(err)
		}
		media[name] = item.ID
	}
	relateEntities(t, st,
		EntityRelation{FromEntityID: "box", Name: "box-maker", ToEntityID: "group-maker"},
		EntityRelation{FromEntityID: "box", Name: "contains", ToMediaID: media["grouped"]},
		EntityRelation{FromEntityID: "combined-credit", Name: "credit", ToMediaID: media["grouped"]},
		EntityRelation{FromEntityID: "loose-credit", Name: "credit", ToMediaID: media["loose"]},
	)
	filter := LibraryFilter{AllLibraries: true}
	query := SourceQuery{Kind: "entity-items", EntityKind: "maker", Home: true,
		EntityBrowseRules: map[string]map[string][]EntityBrowseSource{"shelf": {"maker": {
			{Relation: "box-maker", FromKind: "box"},
			{Relation: "credit", ExcludeMediaRelation: "contains"},
		}}},
	}
	if got, want := sourceItemIDs(mustSourceItems(t, st, filter, query)), []MediaID{"group-maker", "loose-credit", "other-maker", "unbound-maker"}; !slices.Equal(got, want) {
		t.Fatalf("entity shelf = %v, want %v", got, want)
	}
	query.Limit, query.Offset = 1, 1
	if got := sourceItemIDs(mustSourceItems(t, st, filter, query)); !slices.Equal(got, []MediaID{"loose-credit"}) {
		t.Fatalf("second shelf page = %v, want loose-credit", got)
	}
	query.Limit, query.Offset = 0, 0
	query.EntityFieldFilters = []EntityField{region}
	if got := sourceItemIDs(mustSourceItems(t, st, filter, query)); !slices.Equal(got, []MediaID{"group-maker"}) {
		t.Fatalf("field-filtered shelf = %v, want group-maker", got)
	}
	// Search applies the same rules (CORE-4471): the track-only combined
	// credit browse hides is not matched, while unruled kinds and other
	// plugins' Libraries still are.
	if err := st.RegisterEntityKindPolicies(ctx, []EntityKindPolicy{
		{Kind: "maker", FullTextSearchable: true}, {Kind: "box", FullTextSearchable: true},
	}); err != nil {
		t.Fatal(err)
	}
	if items, err := st.SearchEntities(ctx, filter, "Alpha", 0); err != nil || !slices.Equal(sourceItemIDs(items), []MediaID{"combined-credit"}) {
		t.Fatalf("search without rules = %v, %v; want combined-credit", sourceItemIDs(items), err)
	}
	for text, want := range map[string][]MediaID{
		"Alpha": {}, "Bravo": {"group-maker"}, "Charlie": {"loose-credit"}, "Echo": {"other-maker"}, "Box": {"box"},
	} {
		items, err := st.SearchBrowsableEntities(ctx, filter, text, 0, query.EntityBrowseRules)
		if err != nil {
			t.Fatal(err)
		}
		if got := sourceItemIDs(items); !slices.Equal(got, want) {
			t.Fatalf("search %q with browse rules = %v, want %v", text, got, want)
		}
	}
}

// TestEntityItemsSourceBrowseRuleAttributeValue pins the audiobook Authors
// grid: a credit attribute filter keeps an author, an "author, narrator" and a
// credit without a role, and drops a narrator and a "co-author" (CORE-3014).
func TestEntityItemsSourceBrowseRuleAttributeValue(t *testing.T) {
	t.Parallel()
	st, lib, _ := relatedFixture(t)
	ctx := context.Background()
	book, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
		LibraryID: lib.ID, Path: "/books/book.m4b", Title: "Book",
		Container: "mp4", Codec: "aac", Class: MediaClassAudio, ContentFingerprint: "fp-book",
	})
	if err != nil {
		t.Fatal(err)
	}
	roles := map[EntityID]string{"author": "author", "both": "narrator, author", "narrator": "narrator", "coauthor": "co-author"}
	for id, role := range roles {
		if err := st.UpsertEntity(ctx, Entity{ID: id, LibraryID: lib.ID, Kind: "person", Title: string(id)}); err != nil {
			t.Fatal(err)
		}
		relateEntities(t, st, EntityRelation{FromEntityID: id, Name: "credited-on", ToMediaID: book.ID, Attributes: map[string]string{"role": role}})
	}
	// A credit written without a role (a scraper's) matches the empty Value.
	if err := st.UpsertEntity(ctx, Entity{ID: "unroled", LibraryID: lib.ID, Kind: "person", Title: "unroled"}); err != nil {
		t.Fatal(err)
	}
	relateEntities(t, st, EntityRelation{FromEntityID: "unroled", Name: "credited-on", ToMediaID: book.ID})
	query := SourceQuery{Kind: "entity-items", EntityKind: "person", Home: true,
		EntityBrowseRules: map[string]map[string][]EntityBrowseSource{"shelf": {"person": {
			{Relation: "credited-on", Attribute: "role", Value: "author"},
			{Relation: "credited-on", Attribute: "role"},
		}}},
	}
	if got, want := sourceItemIDs(mustSourceItems(t, st, LibraryFilter{AllLibraries: true}, query)), []MediaID{"author", "both", "unroled"}; !slices.Equal(got, want) {
		t.Fatalf("authors = %v, want %v", got, want)
	}
}

func TestRelatedEntitiesTraversal(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	parent := Entity{ID: "entity-parent", LibraryID: "library-local", Kind: "widget", Title: "Parent"}
	child := Entity{ID: "entity-child", LibraryID: "library-local", Kind: "widget", Title: "Child"}
	hidden := Entity{ID: "entity-secret", LibraryID: "library-archive", Kind: "widget", Title: "Secret"}
	for _, entity := range []Entity{parent, child, hidden} {
		if err := st.UpsertEntity(ctx, entity); err != nil {
			t.Fatal(err)
		}
	}
	for _, target := range []EntityID{"entity-child", "entity-secret"} {
		if err := st.UpsertEntityRelation(ctx, EntityRelation{
			FromEntityID: "entity-parent",
			Name:         "linked",
			ToEntityID:   target,
			Attributes:   map[string]string{"position": "1"},
		}); err != nil {
			t.Fatal(err)
		}
	}

	related, err := st.RelatedEntities(ctx, "entity-parent", "linked", LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(related) != 1 || related[0].Entity.ID != "entity-child" {
		t.Fatalf("unrevealed related = %#v, want only the visible child", related)
	}
	if related[0].Attributes["position"] != "1" {
		t.Fatalf("attributes = %#v, want position=1", related[0].Attributes)
	}

	related, err = st.RelatedEntities(ctx, "entity-parent", "linked", LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(related) != 2 {
		t.Fatalf("revealed related = %#v, want both targets", related)
	}
}

func TestEntitiesByKindPages(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	for _, title := range []string{"Alpha", "Beta", "Gamma"} {
		if err := st.UpsertEntity(ctx, Entity{
			ID:        EntityID("entity-" + title),
			LibraryID: "library-local",
			Kind:      "widget",
			Title:     title,
		}); err != nil {
			t.Fatal(err)
		}
	}
	page, err := st.EntitiesByKind(ctx, "library-local", "widget", LibraryFilter{AllLibraries: true}, EntityKindOptions{}, 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 2 || page[0].Title != "Alpha" || page[1].Title != "Beta" {
		t.Fatalf("first page = %v", page)
	}
	page, err = st.EntitiesByKind(ctx, "library-local", "widget", LibraryFilter{AllLibraries: true}, EntityKindOptions{}, 2, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 1 || page[0].Title != "Gamma" {
		t.Fatalf("second page = %v", page)
	}
}

// TestLoadEntityFieldsChunksLargeIDSet exercises loadEntityFields with more
// ids than entityIDBatchSize (600 > 500) to prove the IN-list chunking
// aggregates every field to the right entity with no drops or duplicates. The
// unchunked version built one IN(...) per id, so on large libraries it would
// exceed SQLite's 32766 bind-variable cap; this guards that the batched path
// stays correct across the batch boundary.
func TestLoadEntityFieldsChunksLargeIDSet(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	const count = 600
	if count <= entityIDBatchSize {
		t.Fatalf("test must exceed batch size %d, got %d", entityIDBatchSize, count)
	}
	ids := make([]EntityID, count)
	for i := 0; i < count; i++ {
		id := EntityID(fmt.Sprintf("entity-bulk-%04d", i))
		ids[i] = id
		entity := widgetEntity(id, "library-local")
		// Two fields per entity so we can assert both come back, and so the
		// total field count (count*2) crosses the batch boundary too.
		entity.Fields = []EntityField{
			{Name: "summary", Type: EntityFieldText, Text: fmt.Sprintf("summary-%04d", i)},
			{Name: "weight", Type: EntityFieldNumber, Number: float64(i)},
		}
		if err := st.UpsertEntity(ctx, entity); err != nil {
			t.Fatal(err)
		}
	}

	got := make(map[EntityID][]EntityField, count)
	st.mu.RLock()
	err := st.loadEntityFields(ctx, ids, func(id EntityID, field EntityField) {
		got[id] = append(got[id], field)
	})
	st.mu.RUnlock()
	if err != nil {
		t.Fatal(err)
	}

	if len(got) != count {
		t.Fatalf("entities with fields = %d, want %d", len(got), count)
	}
	for i := 0; i < count; i++ {
		id := EntityID(fmt.Sprintf("entity-bulk-%04d", i))
		fields := got[id]
		if len(fields) != 2 {
			t.Fatalf("%s fields = %d, want 2 (drop/duplicate across chunk boundary): %#v", id, len(fields), fields)
		}
		byName := map[string]EntityField{}
		for _, f := range fields {
			byName[f.Name] = f
		}
		if f := byName["summary"]; f.Type != EntityFieldText || f.Text != fmt.Sprintf("summary-%04d", i) {
			t.Fatalf("%s summary = %#v", id, f)
		}
		if f := byName["weight"]; f.Type != EntityFieldNumber || f.Number != float64(i) {
			t.Fatalf("%s weight = %#v", id, f)
		}
	}
}

func TestSourceItemsEntityMediaPagingAndReveal(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	if err := st.UpsertEntity(ctx, widgetEntity("entity-a", "library-local")); err != nil {
		t.Fatal(err)
	}
	// Two extra local Media so paging has rows beyond the seeded pair.
	for _, spec := range []struct{ path, title, fingerprint string }{
		{"/media/beta.mp4", "Beta", "sha256:beta"},
		{"/media/gamma.mp4", "Gamma", "sha256:gamma"},
	} {
		media, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
			LibraryID:          "library-local",
			Path:               spec.path,
			Title:              spec.title,
			Container:          "mp4",
			Codec:              "h264",
			ContentFingerprint: spec.fingerprint,
		})
		if err != nil {
			t.Fatal(err)
		}
		relation := EntityRelation{FromEntityID: "entity-a", Name: "linked", ToMediaID: media.ID}
		if err := st.UpsertEntityRelation(ctx, relation); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []MediaID{"media-alpha", "media-archive"} {
		relation := EntityRelation{FromEntityID: "entity-a", Name: "linked", ToMediaID: id}
		if err := st.UpsertEntityRelation(ctx, relation); err != nil {
			t.Fatal(err)
		}
	}

	// Unrevealed: the restricted archive Media never appears.
	items, err := st.SourceItems(ctx, LibraryFilter{AllLibraries: true}, SourceQuery{Kind: "entity-media", EntityID: "entity-a"})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 {
		t.Fatalf("unrevealed items = %#v, want 3 local media", items)
	}
	for _, item := range items {
		if item.ID == "media-archive" {
			t.Fatalf("restricted media leaked unrevealed: %#v", items)
		}
		if item.Kind != "media" {
			t.Fatalf("item kind = %q, want media", item.Kind)
		}
	}

	// Revealed: all four related Media, title-ordered.
	revealed := LibraryFilter{Revealed: true, AllLibraries: true}
	all, err := st.SourceItems(ctx, revealed, SourceQuery{Kind: "entity-media", EntityID: "entity-a"})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 4 {
		t.Fatalf("revealed items = %#v, want 4", all)
	}

	// Paging walks the same ordering with the standard clamps.
	page, err := st.SourceItems(ctx, revealed, SourceQuery{Kind: "entity-media", EntityID: "entity-a", Limit: 2, Offset: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 2 || page[0].ID != all[1].ID || page[1].ID != all[2].ID {
		t.Fatalf("page = %#v, want %v then %v", page, all[1].ID, all[2].ID)
	}

	// An empty EntityID yields nothing, like the other under-specified kinds.
	none, err := st.SourceItems(ctx, revealed, SourceQuery{Kind: "entity-media"})
	if err != nil {
		t.Fatal(err)
	}
	if len(none) != 0 {
		t.Fatalf("entity-media without entity returned %#v", none)
	}
}

func TestSourceItemsEntityMediaHiddenEntityErrors(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	if err := st.UpsertEntity(ctx, widgetEntity("entity-hidden", "library-archive")); err != nil {
		t.Fatal(err)
	}
	relation := EntityRelation{FromEntityID: "entity-hidden", Name: "linked", ToMediaID: "media-alpha"}
	if err := st.UpsertEntityRelation(ctx, relation); err != nil {
		t.Fatal(err)
	}
	// A restricted entity errors unrevealed — same contract as MediaForEntity.
	if _, err := st.SourceItems(ctx, LibraryFilter{AllLibraries: true}, SourceQuery{Kind: "entity-media", EntityID: "entity-hidden"}); err == nil {
		t.Fatal("restricted entity's media listable without reveal")
	}
	items, err := st.SourceItems(ctx, LibraryFilter{Revealed: true, AllLibraries: true}, SourceQuery{Kind: "entity-media", EntityID: "entity-hidden"})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ID != "media-alpha" {
		t.Fatalf("revealed items = %#v, want media-alpha", items)
	}
}

// insertPluginLibrary adds a Library bound to one plugin — the construction
// the kind-collision verdict rests on (a Library binds at most one plugin).
func insertPluginLibrary(t *testing.T, st *Store, id LibraryID, pluginID string) {
	t.Helper()
	if _, err := st.catalogW.ExecContext(context.Background(),
		"INSERT INTO library(id, title, plugin_id, is_restricted) VALUES (?, ?, ?, 0)",
		id, "Library "+string(id), pluginID,
	); err != nil {
		t.Fatal(err)
	}
}

// Pins the kind-collision verdict: entity.kind stores the bare declared kind
// name, and that is safe because Entities are Library-scoped and a Library
// binds at most one plugin — two plugins both declaring "studio" never
// produce ambiguous rows, and Library-scoped reads never mix them.
func TestEntityKindNamesAreLibraryScoped(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	insertPluginLibrary(t, st, "library-films", "filmtv")
	insertPluginLibrary(t, st, "library-tunes", "music")
	for _, entity := range []Entity{
		{ID: "entity-film-studio", LibraryID: "library-films", Kind: "studio", Title: "Mossbank Films"},
		{ID: "entity-tune-studio", LibraryID: "library-tunes", Kind: "studio", Title: "Mossbank Records"},
	} {
		if err := st.UpsertEntity(ctx, entity); err != nil {
			t.Fatal(err)
		}
	}

	// Per-Library reads of the same bare kind never mix the two plugins'
	// instances.
	films, err := st.EntitiesByKind(ctx, "library-films", "studio", LibraryFilter{AllLibraries: true}, EntityKindOptions{}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(films) != 1 || films[0].ID != "entity-film-studio" {
		t.Fatalf("film studios = %#v, want only entity-film-studio", films)
	}
	tunes, err := st.EntitiesByKind(ctx, "library-tunes", "studio", LibraryFilter{AllLibraries: true}, EntityKindOptions{}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(tunes) != 1 || tunes[0].ID != "entity-tune-studio" {
		t.Fatalf("tune studios = %#v, want only entity-tune-studio", tunes)
	}

	// The entity-items Source separates plugins through its Library scope.
	items, err := st.SourceItems(ctx, LibraryFilter{AllLibraries: true}, SourceQuery{
		Kind: "entity-items", EntityKind: "studio", LibraryID: "library-films",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ID != "entity-film-studio" {
		t.Fatalf("library-scoped entity-items = %#v, want only entity-film-studio", items)
	}
}

func TestUpsertEntityRelationOneCardinalityReplaces(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	for _, id := range []EntityID{"entity-a", "entity-b"} {
		if err := st.UpsertEntity(ctx, widgetEntity(id, "library-local")); err != nil {
			t.Fatal(err)
		}
	}

	// Default (many): both source entities keep their rows.
	for _, from := range []EntityID{"entity-a", "entity-b"} {
		if err := st.UpsertEntityRelation(ctx, EntityRelation{
			FromEntityID: from, Name: "tagged", ToMediaID: "media-alpha",
		}); err != nil {
			t.Fatal(err)
		}
	}
	tagged, err := st.EntitiesForMedia(ctx, "media-alpha", "tagged", LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(tagged) != 2 {
		t.Fatalf("many-cardinality rows = %#v, want both entities", tagged)
	}

	// One: the second source entity replaces the first on the same Media.
	if err := st.UpsertEntityRelation(ctx, EntityRelation{
		FromEntityID: "entity-a", Name: "member-of", ToMediaID: "media-alpha", Cardinality: "one",
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertEntityRelation(ctx, EntityRelation{
		FromEntityID: "entity-b", Name: "member-of", ToMediaID: "media-alpha", Cardinality: "one",
	}); err != nil {
		t.Fatal(err)
	}
	members, err := st.EntitiesForMedia(ctx, "media-alpha", "member-of", LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(members) != 1 || members[0].Entity.ID != "entity-b" {
		t.Fatalf("one-cardinality rows = %#v, want only entity-b", members)
	}
	// The replacement is per relation name — the "tagged" rows survive.
	tagged, err = st.EntitiesForMedia(ctx, "media-alpha", "tagged", LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(tagged) != 2 {
		t.Fatalf("other relation names disturbed: %#v", tagged)
	}

	// Re-upserting the same source is idempotent, never an error.
	if err := st.UpsertEntityRelation(ctx, EntityRelation{
		FromEntityID: "entity-b", Name: "member-of", ToMediaID: "media-alpha", Cardinality: "one",
	}); err != nil {
		t.Fatal(err)
	}

	// The cardinality vocabulary is closed.
	err = st.UpsertEntityRelation(ctx, EntityRelation{
		FromEntityID: "entity-a", Name: "member-of", ToMediaID: "media-alpha", Cardinality: "several",
	})
	if err == nil || !strings.Contains(err.Error(), "cardinality") {
		t.Fatalf("unknown cardinality error = %v", err)
	}
}

// CORE-1654: replacing a Media's relations drops its previous rows for each
// relation name rewritten, many-cardinality included, and keeps the others.
func TestReplaceMediaRelationsRewritesNamedKindsOnly(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	for _, id := range []EntityID{"entity-a", "entity-b", "entity-c"} {
		if err := st.UpsertEntity(ctx, widgetEntity(id, "library-local")); err != nil {
			t.Fatal(err)
		}
	}
	for _, relation := range []EntityRelation{
		{FromEntityID: "entity-a", Name: "tagged", ToMediaID: "media-alpha"},
		{FromEntityID: "entity-b", Name: "tagged", ToMediaID: "media-alpha"},
		{FromEntityID: "entity-a", Name: "member-of", ToMediaID: "media-alpha", Cardinality: "one"},
	} {
		if err := st.UpsertEntityRelation(ctx, relation); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.ReplaceMediaRelations(ctx, "media-alpha", []EntityRelation{
		{FromEntityID: "entity-c", Name: "tagged", ToMediaID: "media-alpha"},
	}); err != nil {
		t.Fatalf("ReplaceMediaRelations: %v", err)
	}
	ids := func(name string) []EntityID {
		related, err := st.EntitiesForMedia(ctx, "media-alpha", name, LibraryFilter{AllLibraries: true})
		if err != nil {
			t.Fatal(err)
		}
		out := []EntityID{}
		for _, entity := range related {
			out = append(out, entity.Entity.ID)
		}
		return out
	}
	if got := ids("tagged"); len(got) != 1 || got[0] != "entity-c" {
		t.Fatalf("replaced many-cardinality rows = %v, want only entity-c", got)
	}
	if got := ids("member-of"); len(got) != 1 || got[0] != "entity-a" {
		t.Fatalf("untouched relation name = %v, want entity-a kept", got)
	}

	// A row aimed at another target is rejected before anything is deleted.
	err := st.ReplaceMediaRelations(ctx, "media-alpha", []EntityRelation{
		{FromEntityID: "entity-a", Name: "tagged", ToMediaID: "media-other"},
	})
	if err == nil {
		t.Fatal("ReplaceMediaRelations accepted a row for another Media")
	}
	if got := ids("tagged"); len(got) != 1 || got[0] != "entity-c" {
		t.Fatalf("rejected replace disturbed rows: %v", got)
	}
}

// CORE-3021: the additive replace rewrites only the rows no writer owns. A
// scraper's row survives even when the new rows leave it out, a new row never
// takes a scraper's row over, and an operator lock still blocks.
func TestReplaceUnwrittenMediaRelationsKeepsWrittenRows(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	for _, id := range []EntityID{"entity-a", "entity-b", "entity-c", "entity-d"} {
		if err := st.UpsertEntity(ctx, widgetEntity(id, "library-local")); err != nil {
			t.Fatal(err)
		}
	}
	const scraper = "scraper:demo/item"
	for _, relation := range []EntityRelation{
		{FromEntityID: "entity-a", Name: "tagged", ToMediaID: "media-alpha"},
		{FromEntityID: "entity-b", Name: "tagged", ToMediaID: "media-alpha", Writer: scraper},
		{FromEntityID: "entity-c", Name: "tagged", ToMediaID: "media-alpha", Writer: scraper},
	} {
		if err := st.UpsertHydratedEntityRelation(ctx, relation); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.ReplaceUnwrittenMediaRelations(ctx, "media-alpha", []EntityRelation{
		{FromEntityID: "entity-c", Name: "tagged", ToMediaID: "media-alpha"},
		{FromEntityID: "entity-d", Name: "tagged", ToMediaID: "media-alpha"},
	}); err != nil {
		t.Fatalf("ReplaceUnwrittenMediaRelations: %v", err)
	}
	rows, err := st.catalogR.QueryContext(ctx,
		`SELECT from_entity_id, COALESCE(writer, '') FROM entity_relation WHERE relation = 'tagged' AND to_media_id = 'media-alpha'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[EntityID]string{}
	for rows.Next() {
		var id EntityID
		var writer string
		if err := rows.Scan(&id, &writer); err != nil {
			t.Fatal(err)
		}
		got[id] = writer
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := map[EntityID]string{"entity-b": scraper, "entity-c": scraper, "entity-d": ""}
	if !maps.Equal(got, want) {
		t.Fatalf("tagged rows by writer = %v, want %v", got, want)
	}
}

// CORE-3152: an automated cleanup removes only the Media's rows its own
// writer owns, from source Entities of the named kind under the named
// relation. An operator's row, another writer's row, a row from another kind
// and the Media's other relation names stay; an operator re-linking a
// writer's row takes it over.
func TestRemoveWrittenMediaRelationsRemovesOnlyOwnedRows(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	const scraper, other = "scraper:demo/item", "scraper:demo/other"
	gadget := widgetEntity("entity-gadget", "library-local")
	gadget.Kind = "gadget"
	for _, entity := range []Entity{
		widgetEntity("entity-a", "library-local"), widgetEntity("entity-b", "library-local"),
		widgetEntity("entity-c", "library-local"), gadget,
	} {
		if err := st.UpsertEntity(ctx, entity); err != nil {
			t.Fatal(err)
		}
	}
	upsert := func(relation EntityRelation) {
		t.Helper()
		if err := st.UpsertEntityRelation(ctx, relation); err != nil {
			t.Fatal(err)
		}
	}
	upsert(EntityRelation{FromEntityID: "entity-a", Name: "member-of", ToMediaID: "media-alpha", Writer: scraper})
	upsert(EntityRelation{FromEntityID: "entity-b", Name: "member-of", ToMediaID: "media-alpha"})
	upsert(EntityRelation{FromEntityID: "entity-c", Name: "member-of", ToMediaID: "media-alpha", Writer: other})
	upsert(EntityRelation{FromEntityID: "entity-gadget", Name: "member-of", ToMediaID: "media-alpha", Writer: scraper})
	upsert(EntityRelation{FromEntityID: "entity-a", Name: "tagged", ToMediaID: "media-alpha", Writer: scraper})
	upsert(EntityRelation{FromEntityID: "entity-a", Name: "member-of", ToMediaID: "media-archive", Writer: scraper})
	sources := func(media MediaID, name string) string {
		t.Helper()
		related, err := st.EntitiesForMedia(ctx, media, name, LibraryFilter{AllLibraries: true, Revealed: true})
		if err != nil {
			t.Fatal(err)
		}
		ids := make([]string, 0, len(related))
		for _, item := range related {
			ids = append(ids, string(item.Entity.ID))
		}
		slices.Sort(ids)
		return strings.Join(ids, ",")
	}
	memberOf := []WrittenRelation{{Kind: "widget", Name: "member-of"}}
	if err := st.RemoveWrittenMediaRelations(ctx, "media-alpha", scraper, nil); err != nil {
		t.Fatalf("RemoveWrittenMediaRelations(no relations): %v", err)
	}
	if err := st.RemoveWrittenMediaRelations(ctx, "media-alpha", scraper, memberOf); err != nil {
		t.Fatalf("RemoveWrittenMediaRelations: %v", err)
	}
	if got := sources("media-alpha", "member-of"); got != "entity-b,entity-c,entity-gadget" {
		t.Fatalf("member-of sources = %q, want the operator's, the other writer's and the other kind's rows kept", got)
	}
	if got := sources("media-alpha", "tagged"); got != "entity-a" {
		t.Fatalf("tagged sources = %q, want the other relation kept", got)
	}
	if got := sources("media-archive", "member-of"); got != "entity-a" {
		t.Fatalf("media-archive member-of sources = %q, want the other Media kept", got)
	}
	upsert(EntityRelation{FromEntityID: "entity-a", Name: "member-of", ToMediaID: "media-archive", KeepAttributes: true})
	if err := st.RemoveWrittenMediaRelations(ctx, "media-archive", scraper, memberOf); err != nil {
		t.Fatal(err)
	}
	if got := sources("media-archive", "member-of"); got != "entity-a" {
		t.Fatalf("media-archive member-of sources = %q, want the operator's re-link kept", got)
	}
	if err := st.RemoveWrittenMediaRelations(ctx, "", scraper, memberOf); err == nil {
		t.Fatal("RemoveWrittenMediaRelations accepted an empty Media")
	}
	if err := st.RemoveWrittenMediaRelations(ctx, "media-alpha", "", memberOf); err == nil {
		t.Fatal("RemoveWrittenMediaRelations accepted an empty writer")
	}
}

// TestReplaceEntityRelationsRewritesNamedRelationsOnly: replacing a source
// Entity's links under one relation name drops its previous Entity targets
// under that name and keeps its other names and its Media-target rows; a row
// from another source or under an unnamed relation is rejected before
// anything is deleted, and a named relation with no rows is cleared.
func TestReplaceEntityRelationsRewritesNamedRelationsOnly(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	for _, id := range []EntityID{"entity-a", "entity-b", "entity-c", "entity-d"} {
		if err := st.UpsertEntity(ctx, widgetEntity(id, "library-local")); err != nil {
			t.Fatal(err)
		}
	}
	for _, relation := range []EntityRelation{
		{FromEntityID: "entity-a", Name: "linked", ToEntityID: "entity-b"},
		{FromEntityID: "entity-a", Name: "linked", ToEntityID: "entity-c"},
		{FromEntityID: "entity-a", Name: "other", ToEntityID: "entity-b"},
		{FromEntityID: "entity-a", Name: "linked", ToMediaID: "media-alpha"},
	} {
		if err := st.UpsertEntityRelation(ctx, relation); err != nil {
			t.Fatal(err)
		}
	}
	order := 0
	if err := st.ReplaceEntityRelations(ctx, "entity-a", []string{"linked"}, []EntityRelation{
		{FromEntityID: "entity-a", Name: "linked", ToEntityID: "entity-d", SortOrder: &order},
	}); err != nil {
		t.Fatalf("ReplaceEntityRelations: %v", err)
	}
	targets := func(name string) []EntityID {
		t.Helper()
		ids, _, err := st.EntityRelationTargets(ctx, "library-local", "entity-a", name)
		if err != nil {
			t.Fatal(err)
		}
		return ids
	}
	if got := targets("linked"); len(got) != 1 || got[0] != "entity-d" {
		t.Fatalf("replaced relation targets = %v, want only entity-d", got)
	}
	if got := targets("other"); len(got) != 1 || got[0] != "entity-b" {
		t.Fatalf("untouched relation targets = %v, want entity-b kept", got)
	}
	related, err := st.EntitiesForMedia(ctx, "media-alpha", "linked", LibraryFilter{AllLibraries: true})
	if err != nil || len(related) != 1 || related[0].Entity.ID != "entity-a" {
		t.Fatalf("media-target row = %v, %v; want entity-a kept", related, err)
	}

	for name, rows := range map[string][]EntityRelation{
		"a row from another source":       {{FromEntityID: "entity-b", Name: "linked", ToEntityID: "entity-c"}},
		"a row under an unnamed relation": {{FromEntityID: "entity-a", Name: "other", ToEntityID: "entity-c"}},
	} {
		if err := st.ReplaceEntityRelations(ctx, "entity-a", []string{"linked"}, rows); err == nil {
			t.Fatalf("ReplaceEntityRelations accepted %s", name)
		}
	}
	if got := targets("linked"); len(got) != 1 || got[0] != "entity-d" {
		t.Fatalf("rejected replace disturbed rows: %v", got)
	}

	// A named relation with no rows is cleared.
	if err := st.ReplaceEntityRelations(ctx, "entity-a", []string{"linked"}, nil); err != nil {
		t.Fatalf("ReplaceEntityRelations clearing: %v", err)
	}
	if got := targets("linked"); len(got) != 0 {
		t.Fatalf("cleared relation targets = %v, want none", got)
	}
	if got := targets("other"); len(got) != 1 {
		t.Fatalf("clearing disturbed another relation: %v", got)
	}
}

func TestMediaForEntityOrdersBySortOrderThenTitle(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	if err := st.UpsertEntity(ctx, widgetEntity("entity-a", "library-local")); err != nil {
		t.Fatal(err)
	}
	// Three extra Media whose titles invert the intended play order, plus the
	// seeded media-alpha left unordered.
	ids := map[string]MediaID{}
	for _, spec := range []struct{ title, fingerprint string }{
		{"Zeta", "sha256:zeta"}, {"Yankee", "sha256:yankee"}, {"Xray", "sha256:xray"},
	} {
		media, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
			LibraryID:          "library-local",
			Path:               "/media/" + spec.title + ".mp4",
			Title:              spec.title,
			Container:          "mp4",
			Codec:              "h264",
			ContentFingerprint: spec.fingerprint,
		})
		if err != nil {
			t.Fatal(err)
		}
		ids[spec.title] = media.ID
	}
	link := func(media MediaID, order *int) {
		t.Helper()
		if err := st.UpsertEntityRelation(ctx, EntityRelation{
			FromEntityID: "entity-a", Name: "linked", ToMediaID: media, SortOrder: order,
		}); err != nil {
			t.Fatal(err)
		}
	}
	one, two := 1, 2
	link(ids["Zeta"], &one)
	link(ids["Yankee"], &two)
	link(ids["Xray"], nil)
	link("media-alpha", nil)

	items, err := st.MediaForEntity(ctx, "entity-a", LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 4 {
		t.Fatalf("items = %#v, want 4", items)
	}
	// Ordered rows first in sort order, then unordered rows title-ordered.
	want := []MediaID{ids["Zeta"], ids["Yankee"], "media-alpha", ids["Xray"]}
	for i, id := range want {
		if items[i].ID != id {
			t.Fatalf("items[%d] = %q, want %q (full: %#v)", i, items[i].ID, id, items)
		}
	}

	// Re-upserting moves a row's position instead of duplicating it.
	zero := 0
	link(ids["Yankee"], &zero)
	items, err = st.MediaForEntity(ctx, "entity-a", LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 4 || items[0].ID != ids["Yankee"] || items[1].ID != ids["Zeta"] {
		t.Fatalf("items after reorder = %#v", items)
	}
}

func TestPurgeOrphanEntities(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	// The widget kind opts into OrphanPolicy:"gc" so its orphans are collectible.
	registerWidgetKindPolicy(t, st)
	for _, id := range []EntityID{"entity-linked", "entity-orphan", "entity-trash-linked", "entity-parent"} {
		if err := st.UpsertEntity(ctx, widgetEntity(id, "library-local")); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.UpsertEntityRelation(ctx, EntityRelation{
		FromEntityID: "entity-linked", Name: "linked", ToMediaID: "media-alpha",
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertEntityRelation(ctx, EntityRelation{
		FromEntityID: "entity-trash-linked", Name: "linked", ToMediaID: "media-archive",
	}); err != nil {
		t.Fatal(err)
	}
	// entity-parent only points at entity-linked — an entity→entity relation
	// keeps both alive.
	if err := st.UpsertEntityRelation(ctx, EntityRelation{
		FromEntityID: "entity-parent", Name: "contains", ToEntityID: "entity-linked",
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.TrashMedia(ctx, "media-archive", LibraryFilter{Revealed: true, AllLibraries: true}); err != nil {
		t.Fatal(err)
	}

	// Only the relation-less entity purges; relations to trashed Media (and
	// entity→entity relations) keep their entities alive.
	purged, err := st.PurgeOrphanEntities(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(purged) != 1 || purged[0] != "entity-orphan" {
		t.Fatalf("purged = %#v, want only entity-orphan", purged)
	}
	if _, err := st.Entity(ctx, "entity-orphan", LibraryFilter{AllLibraries: true}); err == nil {
		t.Fatal("purged entity still readable")
	}
	for _, id := range []EntityID{"entity-linked", "entity-trash-linked", "entity-parent"} {
		if _, err := st.Entity(ctx, id, LibraryFilter{AllLibraries: true}); err != nil {
			t.Fatalf("entity %s did not survive: %v", id, err)
		}
	}

	// A second sweep with nothing to do purges nothing.
	purged, err = st.PurgeOrphanEntities(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(purged) != 0 {
		t.Fatalf("idle sweep purged %#v", purged)
	}

	// Once the trashed Media purges (cascading its relation rows), the next
	// sweep collects the entity it was holding alive.
	if _, err := st.PurgeTrashedBefore(ctx, time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	purged, err = st.PurgeOrphanEntities(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(purged) != 1 || purged[0] != "entity-trash-linked" {
		t.Fatalf("post-media-purge sweep = %#v, want entity-trash-linked", purged)
	}
}

// TestDepthAwareMediaCount pins ADR-0027 D2 §1's depth-aware counts: a
// hierarchical Entity's Media count rolls up its descendants' counts through the
// self-referential parent relation. The hierarchy is three levels —
// root → mid → leaf — each linked to its own distinct Media; the generic count
// must sum the subtree, deduplicate Media shared across levels, and stay flat
// (own-Media only) for a leaf. Domain-neutral on purpose: the kind is the test's
// "bundle", the parent edge a plugin-named relation.
func TestDepthAwareMediaCount(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)
	const lib = LibraryID("library-local")
	const parentRel = "parent-bundle"

	bundle := func(id EntityID, parent EntityID) {
		e := widgetEntity(id, lib)
		e.Kind = "bundle"
		if err := st.UpsertEntity(ctx, e); err != nil {
			t.Fatal(err)
		}
		if parent != "" {
			if err := st.UpsertEntityRelation(ctx, EntityRelation{
				FromEntityID: id, Name: parentRel, ToEntityID: parent, Cardinality: "one",
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	importMedia := func(slug string) MediaID {
		m, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
			LibraryID:          lib,
			Path:               "/media/" + slug + ".mp4",
			Title:              slug,
			Container:          "mp4",
			Codec:              "h264",
			ContentFingerprint: "sha256:" + slug,
		})
		if err != nil {
			t.Fatal(err)
		}
		return m.ID
	}
	link := func(entity EntityID, media MediaID) {
		if err := st.UpsertEntityRelation(ctx, EntityRelation{
			FromEntityID: entity, Name: "linked", ToMediaID: media,
		}); err != nil {
			t.Fatal(err)
		}
	}

	bundle("root", "")
	bundle("mid", "root")
	bundle("leaf", "mid")
	rootMedia := importMedia("root-media")
	midMedia := importMedia("mid-media")
	leafMedia := importMedia("leaf-media")
	shared := importMedia("shared-media")
	link("root", rootMedia)
	link("mid", midMedia)
	link("leaf", leafMedia)
	// shared sits on both leaf and root — it must be counted once at the root.
	link("leaf", shared)
	link("root", shared)

	filter := LibraryFilter{AllLibraries: true}

	// Leaf: flat — its own two Media (leaf-media + shared), no descendants.
	if got, err := st.DepthAwareMediaCount(ctx, "leaf", parentRel, filter); err != nil {
		t.Fatal(err)
	} else if got != 2 {
		t.Fatalf("leaf depth-aware count = %d, want 2", got)
	}
	// Mid: own midMedia + leaf's {leafMedia, shared} = 3 distinct.
	if got, err := st.DepthAwareMediaCount(ctx, "mid", parentRel, filter); err != nil {
		t.Fatal(err)
	} else if got != 3 {
		t.Fatalf("mid depth-aware count = %d, want 3", got)
	}
	// Root: {rootMedia, shared} + mid's midMedia + leaf's {leafMedia, shared}
	// = {root, mid, leaf, shared} = 4 distinct (shared dedup'd).
	if got, err := st.DepthAwareMediaCount(ctx, "root", parentRel, filter); err != nil {
		t.Fatal(err)
	} else if got != 4 {
		t.Fatalf("root depth-aware count = %d, want 4", got)
	}
	// An empty parent relation degrades to the flat own-count (no edges climbed).
	if got, err := st.DepthAwareMediaCount(ctx, "root", "", filter); err != nil {
		t.Fatal(err)
	} else if got != 2 {
		t.Fatalf("root flat count = %d, want 2 (rootMedia + shared)", got)
	}
}

// TestDepthAwareMediaCountRespectsReveal pins that the rollup never counts Media
// in a Library the filter hides, and that a hidden context Entity errors like a
// missing one (the Reveal contract). A child in the restricted Library carries
// Media that must be invisible to an unrevealed caller.
func TestDepthAwareMediaCountRespectsReveal(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)
	const parentRel = "parent-bundle"

	root := widgetEntity("rev-root", "library-local")
	root.Kind = "bundle"
	if err := st.UpsertEntity(ctx, root); err != nil {
		t.Fatal(err)
	}
	hiddenChild := widgetEntity("rev-child", "library-archive")
	hiddenChild.Kind = "bundle"
	if err := st.UpsertEntity(ctx, hiddenChild); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertEntityRelation(ctx, EntityRelation{
		FromEntityID: "rev-child", Name: parentRel, ToEntityID: "rev-root", Cardinality: "one",
	}); err != nil {
		t.Fatal(err)
	}
	rootMedia, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
		LibraryID: "library-local", Path: "/media/rev-root.mp4", Title: "rev-root",
		Container: "mp4", Codec: "h264", ContentFingerprint: "sha256:rev-root",
	})
	if err != nil {
		t.Fatal(err)
	}
	hiddenMedia, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
		LibraryID: "library-archive", Path: "/media/rev-hidden.mp4", Title: "rev-hidden",
		Container: "mp4", Codec: "h264", ContentFingerprint: "sha256:rev-hidden",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertEntityRelation(ctx, EntityRelation{
		FromEntityID: "rev-root", Name: "linked", ToMediaID: rootMedia.ID,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertEntityRelation(ctx, EntityRelation{
		FromEntityID: "rev-child", Name: "linked", ToMediaID: hiddenMedia.ID,
	}); err != nil {
		t.Fatal(err)
	}

	// Unrevealed: the restricted child and its Media are invisible — only the
	// root's own Media counts (the descendant is dropped from the subtree).
	if got, err := st.DepthAwareMediaCount(ctx, "rev-root", parentRel, LibraryFilter{AllLibraries: true}); err != nil {
		t.Fatal(err)
	} else if got != 1 {
		t.Fatalf("unrevealed root count = %d, want 1", got)
	}
	// Revealed: the descendant and its Media join the rollup.
	if got, err := st.DepthAwareMediaCount(ctx, "rev-root", parentRel, LibraryFilter{Revealed: true, AllLibraries: true}); err != nil {
		t.Fatal(err)
	} else if got != 2 {
		t.Fatalf("revealed root count = %d, want 2", got)
	}
	// A hidden context Entity is indistinguishable from a missing one.
	if _, err := st.DepthAwareMediaCount(ctx, "rev-child", parentRel, LibraryFilter{AllLibraries: true}); err == nil {
		t.Fatal("expected hidden context entity to error like a missing one")
	}
}

// Concurrent credit reads must not hold two catalog reader connections each:
// with more readers than the pool allows, a nested library read inside the
// relation cursor waits forever for a connection (CORE-1143).
func TestEntitiesForMediaConcurrentReadsDoNotExhaustThePool(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	for i := range 4 {
		id := EntityID(fmt.Sprintf("entity-concurrent-%d", i))
		if err := st.UpsertEntity(ctx, widgetEntity(id, "library-local")); err != nil {
			t.Fatal(err)
		}
		if err := st.UpsertEntityRelation(ctx, EntityRelation{FromEntityID: id, Name: "linked", ToMediaID: "media-alpha"}); err != nil {
			t.Fatal(err)
		}
	}

	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	errs := make(chan error, 32)
	for range 32 {
		wg.Go(func() {
			related, err := st.EntitiesForMedia(ctx, "media-alpha", "linked", LibraryFilter{AllLibraries: true})
			if err == nil && len(related) != 4 {
				err = fmt.Errorf("related = %d, want 4", len(related))
			}
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent EntitiesForMedia: %v", err)
		}
	}
}

// CORE-0701: re-identification prunes only unlocked scraper-written links it
// did not write again; kept links, preserved relations, operator, local and
// locked rows and other Media stay.
func TestPruneWrittenMediaRelationsKeepsNonScraperAndKeptRows(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	gadget := widgetEntity("entity-gadget", "library-local")
	gadget.Kind = "gadget"
	for _, entity := range []Entity{
		widgetEntity("entity-kept", "library-local"), widgetEntity("entity-stale", "library-local"),
		widgetEntity("entity-operator", "library-local"), widgetEntity("entity-local", "library-local"),
		widgetEntity("entity-locked", "library-local"), gadget,
	} {
		if err := st.UpsertEntity(ctx, entity); err != nil {
			t.Fatal(err)
		}
	}
	for _, relation := range []EntityRelation{
		{FromEntityID: "entity-kept", Name: "cast", ToMediaID: "media-alpha", Writer: "scraper:demo/b"},
		{FromEntityID: "entity-stale", Name: "cast", ToMediaID: "media-alpha", Writer: "scraper:demo/a"},
		{FromEntityID: "entity-operator", Name: "cast", ToMediaID: "media-alpha"},
		{FromEntityID: "entity-local", Name: "cast", ToMediaID: "media-alpha", Writer: LocalRelationWriter},
		{FromEntityID: "entity-locked", Name: "cast", ToMediaID: "media-alpha", Writer: "scraper:demo/a"},
		{FromEntityID: "entity-gadget", Name: "made-by", ToMediaID: "media-alpha", Writer: "scraper:demo/a"},
		{FromEntityID: "entity-stale", Name: "cast", ToMediaID: "media-archive", Writer: "scraper:demo/a"},
	} {
		if err := st.UpsertEntityRelation(ctx, relation); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.catalogW.ExecContext(ctx,
		"UPDATE entity_relation SET operator_locked_at_ms = 1 WHERE from_entity_id = 'entity-locked'"); err != nil {
		t.Fatal(err)
	}
	keep := []MediaRelationLink{{FromEntityID: "entity-kept", Name: "cast"}}
	preserve := []WrittenRelation{{Kind: "gadget", Name: "made-by"}}
	if err := st.PruneWrittenMediaRelations(ctx, "media-alpha", "scraper:", keep, preserve); err != nil {
		t.Fatal(err)
	}
	sources := func(media MediaID, name string) string {
		t.Helper()
		related, err := st.EntitiesForMedia(ctx, media, name, LibraryFilter{AllLibraries: true, Revealed: true})
		if err != nil {
			t.Fatal(err)
		}
		ids := make([]string, 0, len(related))
		for _, item := range related {
			ids = append(ids, string(item.Entity.ID))
		}
		slices.Sort(ids)
		return strings.Join(ids, ",")
	}
	if got, want := sources("media-alpha", "cast"), "entity-kept,entity-local,entity-locked,entity-operator"; got != want {
		t.Fatalf("media-alpha cast = %q, want %q", got, want)
	}
	if got := sources("media-alpha", "made-by"); got != "entity-gadget" {
		t.Fatalf("preserved made-by = %q, want entity-gadget", got)
	}
	if got := sources("media-archive", "cast"); got != "entity-stale" {
		t.Fatalf("other media cast = %q, want entity-stale", got)
	}
}

func TestSourceItemsEntityMediaQuerySearchesTitleNotesAndTranscript(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	if _, err := st.catalogW.ExecContext(ctx, `UPDATE library SET plugin_id = 'fixture' WHERE id = 'library-local'`); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceMediaFieldSearchPolicies(ctx, []MediaFieldSearchPolicy{{
		PluginID: "fixture", Field: "transcript", Type: EntityFieldText, Searchable: true,
	}}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []EntityID{"entity-show", "entity-other"} {
		if err := st.UpsertEntity(ctx, widgetEntity(id, "library-local")); err != nil {
			t.Fatal(err)
		}
	}
	add := func(entity EntityID, path, title, notes, transcript string) MediaID {
		t.Helper()
		media, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
			LibraryID: "library-local", Path: path, Title: title,
			Container: "mp4", Codec: "h264", ContentFingerprint: "sha256:" + path,
		})
		if err != nil {
			t.Fatal(err)
		}
		if notes != "" {
			if _, err := st.catalogW.ExecContext(ctx, `UPDATE media SET summary = ? WHERE id = ?`, notes, media.ID); err != nil {
				t.Fatal(err)
			}
		}
		if transcript != "" {
			if err := st.SetMediaFields(ctx, media.ID, []MediaField{{Name: "transcript", Type: EntityFieldText, Text: transcript}}); err != nil {
				t.Fatal(err)
			}
		}
		if err := st.UpsertEntityRelation(ctx, EntityRelation{FromEntityID: entity, Name: "linked", ToMediaID: media.ID}); err != nil {
			t.Fatal(err)
		}
		return media.ID
	}
	byTitle := add("entity-show", "/m/one.mp4", "Volcano Basics", "", "")
	byNotes := add("entity-show", "/m/two.mp4", "Episode Two", "Guest talks volcano chemistry", "")
	byTranscript := add("entity-show", "/m/three.mp4", "Episode Three", "", "and then the volcano erupted overnight")
	add("entity-show", "/m/four.mp4", "Unrelated", "", "nothing here")
	add("entity-other", "/m/five.mp4", "Volcano Elsewhere", "", "volcano")

	filter := LibraryFilter{AllLibraries: true}
	got := mustSourceItems(t, st, filter, SourceQuery{Kind: "entity-media", EntityID: "entity-show", Query: "volcano"})
	ids := map[MediaID]bool{}
	for _, item := range got {
		ids[item.ID] = true
	}
	if len(got) != 3 || !ids[byTitle] || !ids[byNotes] || !ids[byTranscript] {
		t.Fatalf("search = %#v, want title, notes and transcript matches only within the show", got)
	}

	// A transcript-only match: the title and notes do not contain the phrase.
	only := mustSourceItems(t, st, filter, SourceQuery{Kind: "entity-media", EntityID: "entity-show", Query: "erupted overnight"})
	if len(only) != 1 || only[0].ID != byTranscript {
		t.Fatalf("transcript-only search = %#v, want %s", only, byTranscript)
	}

	// Paging applies to the filtered list.
	page := mustSourceItems(t, st, filter, SourceQuery{Kind: "entity-media", EntityID: "entity-show", Query: "volcano", Limit: 2, Offset: 2})
	if len(page) != 1 {
		t.Fatalf("page = %#v, want the third match", page)
	}

	// A hidden or missing Entity errors like the unfiltered read.
	if _, err := st.SourceItems(ctx, filter, SourceQuery{Kind: "entity-media", EntityID: "missing", Query: "volcano"}); err == nil {
		t.Fatal("missing entity search succeeded")
	}
}

// CORE-3168: an automated replace or a derived one-cardinality write leaves
// the rows a local sidecar owns (LocalRelationWriter) in place.
func TestAutomatedRelationWritesKeepLocalSidecarRows(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	for _, id := range []EntityID{"entity-local", "entity-auto"} {
		if err := st.UpsertEntity(ctx, widgetEntity(id, "library-local")); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"cast", "member-of"} {
		if err := st.UpsertEntityRelation(ctx, EntityRelation{
			FromEntityID: "entity-local", Name: name, ToMediaID: "media-alpha", Writer: LocalRelationWriter,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.ReplaceMediaRelations(ctx, "media-alpha", []EntityRelation{
		{FromEntityID: "entity-auto", Name: "cast", ToMediaID: "media-alpha"},
	}); err != nil {
		t.Fatalf("ReplaceMediaRelations: %v", err)
	}
	if err := st.UpsertHydratedEntityRelation(ctx, EntityRelation{
		FromEntityID: "entity-auto", Name: "member-of", ToMediaID: "media-alpha", Cardinality: "one",
	}); err != nil {
		t.Fatalf("UpsertHydratedEntityRelation: %v", err)
	}
	for _, name := range []string{"cast", "member-of"} {
		related, err := st.EntitiesForMedia(ctx, "media-alpha", name, LibraryFilter{AllLibraries: true})
		if err != nil {
			t.Fatal(err)
		}
		kept := false
		for _, item := range related {
			kept = kept || item.Entity.ID == "entity-local"
		}
		if !kept {
			t.Errorf("%s rows = %#v, want the local sidecar row kept", name, related)
		}
	}
}

// CORE-3180: 1970-01-01 is a real date, not the store's "no value".
func TestEntityDateFieldHoldsTheEpoch(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	epoch := time.Unix(0, 0).UTC()
	entity := widgetEntity("entity-epoch", "library-local")
	entity.Fields = []EntityField{{Name: "born", Type: EntityFieldDate, Date: epoch}}
	for i := 0; i < 2; i++ {
		if err := st.UpsertEntity(context.Background(), entity); err != nil {
			t.Fatalf("upsert %d: %v", i, err)
		}
		got, err := st.Entity(context.Background(), "entity-epoch", LibraryFilter{AllLibraries: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Fields) != 1 || !got.Fields[0].Date.Equal(epoch) {
			t.Fatalf("read %d: fields = %#v, want the epoch", i, got.Fields)
		}
		// Re-upserting what was read back must succeed unchanged.
		entity.Fields = got.Fields
	}
}
