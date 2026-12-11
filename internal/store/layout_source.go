package store

import (
	"cmp"
	"context"
	"database/sql"
	"maps"
	"slices"
	"strings"
)

const (
	LayoutSortPersonRelation    = "person-relation"
	LayoutSortContainerPosition = "ordered-container-position"
	LayoutCreditRoleAttribute   = "role"
	layoutSortRecentlyAdded     = "recently-added"
	layoutSortRecentlyPlayed    = "recently-played"
)

// LayoutSourceOptions carries the optional Section settings and the relevant
// declarations of each activated plugin.
type LayoutSourceOptions struct {
	CreditRole     string
	ProgressFilter string
	SortKey        string
	Plugins        map[string]LayoutSourcePlugin
	Containers     map[EngagementContainerKey]EngagementContainerRelations
}

func (o LayoutSourceOptions) progressPredicate() string {
	if o.ProgressFilter == "any" {
		// An explicit "any" still takes precedence over Hide Watched.
		return ""
	}
	return o.ProgressFilter
}

type LayoutSourcePlugin struct {
	CreditRelations []string
	SortRelations   []LayoutSortRelation
}

type LayoutSortRelation struct {
	Kind          string
	Name          string
	TargetKind    string
	CreditRole    string
	OrdinalField  string
	SortLastField string
}

type sourceBatchFilter func([]SourceItem) ([]SourceItem, error)

