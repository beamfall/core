package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"golang.org/x/text/unicode/norm"

	sdk "github.com/beamfall/plugin-sdk"
)

// unitFolders resolves file units for one plan or one lookup. It lists each
// folder once, and for a plan reads the catalog once, so a plan costs what its
// folders hold and not the square of it. It must not outlive a change to them.
type unitFolders struct {
	store       *Store
	q           catalogQueryer
	libraryID   LibraryID
	spec        *sdk.FileManagementSpec
	interactive []string
	wholePlan   bool

	ready   bool
	rules   []companionRule
	roots   []libraryRoot // of this Library
	catalog map[string][]catalogedName
	folders map[string]*unitFolder
	failed  map[string]error // folders that could not be listed
}

type catalogedName struct {
	dir, name string
	id        MediaID
}

type unitFolder struct {
	foldCase bool
	exists   bool
	media    map[string]MediaID  // available cataloged files, by nameKey
	names    []string            // and their names
	stems    map[string][]string // and their lowercase names, by lowercase stem
	distinct int                 // Media they belong to
	entries  []unitEntry         // sorted by lower
	fixed    []unitEntry         // entries a folder-fixed rule may match
}

type unitEntry struct {
	name, lower string
	isDir       bool
}

func (s *Store) newUnitFolders(q catalogQueryer, libraryID LibraryID, spec *sdk.FileManagementSpec, interactive []string, wholePlan bool) *unitFolders {
	return &unitFolders{store: s, q: q, libraryID: libraryID, spec: spec, interactive: interactive,
		wholePlan: wholePlan && libraryID != "", folders: map[string]*unitFolder{}, failed: map[string]error{}}
}

func (u *unitFolders) prepare(ctx context.Context) error {
	if u.ready {
		return nil
	}
	var err error
	if u.spec, u.interactive, err = u.store.resolveLibraryFileSpecLocked(ctx, u.q, u.libraryID, u.spec, u.interactive); err != nil {
		return err
	}
	u.rules = buildMergedCompanionRules(u.spec, u.interactive)
	places, err := u.store.newLibraryPlaces(ctx, u.q)
	if err != nil {
		return err
	}
	for _, root := range places.roots {
		if root.library == u.libraryID && root.real != root.saved {
			u.roots = append(u.roots, root)
		}
	}
	if u.wholePlan {
		names, err := u.query(ctx, "")
		if err != nil {
			return err
		}
		u.catalog = map[string][]catalogedName{}
		for _, name := range names {
			key := foldedDir(name.dir)
			u.catalog[key] = append(u.catalog[key], name)
		}
	}
	u.ready = true
	return nil
}

func foldedDir(dir string) string { return strings.ToLower(strings.ToUpper(dir)) }

// realDir spells dir under the resolved root, so one folder has one spelling
// whichever way the catalog and the caller write it.
func (u *unitFolders) realDir(dir string) string {
	for _, root := range u.roots {
		if rel, err := filepath.Rel(root.saved, dir); err == nil && pathWithinRoot(root.saved, dir) {
			return filepath.Join(root.real, rel)
		}
	}
	return dir
}

