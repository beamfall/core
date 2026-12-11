package store

import (
	"context"
	"fmt"
	"testing"
)

// BenchmarkLibraryBrowseDateHistogram100k measures the CORE-2984 budget: a
// date-field browse of a 100k-photo Library, histogram and first page, which
// should answer in under 150 ms on reference hardware. A seek to a month runs
// the same work and opens at that bucket's first item. Capture dates spread
// across 20 years, with every 50th photo undated.
func BenchmarkLibraryBrowseDateHistogram100k(b *testing.B) {
	const (
		count   = 100_000
		library = LibraryID("library-bench-photos")
		day     = int64(86_400_000)
	)
	ctx := context.Background()
	st, err := Open(ctx, b.TempDir(), Options{})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = st.Close() })
	tx, err := st.catalogW.BeginTx(ctx, nil)
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "INSERT INTO library(id, title, plugin_id, is_restricted) VALUES (?, 'Bench Photos', NULL, 0)", library); err != nil {
		b.Fatal(err)
	}
	if err := batchInsert(ctx, tx,
		"INSERT INTO media(id, library_id, title, duration_seconds, container, codec, media_class) VALUES ",
		7, count, func(i int) []any {
			return []any{fmt.Sprintf("media-photo-%06d", i), library, benchTitle(i), 0, "jpeg", "mjpeg", "image"}
		}); err != nil {
		b.Fatal(err)
	}
	// 20 years of days, visited in a scattered order so the date order is not
	// the insert order.
	dated := make([]int, 0, count)
	for i := range count {
		if i%50 != 0 {
			dated = append(dated, i)
		}
	}
	if err := batchInsert(ctx, tx,
		"INSERT INTO media_field_date(media_id, field, field_type, value_ms) VALUES ",
		4, len(dated), func(k int) []any {
			i := dated[k]
			return []any{fmt.Sprintf("media-photo-%06d", i), "capture-date", "date",
				benchTimeBaseMillis - int64((i*7919)%(20*365))*day - int64(i%86_400)*1000}
		}); err != nil {
		b.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
	filter := LibraryFilter{AllowedIDs: []LibraryID{library}}
	for _, tc := range []struct{ name, seek string }{{"first-page", ""}, {"seek-month", "2015-06"}} {
		b.Run(tc.name, func(b *testing.B) {
			query := LibraryBrowseQuery{
				LibraryID: library, Sort: LibraryBrowseSortFieldDate, SortField: "capture-date",
				Descending: true, Seek: tc.seek, Limit: 200,
			}
			var result LibraryBrowseResult
			for b.Loop() {
				result, err = st.LibraryBrowse(ctx, filter, query)
				if err != nil {
					b.Fatal(err)
				}
			}
			if len(result.Dates) == 0 || len(result.Items) == 0 {
				b.Fatalf("histogram %d buckets, page %d items", len(result.Dates), len(result.Items))
			}
			if tc.seek != "" {
				at := -1
				for _, d := range result.Dates {
					if d.Key == tc.seek {
						at = d.Offset
					}
				}
				if at < 0 || result.Offset != at {
					b.Fatalf("seek %s opened at %d, want bucket offset %d", tc.seek, result.Offset, at)
				}
			}
		})
	}
}
