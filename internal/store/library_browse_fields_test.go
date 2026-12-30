package store

import (
	"context"
	"slices"
	"testing"
)

// TestLibraryBrowseSortsByDeclaredMediaFields covers CORE-3812: a "fields"
// sort orders by each named text Media field in turn, ignoring case, then by
// title; a blank value trails its key in both directions, items with no value
// at all trail by title, and letters index the first key's valued items.
func TestLibraryBrowseSortsByDeclaredMediaFields(t *testing.T) {
	t.Parallel()
	st := openDemo(t)
	ctx := context.Background()
	tx, err := st.catalogW.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	disc := map[MediaID][3]string{
		"media-demo-bunny":      {"SC", "SC8125", "01"},
		"media-demo-steel":      {"sc", "sc8125", "03"},
		"media-demo-sintel":     {"SC", "SC8125", ""},
		"media-demo-caminandes": {"Chartbuster", "CB5", "02"},
		"media-demo-spring":     {"", "ZZ1", "01"},
	}
	for id, values := range disc {
		var fields []MediaField
		for i, name := range []string{"brand", "disc-id", "track"} {
			if values[i] != "" {
				fields = append(fields, MediaField{Name: name, Type: EntityFieldText, Text: values[i]})
			}
		}
		if err := insertMediaFields(ctx, tx, id, fields); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	ids := func(result LibraryBrowseResult) []MediaID {
		out := make([]MediaID, len(result.Items))
		for i, item := range result.Items {
			out[i] = item.ID
		}
		return out
	}
	keys := []string{"brand", "disc-id", "track"}
	rest := ids(mustLibraryBrowse(t, st, LibraryBrowseQuery{Limit: 200}))
	rest = slices.DeleteFunc(rest, func(id MediaID) bool { _, ok := disc[id]; return ok })

	asc := mustLibraryBrowse(t, st, LibraryBrowseQuery{Sort: LibraryBrowseSortFields, SortFields: keys, Limit: 200})
	wantHead := []MediaID{"media-demo-caminandes", "media-demo-bunny", "media-demo-steel", "media-demo-sintel", "media-demo-spring"}
	if got := ids(asc)[:5]; !slices.Equal(got, wantHead) {
		t.Fatalf("ascending head = %v, want %v", got, wantHead)
	}
	if got := ids(asc)[5:]; !slices.Equal(got, rest) {
		t.Fatalf("items without values = %v, want title order %v", got, rest)
	}
	wantLetters := []LibraryBrowseLetter{{Letter: "C", Offset: 0, Count: 1}, {Letter: "S", Offset: 1, Count: 3}}
	if !slices.Equal(asc.Letters, wantLetters) {
		t.Fatalf("letters = %v, want %v", asc.Letters, wantLetters)
	}

	desc := mustLibraryBrowse(t, st, LibraryBrowseQuery{Sort: LibraryBrowseSortFields, SortFields: keys, Descending: true, Limit: 200})
	wantHead = []MediaID{"media-demo-steel", "media-demo-bunny", "media-demo-sintel", "media-demo-caminandes", "media-demo-spring"}
	if got := ids(desc)[:5]; !slices.Equal(got, wantHead) {
		t.Fatalf("descending head = %v, want %v", got, wantHead)
	}
	if got := ids(desc)[5:]; !slices.Equal(got, rest) {
		t.Fatalf("descending items without values = %v, want title order %v", got, rest)
	}
	if !ValidLibraryBrowseSort(LibraryBrowseSortFields) {
		t.Fatal("the fields sort is not a valid library browse sort")
	}
}