// query lists the available cataloged files below dir, or all of the Library's
// when dir is empty.
func (u *unitFolders) query(ctx context.Context, dir string) ([]catalogedName, error) {
	stmt := `SELECT f.media_id, f.path FROM media_file f JOIN media m ON m.id = f.media_id
		WHERE m.trashed_at_ms IS NULL AND f.missing_at_ms IS NULL`
	var args []any
	if u.libraryID != "" {
		stmt += ` AND m.library_id = ?`
		args = append(args, u.libraryID)
	}
	if dir != "" {
		stmt += ` AND f.path LIKE ? ESCAPE '\'`
		args = append(args, escapeSQLLike(strings.TrimSuffix(dir, string(filepath.Separator))+string(filepath.Separator))+"%")
	}
	var rows *sql.Rows
	rows, err := u.q.QueryContext(ctx, stmt, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []catalogedName
	for rows.Next() {
		var id MediaID
		var path string
		if err := rows.Scan(&id, &path); err != nil {
			return nil, err
		}
		path = filepath.Clean(path)
		out = append(out, catalogedName{dir: u.realDir(filepath.Dir(path)), name: filepath.Base(path), id: id})
	}
	return out, rows.Err()
}

// folder lists dir and the cataloged files directly inside it.
func (u *unitFolders) folder(ctx context.Context, dir string) (*unitFolder, error) {
	if known, ok := u.folders[dir]; ok {
		return known, nil
	}
	if err := u.failed[dir]; err != nil {
		return nil, err
	}
	realDir := u.realDir(dir)
	f := &unitFolder{foldCase: u.store.managedPathFoldsCase(dir), media: map[string]MediaID{}, stems: map[string][]string{}}
	cataloged := u.catalog[foldedDir(realDir)]
	if !u.wholePlan {
		spelled := []string{dir}
		for _, root := range u.roots {
			for _, base := range [][2]string{{root.saved, root.real}, {root.real, root.saved}} {
				if rel, err := filepath.Rel(base[0], dir); err == nil && pathWithinRoot(base[0], dir) {
					spelled = append(spelled, filepath.Join(base[1], rel))
				}
			}
		}
		slices.Sort(spelled)
		for _, dir := range slices.Compact(spelled) {
			names, err := u.query(ctx, dir)
			if err != nil {
				return nil, err
			}
			cataloged = append(cataloged, names...)
		}
	}
	ids := map[MediaID]bool{}
	for _, file := range cataloged {
		if file.dir != realDir && (!f.foldCase || !strings.EqualFold(file.dir, realDir)) {
			continue
		}
		f.media[nameKey(file.name, f.foldCase, true)] = file.id
		f.names = append(f.names, file.name)
		lower := lowerName(file.name)
		stem := strings.TrimSuffix(lower, filepath.Ext(lower))
		f.stems[stem] = append(f.stems[stem], lower)
		ids[file.id] = true
	}
	f.distinct = len(ids)

	if u.store.unitFolderReadHook != nil {
		u.store.unitFolderReadHook(dir)
	}
	names, err := listManagedDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		u.failed[dir] = err
		return nil, err
	}
	f.exists = err == nil
	for _, entry := range names {
		e := unitEntry{name: entry.Name(), lower: lowerName(entry.Name()), isDir: entry.IsDir()}
		f.entries = append(f.entries, e)
		if slices.ContainsFunc(u.rules, func(rule companionRule) bool {
			return rule.matchMode == "folder-fixed" && matchesFixedName(rule.fixedNames, e.lower)
		}) {
			f.fixed = append(f.fixed, e)
		}
	}
	slices.SortFunc(f.entries, func(a, b unitEntry) int { return strings.Compare(a.lower, b.lower) })
	u.folders[dir] = f
	return f, nil
}

func lowerName(name string) string { return strings.ToLower(norm.NFC.String(name)) }

