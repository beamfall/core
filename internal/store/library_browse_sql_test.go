package store

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// TestLibraryBrowseSQLMatchesGoPath proves that the SQLite pushdown path in
// libraryBrowseSQLLocked produces byte-identical results to the Go reference
// path across every eligible sort key, direction, tie-break, filter, facet,
// letter rail, and page boundary.
func TestLibraryBrowseSQLMatchesGoPath(t *testing.T) {
	t.Parallel()
	const library = LibraryID("library-browse-sql")
	ctx := context.Background()
	st, err := Open(ctx, migratedDataDir(t), Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := st.catalogW.ExecContext(ctx, statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO library(id, title, plugin_id, is_restricted) VALUES (?, 'SQL Browse', NULL, 0), ('library-browse-other', 'Other', NULL, 0)`, library)
	for n, title := range []string{"Comedy", "Drama", "Sci-Fi", "Trashed"} {
		var trashed any
		if title == "Trashed" {
			trashed = int64(1)
		}
		exec(`INSERT INTO entity(id, library_id, kind, title, trashed_at_ms) VALUES (?, ?, 'category', ?, ?)`,
			fmt.Sprintf("entity-cat-%d", n), library, title, trashed)
	}
	titles := []string{"Alpha", "alpha", "2 Fast", "Beta", "~Tilde", "gamma", "Gamma", "delta", "Élan", "élan", "Жизнь", "жизнь"}
	artists := []string{"abba", "Abba", "Zed", "", "Charlie", "Ólafur", "ólafur"}
	brands := []string{"SC", "sc", "Chartbuster", ""}
	discs := []string{"SC8125", "CB5", "ZZ1", ""}
	for i := range 36 {
		id := MediaID(fmt.Sprintf("media-sql-%03d", (i*17)%36))
		lib := library
		if i%13 == 12 {
			lib = "library-browse-other"
		}
		var trashed any
		if i%19 == 7 {
			trashed = int64(1)
		}
		year := []any{nil, 1985, 1995, 2005, 2015, 2023}[i%6]
		height := []int{0, 480, 720, 1080, 2160}[i%5]
		exec(`INSERT INTO media(id, library_id, title, duration_seconds, container, codec, media_class, year, video_height, trashed_at_ms, extra)
			VALUES (?, ?, ?, ?, 'mp4', 'h264', 'video', ?, ?, ?, ?)`,
			id, lib, titles[i%len(titles)], (i%7)*120, year, height, trashed, boolInt(i%17 == 3))
		if i%4 == 0 {
			exec(`INSERT INTO media_sort_title(media_id, sort_title) VALUES (?, ?)`, id, titles[(i+3)%len(titles)])
		}
		if i%3 != 2 {
			exec(`INSERT INTO media_field_text(media_id, field, field_type, value) VALUES (?, 'artist', 'text', ?)`, id, artists[i%len(artists)])
		}
		if b := brands[i%len(brands)]; b != "" {
			exec(`INSERT INTO media_field_text(media_id, field, field_type, value) VALUES (?, 'brand', 'text', ?)`, id, b)
		}
		if d := discs[i%len(discs)]; d != "" {
			exec(`INSERT INTO media_field_text(media_id, field, field_type, value) VALUES (?, 'disc-id', 'text', ?)`, id, d)
		}
		if i%5 != 4 {
			exec(`INSERT INTO media_field_date(media_id, field, field_type, value_ms) VALUES (?, 'release-date', 'date', ?)`,
				id, int64(i-13)*86_400_000*120) // i == 13 is 1970-01-01, stored as 0
		}
		if i%2 == 0 {
			score := float64((i%9)+1) + 0.25
			votes := float64(10)
			if i%8 == 0 {
				votes = 0
			}
			exec(`INSERT INTO media_field_real(media_id, field, field_type, value) VALUES (?, 'audience-score', 'real', ?)`, id, score)
			exec(`INSERT INTO media_field_real(media_id, field, field_type, value) VALUES (?, 'audience-score-votes', 'real', ?)`, id, votes)
		}
		if i%3 != 1 {
			exec(`INSERT INTO entity_relation(from_entity_id, relation, to_media_id) VALUES (?, 'contains', ?)`, fmt.Sprintf("entity-cat-%d", i%4), id)
		}
	}

	filter := LibraryFilter{AllowedIDs: []LibraryID{library}}
	browse := func(q LibraryBrowseQuery, useSQL bool) LibraryBrowseResult {
		t.Helper()
		res, err := st.libraryBrowse(ctx, filter, q, useSQL)
		if err != nil {
			t.Fatal(err)
		}
		for _, facet := range res.Facets.Entities {
			for _, members := range facet.Members {
				slices.Sort(members)
			}
		}
		return res
	}

	sorts := []LibraryBrowseQuery{
		{LibraryID: library, Sort: ""},
		{LibraryID: library, Sort: LibraryBrowseSortTitle},
		{LibraryID: library, Sort: LibraryBrowseSortYear},
		{LibraryID: library, Sort: LibraryBrowseSortAdded},
		{LibraryID: library, Sort: LibraryBrowseSortDuration},
		{LibraryID: library, Sort: LibraryBrowseSortReleaseDate},
		{LibraryID: library, Sort: LibraryBrowseSortAudienceScore},
		{LibraryID: library, Sort: LibraryBrowseSortField, SortField: "artist"},
		{LibraryID: library, Sort: LibraryBrowseSortFields, SortFields: []string{"brand", "disc-id"}},
		{LibraryID: library, Sort: LibraryBrowseSortRandom, Seed: "seed-1"},
	}
	compared := 0
	check := func(q LibraryBrowseQuery) {
		t.Helper()
		want, got := browse(q, false), browse(q, true)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("query %+v:\n SQL %+v\n Go  %+v", q, got, want)
		}
		compared++
	}
	for _, base := range sorts {
		for _, desc := range []bool{false, true} {
			q := base
			q.Descending = desc
			q.FacetEntityKinds = []string{"category", "absent"}
			q.FacetMembers = true
			q.FacetFields = []string{"artist", "brand"}
			for _, limit := range []int{3, 10, 100} {
				for offset := 0; offset <= 40; offset += 7 {
					q.Limit, q.Offset = limit, offset
					check(q)
				}
			}
		}
	}
	// Combined filters.
	filterCases := []LibraryBrowseQuery{
		{LibraryID: library, YearFrom: 1990, YearTo: 2020},
		{LibraryID: library, Quality: QualityTierSD},
		{LibraryID: library, Qualities: []string{QualityTierUHD, QualityTierHD720}},
		{LibraryID: library, YearRanges: []LibraryBrowseYearRange{{From: 1980, To: 1999}, {From: 2020}}},
		{LibraryID: library, EntityFilters: []EntityFilter{{Kind: "category", Name: "Comedy"}}},
		{LibraryID: library, FieldFilters: map[string]string{"brand": "SC"}},
		{LibraryID: library, Sort: LibraryBrowseSortYear, Descending: true, Qualities: []string{QualityTierHD1080, QualityTierSD}, FieldFilters: map[string]string{"artist": "abba"}, Limit: 5, Offset: 1},
	}
	for _, q := range filterCases {
		check(q)
	}
	t.Logf("compared %d library browse queries", compared)
}

func TestLibraryBrowseUsesTitleIndexWhenNoSortTitles(t *testing.T) {
	t.Parallel()
	const library = LibraryID("library-idx-check")
	ctx := context.Background()
	st, err := Open(ctx, migratedDataDir(t), Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.catalogW.ExecContext(ctx, `INSERT INTO library(id, title, plugin_id, is_restricted) VALUES (?, 'Idx', NULL, 0)`, library); err != nil {
		t.Fatal(err)
	}
	for i := range 25 {
		if _, err := st.catalogW.ExecContext(ctx, `INSERT INTO media(id, library_id, title, duration_seconds, container, codec, media_class) VALUES (?, ?, ?, 10, 'mp4', 'h264', 'video')`,
			fmt.Sprintf("m-%02d", i), library, fmt.Sprintf("Title %02d", i)); err != nil {
			t.Fatal(err)
		}
	}
	filter := LibraryFilter{AllowedIDs: []LibraryID{library}}
	set, err := st.libraryVisibleScopeLocked(ctx, filter)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := buildLibraryBrowseSQLPlan(set, LibraryBrowseQuery{LibraryID: library}, false)
	if err != nil {
		t.Fatal(err)
	}
	args := append(plan.baseArgs(), plan.orderArgs...)
	args = append(args, 10, 0)
	// #nosec G202 -- test-only EXPLAIN QUERY PLAN over closed internal SQL.
	rows, err := st.catalogR.QueryContext(ctx, `EXPLAIN QUERY PLAN SELECT m.id, m.title, m.library_id, m.duration_seconds FROM `+plan.from+` WHERE `+plan.where+` ORDER BY `+plan.orderBy+` LIMIT ? OFFSET ?`, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var details []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		details = append(details, detail)
	}
	joined := strings.Join(details, " | ")
	if !strings.Contains(joined, "media_library_title_nocase_idx") {
		t.Fatalf("query plan %q did not use media_library_title_nocase_idx", joined)
	}
	if strings.Contains(joined, "USE TEMP B-TREE FOR ORDER BY") {
		t.Fatalf("query plan %q sorted with a temp B-tree instead of the index", joined)
	}
}

func TestRandomItemsSQLPagedAndDeterministic(t *testing.T) {
	t.Parallel()
	st := openDemo(t)
	ctx := context.Background()
	filter := LibraryFilter{AllowedIDs: []LibraryID{"library-demo-open"}}
	all, err := st.randomItemsSQL(ctx, filter, "home-seed", 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) < 5 {
		t.Fatalf("got %d random items, want >= 5", len(all))
	}
	page1, err := st.randomItemsSQL(ctx, filter, "home-seed", 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	page2, err := st.randomItemsSQL(ctx, filter, "home-seed", 2, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(page1) != 2 || len(page2) != 2 {
		t.Fatalf("pages = %d, %d; want 2, 2", len(page1), len(page2))
	}
	if page1[0].ID != all[0].ID || page1[1].ID != all[1].ID || page2[0].ID != all[2].ID || page2[1].ID != all[3].ID {
		t.Fatalf("paged random items %v + %v did not match full order %v", page1, page2, all[:4])
	}
	otherSeed, err := st.randomItemsSQL(ctx, filter, "other-seed", 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	if slices.EqualFunc(all, otherSeed, func(a, b SourceItem) bool { return a.ID == b.ID }) {
		t.Fatal("different seeds produced identical order")
	}
}