// layoutSourceItemsLocked keeps a Source's visibility and profile predicates,
// then filters and orders its results before taking the requested page. Only
// explicit sorts need to exhaust the Source. Callers hold s.mu.
func (s *Store) layoutSourceItemsLocked(ctx context.Context, filter LibraryFilter, query SourceQuery, limit, offset int) ([]SourceItem, error) {
	progressFilter := query.Layout.progressPredicate()
	switch progressFilter {
	case "", "not-started", "in-progress", "finished":
	default:
		return []SourceItem{}, nil
	}
	if query.Layout.CreditRole != "" && query.Kind != "entity-items" {
		return []SourceItem{}, nil
	}
	text := strings.TrimSpace(query.Query)
	sectionSearch := query.SectionAddressed && query.Kind == "all-items" && text != ""
	if sectionSearch && query.EntityKind != "" {
		// EntityKind is only valid on entity-items. An all-items search
		// scores Media and cannot satisfy an Entity kind restriction.
		return []SourceItem{}, nil
	}
	sortKey := query.Layout.SortKey
	if !sectionSearch && progressFilter == "" && sortKey == "" && query.Layout.CreditRole == "" {
		return s.profileSourceItemsLocked(ctx, filter, query, limit, offset)
	}
	var progress map[MediaID]browseProgress
	if progressFilter != "" && query.ProfileID != "" {
		var err error
		progress, err = s.browseProgressLocked(ctx, query.ProfileID)
		if err != nil {
			return nil, err
		}
	}
	libraries, err := s.layoutSourceLibrariesLocked(ctx, filter, query.Layout)
	if err != nil {
		return nil, err
	}
	visibility, err := s.sourceProfileVisibilityLocked(ctx, query)
	if err != nil {
		return nil, err
	}
	loadMembers := progressFilter != "" || query.ProfileID != "" && layoutSortUsesMemberProgress(sortKey)
	filterBatch := func(raw []SourceItem) ([]SourceItem, error) {
		raw = slices.DeleteFunc(raw, func(item SourceItem) bool {
			_, visible := libraries[item.LibraryID]
			return !visible
		})
		raw, err := s.visibleSourceBatchLocked(ctx, filter, query.ProfileID, visibility, raw)
		if err != nil || !loadMembers {
			return raw, err
		}
		if err := s.loadCardMembersLocked(ctx, filter, query.ProfileID, query.Layout.Containers, raw); err != nil {
			return nil, err
		}
		if progressFilter == "" {
			return raw, nil
		}
		return slices.DeleteFunc(raw, func(item SourceItem) bool {
			return progressFilter != layoutItemProgress(item, progress)
		}), nil
	}

	relationSort := sortKey == LayoutSortPersonRelation || sortKey == LayoutSortContainerPosition
	stream := (query.Kind == "all-items" && text == "") || query.Kind == "entity-items"
	streamSorted := relationSort || sortKey == ""
	var kept []SourceItem
	switch {
	case sectionSearch:
		fields, args, err := mediaFieldFilterSQL(query.FieldFilters)
		if err != nil {
			return nil, err
		}
		scope := archiveSearchScope{fields: fields, args: args, entity: query.EntityFilter}
		// Use the same visible catalog planes as other Section reads.
		sectionFilter := filter
		sectionFilter.AllLibraries = false
		sectionFilter.AllowedIDs = slices.Collect(maps.Keys(libraries))
		// Take every candidate, then apply the Profile's mutes, hide-watched
		// and progress predicates (with card members) before paging, so a
		// page never holds rows the Section would hide.
		raw, err := s.archiveSearchMediaLocked(ctx, sectionFilter, text, scope, SearchCandidateLimit, 0)
		if err != nil {
			return nil, err
		}
		if kept, err = filterBatch(raw); err != nil {
			return nil, err
		}
	case stream:
		streamSort := ""
		if relationSort {
			streamSort = sortKey
		}
		skip, take := 0, -1
		if streamSorted {
			skip, take = offset, limit
		}
		kept, err = s.layoutCatalogPageLocked(ctx, filter, query, libraries, filterBatch, streamSort, skip, take)
		if err != nil || streamSorted {
			return kept, err
		}
	case isCursorEngagementSource(query.Kind):
		if sortKey == "" {
			return s.engagementSourcePageLocked(ctx, filter, query, limit, offset, filterBatch)
		}
		// A different sort can move a later history row onto the first page.
		kept, err = s.engagementSourcePageLocked(ctx, filter, query, -1, 0, filterBatch)
		if err != nil {
			return nil, err
		}
	case profileItemsQuery(query.Kind) != "":
		if query.ProfileID == "" {
			return []SourceItem{}, nil
		}
		// Walk the stored rows once. Paging by visible offset would restart
		// each chunk at stored row zero.
		err = s.walkProfileItemsSQL(ctx, filter, profileItemsQuery(query.Kind), query.ProfileID, func(visible []SourceItem) (bool, error) {
			visible, err := filterBatch(visible)
			if err != nil {
				return false, err
			}
			kept = append(kept, visible...)
			return sortKey != "" || limit < 0 || len(kept)-offset < limit, nil
		})
		if err != nil {
			return nil, err
		}
	default:
		const chunk = engagementChunkSize
		for read := 0; ; read += chunk {
			raw, err := s.sourceItemsForKind(ctx, filter, query, chunk, read)
			if err != nil {
				return nil, err
			}
			count := len(raw)
			raw, err = filterBatch(raw)
			if err != nil {
				return nil, err
			}
			kept = append(kept, raw...)
			if count < chunk || (sortKey == "" && len(kept)-offset >= limit) {
				break
			}
		}
	}
	switch {
	case relationSort:
		var parent EntityID
		if sortKey == LayoutSortContainerPosition && query.Kind == "entity-media" {
			parent = query.EntityID
		}
		ranked, err := rankLayoutItems(ctx, kept, libraries, parent)
		if err != nil {
			return nil, err
		}
		slices.SortStableFunc(ranked, compareLayoutItems)
		for i := range ranked {
			kept[i] = ranked[i].item
		}
	case sortKey != "":
		if err := s.sortLayoutItemsLocked(ctx, query, filter, libraries, kept); err != nil {
			return nil, err
		}
	}
	return pageOf(kept, limit, offset), nil
}

func (s *Store) layoutSourceLibrariesLocked(ctx context.Context, filter LibraryFilter, options LayoutSourceOptions) (map[LibraryID]layoutSortLibrary, error) {
	libraries, err := loadLibraries(ctx, s.catalogR)
	if err != nil {
		return nil, err
	}
	planes := make(map[LibraryID]*sql.DB)
	for _, plane := range s.unsealedEncryptedPlanesLocked() {
		planes[plane.libraryID] = plane.reader
	}
	visible := make(map[LibraryID]layoutSortLibrary, len(libraries))
	for _, library := range libraries {
		if !libraryVisible(library, filter) {
			continue
		}
		reader := s.catalogR
		if library.Encrypted {
			reader = planes[library.ID]
		}
		if reader != nil {
			pluginID := libraryPluginKey(library)
			visible[library.ID] = layoutSortLibrary{
				reader:   reader,
				pluginID: pluginID,
				rules:    options.Plugins[pluginID],
			}
		}
	}
	return visible, nil
}

