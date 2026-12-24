package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// nameKey spells path so that names a volume treats as one entry compare equal.
// Full case folding matches APFS, where "ß" and "SS" are one name.
func nameKey(path string, foldCase, foldUnicode bool) string {
	key := filepath.Clean(path)
	if foldUnicode {
		key = norm.NFD.String(key)
	}
	if foldCase {
		key = cases.Fold().String(key)
		if foldUnicode {
			key = norm.NFD.String(key)
		}
	}
	return key
}

// sameName reports whether two paths differ at most in Unicode normalisation.
func sameName(a, b string) bool {
	return norm.NFC.String(filepath.Clean(a)) == norm.NFC.String(filepath.Clean(b))
}

// planPaths decides, for one plan, which names are the same entry. It asks the
// volume that holds each path, never another root's, and where the answer is
// unknown it treats names equal after folding as the same: a needless conflict
// can be resolved, a trashed file that should have stayed may not be noticed.
// It caches folder listings, so it must not outlive the plan it was made for.
type planPaths struct {
	store    *Store
	volumes  map[string]planVolume
	listings map[string][]string
	folders  map[string]string
	planned  map[string]string
}

// planVolume describes where a folder's names live: the existing folder nearest
// to it with symlinks resolved, and the rest of its path.
type planVolume struct {
	real, rest            string
	foldCase, foldUnicode bool
}

func (s *Store) newPlanPaths() *planPaths {
	return &planPaths{
		store:    s,
		volumes:  map[string]planVolume{},
		listings: map[string][]string{},
		folders:  map[string]string{},
		planned:  map[string]string{},
	}
}

func (p *planPaths) volume(dir string) planVolume {
	if v, ok := p.volumes[dir]; ok {
		return v
	}
	v := planVolume{real: dir, foldCase: true, foldUnicode: true}
	if existing, err := existingMutationDirectory(dir); err == nil {
		if rel, relErr := filepath.Rel(existing, dir); relErr == nil {
			if real, linkErr := filepath.EvalSymlinks(existing); linkErr == nil {
				v.real, v.rest = real, rel
			}
		}
		if caps, capErr := p.store.mountCapabilityProbe.probe(existing, false); capErr == nil {
			v.foldCase = caps.CaseSensitive != CapabilitySupported
			v.foldUnicode = caps.UnicodeSensitive != CapabilitySupported
		}
	}
	p.volumes[dir] = v
	return v
}

// key identifies the entry path names. Two paths with one key may be one entry.
func (p *planPaths) key(path string) string {
	path = filepath.Clean(path)
	v := p.volume(filepath.Dir(path))
	return nameKey(filepath.Join(v.real, v.rest, filepath.Base(path)), v.foldCase, v.foldUnicode)
}

// lexicalKey is key without resolving symlinks, so a folder's key stays a
// prefix of the keys below it.
func (p *planPaths) lexicalKey(path string) string {
	path = filepath.Clean(path)
	v := p.volume(filepath.Dir(path))
	return nameKey(path, v.foldCase, v.foldUnicode)
}

// entryName returns the name dir lists for the entry that name reaches, and
// false when no listed name accounts for it.
func (p *planPaths) entryName(dir, name string, info os.FileInfo) (string, bool) {
	names, ok := p.listings[dir]
	if !ok {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return name, false
		}
		names = make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		slices.Sort(names)
		p.listings[dir] = names
	}
	if _, found := slices.BinarySearch(names, name); found {
		return name, true
	}
	want := nameKey(name, true, true)
	for _, candidate := range names {
		if nameKey(candidate, true, true) != want {
			continue
		}
		if other, err := os.Lstat(filepath.Join(dir, candidate)); err == nil && os.SameFile(info, other) {
			return candidate, true
		}
	}
	return name, false
}

// folder spells dir below root the way the volume lists it, or the way this
// plan first spelled it when it does not exist yet. A file moving into
// "Name/" then lands in, and is recorded under, an existing "name/".
func (p *planPaths) folder(root, dir string) string {
	root, dir = filepath.Clean(root), filepath.Clean(dir)
	if dir == root || !pathWithinRoot(root, dir) {
		return dir
	}
	if spelled, ok := p.folders[dir]; ok {
		return spelled
	}
	spelled := filepath.Join(p.folder(root, filepath.Dir(dir)), filepath.Base(dir))
	if info, err := os.Lstat(spelled); err == nil {
		name, _ := p.entryName(filepath.Dir(spelled), filepath.Base(spelled), info)
		spelled = filepath.Join(filepath.Dir(spelled), name)
	} else {
		key := p.key(spelled)
		if first, ok := p.planned[key]; ok {
			spelled = first
		} else {
			p.planned[key] = spelled
		}
	}
	p.folders[dir] = spelled
	return spelled
}

