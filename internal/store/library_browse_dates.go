package store

import (
	"context"
	"database/sql"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Library browse date buckets: the calendar unit a date-field sort groups its
// histogram by (CORE-2984). Dates are bucketed on the UTC calendar, the same
// calendar On this day reads, so a bucket never splits by the server's zone.
const (
	LibraryBrowseDateYear  = "year"
	LibraryBrowseDateMonth = "month"
	LibraryBrowseDateDay   = "day"
)

// libraryBrowseDateKey matches a bucket key: "2019", "2019-06" or "2019-06-12".
var libraryBrowseDateKey = regexp.MustCompile(`^[0-9]{4}(-(0[1-9]|1[0-2])(-(0[1-9]|[12][0-9]|3[01]))?)?$`)

// LibraryBrowseDate is one bucket of a date-field browse's histogram: the
// calendar key, the offset of its first item in the filtered, sorted set and
// how many items it holds. Buckets come in browse order and never repeat,
// since the order is by the same date.
type LibraryBrowseDate struct {
	Key    string
	Offset int
	Count  int
}

// ValidLibraryBrowseDateBucket reports whether bucket is a known unit ("" is month).
func ValidLibraryBrowseDateBucket(bucket string) bool {
	switch bucket {
	case "", LibraryBrowseDateYear, LibraryBrowseDateMonth, LibraryBrowseDateDay:
		return true
	}
	return false
}

// ValidLibraryBrowseDateKey reports whether key is a year, month or day key.
func ValidLibraryBrowseDateKey(key string) bool {
	return libraryBrowseDateKey.MatchString(key)
}

// libraryBrowseDateBucketKey is the UTC calendar key of an instant.
func libraryBrowseDateBucketKey(ms int64, bucket string) string {
	at := time.UnixMilli(ms).UTC()
	switch bucket {
	case LibraryBrowseDateYear:
		return at.Format("2006")
	case LibraryBrowseDateDay:
		return at.Format("2006-01-02")
	}
	return at.Format("2006-01")
}

// libraryBrowseDateField attaches the date Media field value a date-field sort
// orders by. It reads nothing for any other sort.
func libraryBrowseDateField(ctx context.Context, reader *sql.DB, visible []LibraryID, query LibraryBrowseQuery, candidates []libraryBrowseCandidate) error {
	if query.Sort != LibraryBrowseSortFieldDate || query.SortField == "" {
		return nil
	}
	at := make(map[MediaID]int, len(candidates))
	for i, c := range candidates {
		at[c.item.ID] = i
	}
	return libraryBrowseFieldRows(ctx, reader, "media_field_date", "value_ms", query.SortField, visible, func(rows *sql.Rows) error {
		var id MediaID
		var value int64
		if err := rows.Scan(&id, &value); err != nil {
			return err
		}
		if i, ok := at[id]; ok {
			candidates[i].fieldMS, candidates[i].fieldDated = value, true
		}
		return nil
	})
}

// sortLibraryBrowseFieldDate orders candidates by their date field value,
// then by title in the same direction. Items without a date sort last in both
// directions, by title.
func sortLibraryBrowseFieldDate(candidates []libraryBrowseCandidate, descending bool, byTitle func(a, b libraryBrowseCandidate) int) {
	slices.SortFunc(candidates, func(a, b libraryBrowseCandidate) int {
		switch {
		case !a.fieldDated && !b.fieldDated:
			return byTitle(a, b)
		case !a.fieldDated:
			return 1
		case !b.fieldDated:
			return -1
		}
		cmp := 0
		switch {
		case a.fieldMS < b.fieldMS:
			cmp = -1
		case a.fieldMS > b.fieldMS:
			cmp = 1
		default:
			cmp = byTitle(a, b)
		}
		if descending {
			return -cmp
		}
		return cmp
	})
}

// libraryBrowseDates lists the histogram of candidates, which must already be
// in date-field order with undated items last. Undated items open no bucket.
func libraryBrowseDates(candidates []libraryBrowseCandidate, bucket string) []LibraryBrowseDate {
	dates := []LibraryBrowseDate{}
	for offset, c := range candidates {
		if !c.fieldDated {
			break
		}
		key := libraryBrowseDateBucketKey(c.fieldMS, bucket)
		if n := len(dates); n > 0 && dates[n-1].Key == key {
			dates[n-1].Count++
			continue
		}
		dates = append(dates, LibraryBrowseDate{Key: key, Offset: offset, Count: 1})
	}
	return dates
}

// libraryBrowseSeek is the offset a seek to key opens at: the first bucket
// the key names or contains (a "2019" seek opens at that year's first month),
// else the next bucket in browse order, else the last bucket. ok is false when
// the histogram is empty.
func libraryBrowseSeek(dates []LibraryBrowseDate, key string, descending bool) (int, bool) {
	if len(dates) == 0 {
		return 0, false
	}
	for _, d := range dates {
		if strings.HasPrefix(d.Key, key) || strings.HasPrefix(key, d.Key) {
			return d.Offset, true
		}
	}
	for _, d := range dates {
		if (!descending && d.Key > key) || (descending && d.Key < key) {
			return d.Offset, true
		}
	}
	return dates[len(dates)-1].Offset, true
}
