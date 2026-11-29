package store

import (
	"context"
	"database/sql"
	"slices"
	"strings"
)

// SourceEngagement is the acting Profile's playback state for one surfaced
// SourceItem, so a card can display progress and completion without a second
// round trip. A media-kind item carries its own position; an entity-kind item
// that is an ordered container carries counts over its visible ordered
// children. Generic by invariant #1: the shape names positions and counts,
// never a domain.
type SourceEngagement struct {
	// PositionSeconds and DurationSeconds are set while the item is resumable
	// (past the resume floor and not completed).
	PositionSeconds int
	DurationSeconds int
	// Completed is true once the Profile finished the item; for a container,
	// once every visible ordered child is finished.
	Completed bool
	// TotalCount and RemainingCount count a container's visible ordered
	// children and how many of them the Profile has not finished.
	TotalCount     int
	RemainingCount int
}

const engagementChunkSize = 500

// EngagementContainerKey identifies a container kind within its owning plugin.
type EngagementContainerKey struct {
	PluginID string
	Kind     string
}

// EngagementContainerRelations identifies the declared links from a nested
// container to its parent and to the Media it holds.
type EngagementContainerRelations interface {
	Holds(kind, relation string) bool
	Nests(kind, relation, targetKind string) bool
}

// AnnotateEngagement sets Engagement on each surfaced SourceItem the acting
// Profile has state for. An empty profileID is a no-op (a profile-less rail
// has no playback state). Container counts only ever include children the
// filter lets this scope see, so a restricted or certification-hidden child
// never moves a count (ADR-0004). containers supplies plugin-declared
// membership rules keyed by plugin and container kind.
func (s *Store) AnnotateEngagement(ctx context.Context, profileID ProfileID, filter LibraryFilter, items []SourceItem, containers map[EngagementContainerKey]EngagementContainerRelations) error {
	if profileID == "" || len(items) == 0 {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}

	var mediaIDs []MediaID
	var containerIDs []string
	var layoutIDs []MediaID
	for i := range items {
		if items[i].Kind == "entity" {
			if items[i].layoutMembers != nil {
				layoutIDs = append(layoutIDs, items[i].layoutMembers...)
			} else {
				containerIDs = append(containerIDs, string(items[i].ID))
			}
		} else {
			mediaIDs = append(mediaIDs, items[i].ID)
		}
	}
	children, err := s.orderedChildrenLocked(ctx, containerIDs, filter, containers, nil)
	if err != nil {
		return err
	}
	lookup := append([]MediaID{}, mediaIDs...)
	for _, ids := range children {
		lookup = append(lookup, ids...)
	}
	// A Library may have been sealed or the filter narrowed since SourceItems.
	visible, err := s.visibleMediaIDsSQL(ctx, layoutIDs, filter)
	if err != nil {
		return err
	}
	for id := range visible {
		lookup = append(lookup, id)
	}
	progress, err := s.progressByMediaLocked(ctx, profileID, lookup)
	if err != nil {
		return err
	}

	for i := range items {
		item := &items[i]
		if item.Kind == "entity" {
			ids := item.layoutMembers
			total, remaining := 0, 0
			if ids == nil {
				ids = children[string(item.ID)]
			}
			for _, id := range ids {
				if _, ok := visible[id]; item.layoutMembers != nil && !ok {
					continue
				}
				total++
				if !progress[id].Completed {
					remaining++
				}
			}
			if total == 0 {
				if item.layoutMembers != nil {
					item.Engagement = nil
				}
				continue
			}
			item.Engagement = &SourceEngagement{
				Completed:      remaining == 0,
				TotalCount:     total,
				RemainingCount: remaining,
			}
			continue
		}
		if state, ok := progress[item.ID]; ok && (state.Completed || state.PositionSeconds > 0) {
			item.Engagement = &state
		}
	}
	return nil
}