// spell returns path with its folders spelled as folder does.
func (p *planPaths) spell(root, path string) string {
	return filepath.Join(p.folder(root, filepath.Dir(path)), filepath.Base(path))
}

// plannedEntry is what a path reaches on disk. A nil info means nothing.
type plannedEntry struct {
	path string
	info os.FileInfo
	// certain is false when the folder lists no name that accounts for the entry.
	certain bool
}

// is reports whether both paths reach one directory entry. A second hard link
// is another entry, though os.SameFile calls it the same file.
func (e plannedEntry) is(other plannedEntry) bool {
	return e.info != nil && other.info != nil && e.certain && other.certain &&
		e.path == other.path && os.SameFile(e.info, other.info)
}

func (p *planPaths) onDisk(root, path string) (plannedEntry, error) {
	spelled := p.spell(root, path)
	info, err := os.Lstat(spelled)
	if errors.Is(err, os.ErrNotExist) {
		return plannedEntry{path: spelled}, nil
	}
	if err != nil {
		return plannedEntry{}, err
	}
	name, certain := p.entryName(filepath.Dir(spelled), filepath.Base(spelled), info)
	return plannedEntry{path: filepath.Join(filepath.Dir(spelled), name), info: info, certain: certain}, nil
}

var collisionSuffix = regexp.MustCompile(`^ \(([2-9]|[1-9][0-9]{1,3})\)$`)

// isSuffixedFrom reports whether path is target with a collision suffix, as
// findFreeSuffixedPath writes one.
func isSuffixedFrom(path, target string) bool {
	path, target = norm.NFC.String(filepath.Clean(path)), norm.NFC.String(filepath.Clean(target))
	ext := filepath.Ext(target)
	rest, ok := strings.CutPrefix(path, strings.TrimSuffix(target, ext))
	if !ok {
		return false
	}
	rest, ok = strings.CutSuffix(rest, ext)
	return ok && collisionSuffix.MatchString(rest)
}

// plannedNames records what a plan has already given away.
type plannedNames struct {
	// targets holds every path a file or companion will have afterwards.
	targets map[string]MediaID
	// companions holds the companions some file already takes along.
	companions map[string]bool
}

func newPlannedNames() plannedNames {
	return plannedNames{targets: map[string]MediaID{}, companions: map[string]bool{}}
}

const (
	companionExistsMsg = "a companion file already exists at the target: "
	companionBatchMsg  = "another file in this plan takes the companion target: "
)

// planCompanions lists the companions that move with a file to newPath. problem
// names the first one whose target is taken. A companion shared by several
// files, as a folder's artwork is, goes with the first of them.
func (p *planPaths) planCompanions(unit FileUnit, newPath, srcRoot, destRoot string, names plannedNames) (plans []companionMovePlan, problem string, err error) {
	seen := map[string]bool{}
	for _, c := range unit.Companions {
		dst := targetPathForCompanion(c, newPath)
		if dst == c.Path || names.companions[p.key(c.Path)] {
			continue
		}
		source, err := p.onDisk(srcRoot, c.Path)
		if err != nil {
			return nil, "", err
		}
		if sameName(dst, source.path) {
			continue
		}
		if err := validateManagedTarget(destRoot, dst); err != nil {
			return nil, "", err
		}
		target, err := p.onDisk(destRoot, dst)
		if err != nil {
			return nil, "", err
		}
		key := p.key(dst)
		_, taken := names.targets[key]
		if problem == "" {
			switch {
			case target.info != nil && !target.is(source):
				problem = companionExistsMsg + dst
			case taken || seen[key]:
				problem = companionBatchMsg + dst
			}
		}
		seen[key] = true
		plans = append(plans, companionMovePlan{
			oldPath: c.Path,
			newPath: dst,
			oldRel:  filepath.Base(c.Path),
			newRel:  filepath.Base(dst),
			rewrite: c.RewritePaths || strings.EqualFold(filepath.Ext(dst), ".zip"),
			info:    source.info,
		})
	}
	return plans, problem, nil
}

// claim records companions as taken along, and their targets as used when the
// file really moves.
func (p *planPaths) claim(plans []companionMovePlan, id MediaID, names plannedNames, moves bool) {
	for _, c := range plans {
		names.companions[p.key(c.oldPath)] = true
		if moves {
			names.targets[p.key(c.newPath)] = id
		}
	}
}

func companionPaths(plans []companionMovePlan) []string {
	var paths []string
	for _, c := range plans {
		paths = append(paths, c.oldPath)
	}
	return paths
}

// fileStamp identifies a file's current contents for the plan hash. A folder
// is stamped by what it holds, entry by entry.
func fileStamp(path string, info os.FileInfo) string {
	if info == nil {
		return path
	}
	if info.IsDir() {
		return path + string(filepath.Separator)
	}
	return fmt.Sprintf("%s\x00%d\x00%s", path, info.Size(), info.ModTime().UTC().Format(time.RFC3339Nano))
}

