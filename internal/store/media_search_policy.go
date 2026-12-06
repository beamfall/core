package store

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
)

// MediaFieldSearchPolicy is one plugin's declared posture for a Media field.
type MediaFieldSearchPolicy struct {
	PluginID   string
	Field      string
	Type       EntityFieldType
	Searchable bool
}

// ReplaceMediaFieldSearchPolicies atomically replaces the active plugin-scoped
// Media search registry. Duplicate declarations merge by OR; conflicting types
// fail without disturbing the current registry.
func (s *Store) ReplaceMediaFieldSearchPolicies(ctx context.Context, policies []MediaFieldSearchPolicy) error {
	types := map[string]map[string]EntityFieldType{}
	next := map[string]map[string]bool{}
	for _, policy := range policies {
		if !entityIndexNamePattern.MatchString(policy.PluginID) {
			return fmt.Errorf("media field search plugin %q must be a lowercase slug", policy.PluginID)
		}
		if !entityIndexNamePattern.MatchString(policy.Field) {
			return fmt.Errorf("media field search field %q must be a lowercase slug", policy.Field)
		}
		if _, _, ok := entityFieldTableFor(policy.Type); !ok {
			return fmt.Errorf("media field search %s.%s has unknown type %q", policy.PluginID, policy.Field, policy.Type)
		}
		if policy.Searchable && policy.Type != EntityFieldText {
			return fmt.Errorf("media field search %s.%s is searchable but type %q, only text fields can be searchable", policy.PluginID, policy.Field, policy.Type)
		}
		if types[policy.PluginID] == nil {
			types[policy.PluginID] = map[string]EntityFieldType{}
			next[policy.PluginID] = map[string]bool{}
		}
		if prior, ok := types[policy.PluginID][policy.Field]; ok && prior != policy.Type {
			return fmt.Errorf("media field search %s.%s declared as both %q and %q", policy.PluginID, policy.Field, prior, policy.Type)
		}
		types[policy.PluginID][policy.Field] = policy.Type
		next[policy.PluginID][policy.Field] = next[policy.PluginID][policy.Field] || policy.Searchable
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	s.mediaFieldSearchPolicies = next
	return nil
}

func (s *Store) metadataSearchMediaLocked(ctx context.Context, filter LibraryFilter, query string, libraries []Library, scope archiveSearchScope) ([]rankedSourceItem, error) {
	match := mediaFieldFTSQuery(query)
	if match == "" {
		return nil, nil
	}
	catalogPolicies := map[LibraryID][]string{}
	type encryptedPolicy struct {
		library  Library
		fields   []string
		database *encryptedLibraryDB
	}
	var encrypted []encryptedPolicy
	for _, library := range libraries {
		if !libraryVisible(library, filter) || library.PluginID == nil {
			continue
		}
		fields := s.searchableMediaFields(*library.PluginID)
		if len(fields) == 0 {
			continue
		}
		if library.Encrypted {
			db := s.encryptedDBs[library.ID]
			if db != nil && db.state == "unsealed-registered" && db.reader != nil {
				encrypted = append(encrypted, encryptedPolicy{library: library, fields: fields, database: db})
			}
			continue
		}
		catalogPolicies[library.ID] = fields
	}
	partitions := len(encrypted)
	if len(catalogPolicies) > 0 {
		partitions++
	}
	if partitions == 0 {
		return nil, nil
	}
	if err := validateSearchPartitionCount(partitions); err != nil {
		return nil, err
	}
	queries := make([]searchPlaneQuery[rankedSourceItem], 0, partitions)
	for _, policy := range encrypted {
		reader := policy.database.reader
		policies := map[LibraryID][]string{policy.library.ID: append([]string(nil), policy.fields...)}
		pluginID := *policy.library.PluginID
		queries = append(queries, func(queryCtx context.Context, offset, window int) (searchPlanePage[rankedSourceItem], error) {
			return metadataSearchDatabase(queryCtx, reader, filter, match, query, policies, pluginID, scope, offset, window)
		})
	}
	if len(catalogPolicies) > 0 {
		reader, policies := s.catalogR, catalogPolicies
		queries = append(queries, func(queryCtx context.Context, offset, window int) (searchPlanePage[rankedSourceItem], error) {
			return metadataSearchDatabase(queryCtx, reader, filter, match, query, policies, "", scope, offset, window)
		})
	}
	byPlane, err := adaptiveSearchFanout(ctx, fuzzySearchScanLimit, queries, nil)
	if err != nil {
		return nil, err
	}
	var ranked []rankedSourceItem
	for _, items := range byPlane {
		ranked = append(ranked, items...)
	}
	return ranked, nil
}

func (s *Store) searchableMediaFields(pluginID string) []string {
	var fields []string
	for field, searchable := range s.mediaFieldSearchPolicies[pluginID] {
		if searchable {
			fields = append(fields, field)
		}
	}
	sort.Strings(fields)
	return fields
}

func metadataSearchDatabase(ctx context.Context, db *sql.DB, filter LibraryFilter, match, query string, policies map[LibraryID][]string, pluginID string, scope archiveSearchScope, offset, window int) (searchPlanePage[rankedSourceItem], error) {
	var policyClauses []string
	args := []any{match}
	ids := make([]LibraryID, 0, len(policies))
	for id := range policies {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		fields := policies[id]
		placeholders := make([]string, len(fields))
		for i := range fields {
			placeholders[i] = "?"
		}
		policyClauses = append(policyClauses, "(m.library_id = ? AND ft.field IN ("+strings.Join(placeholders, ", ")+"))")
		args = append(args, id)
		for _, field := range fields {
			args = append(args, field)
		}
	}
	if len(policyClauses) == 0 {
		return searchPlanePage[rankedSourceItem]{}, nil
	}
	var certClause string
	var certArgs []any
	if pluginID == "" {
		certClause, certArgs = certificationFilterSQL(filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
	} else {
		certClause, certArgs = planeCertificationFilterSQL(pluginID, filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
	}
	args = append(args, certArgs...)
	sectionClause, sectionArgs := scope.catalogPredicate(ids)
	args = append(args, sectionArgs...)
	args = append(args, window, offset)
	// #nosec G202 -- the generated predicates and joins use fixed SQL and bound values.
	rows, err := db.QueryContext(ctx, `
		SELECT m.id, m.title, m.library_id, m.duration_seconds, group_concat(ft.value, ' ')
		FROM media_field_fts
		JOIN media_field_text ft ON ft.rowid = media_field_fts.rowid
		JOIN media m ON m.id = ft.media_id
		WHERE media_field_fts MATCH ?
		  AND m.trashed_at_ms IS NULL`+mediaExcludeExtrasClause+`
		  AND (`+strings.Join(policyClauses, " OR ")+`)`+certClause+sectionClause+`
		GROUP BY m.id
		ORDER BY MIN(media_field_fts.rank), m.id
		LIMIT ? OFFSET ?
	`, args...)
	if err != nil {
		return searchPlanePage[rankedSourceItem]{}, err
	}
	defer rows.Close()
	matcher := newSearchMatcher(query)
	page := searchPlanePage[rankedSourceItem]{}
	for rows.Next() {
		page.Scanned++
		var id MediaID
		var title, value string
		var libraryID LibraryID
		var duration int
		if err := rows.Scan(&id, &title, &libraryID, &duration, &value); err != nil {
			return searchPlanePage[rankedSourceItem]{}, err
		}
		score := matcher.rank(title, value)
		if score < 0 {
			continue
		}
		page.Rows = append(page.Rows, rankedSourceItem{score: score, item: SourceItem{
			ID: id, Kind: "media", Title: title, LibraryID: libraryID, Summary: mediaDurationSummary(duration),
		}})
	}
	return page, rows.Err()
}

func mediaFieldFTSQuery(query string) string {
	return searchPrefixFTSQuery(strings.Fields(foldSearchText(query)), " OR ")
}

func searchPrefixFTSQuery(words []string, operator string) string {
	terms := make([]string, len(words))
	for i, term := range words {
		terms[i] = `"` + strings.ReplaceAll(term, `"`, `""`) + `"*`
	}
	return strings.Join(terms, operator)
}
