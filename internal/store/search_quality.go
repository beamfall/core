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
	summary         string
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
	var public []LibraryID
	libraryPlugins := map[LibraryID]string{}
	for _, library := range libraries {
		if libraryVisible(library, filter) {
			visible = append(visible, library.ID)
			if !library.Encrypted {
				public = append(public, library.ID)
			}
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
	ranked = dedupeRankedSourceItems(ranked)
	if limit > 0 && len(ranked) >= limit {
		return finishRankedSourceItems(ranked, 0, limit), nil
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
	if len(public) > 0 {
		partitions++
	}
	if partitions == 0 {
		return []SourceItem{}, nil
	}
	if err := validateSearchPartitionCount(partitions); err != nil {
		return nil, err
	}
	queries := make([]searchPlaneQuery[mediaSearchCandidate], 0, partitions)
	if len(public) > 0 {
		reader, ids := s.catalogR, append([]LibraryID(nil), public...)
		queries = append(queries, func(queryCtx context.Context, offset, window int) (searchPlanePage[mediaSearchCandidate], error) {
			statement, args := fuzzyMediaWindow("m.id, m.title, m.library_id, m.duration_seconds", ids, certClause, certArgs, window, offset)
			// #nosec G202 -- fuzzyMediaWindow generates fixed SQL with bound arguments.
			rows, err := reader.QueryContext(queryCtx, statement, args...)
			if err != nil {
				return searchPlanePage[mediaSearchCandidate]{}, err
			}
			defer rows.Close()
			page := searchPlanePage[mediaSearchCandidate]{}
			for rows.Next() {
				var candidate mediaSearchCandidate
				if err := rows.Scan(&candidate.id, &candidate.title, &candidate.libraryID, &candidate.durationSeconds); err != nil {
					return searchPlanePage[mediaSearchCandidate]{}, err
				}
				page.Rows = append(page.Rows, candidate)
				page.Scanned++
			}
			return page, rows.Err()
		})
	}
	for _, libraryID := range activeEncrypted {
		db := s.encryptedDBs[libraryID]
		planeCertClause, planeCertArgs := planeCertificationFilterSQL(libraryPlugins[libraryID], filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
		id, reader, cert, boundCert := libraryID, db.reader, planeCertClause, append([]any(nil), planeCertArgs...)
		queries = append(queries, func(queryCtx context.Context, offset, window int) (searchPlanePage[mediaSearchCandidate], error) {
			args := []any{id}
			args = append(args, boundCert...)
			args = append(args, window, offset)
			// #nosec G202 -- cert is a generated fixed predicate with bound values.
			rows, err := reader.QueryContext(queryCtx, `SELECT m.id, m.title, m.duration_seconds FROM media m WHERE m.library_id = ? AND m.trashed_at_ms IS NULL`+mediaExcludeExtrasClause+cert+` ORDER BY m.title COLLATE NOCASE, m.id LIMIT ? OFFSET ?`, args...)
			if err != nil {
				return searchPlanePage[mediaSearchCandidate]{}, err
			}
			defer rows.Close()
			page := searchPlanePage[mediaSearchCandidate]{}
			for rows.Next() {
				var candidate mediaSearchCandidate
				candidate.libraryID = id
				if err := rows.Scan(&candidate.id, &candidate.title, &candidate.durationSeconds); err != nil {
					return searchPlanePage[mediaSearchCandidate]{}, err
				}
				page.Rows = append(page.Rows, candidate)
				page.Scanned++
			}
			return page, rows.Err()
		})
	}
	byPlane, err := adaptiveSearchFanout(ctx, fuzzySearchScanLimit, queries, nil)
	if err != nil {
		return nil, err
	}
	var candidates []mediaSearchCandidate
	for _, plane := range byPlane {
		candidates = append(candidates, plane...)
	}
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
	return finishRankedSourceItems(dedupeRankedSourceItems(ranked), 0, limit), nil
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
	var visible, public []LibraryID
	libraryPlugins := map[LibraryID]string{}
	for _, library := range libraries {
		if libraryVisible(library, filter) {
			visible = append(visible, library.ID)
			if !library.Encrypted {
				public = append(public, library.ID)
			}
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
	ranked = dedupeRankedSourceItems(ranked)
	if limit > 0 && offset >= 0 && limit <= SearchCandidateLimit-offset && len(ranked) >= offset+limit {
		return finishRankedSourceItems(ranked, offset, limit), nil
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
	if len(public) > 0 {
		partitions++
	}
	if partitions == 0 {
		return []SourceItem{}, nil
	}
	if err := validateSearchPartitionCount(partitions); err != nil {
		return nil, err
	}
	queries := make([]searchPlaneQuery[mediaSearchCandidate], 0, partitions)
	if len(public) > 0 {
		reader, ids := s.catalogR, append([]LibraryID(nil), public...)
		predicates, predicateArgs := certClause+sectionClause, slices.Concat(certArgs, sectionArgs)
		queries = append(queries, func(queryCtx context.Context, scanOffset, window int) (searchPlanePage[mediaSearchCandidate], error) {
			statement, args := fuzzyMediaWindow("m.id, m.title, m.library_id, COALESCE(m.summary, ''), m.duration_seconds", ids, predicates, predicateArgs, window, scanOffset)
			// #nosec G202 -- fuzzyMediaWindow generates fixed SQL with bound arguments.
			rows, err := reader.QueryContext(queryCtx, statement, args...)
			if err != nil {
				return searchPlanePage[mediaSearchCandidate]{}, err
			}
			defer rows.Close()
			page := searchPlanePage[mediaSearchCandidate]{}
			for rows.Next() {
				var candidate mediaSearchCandidate
				if err := rows.Scan(&candidate.id, &candidate.title, &candidate.libraryID, &candidate.summary, &candidate.durationSeconds); err != nil {
					return searchPlanePage[mediaSearchCandidate]{}, err
				}
				page.Rows = append(page.Rows, candidate)
				page.Scanned++
			}
			return page, rows.Err()
		})
	}
	for _, libraryID := range activeEncrypted {
		db := s.encryptedDBs[libraryID]
		planeCertClause, planeCertArgs := planeCertificationFilterSQL(libraryPlugins[libraryID], filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
		planeSection, planeSectionArgs := scope.catalogPredicate([]LibraryID{libraryID})
		id, reader, predicates := libraryID, db.reader, planeCertClause+planeSection
		boundArgs := slices.Concat(planeCertArgs, planeSectionArgs)
		queries = append(queries, func(queryCtx context.Context, scanOffset, window int) (searchPlanePage[mediaSearchCandidate], error) {
			args := []any{id}
			args = append(args, boundArgs...)
			args = append(args, window, scanOffset)
			// #nosec G202 -- predicates are generated fixed SQL with bound values.
			rows, err := reader.QueryContext(queryCtx, `SELECT m.id, m.title, COALESCE(m.summary, ''), m.duration_seconds FROM media m WHERE m.library_id = ? AND m.trashed_at_ms IS NULL`+mediaExcludeExtrasClause+predicates+` ORDER BY m.title COLLATE NOCASE, m.id LIMIT ? OFFSET ?`, args...)
			if err != nil {
				return searchPlanePage[mediaSearchCandidate]{}, err
			}
			defer rows.Close()
			page := searchPlanePage[mediaSearchCandidate]{}
			for rows.Next() {
				var candidate mediaSearchCandidate
				candidate.libraryID = id
				if err := rows.Scan(&candidate.id, &candidate.title, &candidate.summary, &candidate.durationSeconds); err != nil {
					return searchPlanePage[mediaSearchCandidate]{}, err
				}
				page.Rows = append(page.Rows, candidate)
				page.Scanned++
			}
			return page, rows.Err()
		})
	}
	byPlane, err := adaptiveSearchFanout(ctx, fuzzySearchScanLimit, queries, nil)
	if err != nil {
		return nil, err
	}
	for _, candidates := range byPlane {
		for _, candidate := range candidates {
			score := matcher.rank(candidate.title, candidate.summary)
			if score >= 0 {
				ranked = append(ranked, rankedSourceItem{score: score, item: SourceItem{ID: candidate.id, Kind: "media", Title: candidate.title, LibraryID: candidate.libraryID, Summary: mediaDurationSummary(candidate.durationSeconds)}})
			}
		}
	}
	return finishRankedSourceItems(dedupeRankedSourceItems(ranked), offset, limit), nil
}

// fuzzySearchEntitiesLocked runs the ranked, reveal-annotated Entity FTS scan.
// kind/filters AND-compose the same entityFilterJoins predicates the other
// Entity query paths use, joined into THIS query so they narrow the
// fuzzySearchScanLimit-bounded scan itself — ahead of its LIMIT — rather than
// filtering an already-limited candidate window after the fact, which could
// silently under-return when more matching rows exist beyond the window.
// kind=="" with no filters (SearchEntities's only current caller) is an
// unfiltered scan across every kind, unchanged from before filters existed.
// hidden Entities (the browse ceiling's, CORE-3832) are left out in the same
// scan, ahead of its LIMIT. browse, when set, returns the plugin browse-rule
// clause for one plane's Libraries, applied in the same scan (CORE-4471).
func (s *Store) fuzzySearchEntitiesLocked(ctx context.Context, visible []LibraryID, restricted map[LibraryID]bool, hidden map[EntityID]bool, browse func([]LibraryID) (string, []any), query string, limit int, kind string, filters []EntityField) ([]SourceItem, error) {
	filterJoins, filterArgs, err := s.entityFilterJoins(kind, filters)
	if err != nil {
		return nil, err
	}
	hiddenClause, hiddenArgs := libraryEntityHiddenSQL(hidden)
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
	type entityPlane struct {
		reader *sql.DB
		ids    []LibraryID
	}
	planes := make([]entityPlane, 0, partitions)
	for _, item := range encrypted {
		planes = append(planes, entityPlane{reader: item.database.reader, ids: []LibraryID{item.id}})
	}
	if len(public) > 0 {
		planes = append(planes, entityPlane{reader: s.catalogR, ids: append([]LibraryID(nil), public...)})
	}
	for _, indexed := range []bool{true, false} {
		queries := make([]searchPlaneQuery[rankedSourceItem], 0, len(planes))
		for _, plane := range planes {
			reader, ids := plane.reader, plane.ids
			clause, clauseArgs := hiddenClause, hiddenArgs
			if browse != nil {
				browseClause, browseArgs := browse(ids)
				clause, clauseArgs = clause+browseClause, slices.Concat(hiddenArgs, browseArgs)
			}
			queries = append(queries, func(queryCtx context.Context, offset, window int) (searchPlanePage[rankedSourceItem], error) {
				if indexed {
					window = min(window, max(0, requestedWindow-offset))
				}
				return queryRankedEntities(queryCtx, reader, ids, kind, clause, clauseArgs, filterJoins, filterArgs, restricted, matcher, match, indexed, offset, window)
			})
		}
		budget := fuzzySearchScanLimit
		if indexed {
			budget = searchPerPlaneBudget(requestedWindow, len(queries))
		}
		byPlane, err := adaptiveSearchFanout(ctx, budget, queries, nil)
		if err != nil {
			return nil, err
		}
		for _, items := range byPlane {
			ranked = append(ranked, items...)
		}
		if indexed && limit > 0 {
			ranked = dedupeRankedSourceItems(ranked)
			if len(ranked) >= limit {
				break
			}
		}
	}
	return finishRankedSourceItems(dedupeRankedSourceItems(ranked), 0, limit), nil
}

func queryRankedEntities(ctx context.Context, reader *sql.DB, visible []LibraryID, kind, hiddenClause string, hiddenArgs []any, filterJoins string, filterArgs []any, restricted map[LibraryID]bool, matcher searchMatcher, match string, indexed bool, offset, window int) (searchPlanePage[rankedSourceItem], error) {
	placeholders, libraryArgs := libraryIDPlaceholders(visible)
	predicate := `e.library_id IN (` + placeholders + `) AND e.trashed_at_ms IS NULL`
	if kind != "" {
		predicate += " AND e.kind = ?"
		libraryArgs = append(libraryArgs, kind)
	}
	predicate += hiddenClause
	libraryArgs = append(libraryArgs, hiddenArgs...)
	if indexed {
		// #nosec G202 -- filter joins and predicates use fixed SQL and bound values.
		rows, err := reader.QueryContext(ctx, `SELECT e.id, e.title, e.library_id, e.kind, entity_fts.fields FROM entity_fts CROSS JOIN entity e ON e.id = entity_fts.entity_id`+filterJoins+` WHERE entity_fts MATCH ? AND `+predicate+` ORDER BY entity_fts.rank, entity_fts.rowid LIMIT ? OFFSET ?`, slices.Concat(filterArgs, []any{match}, libraryArgs, []any{window, offset})...)
		if err != nil {
			return searchPlanePage[rankedSourceItem]{}, err
		}
		return scanRankedEntityPage(rows, matcher, restricted, kind == "")
	}
	// #nosec G202 -- filter joins and predicates use fixed SQL and bound values.
	rows, err := reader.QueryContext(ctx, `
		SELECT e.id, e.title, e.library_id, e.kind, f.fields
		FROM entity e
		JOIN entity_fts f ON f.entity_id = e.id`+filterJoins+`
		WHERE `+predicate+`
		ORDER BY e.title COLLATE NOCASE, e.id LIMIT ? OFFSET ?
	`, slices.Concat(filterArgs, libraryArgs, []any{window, offset})...)
	if err != nil {
		return searchPlanePage[rankedSourceItem]{}, err
	}
	return scanRankedEntityPage(rows, matcher, restricted, kind == "")
}

func scanRankedEntityPage(rows *sql.Rows, matcher searchMatcher, restricted map[LibraryID]bool, global bool) (searchPlanePage[rankedSourceItem], error) {
	defer rows.Close()
	page := searchPlanePage[rankedSourceItem]{}
	for rows.Next() {
		page.Scanned++
		var id EntityID
		var title, kind, fields string
		var libraryID LibraryID
		if err := rows.Scan(&id, &title, &libraryID, &kind, &fields); err != nil {
			return searchPlanePage[rankedSourceItem]{}, err
		}
		// On global search, a person result answers a name lookup. A
		// biography can mention unrelated people or contain fuzzy homonyms.
		if global && kind == "person" {
			fields = ""
		}
		score := matcher.rank(title, fields)
		if score >= 0 {
			page.Rows = append(page.Rows, rankedSourceItem{score: score, item: SourceItem{
				ID: MediaID(id), Kind: "entity", Title: title, Restricted: restricted[libraryID], LibraryID: libraryID,
			}})
		}
	}
	return page, rows.Err()
}

func finishRankedSourceItems(ranked []rankedSourceItem, offset, limit int) []SourceItem {
	sortRankedSourceItems(ranked)
	if offset >= len(ranked) || limit <= 0 {
		return []SourceItem{}
	}
	end := len(ranked)
	if limit <= SearchCandidateLimit-offset {
		end = min(end, offset+limit)
	}
	ranked = ranked[offset:end]
	items := make([]SourceItem, len(ranked))
	for i, item := range ranked {
		items[i] = item.item
	}
	return items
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

// entityRelatedMediaSQL lists one Entity's related Media. The partial index on
// from_entity_id serves it only while the query states to_media_id IS NOT NULL.
const entityRelatedMediaSQL = `SELECT r.to_media_id FROM entity_relation r WHERE r.from_entity_id = ? AND r.to_media_id IS NOT NULL`

// entityMediaSearchLocked searches within one Entity's related Media (the
// children of a parent) by title, summary and the
// plugin-declared searchable Media fields (transcript text among them). It
// reuses the archive search ranking, scoped to the Entity's relations, and
// errors for a missing or hidden Entity exactly like the unfiltered read.
func (s *Store) entityMediaSearchLocked(ctx context.Context, filter LibraryFilter, entityID EntityID, query string, limit, offset int) ([]SourceItem, error) {
	plane, err := s.catalogPlaneForEntityLocked(ctx, entityID)
	if err != nil {
		return nil, err
	}
	entity, err := s.visibleEntitySQLFrom(ctx, plane.reader, entityID, filter)
	if err != nil {
		return nil, err
	}
	relationSQL, args := entityRelatedMediaSQL, []any{entityID}
	if !s.entityKindPolicies[entity.Kind].Container && s.encryptedDBs[entity.LibraryID] == nil {
		libraries, err := loadLibraries(ctx, s.catalogR)
		if err != nil {
			return nil, err
		}
		var visible []LibraryID
		for _, library := range libraries {
			if libraryVisible(library, filter) {
				visible = append(visible, library.ID)
			}
		}
		ids, err := s.creditEntityIDs(ctx, entity, visible)
		if err != nil {
			return nil, err
		}
		if len(ids) > 1 {
			in, values := entityIDPlaceholders(ids)
			relationSQL = `SELECT r.to_media_id FROM entity_relation r WHERE r.from_entity_id IN (` + in + `) AND r.to_media_id IS NOT NULL`
			args = values
		}
	}
	scope := archiveSearchScope{
		fields: ` AND m.id IN (` + relationSQL + `)`,
		args:   args,
	}
	if limit < 0 {
		limit = SearchCandidateLimit
	}
	return s.archiveSearchMediaLocked(ctx, filter, query, scope, limit, offset)
}
