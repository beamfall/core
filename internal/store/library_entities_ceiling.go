package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"slices"
	"strings"
)

// libraryEntityReach is what one Entity's own Media links reveal: whether it
// links any untrashed Media, and whether any of them passes the ceiling.
type libraryEntityReach struct {
	reaches bool
	visible bool
}

// libraryEntitiesHiddenByCeiling returns the Library's untrashed Entities a
// browse certification ceiling hides (CORE-3832): an Entity that reaches
// Media, its own or a descendant's at any depth (CORE-3833), and none the
// ceiling admits. Its title would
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

// libraryEntityChildReach folds each child's reach into the Entities of a
// kind in kinds that the child is linked to, in either direction, and repeats
// until nothing changes, so an Entity reaches its children's children at any
// depth (CORE-3833). A link cycle still ends: each Entity's reach only ever
// gains Media, then gains a visible one.
func libraryEntityChildReach(ctx context.Context, reader *sql.DB, libraryID LibraryID, kinds map[string][]string, reach map[EntityID]*libraryEntityReach) error {
	links, err := libraryEntityReachLinks(ctx, reader, libraryID, kinds)
	if err != nil {
		return err
	}
	for changed := true; changed; {
		changed = false
		for _, l := range links {
			child, ok := reach[l.child]
			if !ok {
				continue
			}
			owner := reach[l.owner]
			if owner == nil {
				owner = &libraryEntityReach{reaches: true}
				reach[l.owner] = owner
				changed = true
			}
			if child.visible && !owner.visible {
				owner.visible = true
				changed = true
			}
		}
	}
	return nil
}

// libraryEntityReachLink is one owner Entity reaching a child's Media.
type libraryEntityReachLink struct{ owner, child EntityID }

