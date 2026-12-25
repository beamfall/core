package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// libraryPlaces tells which Library root a path really lies in. Every check
// that keeps a file operation inside its Library goes through it. Roots are
// compared by what they resolve to, never by how a path is spelled, and a path
// that matches no root has no owner: there is no default (CORE-5042).
//
// It caches what it read from disk. refresh drops the cache, so an apply can
// check each step against the disk as it is then.
type libraryPlaces struct {
	roots   []libraryRoot
	folders map[string]folderPlace
	above   map[string]rootsAbove
}

// libraryRoot is one saved root of one Library.
type libraryRoot struct {
	library LibraryID
	saved   string
	real    string               // saved with symlinks resolved as far as it exists
	info    os.FileInfo          // nil while the root is not there
	mounts  map[string]ScanMount // the mount points its scans found files on (CORE-5048)
}

// folderPlace is where a folder that may not exist yet lies.
type folderPlace struct {
	real    string
	roots   []int  // the innermost roots at or above it: one folder can serve several Libraries
	spelled string // that root as the asked path spells it, "" when a link leads into it
	trash   bool
	err     error
}

type rootsAbove struct {
	path  string
	roots []int
}

// ownedPath is a path inside a Library root.
type ownedPath struct {
	path    string
	root    int
	spelled string // the root as path spells it
	real    string // path with the symlinks in its folder resolved
}

func (s *Store) newLibraryPlaces(ctx context.Context, q rowsQueryer) (*libraryPlaces, error) {
	return readLibraryPlaces(ctx, q)
}

