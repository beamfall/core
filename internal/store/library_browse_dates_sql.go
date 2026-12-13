package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
)

// libraryBrowseDayMS is one UTC calendar day in milliseconds. A day never
// straddles a month or year, so the date histogram groups by day in SQL and
// merges days into the requested bucket here.
const libraryBrowseDayMS = int64(86_400_000)

// libraryBrowseDaySQL is the UTC day number of d.value_ms, floored for
// instants before 1970.
const libraryBrowseDaySQL = `(d.value_ms - (((d.value_ms % 86400000) + 86400000) % 86400000)) / 86400000`

// libraryBrowseQueryer is the read surface the SQL date browse runs on.
type libraryBrowseQueryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// libraryBrowseDay is one UTC day of a date-field browse: the day number, the
// offset of its first item in browse order and how many items it holds.
type libraryBrowseDay struct {
	day    int64
	offset int
	count  int
}

// libraryBrowseDatesSQLEligible reports whether a browse is a plain date-field
// browse the SQL path answers: no filter that reads keys outside the catalog
// row, no text field facets and no photo stacking. Anything else stays on the Go path.
func libraryBrowseDatesSQLEligible(query LibraryBrowseQuery) bool {
	return query.Sort == LibraryBrowseSortFieldDate && query.SortField != "" &&
		query.Text == "" && len(query.EntityFilters) == 0 && query.Watch == "" &&
		query.YearFrom == 0 && query.YearTo == 0 && query.Quality == "" && len(query.Qualities) == 0 && len(query.YearRanges) == 0 && query.MinRating == 0 &&
		len(query.FieldFilters) == 0 && len(query.FacetFields) == 0 && !query.PhotoStacks
}

// libraryBrowseDatesSQLLocked answers a plain date-field browse (CORE-2984)
// without loading the Library into Go: the histogram comes from grouped reads
// of the date index, the total and facets from grouped scans of the visible
// Media (libraryBrowseReads), and the page from the media_field_date (field, value_ms,
// media_id) index starting at the day the page opens in. Results are the Go
// path's exactly; ties on one instant are ordered by the same title-then-id
// comparator over the tied rows only. ok is false when the browse needs the
// Go path: an ineligible query, a hidden or sealed Library, a Profile with
// any Mute, a date within a day of the int64 range, where the day
// arithmetic would overflow, or a plane holding edition-of relations, which
// the Go path folds. Like the Go path, its reads are separate
// statements, not one snapshot. The caller holds s.mu.
func (s *Store) libraryBrowseDatesSQLLocked(ctx context.Context, filter LibraryFilter, query LibraryBrowseQuery, limit, offset int) (LibraryBrowseResult, bool, error) {
	if !libraryBrowseDatesSQLEligible(query) {
		return LibraryBrowseResult{}, false, nil
	}
	set, err := s.libraryVisibleScopeLocked(ctx, filter)
	if err != nil || len(set.visible) == 0 {
		return LibraryBrowseResult{}, false, err
	}
	if query.ProfileID != "" {
		mutes, err := s.mutedTargetsLocked(ctx, query.ProfileID)
		if err != nil || len(mutes) > 0 {
			return LibraryBrowseResult{}, false, err
		}
	}
	// The Go path folds edition groups (CORE-2475); a plane with editions
	// browses there.
	if editions, err := planeHasEditions(ctx, set.reader); err != nil || editions {
		return LibraryBrowseResult{}, false, err
	}
	var low, high, firstRow, lastRow sql.NullInt64
	if err := set.reader.QueryRowContext(ctx, `
		SELECT (SELECT MIN(value_ms) FROM media_field_date WHERE field = ?),
		       (SELECT MAX(value_ms) FROM media_field_date WHERE field = ?),
		       (SELECT MIN(rowid) FROM media), (SELECT MAX(rowid) FROM media)`,
		query.SortField, query.SortField).Scan(&low, &high, &firstRow, &lastRow); err != nil {
		return LibraryBrowseResult{}, false, err
	}
	if low.Valid && (low.Int64 < math.MinInt64+libraryBrowseDayMS || high.Int64 > math.MaxInt64-libraryBrowseDayMS) {
		return LibraryBrowseResult{}, false, nil
	}

	var reads libraryBrowseReads
	for i, kind := range query.FacetEntityKinds {
		reads.entities = append(reads.entities, LibraryBrowseEntityFacet{})
		reads.add(func() (err error) {
			reads.entities[i], err = libraryBrowseEntityTitlesSQL(ctx, set.reader, kind, set, query.FacetMembers)
			return err
		})
	}
	if low.Valid {
		reads.addDays(ctx, set, query.SortField, libraryBrowseDayOf(low.Int64), libraryBrowseDayOf(high.Int64))
	}
	if firstRow.Valid {
		reads.addFacets(ctx, set, firstRow.Int64, lastRow.Int64)
	}
	if err := reads.run(); err != nil {
		return LibraryBrowseResult{}, false, err
	}
	days := reads.browseDays(query.Descending)
	dated := 0
	for _, d := range days {
		dated += d.count
	}
	facets, total := reads.browseFacets()

	result := LibraryBrowseResult{Items: []SourceItem{}, Letters: []LibraryBrowseLetter{}, Dates: []LibraryBrowseDate{}, Facets: facets, Total: total}
	for i, kind := range query.FacetEntityKinds {
		if total == 0 {
			// The Go path skips the read when nothing is shown.
			reads.entities[i] = LibraryBrowseEntityFacet{Kind: kind, Titles: []string{}, Counts: []int{}}
		}
		result.Facets.Entities = append(result.Facets.Entities, reads.entities[i])
	}
	result.Facets.Fields = []LibraryBrowseFieldFacet{}

	for _, d := range days {
		key := libraryBrowseDateBucketKey(d.day*libraryBrowseDayMS, query.DateBucket)
		if n := len(result.Dates); n > 0 && result.Dates[n-1].Key == key {
			result.Dates[n-1].Count += d.count
			continue
		}
		result.Dates = append(result.Dates, LibraryBrowseDate{Key: key, Offset: d.offset, Count: d.count})
	}
	if query.Seek != "" {
		if at, ok := libraryBrowseSeek(result.Dates, query.Seek, query.Descending); ok {
			offset = at
		}
	}
	result.Offset = offset

	if offset < total {
		page, err := s.libraryBrowseDatePageSQL(ctx, set.reader, set, query, days, dated, offset, min(offset+limit, total))
		if err != nil {
			return LibraryBrowseResult{}, false, err
		}
		result.Items = make([]SourceItem, len(page))
		for i, c := range page {
			result.Items[i] = c.item
		}
	}
	if err := s.annotateLibraryItemsLocked(ctx, set.reader, filter, query.ProfileID, result.Items); err != nil {
		return LibraryBrowseResult{}, false, err
	}
	return result, true, nil
}

