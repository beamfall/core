package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
)

// libraryEntityReach is what one Entity's own Media links reveal: whether it
// links any untrashed Media, and whether any of them passes the ceiling.
type libraryEntityReach struct {
	reaches bool
	visible bool
}

// libraryEntitiesHiddenByCeiling returns the Library's untrashed Entities a
// browse certification ceiling hides (CORE-3832): an Entity that reaches
// Media, its own or a child's, and none the ceiling admits. Its title would
// otherwise reach a Profile that must not see any of that Media. An Entity
// that reaches no Media is not hidden. certClause is the browse ceiling for a
// query whose Media are aliased m, so an AccessGrant or a Locked ceiling
// keeps an Entity visible exactly as it keeps the Media visible. No clause
// hides nothing.
func libraryEntitiesHiddenByCeiling(ctx context.Context, reader *sql.DB, certClause string, certArgs []any, query LibraryEntitiesQuery) (map[EntityID]bool, error) {
	if certClause == "" {
		return nil, nil
	}
	reach, err := libraryEntityDirectReach(ctx, reader, certClause, certArgs, query.LibraryID)
	if err != nil {
		return nil, err
	}
	kinds := libraryEntityReachKinds(query)
	if len(kinds) > 0 {
		if err := libraryEntityChildReach(ctx, reader, query.LibraryID, kinds, reach); err != nil {
			return nil, err
		}
	}
	hidden := map[EntityID]bool{}
	for id, r := range reach {
		if r.reaches && !r.visible {
			hidden[id] = true
		}
	}
	return hidden, nil
}

// libraryEntityReachKinds is query.ReachKinds with the listed kind filled
// from ChildKinds less ParentKinds, the rule libraryEntityLinks counts
// children by, when the map leaves it out.
func libraryEntityReachKinds(query LibraryEntitiesQuery) map[string][]string {
	kinds := map[string][]string{}
	for kind, children := range query.ReachKinds {
		if len(children) > 0 {
			kinds[kind] = children
		}
	}
	if _, ok := kinds[query.Kind]; !ok && query.Kind != "" {
		children := slices.DeleteFunc(slices.Clone(query.ChildKinds), func(kind string) bool {
			return slices.Contains(query.ParentKinds, kind)
		})
		if len(children) > 0 {
			kinds[query.Kind] = children
		}
	}
	return kinds
}

// libraryEntityDirectReach reads, for each untrashed Entity in the Library
// that links untrashed Media of the Library, whether any of them passes the
// ceiling. certClause's args bind first: the clause sits in the select list.
func libraryEntityDirectReach(ctx context.Context, reader *sql.DB, certClause string, certArgs []any, libraryID LibraryID) (map[EntityID]*libraryEntityReach, error) {
	args := slices.Concat(certArgs, []any{libraryID, libraryID})
	// #nosec G202 -- only closed certification SQL is interpolated; values are bound args.
	rows, err := reader.QueryContext(ctx, `
		SELECT e.id, MAX(CASE WHEN 1`+certClause+` THEN 1 ELSE 0 END)
		FROM entity e
		JOIN entity_relation r ON r.from_entity_id = e.id
		JOIN media m ON m.id = r.to_media_id
		WHERE e.library_id = ? AND e.trashed_at_ms IS NULL
			AND m.trashed_at_ms IS NULL AND m.library_id = ?
		GROUP BY e.id
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	reach := map[EntityID]*libraryEntityReach{}
	for rows.Next() {
		var id EntityID
		var visible int
		if err := rows.Scan(&id, &visible); err != nil {
			return nil, err
		}
		reach[id] = &libraryEntityReach{reaches: true, visible: visible == 1}
	}
	return reach, rows.Err()
}

// libraryEntityChildReach folds each child's own Media into the Entities of a
// kind in kinds that the child is linked to, in either direction. It reads
// one hop, as MediaCount does: a child's own children add nothing.
func libraryEntityChildReach(ctx context.Context, reader *sql.DB, libraryID LibraryID, kinds map[string][]string, reach map[EntityID]*libraryEntityReach) error {
	rows, err := reader.QueryContext(ctx, `
		SELECT a.id, a.kind, b.id, b.kind
		FROM entity_relation r
		JOIN entity a ON a.id = r.from_entity_id
		JOIN entity b ON b.id = r.to_entity_id
		WHERE a.id <> b.id AND a.library_id = ? AND b.library_id = ?
			AND a.trashed_at_ms IS NULL AND b.trashed_at_ms IS NULL
	`, libraryID, libraryID)
	if err != nil {
		return err
	}
	defer rows.Close()
	type link struct{ owner, child EntityID }
	var links []link
	for rows.Next() {
		var aID, bID EntityID
		var aKind, bKind string
		if err := rows.Scan(&aID, &aKind, &bID, &bKind); err != nil {
			return err
		}
		if slices.Contains(kinds[aKind], bKind) {
			links = append(links, link{owner: aID, child: bID})
		}
		if slices.Contains(kinds[bKind], aKind) {
			links = append(links, link{owner: bID, child: aID})
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	direct := make(map[EntityID]libraryEntityReach, len(reach))
	for id, r := range reach {
		direct[id] = *r
	}
	for _, l := range links {
		child, ok := direct[l.child]
		if !ok {
			continue
		}
		owner := reach[l.owner]
		if owner == nil {
			owner = &libraryEntityReach{}
			reach[l.owner] = owner
		}
		owner.reaches = true
		owner.visible = owner.visible || child.visible
	}
	return nil
}

// libraryEntityHiddenSQL renders a predicate leaving hidden Entities, aliased
// e, out of a query, with its one bound arg; nothing hidden renders "".
func libraryEntityHiddenSQL(hidden map[EntityID]bool) (string, []any) {
	if len(hidden) == 0 {
		return "", nil
	}
	ids := make([]EntityID, 0, len(hidden))
	for id := range hidden {
		ids = append(ids, id)
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		// An []EntityID is a string slice and always encodes; fail closed.
		return ` AND 0`, nil
	}
	return ` AND e.id NOT IN (SELECT value FROM json_each(?))`, []any{string(encoded)}
}
