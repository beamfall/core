package store

import (
	"container/heap"
	"context"
	"database/sql"
	"database/sql/driver"
	"slices"
	"strings"

	"modernc.org/sqlite"
)

func init() {
	// Relation and title ties use the same Unicode comparison as the Go
	// ranker. SQLite's built-in lower only folds ASCII.
	sqlite.MustRegisterDeterministicScalarFunction("layout_lower", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		switch title := args[0].(type) {
		case string:
			return strings.ToLower(title), nil
		case []byte:
			return strings.ToLower(string(title)), nil
		default:
			return title, nil
		}
	})
}

// layoutCatalogPageLocked opens one sorted cursor per catalog plane. Merge
// the heads before filtering so offsets count only eligible items.
func (s *Store) layoutCatalogPageLocked(ctx context.Context, filter LibraryFilter, query SourceQuery, libraries map[LibraryID]layoutSortLibrary, filterBatch sourceBatchFilter, sortKey string, offset, limit int) ([]SourceItem, error) {
	byPlane := make(map[*sql.DB][]LibraryID)
	for id, library := range libraries {
		byPlane[library.reader] = append(byPlane[library.reader], id)
	}
	var heads layoutCursorHeap
	for reader, ids := range byPlane {
		slices.Sort(ids)
		statement, args, err := s.layoutCatalogSelection(query, filter, reader != s.catalogR, ids, libraries)
		if err != nil {
			return nil, err
		}
		if statement == "" {
			continue
		}
		if sortKey != "" {
			statement, args = orderLayoutSelection(statement, args, ids, libraries)
		} else {
			statement = orderLayoutTitleSelection(statement)
		}
		// Keep cursor connections out of the pools used by the progress and
		// mute lookups, which may need the same database with rows still open.
		cursorReader, err := s.openLayoutCursorReaderLocked(reader, ids[0])
		if err != nil {
			return nil, err
		}
		defer cursorReader.Close()
		// #nosec G202 -- generated SQL uses closed identifiers and bound values.
		rows, err := cursorReader.QueryContext(ctx, statement, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		cursor := &layoutSourceCursor{rows: rows, ranked: sortKey != "", rollUp: query.RollUp}
		if err := heads.advance(cursor); err != nil {
			return nil, err
		}
	}
	return heads.page(filterBatch, offset, limit)
}

func orderLayoutTitleSelection(statement string) string {
	return "SELECT items.*, lower(title) FROM (" + statement + ") items ORDER BY title COLLATE NOCASE, id"
}

func (s *Store) layoutCatalogSelection(query SourceQuery, filter LibraryFilter, encrypted bool, ids []LibraryID, libraries map[LibraryID]layoutSortLibrary) (string, []any, error) {
	if query.Kind == "all-items" {
		cert, certArgs := certificationFilterSQL(filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
		if encrypted {
			cert, certArgs = planeCertificationFilterSQL(libraries[ids[0]].pluginID, filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
		}
		return allItemsSelection(ids, query, cert, certArgs)
	}
	if query.EntityKind == "" {
		return "", nil, nil
	}
	wrap := func(statement string) string {
		return "SELECT id, 'entity' AS kind, title, library_id, 0 AS duration_seconds, '' AS members FROM (" + statement + ")"
	}
	if query.Layout.CreditRole == "" {
		statement, args, err := s.entityItemsSelection(query, filter, ids, encrypted, libraries[ids[0]].pluginID)
		return wrap(statement), args, err
	}
	joins, fieldArgs, err := s.entityFilterJoins(query.EntityKind, query.EntityFieldFilters)
	if err != nil {
		return "", nil, err
	}
	rolePredicate, roleArgs := attributeValueSQL(EntityBrowseSource{
		Attribute: LayoutCreditRoleAttribute, Value: query.Layout.CreditRole,
	})
	byPlugin := make(map[string][]LibraryID)
	for _, id := range ids {
		library := libraries[id]
		if len(library.rules.CreditRelations) != 0 {
			byPlugin[library.pluginID] = append(byPlugin[library.pluginID], id)
		}
	}
	var selections []string
	var args []any
	for pluginID, ids := range byPlugin {
		cert, certArgs := planeCertificationFilterSQL(pluginID, filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
		statement, binds := creditRoleEntitySelection(joins, fieldArgs, query.EntityKind, ids,
			libraries[ids[0]].rules.CreditRelations, rolePredicate, roleArgs, cert, certArgs)
		selections = append(selections, statement)
		args = append(args, binds...)
	}
	if len(selections) == 0 {
		return "", nil, nil
	}
	return wrap(strings.Join(selections, " UNION ALL ")), args, nil
}

func (s *Store) openLayoutCursorReaderLocked(reader *sql.DB, libraryID LibraryID) (*sql.DB, error) {
	if reader == s.catalogR {
		return openSQLiteReader(s.catalogPath)
	}
	// The read lock keeps the working file registered and unsealed until
	// this cursor closes. Encrypted sort intermediates stay in memory.
	return openSQLiteReaderWithPragmas(s.encryptedDBs[libraryID].workingPath, []string{"temp_store(MEMORY)"})
}

func orderLayoutSelection(statement string, args []any, ids []LibraryID, libraries map[LibraryID]layoutSortLibrary) (string, []any) {
	byRule := make(map[LayoutSortRelation][]LibraryID)
	for _, id := range ids {
		for _, rule := range libraries[id].rules.SortRelations {
			byRule[rule] = append(byRule[rule], id)
		}
	}
	var relations []string
	for rule, ids := range byRule {
		kind := "'entity'"
		if rule.TargetKind == "media" {
			kind = "'media'"
		}
		relation, binds := layoutRelationSelection(ids, rule, "")
		relations = append(relations, "SELECT links.*, "+kind+" AS kind FROM ("+relation+") links")
		args = append(args, binds...)
	}
	if len(relations) == 0 {
		relations = append(relations, "SELECT NULL AS id, '' AS name, NULL AS position, 0 AS last, '' AS kind WHERE 0")
	}
	// Compare the same projected keys in SQLite and in the merge heap.
	return `WITH items AS (` + statement + `),
		links AS (` + strings.Join(relations, " UNION ALL ") + `),
		keys AS (
			SELECT links.id, links.kind, layout_lower(name) AS key_name, COALESCE(position, 0) AS key_position,
			       (last != 0 AND position IS NOT NULL) AS key_last,
			       row_number() OVER (PARTITION BY links.id, links.kind
			         ORDER BY (last != 0 AND position IS NOT NULL), layout_lower(name), COALESCE(position, 0)) AS rank
			FROM links JOIN items ON items.id = links.id AND items.kind = links.kind
			WHERE name != '' OR position IS NOT NULL
		)
		SELECT items.*, layout_lower(items.title), keys.rank IS NULL, COALESCE(key_last, 0),
		       COALESCE(key_name, ''), COALESCE(key_position, 0)
		FROM items LEFT JOIN keys ON keys.id = items.id AND keys.kind = items.kind AND keys.rank = 1
		ORDER BY 8, 9, 10, 11, 7, items.id`, args
}

func scanLayoutSourceItem(rows *sql.Rows, rollUp *ContainerRollUp, extra ...any) (SourceItem, error) {
	var item SourceItem
	var duration int
	var members string
	dest := []any{&item.ID, &item.Kind, &item.Title, &item.LibraryID, &duration, &members}
	if err := rows.Scan(append(dest, extra...)...); err != nil {
		return SourceItem{}, err
	}
	if item.Kind == "media" {
		item.Summary = mediaDurationSummary(duration)
	}
	if members != "" {
		item.rollUp = rollUp
		for _, member := range strings.Split(members, "\x1f") {
			item.rollUpMembers = append(item.rollUpMembers, MediaID(member))
		}
	}
	return item, nil
}

type layoutSourceCursor struct {
	rows   *sql.Rows
	ranked bool
	rollUp *ContainerRollUp
	head   layoutRankedItem
}

func (c *layoutSourceCursor) next() (bool, error) {
	if !c.rows.Next() {
		return false, c.rows.Err()
	}
	var missing bool
	head := &c.head
	dest := []any{&head.title}
	if c.ranked {
		dest = append(dest, &missing, &head.key.sortLast, &head.key.name, &head.key.position)
	}
	item, err := scanLayoutSourceItem(c.rows, c.rollUp, dest...)
	head.item, head.key.present = item, c.ranked && !missing
	return err == nil, err
}

type layoutCursorHeap []*layoutSourceCursor

func (h layoutCursorHeap) Len() int           { return len(h) }
func (h layoutCursorHeap) Less(i, j int) bool { return compareLayoutItems(h[i].head, h[j].head) < 0 }
func (h layoutCursorHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *layoutCursorHeap) Push(x any)        { *h = append(*h, x.(*layoutSourceCursor)) }
func (h *layoutCursorHeap) Pop() any {
	tail := len(*h) - 1
	cursor := (*h)[tail]
	(*h)[tail] = nil
	*h = (*h)[:tail]
	return cursor
}

func (h *layoutCursorHeap) advance(cursor *layoutSourceCursor) error {
	if ok, err := cursor.next(); ok {
		heap.Push(h, cursor)
	} else if err != nil {
		return err
	}
	return nil
}

func (h *layoutCursorHeap) page(filterBatch sourceBatchFilter, offset, limit int) ([]SourceItem, error) {
	page := []SourceItem{}
	var previous *layoutSourceCursor
	raw := make([]SourceItem, 0, engagementChunkSize)
	for limit != 0 {
		raw = raw[:0]
		for len(raw) < engagementChunkSize {
			if previous != nil {
				if err := h.advance(previous); err != nil {
					return nil, err
				}
				previous = nil
			}
			if h.Len() == 0 {
				break
			}
			previous = heap.Pop(h).(*layoutSourceCursor)
			raw = append(raw, previous.head.item)
		}
		if len(raw) == 0 {
			break
		}
		items, err := filterBatch(raw)
		if err != nil {
			return nil, err
		}
		skip := min(offset, len(items))
		offset -= skip
		items = items[skip:]
		if limit > 0 {
			items = items[:min(limit, len(items))]
			limit -= len(items)
		}
		page = append(page, items...)
	}
	return page, nil
}
