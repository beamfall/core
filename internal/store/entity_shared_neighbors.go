package store

import (
	"context"
	"errors"
	"slices"
	"sort"
)

// SharedNeighborMatch is one Entity related to an anchor through shared
// neighbors (CORE-2966): Candidate has the anchor's kind and points at every
// Entity in Via that the anchor points at too.
type SharedNeighborMatch struct {
	Anchor    EntityID
	Candidate Entity
	Via       []Entity
}

// maxSharedNeighborAnchors bounds one call's anchor list so the IN-list stays
// far below SQLite's bind-variable cap.
const maxSharedNeighborAnchors = 500

// EntitiesSharingNeighbors finds, for each anchor Entity in the Library, other
// Entities of the same kind in the same Library that share at least one
// outgoing entity relation target with it (any relation the plugin declares,
// for example a person or topic). Trashed Entities, the anchors themselves and
// IDs in exclude are skipped. Matches are ordered per anchor by the number of
// shared neighbors, then title, and capped at limit per anchor (limit ≤ 0
// means 10). Reads on-box catalog data only; the Library must be visible
// under the filter.
func (s *Store) EntitiesSharingNeighbors(ctx context.Context, libraryID LibraryID, anchors []EntityID, exclude map[EntityID]bool, filter LibraryFilter, limit int) ([]SharedNeighborMatch, error) {
	if libraryID == "" {
		return nil, errors.New("library ID is required")
	}
	if len(anchors) == 0 {
		return []SharedNeighborMatch{}, nil
	}
	if len(anchors) > maxSharedNeighborAnchors {
		anchors = anchors[:maxSharedNeighborAnchors]
	}
	if limit <= 0 {
		limit = 10
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	if err := s.libraryVisibleSQL(ctx, libraryID, filter); err != nil {
		return nil, err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if err != nil {
		return nil, err
	}
	args := make([]any, 0, len(anchors)+1)
	args = append(args, libraryID)
	isAnchor := make(map[EntityID]bool, len(anchors))
	for _, id := range anchors {
		args = append(args, id)
		isAnchor[id] = true
	}
	// #nosec G202 -- only generated placeholders are interpolated; IDs are bound args.
	rows, err := plane.reader.QueryContext(ctx, `
		SELECT a.from_entity_id, ce.id, ce.kind, ce.title, n.id, n.kind, n.title
		FROM entity ae
		JOIN entity_relation a ON a.from_entity_id = ae.id AND a.to_entity_id IS NOT NULL
		JOIN entity n ON n.id = a.to_entity_id AND n.trashed_at_ms IS NULL
		JOIN entity_relation c ON c.to_entity_id = a.to_entity_id AND c.from_entity_id <> ae.id
		JOIN entity ce ON ce.id = c.from_entity_id AND ce.kind = ae.kind
		  AND ce.library_id = ae.library_id AND ce.trashed_at_ms IS NULL
		WHERE ae.library_id = ? AND ae.trashed_at_ms IS NULL
		  AND ae.id IN (`+sqlPlaceholders(len(anchors))+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type pairKey struct{ anchor, candidate EntityID }
	matches := map[pairKey]*SharedNeighborMatch{}
	seenVia := map[[3]EntityID]bool{}
	for rows.Next() {
		var anchor, candidate, neighbor EntityID
		var candidateKind, candidateTitle, neighborKind, neighborTitle string
		if err := rows.Scan(&anchor, &candidate, &candidateKind, &candidateTitle, &neighbor, &neighborKind, &neighborTitle); err != nil {
			return nil, err
		}
		if isAnchor[candidate] || exclude[candidate] {
			continue
		}
		key := pairKey{anchor, candidate}
		match := matches[key]
		if match == nil {
			match = &SharedNeighborMatch{Anchor: anchor, Candidate: Entity{ID: candidate, LibraryID: libraryID, Kind: candidateKind, Title: candidateTitle}}
			matches[key] = match
		}
		if seenVia[[3]EntityID{anchor, candidate, neighbor}] {
			continue
		}
		seenVia[[3]EntityID{anchor, candidate, neighbor}] = true
		match.Via = append(match.Via, Entity{ID: neighbor, LibraryID: libraryID, Kind: neighborKind, Title: neighborTitle})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := dropHiddenSharedNeighborsLocked(ctx, s, filter, matches); err != nil {
		return nil, err
	}
	byAnchor := map[EntityID][]SharedNeighborMatch{}
	for _, match := range matches {
		sort.Slice(match.Via, func(i, j int) bool {
			if match.Via[i].Title != match.Via[j].Title {
				return match.Via[i].Title < match.Via[j].Title
			}
			return match.Via[i].ID < match.Via[j].ID
		})
		byAnchor[match.Anchor] = append(byAnchor[match.Anchor], *match)
	}
	out := []SharedNeighborMatch{}
	for _, anchor := range anchors {
		group := byAnchor[anchor]
		sort.Slice(group, func(i, j int) bool {
			if len(group[i].Via) != len(group[j].Via) {
				return len(group[i].Via) > len(group[j].Via)
			}
			if group[i].Candidate.Title != group[j].Candidate.Title {
				return group[i].Candidate.Title < group[j].Candidate.Title
			}
			return group[i].Candidate.ID < group[j].Candidate.ID
		})
		if len(group) > limit {
			group = group[:limit]
		}
		out = append(out, group...)
		delete(byAnchor, anchor)
	}
	return out, nil
}

// FollowedSubscriptions lists the Subscriptions a Profile follows, oldest
// follow first.
func (s *Store) FollowedSubscriptions(ctx context.Context, profileID ProfileID) ([]SubscriptionID, error) {
	if profileID == "" {
		return nil, errors.New("profile ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	rows, err := s.profileFollowsSQL(ctx, profileID)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].followedMS < rows[j].followedMS })
	out := make([]SubscriptionID, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.subID)
	}
	return out, nil
}

// dropHiddenSharedNeighborsLocked removes candidates and shared neighbors
// whose Media the ceiling hides, and any match left with no visible neighbor
// (CORE-3832). Callers hold s.mu.
func dropHiddenSharedNeighborsLocked[K comparable](ctx context.Context, s *Store, filter LibraryFilter, matches map[K]*SharedNeighborMatch) error {
	entities := []Entity{}
	for _, match := range matches {
		entities = append(entities, match.Candidate)
		entities = append(entities, match.Via...)
	}
	hidden, err := s.hiddenEntitiesLocked(ctx, filter, entities)
	if err != nil {
		return err
	}
	for key, match := range matches {
		match.Via = slices.DeleteFunc(match.Via, func(via Entity) bool { return hidden[via.ID] })
		if hidden[match.Candidate.ID] || len(match.Via) == 0 {
			delete(matches, key)
		}
	}
	return nil
}
