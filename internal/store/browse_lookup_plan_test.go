package store

import (
	"strings"
	"testing"
)

// TestBrowseLookupsReadTheSmallTableFirst keeps two reads that run while a
// person browses or searches from walking every Media or every relation.
func TestBrowseLookupsReadTheSmallTableFirst(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	for _, lookup := range []struct{ name, query, avoid string }{
		{"sort titles of a Library", librarySortTitlesSQL, "SCAN m"},
		{"Media related to an Entity", entityRelatedMediaSQL, "SCAN r"},
	} {
		t.Run(lookup.name, func(t *testing.T) {
			rows, err := st.catalogR.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+lookup.query, "id")
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var plan []string
			for rows.Next() {
				var id, parent, unused int
				var detail string
				if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
					t.Fatal(err)
				}
				plan = append(plan, detail)
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(plan, "\n"); got == "" || strings.Contains(got, lookup.avoid) {
				t.Fatalf("query plan:\n%s\nwant no %q", got, lookup.avoid)
			}
		})
	}
}