func readLibraryPlaces(ctx context.Context, q rowsQueryer) (*libraryPlaces, error) {
	rows, err := q.QueryContext(ctx, `SELECT r.library_id, r.root, COALESCE(c.value, '{}') FROM library_roots r
		LEFT JOIN server_config c ON c.key = ? || r.library_id ORDER BY r.library_id, r.root`, libraryScanMountsConfigPrefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	p := &libraryPlaces{}
	for rows.Next() {
		var root libraryRoot
		var scanned string
		if err := rows.Scan(&root.library, &root.saved, &scanned); err != nil {
			return nil, err
		}
		var record scanMountsRecord
		if err := json.Unmarshal([]byte(scanned), &record); err != nil {
			return nil, err
		}
		root.mounts = record.Mounts
		if root.saved, err = filepath.Abs(root.saved); err != nil {
			return nil, err
		}
		p.roots = append(p.roots, root)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	p.refresh()
	return p, nil
}

// refresh forgets what was read from disk.
func (p *libraryPlaces) refresh() {
	p.folders, p.above = map[string]folderPlace{}, map[string]rootsAbove{}
	for i := range p.roots {
		root := &p.roots[i]
		root.real, root.info = root.saved, nil
		if existing, rest, err := resolveFolder(root.saved); err == nil {
			root.real = filepath.Join(existing, rest)
			if rest == "" {
				root.info, _ = os.Stat(existing)
			}
		}
	}
}

// resolveFolder resolves the nearest existing folder at or above dir, and
// returns the rest of dir below it.
func resolveFolder(dir string) (existing, rest string, err error) {
	for at := filepath.Clean(dir); ; {
		_, err := os.Lstat(at) //nolint:gosec // G703: a folder of a configured Library, only looked at
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			if at == filepath.Dir(at) {
				return "", "", err
			}
			rest = filepath.Join(filepath.Base(at), rest)
			at = filepath.Dir(at)
			continue
		}
		if err != nil {
			return "", "", err
		}
		// A link that leads nowhere is an error here, not a missing folder.
		if existing, err = filepath.EvalSymlinks(at); err != nil {
			return "", "", err
		}
		if info, err := os.Stat(existing); err != nil { //nolint:gosec // G703: a folder of a configured Library, only looked at
			return "", "", err
		} else if !info.IsDir() {
			return "", "", fmt.Errorf("%s is not a folder", at)
		}
		return existing, rest, nil
	}
}

func pathDepth(path string) int {
	path = filepath.Clean(path)
	if path == filepath.Dir(path) {
		return 0
	}
	return strings.Count(path, string(filepath.Separator))
}

// isTrashName folds case, as many volumes do.
func isTrashName(name string) bool { return strings.EqualFold(name, managedFileTrashDir) }

// savedRoot finds the root of library that path is, however it is spelled, or
// returns -1.
func (p *libraryPlaces) savedRoot(library LibraryID, path string) int {
	path = filepath.Clean(path)
	info, _ := os.Stat(path)
	return slices.IndexFunc(p.roots, func(root libraryRoot) bool {
		return root.library == library && (root.saved == path || root.info != nil && info != nil && os.SameFile(root.info, info))
	})
}

func (p *libraryPlaces) sameRoot(a, b int) bool {
	x, y := p.roots[a].info, p.roots[b].info
	return a == b || x != nil && y != nil && os.SameFile(x, y)
}

func (p *libraryPlaces) rootsAt(info os.FileInfo) []int {
	var found []int
	for i, root := range p.roots {
		if root.info != nil && os.SameFile(info, root.info) {
			found = append(found, i)
		}
	}
	return found
}

func (p *libraryPlaces) rootsAbove(dir string) rootsAbove {
	if known, ok := p.above[dir]; ok {
		return known
	}
	var out rootsAbove
	if info, err := os.Stat(dir); err == nil { //nolint:gosec // G703: a folder of a configured Library, only looked at
		out = rootsAbove{path: dir, roots: p.rootsAt(info)}
	}
	if len(out.roots) == 0 && dir != filepath.Dir(dir) {
		out = p.rootsAbove(filepath.Dir(dir))
	}
	p.above[dir] = out
	return out
}

func (p *libraryPlaces) folder(dir string) folderPlace {
	place, ok := p.folders[dir]
	if !ok {
		place = p.locate(dir)
		p.folders[dir] = place
	}
	return place
}

func (p *libraryPlaces) locate(dir string) folderPlace {
	existing, rest, err := resolveFolder(dir)
	if err != nil {
		return folderPlace{err: err}
	}
	place := folderPlace{real: filepath.Join(existing, rest)}
	depth := -1
	if above := p.rootsAbove(existing); len(above.roots) > 0 {
		place.roots, depth = above.roots, pathDepth(above.path)
		for at := dir; ; at = filepath.Dir(at) {
			if info, err := os.Stat(at); err == nil && os.SameFile(info, p.roots[place.roots[0]].info) { //nolint:gosec // G703: a folder of a configured Library, only looked at
				place.spelled = at
				break
			}
			if at == filepath.Dir(at) {
				break
			}
		}
	}
	// A root that is not there now has no identity, so its path stands for it.
	key := nameKey(place.real, true, true)
	for i, root := range p.roots {
		d := pathDepth(root.real)
		if root.info != nil || d < depth || !pathWithinRoot(nameKey(root.real, true, true), key) {
			continue
		}
		if d > depth {
			place.roots, depth, place.spelled = nil, d, ""
			for at := dir; at != filepath.Dir(at); at = filepath.Dir(at) {
				if k := nameKey(at, true, true); k == nameKey(root.real, true, true) || k == nameKey(root.saved, true, true) {
					place.spelled = at
					break
				}
			}
		}
		place.roots = append(place.roots, i)
	}
	if depth >= 0 {
		names := strings.Split(place.real, string(filepath.Separator))
		place.trash = slices.ContainsFunc(names[min(depth+1, len(names)):], isTrashName)
	}
	return place
}

// owner returns the root of library that path lies in, whether or not path
// exists. A path in the trash, in a Library nested below this one's root, or
// reached through a link that leads elsewhere has none.
func (p *libraryPlaces) owner(library LibraryID, path string) (ownedPath, error) {
	path = filepath.Clean(path)
	dir := path                                                   // a folder may itself be a root
	if info, err := os.Lstat(path); err != nil || !info.IsDir() { //nolint:gosec // G703: a folder of a configured Library, only looked at
		dir = filepath.Dir(path)
	}
	place := p.folder(dir)
	if place.err != nil {
		return ownedPath{}, ValidationError("the library folder of this path cannot be told: " + path + ": " + place.err.Error())
	}
	own := ownedPath{path: path, root: -1, spelled: place.spelled, real: place.real}
	if dir != path {
		own.real = filepath.Join(place.real, filepath.Base(path))
	}
	if len(place.roots) == 0 {
		return ownedPath{}, ValidationError("path is outside the library roots: " + path)
	}
	for _, i := range place.roots {
		if p.roots[i].library == library {
			own.root = i
			break
		}
	}
	// The mount point of a root that is not there now is taken too.
	missing := slices.ContainsFunc(p.roots, func(root libraryRoot) bool {
		return root.info == nil && root.library != library && nameKey(root.real, true, true) == nameKey(own.real, true, true)
	})
	switch {
	case own.root < 0 || missing:
		return ownedPath{}, ValidationError("path is inside another Library: " + path)
	case place.trash || dir != path && isTrashName(filepath.Base(path)):
		return ownedPath{}, ValidationError("managed trash internals cannot be mutated: " + path)
	case own.spelled == "":
		return ownedPath{}, ValidationError("path is outside its Library root, behind a link: " + path)
	}
	return own, nil
}

// inRoot is owner for a path that must lie in the root spelled root, and in no
// other root nested below it.
func (p *libraryPlaces) inRoot(library LibraryID, root, path string) (ownedPath, error) {
	own, err := p.owner(library, path)
	if err != nil {
		return ownedPath{}, err
	}
	if own.spelled != filepath.Clean(root) {
		return ownedPath{}, ValidationError("path is in another root of its Library: " + path)
	}
	return own, nil
}

// available refuses a write below a root that is not there, or on a drive below
// it that scans know and that is not mounted: creating folders there would fill
// the empty mount point instead.
func (p *libraryPlaces) available(own ownedPath) error {
	root := p.roots[own.root]
	if root.info == nil {
		return ValidationError("the library root is not available: " + root.saved)
	}
	for _, path := range p.spellings(own) {
		if point := nearestScanMount(root.mounts, path); point != "" && !mountedAt(point) {
			return ValidationError("the drive is not available: " + point)
		}
	}
	return nil
}

// awayDrive returns the mount point of the drive that a file listed at path may
// be on while that is away, "" for none.
func (p *libraryPlaces) awayDrive(path string) string {
	for i, root := range p.roots {
		for _, spelled := range []string{root.saved, root.real} {
			if !pathWithinRoot(spelled, path) {
				continue
			}
			for _, path := range p.spellings(ownedPath{path: path, root: i, spelled: spelled}) {
				if point := nearestScanMount(root.mounts, path); point != "" && !root.mounts[point].hasDriveOf(point, path) {
					return point
				}
			}
		}
	}
	return ""
}

// nearestScanMount returns the closest of mounts above path, "" for none.
func nearestScanMount(mounts map[string]ScanMount, path string) string {
	for dir := filepath.Dir(path); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if _, ok := mounts[dir]; ok {
			return dir
		}
	}
	return ""
}

