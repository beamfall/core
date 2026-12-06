package store

import (
	"context"
	"database/sql"
	"math"
	"slices"
	"sort"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

const fuzzySearchScanLimit = 5000

// searchPartitionWindow divides one scan budget fairly across independently
// queried catalog planes. Every partition receives work when the caller has
// first established partitions <= total; stable remainder assignment keeps
// repeated searches deterministic.
func searchPartitionWindow(total, partitions, partition int) int {
	window := total / partitions
	if partition < total%partitions {
		window++
	}
	return window
}

func validateSearchPartitionCount(partitions int) error {
	if partitions > fuzzySearchScanLimit {
		return ValidationError("search spans too many visible catalog partitions")
	}
	return nil
}

// SearchCandidateLimit asks a search for every hit it scores, uncut. Each
// scan phase's union is still globally bounded by fuzzySearchScanLimit across
// all visible catalog planes. A caller that reorders hits asks for this many
// and cuts after its own ordering, so no admitted hit is dropped before it
// (CORE-2525).
const SearchCandidateLimit = math.MaxInt32

type rankedSourceItem struct {
	item  SourceItem
	score int
}

type mediaSearchCandidate struct {
	id              MediaID
	libraryID       LibraryID
	title           string
	durationSeconds int
}

func (s *Store) fuzzySearchMediaLocked(ctx context.Context, filter LibraryFilter, query string, limit int) ([]SourceItem, error) {
	matcher := newSearchMatcher(query)
	if len(matcher.terms) == 0 {
		return []SourceItem{}, nil
	}
	libraries, err := loadLibraries(ctx, s.catalogR)
	if err != nil {
		return nil, err
	}
	var visible []LibraryID
	hasPublic := false
	libraryPlugins := map[LibraryID]string{}
	for _, library := range libraries {
		if libraryVisible(library, filter) {
			visible = append(visible, library.ID)
			hasPublic = hasPublic || !library.Encrypted
			if library.PluginID != nil {
				libraryPlugins[library.ID] = *library.PluginID
			}
		}
	}
	if len(visible) == 0 {
		return []SourceItem{}, nil
	}
	ranked, err := s.metadataSearchMediaLocked(ctx, filter, query, libraries, archiveSearchScope{})
	if err != nil {
		return nil, err
	}
	ranked, err = s.appendIndexedMediaTitlesLocked(ctx, filter, matcher, libraries, archiveSearchScope{}, false, indexedSearchWindow(limit, 0), ranked)
	if err != nil {
		return nil, err
	}
	certClause, certArgs := certificationFilterSQL(filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
	activeEncrypted := make([]LibraryID, 0, len(visible))
	for _, libraryID := range visible {
		db := s.encryptedDBs[libraryID]
		if db != nil && db.state == "unsealed-registered" && db.reader != nil {
			activeEncrypted = append(activeEncrypted, libraryID)
		}
	}
	partitions := len(activeEncrypted)
	if hasPublic {
		partitions++
	}
	if partitions == 0 {
		return []SourceItem{}, nil
	}
	if err := validateSearchPartitionCount(partitions); err != nil {
		return nil, err
	}
	catalogWindow, encryptedOffset := 0, 0
	if hasPublic {
		catalogWindow, encryptedOffset = searchPartitionWindow(fuzzySearchScanLimit, partitions, 0), 1
	}
	statement, args := fuzzyMediaWindow("m.id, m.title, m.library_id, m.duration_seconds", visible, certClause, certArgs, catalogWindow)
	// #nosec G202 -- fuzzyMediaWindow generates fixed SQL with bound arguments.
	rows, err := s.catalogR.QueryContext(ctx, statement, args...)
	if err != nil {
		return nil, err
	}
	var candidates []mediaSearchCandidate
	for rows.Next() {
		var candidate mediaSearchCandidate
		if err := rows.Scan(&candidate.id, &candidate.title, &candidate.libraryID, &candidate.durationSeconds); err != nil {
			_ = rows.Close()
			return nil, err
		}
		candidates = append(candidates, candidate)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()
	for _, candidate := range candidates {
		score := matcher.rank(candidate.title)
		if score < 0 {
			continue
		}
		ranked = append(ranked, rankedSourceItem{score: score, item: SourceItem{
			ID:        candidate.id,
			Kind:      "media",
			Title:     candidate.title,
			LibraryID: candidate.libraryID,
			Summary:   mediaDurationSummary(candidate.durationSeconds),
		}})
	}
	for partition, libraryID := range activeEncrypted {
		db := s.encryptedDBs[libraryID]
		planeCertClause, planeCertArgs := planeCertificationFilterSQL(libraryPlugins[libraryID], filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
		args := []any{libraryID}
		args = append(args, planeCertArgs...)
		args = append(args, searchPartitionWindow(fuzzySearchScanLimit, partitions, partition+encryptedOffset))
		rows, err := db.reader.QueryContext(ctx, `
			SELECT m.id, m.title, m.duration_seconds
			FROM media m
			WHERE m.library_id = ?
			  AND m.trashed_at_ms IS NULL`+mediaExcludeExtrasClause+planeCertClause+`
			ORDER BY m.title COLLATE NOCASE, m.id
			LIMIT ?
		`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id MediaID
			var title string
			var durationSeconds int
			if err := rows.Scan(&id, &title, &durationSeconds); err != nil {
				rows.Close()
				return nil, err
			}
			score := matcher.rank(title)
			if score < 0 {
				continue
			}
			ranked = append(ranked, rankedSourceItem{score: score, item: SourceItem{
				ID:        id,
				Kind:      "media",
				Title:     title,
				LibraryID: libraryID,
				Summary:   mediaDurationSummary(durationSeconds),
			}})
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	ranked = dedupeRankedSourceItems(ranked)
	sortRankedSourceItems(ranked)
	if len(ranked) > limit {
		ranked = ranked[:limit]
	}
	items := make([]SourceItem, len(ranked))
	for i, item := range ranked {
		items[i] = item.item
	}
	return items, nil
}

// archiveSearchScope carries the Section predicates. Its zero value preserves
// the unrestricted keyword search within the caller's visible libraries.
type archiveSearchScope struct {
	fields string
	args   []any
	entity *EntityFilter
}

func (scope archiveSearchScope) catalogPredicate(visible []LibraryID) (string, []any) {
	entityClause, entityArgs := entityRelationFilterSQL(scope.entity, visible, false)
	return scope.fields + entityClause, slices.Concat(scope.args, entityArgs)
}

func (s *Store) archiveSearchMediaLocked(ctx context.Context, filter LibraryFilter, query string, scope archiveSearchScope, limit, offset int) ([]SourceItem, error) {
	matcher := newSearchMatcher(query)
	if len(matcher.terms) == 0 {
		return []SourceItem{}, nil
	}
	libraries, err := loadLibraries(ctx, s.catalogR)
	if err != nil {
		return nil, err
	}
	var visible []LibraryID
	hasPublic := false
	libraryPlugins := map[LibraryID]string{}
	for _, library := range libraries {
		if libraryVisible(library, filter) {
			visible = append(visible, library.ID)
			hasPublic = hasPublic || !library.Encrypted
			if library.PluginID != nil {
				libraryPlugins[library.ID] = *library.PluginID
			}
		}
	}
	if len(visible) == 0 {
		return []SourceItem{}, nil
	}
	ranked, err := s.metadataSearchMediaLocked(ctx, filter, query, libraries, scope)
	if err != nil {
		return nil, err
	}
	ranked, err = s.appendIndexedMediaTitlesLocked(ctx, filter, matcher, libraries, scope, true, indexedSearchWindow(limit, offset), ranked)
	if err != nil {
		return nil, err
	}
	certClause, certArgs := certificationFilterSQL(filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
	sectionClause, sectionArgs := scope.catalogPredicate(visible)
	activeEncrypted := make([]LibraryID, 0, len(visible))
	for _, libraryID := range visible {
		db := s.encryptedDBs[libraryID]
		if db != nil && db.state == "unsealed-registered" && db.reader != nil {
			activeEncrypted = append(activeEncrypted, libraryID)
		}
	}
	partitions := len(activeEncrypted)
	if hasPublic {
		partitions++
	}
	if partitions == 0 {
		return []SourceItem{}, nil
	}
	if err := validateSearchPartitionCount(partitions); err != nil {
		return nil, err
	}
	catalogWindow, encryptedOffset := 0, 0
	if hasPublic {
		catalogWindow, encryptedOffset = searchPartitionWindow(fuzzySearchScanLimit, partitions, 0), 1
	}
	statement, args := fuzzyMediaWindow("m.id, m.title, m.library_id, COALESCE(m.summary, ''), m.duration_seconds", visible, certClause+sectionClause, slices.Concat(certArgs, sectionArgs), catalogWindow)
	// #nosec G202 -- fuzzyMediaWindow generates fixed SQL with bound arguments.
	rows, err := s.catalogR.QueryContext(ctx, statement, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id MediaID
		var title, summary string
		var libraryID LibraryID
		var durationSeconds int
		if err := rows.Scan(&id, &title, &libraryID, &summary, &durationSeconds); err != nil {
			return nil, err
		}
		score := matcher.rank(title, summary)
		if score < 0 {
			continue
		}
		ranked = append(ranked, rankedSourceItem{score: score, item: SourceItem{
			ID:        id,
			Kind:      "media",
			Title:     title,
			LibraryID: libraryID,
			Summary:   mediaDurationSummary(durationSeconds),
		}})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for partition, libraryID := range activeEncrypted {
		db := s.encryptedDBs[libraryID]
		planeCertClause, planeCertArgs := planeCertificationFilterSQL(libraryPlugins[libraryID], filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
		args := []any{libraryID}
		args = append(args, planeCertArgs...)
		sectionClause, sectionArgs := scope.catalogPredicate([]LibraryID{libraryID})
		args = append(args, sectionArgs...)
		args = append(args, searchPartitionWindow(fuzzySearchScanLimit, partitions, partition+encryptedOffset))
		// #nosec G202 -- the generated predicates use fixed SQL and bound values.
		rows, err := db.reader.QueryContext(ctx, `
			SELECT m.id, m.title, COALESCE(m.summary, ''), m.duration_seconds
			FROM media m
			WHERE m.library_id = ?
			  AND m.trashed_at_ms IS NULL`+mediaExcludeExtrasClause+planeCertClause+sectionClause+`
			ORDER BY m.title COLLATE NOCASE, m.id
			LIMIT ?
		`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id MediaID
			var title, summary string
			var durationSeconds int
			if err := rows.Scan(&id, &title, &summary, &durationSeconds); err != nil {
				rows.Close()
				return nil, err
			}
			score := matcher.rank(title, summary)
			if score < 0 {
				continue
			}
			ranked = append(ranked, rankedSourceItem{score: score, item: SourceItem{
				ID:        id,
				Kind:      "media",
				Title:     title,
				LibraryID: libraryID,
				Summary:   mediaDurationSummary(durationSeconds),
			}})
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	ranked = dedupeRankedSourceItems(ranked)
	sortRankedSourceItems(ranked)
	if offset >= len(ranked) {
		return []SourceItem{}, nil
	}
	end := min(len(ranked), offset+limit)
	ranked = ranked[offset:end]
	items := make([]SourceItem, len(ranked))
	for i, item := range ranked {
		items[i] = item.item
	}
	return items, nil
}

// fuzzySearchEntitiesLocked runs the ranked, reveal-annotated Entity FTS scan.
// kind/filters AND-compose the same entityFilterJoins predicates the other
// Entity query paths use, joined into THIS query so they narrow the
// fuzzySearchScanLimit-bounded scan itself — ahead of its LIMIT — rather than
// filtering an already-limited candidate window after the fact, which could
// silently under-return when more matching rows exist beyond the window.
// kind=="" with no filters (SearchEntities's only current caller) is an
// unfiltered scan across every kind, unchanged from before filters existed.
func (s *Store) fuzzySearchEntitiesLocked(ctx context.Context, visible []LibraryID, restricted map[LibraryID]bool, query string, limit int, kind string, filters []EntityField) ([]SourceItem, error) {
	filterJoins, filterArgs, err := s.entityFilterJoins(kind, filters)
	if err != nil {
		return nil, err
	}
	matcher := newSearchMatcher(query)
	if len(matcher.terms) == 0 {
		return []SourceItem{}, nil
	}
	match := searchPrefixFTSQuery(matcher.terms, " AND ")
	var public []LibraryID
	var ranked []rankedSourceItem
	var encrypted []struct {
		id       LibraryID
		database *encryptedLibraryDB
	}
	for _, id := range visible {
		db := s.encryptedDBs[id]
		if db == nil {
			public = append(public, id)
			continue
		}
		if db.state != "unsealed-registered" || db.reader == nil {
			continue
		}
		encrypted = append(encrypted, struct {
			id       LibraryID
			database *encryptedLibraryDB
		}{id: id, database: db})
	}
	partitions := len(encrypted)
	if len(public) > 0 {
		partitions++
	}
	if partitions == 0 {
		return []SourceItem{}, nil
	}
	if err := validateSearchPartitionCount(partitions); err != nil {
		return nil, err
	}
	requestedWindow := indexedSearchWindow(limit, 0)
	partition := 0
	for _, item := range encrypted {
		window := min(requestedWindow, searchPartitionWindow(fuzzySearchScanLimit, partitions, partition))
		partition++
		ranked, err = appendRankedEntities(ctx, item.database.reader, []LibraryID{item.id}, kind, filterJoins, filterArgs, restricted, matcher, match, window, window, ranked)
		if err != nil {
			return nil, err
		}
	}
	if len(public) > 0 {
		window := min(requestedWindow, searchPartitionWindow(fuzzySearchScanLimit, partitions, partition))
		ranked, err = appendRankedEntities(ctx, s.catalogR, public, kind, filterJoins, filterArgs, restricted, matcher, match, window, window, ranked)
		if err != nil {
			return nil, err
		}
	}
	ranked = dedupeRankedSourceItems(ranked)
	sortRankedSourceItems(ranked)
	if len(ranked) > limit {
		ranked = ranked[:limit]
	}
	items := make([]SourceItem, len(ranked))
	for i, item := range ranked {
		items[i] = item.item
	}
	return items, nil
}

func appendRankedEntities(ctx context.Context, reader *sql.DB, visible []LibraryID, kind, filterJoins string, filterArgs []any, restricted map[LibraryID]bool, matcher searchMatcher, match string, indexedWindow, fuzzyWindow int, ranked []rankedSourceItem) ([]rankedSourceItem, error) {
	placeholders, libraryArgs := libraryIDPlaceholders(visible)
	predicate := `e.library_id IN (` + placeholders + `) AND e.trashed_at_ms IS NULL`
	if kind != "" {
		predicate += " AND e.kind = ?"
		libraryArgs = append(libraryArgs, kind)
	}
	// #nosec G202 -- filter joins and predicates use fixed SQL and bound values.
	indexed, err := reader.QueryContext(ctx, `
		SELECT e.id, e.title, e.library_id, entity_fts.fields
		FROM entity_fts
		CROSS JOIN entity e ON e.id = entity_fts.entity_id`+filterJoins+`
		WHERE entity_fts MATCH ? AND `+predicate+`
		ORDER BY entity_fts.rowid LIMIT ?
	`, slices.Concat(filterArgs, []any{match}, libraryArgs, []any{indexedWindow})...)
	if err != nil {
		return nil, err
	}
	ranked, err = appendRankedEntityRows(indexed, matcher, restricted, ranked)
	if err != nil {
		return nil, err
	}
	// #nosec G202 -- filter joins and predicates use fixed SQL and bound values.
	rows, err := reader.QueryContext(ctx, `
		SELECT e.id, e.title, e.library_id, f.fields
		FROM entity e
		JOIN entity_fts f ON f.entity_id = e.id`+filterJoins+`
		WHERE `+predicate+`
		ORDER BY e.title COLLATE NOCASE, e.id LIMIT ?
	`, slices.Concat(filterArgs, libraryArgs, []any{fuzzyWindow})...)
	if err != nil {
		return nil, err
	}
	return appendRankedEntityRows(rows, matcher, restricted, ranked)
}

func appendRankedEntityRows(rows *sql.Rows, matcher searchMatcher, restricted map[LibraryID]bool, ranked []rankedSourceItem) ([]rankedSourceItem, error) {
	defer rows.Close()
	for rows.Next() {
		var id EntityID
		var title, fields string
		var libraryID LibraryID
		if err := rows.Scan(&id, &title, &libraryID, &fields); err != nil {
			return nil, err
		}
		score := matcher.rank(title, fields)
		if score >= 0 {
			ranked = append(ranked, rankedSourceItem{score: score, item: SourceItem{
				ID: MediaID(id), Kind: "entity", Title: title, Restricted: restricted[libraryID], LibraryID: libraryID,
			}})
		}
	}
	return ranked, rows.Err()
}

func sortRankedSourceItems(items []rankedSourceItem) {
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].score != items[j].score {
			return items[i].score < items[j].score
		}
		if items[i].item.Title != items[j].item.Title {
			return items[i].item.Title < items[j].item.Title
		}
		return items[i].item.ID < items[j].item.ID
	})
}

func dedupeRankedSourceItems(items []rankedSourceItem) []rankedSourceItem {
	best := make(map[string]rankedSourceItem, len(items))
	for _, item := range items {
		key := item.item.Kind + "\x00" + string(item.item.ID)
		if prior, ok := best[key]; !ok || item.score < prior.score {
			best[key] = item
		}
	}
	deduped := make([]rankedSourceItem, 0, len(best))
	for _, item := range best {
		deduped = append(deduped, item)
	}
	return deduped
}

// SearchRank returns -1 when text is not a useful query match. Lower is better.
func SearchRank(query string, parts ...string) int {
	return newSearchMatcher(query).rank(parts...)
}

type searchMatcher struct {
	terms []string
}

func newSearchMatcher(query string) searchMatcher {
	return searchMatcher{terms: strings.Fields(foldSearchText(query))}
}

func (m searchMatcher) rank(parts ...string) int {
	if len(m.terms) == 0 {
		return -1
	}
	haystack := foldSearchText(strings.Join(parts, " "))
	if haystack == "" {
		return -1
	}
	words := strings.Fields(haystack)
	total := 0
	for _, term := range m.terms {
		if strings.Contains(haystack, term) {
			// Exact, prefix, and substring scores all beat edit distance.
			best := 4
			for _, word := range words {
				if term == word {
					best = 0
					break
				}
				if best > 1 && strings.HasPrefix(word, term) {
					best = 1
				}
			}
			total += best
			continue
		}

		maxEdits := 1
		if len([]rune(term)) > 5 {
			maxEdits = 2
		}
		best := maxEdits + 1
		for _, word := range words {
			if d := boundedEditDistance(term, word, min(maxEdits, best-1)); d >= 0 {
				best = d
				if best == 1 {
					break // An exact word was ruled out by Contains.
				}
			}
		}
		if best > maxEdits {
			return -1
		}
		total += 20 + best
	}
	return total
}

func foldSearchText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	space := false
	for _, r := range norm.NFD.String(strings.ToLower(s)) {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			space = b.Len() > 0
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(r)
	}
	return b.String()
}

func boundedEditDistance(a, b string, maxDistance int) int {
	ar, br := []rune(a), []rune(b)
	if len(ar) > len(br)+maxDistance || len(br) > len(ar)+maxDistance {
		return -1
	}
	var scratch [64]int
	row := scratch[:]
	if width := len(br) + 1; width <= len(row) {
		row = row[:width]
	} else {
		row = make([]int, width)
	}
	for j := range row {
		row[j] = j
	}
	for i, ac := range ar {
		diagonal := row[0]
		row[0] = i + 1
		rowBest := row[0]
		for j, bc := range br {
			cost := 1
			if ac == bc {
				cost = 0
			}
			above := row[j+1]
			row[j+1] = min(above+1, row[j]+1, diagonal+cost)
			diagonal = above
			rowBest = min(rowBest, row[j+1])
		}
		if rowBest > maxDistance {
			return -1
		}
	}
	if row[len(br)] > maxDistance {
		return -1
	}
	return row[len(br)]
}
