package store

import (
	"cmp"
	"context"
	"database/sql"
	"slices"
	"strings"
)

const (
	LayoutSortPersonRelation    = "person-relation"
	LayoutSortContainerPosition = "ordered-container-position"
	LayoutCreditRoleAttribute   = "role"
)

// LayoutSourceOptions carries the optional Section settings and the relevant
// declarations of each activated plugin.
type LayoutSourceOptions struct {
	CreditRole     string
	ProgressFilter string
	SortKey        string
	Plugins        map[string]LayoutSourcePlugin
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

// layoutSourceItemsLocked keeps a Source's visibility and profile predicates,
// then filters and orders its results before taking the requested page. Only
// explicit sorts need to exhaust the Source. Callers hold s.mu.
func (s *Store) layoutSourceItemsLocked(ctx context.Context, filter LibraryFilter, query SourceQuery, limit, offset int) ([]SourceItem, error) {
	progressFilter := query.Layout.ProgressFilter
	switch progressFilter {
	case "", "not-started", "in-progress", "finished":
	default:
		return []SourceItem{}, nil
	}
	if query.Layout.CreditRole != "" && query.Kind != "entity-items" {
		return []SourceItem{}, nil
	}
	sortKey := query.Layout.SortKey
	if progressFilter == "" && sortKey == "" {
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
	const chunk = engagementChunkSize
	var kept []SourceItem
	var ranked []layoutRankedItem
	for read := 0; ; read += chunk {
		raw, err := s.sourceItemsForKind(ctx, filter, query, chunk, read)
		if err != nil {
			return nil, err
		}
		rawCount := len(raw)
		raw, err = s.visibleSourceBatchLocked(ctx, filter, query.ProfileID, visibility, raw)
		if err != nil {
			return nil, err
		}
		raw = slices.DeleteFunc(raw, func(item SourceItem) bool {
			_, visible := libraries[item.LibraryID]
			return !visible || (progressFilter != "" && progressFilter != layoutItemProgress(item, progress))
		})
		if sortKey == "" {
			kept = append(kept, raw...)
			if len(kept)-offset >= limit {
				break
			}
		} else {
			batch, err := rankLayoutItems(ctx, raw, libraries)
			if err != nil {
				return nil, err
			}
			ranked = append(ranked, batch...)
		}
		if rawCount < chunk {
			break
		}
	}
	if sortKey == "" {
		return pageOf(kept, limit, offset), nil
	}
	slices.SortStableFunc(ranked, compareLayoutItems)
	page := []SourceItem{}
	if offset < len(ranked) {
		for _, item := range ranked[offset:min(len(ranked), offset+limit)] {
			page = append(page, item.item)
		}
	}
	return page, nil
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

// layoutAllItemsLocked gives grid options the authoritative catalog for each
// visible Library. A protected Library never falls back to the public catalog.
func (s *Store) layoutAllItemsLocked(ctx context.Context, filter LibraryFilter, query SourceQuery, limit, offset int) ([]SourceItem, error) {
	libraries, err := s.layoutSourceLibrariesLocked(ctx, filter, query.Layout)
	if err != nil {
		return nil, err
	}
	var plain []LibraryID
	for id, library := range libraries {
		if library.reader == s.catalogR {
			plain = append(plain, id)
		}
	}
	cert, certArgs := certificationFilterSQL(filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
	if len(plain) == len(libraries) {
		return allItemsFrom(ctx, s.catalogR, plain, query, cert, certArgs, limit, offset)
	}
	readLimit, readOffset := limit, offset
	if len(plain) > 0 || len(libraries) > 1 {
		readLimit, readOffset = offset+limit, 0
	}
	items, err := allItemsFrom(ctx, s.catalogR, plain, query, cert, certArgs, readLimit, readOffset)
	if err != nil {
		return nil, err
	}
	for id, library := range libraries {
		if library.reader == s.catalogR {
			continue
		}
		cert, args := planeCertificationFilterSQL(library.pluginID, filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
		page, err := allItemsFrom(ctx, library.reader, []LibraryID{id}, query, cert, args, readLimit, readOffset)
		if err != nil {
			return nil, err
		}
		items = append(items, page...)
	}
	if len(libraries) == 1 {
		return items, nil
	}
	slices.SortFunc(items, compareSourceTitles)
	return pageOf(items, limit, offset), nil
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
	members := cardMembers(item)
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

func rankLayoutItems(ctx context.Context, items []SourceItem, libraries map[LibraryID]layoutSortLibrary) ([]layoutRankedItem, error) {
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
		for _, rule := range library.rules.SortRelations {
			if (rule.TargetKind != "media") != key.entity {
				continue
			}
			if err := readLayoutSortValues(ctx, library.reader, key.library, key.entity, rule, byID, ranked); err != nil {
				return nil, err
			}
		}
	}
	return ranked, nil
}

func readLayoutSortValues(ctx context.Context, reader *sql.DB, library LibraryID, entity bool, rule LayoutSortRelation, byID map[MediaID][]int, items []layoutRankedItem) error {
	target, table, fieldID := "to_media_id", "media", "media_id"
	if entity {
		target, table, fieldID = "to_entity_id", "entity", "entity_id"
	}
	var args []any
	var selectValues, joins, predicate string
	if rule.CreditRole != "" {
		selectValues = "e.title, NULL, 0"
	} else {
		selectValues = "'', COALESCE(r.sort_order, ordinal.value), COALESCE(last.value, 0)"
		joins = " LEFT JOIN " + table + "_field_real ordinal ON ordinal." + fieldID + " = child.id AND ordinal.field = ?" +
			" LEFT JOIN " + table + "_field_int last ON last." + fieldID + " = child.id AND last.field = ?"
		args = append(args, rule.OrdinalField, rule.SortLastField)
	}
	args = append(args, library, rule.Kind, rule.Name)
	if entity {
		predicate = " AND child.kind = ?"
		args = append(args, rule.TargetKind)
	}
	if rule.CreditRole != "" {
		attr, attrArgs := attributeValueSQL(EntityBrowseSource{Attribute: LayoutCreditRoleAttribute, Value: rule.CreditRole})
		predicate += attr
		args = append(args, attrArgs...)
	}
	for id := range byID {
		args = append(args, id)
	}
	// #nosec G202 -- SQL identifiers are closed and all declaration values are bound.
	rows, err := reader.QueryContext(ctx, "SELECT child.id, "+selectValues+
		" FROM entity_relation r JOIN entity e ON e.id = r.from_entity_id"+
		" JOIN "+table+" child ON child.id = r."+target+joins+
		" WHERE e.library_id = ? AND child.library_id = e.library_id"+
		" AND e.trashed_at_ms IS NULL AND child.trashed_at_ms IS NULL AND e.kind = ? AND r.relation = ?"+
		predicate+" AND child.id IN ("+sqlPlaceholders(len(byID))+")", args...)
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
