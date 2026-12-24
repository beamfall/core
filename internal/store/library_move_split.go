package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
)

// errMoveSplitsMedia refuses a move to another Library that takes only some of
// the files of a Media. The Media goes to that Library as a whole, so its other
// files would be in neither. It names none of them.
const errMoveSplitsMedia = ValidationError("this item has other files that would stay behind; move all of its files to the other Library together")

const errUndoSplitsMedia = ValidationError("an item would come back without all of its files, so nothing was undone; put back or remove the file that cannot be moved, scan the Library, then undo again")

// splitMediaMoves reports which of sources, the files and folders that one move
// takes from a Library to another, hold a Media with a file that stays behind.
func (s *Store) splitMediaMoves(ctx context.Context, q rowQuerier, places *libraryPlaces, from, to LibraryID, sources []string) (map[int]bool, error) {
	moving := map[int64]bool{}
	sourcesOf := map[MediaID][]int{}
	for i, source := range sources {
		own, err := places.owner(from, source)
		if err != nil {
			return nil, err
		}
		info, err := os.Lstat(source) //nolint:gosec // checked by owner above.
		if err != nil {
			return nil, err
		}
		kind := "file"
		if info.IsDir() {
			kind = "folder"
		}
		foldCase := s.managedPathFoldsCase(source)
		for _, path := range places.spellings(own) {
			rows, err := managedMediaRows(ctx, q, path, kind, foldCase, `missing_at_ms IS NULL`)
			if err != nil {
				return nil, err
			}
			for _, row := range rows {
				moving[row.id] = true
				if of := sourcesOf[row.media]; len(of) == 0 || of[len(of)-1] != i {
					sourcesOf[row.media] = append(of, i)
				}
			}
		}
	}
	if len(sourcesOf) == 0 {
		return nil, nil
	}
	ids := make([]MediaID, 0, len(sourcesOf))
	for id := range sourcesOf {
		ids = append(ids, id)
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	split := map[int]bool{}
	// A missing file counts too while something is at its path that is not the
	// file of a newer row.
	err = eachRow(ctx, q, func(rows *sql.Rows) error {
		var id int64
		var media MediaID
		var path string
		var missing bool
		if err := rows.Scan(&id, &media, &path, &missing); err != nil {
			return err
		}
		if !moving[id] && places.staysIn(from, to, path, missing) {
			for _, i := range sourcesOf[media] {
				split[i] = true
			}
		}
		return nil
	}, `SELECT f.rowid, f.media_id, f.path, f.missing_at_ms IS NOT NULL FROM media_file f
		WHERE f.media_id IN (SELECT value FROM json_each(?))
		  AND (f.missing_at_ms IS NULL OR NOT EXISTS (
		    SELECT 1 FROM media_file live WHERE live.path = f.path AND live.missing_at_ms IS NULL))`, string(encoded))
	return split, err
}

// refuseSplitMoves refuses a plan whose moves to another Library split a Media.
func (s *Store) refuseSplitMoves(ctx context.Context, q rowQuerier, from, to LibraryID, actions []FilePlanAction) error {
	places, err := s.newLibraryPlaces(ctx, q)
	if err != nil {
		return err
	}
	var sources []string
	for _, act := range actions {
		if act.Op == "move" || act.Op == "rename" {
			sources = append(sources, act.SourcePath)
		}
	}
	split, err := s.splitMediaMoves(ctx, q, places, from, to, sources)
	if err == nil && len(split) > 0 {
		err = errMoveSplitsMedia
	}
	return err
}

// staysIn reports whether a file that a move from one Library to another leaves
// alone is in the first. One whose place cannot be told is.
func (p *libraryPlaces) staysIn(from, to LibraryID, path string, missing bool) bool {
	if !filepath.IsAbs(path) {
		return !missing // It is no file on disk, and belongs to its Library.
	}
	if _, err := p.owner(to, path); err == nil || !p.holds(from, path) {
		return false
	}
	if !missing {
		return true
	}
	if own, err := p.owner(from, path); err == nil && p.available(own) != nil {
		return true
	}
	_, err := os.Lstat(path) //nolint:gosec // a file of the catalog, only looked at.
	return !errors.Is(err, os.ErrNotExist)
}

// holds reports whether path lies below a root of library and no other
// Library's below that, or cannot be told to lie elsewhere.
func (p *libraryPlaces) holds(library LibraryID, path string) bool {
	place := p.folder(filepath.Dir(path))
	return place.err != nil || slices.ContainsFunc(place.roots, func(i int) bool { return p.roots[i].library == library })
}

// refuseSplitTx refuses an undo that brought a Media back to its Library while
// one of its files stays in the other, whether it was refused or came later.
func (u *batchUndo) refuseSplitTx(ctx context.Context) error {
	if len(u.returned) == 0 {
		return nil
	}
	u.places.refresh()
	ids := make([]MediaID, 0, len(u.returned))
	for id := range u.returned {
		ids = append(ids, id)
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	return eachRow(ctx, u.tx, func(rows *sql.Rows) error {
		var media MediaID
		var path string
		if err := rows.Scan(&media, &path); err != nil {
			return err
		}
		if filepath.IsAbs(path) && u.places.holds(u.returned[media], path) {
			return errUndoSplitsMedia
		}
		return nil
	}, `SELECT media_id, path FROM media_file WHERE missing_at_ms IS NULL
		AND media_id IN (SELECT value FROM json_each(?)) ORDER BY path`, string(encoded))
}
