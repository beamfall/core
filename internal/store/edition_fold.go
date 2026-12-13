package store

import (
	"context"
	"database/sql"
	"slices"
)

// Edition folding (CORE-2475) lists one card per edition-of group on the
// discovery surfaces that fold: Library browse, the all-items Source, and the
// Media of a non-container Entity (a person or category page). The group is
// every Media connected through edition-of in either direction, chains
// included; its representative is, among the Media the surface may present, the
// one that is not itself an edition, else the lowest Media ID. That is the
// rail rule (CORE-2467), so a browse card and a Related card name the same
// cut. Library browse filters and searches before it folds, so a group shows
// when any cut matches, under the representative among the cuts that match.
// A container's ordered Media never fold: they are the play-next seed
// (MediaForEntity, next-up) and must list every member.

// editionFoldHiddenSQL selects the Media an edition fold hides: each member of
// an edition-of group that a visible member of the same group outranks. A
// non-edition outranks an edition, then the lower Media ID wins, so what stays
// is the representative among the Media visible matches. visible is a WHERE
// body over the media table aliased m; its bound values follow any the caller
// binds before it. The walk starts once from each Media in an edition
// relation, so it costs the sum of the squared group sizes over the plane: a
// group is a handful of cuts of one work. It ranks by comparison, not by a
// sorted window, and CROSS JOIN pins the walk outermost with Media read by
// primary key, so a caller streaming rows in title-index order keeps doing so.
func editionFoldHiddenSQL(visible string) string {
	return editionOutrankSQL(visible, "seed")
}

// editionOutrankSQL selects columns from the pairs (seed, id) where id, a
// visible member of seed's edition group, outranks seed.
func editionOutrankSQL(visible, columns string) string {
	return `
		WITH RECURSIVE edition_edge(a, b) AS (
			SELECT from_media_id, to_media_id FROM media_relation WHERE relation = 'edition-of'
			UNION
			SELECT to_media_id, from_media_id FROM media_relation WHERE relation = 'edition-of'
		), edition_member(seed, id) AS (
			SELECT a, a FROM edition_edge
			UNION
			SELECT g.seed, e.b FROM edition_member g JOIN edition_edge e ON e.a = g.id
		), edition_rank(seed, id, seed_edition, id_edition) AS (
			SELECT g.seed, g.id,
				EXISTS (SELECT 1 FROM media_relation x WHERE x.from_media_id = g.seed AND x.relation = 'edition-of'),
				EXISTS (SELECT 1 FROM media_relation x WHERE x.from_media_id = g.id AND x.relation = 'edition-of')
			FROM edition_member g CROSS JOIN media m ON m.id = g.id
			WHERE g.id <> g.seed AND ` + visible + `
		)
		SELECT ` + columns + ` FROM edition_rank
		WHERE id_edition < seed_edition OR (id_edition = seed_edition AND id < seed)`
}

// editionOutrankers maps each visible Media of the browsed Libraries on
// reader's plane to the visible members of its edition group that outrank it.
// Library browse folds in Go with it, after its filters, so the
// representative is chosen among the Media that match.
func editionOutrankers(ctx context.Context, reader *sql.DB, visible []LibraryID, certify func() (string, []any)) (map[MediaID][]MediaID, error) {
	// The unary + keeps the fold's Media lookups on the primary key.
	where, args := libraryVisibleMediaClause("+m.library_id", visible, certify)
	// #nosec G202 -- the visible clause holds generated placeholders and closed certification SQL.
	rows, err := reader.QueryContext(ctx, editionOutrankSQL(where, "seed, id"), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	outrankers := map[MediaID][]MediaID{}
	for rows.Next() {
		var seed, id MediaID
		if err := rows.Scan(&seed, &id); err != nil {
			return nil, err
		}
		outrankers[seed] = append(outrankers[seed], id)
	}
	return outrankers, rows.Err()
}

// foldEditionCandidates returns a new slice with one candidate per edition
// group, then without the muted ones. A candidate drops when another candidate
// outranks it, so the group's card is the representative among candidates.
// Mute applies after the fold, as on the rails: a muted representative hides
// its group instead of surfacing another cut.
func foldEditionCandidates(candidates []libraryBrowseCandidate, outrankers map[MediaID][]MediaID, muted map[MediaID]bool) []libraryBrowseCandidate {
	present := make(map[MediaID]bool, len(candidates))
	for _, c := range candidates {
		present[c.item.ID] = true
	}
	folded := make([]libraryBrowseCandidate, 0, len(candidates))
	for _, c := range candidates {
		if muted[c.item.ID] || slices.ContainsFunc(outrankers[c.item.ID], func(id MediaID) bool { return present[id] }) {
			continue
		}
		folded = append(folded, c)
	}
	return folded
}

// planeHasEditions reports whether reader's plane holds any edition-of
// relation, which a fold would have to resolve.
func planeHasEditions(ctx context.Context, reader *sql.DB) (bool, error) {
	var found bool
	err := reader.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM media_relation WHERE relation = 'edition-of')`).Scan(&found)
	return found, err
}
