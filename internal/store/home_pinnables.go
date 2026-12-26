package store

import (
	"context"
	"slices"
)

// HomePin is the shelf editor's projection of one pinnable target.
type HomePin struct {
	ID, Name string
}

// LibraryPinnables keeps each kind in its existing per-Library presentation order.
type LibraryPinnables struct {
	Collections, SmartCollections, SavedFilters []HomePin
}

// HomePinnables returns household Collections, Smart Collections and the caller's
// own Saved Filters. The caller supplies only accessible Library IDs.
func (s *Store) HomePinnables(ctx context.Context, profile ProfileID, ids []LibraryID) map[LibraryID]LibraryPinnables {
	out := make(map[LibraryID]LibraryPinnables, len(ids))
	if len(ids) == 0 {
		return out
	}
	if err := s.readHomePinnables(ctx, profile, ids, out); err != nil {
		// As before, a failure in one Library or category must not hide the others.
		for _, id := range ids {
			if ctx.Err() != nil {
				break
			}
			var pins LibraryPinnables
			if rows, err := s.Collections(ctx, id, false); err == nil {
				for _, c := range rows {
					pins.Collections = append(pins.Collections, HomePin{string(c.ID), c.Name})
				}
			}
			if rows, err := s.SmartCollections(ctx, id, false); err == nil {
				for _, c := range rows {
					pins.SmartCollections = append(pins.SmartCollections, HomePin{string(c.ID), c.Name})
				}
			}
			if profile != "" {
				if rows, err := s.SavedFilters(ctx, profile, id); err == nil {
					for _, f := range rows {
						pins.SavedFilters = append(pins.SavedFilters, HomePin{string(f.ID), f.Name})
					}
				}
			}
			out[id] = pins
		}
	}
	return out
}

func (s *Store) readHomePinnables(ctx context.Context, profile ProfileID, ids []LibraryID, out map[LibraryID]LibraryPinnables) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	for _, plane := range s.allCatalogPlanesLocked() {
		scope := ids
		if plane.encrypted {
			if !slices.Contains(ids, plane.libraryID) {
				continue
			}
			scope = []LibraryID{plane.libraryID}
		}
		marks, args := libraryIDPlaceholders(scope)
		where := " WHERE library_id IN (" + marks + ") AND " + plane.planeFilterSQL()
		read := func(query string, args []any, add func(*LibraryPinnables, HomePin)) error {
			rows, err := plane.reader.QueryContext(ctx, query, args...)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var id LibraryID
				var pin HomePin
				if err := rows.Scan(&id, &pin.ID, &pin.Name); err != nil {
					return err
				}
				pins := out[id]
				add(&pins, pin)
				out[id] = pins
			}
			return rows.Err()
		}
		// Match Collections (household only), SmartCollections and SavedFilters.
		if err := read("SELECT library_id,id,name FROM collection"+where+
			" AND owner_profile_id IS NULL AND trashed_at_ms IS NULL ORDER BY library_id,COALESCE(parent_id,''),sort_order,name COLLATE NOCASE,id",
			args, func(p *LibraryPinnables, c HomePin) { p.Collections = append(p.Collections, c) }); err != nil {
			return err
		}
		if err := read("SELECT library_id,id,name FROM smart_collection"+where+
			" AND trashed_at_ms IS NULL ORDER BY library_id,created_at_ms DESC",
			args, func(p *LibraryPinnables, c HomePin) { p.SmartCollections = append(p.SmartCollections, c) }); err != nil {
			return err
		}
		if profile != "" {
			if err := read("SELECT library_id,id,name FROM saved_filter"+where+
				" AND profile_id = ? ORDER BY library_id,created_at_ms DESC",
				append(args, profile), func(p *LibraryPinnables, f HomePin) { p.SavedFilters = append(p.SavedFilters, f) }); err != nil {
				return err
			}
		}
	}
	return nil
}