// loadRolledUpChildrenLocked finds current paths for the Source's matched
// Media, including unordered relations. loadCardMembersLocked intersects
// these paths with the members originally assigned to each card.
func (s *Store) loadRolledUpChildrenLocked(ctx context.Context, filter LibraryFilter, items []SourceItem, children map[cardMemberKey][]MediaID) error {
	if len(items) == 0 {
		return nil
	}
	libraries, err := s.layoutSourceLibrariesLocked(ctx, filter, LayoutSourceOptions{})
	if err != nil {
		return err
	}
	librariesByReader := make(map[*sql.DB][]LibraryID)
	for id, library := range libraries {
		librariesByReader[library.reader] = append(librariesByReader[library.reader], id)
	}
	type rollUpGroup struct {
		reader *sql.DB
		rules  *ContainerRollUp
	}
	candidates := make(map[rollUpGroup]map[MediaID]struct{})
	for _, item := range items {
		library, ok := libraries[item.LibraryID]
		if !ok {
			continue
		}
		key := rollUpGroup{reader: library.reader, rules: item.rollUp}
		if candidates[key] == nil {
			candidates[key] = make(map[MediaID]struct{})
		}
		for _, id := range item.rollUpMembers {
			candidates[key][id] = struct{}{}
		}
	}
	for group, members := range candidates {
		visible := librariesByReader[group.reader]
		placeholders := slices.Repeat([]string{"?"}, len(visible))
		paths, args := containerRollUpPathsSQL(group.rules, placeholders, visible, false)
		for batch := range slices.Chunk(slices.Collect(maps.Keys(members)), engagementChunkSize) {
			// Only generated placeholders are interpolated. IDs are bound below.
			statement := `WITH matched AS (
				SELECT m.id FROM media m
				WHERE m.trashed_at_ms IS NULL AND m.id IN (` + sqlPlaceholders(len(batch)) + `)` + mediaExcludeExtrasClause + `
			), ` + paths + ` SELECT top_id, media_id FROM tops`
			binds := make([]any, 0, len(batch)+len(args))
			for _, id := range batch {
				binds = append(binds, id)
			}
			if err := readRolledUpChildren(ctx, group.reader, group.rules, statement, append(binds, args...), children); err != nil {
				return err
			}
		}
	}
	return nil
}

func readRolledUpChildren(ctx context.Context, reader *sql.DB, rules *ContainerRollUp, statement string, args []any, children map[cardMemberKey][]MediaID) error {
	rows, err := reader.QueryContext(ctx, statement, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var key cardMemberKey
		var id MediaID
		if err := rows.Scan(&key.entityID, &id); err != nil {
			return err
		}
		key.rollUp = rules
		children[key] = append(children[key], id)
	}
	return rows.Err()
}

func libraryPluginKey(library Library) string {
	if library.PluginID == nil {
		return ""
	}
	return *library.PluginID
}

func layoutItemProgress(item SourceItem, progress map[MediaID]browseProgress) string {
	if item.Kind != "entity" {
		p := progress[item.ID]
		switch {
		case p.watched:
			return "finished"
		case p.inProgress:
			return "in-progress"
		default:
			return "not-started"
		}
	}
	members := item.layoutMembers
	if len(members) == 0 {
		return ""
	}
	finished, started := true, false
	for _, id := range members {
		p := progress[id]
		finished = finished && p.watched
		started = started || p.watched || p.inProgress
	}
	switch {
	case finished:
		return "finished"
	case started:
		return "in-progress"
	default:
		return "not-started"
	}
}

type layoutSortLibrary struct {
	reader   *sql.DB
	pluginID string
	rules    LayoutSourcePlugin
}

type layoutRankedItem struct {
	item  SourceItem
	title string
	key   layoutSortValue
}

type layoutSortValue struct {
	present  bool
	sortLast bool
	name     string
	position float64
}

func compareLayoutSortValues(a, b layoutSortValue) int {
	switch {
	case a.present != b.present:
		if a.present {
			return -1
		}
		return 1
	case a.sortLast != b.sortLast:
		if b.sortLast {
			return -1
		}
		return 1
	case a.name != b.name:
		return cmp.Compare(a.name, b.name)
	default:
		return cmp.Compare(a.position, b.position)
	}
}

func compareLayoutItems(a, b layoutRankedItem) int {
	if c := compareLayoutSortValues(a.key, b.key); c != 0 {
		return c
	}
	if c := cmp.Compare(a.title, b.title); c != 0 {
		return c
	}
	return cmp.Compare(a.item.ID, b.item.ID)
}