// mountedAt reports whether a file system starts at point now.
func mountedAt(point string) bool {
	info, err := os.Stat(point) //nolint:gosec // recorded by a scan of the Library.
	if err != nil {
		return false
	}
	_, mount, err := mountProbeLocation(point, info)
	return err != nil || mount == point
}

// checkFolder refuses a folder that has a Library root below it. Moving it
// would take that root along.
func (p *libraryPlaces) checkFolder(path string) error {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() {
		return nil // The operation itself reports a missing path.
	}
	place := p.folder(filepath.Clean(path))
	if place.err != nil {
		return place.err
	}
	for _, root := range p.roots {
		if root.info == nil {
			if key := nameKey(root.real, true, true); key != nameKey(place.real, true, true) && pathWithinRoot(nameKey(place.real, true, true), key) {
				return ValidationError("folder holds the root of a library: " + path)
			}
			continue
		}
		for at := filepath.Dir(root.real); ; at = filepath.Dir(at) {
			if above, err := os.Stat(at); err == nil && os.SameFile(above, info) {
				return ValidationError("folder holds the root of a library: " + path)
			}
			if at == filepath.Dir(at) {
				break
			}
		}
	}
	return nil
}

// spellings returns every way the catalog may spell own: under the resolved
// root, and under each saved spelling of it. Scans catalog the saved spelling
// and managed imports the resolved one.
func (p *libraryPlaces) spellings(own ownedPath) []string {
	root := p.roots[own.root]
	rel, err := filepath.Rel(own.spelled, own.path)
	if err != nil {
		return []string{own.path}
	}
	out := []string{filepath.Join(root.real, rel)}
	add := func(path string) {
		if !slices.Contains(out, path) {
			out = append(out, path)
		}
	}
	add(own.path)
	for _, other := range p.roots {
		if other.library == root.library && other.real == root.real {
			add(filepath.Join(other.saved, rel))
		}
	}
	return out
}

