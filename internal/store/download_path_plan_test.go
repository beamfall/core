package store

import (
	"strings"
	"testing"
)

// TestDownloadPathLookupsSeekTheirEntry keeps the lookups that run for each
// imported file on the partial path index: any other plan reads the Library's
// Media or its feed entries for every file.
func TestDownloadPathLookupsSeekTheirEntry(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	for _, lookup := range []struct {
		name, query string
		args        []any
	}{
		{"bind an entry", subscriptionEntryMediaForPathSQL, []any{"/media/a.mp3", "library", "library"}},
		{"rebind duplicates", duplicateEntryDownloadsSQL, []any{"/media/a.mp3", "library", "library", "media"}},
	} {
		t.Run(lookup.name, func(t *testing.T) {
			rows, err := st.catalogR.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+lookup.query, lookup.args...)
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
			if len(plan) == 0 || !strings.Contains(plan[0], "subscription_entry_download_path_idx") {
				t.Fatalf("query plan:\n%s\nwant the path index first", strings.Join(plan, "\n"))
			}
		})
	}
}
