package store

import (
	"context"
	"database/sql"
	"strings"
)

// appendIndexedMediaTitlesLocked gets indexed token-prefix matches from the
// visible catalog planes. The separate fuzzy scan still handles substrings
// and misspellings. Matching through media_fts lets titles beyond that scan's
// alphabetical window participate without widening the scan.
func (s *Store) appendIndexedMediaTitlesLocked(ctx context.Context, filter LibraryFilter, matcher searchMatcher, libraries []Library, scope archiveSearchScope, includeSummary bool, window int, ranked []rankedSourceItem) ([]rankedSourceItem, error) {
	match := searchPrefixFTSQuery(matcher.terms, " AND ")
	if match == "" {
		return ranked, nil
	}
	var public []LibraryID
	type encryptedPartition struct {
		library  Library
		database *encryptedLibraryDB
	}
	var encrypted []encryptedPartition
	for _, library := range libraries {
		if !libraryVisible(library, filter) {
			continue
		}
		if !library.Encrypted {
			public = append(public, library.ID)
			continue
		}
		db := s.encryptedDBs[library.ID]
		if db == nil || db.state != "unsealed-registered" || db.reader == nil {
			continue
		}
		encrypted = append(encrypted, encryptedPartition{library: library, database: db})
	}
	partitions := len(encrypted)
	if len(public) > 0 {
		partitions++
	}
	if partitions == 0 {
		return ranked, nil
	}
	if err := validateSearchPartitionCount(partitions); err != nil {
		return nil, err
	}
	partition := 0
	for _, item := range encrypted {
		library, db := item.library, item.database
		pluginID := ""
		if library.PluginID != nil {
			pluginID = *library.PluginID
		}
		cert, certArgs := planeCertificationFilterSQL(pluginID, filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
		var err error
		planeWindow := min(window, searchPartitionWindow(fuzzySearchScanLimit, partitions, partition))
		partition++
		ranked, err = appendIndexedMediaTitles(ctx, db.reader, matcher, match, []LibraryID{library.ID}, scope, includeSummary, cert, certArgs, planeWindow, ranked)
		if err != nil {
			return nil, err
		}
	}
	if len(public) == 0 {
		return ranked, nil
	}
	cert, certArgs := certificationFilterSQL(filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
	publicWindow := min(window, searchPartitionWindow(fuzzySearchScanLimit, partitions, partition))
	return appendIndexedMediaTitles(ctx, s.catalogR, matcher, match, public, scope, includeSummary, cert, certArgs, publicWindow, ranked)
}

func appendIndexedMediaTitles(ctx context.Context, db *sql.DB, matcher searchMatcher, match string, libraries []LibraryID, scope archiveSearchScope, includeSummary bool, cert string, certArgs []any, window int, ranked []rankedSourceItem) ([]rankedSourceItem, error) {
	placeholders, libraryArgs := libraryIDPlaceholders(libraries)
	section, sectionArgs := scope.catalogPredicate(libraries)
	args := append([]any{match}, libraryArgs...)
	args = append(args, certArgs...)
	args = append(args, sectionArgs...)
	args = append(args, window)
	summary := "''"
	if includeSummary {
		summary = "COALESCE(m.summary, '')"
	}
	// #nosec G202 -- the SQL fragments are fixed or generated bound predicates.
	rows, err := db.QueryContext(ctx, `
		SELECT m.id, m.title, m.library_id, m.duration_seconds, `+summary+`
		FROM media_fts
		CROSS JOIN media m ON m.rowid = media_fts.rowid
		WHERE media_fts MATCH ? AND m.library_id IN (`+placeholders+`)
		  AND m.trashed_at_ms IS NULL`+mediaExcludeExtrasClause+cert+section+`
		ORDER BY media_fts.rowid
		LIMIT ?
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var candidate mediaSearchCandidate
		var summary string
		if err := rows.Scan(&candidate.id, &candidate.title, &candidate.libraryID, &candidate.durationSeconds, &summary); err != nil {
			return nil, err
		}
		score := matcher.rank(candidate.title, summary)
		if score >= 0 {
			ranked = append(ranked, rankedSourceItem{score: score, item: SourceItem{
				ID: candidate.id, Kind: "media", Title: candidate.title, LibraryID: candidate.libraryID,
				Summary: mediaDurationSummary(candidate.durationSeconds),
			}})
		}
	}
	return ranked, rows.Err()
}

// fuzzyMediaWindow retains the same globally ordered search window. SQLite
// merges the ordered, indexed streams for individual Libraries and can stop
// as soon as the global window is full.
// Keep the indexed pass proportional to an ordinary page. Callers that
// regroup all candidates still receive the full bounded window.
func indexedSearchWindow(limit, offset int) int {
	return min(fuzzySearchScanLimit, max(256, min(limit, fuzzySearchScanLimit))+min(offset, fuzzySearchScanLimit))
}

func fuzzyMediaWindow(columns string, libraries []LibraryID, predicates string, predicateArgs []any, window int) (string, []any) {
	const maxMergeLibraries = 32
	const maxQueryVariables = 32766
	selectFrom := "SELECT " + columns + " FROM media m WHERE m.trashed_at_ms IS NULL" + mediaExcludeExtrasClause
	order := " ORDER BY 2 COLLATE NOCASE, 1 LIMIT ?"
	if len(libraries) > maxMergeLibraries || len(libraries)*(len(predicateArgs)+1) >= maxQueryVariables {
		placeholders, args := libraryIDPlaceholders(libraries)
		return selectFrom + " AND m.library_id IN (" + placeholders + ")" + predicates + order, append(append(args, predicateArgs...), window)
	}
	branches := make([]string, 0, len(libraries))
	args := make([]any, 0, len(libraries)*(len(predicateArgs)+1)+1)
	for _, library := range libraries {
		branches = append(branches, selectFrom+" AND m.library_id = ?"+predicates)
		args = append(args, library)
		args = append(args, predicateArgs...)
	}
	return strings.Join(branches, " UNION ALL ") + order, append(args, window)
}