// checkPlannedFile refuses a file that is not the one the plan listed.
func checkPlannedFile(what, path string, planned os.FileInfo) error {
	now, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return ValidationError(what + " is gone since the plan was made: " + path)
	}
	if err != nil {
		return err
	}
	if planned == nil || !os.SameFile(planned, now) || planned.Size() != now.Size() || !planned.ModTime().Equal(now.ModTime()) {
		return ValidationError(what + " changed since the plan was made: " + path)
	}
	return nil
}

// plannedTakes lists what leaves with the source of an action: everything in a
// folder, or the companions of a file to trash.
func plannedTakes(act FilePlanAction) ([]plannedEntry, error) {
	if act.info != nil && act.info.IsDir() {
		return folderEntries(act.SourcePath)
	}
	if act.Op != "trash" {
		return nil, nil // Its companionMoves say it.
	}
	takes := make([]plannedEntry, 0, len(act.Companions))
	for _, path := range act.Companions {
		info, err := os.Lstat(path) //nolint:gosec // resolved below a library root by the planner.
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, unreadable("companion file", path, err)
		}
		takes = append(takes, plannedEntry{path: path, info: info})
	}
	return takes, nil
}

// folderEntries lists everything below dir, in a fixed order. A folder that
// cannot be read is an error: what it holds could not be shown.
func folderEntries(dir string) ([]plannedEntry, error) {
	var entries []plannedEntry
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return unreadable("folder", path, err)
		}
		if path == dir {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return unreadable("file", path, err)
		}
		entries = append(entries, plannedEntry{path: path, info: info})
		return nil
	})
	return entries, err
}

// unreadable names what stops a row that would take it along.
func unreadable(what, path string, err error) error {
	reason := err
	if pathErr := (*fs.PathError)(nil); errors.As(err, &pathErr) {
		reason = pathErr.Err
	}
	return ValidationError(fmt.Sprintf("a %s it takes along cannot be read: %s (%v)", what, path, reason))
}

// checkPlannedSource refuses a source that is not the one the plan listed, or
// that would take along anything the plan did not. changed holds the keys of the
// paths the steps before this one worked on, which may lie in the same folder.
func checkPlannedSource(act FilePlanAction, paths *planPaths, changed []string) error {
	if act.info == nil || !act.info.IsDir() {
		if err := checkPlannedFile("the file", act.SourcePath, act.info); err != nil {
			return err
		}
		for _, entry := range act.takes {
			if err := checkPlannedFile("a companion file", entry.path, entry.info); err != nil {
				return err
			}
		}
		return nil
	}
	now, err := os.Lstat(act.SourcePath)
	if err != nil {
		return err
	}
	if !os.SameFile(act.info, now) {
		return ValidationError("the folder changed since the plan was made: " + act.SourcePath)
	}
	entries, err := folderEntries(act.SourcePath)
	if err != nil {
		return err
	}
	ours := func(path string) bool {
		key := paths.key(path)
		return slices.ContainsFunc(changed, func(done string) bool {
			return pathWithinRoot(done, key) || pathWithinRoot(key, done)
		})
	}
	planned := make(map[string]os.FileInfo, len(act.takes))
	for _, entry := range act.takes {
		planned[entry.path] = entry.info
	}
	for _, entry := range entries {
		info, listed := planned[entry.path]
		delete(planned, entry.path)
		same := listed && os.SameFile(info, entry.info) &&
			(entry.info.IsDir() || info.Size() == entry.info.Size() && info.ModTime().Equal(entry.info.ModTime()))
		if !same && !ours(entry.path) {
			return ValidationError("a file in the folder changed since the plan was made: " + entry.path)
		}
	}
	for path := range planned {
		if !ours(path) {
			return ValidationError("a file in the folder is gone since the plan was made: " + path)
		}
	}
	return nil
}

// removeRespelledFolder removes an empty folder that answers to name but is
// listed under another spelling, as a later plan may leave one, so that name
// can be created as it was. A folder with anything in it stays.
func removeRespelledFolder(parent *os.Root, name string) bool {
	dir, err := parent.Open(".")
	if err != nil {
		return false
	}
	defer dir.Close()
	names, err := dir.Readdirnames(-1)
	if err != nil || slices.Contains(names, name) {
		return false
	}
	info, err := parent.Lstat(name)
	if err != nil || !info.IsDir() {
		return false
	}
	for _, other := range names {
		if nameKey(other, true, true) != nameKey(name, true, true) {
			continue
		}
		if listed, err := parent.Lstat(other); err == nil && os.SameFile(info, listed) {
			return parent.Remove(other) == nil
		}
	}
	return false
}
