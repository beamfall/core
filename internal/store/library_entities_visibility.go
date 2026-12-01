package store

import "slices"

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

// clause renders the predicate for the Entity aliased e whose child Entities
// of the named kinds count as its own: e reaches no Media, or reaches one the
// caller can see. Reached Media match the card's Media count: untrashed, in
// e's Library, linked to e or to a linked untrashed child of those kinds.
func (v *entityMediaVisibility) clause(children []string) (string, []any) {
	owners := `vr.from_entity_id = e.id`
	var ownerArgs []any
	if len(children) > 0 {
		in := sqlPlaceholders(len(children))
		owners = `vr.from_entity_id IN (SELECT e.id
				UNION
				SELECT vc.id FROM entity_relation vl JOIN entity vc ON vc.id = vl.to_entity_id
				WHERE vl.from_entity_id = e.id AND vc.id <> e.id AND vc.library_id = e.library_id
					AND vc.trashed_at_ms IS NULL AND vc.kind IN (` + in + `)
				UNION
				SELECT vc.id FROM entity_relation vl JOIN entity vc ON vc.id = vl.from_entity_id
				WHERE vl.to_entity_id = e.id AND vc.id <> e.id AND vc.library_id = e.library_id
					AND vc.trashed_at_ms IS NULL AND vc.kind IN (` + in + `))`
		for range 2 {
			for _, kind := range children {
				ownerArgs = append(ownerArgs, kind)
			}
		}
	}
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
