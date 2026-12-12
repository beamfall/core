package store

import (
	"context"
	"reflect"
	"slices"
	"testing"
)

// foldedIDs lists the fixture Media among items, sorted; the development
// seed's own Media are left out.
func (f editionRailFixture) foldedIDs(items []SourceItem) []MediaID {
	var ids []MediaID
	for _, item := range items {
		for _, id := range f.ids {
			if item.ID == id {
				ids = append(ids, id)
			}
		}
	}
	slices.Sort(ids)
	return ids
}

func sortedMediaIDs(ids ...MediaID) []MediaID {
	slices.Sort(ids)
	return ids
}

// One card per edition group on Library browse, the all-items Source and a
// person page, chosen as the rails choose it; Mute applies after (CORE-2475).
func TestEditionFoldDiscoverySurfaces(t *testing.T) {
	for _, encrypted := range []bool{false, true} {
		name := "catalog"
		if encrypted {
			name = "encrypted"
		}
		t.Run(name, func(t *testing.T) {
			f := newEditionRailFixture(t, encrypted)
			ctx := context.Background()
			filter := LibraryFilter{AllLibraries: true}
			parent, other, context := f.ids["Z parent"], f.ids["C other"], f.ids["context"]
			browse := func(filter LibraryFilter, query LibraryBrowseQuery, dateSQL bool) []MediaID {
				t.Helper()
				query.LibraryID = "library-local"
				result, err := f.st.libraryBrowse(ctx, filter, query, dateSQL)
				if err != nil {
					t.Fatal(err)
				}
				if result.Total != len(result.Items) {
					t.Fatalf("total %d, items %d", result.Total, len(result.Items))
				}
				return f.foldedIDs(result.Items)
			}
			want := sortedMediaIDs(parent, other, context)
			for _, query := range []LibraryBrowseQuery{{}, {Sort: LibraryBrowseSortFieldDate, SortField: "capture-date"}} {
				for _, dateSQL := range []bool{false, true} {
					if got := browse(filter, query, dateSQL); !reflect.DeepEqual(got, want) {
						t.Fatalf("browse %+v dateSQL=%v = %v, want %v", query, dateSQL, got, want)
					}
				}
			}
			// Filters and search run before the fold: a group whose only
			// match is an edition still shows, as that edition or as the
			// representative among the cuts that match.
			edition, sibling := f.ids["A edition"], f.ids["B sibling"]
			tx, err := f.db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := insertMediaFields(ctx, tx, edition, []MediaField{{Name: "cut", Type: EntityFieldText, Text: "director"}}); err != nil {
				_ = tx.Rollback()
				t.Fatal(err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			for _, tc := range []struct {
				query LibraryBrowseQuery
				want  []MediaID
			}{
				{LibraryBrowseQuery{Text: "A edition"}, []MediaID{edition}},
				{LibraryBrowseQuery{Text: "sibling"}, []MediaID{sibling}},
				{LibraryBrowseQuery{Text: "i"}, []MediaID{min(edition, sibling)}},
				{LibraryBrowseQuery{FieldFilters: map[string]string{"cut": "director"}}, []MediaID{edition}},
			} {
				for _, dateSQL := range []bool{false, true} {
					if got := browse(filter, tc.query, dateSQL); !reflect.DeepEqual(got, tc.want) {
						t.Fatalf("browse %+v dateSQL=%v = %v, want %v", tc.query, dateSQL, got, tc.want)
					}
				}
			}
			if !encrypted {
				items, err := f.st.SourceItems(ctx, filter, SourceQuery{Kind: "all-items", LibraryID: "library-local", FieldFilters: map[string]any{"cut": "director"}})
				if err != nil {
					t.Fatal(err)
				}
				if got := f.foldedIDs(items); !reflect.DeepEqual(got, []MediaID{edition}) {
					t.Fatalf("filtered all-items = %v, want %v", got, []MediaID{edition})
				}
			}

			if !encrypted {
				items, err := f.st.SourceItems(ctx, filter, SourceQuery{Kind: "all-items", LibraryID: "library-local"})
				if err != nil {
					t.Fatal(err)
				}
				if got := f.foldedIDs(items); !reflect.DeepEqual(got, want) {
					t.Fatalf("all-items = %v, want %v", got, want)
				}
			}
			page, err := f.st.MediaForEntityPage(ctx, "person", filter)
			if err != nil {
				t.Fatal(err)
			}
			if got := f.foldedIDs(page); !reflect.DeepEqual(got, sortedMediaIDs(parent, other)) {
				t.Fatalf("person page = %v", got)
			}
			if got := f.foldedIDs(mustMediaForEntity(t, f.st, filter)); len(got) != 4 {
				t.Fatalf("playback list folded: %v", got)
			}

			// A muted representative hides its group; no other cut surfaces.
			if err := f.st.SetMute(ctx, "profile-fold", MuteKindMedia, string(parent), false, true); err != nil {
				t.Fatal(err)
			}
			if got := browse(filter, LibraryBrowseQuery{ProfileID: "profile-fold"}, true); !reflect.DeepEqual(got, sortedMediaIDs(other, context)) {
				t.Fatalf("muted representative browse = %v", got)
			}

			// A hidden parent hands the group to its lowest visible edition.
			if _, err := f.db.ExecContext(ctx, `UPDATE media_field_text SET value = 'high' WHERE media_id = ? AND field = 'certification'`, parent); err != nil {
				t.Fatal(err)
			}
			rated := LibraryFilter{AllLibraries: true, Certification: []CertificationConstraint{{PluginID: "reels", Allowed: []string{"low"}}}}
			fallback := min(f.ids["A edition"], f.ids["B sibling"])
			if got := browse(rated, LibraryBrowseQuery{}, false); !reflect.DeepEqual(got, sortedMediaIDs(fallback, other, context)) {
				t.Fatalf("hidden parent browse = %v", got)
			}
			if !encrypted {
				items, err := f.st.SourceItems(ctx, rated, SourceQuery{Kind: "all-items", LibraryID: "library-local"})
				if err != nil {
					t.Fatal(err)
				}
				if got := f.foldedIDs(items); !reflect.DeepEqual(got, sortedMediaIDs(fallback, other, context)) {
					t.Fatalf("hidden parent all-items = %v", got)
				}
			}
		})
	}
}

func mustMediaForEntity(t *testing.T, st *Store, filter LibraryFilter) []SourceItem {
	t.Helper()
	items, err := st.MediaForEntity(context.Background(), "person", filter)
	if err != nil {
		t.Fatal(err)
	}
	return items
}