// orderedChildrenLocked returns, per container entity, the visible non-extra
// Media reached through ordered relations. A declared container counts its
// direct ordered Media and the ordered Media of its immediate parts in the
// same Library, using declared child-to-parent relations. Other kinds retain
// their outgoing ordered relation semantics. Each open catalog plane is read.
func (s *Store) orderedChildrenLocked(ctx context.Context, containerIDs []string, filter LibraryFilter, containers map[EngagementContainerKey]EngagementContainerRelations, filterMembers sourceBatchFilter) (map[string][]MediaID, error) {
	if len(containerIDs) == 0 {
		return nil, nil
	}
	raw := map[string][]MediaID{}
	seen := map[[2]string]struct{}{}
	var all []MediaID
	planes := s.openCatalogReadersLocked()
	// The main catalog owns Library metadata even for encrypted catalog planes.
	var libraries map[LibraryID]Library
	libraryFor := func(id LibraryID) (Library, error) {
		if libraries == nil {
			loaded, err := loadLibraries(ctx, s.catalogR)
			if err != nil {
				return Library{}, err
			}
			libraries = make(map[LibraryID]Library, len(loaded))
			for _, library := range loaded {
				libraries[library.ID] = library
			}
		}
		return libraries[id], nil
	}
	for start := 0; start < len(containerIDs); start += engagementChunkSize {
		chunk := containerIDs[start:min(start+engagementChunkSize, len(containerIDs))]
		placeholders := sqlPlaceholders(len(chunk))
		args := make([]any, 0, len(chunk))
		for _, id := range chunk {
			args = append(args, id)
		}
		for _, db := range planes {
			// A declared container only counts incoming parts and any other
			// kind only outgoing ones, so classify the roots first: reading
			// every ordered outgoing link of a container would fan out
			// through shared Entities (categories, people) to Media the
			// filter below discards anyway.
			declared, err := declaredContainerRoots(ctx, db, placeholders, args, containers, libraryFor)
			if err != nil {
				return nil, err
			}
			declaredSQL := "0"
			queryArgs := args
			if len(declared) > 0 {
				declaredSQL = "id IN (" + sqlPlaceholders(len(declared)) + ")"
				queryArgs = append(append(make([]any, 0, len(declared)+len(args)), declared...), args...)
			}
			// #nosec G202 -- only generated placeholders are interpolated; IDs are bound args.
			rows, err := db.QueryContext(ctx, `
				WITH roots AS (
					SELECT id, kind, library_id, `+declaredSQL+` AS declared FROM entity
					WHERE id IN (`+placeholders+`) AND trashed_at_ms IS NULL
				), parts(root_id, root_kind, root_library_id, id, kind, library_id, parent_relation) AS (
					SELECT root.id, root.kind, root.library_id, sub.id, sub.kind, sub.library_id, ''
					FROM roots root
					JOIN entity_relation link ON link.from_entity_id = root.id
					JOIN entity sub ON sub.id = link.to_entity_id AND sub.trashed_at_ms IS NULL
					WHERE root.declared = 0 AND link.sort_order IS NOT NULL
					UNION ALL
					SELECT root.id, root.kind, root.library_id, sub.id, sub.kind, sub.library_id, link.relation
					FROM roots root
					JOIN entity_relation link ON link.to_entity_id = root.id
					JOIN entity sub ON sub.id = link.from_entity_id AND sub.trashed_at_ms IS NULL
					WHERE root.declared = 1 AND sub.library_id = root.library_id
				)
				SELECT root.id, r.to_media_id, '', '', '', '', '', ''
				FROM roots root
				JOIN entity_relation r ON r.from_entity_id = root.id
				JOIN media m ON m.id = r.to_media_id AND m.extra = 0 AND m.library_id = root.library_id
				WHERE r.sort_order IS NOT NULL
				UNION ALL
				SELECT part.root_id, child.to_media_id, part.library_id,
				       part.root_library_id, part.root_kind, part.kind, part.parent_relation, child.relation
				FROM parts part
				JOIN entity_relation child ON child.from_entity_id = part.id
				JOIN media m ON m.id = child.to_media_id AND m.extra = 0
				WHERE child.sort_order IS NOT NULL
				  AND (part.parent_relation = '' OR m.library_id = part.library_id)
			`, queryArgs...)
			if err != nil {
				return nil, err
			}
			found, err := scanChildRows(rows)
			if err != nil {
				return nil, err
			}
			for _, row := range found {
				if row.viaLibrary != "" {
					rootLibrary, err := libraryFor(row.rootLibrary)
					if err != nil {
						return nil, err
					}
					var pluginID string
					if rootLibrary.PluginID != nil {
						pluginID = *rootLibrary.PluginID
					}
					declaredContainer := containers[EngagementContainerKey{PluginID: pluginID, Kind: row.rootKind}] != nil
					incoming := row.parentRelation != ""
					if declaredContainer != incoming {
						continue
					}
					if declaredContainer {
						relations := containers[EngagementContainerKey{PluginID: pluginID, Kind: row.partKind}]
						if relations == nil || !relations.Nests(row.partKind, row.parentRelation, row.rootKind) || !relations.Holds(row.partKind, row.mediaRelation) {
							continue
						}
					}
					viaLibrary, err := libraryFor(row.viaLibrary)
					if err != nil {
						return nil, err
					}
					if viaLibrary.ID == "" || !libraryVisible(viaLibrary, filter) {
						continue
					}
				}
				// One Media can be reached directly and through a sub-container.
				key := [2]string{row.containerID, string(row.mediaID)}
				if _, dup := seen[key]; dup {
					continue
				}
				seen[key] = struct{}{}
				raw[row.containerID] = append(raw[row.containerID], row.mediaID)
				all = append(all, row.mediaID)
			}
		}
	}
	if len(all) == 0 {
		return raw, nil
	}
	visible, err := s.visibleMediaIDsSQL(ctx, all, filter)
	if err != nil {
		return nil, err
	}
	if filterMembers != nil {
		members := make([]SourceItem, 0, len(visible))
		for id, library := range visible {
			members = append(members, SourceItem{ID: id, LibraryID: library, Kind: "media"})
		}
		clear(visible)
		for batch := range slices.Chunk(members, engagementChunkSize) {
			kept, err := filterMembers(batch)
			if err != nil {
				return nil, err
			}
			for _, member := range kept {
				visible[member.ID] = member.LibraryID
			}
		}
	}
	out := make(map[string][]MediaID, len(raw))
	for containerID, ids := range raw {
		for _, id := range ids {
			if _, ok := visible[id]; ok {
				out[containerID] = append(out[containerID], id)
			}
		}
	}
	return out, nil
}

