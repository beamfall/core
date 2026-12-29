package graph

import (
	"testing"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
)

// TestLibraryItemsDateFieldSortNeedsADeclaredSortableDateField covers
// CORE-2984: "field:<name>" on a plugin's Sortable date Media field becomes a
// date-field sort with a histogram; a Sensitive or unsortable date field is
// refused, and dateBucket and seek are checked before any read.
func TestLibraryItemsDateFieldSortNeedsADeclaredSortableDateField(t *testing.T) {
	t.Parallel()
	bundle := plugin.Bundle{MediaFields: []plugin.FieldSpec{
		{Name: "capture-date", Type: "date", Sortable: true},
		{Name: "birthday", Type: "date", Sortable: true, Sensitive: true},
		{Name: "imported", Type: "date"},
		{Name: "artist", Type: "text", Sortable: true},
	}}
	parse := func(vars map[string]any) (store.LibraryBrowseQuery, error) {
		vars["libraryID"] = "lib"
		req := request{Variables: vars}
		query, err := libraryItemsQuery(auth.Scope{}, req)
		if err != nil {
			return query, err
		}
		return query, libraryItemsFieldQuery(req, &query)
	}
	for sort, want := range map[string]string{
		"field:capture-date": store.LibraryBrowseSortFieldDate,
		"field:artist":       store.LibraryBrowseSortField,
		"field:birthday":     "",
		"field:imported":     "",
	} {
		query, err := parse(map[string]any{"sort": sort})
		if err != nil {
			t.Fatalf("sort %q: %v", sort, err)
		}
		err = libraryBrowseMediaFields(bundle, &query)
		switch {
		case want == "" && err == nil:
			t.Errorf("sort %q accepted; want a client error", sort)
		case want != "" && (err != nil || query.Sort != want):
			t.Errorf("sort %q = %q, %v; want %q", sort, query.Sort, err, want)
		}
	}
	if _, err := parse(map[string]any{"sort": store.LibraryBrowseSortFieldDate}); err == nil {
		t.Error("the bare store date sort parsed; it is reached only through field:<name>")
	}
	query, err := parse(map[string]any{"sort": "field:capture-date", "dateBucket": "year", "seek": "2019-06", "direction": "desc"})
	if err != nil {
		t.Fatal(err)
	}
	if query.DateBucket != "year" || query.Seek != "2019-06" || !query.Descending {
		t.Errorf("parsed %+v", query)
	}
	for _, bad := range []map[string]any{{"dateBucket": "week"}, {"seek": "June 2019"}, {"seek": "2019-13"}} {
		if _, err := parse(bad); err == nil {
			t.Errorf("%v parsed; want a client error", bad)
		}
	}
}

func TestEmptyLibraryItemsAnswersAnEmptyHistogram(t *testing.T) {
	t.Parallel()
	if got := emptyLibraryItems(); got.Dates == nil || len(got.Dates) != 0 || got.Offset != 0 {
		t.Errorf("empty dates = %#v, offset %d", got.Dates, got.Offset)
	}
}
