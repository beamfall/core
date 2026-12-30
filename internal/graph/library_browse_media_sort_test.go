package graph

import (
	"slices"
	"testing"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
)

// TestLibraryItemsMediaSortNeedsADeclaredSort covers CORE-3812:
// "field:<name>" naming one of the plugin's declared Media sorts becomes a
// "fields" sort over its keys in order; an undeclared sort, a sort whose key
// is no longer a Sortable text field, or the bare store sort is refused.
func TestLibraryItemsMediaSortNeedsADeclaredSort(t *testing.T) {
	t.Parallel()
	bundle := plugin.Bundle{
		MediaFields: []plugin.FieldSpec{
			{Name: "brand", Type: "text", Sortable: true},
			{Name: "disc-id", Type: "text", Sortable: true, Searchable: true},
			{Name: "track", Type: "text", Sortable: true},
			{Name: "genre", Type: "text", Filterable: true},
		},
		MediaSorts: []plugin.MediaSortSpec{
			{Name: "disc", Label: plugin.LocaleString{"en": "Disc order"}, Fields: []string{"brand", "disc-id", "track"}},
			{Name: "broken", Label: plugin.LocaleString{"en": "Broken"}, Fields: []string{"brand", "genre"}},
		},
	}
	parse := func(sort string) (store.LibraryBrowseQuery, error) {
		return libraryItemsQuery(auth.Scope{}, request{Variables: map[string]any{"libraryID": "lib", "sort": sort}})
	}
	if _, err := parse(store.LibraryBrowseSortFields); err == nil {
		t.Error("the bare store fields sort parsed; it is reached only through field:<name>")
	}
	query, err := parse("field:disc")
	if err != nil {
		t.Fatal(err)
	}
	if err := libraryBrowseMediaFields(bundle, &query); err != nil {
		t.Fatalf("declared media sort refused: %v", err)
	}
	if query.Sort != store.LibraryBrowseSortFields || query.SortField != "" || !slices.Equal(query.SortFields, []string{"brand", "disc-id", "track"}) {
		t.Fatalf("declared media sort parsed to %q %q %v", query.Sort, query.SortField, query.SortFields)
	}
	query.SortFields[0] = "mutated"
	if bundle.MediaSorts[0].Fields[0] != "brand" {
		t.Fatal("the query shares the bundle's sort keys")
	}
	for _, sort := range []string{"field:broken", "field:ghost"} {
		query, err := parse(sort)
		if err != nil {
			t.Fatal(err)
		}
		if err := libraryBrowseMediaFields(bundle, &query); err == nil {
			t.Errorf("sort %q accepted; want a client error", sort)
		}
	}
	plain := store.LibraryBrowseQuery{Sort: store.LibraryBrowseSortField, SortField: "disc"}
	if err := libraryBrowseMediaFields(plugin.Bundle{}, &plain); err == nil {
		t.Error("a plugin-less Library accepted a media sort")
	}
}
