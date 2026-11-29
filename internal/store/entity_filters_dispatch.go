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
	joins, args, err := s.entityFilterJoins(query.EntityKind, query.EntityFieldFilters)
	if err != nil {
		return nil, err
	}
	libraries, libraryArgs := libraryIDPlaceholders(visible)
	args = append(args, query.EntityKind)
	args = append(args, libraryArgs...)
	var browse strings.Builder
	if len(query.EntityBrowseSources) > 0 {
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
	args = append(args, limit, offset)
	//nolint:gosec // G202: SQL fragments are generated internally; values remain bound.
	return queryEntitySourceItems(ctx, s.catalogR, `
		SELECT e.id, e.title, e.library_id FROM entity e`+joins+`
		WHERE e.kind = ? AND e.library_id IN (`+libraries+`)
			AND e.trashed_at_ms IS NULL`+browse.String()+`
		ORDER BY e.title COLLATE NOCASE, e.id
		LIMIT ? OFFSET ?
	`, args...)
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

// creditRoleEntityItemsLocked restricts each Library to person relations
// declared for its own plugin, reading the credit beside its Media.
func (s *Store) creditRoleEntityItemsLocked(ctx context.Context, filter LibraryFilter, query SourceQuery, limit, offset int) ([]SourceItem, error) {
	libraries, err := s.layoutSourceLibrariesLocked(ctx, filter, query.Layout)
	if err != nil {
		return nil, err
	}
	if len(libraries) == 0 {
		return []SourceItem{}, nil
	}
	joins, fieldArgs, err := s.entityFilterJoins(query.EntityKind, query.EntityFieldFilters)
	if err != nil {
		return nil, err
	}
	rolePredicate, roleArgs := attributeValueSQL(EntityBrowseSource{
		Attribute: LayoutCreditRoleAttribute, Value: query.Layout.CreditRole,
	})
	items := []SourceItem{}
	readLimit, readOffset := limit, offset
	if len(libraries) > 1 {
		readLimit, readOffset = limit+offset, 0
		if readLimit <= offset {
			readLimit = -1
		}
	}
	for id, library := range libraries {
		relations := library.rules.CreditRelations
		if len(relations) == 0 {
			continue
		}
		args := append(slices.Clone(fieldArgs), query.EntityKind, id)
		for _, relation := range relations {
			args = append(args, relation)
		}
		args = append(args, roleArgs...)
		cert, certArgs := planeCertificationFilterSQL(library.pluginID, filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
		args = append(args, certArgs...)
		args = append(args, readLimit, readOffset)
		// #nosec G202 -- predicates contain only closed SQL and bound values.
		page, err := queryEntitySourceItems(ctx, library.reader, `
			SELECT e.id, e.title, e.library_id FROM entity e`+joins+`
			WHERE e.kind = ? AND e.library_id = ? AND e.trashed_at_ms IS NULL
			  AND EXISTS (
				SELECT 1 FROM entity_relation r JOIN media m ON m.id = r.to_media_id
				WHERE r.from_entity_id = e.id AND m.library_id = e.library_id
				  AND m.trashed_at_ms IS NULL AND r.relation IN (`+sqlPlaceholders(len(relations))+`)`+
			rolePredicate+cert+`)
			ORDER BY e.title COLLATE NOCASE, e.id
			LIMIT ? OFFSET ?
		`, args...)
		if err != nil {
			return nil, err
		}
		items = append(items, page...)
	}
	if len(libraries) == 1 {
		return items, nil
	}
	slices.SortFunc(items, compareSourceTitles)
	return pageOf(items, limit, offset), nil
}

// SQLite NOCASE only folds ASCII. Use the same comparison when merging
// Libraries so the order is independent of how many planes were read.
func compareSourceTitles(a, b SourceItem) int {
	foldASCII := func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}
	if c := strings.Compare(strings.Map(foldASCII, a.Title), strings.Map(foldASCII, b.Title)); c != 0 {
		return c
	}
	return strings.Compare(string(a.ID), string(b.ID))
}
