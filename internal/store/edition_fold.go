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
// included; its representative is, among the Media the surface may show, the
// one that is not itself an edition, else the lowest Media ID. That is the
// rail rule (CORE-2467), so a browse card and a Related card name the same
// cut. A container's ordered Media never fold: they are the play-next seed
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
		SELECT seed FROM edition_rank
		WHERE id_edition < seed_edition OR (id_edition = seed_edition AND id < seed)`
}

// foldLibraryBrowseEditions drops the browse candidates an edition fold hides,
// choosing each representative among the visible Media of the browsed
// Libraries on reader's plane. It runs before per-Profile Mute, so a muted
// representative hides its group rather than surfacing another cut.
func foldLibraryBrowseEditions(ctx context.Context, reader *sql.DB, visible []LibraryID, certify func() (string, []any), candidates []libraryBrowseCandidate) ([]libraryBrowseCandidate, error) {
	if len(candidates) == 0 {
		return candidates, nil
	}
	// The unary + keeps the fold's Media lookups on the primary key.
	where, args := libraryVisibleMediaClause("+m.library_id", visible, certify)
	// #nosec G202 -- the visible clause holds generated placeholders and closed certification SQL.
	rows, err := reader.QueryContext(ctx, editionFoldHiddenSQL(where), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hidden := map[MediaID]bool{}
	for rows.Next() {
		var id MediaID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		hidden[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(hidden) == 0 {
		return candidates, nil
	}
	return slices.DeleteFunc(candidates, func(c libraryBrowseCandidate) bool { return hidden[c.item.ID] }), nil
}

// planeHasEditions reports whether reader's plane holds any edition-of
// relation, which a fold would have to resolve.
func planeHasEditions(ctx context.Context, reader *sql.DB) (bool, error) {
	var found bool
	err := reader.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM media_relation WHERE relation = 'edition-of')`).Scan(&found)
	return found, err
}
