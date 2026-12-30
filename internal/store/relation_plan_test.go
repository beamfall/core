package store

import (
	"strings"
	"testing"
)

// TestRelationWritesSeekTheirRows keeps the per-Media delete and the per-row
// renumbering on an index: each runs once per file or per moved row, so a scan
// of either table makes a large library quadratic.
func TestRelationWritesSeekTheirRows(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	for _, statement := range []struct {
		name, query, index string
		args               []any
	}{
		{"delete written", deleteWrittenMediaRelationSQL, "entity_relation_to_media_idx", []any{"media", "member", "writer", "widget"}},
		{"renumber entity target", renumberEntityRelationSQL, "entity_relation_entity_uq", []any{1, "source", "member", "target"}},
		{"renumber media target", renumberMediaRelationSQL, "entity_relation_media_uq", []any{1, "source", "member", "target"}},
	} {
		t.Run(statement.name, func(t *testing.T) {
			rows, err := st.catalogR.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+statement.query, statement.args...)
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
			got := strings.Join(plan, "\n")
			if strings.Contains(got, "SCAN") || !strings.Contains(got, "SEARCH entity_relation USING INDEX "+statement.index) {
				t.Fatalf("query plan:\n%s\nwant a search on %s and no scan", got, statement.index)
			}
		})
	}
}