// libraryBrowseReadWorkers matches the reader pool (openSQLiteReaderWithPragmas):
// the histogram and facet scans are cut into libraryBrowseReadChunks chunks
// each, and that many workers take the next read until none is left, so a
// Library whose dates bunch into a few years still spreads across them.
const (
	libraryBrowseReadWorkers = 4
	libraryBrowseReadChunks  = 8
)

// libraryBrowseReads is the whole-visible-set reads of one SQL date browse,
// run side by side on the reader pool: the entity facets, the histogram in
// day-range chunks and the decade, quality and total scan in rowid chunks.
type libraryBrowseReads struct {
	reads    []func() error
	entities []LibraryBrowseEntityFacet
	days     [][]libraryBrowseDay
	facets   []libraryBrowseFacetCounts
}

// libraryBrowseFacetCounts is one chunk of the facet scan.
type libraryBrowseFacetCounts struct {
	total   int
	decades map[int]bool
	tiers   map[string]bool
}

func (r *libraryBrowseReads) add(read func() error) { r.reads = append(r.reads, read) }

// addDays adds the histogram reads over the days [firstDay, lastDay]. Each
// reads the date index in range and joins each row to its Media by key;
// CROSS JOIN keeps that order, since led by the Media table the planner pays
// two lookups per row and runs about twice as long.
func (r *libraryBrowseReads) addDays(ctx context.Context, set libraryVisibleSet, field string, firstDay, lastDay int64) {
	where, whereArgs := libraryVisibleMediaClause("+m.library_id", set.visible, set.certify)
	// #nosec G202 -- interpolated fragments are internally generated placeholders and closed filter SQL.
	statement := `
		SELECT ` + libraryBrowseDaySQL + `, COUNT(*)
		FROM media_field_date d CROSS JOIN media m ON m.id = d.media_id
		WHERE d.field = ? AND d.value_ms BETWEEN ? AND ? AND ` + where + `
		GROUP BY 1`
	chunks := libraryBrowseChunks(firstDay, lastDay)
	r.days = make([][]libraryBrowseDay, len(chunks))
	for i, c := range chunks {
		args := append([]any{field, c[0] * libraryBrowseDayMS, (c[1]+1)*libraryBrowseDayMS - 1}, whereArgs...)
		r.add(func() (err error) {
			r.days[i], err = libraryBrowseDayCounts(ctx, set.reader, statement, args)
			return err
		})
	}
}