// repoints pairs each way the catalog may spell from with the path it becomes.
func (p *libraryPlaces) repoints(from, to ownedPath) [][2]string {
	old, next := p.spellings(from), p.spellings(to)
	out := make([][2]string, len(old))
	for i, path := range old {
		// Between roots with different spellings, take the one a scan uses.
		out[i] = [2]string{path, next[len(next)-1]}
		if len(old) == len(next) {
			out[i][1] = next[i]
		}
	}
	return out
}

// checkAction finds the roots an action works in, and refuses one that would
// leave them.
func (p *libraryPlaces) checkAction(library, destination LibraryID, act FilePlanAction) (src, dst ownedPath, err error) {
	if src, err = p.owner(library, act.SourcePath); err != nil {
		return src, dst, err
	}
	if src.path == src.spelled {
		return src, dst, ValidationError("a library root cannot be moved: " + src.path)
	}
	if err = p.available(src); err != nil {
		return src, dst, err
	}
	if err = p.checkFolder(act.SourcePath); err != nil {
		return src, dst, err
	}
	if act.Op != "rename" && act.Op != "move" {
		return src, src, nil
	}
	if dst, err = p.inRoot(destination, act.destRoot, act.TargetPath); err != nil {
		return src, dst, err
	}
	return src, dst, p.available(dst)
}

// checkManagedAction is checkAction for an operation that is not a FilePlan.
func (s *Store) checkManagedAction(ctx context.Context, q rowsQueryer, library, destination LibraryID, act FilePlanAction) error {
	places, err := s.newLibraryPlaces(ctx, q)
	if err != nil {
		return err
	}
	_, _, err = places.checkAction(library, destination, act)
	return err
}

// catalogedAs returns the cataloged file at own, spelled as its row spells it,
// or own itself and no Media.
func (s *Store) catalogedAs(ctx context.Context, places *libraryPlaces, own ownedPath) (ownedPath, MediaID, string, error) {
	library := places.roots[own.root].library
	for _, path := range places.spellings(own) {
		id, title, err := s.mediaForManagedFilePath(ctx, library, path)
		if err != nil {
			continue // Not cataloged under this spelling.
		}
		own, err = places.owner(library, path)
		return own, id, title, err
	}
	return own, "", "", nil
}

