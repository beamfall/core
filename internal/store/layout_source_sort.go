package store

import (
	"context"
	"database/sql"
	"slices"
)

// sortLayoutItemsLocked uses the browse keys on the Source's eligible items.
// The Source continues to decide membership, even for engagement sorts.
func (s *Store) sortLayoutItemsLocked(ctx context.Context, query SourceQuery, filter LibraryFilter, libraries map[LibraryID]layoutSortLibrary, items []SourceItem) error {
	if len(items) < 2 {
		return nil
	}
	sortKey := query.Layout.SortKey
	order := LibraryBrowseQuery{Sort: sortKey, Seed: query.Seed}
	switch sortKey {
	case layoutSortRecentlyAdded:
		order.Sort, order.Descending = LibraryBrowseSortAdded, true
	case layoutSortRecentlyPlayed:
		order.Sort, order.Descending = LibraryBrowseSortLastWatched, true
	case LibraryBrowseSortAdded, LibraryBrowseSortLastWatched, LibraryBrowseSortPlays, LibraryBrowseSortRating, LibraryBrowseSortAudienceScore:
		order.Descending = true
	}
	if sortKey == LibraryBrowseSortYear || sortKey == LibraryBrowseSortReleaseDate {
		if err := s.annotateEntityYearsLocked(ctx, filter, items); err != nil {
			return err
		}
	}
	type catalogGroup struct {
		reader *sql.DB
		entity bool
	}
	groups := make(map[catalogGroup][]libraryBrowseCandidate)
	for _, item := range items {
		group := catalogGroup{libraries[item.LibraryID].reader, item.Kind == "entity"}
		groups[group] = append(groups[group], libraryBrowseCandidate{item: item, year: item.Year})
	}
	candidates := make([]libraryBrowseCandidate, 0, len(items))
	for group, batch := range groups {
		if err := s.layoutCatalogSortKeysLocked(ctx, group.reader, group.entity, order, libraries, batch); err != nil {
			return err
		}
		candidates = append(candidates, batch...)
	}
	if query.ProfileID != "" {
		if err := s.layoutEngagementSortKeysLocked(ctx, query.ProfileID, sortKey, candidates); err != nil {
			return err
		}
	}
	sortLibraryBrowse(candidates, order)
	for i, candidate := range candidates {
		items[i] = candidate.item
	}
	return nil
}

func (s *Store) layoutCatalogSortKeysLocked(ctx context.Context, reader *sql.DB, entity bool, order LibraryBrowseQuery, libraries map[LibraryID]layoutSortLibrary, batch []libraryBrowseCandidate) error {
	if entity {
		switch order.Sort {
		case LibraryBrowseSortAdded:
			return readLayoutBrowseKeys(ctx, reader, "entity", batch)
		case LibraryBrowseSortReleaseDate:
			for i := range batch {
				if batch[i].year > 0 {
					batch[i].release = int64(batch[i].year)*10000 + 101
				}
			}
		}
		return nil
	}
	if order.Sort == LibraryBrowseSortRandom {
		return nil
	}
	if err := readLayoutBrowseKeys(ctx, reader, "media", batch); err != nil {
		return err
	}
	if order.Sort == LibraryBrowseSortReleaseDate || order.Sort == LibraryBrowseSortAudienceScore {
		var visible []LibraryID
		for id, library := range libraries {
			if library.reader == reader {
				visible = append(visible, id)
			}
		}
		return s.libraryBrowseKeysLocked(ctx, reader, visible, order, batch)
	}
	return nil
}

func readLayoutBrowseKeys(ctx context.Context, reader *sql.DB, kind string, candidates []libraryBrowseCandidate) error {
	columns := `m.rowid, COALESCE(m.year, 0), m.duration_seconds, COALESCE(s.sort_title, '')
		FROM media m LEFT JOIN media_sort_title s ON s.media_id = m.id`
	if kind == "entity" {
		columns = "m.rowid, 0, 0, '' FROM entity m"
	}
	for batch := range slices.Chunk(candidates, engagementChunkSize) {
		byID := make(map[MediaID]*libraryBrowseCandidate, len(batch))
		args := make([]any, 0, len(batch))
		for i := range batch {
			byID[batch[i].item.ID] = &batch[i]
			args = append(args, batch[i].item.ID)
		}
		// #nosec G202 -- columns and table names are fixed, and all IDs are bound.
		rows, err := reader.QueryContext(ctx, "SELECT m.id, "+columns+
			" WHERE m.trashed_at_ms IS NULL AND m.id IN ("+sqlPlaceholders(len(args))+")", args...)
		if err != nil {
			return err
		}
		err = scanLayoutBrowseKeys(rows, byID)
		_ = rows.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func scanLayoutBrowseKeys(rows *sql.Rows, byID map[MediaID]*libraryBrowseCandidate) error {
	for rows.Next() {
		var id MediaID
		var rowID int64
		var year, duration int
		var title string
		if err := rows.Scan(&id, &rowID, &year, &duration, &title); err != nil {
			return err
		}
		c := byID[id]
		c.rowID, c.duration, c.sortTitle = rowID, duration, title
		if year != 0 {
			c.year = year
		}
	}
	return rows.Err()
}

func layoutSortUsesMemberProgress(sortKey string) bool {
	return sortKey == LibraryBrowseSortLastWatched || sortKey == layoutSortRecentlyPlayed || sortKey == LibraryBrowseSortPlays
}

func (s *Store) layoutEngagementSortKeysLocked(ctx context.Context, profileID ProfileID, sortKey string, candidates []libraryBrowseCandidate) error {
	switch {
	case layoutSortUsesMemberProgress(sortKey):
		progress, err := s.browseProgressLocked(ctx, profileID)
		if err != nil {
			return err
		}
		for i := range candidates {
			c := &candidates[i]
			members := c.item.layoutMembers
			if c.item.Kind != "entity" {
				members = []MediaID{c.item.ID}
			}
			for _, id := range members {
				p := progress[id]
				c.plays += p.plays
				if sortKey == layoutSortRecentlyPlayed {
					c.lastWatched = max(c.lastWatched, p.lastPlayed)
				} else {
					c.lastWatched = max(c.lastWatched, p.lastWatched)
				}
			}
			if len(members) > 0 {
				c.plays++ // Zero plays is a known key. The browse sorter treats zero as missing.
			}
		}
	case sortKey == LibraryBrowseSortRating:
		ratings := make(map[string]map[MediaID]int)
		for i := range candidates {
			c := &candidates[i]
			kind := ItemTargetMedia
			if c.item.Kind == "entity" {
				kind = ItemTargetEntity
			}
			if _, ok := ratings[kind]; !ok {
				var err error
				ratings[kind], err = s.browseRatingsLocked(ctx, profileID, kind)
				if err != nil {
					return err
				}
			}
			c.rating = ratings[kind][c.item.ID]
		}
	}
	return nil
}
