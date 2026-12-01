package store

import (
	"context"
	"database/sql"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// maxLibraryEntityParents caps how many parent Entities one listed Entity
// names; a card shows a short byline, not every link.
const maxLibraryEntityParents = 3

// LibraryEntitiesQuery asks for one page of a Library's Entities of one kind
// (CORE-2362). Kinds lists every kind to total, ChildKinds the kinds whose
// linked Entities count as an item's children, and ParentKinds the kinds whose
// linked Entities name an item's parents. The caller derives all three from
// the Library plugin's declarations; the store never chooses a kind itself. A
// Kind left out of Kinds is listed without being counted first, for a caller
// that already totalled it (CORE-2894).
type LibraryEntitiesQuery struct {
	LibraryID   LibraryID
	Kinds       []string
	Kind        string
	ChildKinds  []string
	ParentKinds []string
	// BrowseSources restricts each named kind to Entities matching any source.
	BrowseSources map[string][]EntityBrowseSource
	// ReachKinds names, per kind, the child kinds whose Media an Entity of
	// that kind reaches: its child kinds that are not also its parents. Under
	// a certification ceiling an Entity that reaches Media but none the caller
	// can see is not totalled, listed or linked (CORE-3832); a kind missing
	// here reaches only its own Media. The listed kind reaches ChildKinds
	// less ParentKinds, as its Media count does.
	ReachKinds map[string][]string
	// Browse sorts and filters the listed kind the way LibraryBrowse sorts and
	// filters Media (CORE-2440); its LibraryID, FacetEntityKinds, Limit and
	// Offset are ignored. The zero value lists in title order, unfiltered.
	Browse LibraryBrowseQuery
	Limit  int
	Offset int
}

// LibraryEntityRef names one Entity linked to a listed Entity.
type LibraryEntityRef struct {
	ID    EntityID
	Title string
}

// LibraryEntity is one listed Entity with its counts. ChildCount counts the
// visible linked Entities of a child kind and ChildCounts splits it by kind
// (CORE-2891); MediaCount counts the distinct visible Media linked to the
// Entity or to one of those children.
type LibraryEntity struct {
	Item        SourceItem
	ChildCount  int
	ChildCounts map[string]int
	MediaCount  int
	Parents     []LibraryEntityRef
}

// LibraryEntitiesResult is one page of a Library's Entities of one kind.
// Totals counts eligible Entities per kind. Total is the listed kind's count
// after the browse filters. Letters is where each title initial starts in the
// filtered set, for a title sort only.
type LibraryEntitiesResult struct {
	Totals  map[string]int
	Total   int
	Items   []LibraryEntity
	Letters []LibraryBrowseLetter
}

// LibraryEntities returns one page of a Library's Entities of one kind, in the
// browse order and filtered as query.Browse asks, with each kind's total. Visibility is the Library browse's: a
// Library the filter hides, or a sealed Encrypted Library, lists nothing, and
// trashed Entities are omitted. Media counts honour the certification
// ceiling, so a count never includes Media the caller cannot see, and an
// Entity whose reached Media the ceiling hides entirely is omitted from the
// totals, the page and its links (CORE-3832).
func (s *Store) LibraryEntities(ctx context.Context, filter LibraryFilter, query LibraryEntitiesQuery) (LibraryEntitiesResult, error) {
	empty := LibraryEntitiesResult{Totals: map[string]int{}, Items: []LibraryEntity{}, Letters: []LibraryBrowseLetter{}}
	if query.LibraryID == "" {
		return empty, nil
	}
	if len(filter.AllowedIDs) == 0 && !filter.AllLibraries {
		return empty, nil
	}
	if len(filter.AllowedIDs) > 0 && !slices.Contains(filter.AllowedIDs, query.LibraryID) {
		return empty, nil
	}
	filter.AllowedIDs = []LibraryID{query.LibraryID}

	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return empty, err
	}
	limit := query.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	offset := max(query.Offset, 0)
	watch, err := s.effectiveBrowseWatchLocked(ctx, query.Browse)
	if err != nil {
		return empty, err
	}
	query.Browse.Watch = watch

	libraries, err := loadLibraries(ctx, s.catalogR)
	if err != nil {
		return empty, err
	}
	var (
		found      bool
		restricted bool
		pluginID   string
		reader     = s.catalogR
		certify    = func() (string, []any) {
			return certificationFilterSQL(filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
		}
	)
	for _, library := range libraries {
		if library.ID != query.LibraryID || !libraryVisible(library, filter) {
			continue
		}
		if library.PluginID != nil {
			pluginID = *library.PluginID
		}
		if library.Encrypted {
			// A sealed Encrypted Library has no readable plane: it lists nothing.
			db := s.encryptedDBs[library.ID]
			if db == nil || db.state != "unsealed-registered" || db.reader == nil {
				continue
			}
			reader = db.reader
			certify = func() (string, []any) {
				return planeCertificationFilterSQL(pluginID, filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
			}
		}
		found = true
		restricted = library.IsRestricted
	}
	if !found {
		return empty, nil
	}

	visibility := newEntityMediaVisibility(filter, pluginID, query.ReachKinds, certify)
	totals, err := libraryEntityTotals(ctx, reader, query, visibility)
	if err != nil {
		return empty, err
	}
	result := LibraryEntitiesResult{Totals: totals, Total: totals[query.Kind], Items: []LibraryEntity{}, Letters: []LibraryBrowseLetter{}}
	if query.Kind == "" || (slices.Contains(query.Kinds, query.Kind) && result.Total == 0) {
		return result, nil
	}
	candidates, err := libraryEntityCandidates(ctx, reader, query, restricted, visibility)
	if err != nil {
		return empty, err
	}
	candidates = filterLibraryBrowseText(candidates, query.Browse.Text)
	if candidates, err = s.dropMutedEntitiesLocked(ctx, reader, query.Browse.ProfileID, candidates); err != nil {
		return empty, err
	}
	if libraryEntityBrowseReadsMedia(query.Browse) {
		candidates, err = s.libraryEntityBrowseFilterLocked(ctx, reader, filter, query, candidates)
		if err != nil {
			return empty, err
		}
	}
	sortLibraryBrowse(candidates, query.Browse)
	if query.Browse.Sort == "" || query.Browse.Sort == LibraryBrowseSortTitle {
		result.Letters = libraryBrowseLetters(candidates, libraryBrowseCandidate.titleKey)
	}
	result.Total = len(candidates)
	index := map[EntityID]int{}
	if offset < len(candidates) {
		for _, c := range candidates[offset:min(offset+limit, len(candidates))] {
			index[EntityID(c.item.ID)] = len(result.Items)
			result.Items = append(result.Items, LibraryEntity{Item: c.item})
		}
	}
	if len(result.Items) == 0 {
		return result, nil
	}
	children, err := libraryEntityLinks(ctx, reader, query, visibility, index, &result)
	if err != nil {
		return empty, err
	}
	if err := libraryEntityMediaCounts(ctx, reader, certify, query, index, children, &result); err != nil {
		return empty, err
	}
	return result, nil
}

// libraryEntityTotals counts the Library's eligible untrashed Entities of each kind.
func libraryEntityTotals(ctx context.Context, reader *sql.DB, query LibraryEntitiesQuery, visibility *entityMediaVisibility) (map[string]int, error) {
	totals := map[string]int{}
	if len(query.Kinds) == 0 {
		return totals, nil
	}
	args := make([]any, 0, 1+len(query.Kinds))
	args = append(args, query.LibraryID)
	for _, kind := range query.Kinds {
		args = append(args, kind)
	}
	var eligibility string
	for _, kind := range query.Kinds {
		if clause, sourceArgs := entityBrowseSourceSQL(query.BrowseSources[kind]); clause != "" {
			eligibility += ` AND (e.kind <> ? OR ` + clause + `)`
			args = append(args, kind)
			args = append(args, sourceArgs...)
		}
	}
	visible, visibleArgs := visibility.kindsClause(query.Kinds)
	eligibility += visible
	args = append(args, visibleArgs...)
	// #nosec G202 -- interpolated SQL is built from fixed fragments and placeholders.
	rows, err := reader.QueryContext(ctx, `
		SELECT kind, COUNT(*) FROM entity e
		WHERE library_id = ? AND trashed_at_ms IS NULL AND kind IN (`+sqlPlaceholders(len(query.Kinds))+`)`+eligibility+`
		GROUP BY kind
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var kind string
		var count int
		if err := rows.Scan(&kind, &count); err != nil {
			return nil, err
		}
		totals[kind] = count
	}
	return totals, rows.Err()
}

// libraryEntityLinks fills each listed Entity's child count and parents from
// the Entities linked to it in either direction, and returns each listed
// Entity's child Entity ids for the Media count. Parents keep relation sort
// order, then title.
func libraryEntityLinks(ctx context.Context, reader *sql.DB, query LibraryEntitiesQuery, visibility *entityMediaVisibility, index map[EntityID]int, result *LibraryEntitiesResult) (map[EntityID][]EntityID, error) {
	children := map[EntityID][]EntityID{}
	kinds := slices.Concat(query.ParentKinds, query.ChildKinds)
	if len(kinds) == 0 {
		return children, nil
	}
	ids := make([]any, 0, len(index))
	for i := range result.Items {
		ids = append(ids, EntityID(result.Items[i].Item.ID))
	}
	in := sqlPlaceholders(len(ids))
	args := make([]any, 0, 2*len(ids)+1+len(kinds))
	args = append(args, ids...)
	args = append(args, ids...)
	args = append(args, query.LibraryID)
	for _, kind := range kinds {
		args = append(args, kind)
	}
	// A linked Entity the caller may not see names no parent and counts as no child.
	visible, visibleArgs := visibility.kindsClause(kinds)
	args = append(args, visibleArgs...)
	// #nosec G202 -- only generated placeholders and fixed visibility SQL are interpolated; ids and kinds are bound args.
	rows, err := reader.QueryContext(ctx, `
		WITH linked(item_id, other_id, sort_order) AS (
			SELECT from_entity_id, to_entity_id, sort_order FROM entity_relation
			WHERE from_entity_id IN (`+in+`) AND to_entity_id IS NOT NULL
			UNION ALL
			SELECT to_entity_id, from_entity_id, sort_order FROM entity_relation
			WHERE to_entity_id IN (`+in+`)
		)
		SELECT linked.item_id, e.id, e.kind, e.title, MIN(linked.sort_order) AS link_order
		FROM linked
		JOIN entity e ON e.id = linked.other_id
		WHERE e.id <> linked.item_id AND e.library_id = ? AND e.trashed_at_ms IS NULL
			AND e.kind IN (`+sqlPlaceholders(len(kinds))+`)`+visible+`
		GROUP BY linked.item_id, e.id
		ORDER BY linked.item_id, (link_order IS NULL), link_order, e.title COLLATE NOCASE, e.id
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			itemID, otherID EntityID
			kind, title     string
			linkOrder       sql.NullInt64
		)
		if err := rows.Scan(&itemID, &otherID, &kind, &title, &linkOrder); err != nil {
			return nil, err
		}
		item := &result.Items[index[itemID]]
		// A kind declared both ways names a parent: the card's byline wins
		// over a count that would read the same link twice.
		if slices.Contains(query.ParentKinds, kind) {
			if len(item.Parents) < maxLibraryEntityParents {
				item.Parents = append(item.Parents, LibraryEntityRef{ID: otherID, Title: title})
			}
			continue
		}
		item.ChildCount++
		if item.ChildCounts == nil {
			item.ChildCounts = map[string]int{}
		}
		item.ChildCounts[kind]++
		children[itemID] = append(children[itemID], otherID)
	}
	return children, rows.Err()
}

// libraryEntityMediaCounts sets each listed Entity's count of distinct visible
// Media linked to it or to one of its children.
func libraryEntityMediaCounts(ctx context.Context, reader *sql.DB, certify func() (string, []any), query LibraryEntitiesQuery, index map[EntityID]int, children map[EntityID][]EntityID, result *LibraryEntitiesResult) error {
	libraryID := query.LibraryID
	if err := libraryEntityDescendants(ctx, reader, query, index, children); err != nil {
		return err
	}
	owners := map[EntityID][]EntityID{}
	for id := range index {
		owners[id] = append(owners[id], id)
	}
	for id, kids := range children {
		for _, kid := range kids {
			owners[kid] = append(owners[kid], id)
		}
	}
	ownerIDs := make([]any, 0, len(owners))
	for id := range owners {
		ownerIDs = append(ownerIDs, id)
	}
	certClause, certArgs := certify()
	media := map[EntityID]map[MediaID]bool{}
	for start := 0; start < len(ownerIDs); start += engagementChunkSize {
		chunk := ownerIDs[start:min(start+engagementChunkSize, len(ownerIDs))]
		args := make([]any, 0, len(chunk)+1+len(certArgs))
		args = append(args, chunk...)
		args = append(args, libraryID)
		args = append(args, certArgs...)
		rows, err := reader.QueryContext(ctx, libraryEntityMediaCountsSQL(len(chunk), certClause), args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var owner EntityID
			var mediaID MediaID
			if err := rows.Scan(&owner, &mediaID); err != nil {
				_ = rows.Close()
				return err
			}
			for _, item := range owners[owner] {
				if media[item] == nil {
					media[item] = map[MediaID]bool{}
				}
				media[item][mediaID] = true
			}
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	for id, at := range index {
		result.Items[at].MediaCount = len(media[id])
	}
	return nil
}

// libraryEntityDescendants adds to children the Entities each listed Entity
// reaches through the kinds' reach, down to maxEntityReachDepth hops, so the
// card's Media count matches the reach that decides its visibility. Media
// stay subject to the certification ceiling in the count itself.
func libraryEntityDescendants(ctx context.Context, reader *sql.DB, query LibraryEntitiesQuery, index map[EntityID]int, children map[EntityID][]EntityID) error {
	var pairs []string
	var args []any
	for _, parent := range slices.Sorted(maps.Keys(query.ReachKinds)) {
		for _, child := range query.ReachKinds[parent] {
			pairs = append(pairs, `(?, ?)`)
			args = append(args, parent, child)
		}
	}
	if len(pairs) == 0 || len(index) == 0 {
		return nil
	}
	for id := range index {
		args = append(args, id)
	}
	args = append(args, query.LibraryID, query.LibraryID)
	// #nosec G202 -- only generated placeholders and fixed SQL are interpolated; ids and kinds are bound args.
	rows, err := reader.QueryContext(ctx, `
		WITH RECURSIVE vkind(parent, child) AS (VALUES `+strings.Join(pairs, `, `)+`),
		vreach(root, id, kind, depth) AS (
			SELECT e.id, e.id, e.kind, 0 FROM entity e WHERE e.id IN (`+sqlPlaceholders(len(index))+`)
			UNION `+descendantHop(`from_entity_id`, `to_entity_id`)+`
			UNION `+descendantHop(`to_entity_id`, `from_entity_id`)+`)
		SELECT DISTINCT root, id FROM vreach WHERE depth > 0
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

// descendantHop renders one recursive step of libraryEntityDescendants.
func descendantHop(near, far string) string {
	return `SELECT vreach.root, vc.id, vc.kind, vreach.depth + 1 FROM vreach
			CROSS JOIN entity_relation vl ON vl.` + near + ` = vreach.id
			CROSS JOIN entity vc ON vc.id = vl.` + far + `
			JOIN vkind ON vkind.parent = vreach.kind AND vkind.child = vc.kind
			WHERE vreach.depth < ` + strconv.Itoa(maxEntityReachDepth) + ` AND vc.id <> vreach.root
				AND vc.library_id = ? AND vc.trashed_at_ms IS NULL`
}

// libraryEntityMediaCountsSQL selects each owner's visible Media for owners
// bound first, then the Library id and certClause's args. CROSS JOIN keeps r
// outermost, seeking the owners' relations by from_entity_id: with a bound id
// list SQLite otherwise walks every Media in the Library and probes its
// relations (CORE-2894).
func libraryEntityMediaCountsSQL(owners int, certClause string) string {
	// #nosec G202 -- only generated placeholders and closed certification SQL are interpolated.
	return `
		SELECT r.from_entity_id, m.id
		FROM entity_relation r
		CROSS JOIN media m ON m.id = r.to_media_id
		WHERE r.from_entity_id IN (` + sqlPlaceholders(owners) + `)
			AND m.trashed_at_ms IS NULL AND m.library_id = ?` + certClause
}
