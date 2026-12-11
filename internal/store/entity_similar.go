package store

import (
	"context"
	"database/sql"
)

// maxSimilarEntities caps one SimilarEntities read before the browse ceiling
// trims it.
const maxSimilarEntities = 200

// SimilarEntities ranks the Entities of an Entity's kind in its Library by how
// many neighbor Entities they share with it (CORE-3100). An Entity's
// neighbors are the Entities related to it in either direction and the
// Entities related to a Media it is related to: for an artist, its albums,
// the genres and collaborators on its tracks. Neither the Entity nor the
// candidate counts as a shared neighbor. Ties go by title, then id; at most
// limit cards (limit ≤ 0 means 20) come back as Source items of kind
// "entity". The Entity must be visible under the filter, and trashed or
// ceiling-hidden Entities are left out. Nothing here names a plugin kind.
func (s *Store) SimilarEntities(ctx context.Context, entityID EntityID, filter LibraryFilter, limit int) ([]SourceItem, error) {
	if limit <= 0 {
		limit = 20
	}
	limit = min(limit, maxSimilarEntities)
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	plane, err := s.catalogPlaneForEntityLocked(ctx, entityID)
	if err != nil {
		return nil, err
	}
	entity, err := s.visibleEntitySQLFrom(ctx, plane.reader, entityID, filter)
	if err != nil {
		return nil, err
	}
	library, err := s.libraryByIDLocked(ctx, entity.LibraryID)
	if err != nil {
		return nil, err
	}
	// neighbors(of, x): x is related to entity "of" directly, either way, or
	// through a Media both are related to.
	rows, err := plane.reader.QueryContext(ctx, `
		WITH anchor(x) AS (
			SELECT to_entity_id FROM entity_relation
			WHERE from_entity_id = :id AND to_entity_id IS NOT NULL
			UNION
			SELECT from_entity_id FROM entity_relation WHERE to_entity_id = :id
			UNION
			SELECT b.from_entity_id FROM entity_relation a
			JOIN entity_relation b ON b.to_media_id = a.to_media_id
			WHERE a.from_entity_id = :id AND a.to_media_id IS NOT NULL
		),
		shared(c, x) AS (
			SELECT r.from_entity_id, anchor.x FROM anchor
			JOIN entity_relation r ON r.to_entity_id = anchor.x
			UNION
			SELECT r.to_entity_id, anchor.x FROM anchor
			JOIN entity_relation r ON r.from_entity_id = anchor.x AND r.to_entity_id IS NOT NULL
			UNION
			SELECT b.from_entity_id, anchor.x FROM anchor
			JOIN entity_relation a ON a.from_entity_id = anchor.x AND a.to_media_id IS NOT NULL
			JOIN entity_relation b ON b.to_media_id = a.to_media_id
		)
		SELECT ce.id, ce.title
		FROM shared
		JOIN entity ce ON ce.id = shared.c
		JOIN entity xe ON xe.id = shared.x AND xe.trashed_at_ms IS NULL
		WHERE ce.kind = :kind AND ce.library_id = :library AND ce.trashed_at_ms IS NULL
		  AND ce.id <> :id AND shared.x <> :id AND shared.x <> shared.c
		GROUP BY ce.id
		ORDER BY COUNT(DISTINCT shared.x) DESC, ce.title, ce.id
		LIMIT :cap
	`,
		sql.Named("id", entity.ID), sql.Named("kind", entity.Kind),
		sql.Named("library", entity.LibraryID), sql.Named("cap", maxSimilarEntities))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []SourceItem{}
	var targets []Entity
	for rows.Next() {
		var id EntityID
		var title string
		if err := rows.Scan(&id, &title); err != nil {
			return nil, err
		}
		// Library-level restricted flag, as RelatedEntityGroups sets it.
		items = append(items, SourceItem{ID: MediaID(id), Kind: "entity", Title: title, Restricted: library.IsRestricted, LibraryID: entity.LibraryID})
		targets = append(targets, Entity{ID: id, LibraryID: entity.LibraryID})
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	hidden, err := s.entitiesHiddenByCeilingLocked(ctx, filter, targets)
	if err != nil {
		return nil, err
	}
	kept := items[:0]
	for _, item := range items {
		if !hidden[EntityID(item.ID)] && len(kept) < limit {
			kept = append(kept, item)
		}
	}
	if _, err := s.annotateEntityCardsLocked(ctx, filter, kept, ""); err != nil {
		return nil, err
	}
	return kept, nil
}
