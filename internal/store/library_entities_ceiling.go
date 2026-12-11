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
// links any Media of the Library (trashed, extra and wholly missing Media
// count as reached, never as visible: CORE-4065), and whether any browse-
// visible one passes the ceiling.
type libraryEntityReach struct {
	reaches bool
	visible bool
}

// libraryEntitiesHiddenByCeiling returns the Library's untrashed Entities a
// browse certification ceiling hides (CORE-3832): an Entity that reaches
// Media, its own or a descendant's through kinds at any depth (CORE-3833),
// and none the ceiling admits. Trashed, extra and wholly missing Media count
// as reached but never as visible (CORE-4065), matching what Media browse
// shows. Its title would otherwise reach a Profile that must not see any of
// that Media. An Entity that reaches no Media is not hidden. certClause is
// the browse ceiling for a query whose Media are aliased m, so an AccessGrant
// or a Locked ceiling keeps an Entity visible exactly as it keeps the Media
// visible. No clause hides nothing.
//
// It is the one visibility predicate for Entities under a ceiling: the
// libraryEntities list and every read that names a linked Entity (card
// credits, target links) judge by it with the same kinds, so no read names
// an Entity the list hides.
func libraryEntitiesHiddenByCeiling(ctx context.Context, reader *sql.DB, certClause string, certArgs []any, libraryID LibraryID, kinds map[string][]string) (map[EntityID]bool, error) {
	if certClause == "" {
		return nil, nil
	}
	reach, err := libraryEntityDirectReach(ctx, reader, certClause, certArgs, libraryID)
	if err != nil {
		return nil, err
	}
	if len(kinds) > 0 {
		if err := libraryEntityChildReach(ctx, reader, libraryID, kinds, reach); err != nil {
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

// SetEntityReachKinds wires, by plugin ID, the reach kinds each activated
// plugin's browse plan derives: for each kind, the kinds whose linked
// Entities count as its children. Reads that name a linked Entity judge it
// under a ceiling with its Library plugin's kinds, the ones the
// libraryEntities list is given, so both hide the same Entities.
func (s *Store) SetEntityReachKinds(byPlugin map[string]map[string][]string) {
	snapshot := make(map[string]map[string][]string, len(byPlugin))
	for pluginID, kinds := range byPlugin {
		clone := make(map[string][]string, len(kinds))
		for kind, children := range kinds {
			clone[kind] = slices.Clone(children)
		}
		snapshot[pluginID] = clone
	}
	s.entityReachKinds.Store(&snapshot)
}

// libraryReachKinds returns the wired reach kinds of library's plugin; a
// plugin-less Library, or one whose plugin wired none, has none.
func (s *Store) libraryReachKinds(library Library) map[string][]string {
	snapshot := s.entityReachKinds.Load()
	if snapshot == nil || library.PluginID == nil {
		return nil
	}
	return (*snapshot)[*library.PluginID]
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

// libraryEntityDirectReachSQL renders the query behind
// libraryEntityDirectReach: each untrashed Entity in the Library that links
// any Media of the Library (trashed, extra and wholly missing Media count as
// reached, never as visible: CORE-4065), paired with whether any linked Media
// is browse-visible and passes certClause. certClause's args bind first,
// followed by libraryID twice.
func libraryEntityDirectReachSQL(certClause string) string {
	return `
		SELECT e.id, MAX(CASE WHEN m.trashed_at_ms IS NULL` + mediaExcludeExtrasClause + mediaPresentClause + certClause + ` THEN 1 ELSE 0 END)
		FROM entity e
		JOIN entity_relation r ON r.from_entity_id = e.id
		JOIN media m ON m.id = r.to_media_id
		WHERE e.library_id = ? AND e.trashed_at_ms IS NULL
			AND m.library_id = ?
		GROUP BY e.id
	`
}

// libraryEntityDirectReach reads, for each untrashed Entity in the Library
// that links any Media of the Library (trashed, extra and wholly missing Media
// count as reached, never as visible: CORE-4065), whether any linked Media is
// browse-visible and passes the ceiling. certClause's args bind first: the
// clause sits in the select list.
func libraryEntityDirectReach(ctx context.Context, reader *sql.DB, certClause string, certArgs []any, libraryID LibraryID) (map[EntityID]*libraryEntityReach, error) {
	args := slices.Concat(certArgs, []any{libraryID, libraryID})
	// #nosec G202 -- only closed certification SQL is interpolated; values are bound args.
	rows, err := reader.QueryContext(ctx, libraryEntityDirectReachSQL(certClause), args...)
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
// certification ceiling in filter hides (CORE-3833), by the predicate the
// libraryEntities list uses (libraryEntitiesHiddenByCeiling) with the reach
// kinds of each target Library's plugin. A read that names a linked Entity
// uses it so it never names an Entity the list hides from that Profile.
func (s *Store) entitiesHiddenByCeilingLocked(ctx context.Context, filter LibraryFilter, targets []Entity) (map[EntityID]bool, error) {
	hidden := map[EntityID]bool{}
	if len(targets) == 0 || len(filter.Certification) == 0 {
		return hidden, nil
	}
	byLibrary := map[LibraryID][]EntityID{}
	for _, target := range targets {
		byLibrary[target.LibraryID] = append(byLibrary[target.LibraryID], target.ID)
	}
	libraries, err := loadLibraries(ctx, s.catalogR)
	if err != nil {
		return nil, err
	}
	libraries = slices.DeleteFunc(libraries, func(library Library) bool { return len(byLibrary[library.ID]) == 0 })
	inLibraries, err := s.libraryEntitiesHiddenInLocked(ctx, filter, libraries)
	if err != nil {
		return nil, err
	}
	for _, target := range targets {
		if inLibraries[target.ID] {
			hidden[target.ID] = true
		}
	}
	return hidden, nil
}

// entityHiddenByCeilingLocked reports whether the browse certification
// ceiling in filter hides entity, an untrashed Entity of library, by the rule
// libraryEntitiesHiddenByCeiling applies to the whole Library: it reaches
// Media, its own or a descendant's through the plugin's reach kinds at any
// depth, and none the ceiling admits (trashed, extra and wholly missing Media
// count as reached, never as visible: CORE-4065). It reads only entity's own
// reach, so a read that names one Entity at a time (detail, watchlist rows,
// tags) does not scan the Library per row.
func (s *Store) entityHiddenByCeilingLocked(ctx context.Context, filter LibraryFilter, library Library, entity EntityID) (bool, error) {
	if len(filter.Certification) == 0 {
		return false, nil
	}
	reader, certClause, certArgs, ok := s.libraryCeilingLocked(library, filter)
	if !ok || certClause == "" {
		return false, nil
	}
	children := map[EntityID][]EntityID{}
	if err := libraryEntityDescendants(ctx, reader, library.ID, s.libraryReachKinds(library), map[EntityID]int{entity: 0}, children); err != nil {
		return false, err
	}
	encoded, err := json.Marshal(append([]EntityID{entity}, children[entity]...))
	if err != nil {
		return true, err
	}
	var reached, visible int
	// #nosec G202 -- only closed certification SQL is interpolated; values are bound args.
	err = reader.QueryRowContext(ctx, `
		SELECT COUNT(*), COALESCE(MAX(CASE WHEN m.trashed_at_ms IS NULL`+mediaExcludeExtrasClause+mediaPresentClause+certClause+` THEN 1 ELSE 0 END), 0)
		FROM entity_relation r
		JOIN media m ON m.id = r.to_media_id
		WHERE r.from_entity_id IN (SELECT value FROM json_each(?))
			AND m.library_id = ?
	`, slices.Concat(certArgs, []any{string(encoded), library.ID})...).Scan(&reached, &visible)
	if err != nil {
		return true, err
	}
	return reached > 0 && visible == 0, nil
}

// libraryEntitiesHiddenInLocked returns every Entity of libraries the browse
// certification ceiling in filter hides, by libraryEntitiesHiddenByCeiling
// with each Library plugin's reach kinds. A read that matches Entities across
// Libraries (entity search) leaves these out, so it never names an Entity the
// libraryEntities list hides. No ceiling hides nothing.
func (s *Store) libraryEntitiesHiddenInLocked(ctx context.Context, filter LibraryFilter, libraries []Library) (map[EntityID]bool, error) {
	hidden := map[EntityID]bool{}
	if len(filter.Certification) == 0 {
		return hidden, nil
	}
	for _, library := range libraries {
		reader, certClause, certArgs, ok := s.libraryCeilingLocked(library, filter)
		if !ok || certClause == "" {
			continue
		}
		inLibrary, err := libraryEntitiesHiddenByCeiling(ctx, reader, certClause, certArgs, library.ID, s.libraryReachKinds(library))
		if err != nil {
			return nil, err
		}
		maps.Copy(hidden, inLibrary)
	}
	return hidden, nil
}
