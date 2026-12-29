package store

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"slices"
	"testing"
)

// TestLibraryBrowseDatesSQLMatchesGoPath covers CORE-2984: the SQL date-field
// browse returns exactly what the Go path returns, item for item, across
// instant ties that straddle page edges, title and sort-title tie breaks,
// pre-1970 dates, undated items, hidden Media (trashed, extras, missing files,
// another Library), every bucket size and direction, seeks and offsets past
// the dated items and past the end, and entity facets with members.
func TestLibraryBrowseDatesSQLMatchesGoPath(t *testing.T) {
	t.Parallel()
	const library = LibraryID("library-dates-sql")
	ctx := context.Background()
	st, err := Open(ctx, migratedDataDir(t), Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	const day = int64(86_400_000)
	// A few instants many items share, either side of 1970 and of a UTC
	// midnight, plus one per item.
	instants := []int64{-40 * 365 * day, -1, 0, day - 1, day, 600 * day, 600*day + 1, 9000*day + 3600_000}
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := st.catalogW.ExecContext(ctx, statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO library(id, title, plugin_id, is_restricted) VALUES (?, 'Dates', NULL, 0), ('library-dates-other', 'Other', NULL, 0)`, library)
	for n, title := range []string{"Paris", "Oslo", "Paris", "Lima", "Gone"} {
		var trashed any
		if title == "Gone" {
			trashed = int64(1)
		}
		exec(`INSERT INTO entity(id, library_id, kind, title, trashed_at_ms) VALUES (?, ?, 'location', ?, ?)`, fmt.Sprintf("entity-place-%d", n), library, title, trashed)
	}
	titles := []string{"Alpha", "alpha", "Beta", "gamma", "Gamma", "delta"}
	for i := range 90 {
		id := MediaID(fmt.Sprintf("media-dates-%03d", (i*37)%90))
		lib := library
		if i%23 == 22 {
			lib = "library-dates-other"
		}
		var trashed any
		if i%17 == 5 {
			trashed = int64(1)
		}
		exec(`INSERT INTO media(id, library_id, title, duration_seconds, container, codec, media_class, year, video_height, trashed_at_ms, extra)
			VALUES (?, ?, ?, ?, 'jpeg', 'mjpeg', 'image', ?, ?, ?, ?)`,
			id, lib, titles[i%len(titles)], i%4, []any{nil, 1968, 1999, 2004, 2024}[i%5], []int{0, 480, 720, 1080, 2160}[i%5*i%3%5], trashed, boolInt(i%19 == 7))
		if i%3 == 0 {
			exec(`INSERT INTO media_sort_title(media_id, sort_title) VALUES (?, ?)`, id, titles[(i+2)%len(titles)])
		}
		if i%11 == 3 {
			var missing any
			if i%2 == 1 {
				missing = int64(1)
			}
			exec(`INSERT INTO media_file(id, content_fingerprint, media_id, path, missing_at_ms) VALUES (?, ?, ?, ?, ?)`, "file-"+string(id), "fp-"+string(id), id, "/p/"+string(id), missing)
		}
		if i%7 != 6 {
			at := int64(i) * 41 * day / 3
			if i%2 == 0 {
				at = instants[i%len(instants)]
			}
			exec(`INSERT INTO media_field_date(media_id, field, field_type, value_ms) VALUES (?, 'capture-date', 'date', ?)`, id, at)
		}
		if i%4 != 1 {
			exec(`INSERT INTO entity_relation(from_entity_id, relation, to_media_id) VALUES (?, 'contains', ?)`, fmt.Sprintf("entity-place-%d", i%5), id)
		}
	}
	if err := st.SetMute(ctx, "profile-muting", MuteKindMedia, "media-dates-010", false, true); err != nil {
		t.Fatal(err)
	}

	filter := LibraryFilter{AllowedIDs: []LibraryID{library}}
	browse := func(q LibraryBrowseQuery, dateSQL bool) LibraryBrowseResult {
		t.Helper()
		result, err := st.libraryBrowse(ctx, filter, q, dateSQL)
		if err != nil {
			t.Fatal(err)
		}
		for _, facet := range result.Facets.Entities {
			for _, members := range facet.Members {
				slices.Sort(members)
			}
		}
		return result
	}
	base := LibraryBrowseQuery{LibraryID: library, Sort: LibraryBrowseSortFieldDate, SortField: "capture-date"}
	st.mu.RLock()
	_, ok, err := st.libraryBrowseDatesSQLLocked(ctx, filter, base, 50, 0)
	st.mu.RUnlock()
	if err != nil || !ok {
		t.Fatalf("a plain date browse took the SQL path = %v, %v; want true", ok, err)
	}
	full := browse(LibraryBrowseQuery{LibraryID: library, Sort: base.Sort, SortField: base.SortField, Limit: 200}, false)
	if full.Total < 50 || len(full.Dates) < 5 {
		t.Fatalf("fixture browses %d items in %d buckets; too small to compare", full.Total, len(full.Dates))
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
	for _, descending := range []bool{false, true} {
		for _, bucket := range []string{"", LibraryBrowseDateYear, LibraryBrowseDateMonth, LibraryBrowseDateDay} {
			q := base
			q.Descending, q.DateBucket = descending, bucket
			for _, limit := range []int{1, 7, 200} {
				for offset := 0; offset <= full.Total+limit; offset += max(1, limit/2) {
					q.Limit, q.Offset = limit, offset
					check(q)
				}
			}
			q.Limit, q.Offset = 5, 3
			for _, seek := range []string{"1930", "1960-01", "1969-12-31", "1970", "1970-01-02", "1971-08", "1995", "2099-01"} {
				q.Seek = seek
				check(q)
			}
		}
	}
	q := base
	q.Limit, q.FacetEntityKinds = 9, []string{"location", "artist"}
	check(q)
	q.FacetMembers = true
	check(q)
	q.ProfileID = "profile-muting"
	check(q)
	q.ProfileID = "profile-quiet"
	check(q)
	q.SortField = "no-such-field"
	check(q)
	q.LibraryID = "library-dates-missing"
	check(q)
	t.Logf("compared %d browses", compared)
}

// TestLibraryBrowseChunksCoverTheRange checks the read chunks tile the range
// exactly, without gaps, overlaps or more than libraryBrowseReadChunks parts.
func TestLibraryBrowseChunksCoverTheRange(t *testing.T) {
	t.Parallel()
	for _, r := range [][2]int64{{0, 0}, {-5, 5}, {1, 8}, {1, 9}, {-100, 7300}, {1, 100_003}, {math.MinInt64, math.MaxInt64}, {math.MinInt64 / 2, math.MaxInt64 / 2}} {
		chunks := libraryBrowseChunks(r[0], r[1])
		if len(chunks) == 0 || len(chunks) > libraryBrowseReadChunks || chunks[0][0] != r[0] || chunks[len(chunks)-1][1] != r[1] {
			t.Fatalf("chunks of %v = %v", r, chunks)
		}
		for i, c := range chunks {
			if c[0] > c[1] || (i > 0 && c[0] != chunks[i-1][1]+1) {
				t.Fatalf("chunks of %v = %v", r, chunks)
			}
		}
	}
}
