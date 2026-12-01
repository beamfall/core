package store

import (
	"context"
	"database/sql"
	"maps"
	"slices"
	"strings"
)

// entityItemsSQL returns one declared kind across visible Libraries, ordered
// by title, with field filters and browse rules applied before pagination.
// Callers hold s.mu.
func (s *Store) entityItemsSQL(ctx context.Context, filter LibraryFilter, query SourceQuery, limit, offset int) ([]SourceItem, error) {
	visible, err := s.visibleLibraryIDsLocked(ctx, filter)
	if err != nil {
		return nil, err
	}
	if len(visible) == 0 {
		return []SourceItem{}, nil
	}
	statement, args, err := s.entityItemsSelection(query, filter, visible, false, "")
	if err != nil {
		return nil, err
	}
	return queryEntitySourceItems(ctx, s.catalogR, statement+`
		ORDER BY e.title COLLATE NOCASE, e.id LIMIT ? OFFSET ?`, append(args, limit, offset)...)
}

func (s *Store) entityItemsSelection(query SourceQuery, filter LibraryFilter, visible []LibraryID, encrypted bool, pluginID string) (string, []any, error) {
	joins, args, err := s.entityFilterJoins(query.EntityKind, query.EntityFieldFilters)
	if err != nil {
		return "", nil, err
	}
	libraries, libraryArgs := libraryIDPlaceholders(visible)
	args = append(args, query.EntityKind)
	args = append(args, libraryArgs...)
	var browse strings.Builder
	switch {
	case encrypted:
		predicate, sourceArgs := entityBrowseSourceSQL(query.EntityBrowseSources[pluginID])
		if predicate != "" {
			browse.WriteString(" AND " + predicate)
			args = append(args, sourceArgs...)
		}
	case len(query.EntityBrowseSources) > 0:
		joins = ` JOIN library l ON l.id = e.library_id` + joins
		for _, pluginID := range slices.Sorted(maps.Keys(query.EntityBrowseSources)) {
			predicate, sourceArgs := entityBrowseSourceSQL(query.EntityBrowseSources[pluginID])
			if predicate == "" {
				continue
			}
			// IS NOT also admits Libraries whose plugin_id is NULL.
			browse.WriteString(` AND (l.plugin_id IS NOT ? OR ` + predicate + `)`)
			args = append(args, pluginID)
			args = append(args, sourceArgs...)
		}
	}
	if visibility := planeEntityVisibility(filter, encrypted, pluginID); visibility != nil {
		// An Entity whose Media the ceiling hides is not listed (CORE-3832).
		clause, visibleArgs := visibility.declaredChildrenClause()
		browse.WriteString(" AND " + clause)
		args = append(args, visibleArgs...)
	}
	return `
		SELECT e.id, e.title, e.library_id FROM entity e` + joins + `
		WHERE e.kind = ? AND e.library_id IN (` + libraries + `)
			AND e.trashed_at_ms IS NULL` + browse.String(), args, nil
}

func queryEntitySourceItems(ctx context.Context, reader *sql.DB, statement string, args ...any) ([]SourceItem, error) {
	rows, err := reader.QueryContext(ctx, statement, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []SourceItem{}
	for rows.Next() {
		var id EntityID
		var title string
		var libraryID LibraryID
		if err := rows.Scan(&id, &title, &libraryID); err != nil {
			return nil, err
		}
		items = append(items, SourceItem{ID: MediaID(id), Kind: "entity", Title: title, LibraryID: libraryID})
	}
	return items, rows.Err()
}

// creditRoleEntitySelection restricts each Library to person relations
// declared by its plugin, reading the credit beside its Media.
func creditRoleEntitySelection(joins string, fieldArgs []any, kind string, ids []LibraryID, relations []string, rolePredicate string, roleArgs []any, cert string, certArgs []any) (string, []any) {
	libraries, libraryArgs := libraryIDPlaceholders(ids)
	args := append(slices.Clone(fieldArgs), kind)
	args = append(args, libraryArgs...)
	for _, relation := range relations {
		args = append(args, relation)
	}
	args = append(args, roleArgs...)
	args = append(args, certArgs...)
	return `
		SELECT e.id, e.title, e.library_id FROM entity e` + joins + `
		WHERE e.kind = ? AND e.library_id IN (` + libraries + `) AND e.trashed_at_ms IS NULL
		  AND EXISTS (
			SELECT 1 FROM entity_relation r JOIN media m ON m.id = r.to_media_id
			WHERE r.from_entity_id = e.id AND m.library_id = e.library_id
			  AND m.trashed_at_ms IS NULL AND r.relation IN (` + sqlPlaceholders(len(relations)) + `)` +
		rolePredicate + cert + `)`, args
}
