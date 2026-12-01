package store

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// entityMediaVisibility keeps Entity reads to the Entities a certification
// ceiling lets the caller see (CORE-3832). An Entity that reaches Media, its
// own or its child Entities', but none the caller can see is neither listed,
// totalled nor linked: its title would name something the caller may not
// browse. An Entity that reaches no Media at all says nothing about hidden
// Media and stays. Visibility is the Media browse's certification filter, so
// Locked ceilings and AccessGrants keep an Entity as they keep its Media.
type entityMediaVisibility struct {
	certClause string
	certArgs   []any
	// reach maps each kind to the child kinds whose Media it reaches.
	reach map[string][]string
}

// newEntityMediaVisibility returns nil when no ceiling for the Library's
// plugin hides Media from this read, so unrestricted reads pay nothing.
func newEntityMediaVisibility(filter LibraryFilter, pluginID string, reach map[string][]string, certify func() (string, []any)) *entityMediaVisibility {
	restricts := pluginID != "" && slices.ContainsFunc(filter.Certification, func(c CertificationConstraint) bool {
		return c.PluginID == pluginID && (!c.Locked || filter.PlaybackGate)
	})
	if !restricts {
		return nil
	}
	clause, args := certify()
	if clause == "" {
		return nil
	}
	return &entityMediaVisibility{certClause: clause, certArgs: args, reach: reach}
}

// maxEntityReachDepth bounds how many relation hops below an Entity its
// reached Media are read from (CORE-3833): deep enough for any declared
// hierarchy, and a cycle in the relations still ends.
const maxEntityReachDepth = 4

// clause renders the predicate for the Entity aliased e whose child Entities
// of the named kinds count as its own: e reaches no Media, or reaches one the
// caller can see. Reached Media match the card's Media count: untrashed, in
// e's Library, linked to e or to a linked untrashed descendant. The first hop
// takes children of the named kinds, deeper hops each child kind's own reach,
// down to maxEntityReachDepth hops (CORE-3833).
func (v *entityMediaVisibility) clause(children []string) (string, []any) {
	if len(children) == 0 {
		return v.predicate(`vr.from_entity_id = e.id`, nil)
	}
	var pairs []string
	var pairArgs []any
	for _, child := range children {
		pairs = append(pairs, `('', ?)`)
		pairArgs = append(pairArgs, child)
	}
	for _, parent := range slices.Sorted(maps.Keys(v.reach)) {
		for _, child := range v.reach[parent] {
			pairs = append(pairs, `(?, ?)`)
			pairArgs = append(pairArgs, parent, child)
		}
	}
	// The root's kind is '' so the first hop reads the named children.
	return v.predicate(`vr.from_entity_id IN (WITH RECURSIVE
				vkind(parent, child) AS (VALUES `+strings.Join(pairs, `, `)+`),
				vreach(id, kind, depth) AS (SELECT e.id, '', 0
					UNION `+reachHop(`from_entity_id`, `to_entity_id`, true)+`
					UNION `+reachHop(`to_entity_id`, `from_entity_id`, true)+`)
				SELECT id FROM vreach)`, pairArgs)
}

// reachHop renders one recursive step of vreach: the untrashed Entities of
// e's Library related to a reached one through vl.near = id, vl.far = child.
// byKind keeps the step to the child kinds vkind pairs with the reached kind.
func reachHop(near, far string, byKind bool) string {
	// CROSS JOIN keeps each hop seeking from the reached ids: a plain JOIN
	// lets SQLite scan every Entity of e's Library per step.
	hop := `SELECT vc.id, vc.kind, vreach.depth + 1 FROM vreach
					CROSS JOIN entity_relation vl ON vl.` + near + ` = vreach.id
					CROSS JOIN entity vc ON vc.id = vl.` + far
	if byKind {
		hop += `
					JOIN vkind ON vkind.parent = vreach.kind AND vkind.child = vc.kind`
	}
	return hop + `
					WHERE vreach.depth < ` + strconv.Itoa(maxEntityReachDepth) + ` AND vc.id <> e.id
						AND vc.library_id = e.library_id AND vc.trashed_at_ms IS NULL`
}

// predicate renders "e reaches no Media, or one the caller can see" for the
// Entity aliased e, whose reached Media are those linked to the owners: an
// IN over Entity ids that ownerArgs bind.
func (v *entityMediaVisibility) predicate(owners string, ownerArgs []any) (string, []any) {
	// One IN over the owners and CROSS JOIN keep the read driven by e's own
	// relations (entity_relation_media_uq): with no ANALYZE statistics an OR
	// or a plain JOIN lets SQLite scan every Media in the Library per Entity.
	reached := `SELECT 1 FROM entity_relation vr CROSS JOIN media m ON m.id = vr.to_media_id
			WHERE ` + owners + ` AND vr.to_media_id IS NOT NULL
				AND m.library_id = e.library_id AND m.trashed_at_ms IS NULL`
	args := slices.Concat(ownerArgs, ownerArgs, v.certArgs)
	return `(NOT EXISTS (` + reached + `) OR EXISTS (` + reached + v.certClause + `))`, args
}