// declaredContainerRoots returns the untrashed roots among the bound IDs whose
// Library's plugin declares their kind a container.
func declaredContainerRoots(ctx context.Context, db *sql.DB, placeholders string, args []any, containers map[EngagementContainerKey]EngagementContainerRelations, libraryFor func(LibraryID) (Library, error)) ([]any, error) {
	if len(containers) == 0 {
		return nil, nil
	}
	// #nosec G202 -- only generated placeholders are interpolated; IDs are bound args.
	rows, err := db.QueryContext(ctx, `SELECT id, kind, library_id FROM entity
		WHERE id IN (`+placeholders+`) AND trashed_at_ms IS NULL`, args...)
	if err != nil {
		return nil, err
	}
	type root struct {
		id, kind  string
		libraryID LibraryID
	}
	var roots []root
	for rows.Next() {
		var r root
		if err := rows.Scan(&r.id, &r.kind, &r.libraryID); err != nil {
			_ = rows.Close()
			return nil, err
		}
		roots = append(roots, r)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Libraries load after the rows close: a reader may hold one connection.
	var declared []any
	for _, r := range roots {
		library, err := libraryFor(r.libraryID)
		if err != nil {
			return nil, err
		}
		var pluginID string
		if library.PluginID != nil {
			pluginID = *library.PluginID
		}
		if containers[EngagementContainerKey{PluginID: pluginID, Kind: r.kind}] != nil {
			declared = append(declared, r.id)
		}
	}
	return declared, nil
}

// openCatalogReadersLocked lists the catalog reader and the reader of every
// open Encrypted Library. A sealed Library contributes nothing.
func (s *Store) openCatalogReadersLocked() []*sql.DB {
	readers := []*sql.DB{s.catalogR}
	for _, db := range s.encryptedDBs {
		if db != nil && db.state == "unsealed-registered" && db.reader != nil {
			readers = append(readers, db.reader)
		}
	}
	return readers
}

// childRow is one ordered child of a container. viaLibrary is the Library of
// the sub-container it was reached through, empty for a direct child.
type childRow struct {
	containerID    string
	mediaID        MediaID
	viaLibrary     LibraryID
	rootLibrary    LibraryID
	rootKind       string
	partKind       string
	parentRelation string
	mediaRelation  string
}

func scanChildRows(rows *sql.Rows) ([]childRow, error) {
	defer rows.Close()
	var out []childRow
	for rows.Next() {
		var row childRow
		if err := rows.Scan(&row.containerID, &row.mediaID, &row.viaLibrary,
			&row.rootLibrary, &row.rootKind, &row.partKind, &row.parentRelation, &row.mediaRelation); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// progressByMediaLocked reads the Profile's playback state for the given
// Media. A row below the resume floor that is not completed reports no
// position, matching what Continue Watching treats as started. So does a
// partial play made through a Library Channel, which resume reads exclude;
// its completed mark still counts.
func (s *Store) progressByMediaLocked(ctx context.Context, profileID ProfileID, ids []MediaID) (map[MediaID]SourceEngagement, error) {
	out := make(map[MediaID]SourceEngagement, len(ids))
	for start := 0; start < len(ids); start += engagementChunkSize {
		chunk := ids[start:min(start+engagementChunkSize, len(ids))]
		args := make([]any, 0, len(chunk)+1)
		args = append(args, profileID)
		for _, id := range chunk {
			args = append(args, id)
		}
		// #nosec G202 -- only generated placeholders are interpolated; IDs are bound args.
		rows, err := s.eventsR.QueryContext(ctx, `
			SELECT media_id, position_seconds, duration_seconds, watched, channel_context
			FROM playback_progress
			WHERE profile_id = ? AND media_id IN (`+sqlPlaceholders(len(chunk))+`)
		`, args...)
		if err != nil {
			return nil, err
		}
		if err := scanProgressRows(rows, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func scanProgressRows(rows *sql.Rows, into map[MediaID]SourceEngagement) error {
	defer rows.Close()
	for rows.Next() {
		var id MediaID
		var position, duration, watched, channel int
		if err := rows.Scan(&id, &position, &duration, &watched, &channel); err != nil {
			return err
		}
		state := SourceEngagement{Completed: watched != 0}
		if !state.Completed && channel == 0 && position >= resumeFloorSeconds && duration > 0 {
			state.PositionSeconds = position
			state.DurationSeconds = duration
		}
		into[id] = state
	}
	return rows.Err()
}

func sqlPlaceholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?, ", n), ", ")
}

// ContainerMediaCounts returns, for each container Entity ID, how many distinct
// non-trashed visible Media it holds either directly (via DirectRelations or
// MemberRelations) or through child containers reachable via ParentRelations.
// Used by container roll-up to distinguish multi-item audio containers (>= 2
// tracks) from single-track releases without relying on sort_order.
func (s *Store) ContainerMediaCounts(ctx context.Context, filter LibraryFilter, containerIDs []string, rollUp ContainerRollUp) (map[string]int, error) {
	out := make(map[string]int, len(containerIDs))
	if len(containerIDs) == 0 {
		return out, nil
	}
	directAndMember := make([]string, 0, len(rollUp.DirectRelations)+len(rollUp.MemberRelations))
	seenRel := make(map[string]bool, len(rollUp.DirectRelations)+len(rollUp.MemberRelations))
	for _, r := range rollUp.DirectRelations {
		if r != "" && !seenRel[r] {
			seenRel[r] = true
			directAndMember = append(directAndMember, r)
		}
	}
	for _, r := range rollUp.MemberRelations {
		if r != "" && !seenRel[r] {
			seenRel[r] = true
			directAndMember = append(directAndMember, r)
		}
	}
	if len(directAndMember) == 0 {
		return out, nil
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}

	raw := make(map[string][]MediaID, len(containerIDs))
	seenPair := map[[2]string]struct{}{}
	var allMedia []MediaID
	planes := s.openCatalogReadersLocked()
	directPH := sqlPlaceholders(len(directAndMember))
	hasClimb := len(rollUp.ParentRelations) > 0 && len(rollUp.MemberRelations) > 0
	var parentPH, memberPH string
	if hasClimb {
		parentPH = sqlPlaceholders(len(rollUp.ParentRelations))
		memberPH = sqlPlaceholders(len(rollUp.MemberRelations))
	}

	for start := 0; start < len(containerIDs); start += engagementChunkSize {
		chunk := containerIDs[start:min(start+engagementChunkSize, len(containerIDs))]
		chunkPH := sqlPlaceholders(len(chunk))
		var sqlText strings.Builder
		args := make([]any, 0, len(chunk)+len(directAndMember)+len(chunk)+len(rollUp.ParentRelations)+len(rollUp.MemberRelations))
		sqlText.WriteString(`
			SELECT r.from_entity_id, r.to_media_id
			FROM entity_relation r
			JOIN media m ON m.id = r.to_media_id
			WHERE r.from_entity_id IN (` + chunkPH + `)
			  AND r.relation IN (` + directPH + `)
			  AND m.trashed_at_ms IS NULL AND m.extra = 0`)
		for _, id := range chunk {
			args = append(args, id)
		}
		for _, rel := range directAndMember {
			args = append(args, rel)
		}
		if hasClimb {
			sqlText.WriteString(`
			UNION ALL
			SELECT p.to_entity_id, c.to_media_id
			FROM entity_relation p
			JOIN entity sn ON sn.id = p.from_entity_id AND sn.trashed_at_ms IS NULL
			JOIN entity_relation c ON c.from_entity_id = sn.id
			JOIN media m ON m.id = c.to_media_id
			WHERE p.to_entity_id IN (` + chunkPH + `)
			  AND p.relation IN (` + parentPH + `)
			  AND c.relation IN (` + memberPH + `)
			  AND m.trashed_at_ms IS NULL AND m.extra = 0`)
			for _, id := range chunk {
				args = append(args, id)
			}
			for _, rel := range rollUp.ParentRelations {
				args = append(args, rel)
			}
			for _, rel := range rollUp.MemberRelations {
				args = append(args, rel)
			}
		}

		for _, db := range planes {
			// #nosec G202 -- only generated placeholders are interpolated; IDs and relations are bound args.
			rows, err := db.QueryContext(ctx, sqlText.String(), args...)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var cID string
				var mID MediaID
				if err := rows.Scan(&cID, &mID); err != nil {
					_ = rows.Close()
					return nil, err
				}
				key := [2]string{cID, string(mID)}
				if _, dup := seenPair[key]; dup {
					continue
				}
				seenPair[key] = struct{}{}
				raw[cID] = append(raw[cID], mID)
				allMedia = append(allMedia, mID)
			}
			if err := rows.Close(); err != nil {
				return nil, err
			}
			if err := rows.Err(); err != nil {
				return nil, err
			}
		}
	}
	if len(allMedia) == 0 {
		return out, nil
	}
	visible, err := s.visibleMediaIDsSQL(ctx, allMedia, filter)
	if err != nil {
		return nil, err
	}
	for cID, ids := range raw {
		count := 0
		for _, id := range ids {
			if _, ok := visible[id]; ok {
				count++
			}
		}
		out[cID] = count
	}
	return out, nil
}