// addFacets adds the facet scan over the media rowids [firstRow, lastRow].
func (r *libraryBrowseReads) addFacets(ctx context.Context, set libraryVisibleSet, firstRow, lastRow int64) {
	where, whereArgs := libraryVisibleMediaClause("+m.library_id", set.visible, set.certify)
	// #nosec G202 -- interpolated fragments are internally generated placeholders and closed filter SQL.
	statement := `
		SELECT COALESCE(m.year, 0), m.video_height, COUNT(*)
		FROM media m
		WHERE m.rowid BETWEEN ? AND ? AND ` + where + `
		GROUP BY 1, 2`
	chunks := libraryBrowseChunks(firstRow, lastRow)
	r.facets = make([]libraryBrowseFacetCounts, len(chunks))
	for i, c := range chunks {
		args := append([]any{c[0], c[1]}, whereArgs...)
		r.add(func() (err error) {
			r.facets[i], err = libraryBrowseFacetChunk(ctx, set.reader, statement, args)
			return err
		})
	}
}

// run runs the reads on up to libraryBrowseReadWorkers goroutines.
func (r *libraryBrowseReads) run() error {
	errs := make([]error, len(r.reads))
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(libraryBrowseReadWorkers, len(r.reads)) {
		wg.Go(func() {
			for i := int(next.Add(1) - 1); i < len(r.reads); i = int(next.Add(1) - 1) {
				errs[i] = r.reads[i]()
			}
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}

// browseDays is the histogram in browse order, with each day's offset.
func (r *libraryBrowseReads) browseDays(descending bool) []libraryBrowseDay {
	days := slices.Concat(r.days...)
	slices.SortFunc(days, func(a, b libraryBrowseDay) int {
		if descending {
			return cmp.Compare(b.day, a.day)
		}
		return cmp.Compare(a.day, b.day)
	})
	at := 0
	for i := range days {
		days[i].offset = at
		at += days[i].count
	}
	return days
}

// browseFacets merges the facet chunks into the browse facets and the total.
func (r *libraryBrowseReads) browseFacets() (LibraryBrowseFacets, int) {
	decades := map[int]bool{}
	tiers := map[string]bool{}
	total := 0
	for _, chunk := range r.facets {
		total += chunk.total
		maps.Copy(decades, chunk.decades)
		maps.Copy(tiers, chunk.tiers)
	}
	return libraryBrowseFacetsOf(decades, tiers), total
}

// libraryBrowseChunks cuts the inclusive range [first, last] into at most
// libraryBrowseReadChunks inclusive ranges. A range too wide for int64, which
// day numbers and assigned rowids never are, stays whole.
func libraryBrowseChunks(first, last int64) [][2]int64 {
	width := last - first
	if width < 0 || width == math.MaxInt64 {
		return [][2]int64{{first, last}}
	}
	span := width/libraryBrowseReadChunks + 1
	chunks := [][2]int64{}
	for at := first; ; at += span {
		if last-at < span {
			return append(chunks, [2]int64{at, last})
		}
		chunks = append(chunks, [2]int64{at, at + span - 1})
	}
}

// libraryBrowseDayOf is the UTC day number of ms, as libraryBrowseDaySQL
// computes it.
func libraryBrowseDayOf(ms int64) int64 {
	day := ms / libraryBrowseDayMS
	if ms%libraryBrowseDayMS < 0 {
		day--
	}
	return day
}

// libraryBrowseDayCounts reads one chunk of the histogram.
func libraryBrowseDayCounts(ctx context.Context, q libraryBrowseQueryer, statement string, args []any) ([]libraryBrowseDay, error) {
	rows, err := q.QueryContext(ctx, statement, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	days := []libraryBrowseDay{}
	for rows.Next() {
		var d libraryBrowseDay
		if err := rows.Scan(&d.day, &d.count); err != nil {
			return nil, err
		}
		days = append(days, d)
	}
	return days, rows.Err()
}

// libraryBrowseFacetChunk reads one chunk of the facet scan: the visible
// Media counted, and their decades and quality tiers as libraryBrowseFacets
// derives them from the candidates.
func libraryBrowseFacetChunk(ctx context.Context, q libraryBrowseQueryer, statement string, args []any) (libraryBrowseFacetCounts, error) {
	counts := libraryBrowseFacetCounts{decades: map[int]bool{}, tiers: map[string]bool{}}
	rows, err := q.QueryContext(ctx, statement, args...)
	if err != nil {
		return counts, err
	}
	defer rows.Close()
	for rows.Next() {
		var year, height, count int
		if err := rows.Scan(&year, &height, &count); err != nil {
			return counts, err
		}
		counts.total += count
		if year > 0 {
			counts.decades[year/10*10] = true
		}
		if height > 0 {
			counts.tiers[QualityTierForHeight(height)] = true
		}
	}
	return counts, rows.Err()
}

// libraryBrowseEntityTitlesSQL is libraryBrowseEntityTitles over the whole
// visible set, which on the SQL path is the candidate set: the visibility
// clause stands in for the candidate IDs.
func libraryBrowseEntityTitlesSQL(ctx context.Context, q libraryBrowseQueryer, kind string, set libraryVisibleSet, includeMembers bool) (LibraryBrowseEntityFacet, error) {
	facet := LibraryBrowseEntityFacet{Kind: kind, Titles: []string{}, Counts: []int{}}
	libraries, libraryArgs := libraryIDPlaceholders(set.visible)
	where, whereArgs := libraryVisibleMediaClause("+m.library_id", set.visible, set.certify)
	args := append(append([]any{kind}, libraryArgs...), whereArgs...)
	// #nosec G202 -- fixed joins, generated placeholders and closed filter SQL.
	rows, err := q.QueryContext(ctx, `
		SELECT e.title, r.to_media_id
		FROM entity e JOIN entity_relation r ON r.from_entity_id = e.id
		JOIN media m ON m.id = r.to_media_id
		WHERE e.kind = ? AND e.library_id IN (`+libraries+`)
		  AND e.trashed_at_ms IS NULL AND r.to_media_id IS NOT NULL
		  AND `+where+`
	`, args...)
	if err != nil {
		return facet, err
	}
	defer rows.Close()
	return collectLibraryBrowseEntityFacet(facet, rows, nil, includeMembers)
}

// libraryBrowseDatePageSQL reads the items at browse positions [from, to).
// Dated positions are read from the date index starting at the boundary of
// the day holding from, through every row tied with the last one read, and
// ordered by the Go path's comparator; undated positions follow, by title.
func (s *Store) libraryBrowseDatePageSQL(ctx context.Context, q libraryBrowseQueryer, set libraryVisibleSet, query LibraryBrowseQuery, days []libraryBrowseDay, dated, from, to int) ([]libraryBrowseCandidate, error) {
	page := []libraryBrowseCandidate{}
	if from < dated {
		k := sort.Search(len(days), func(i int) bool { return days[i].offset+days[i].count > from }) // #nosec G602 -- sort.Search keeps i in range
		skip, want := from-days[k].offset, min(to, dated)-from
		boundary, op, order := days[k].day*libraryBrowseDayMS, ">=", "ASC"
		if query.Descending {
			boundary, op, order = (days[k].day+1)*libraryBrowseDayMS, "<", "DESC"
		}
		rows, err := libraryBrowseDatedRowsSQL(ctx, q, set, query.SortField, "d.value_ms "+op+" ?", boundary, "ORDER BY d.value_ms "+order+" LIMIT ?", skip+want)
		if err != nil {
			return nil, err
		}
		if n := len(rows); n > 0 {
			// The rows tied with the last one read may run past the limit:
			// read them all so the tie order is complete.
			last := rows[n-1].fieldMS
			rows = slices.DeleteFunc(rows, func(c libraryBrowseCandidate) bool { return c.fieldMS == last })
			tied, err := libraryBrowseDatedRowsSQL(ctx, q, set, query.SortField, "d.value_ms = ?", last, "", nil)
			if err != nil {
				return nil, err
			}
			rows = append(rows, tied...)
		}
		if err := s.libraryBrowseSortTitlesSQL(ctx, q, set, rows); err != nil {
			return nil, err
		}
		sortLibraryBrowseFieldDate(rows, query.Descending, libraryBrowseByTitle(rows))
		page = append(page, rows[min(skip, len(rows)):min(skip+want, len(rows))]...)
	}
	if to > dated {
		undated, err := libraryBrowseUndatedRowsSQL(ctx, q, set, query.SortField)
		if err != nil {
			return nil, err
		}
		if err := s.libraryBrowseSortTitlesSQL(ctx, q, set, undated); err != nil {
			return nil, err
		}
		slices.SortFunc(undated, libraryBrowseByTitle(undated))
		start := max(from-dated, 0)
		page = append(page, undated[min(start, len(undated)):min(to-dated, len(undated))]...)
	}
	return page, nil
}

// libraryBrowseDatedRowsSQL reads visible dated Media by the date index,
// bounded by valueClause and then tail (an order and limit, or "").
func libraryBrowseDatedRowsSQL(ctx context.Context, q libraryBrowseQueryer, set libraryVisibleSet, field, valueClause string, value int64, tail string, limit any) ([]libraryBrowseCandidate, error) {
	// CROSS JOIN and +m.library_id keep the planner on the date index, in
	// date order.
	where, whereArgs := libraryVisibleMediaClause("+m.library_id", set.visible, set.certify)
	args := append(append([]any{field, value}, whereArgs...), limit)
	if limit == nil {
		args = args[:len(args)-1]
	}
	// #nosec G202 -- interpolated fragments are closed internal SQL and generated placeholders.
	rows, err := q.QueryContext(ctx, `
		SELECT m.id, m.title, m.library_id, m.duration_seconds, d.value_ms
		FROM media_field_date d CROSS JOIN media m ON m.id = d.media_id
		WHERE d.field = ? AND `+valueClause+` AND `+where+`
		`+tail, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	candidates := []libraryBrowseCandidate{}
	for rows.Next() {
		var c libraryBrowseCandidate
		if err := rows.Scan(&c.item.ID, &c.item.Title, &c.item.LibraryID, &c.duration, &c.fieldMS); err != nil {
			return nil, err
		}
		c.item.Kind = "media"
		c.item.Summary = mediaDurationSummary(c.duration)
		c.fieldDated = true
		candidates = append(candidates, c)
	}
	return candidates, rows.Err()
}

// libraryBrowseUndatedRowsSQL reads the visible Media without the date field.
func libraryBrowseUndatedRowsSQL(ctx context.Context, q libraryBrowseQueryer, set libraryVisibleSet, field string) ([]libraryBrowseCandidate, error) {
	where, args := libraryVisibleMediaClause("m.library_id", set.visible, set.certify)
	args = append(args, field)
	// #nosec G202 -- interpolated fragments are internally generated placeholders and closed filter SQL.
	rows, err := q.QueryContext(ctx, `
		SELECT m.id, m.title, m.library_id, m.duration_seconds
		FROM media m
		WHERE `+where+`
		  AND NOT EXISTS (SELECT 1 FROM media_field_date d WHERE d.media_id = m.id AND d.field = ?)
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	candidates := []libraryBrowseCandidate{}
	for rows.Next() {
		var c libraryBrowseCandidate
		if err := rows.Scan(&c.item.ID, &c.item.Title, &c.item.LibraryID, &c.duration); err != nil {
			return nil, err
		}
		c.item.Kind = "media"
		c.item.Summary = mediaDurationSummary(c.duration)
		candidates = append(candidates, c)
	}
	return candidates, rows.Err()
}

// libraryBrowseSortTitlesSQL attaches the sort titles of candidates. Sort
// titles live on the catalog plane only, as libraryVisibleSetLocked reads them.
func (s *Store) libraryBrowseSortTitlesSQL(ctx context.Context, q libraryBrowseQueryer, set libraryVisibleSet, candidates []libraryBrowseCandidate) error {
	if set.reader != s.catalogR || len(candidates) == 0 {
		return nil
	}
	ids := make([]MediaID, len(candidates))
	at := make(map[MediaID]int, len(candidates))
	for i, c := range candidates {
		ids[i], at[c.item.ID] = c.item.ID, i
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	rows, err := q.QueryContext(ctx, `
		SELECT s.media_id, s.sort_title FROM media_sort_title s
		WHERE s.media_id IN (SELECT value FROM json_each(?))`, string(encoded))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id MediaID
		var sortTitle string
		if err := rows.Scan(&id, &sortTitle); err != nil {
			return err
		}
		if i, ok := at[id]; ok {
			candidates[i].sortTitle = sortTitle
		}
	}
	return rows.Err()
}