// kindsClause renders " AND ..." applying clause to each named kind with that
// kind's reach, for a read over several kinds; nil renders nothing.
func (v *entityMediaVisibility) kindsClause(kinds []string) (string, []any) {
	if v == nil {
		return "", nil
	}
	var sql string
	var args []any
	for _, kind := range kinds {
		clause, clauseArgs := v.clause(v.reach[kind])
		sql += ` AND (e.kind <> ? OR ` + clause + `)`
		args = append(args, kind)
		args = append(args, clauseArgs...)
	}
	return sql, args
}

// declaredChildrenClause renders the predicate for a read with no browse plan
// to name child kinds: e reaches its own Media and those of the Entities that
// declare a relation to it, the child kinds a plan derives from declarations,
// and so on down to maxEntityReachDepth hops (CORE-3833).
func (v *entityMediaVisibility) declaredChildrenClause() (string, []any) {
	return v.predicate(`vr.from_entity_id IN (WITH RECURSIVE
				vreach(id, kind, depth) AS (SELECT e.id, '', 0
					UNION `+reachHop(`to_entity_id`, `from_entity_id`, false)+`)
				SELECT id FROM vreach)`, nil)
}

// planeEntityVisibility returns the visibility for an Entity read on one
// plane: the catalog, whose clause covers every plugin's Libraries, or an
// Encrypted Library's, whose clause covers its pluginID. nil hides nothing.
func planeEntityVisibility(filter LibraryFilter, encrypted bool, pluginID string) *entityMediaVisibility {
	clause, args := certificationFilterSQL(filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
	if encrypted {
		clause, args = planeCertificationFilterSQL(pluginID, filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
	}
	if clause == "" {
		return nil
	}
	return &entityMediaVisibility{certClause: clause, certArgs: args}
}

// hiddenEntitiesLocked reports which of entities the certification ceiling
// in filter hides (CORE-3832): each reaches Media, by declaredChildrenClause,
// and the caller can see none of them. An Entity whose Library is unknown or
// sealed counts as hidden. Callers hold s.mu.
func (s *Store) hiddenEntitiesLocked(ctx context.Context, filter LibraryFilter, entities []Entity) (map[EntityID]bool, error) {
	hidden := map[EntityID]bool{}
	if len(entities) == 0 || planeEntityVisibility(filter, false, "") == nil {
		return hidden, nil
	}
	byLibrary := map[LibraryID][]any{}
	for _, entity := range entities {
		hidden[entity.ID] = true
		byLibrary[entity.LibraryID] = append(byLibrary[entity.LibraryID], entity.ID)
	}
	libraries, err := loadLibraries(ctx, s.catalogR)
	if err != nil {
		return nil, err
	}
	for _, library := range libraries {
		ids := byLibrary[library.ID]
		reader, pluginID := s.catalogR, ""
		if library.PluginID != nil {
			pluginID = *library.PluginID
		}
		if library.Encrypted {
			db := s.encryptedDBs[library.ID]
			if db == nil || db.state != "unsealed-registered" || db.reader == nil {
				continue
			}
			reader = db.reader
		}
		visibility := planeEntityVisibility(filter, library.Encrypted, pluginID)
		if visibility == nil {
			for _, id := range ids {
				delete(hidden, id.(EntityID))
			}
			continue
		}
		clause, args := visibility.declaredChildrenClause()
		for start := 0; start < len(ids); start += engagementChunkSize {
			chunk := ids[start:min(start+engagementChunkSize, len(ids))]
			// #nosec G202 -- the predicate uses fixed SQL fragments and bound args.
			rows, err := reader.QueryContext(ctx, `SELECT e.id FROM entity e WHERE e.id IN (`+
				sqlPlaceholders(len(chunk))+`) AND `+clause, slices.Concat(chunk, args)...)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var id EntityID
				if err := rows.Scan(&id); err != nil {
					_ = rows.Close()
					return nil, err
				}
				delete(hidden, id)
			}
			if err := rows.Err(); err != nil {
				_ = rows.Close()
				return nil, err
			}
			if err := rows.Close(); err != nil {
				return nil, err
			}
		}
	}
	return hidden, nil
}