// libraryEntityReachLinks reads the Library's untrashed Entity links whose
// child kind kinds pairs with the owner's kind, in either direction.
func libraryEntityReachLinks(ctx context.Context, reader *sql.DB, libraryID LibraryID, kinds map[string][]string) ([]libraryEntityReachLink, error) {
	rows, err := reader.QueryContext(ctx, `
		SELECT a.id, a.kind, b.id, b.kind
		FROM entity_relation r
		JOIN entity a ON a.id = r.from_entity_id
		JOIN entity b ON b.id = r.to_entity_id
		WHERE a.id <> b.id AND a.library_id = ? AND b.library_id = ?
			AND a.trashed_at_ms IS NULL AND b.trashed_at_ms IS NULL
	`, libraryID, libraryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var links []libraryEntityReachLink
	for rows.Next() {
		var aID, bID EntityID
		var aKind, bKind string
		if err := rows.Scan(&aID, &aKind, &bID, &bKind); err != nil {
			return nil, err
		}
		if slices.Contains(kinds[aKind], bKind) {
			links = append(links, libraryEntityReachLink{owner: aID, child: bID})
		}
		if slices.Contains(kinds[bKind], aKind) {
			links = append(links, libraryEntityReachLink{owner: bID, child: aID})
		}
	}
	return links, rows.Err()
}

// libraryEntityDescendants adds to children, each listed Entity's one-hop
// children, every Entity the listed Entity reaches through kinds at any
// depth, so its Media count reads the reach that decides whether it is
// hidden (CORE-3833). The count still applies the ceiling to each Media.
func libraryEntityDescendants(ctx context.Context, reader *sql.DB, libraryID LibraryID, kinds map[string][]string, index map[EntityID]int, children map[EntityID][]EntityID) error {
	var pairs []string
	var args []any
	for _, parent := range slices.Sorted(maps.Keys(kinds)) {
		for _, child := range kinds[parent] {
			pairs = append(pairs, `(?, ?)`)
			args = append(args, parent, child)
		}
	}
	if len(pairs) == 0 || len(index) == 0 {
		return nil
	}
	for _, id := range slices.Sorted(maps.Keys(index)) {
		args = append(args, id)
	}
	args = append(args, libraryID, libraryID)
	// UNION drops repeated (root, id, kind) rows, which ends a link cycle.
	// #nosec G202 -- only generated placeholders and fixed SQL are interpolated; ids and kinds are bound args.
	rows, err := reader.QueryContext(ctx, `
		WITH RECURSIVE vkind(parent, child) AS (VALUES `+strings.Join(pairs, `, `)+`),
		vreach(root, id, kind) AS (
			SELECT e.id, e.id, e.kind FROM entity e WHERE e.id IN (`+sqlPlaceholders(len(index))+`)
			UNION `+libraryEntityDescendantHop(`from_entity_id`, `to_entity_id`)+`
			UNION `+libraryEntityDescendantHop(`to_entity_id`, `from_entity_id`)+`)
		SELECT DISTINCT root, id FROM vreach WHERE id <> root
	`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	seen := map[EntityID]map[EntityID]bool{}
	for id, kids := range children {
		seen[id] = map[EntityID]bool{}
		for _, kid := range kids {
			seen[id][kid] = true
		}
	}
	for rows.Next() {
		var root, id EntityID
		if err := rows.Scan(&root, &id); err != nil {
			return err
		}
		if seen[root] == nil {
			seen[root] = map[EntityID]bool{}
		}
		if !seen[root][id] {
			seen[root][id] = true
			children[root] = append(children[root], id)
		}
	}
	return rows.Err()
}

// libraryEntityDescendantHop renders one recursive step of
// libraryEntityDescendants: the untrashed Entities of the Library related to
// a reached one through vl.near = id, vl.far = child, of a kind vkind pairs
// with the reached kind. CROSS JOIN keeps each step seeking from the reached
// ids rather than scanning the Library's Entities.
func libraryEntityDescendantHop(near, far string) string {
	return `SELECT vreach.root, vc.id, vc.kind FROM vreach
			CROSS JOIN entity_relation vl ON vl.` + near + ` = vreach.id
			CROSS JOIN entity vc ON vc.id = vl.` + far + `
			JOIN vkind ON vkind.parent = vreach.kind AND vkind.child = vc.kind
			WHERE vc.id <> vreach.root AND vc.library_id = ? AND vc.trashed_at_ms IS NULL`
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

// libraryCeilingLocked returns the reader holding library's catalog and the
// browse certification ceiling filter puts on its Media, as a clause for a
// query whose Media are aliased m. ok is false for a sealed Encrypted Library,
// which has no readable plane.
func (s *Store) libraryCeilingLocked(library Library, filter LibraryFilter) (reader *sql.DB, certClause string, certArgs []any, ok bool) {
	if !library.Encrypted {
		certClause, certArgs = certificationFilterSQL(filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
		return s.catalogR, certClause, certArgs, true
	}
	db := s.encryptedDBs[library.ID]
	if db == nil || db.state != "unsealed-registered" || db.reader == nil {
		return nil, "", nil, false
	}
	pluginID := ""
	if library.PluginID != nil {
		pluginID = *library.PluginID
	}
	certClause, certArgs = planeCertificationFilterSQL(pluginID, filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
	return db.reader, certClause, certArgs, true
}

// entitiesHiddenByCeilingLocked returns which of targets the browse
// certification ceiling in filter hides (CORE-3833): an Entity that reaches
// Media and none the ceiling admits. With no browse plan to name child kinds,
// an Entity reaches its own Media and those of the Entities that declare a
// relation to it, at any depth: the rule a plan derives its reach kinds by.
// A read that names a linked Entity uses it so the title of an Entity whose
// Media a restricted Profile may not browse never reaches that Profile.
func (s *Store) entitiesHiddenByCeilingLocked(ctx context.Context, filter LibraryFilter, targets []Entity) (map[EntityID]bool, error) {
	hidden := map[EntityID]bool{}
	if len(targets) == 0 || len(filter.Certification) == 0 {
		return hidden, nil
	}
	byLibrary := map[LibraryID]map[EntityID]bool{}
	for _, target := range targets {
		if byLibrary[target.LibraryID] == nil {
			byLibrary[target.LibraryID] = map[EntityID]bool{}
		}
		byLibrary[target.LibraryID][target.ID] = true
	}
	libraries, err := loadLibraries(ctx, s.catalogR)
	if err != nil {
		return nil, err
	}
	for _, library := range libraries {
		ids := byLibrary[library.ID]
		if len(ids) == 0 {
			continue
		}
		reader, certClause, certArgs, ok := s.libraryCeilingLocked(library, filter)
		if !ok || certClause == "" {
			continue
		}
		sorted := slices.Sorted(maps.Keys(ids))
		for start := 0; start < len(sorted); start += engagementChunkSize {
			chunk := sorted[start:min(start+engagementChunkSize, len(sorted))]
			if err := entitiesHiddenInLibrary(ctx, reader, library.ID, certClause, certArgs, chunk, hidden); err != nil {
				return nil, err
			}
		}
	}
	return hidden, nil
}

// entitiesHiddenInLibrary marks in hidden each of ids, Entities of one
// Library, that reaches Media of that Library, its own or those of an Entity
// relating to it at any depth, and none certClause admits. UNION drops a
// repeated (root, id) row, which ends a link cycle.
func entitiesHiddenInLibrary(ctx context.Context, reader *sql.DB, libraryID LibraryID, certClause string, certArgs []any, ids []EntityID, hidden map[EntityID]bool) error {
	args := make([]any, 0, len(ids)+2+len(certArgs))
	for _, id := range ids {
		args = append(args, id)
	}
	args = append(args, libraryID, libraryID)
	args = append(args, certArgs...)
	args = append(args, libraryID)
	// #nosec G202 -- only generated placeholders and closed certification SQL are interpolated; values are bound args.
	rows, err := reader.QueryContext(ctx, `
		WITH RECURSIVE vreach(root, id) AS (
			SELECT e.id, e.id FROM entity e
			WHERE e.id IN (`+sqlPlaceholders(len(ids))+`) AND e.library_id = ?
			UNION
			SELECT vreach.root, vc.id FROM vreach
			CROSS JOIN entity_relation vl ON vl.to_entity_id = vreach.id
			CROSS JOIN entity vc ON vc.id = vl.from_entity_id
			WHERE vc.library_id = ? AND vc.trashed_at_ms IS NULL
		)
		SELECT vreach.root, MAX(CASE WHEN 1`+certClause+` THEN 1 ELSE 0 END)
		FROM vreach
		CROSS JOIN entity_relation r ON r.from_entity_id = vreach.id
		CROSS JOIN media m ON m.id = r.to_media_id
		WHERE m.trashed_at_ms IS NULL AND m.library_id = ?
		GROUP BY vreach.root
	`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id EntityID
		var visible int
		if err := rows.Scan(&id, &visible); err != nil {
			return err
		}
		if visible == 0 {
			hidden[id] = true
		}
	}
	return rows.Err()
}
