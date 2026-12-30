package store

import (
	"context"
	"slices"
	"testing"
	"time"
)

// TestLibraryBrowseSortsAndBucketsByDateField covers CORE-2984: a date-field
// sort orders by a date Media field then title with undated items last in
// both directions, reports a UTC-calendar histogram of the dated items in
// browse order, and a seek opens the page at the bucket it names, the bucket
// holding it, or the next one in browse order.
func TestLibraryBrowseSortsAndBucketsByDateField(t *testing.T) {
	t.Parallel()
	st := openDemo(t)
	ctx := context.Background()
	tx, err := st.catalogW.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	// 23:30 on 31 May in UTC is 1 June in UTC+1: buckets follow UTC.
	for id, at := range map[MediaID]time.Time{
		"media-demo-steel":  time.Date(2019, 5, 31, 23, 30, 0, 0, time.UTC),
		"media-demo-bunny":  time.Date(2019, 6, 12, 8, 0, 0, 0, time.UTC),
		"media-demo-sintel": time.Date(2021, 1, 2, 9, 0, 0, 0, time.UTC),
	} {
		if err := insertMediaFields(ctx, tx, id, []MediaField{{Name: "capture-date", Type: EntityFieldDate, Date: at}}); err != nil {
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
	query := func(q LibraryBrowseQuery) LibraryBrowseResult {
		q.Sort, q.SortField = LibraryBrowseSortFieldDate, "capture-date"
		if q.Limit == 0 {
			q.Limit = 200
		}
		return mustLibraryBrowse(t, st, q)
	}

	asc := query(LibraryBrowseQuery{})
	if got := ids(asc)[:3]; !slices.Equal(got, []MediaID{"media-demo-steel", "media-demo-bunny", "media-demo-sintel"}) {
		t.Fatalf("ascending head = %v", got)
	}
	blanks := slices.DeleteFunc(ids(mustLibraryBrowse(t, st, LibraryBrowseQuery{Limit: 200})), func(id MediaID) bool {
		return id == "media-demo-bunny" || id == "media-demo-sintel" || id == "media-demo-steel"
	})
	if got := ids(asc)[3:]; !slices.Equal(got, blanks) {
		t.Fatalf("undated = %v, want title order %v", got, blanks)
	}
	if len(asc.Letters) != 0 {
		t.Fatalf("a date sort reported letters %v", asc.Letters)
	}
	want := []LibraryBrowseDate{{Key: "2019-05", Offset: 0, Count: 1}, {Key: "2019-06", Offset: 1, Count: 1}, {Key: "2021-01", Offset: 2, Count: 1}}
	if !slices.Equal(asc.Dates, want) {
		t.Fatalf("month dates = %v, want %v", asc.Dates, want)
	}
	years := query(LibraryBrowseQuery{DateBucket: LibraryBrowseDateYear})
	if want := []LibraryBrowseDate{{Key: "2019", Offset: 0, Count: 2}, {Key: "2021", Offset: 2, Count: 1}}; !slices.Equal(years.Dates, want) {
		t.Fatalf("year dates = %v, want %v", years.Dates, want)
	}
	days := query(LibraryBrowseQuery{DateBucket: LibraryBrowseDateDay})
	if days.Dates[0].Key != "2019-05-31" {
		t.Fatalf("day dates = %v; buckets must follow the UTC calendar", days.Dates)
	}

	desc := query(LibraryBrowseQuery{Descending: true})
	if got := ids(desc)[:3]; !slices.Equal(got, []MediaID{"media-demo-sintel", "media-demo-bunny", "media-demo-steel"}) {
		t.Fatalf("descending head = %v", got)
	}
	if got := ids(desc)[3:]; !slices.Equal(got, blanks) {
		t.Fatalf("descending undated = %v, want them last %v", got, blanks)
	}
	if want := []LibraryBrowseDate{{Key: "2021-01", Offset: 0, Count: 1}, {Key: "2019-06", Offset: 1, Count: 1}, {Key: "2019-05", Offset: 2, Count: 1}}; !slices.Equal(desc.Dates, want) {
		t.Fatalf("descending dates = %v, want %v", desc.Dates, want)
	}

	for _, tc := range []struct {
		seek       string
		descending bool
		offset     int
		first      MediaID
	}{
		{"2019-06", false, 1, "media-demo-bunny"},
		{"2019", false, 0, "media-demo-steel"},
		{"2019-06-12", false, 1, "media-demo-bunny"},
		{"2020-03", false, 2, "media-demo-sintel"},
		{"2020-03", true, 1, "media-demo-bunny"},
		{"2030", false, 2, "media-demo-sintel"},
	} {
		got := query(LibraryBrowseQuery{Seek: tc.seek, Descending: tc.descending, Offset: 40, Limit: 1})
		if got.Offset != tc.offset || len(got.Items) != 1 || got.Items[0].ID != tc.first {
			t.Errorf("seek %q desc=%v = offset %d %v, want %d %s", tc.seek, tc.descending, got.Offset, ids(got), tc.offset, tc.first)
		}
	}
	if got := query(LibraryBrowseQuery{Offset: 2, Limit: 1}); got.Offset != 2 {
		t.Errorf("offset without seek = %d, want 2", got.Offset)
	}
}

func TestLibraryBrowseDateKeysValidate(t *testing.T) {
	t.Parallel()
	for key, ok := range map[string]bool{"2019": true, "2019-06": true, "2019-06-12": true, "2019-13": false, "2019-6": false, "19": false, "2019-06-32": false, "": false} {
		if ValidLibraryBrowseDateKey(key) != ok {
			t.Errorf("ValidLibraryBrowseDateKey(%q) != %v", key, ok)
		}
	}
	for bucket, ok := range map[string]bool{"": true, "year": true, "month": true, "day": true, "week": false} {
		if ValidLibraryBrowseDateBucket(bucket) != ok {
			t.Errorf("ValidLibraryBrowseDateBucket(%q) != %v", bucket, ok)
		}
	}
}