func rankLayoutItems(ctx context.Context, items []SourceItem, libraries map[LibraryID]layoutSortLibrary, parent EntityID) ([]layoutRankedItem, error) {
	type group struct {
		library LibraryID
		entity  bool
	}
	byGroup := make(map[group]map[MediaID][]int)
	ranked := make([]layoutRankedItem, len(items))
	for i, item := range items {
		key := group{library: item.LibraryID, entity: item.Kind == "entity"}
		if byGroup[key] == nil {
			byGroup[key] = make(map[MediaID][]int)
		}
		byGroup[key][item.ID] = append(byGroup[key][item.ID], i)
		ranked[i] = layoutRankedItem{item: item, title: strings.ToLower(item.Title)}
	}
	for key, byID := range byGroup {
		library := libraries[key.library]
		ids := slices.Collect(maps.Keys(byID))
		for _, rule := range library.rules.SortRelations {
			if (rule.TargetKind != "media") != key.entity {
				continue
			}
			statement, args := layoutRelationSelection([]LibraryID{key.library}, rule, parent)
			for batch := range slices.Chunk(ids, engagementChunkSize) {
				if err := readLayoutSortValues(ctx, library.reader, statement, args, batch, byID, ranked); err != nil {
					return nil, err
				}
			}
		}
	}
	return ranked, nil
}

func layoutRelationSelection(libraries []LibraryID, rule LayoutSortRelation, parent EntityID) (string, []any) {
	entity := rule.TargetKind != "media"
	target, table, fieldID := "to_media_id", "media", "media_id"
	if entity {
		target, table, fieldID = "to_entity_id", "entity", "entity_id"
	}
	var args []any
	var selectValues, joins, predicate string
	if rule.CreditRole != "" {
		selectValues = "e.title AS name, NULL AS position, 0 AS last"
	} else {
		selectValues = "'' AS name, COALESCE(r.sort_order, ordinal.value) AS position, COALESCE(last.value, 0) AS last"
		joins = " LEFT JOIN " + table + "_field_real ordinal ON ordinal." + fieldID + " = child.id AND ordinal.field = ?" +
			" LEFT JOIN " + table + "_field_int last ON last." + fieldID + " = child.id AND last.field = ?"
		args = append(args, rule.OrdinalField, rule.SortLastField)
	}
	for _, library := range libraries {
		args = append(args, library)
	}
	args = append(args, rule.Kind, rule.Name)
	if entity {
		predicate = " AND child.kind = ?"
		args = append(args, rule.TargetKind)
	}
	if rule.CreditRole != "" {
		attr, attrArgs := attributeValueSQL(EntityBrowseSource{Attribute: LayoutCreditRoleAttribute, Value: rule.CreditRole})
		predicate += attr
		args = append(args, attrArgs...)
	}
	if parent != "" {
		predicate += " AND e.id = ?"
		args = append(args, parent)
	}
	return "SELECT child.id, " + selectValues +
		" FROM entity_relation r JOIN entity e ON e.id = r.from_entity_id" +
		" JOIN " + table + " child ON child.id = r." + target + joins +
		" WHERE e.library_id IN (" + sqlPlaceholders(len(libraries)) + ") AND child.library_id = e.library_id" +
		" AND e.trashed_at_ms IS NULL AND child.trashed_at_ms IS NULL AND e.kind = ? AND r.relation = ?" +
		predicate, args
}

func readLayoutSortValues(ctx context.Context, reader *sql.DB, statement string, args []any, ids []MediaID, byID map[MediaID][]int, items []layoutRankedItem) error {
	args = slices.Clone(args)
	for _, id := range ids {
		args = append(args, id)
	}
	// #nosec G202 -- SQL identifiers are closed and all declaration values are bound.
	rows, err := reader.QueryContext(ctx, statement+" AND child.id IN ("+sqlPlaceholders(len(ids))+")", args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id MediaID
		var name string
		var position sql.NullFloat64
		var sortLast int
		if err := rows.Scan(&id, &name, &position, &sortLast); err != nil {
			return err
		}
		value := layoutSortValue{
			present: name != "" || position.Valid, name: strings.ToLower(name),
			position: position.Float64, sortLast: sortLast != 0 && position.Valid,
		}
		for _, i := range byID[id] {
			if compareLayoutSortValues(value, items[i].key) < 0 {
				items[i].key = value
			}
		}
	}
	return rows.Err()
}