// mediaAtPathsTx names the Media whose available files lie at paths, each once.
func mediaAtPathsTx(ctx context.Context, tx *sql.Tx, paths []string) ([]MediaID, error) {
	var ids []MediaID
	seen := map[MediaID]bool{}
	for _, path := range paths {
		var id MediaID
		err := tx.QueryRowContext(ctx, `SELECT media_id FROM media_file WHERE path = ? AND missing_at_ms IS NULL`, path).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// markStaleTarget marks the live rows at to missing, whichever way they spell
// their root: the move that from came by found nothing there on disk.
func (p *libraryPlaces) markStaleTarget(ctx context.Context, tx *sql.Tx, from []string, to ownedPath, foldFrom, foldTo bool, now time.Time) error {
	moving, err := liveFingerprints(ctx, tx, from, "file", foldFrom)
	if err != nil {
		return err
	}
	for _, path := range p.spellings(to) {
		if err := markStaleManagedMediaMissingTx(ctx, tx, path, "file", foldTo, now, moving); err != nil {
			return err
		}
	}
	return nil
}

// clearFoundTarget readies the paths at to for the live rows at from, whose files
// an undo found back there already. Another live row at such a path is stale, and
// is marked missing, only when the bytes there are of the row that returns and not
// of it. Otherwise free is false and no row changes.
func (p *libraryPlaces) clearFoundTarget(ctx context.Context, tx *sql.Tx, from []string, to ownedPath, kind string, foldFrom, foldTo bool, now time.Time) (free bool, err error) {
	moving, returning := map[string]bool{}, map[string][]managedMediaRow{}
	for _, base := range from {
		rows, err := managedMediaRows(ctx, tx, base, kind, foldFrom, `missing_at_ms IS NULL`)
		if err != nil {
			return false, err
		}
		for _, row := range rows {
			key := nameKey(row.path[len(base):], foldTo, foldTo)
			moving[row.fingerprint] = true
			returning[key] = append(returning[key], row)
		}
	}
	if len(moving) == 0 {
		return true, nil
	}
	realRoot := p.roots[to.root].real
	rel, err := managedRootRelative(realRoot, to.real)
	if err != nil {
		return false, err
	}
	var root *os.Root
	defer func() {
		if root != nil {
			_ = root.Close()
		}
	}()
	var stale []string
	for _, base := range p.spellings(to) {
		rows, err := managedMediaRows(ctx, tx, base, kind, foldTo, `missing_at_ms IS NULL`)
		if err != nil {
			return false, err
		}
		for _, row := range rows {
			below := row.path[len(base):]
			back := returning[nameKey(below, foldTo, foldTo)]
			if moving[row.fingerprint] || len(back) == 0 {
				continue
			}
			if root == nil {
				if root, err = os.OpenRoot(realRoot); err != nil {
					return false, err
				}
			}
			isBack := slices.ContainsFunc(back, func(row managedMediaRow) bool {
				matches, err := mediaRowMatchesFile(ctx, root, filepath.Join(rel, below), row)
				return err == nil && matches
			})
			if !isBack {
				return false, ctx.Err()
			}
			if matches, err := mediaRowMatchesFile(ctx, root, filepath.Join(rel, below), row); err != nil || matches {
				return false, ctx.Err()
			}
			stale = append(stale, row.path)
		}
	}
	for _, path := range stale {
		if err := markStaleManagedMediaMissingTx(ctx, tx, path, "file", foldTo, now, moving); err != nil {
			return false, err
		}
	}
	return true, nil
}

func liveFingerprints(ctx context.Context, tx *sql.Tx, paths []string, kind string, foldCase bool) (map[string]bool, error) {
	found := map[string]bool{}
	for _, path := range paths {
		rows, err := managedMediaRows(ctx, tx, path, kind, foldCase, `missing_at_ms IS NULL`)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			found[row.fingerprint] = true
		}
	}
	return found, nil
}

// repointManagedMedia repoints the catalog rows a move from one path to another
// relocated, whichever way they spell their root, and returns the new paths.
// Without vacant, something was at to before, so the rows there may be of files
// that are on disk, and stay.
func (p *libraryPlaces) repointManagedMedia(ctx context.Context, tx *sql.Tx, from, to ownedPath, kind string, foldFrom, foldTo, vacant bool, now time.Time) ([]string, error) {
	moving, err := liveFingerprints(ctx, tx, p.spellings(from), kind, foldFrom)
	if err != nil {
		return nil, err
	}
	var moved []string
	for _, paths := range p.repoints(from, to) {
		pairs, err := managedMediaPathPairs(ctx, tx, paths[0], paths[1], kind, foldFrom)
		if err != nil {
			return nil, err
		}
		if vacant {
			if err := updateManagedMediaPathsTx(ctx, tx, paths[0], paths[1], kind, foldFrom, foldTo, now, moving); err != nil {
				return nil, err
			}
		} else if err := repointMediaFilesTx(ctx, tx, pairs); err != nil {
			return nil, err
		}
		for _, path := range pairs {
			moved = append(moved, path)
		}
	}
	return moved, nil
}
