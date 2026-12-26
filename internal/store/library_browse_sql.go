package store

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
)

// libraryBrowseSQLEligible reports whether a non-date LibraryBrowse query can
// be answered on the SQLite pushdown path without loading the whole Library
// into Go memory. Queries needing events.db (Watch, MinRating, LastWatched,
// Rating, Plays), Unicode text-folding search, or PhotoStacks stay on the Go path.
func libraryBrowseSQLEligible(query LibraryBrowseQuery) bool {
	if query.Sort == LibraryBrowseSortFieldDate ||
		query.Sort == LibraryBrowseSortLastWatched ||
		query.Sort == LibraryBrowseSortRating ||
		query.Sort == LibraryBrowseSortPlays {
		return false
	}
	if query.Sort == LibraryBrowseSortField && query.SortField == "" {
		return false
	}
	if query.Sort == LibraryBrowseSortFields && len(query.SortFields) == 0 {
		return false
	}
	if len(strings.Fields(foldSearchText(query.Text))) > 0 {
		return false
	}
	if query.Watch != "" || query.MinRating > 0 || query.PhotoStacks {
		return false
	}
	return true
}

// libraryBrowseSQLLocked pushes filtering, facets, total count, jump-rail
// letters, sorting, and LIMIT/OFFSET pagination into SQLite so browsing a page
// does not load or sort the whole Library in Go memory. Results match the Go
// path in libraryBrowse. The caller holds s.mu.
func (s *Store) libraryBrowseSQLLocked(ctx context.Context, filter LibraryFilter, query LibraryBrowseQuery, limit, offset int) (LibraryBrowseResult, bool, error) {
	if !libraryBrowseSQLEligible(query) {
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
	if editions, err := planeHasEditions(ctx, set.reader); err != nil || editions {
		return LibraryBrowseResult{}, false, err
	}

	var firstRow, lastRow sql.NullInt64
	if err := set.reader.QueryRowContext(ctx, `SELECT MIN(rowid), MAX(rowid) FROM media`).Scan(&firstRow, &lastRow); err != nil {
		return LibraryBrowseResult{}, false, err
	}

	var reads libraryBrowseReads
	for i, kind := range query.FacetEntityKinds {
		reads.entities = append(reads.entities, LibraryBrowseEntityFacet{})
		reads.add(func() (err error) {
			reads.entities[i], err = libraryBrowseEntityTitlesSQL(ctx, set.reader, kind, set, query.FacetMembers)
			return err
		})
	}
	fieldFacets := make([]LibraryBrowseFieldFacet, len(query.FacetFields))
	for i, field := range query.FacetFields {
		reads.add(func() (err error) {
			fieldFacets[i], err = libraryBrowseFieldFacetSQL(ctx, set.reader, field, set)
			return err
		})
	}
	if firstRow.Valid {
		reads.addFacets(ctx, set, firstRow.Int64, lastRow.Int64)
	}
	if err := reads.run(); err != nil {
		return LibraryBrowseResult{}, false, err
	}
	facets, unfilteredTotal := reads.browseFacets()

	result := LibraryBrowseResult{
		Items:   []SourceItem{},
		Letters: []LibraryBrowseLetter{},
		Dates:   []LibraryBrowseDate{},
		Facets:  facets,
		Offset:  offset,
	}
	for i, kind := range query.FacetEntityKinds {
		if unfilteredTotal == 0 {
			reads.entities[i] = LibraryBrowseEntityFacet{Kind: kind, Titles: []string{}, Counts: []int{}}
		}
		result.Facets.Entities = append(result.Facets.Entities, reads.entities[i])
	}
	if unfilteredTotal == 0 {
		result.Facets.Fields = make([]LibraryBrowseFieldFacet, len(query.FacetFields))
		for i, field := range query.FacetFields {
			result.Facets.Fields[i] = LibraryBrowseFieldFacet{Field: field, Values: []string{}, Counts: []int{}}
		}
		return result, true, nil
	}
	result.Facets.Fields = fieldFacets

	hasSortTitles := false
	if set.reader == s.catalogR {
		var err error
		hasSortTitles, err = libraryHasSortTitlesSQL(ctx, set.reader, set.visible)
		if err != nil {
			return LibraryBrowseResult{}, false, err
		}
	}

	plan, err := buildLibraryBrowseSQLPlan(set, query, hasSortTitles)
	if err != nil {
		return LibraryBrowseResult{}, false, err
	}

	if plan.needLetters {
		total, letters, err := libraryBrowseLettersSQL(ctx, set.reader, plan)
		if err != nil {
			return LibraryBrowseResult{}, false, err
		}
		result.Total = total
		result.Letters = letters
	} else if !plan.hasFilters {
		result.Total = unfilteredTotal
	} else {
		total, err := libraryBrowseCountSQL(ctx, set.reader, plan)
		if err != nil {
			return LibraryBrowseResult{}, false, err
		}
		result.Total = total
	}

	if offset < result.Total {
		items, err := libraryBrowsePageSQL(ctx, set.reader, plan, limit, offset)
		if err != nil {
			return LibraryBrowseResult{}, false, err
		}
		result.Items = items
	}
	if err := s.annotateLibraryItemsLocked(ctx, set.reader, filter, query.ProfileID, result.Items); err != nil {
		return LibraryBrowseResult{}, false, err
	}
	return result, true, nil
}

// libraryHasSortTitlesSQL reads the few sort titles first. CROSS JOIN keeps that
// order: left to choose, SQLite reads every Media and looks up its sort title.
func libraryHasSortTitlesSQL(ctx context.Context, reader *sql.DB, visible []LibraryID) (bool, error) {
	args := make([]any, len(visible))
	for i, id := range visible {
		args[i] = id
	}
	var exists bool
	// #nosec G202 -- generated placeholders only.
	err := reader.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM media_sort_title st
			CROSS JOIN media m ON m.id = st.media_id
			WHERE m.library_id IN (`+sqlPlaceholders(len(visible))+`) AND st.sort_title <> ''
		)`, args...).Scan(&exists)
	return exists, err
}

func libraryBrowseFieldFacetSQL(ctx context.Context, q libraryBrowseQueryer, field string, set libraryVisibleSet) (LibraryBrowseFieldFacet, error) {
	where, whereArgs := libraryVisibleMediaClause("+m.library_id", set.visible, set.certify)
	args := append([]any{field}, whereArgs...)
	// #nosec G202 -- fixed joins, generated placeholders and closed filter SQL.
	rows, err := q.QueryContext(ctx, `
		SELECT f.value, COUNT(DISTINCT f.media_id)
		FROM media_field_text f
		JOIN media m ON m.id = f.media_id
		WHERE f.field = ? AND f.value <> '' AND `+where+`
		GROUP BY f.value
		ORDER BY 2 DESC, 1 ASC
	`, args...)
	if err != nil {
		return LibraryBrowseFieldFacet{}, err
	}
	defer rows.Close()
	values := []string{}
	counts := []int{}
	for rows.Next() {
		var value string
		var count int
		if err := rows.Scan(&value, &count); err != nil {
			return LibraryBrowseFieldFacet{}, err
		}
		if strings.TrimSpace(value) == "" {
			continue
		}
		values = append(values, value)
		counts = append(counts, count)
		if len(values) == maxLibraryBrowseFieldFacetValues {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return LibraryBrowseFieldFacet{}, err
	}
	return LibraryBrowseFieldFacet{Field: field, Values: values, Counts: counts}, nil
}

type libraryBrowseSQLPlan struct {
	from         string
	joinArgs     []any
	where        string
	whereArgs    []any
	titleExpr    string
	orderBy      string
	orderArgs    []any
	letterExpr   string
	needLetters  bool
	lettersBlank bool // true when letterExpr may be '' and blank items are excluded from Letters
	hasFilters   bool
}

func (p libraryBrowseSQLPlan) baseArgs() []any {
	args := make([]any, 0, len(p.joinArgs)+len(p.whereArgs))
	args = append(args, p.joinArgs...)
	args = append(args, p.whereArgs...)
	return args
}

func buildLibraryBrowseSQLPlan(set libraryVisibleSet, query LibraryBrowseQuery, hasSortTitles bool) (libraryBrowseSQLPlan, error) {
	var plan libraryBrowseSQLPlan
	where, whereArgs := libraryVisibleMediaClause("m.library_id", set.visible, set.certify)
	var whereBuf strings.Builder
	whereBuf.WriteString(where)
	args := append([]any(nil), whereArgs...)

	if query.YearFrom > 0 {
		plan.hasFilters = true
		whereBuf.WriteString(` AND COALESCE(m.year, 0) >= ?`)
		args = append(args, query.YearFrom)
	}
	if query.YearTo > 0 {
		plan.hasFilters = true
		whereBuf.WriteString(` AND COALESCE(m.year, 0) > 0 AND m.year <= ?`)
		args = append(args, query.YearTo)
	}
	if query.Quality != "" {
		plan.hasFilters = true
		whereBuf.WriteString(` AND `)
		whereBuf.WriteString(libraryBrowseQualitySQL("m.video_height", query.Quality))
	}
	if len(query.Qualities) > 0 {
		plan.hasFilters = true
		parts := make([]string, len(query.Qualities))
		for i, q := range query.Qualities {
			parts[i] = libraryBrowseQualitySQL("m.video_height", q)
		}
		whereBuf.WriteString(` AND (`)
		whereBuf.WriteString(strings.Join(parts, ` OR `))
		whereBuf.WriteString(`)`)
	}
	if len(query.YearRanges) > 0 {
		plan.hasFilters = true
		parts := make([]string, len(query.YearRanges))
		for i, r := range query.YearRanges {
			if r.To > 0 {
				parts[i] = `(COALESCE(m.year, 0) > 0 AND m.year >= ? AND m.year <= ?)`
				args = append(args, r.From, r.To)
			} else {
				parts[i] = `(COALESCE(m.year, 0) > 0 AND m.year >= ?)`
				args = append(args, r.From)
			}
		}
		whereBuf.WriteString(` AND (`)
		whereBuf.WriteString(strings.Join(parts, ` OR `))
		whereBuf.WriteString(`)`)
	}
	for i := range query.EntityFilters {
		plan.hasFilters = true
		entityClause, entityArgs := entityRelationFilterSQL(&query.EntityFilters[i], set.visible, true)
		whereBuf.WriteString(entityClause)
		args = append(args, entityArgs...)
	}
	if len(query.FieldFilters) > 0 {
		plan.hasFilters = true
		names := make([]string, 0, len(query.FieldFilters))
		for k := range query.FieldFilters {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, field := range names {
			whereBuf.WriteString(` AND EXISTS (SELECT 1 FROM media_field_text mf WHERE mf.media_id = m.id AND mf.field = ? AND mf.value = ?)`)
			args = append(args, field, query.FieldFilters[field])
		}
	}

	var fromBuf strings.Builder
	fromBuf.WriteString(`media m`)
	titleExpr := `m.title`
	if hasSortTitles {
		fromBuf.WriteString(` LEFT JOIN media_sort_title st ON st.media_id = m.id`)
		titleExpr = `COALESCE(NULLIF(st.sort_title, ''), m.title)`
	}

	dir := "ASC"
	if query.Descending {
		dir = "DESC"
	}

	switch query.Sort {
	case "", LibraryBrowseSortTitle:
		plan.needLetters = true
		plan.letterExpr = titleExpr
		plan.orderBy = titleExpr + ` COLLATE NOCASE ` + dir + `, m.id ` + dir
	case LibraryBrowseSortYear:
		plan.orderBy = numericBrowseOrderSQL(`COALESCE(m.year, 0)`, titleExpr, dir)
	case LibraryBrowseSortAdded:
		plan.orderBy = numericBrowseOrderSQL(`m.rowid`, titleExpr, dir)
	case LibraryBrowseSortDuration:
		plan.orderBy = numericBrowseOrderSQL(`m.duration_seconds`, titleExpr, dir)
	case LibraryBrowseSortReleaseDate:
		fromBuf.WriteString(` LEFT JOIN media_field_date rd ON rd.media_id = m.id AND rd.field = ?`)
		plan.joinArgs = append(plan.joinArgs, releaseDateField)
		relExpr := `COALESCE(
			CASE WHEN rd.value_ms IS NOT NULL
			      AND CAST(strftime('%Y', (rd.value_ms - (((rd.value_ms % 1000) + 1000) % 1000)) / 1000, 'unixepoch') AS INTEGER) > 0
			     THEN CAST(strftime('%Y%m%d', (rd.value_ms - (((rd.value_ms % 1000) + 1000) % 1000)) / 1000, 'unixepoch') AS INTEGER)
			     ELSE NULL END,
			CASE WHEN COALESCE(m.year, 0) > 0 THEN m.year * 10000 + 101 ELSE 0 END)`
		plan.orderBy = numericBrowseOrderSQL(relExpr, titleExpr, dir)
	case LibraryBrowseSortAudienceScore:
		fromBuf.WriteString(` LEFT JOIN media_field_real sc ON sc.media_id = m.id AND sc.field = ?`)
		fromBuf.WriteString(` LEFT JOIN media_field_real vt ON vt.media_id = m.id AND vt.field = ?`)
		plan.joinArgs = append(plan.joinArgs, audienceScoreField, audienceScoreVotesField)
		audExpr := `CASE WHEN COALESCE(vt.value, 1) >= 1 AND sc.value > 0 AND sc.value <= 10 THEN CAST(ROUND(sc.value * 100.0) AS INTEGER) + 1 ELSE 0 END`
		plan.orderBy = numericBrowseOrderSQL(audExpr, titleExpr, dir)
	case LibraryBrowseSortField:
		fromBuf.WriteString(` LEFT JOIN media_field_text sf ON sf.media_id = m.id AND sf.field = ?`)
		plan.joinArgs = append(plan.joinArgs, query.SortField)
		fieldExpr := `TRIM(COALESCE(sf.value, ''))`
		plan.needLetters = true
		plan.lettersBlank = true
		plan.letterExpr = fieldExpr
		plan.orderBy = `CASE WHEN ` + fieldExpr + ` <> '' THEN 0 ELSE 1 END ASC, ` +
			`CASE WHEN ` + fieldExpr + ` <> '' THEN ` + fieldExpr + ` END COLLATE NOCASE ` + dir + `, ` +
			`CASE WHEN ` + fieldExpr + ` <> '' THEN ` + titleExpr + ` END COLLATE NOCASE ` + dir + `, ` +
			`CASE WHEN ` + fieldExpr + ` <> '' THEN m.id END ` + dir + `, ` +
			titleExpr + ` COLLATE NOCASE ASC, m.id ASC`
	case LibraryBrowseSortFields:
		plan.needLetters = true
		plan.lettersBlank = true
		orderParts := make([]string, 0, len(query.SortFields)*2+4)
		valuedParts := make([]string, 0, len(query.SortFields))
		for i, field := range query.SortFields {
			alias := fmt.Sprintf("sf%d", i)
			fromBuf.WriteString(` LEFT JOIN media_field_text ` + alias + ` ON ` + alias + `.media_id = m.id AND ` + alias + `.field = ?`)
			plan.joinArgs = append(plan.joinArgs, field)
			expr := `TRIM(COALESCE(` + alias + `.value, ''))`
			if i == 0 {
				plan.letterExpr = expr
			}
			valuedParts = append(valuedParts, expr+` <> ''`)
			orderParts = append(orderParts,
				`CASE WHEN `+expr+` <> '' THEN 0 ELSE 1 END ASC`,
				`CASE WHEN `+expr+` <> '' THEN `+expr+` END COLLATE NOCASE `+dir,
			)
		}
		if query.Descending {
			valuedExpr := `(` + strings.Join(valuedParts, ` OR `) + `)`
			orderParts = append(orderParts,
				`CASE WHEN `+valuedExpr+` THEN 0 ELSE 1 END ASC`,
				`CASE WHEN `+valuedExpr+` THEN `+titleExpr+` END COLLATE NOCASE DESC`,
				`CASE WHEN `+valuedExpr+` THEN m.id END DESC`,
			)
		}
		orderParts = append(orderParts, titleExpr+` COLLATE NOCASE ASC`, `m.id ASC`)
		plan.orderBy = strings.Join(orderParts, `, `)
	case LibraryBrowseSortRandom:
		plan.orderBy = `beamfall_seed_hash(?, m.id), m.id`
		plan.orderArgs = append(plan.orderArgs, query.Seed)
	}

	plan.titleExpr = "''"
	if query.needsBrowseTitleKey() {
		plan.titleExpr = titleExpr
	}
	plan.from = fromBuf.String()
	plan.where = whereBuf.String()
	plan.whereArgs = args
	return plan, nil
}

func numericBrowseOrderSQL(expr, titleExpr, dir string) string {
	return `CASE WHEN ` + expr + ` > 0 THEN 0 ELSE 1 END ASC, ` +
		`CASE WHEN ` + expr + ` > 0 THEN ` + expr + ` END ` + dir + `, ` +
		titleExpr + ` COLLATE NOCASE ASC, m.id ASC`
}

func libraryBrowseQualitySQL(col, quality string) string {
	switch quality {
	case QualityTierUHD:
		return `(` + col + ` >= 2160)`
	case QualityTierHD1080:
		return `(` + col + ` >= 1080 AND ` + col + ` < 2160)`
	case QualityTierHD720:
		return `(` + col + ` >= 720 AND ` + col + ` < 1080)`
	case QualityTierSD:
		return `(` + col + ` > 0 AND ` + col + ` < 720)`
	default:
		return `(0)`
	}
}

func libraryBrowseCountSQL(ctx context.Context, q libraryBrowseQueryer, plan libraryBrowseSQLPlan) (int, error) {
	// #nosec G202 -- interpolated fragments are closed internal SQL and generated placeholders.
	rows, err := q.QueryContext(ctx, `SELECT COUNT(*) FROM `+plan.from+` WHERE `+plan.where, plan.baseArgs()...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var total int
	if rows.Next() {
		if err := rows.Scan(&total); err != nil {
			return 0, err
		}
	}
	return total, rows.Err()
}

func libraryBrowseLettersSQL(ctx context.Context, q libraryBrowseQueryer, plan libraryBrowseSQLPlan) (int, []LibraryBrowseLetter, error) {
	chExpr := `SUBSTR(` + plan.letterExpr + `, 1, 1)`
	if plan.lettersBlank {
		chExpr = `CASE WHEN ` + plan.letterExpr + ` <> '' THEN SUBSTR(` + plan.letterExpr + `, 1, 1) ELSE NULL END`
	}
	args := append(plan.baseArgs(), plan.orderArgs...)
	// #nosec G202 -- interpolated fragments are closed internal SQL and generated placeholders.
	rows, err := q.QueryContext(ctx, `
		WITH ordered AS (
			SELECT `+chExpr+` AS ch, ROW_NUMBER() OVER (ORDER BY `+plan.orderBy+`) - 1 AS pos
			FROM `+plan.from+`
			WHERE `+plan.where+`
		)
		SELECT ch, MIN(pos), COUNT(*)
		FROM ordered
		GROUP BY ch
		ORDER BY MIN(pos)
	`, args...)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()

	total := 0
	letters := []LibraryBrowseLetter{}
	at := map[string]int{}
	for rows.Next() {
		var ch sql.NullString
		var pos, count int
		if err := rows.Scan(&ch, &pos, &count); err != nil {
			return 0, nil, err
		}
		total += count
		if plan.lettersBlank && !ch.Valid {
			continue
		}
		initial := libraryBrowseInitial(ch.String)
		if idx, ok := at[initial]; ok {
			letters[idx].Count += count
			continue
		}
		at[initial] = len(letters)
		letters = append(letters, LibraryBrowseLetter{Letter: initial, Offset: pos, Count: count})
	}
	if err := rows.Err(); err != nil {
		return 0, nil, err
	}
	return total, letters, nil
}

func libraryBrowsePageSQL(ctx context.Context, q libraryBrowseQueryer, plan libraryBrowseSQLPlan, limit, offset int) ([]SourceItem, error) {
	args := append(plan.baseArgs(), plan.orderArgs...)
	args = append(args, limit, offset)
	// #nosec G202 -- interpolated fragments are closed internal SQL and generated placeholders.
	rows, err := q.QueryContext(ctx, `
		SELECT m.id, m.title, m.library_id, m.duration_seconds, lower(`+plan.titleExpr+`)
		FROM `+plan.from+`
		WHERE `+plan.where+`
		ORDER BY `+plan.orderBy+`
		LIMIT ? OFFSET ?
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]SourceItem, 0, min(limit, 50))
	for rows.Next() {
		var item SourceItem
		var duration int
		if err := rows.Scan(&item.ID, &item.Title, &item.LibraryID, &duration, &item.BrowseTitleKey); err != nil {
			return nil, err
		}
		if item.BrowseTitleKey == strings.ToLower(item.Title) {
			item.BrowseTitleKey = ""
		}
		item.Kind = "media"
		item.Summary = mediaDurationSummary(duration)
		items = append(items, item)
	}
	return items, rows.Err()
}
