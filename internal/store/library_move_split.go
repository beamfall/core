package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// errMoveSplitsMedia refuses a move to another Library that takes only some of
// the files of a Media. The Media goes to that Library as a whole, so its other
// files would be in neither. It names none of them.
const errMoveSplitsMedia = ValidationError("this item has other files that would stay behind; move all of its files to the other Library together")

const errUndoSplitsMedia = ValidationError("an item would come back without all of its files, so nothing was undone; put back or remove the file that cannot be moved, scan the Library, then undo again")

// movedPaths finds the source of a move that takes the file of a catalog path
// along, itself or in a folder. A volume that folds case has its paths in folded.
type movedPaths struct {
	infos         []os.FileInfo
	exact, folded map[string]int
	folders       bool
}

func (s *Store) newMovedPaths(places *libraryPlaces, from LibraryID, sources []string) (movedPaths, error) {
	m := movedPaths{infos: make([]os.FileInfo, len(sources)), exact: map[string]int{}, folded: map[string]int{}}
	for i, source := range sources {
		own, err := places.owner(from, source)
		if err != nil {
			return m, err
		}
		if m.infos[i], err = os.Lstat(source); err != nil { //nolint:gosec // checked by owner above.
			return m, err
		}
		m.folders = m.folders || m.infos[i].IsDir()
		foldCase := s.managedPathFoldsCase(source)
		for _, path := range places.spellings(own) {
			if foldCase {
				m.folded[asciiLower(path)] = i
			} else {
				m.exact[path] = i
			}
		}
	}
	return m, nil
}

// find returns the source that is path or holds it.
func (m movedPaths) find(path string) (int, bool) {
	lower := path
	if len(m.folded) > 0 {
		lower = asciiLower(path) // as long as path
	}
	for end := len(path); end > 0; end = strings.LastIndexByte(path[:end], filepath.Separator) {
		i, ok := m.exact[path[:end]]
		if !ok {
			i, ok = m.folded[lower[:end]]
		}
		if ok && (end == len(path) || m.infos[i].IsDir()) {
			return i, true
		}
		if !m.folders {
			break
		}
	}
	return 0, false
}

// takes reports whether path reaches a file that moves, however it is spelled.
func (m movedPaths) takes(path string) bool {
	info, err := os.Lstat(path) //nolint:gosec // a file of the catalog, only looked at.
	for err == nil {
		if slices.ContainsFunc(m.infos, func(source os.FileInfo) bool { return os.SameFile(source, info) }) {
			return true
		}
		if !m.folders || path == filepath.Dir(path) {
			break
		}
		path = filepath.Dir(path)
		info, err = os.Stat(path) //nolint:gosec // a folder above it.
	}
	return false
}

// asciiLower folds as SQLite does.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

// splitMediaMoves reports which of sources, the files and folders that one move
// takes from a Library to another, hold a Media with a file that stays behind.
func (s *Store) splitMediaMoves(ctx context.Context, q rowQuerier, places *libraryPlaces, from, to LibraryID, sources []string) (map[int]bool, error) {
	moved, err := s.newMovedPaths(places, from, sources)
	if err != nil {
		return nil, err
	}
	// The index serves exact paths. Folders and folded names need one pass over
	// the Library, whatever the number of sources.
	query, arg := `SELECT f.rowid, f.media_id, f.path FROM media m JOIN media_file f ON f.media_id = m.id
		WHERE m.library_id = ? AND f.missing_at_ms IS NULL`, string(from)
	if !moved.folders && len(moved.folded) == 0 {
		encoded, err := json.Marshal(slices.Collect(maps.Keys(moved.exact)))
		if err != nil {
			return nil, err
		}
		query, arg = `SELECT rowid, media_id, path FROM media_file
			WHERE missing_at_ms IS NULL AND path IN (SELECT value FROM json_each(?))`, string(encoded)
	}
	moving := map[int64]bool{}
	sourcesOf := map[MediaID][]int{}
	if err := eachRow(ctx, q, func(rows *sql.Rows) error {
		var id int64
		var media MediaID
		var path string
		if err := rows.Scan(&id, &media, &path); err != nil {
			return err
		}
		if i, ok := moved.find(path); ok {
			moving[id] = true
			if !slices.Contains(sourcesOf[media], i) {
				sourcesOf[media] = append(sourcesOf[media], i)
			}
		}
		return nil
	}, query, arg); err != nil {
		return nil, err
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
	// A missing file counts too while something is at its path that neither moves
	// nor is the file of a newer row.
	err = eachRow(ctx, q, func(rows *sql.Rows) error {
		var id int64
		var media MediaID
		var path string
		var missing bool
		if err := rows.Scan(&id, &media, &path, &missing); err != nil {
			return err
		}
		if !moving[id] && places.staysIn(from, to, path, missing) && (!missing || !moved.takes(path)) {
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