func listManagedDir(dir string) ([]os.DirEntry, error) {
	root, err := openManagedDir(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	file, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return file.ReadDir(-1)
}

// candidates are the entries that could belong to a file with this stem: every
// other rule wants a name that starts with it.
func (f *unitFolder) candidates(lowerStem string) []unitEntry {
	first, _ := slices.BinarySearchFunc(f.entries, lowerStem, func(e unitEntry, stem string) int { return strings.Compare(e.lower, stem) })
	var out []unitEntry
	for _, e := range f.entries[first:] {
		if !strings.HasPrefix(e.lower, lowerStem) {
			break
		}
		out = append(out, e)
	}
	for _, e := range f.fixed {
		if !strings.HasPrefix(e.lower, lowerStem) {
			out = append(out, e)
		}
	}
	return out
}

// belongsToLongerStem reports whether a sidecar belongs to other media with a
// more specific name, as Title.Part.II.srt does beside Title.mp4.
func (f *unitFolder) belongsToLongerStem(name, lowerStem string, rules []companionRule) bool {
	lower := lowerName(name)
	if !strings.HasPrefix(lower, lowerStem) {
		return false
	}
	for end := len(lowerStem) + 1; end <= len(lower); end++ {
		stem := lower[:end]
		for _, base := range f.stems[stem] {
			if _, ok := matchCompanionEntry(name, base, stem, len([]rune(stem)), rules, false); ok {
				return true
			}
		}
	}
	return false
}

func (u *unitFolders) resolve(ctx context.Context, mediaPath string) (FileUnit, error) {
	cleanPath := filepath.Clean(strings.TrimSpace(mediaPath))
	if cleanPath == "" || cleanPath == "." {
		return FileUnit{}, ValidationError("media path is required")
	}
	if err := u.prepare(ctx); err != nil {
		return FileUnit{}, err
	}
	dir, base := filepath.Split(cleanPath)
	dir = filepath.Clean(dir)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	folder, err := u.folder(ctx, dir)
	if err != nil {
		return FileUnit{}, err
	}

	unit := FileUnit{PrimaryPath: cleanPath, Dir: dir, FolderUnitMode: "none", Companions: []FileUnitCompanion{}}
	mode := ""
	if u.spec != nil {
		mode = strings.TrimSpace(u.spec.FolderUnitMode)
	}
	switch mode {
	case "dedicated-media-dir":
		if folder.distinct > 1 {
			unit.FolderUnitDegraded = true
		} else {
			unit.FolderUnitMode, unit.FolderUnitDir = mode, dir
		}
	case "container-dir":
		unit.FolderUnitMode = mode
	}
	if stem == "" || !folder.exists {
		return unit, nil
	}

	lowerBase, lowerStem := lowerName(base), lowerName(stem)
	stemRunes := len([]rune(norm.NFC.String(stem)))
	// Looked up once, and only for a folder that holds a fixed-name file.
	ownsFolder := sync.OnceValues(func() (bool, error) {
		return u.store.ownsFolderFilesLocked(ctx, u.q, u.libraryID, cleanPath, folder.media[nameKey(base, folder.foldCase, true)])
	})
	for _, entry := range folder.candidates(lowerStem) {
		name := entry.name
		if name == managedFileTrashDir || strings.EqualFold(norm.NFC.String(name), norm.NFC.String(base)) || entry.isDir ||
			folder.media[nameKey(name, folder.foldCase, true)] != "" {
			continue
		}
		fullPath := filepath.Join(dir, name)
		matched, ok := matchCompanionEntry(name, lowerBase, lowerStem, stemRunes, u.rules, true)
		folderFile := false
		if ok && matched.MatchMode == "folder-fixed" {
			owns, err := ownsFolder()
			if err != nil {
				return FileUnit{}, err
			}
			if !owns || folder.distinct > 1 {
				matched, ok = matchCompanionEntry(name, lowerBase, lowerStem, stemRunes, u.rules, false)
			}
			folderFile = !owns && !ok
		}
		if !folderFile && (!ok || folder.belongsToLongerStem(name, lowerStem, u.rules)) {
			continue
		}
		info, err := os.Lstat(fullPath)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if folderFile {
			unit.folderFiles = append(unit.folderFiles, fullPath)
			continue
		}
		matched.Path = fullPath
		matched.RelPath = name
		matched.SizeBytes = info.Size()
		unit.Companions = append(unit.Companions, matched)
	}

	slices.Sort(unit.folderFiles)
	slices.SortFunc(unit.Companions, func(a, b FileUnitCompanion) int { return strings.Compare(a.RelPath, b.RelPath) })
	// Implicit directory operations must account for every entry. Even one
	// unclassified file, subfolder, symlink or other version stays in place.
	if unit.FolderUnitDir != "" && (folder.distinct != 1 || len(folder.entries) != 1+len(unit.Companions)) {
		unit.FolderUnitDir = ""
		unit.FolderUnitMode = "none"
		unit.FolderUnitDegraded = true
	}
	return unit, nil
}

// neededBy lists the companions of the cataloged files that stay in the
// folders of leaving. A companion several files share, as the parts of one
// item do, stays while one of them does.
func (u *unitFolders) neededBy(ctx context.Context, leaving []string) (map[string]bool, error) {
	if err := u.prepare(ctx); err != nil {
		return nil, err
	}
	gone := map[string]bool{}
	for _, path := range leaving {
		gone[nameKey(path, true, true)] = true
	}
	needed, seen := map[string]bool{}, map[string]bool{}
	for _, path := range leaving {
		dir := filepath.Dir(path)
		if seen[dir] {
			continue
		}
		seen[dir] = true
		folder, err := u.folder(ctx, dir)
		if err != nil {
			return nil, err
		}
		for _, name := range folder.names {
			path := filepath.Join(dir, name)
			if gone[nameKey(path, true, true)] {
				continue
			}
			if _, err := os.Lstat(path); err != nil {
				continue // A file that is no longer there needs nothing.
			}
			unit, err := u.resolve(ctx, path)
			if err != nil {
				return nil, err
			}
			for _, c := range unit.Companions {
				needed[c.Path] = true
			}
		}
	}
	return needed, nil
}
