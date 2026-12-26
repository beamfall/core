package scan

import (
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// dirIdentity names a directory by device and inode, so two paths to one
// folder (a bind mount, a second symlink) compare equal.
type dirIdentity struct {
	dev, ino uint64
}

var errScanDirChanged = errors.New("scan: directory changed before open")

func dirChangedErr(err error) error {
	if err != nil {
		return err
	}
	return errScanDirChanged
}

// symlinkWalk is one scan walk's view of the folders it has already listed:
// the real path of the root and of every followed symlink target, and their
// device/inode identities (CORE-0364).
type symlinkWalk struct {
	fn             fs.WalkDirFunc
	rootReal       string
	followExternal bool
	onApprovedDir  func(virtualPath, realDir string)
	realRoots      []string
	seen           map[dirIdentity]bool
}

// walkScanTree is filepath.WalkDir that also follows a symlinked folder,
// once: the walk descends it under the link's own path, so catalogued paths
// stay inside the Library root. A link whose target is outside the resolved
// Library root is skipped unless followExternal is enabled. A link whose
// target is already listed (the root, an ancestor, a folder reached through
// another link) is skipped, which is what ends a symlink loop. A platform
// without device/inode identities follows no links. Ordinary directories are
// descended via os.Root so a folder swapped to a symlink between ReadDir and
// descent cannot escape the approved root (CORE-5153).
func walkScanTree(root string, fn fs.WalkDirFunc) error {
	return walkScanTreeWithOptions(root, false, fn)
}

func walkScanTreeWithOptions(root string, followExternal bool, fn fs.WalkDirFunc) error {
	return walkScanTreeWithIgnores(root, followExternal, nil, fn)
}

func walkScanTreeWithIgnores(root string, followExternal bool, ignores *scanIgnores, fn fs.WalkDirFunc) error {
	root = filepath.Clean(root)
	var onApproved func(virtualPath, realDir string)
	if ignores != nil {
		onApproved = func(virtualPath, realDir string) {
			if ignores.matcher != nil {
				ignores.matcher.AllowExternalDir(virtualPath, realDir)
			}
			if ignores.approvedDirs != nil {
				ignores.approvedDirs.allow(virtualPath, realDir)
			}
		}
	}
	rootReal, err := filepath.EvalSymlinks(root)
	if err != nil {
		info, lstatErr := os.Lstat(root)
		if lstatErr != nil {
			err = fn(root, nil, lstatErr)
		} else {
			err = fn(root, fs.FileInfoToDirEntry(info), err)
		}
		if errors.Is(err, fs.SkipAll) || errors.Is(err, fs.SkipDir) {
			return nil
		}
		return err
	}
	rootInfo, statErr := os.Stat(rootReal)
	if statErr != nil {
		err = fn(root, nil, statErr)
		if errors.Is(err, fs.SkipAll) || errors.Is(err, fs.SkipDir) {
			return nil
		}
		return err
	}
	if !rootInfo.IsDir() {
		err = fn(root, fs.FileInfoToDirEntry(rootInfo), nil)
		if errors.Is(err, fs.SkipAll) || errors.Is(err, fs.SkipDir) {
			return nil
		}
		return err
	}
	w := &symlinkWalk{
		fn:             fn,
		rootReal:       rootReal,
		followExternal: followExternal,
		onApprovedDir:  onApproved,
		seen:           map[dirIdentity]bool{},
	}
	w.remember(rootReal, rootInfo)
	err = w.walkRoot(root, rootReal, rootInfo)
	if errors.Is(err, fs.SkipAll) {
		return nil
	}
	return err
}

func (w *symlinkWalk) walkRoot(virtualRoot, realRoot string, expectedInfo fs.FileInfo) error {
	dirRoot, err := os.OpenRoot(realRoot)
	if err != nil {
		return w.fn(virtualRoot, fs.FileInfoToDirEntry(expectedInfo), err)
	}
	held := &heldRoot{Root: dirRoot, path: virtualRoot, real: realRoot, info: expectedInfo}
	defer func() { _ = held.Close() }()
	dirFile, err := dirRoot.Open(".")
	if err != nil {
		return skipDirIsDone(w.fn(virtualRoot, fs.FileInfoToDirEntry(expectedInfo), err))
	}
	opened, err := dirFile.Stat()
	if err != nil || !opened.IsDir() || !os.SameFile(expectedInfo, opened) {
		_ = dirFile.Close()
		return skipDirIsDone(w.fn(virtualRoot, fs.FileInfoToDirEntry(expectedInfo), dirChangedErr(err)))
	}
	entry := fs.FileInfoToDirEntry(opened)
	if err := w.fn(virtualRoot, entry, nil); err != nil {
		_ = dirFile.Close()
		return skipDirIsDone(err)
	}
	children, readErr := dirFile.ReadDir(-1)
	_ = dirFile.Close()
	if readErr != nil {
		return skipDirIsDone(w.fn(virtualRoot, entry, readErr))
	}
	return w.walkChildren(held, virtualRoot, ".", children)
}

func (w *symlinkWalk) walkChildren(dirRoot *heldRoot, dirVirtual, relDir string, children []fs.DirEntry) error {
	slices.SortFunc(children, func(a, b fs.DirEntry) int {
		return strings.Compare(a.Name(), b.Name())
	})
	for _, child := range children {
		name := child.Name()
		childVirtual := filepath.Join(dirVirtual, name)
		childRel := name
		if relDir != "." {
			childRel = filepath.Join(relDir, name)
		}
		typ := child.Type()
		if typ&fs.ModeSymlink != 0 {
			if err := w.follow(childVirtual); err != nil {
				return err
			}
			continue
		}
		if typ.IsDir() {
			if err := w.descendDir(dirRoot, childVirtual, childRel, child); err != nil {
				return err
			}
			continue
		}
		// The listing took every entry's stat, and a large folder is walked long
		// after it was listed. Info asks again, so a file that changed since, or
		// whose drive did, is not judged by what it was.
		entry := rootEntry{DirEntry: child, root: dirRoot, rel: childRel}
		if callErr := w.fn(childVirtual, entry, nil); callErr != nil {
			if errors.Is(callErr, fs.SkipDir) {
				return nil
			}
			return callErr
		}
	}
	return nil
}

// heldRoot is an approved root that a walk holds open.
type heldRoot struct {
	*os.Root
	path string // as the walk reports it
	real string // its resolved path
	info fs.FileInfo
}

// refresh opens the folder at the root's path again when that is another one by
// now. A drive mounted there during the walk hides the folder held open, and the
// files a scan reads are opened by path. The path has to resolve to the approved
// place still, checked as when the walk came to it.
func (r *heldRoot) refresh() error {
	info, err := os.Stat(r.path)
	if err != nil {
		return err
	}
	if os.SameFile(info, r.info) {
		return nil
	}
	if real, err := filepath.EvalSymlinks(r.path); err != nil || real != r.real {
		return dirChangedErr(err)
	}
	dir, opened, _, err := openVerifiedDir(r.path, r.real, info)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	root, err := os.OpenRoot(r.real)
	if err != nil {
		return err
	}
	if held, err := root.Stat("."); err != nil || !os.SameFile(opened, held) {
		_ = root.Close()
		return dirChangedErr(err)
	}
	_ = r.Close()
	r.Root, r.info = root, opened
	return nil
}

// rootEntry is a listed file whose Info is read when asked for, inside the
// approved root.
type rootEntry struct {
	fs.DirEntry
	root *heldRoot
	rel  string
}

func (e rootEntry) Info() (fs.FileInfo, error) {
	if err := e.root.refresh(); err != nil {
		return nil, err
	}
	return e.root.Lstat(e.rel)
}

func (w *symlinkWalk) descendDir(dirRoot *heldRoot, childVirtual, childRel string, entry fs.DirEntry) error {
	// Call fn before Lstat/Open so fs.SkipDir (e.g. excluded folders or folders
	// before a resume checkpoint) never touches an unreadable or skipped directory.
	if err := w.fn(childVirtual, entry, nil); err != nil {
		return skipDirIsDone(err)
	}
	if err := dirRoot.refresh(); err != nil {
		return skipDirIsDone(w.fn(childVirtual, entry, err))
	}
	info, err := dirRoot.Lstat(childRel)
	if err != nil {
		return skipDirIsDone(w.fn(childVirtual, entry, err))
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return w.follow(childVirtual)
	}
	if !info.IsDir() {
		return nil
	}
	dirFile, err := dirRoot.Open(childRel)
	if err != nil {
		// If the folder was swapped for a symlink between Lstat and Open,
		// os.Root refuses to follow it; delegate to follow() so policy applies.
		if linfo, lerr := dirRoot.Lstat(childRel); lerr == nil && linfo.Mode()&fs.ModeSymlink != 0 {
			return w.follow(childVirtual)
		}
		return skipDirIsDone(w.fn(childVirtual, fs.FileInfoToDirEntry(info), err))
	}
	opened, err := dirFile.Stat()
	if err != nil || !opened.IsDir() || !os.SameFile(info, opened) {
		_ = dirFile.Close()
		slog.Debug("scan: skipping directory changed before open", "path", childVirtual)
		return skipDirIsDone(w.fn(childVirtual, fs.FileInfoToDirEntry(info), dirChangedErr(err)))
	}
	children, readErr := dirFile.ReadDir(-1)
	_ = dirFile.Close()
	if readErr != nil {
		return skipDirIsDone(w.fn(childVirtual, fs.FileInfoToDirEntry(opened), readErr))
	}
	return w.walkChildren(dirRoot, childVirtual, childRel, children)
}

// follow walks the folder behind the symlink at path, unless the target is
// not a folder or is already listed. It returns nil to carry on with the
// link's siblings, or a control error the caller's walk must stop on.
func (w *symlinkWalk) follow(path string) error {
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		// A dangling link or a link to a file: not a folder to follow.
		return nil
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil
	}
	if !w.followExternal && !w.withinRoot(real) {
		slog.Debug("scan: skipping symlinked folder outside library root", "path", path, "target", real, "root", w.rootReal)
		return nil
	}
	dirFile, opened, ok, openErr := openVerifiedDir(path, real, info)
	if openErr != nil {
		return skipDirIsDone(w.fn(path, fs.FileInfoToDirEntry(info), openErr))
	}
	if !ok {
		return nil
	}
	if w.listed(real, opened) {
		_ = dirFile.Close()
		slog.Debug("scan: skipping symlinked folder already walked", "path", path, "target", real)
		return nil
	}
	if !w.remember(real, opened) {
		_ = dirFile.Close()
		return nil
	}
	targetRoot, err := os.OpenRoot(real)
	if err != nil {
		_ = dirFile.Close()
		return skipDirIsDone(w.fn(path, fs.FileInfoToDirEntry(opened), err))
	}
	held := &heldRoot{Root: targetRoot, path: path, real: real, info: opened}
	defer func() { _ = held.Close() }()
	targetInfo, err := targetRoot.Stat(".")
	if err != nil || !targetInfo.IsDir() || !os.SameFile(opened, targetInfo) {
		_ = dirFile.Close()
		slog.Debug("scan: skipping symlinked folder changed before root open", "path", path, "target", real)
		return skipDirIsDone(w.fn(path, fs.FileInfoToDirEntry(opened), dirChangedErr(err)))
	}
	if w.onApprovedDir != nil {
		w.onApprovedDir(path, real)
	}
	entry := fs.FileInfoToDirEntry(opened)
	if err := w.fn(path, entry, nil); err != nil {
		_ = dirFile.Close()
		return skipDirIsDone(err)
	}
	children, readErr := dirFile.ReadDir(-1)
	_ = dirFile.Close()
	if readErr != nil {
		return skipDirIsDone(w.fn(path, entry, readErr))
	}
	return w.walkChildren(held, path, ".", children)
}

// openVerifiedDir opens the directory at real only if real itself is a
// non-symlink directory whose identity matches info (the os.Stat result used
// when withinRoot checked real), and re-verifies the opened file descriptor's
// identity with os.SameFile before returning it. This prevents TOCTOU swaps
// between EvalSymlinks/withinRoot and reading the directory's entries.
func openVerifiedDir(path, real string, info fs.FileInfo) (*os.File, fs.FileInfo, bool, error) {
	realInfo, err := os.Lstat(real)
	if err != nil || !realInfo.IsDir() || !os.SameFile(info, realInfo) {
		slog.Debug("scan: skipping symlinked folder changed during resolution", "path", path, "target", real)
		return nil, nil, false, dirChangedErr(err)
	}
	dirFile, err := os.Open(real) //nolint:gosec // G304: real is resolved, checked against root/opt-in, and verified via Lstat + SameFile
	if err != nil {
		return nil, nil, false, err
	}
	opened, err := dirFile.Stat()
	if err != nil || !opened.IsDir() || !os.SameFile(info, opened) || !os.SameFile(realInfo, opened) {
		_ = dirFile.Close()
		slog.Debug("scan: skipping symlinked folder changed before open", "path", path, "target", real)
		return nil, nil, false, dirChangedErr(err)
	}
	return dirFile, opened, true, nil
}

func (w *symlinkWalk) withinRoot(real string) bool {
	return real == w.rootReal || strings.HasPrefix(real, rootPrefix(w.rootReal))
}

// listed reports whether a target folder is already part of this walk: the
// same device/inode as a followed folder, or at or below a listed real path.
func (w *symlinkWalk) listed(real string, info fs.FileInfo) bool {
	if id, ok := identityOf(info); ok && w.seen[id] {
		return true
	}
	for _, root := range w.realRoots {
		if real == root || strings.HasPrefix(real, rootPrefix(root)) {
			return true
		}
	}
	return false
}

// remember records a listed folder; false means the platform cannot name it,
// so the walk does not follow it.
func (w *symlinkWalk) remember(path string, info fs.FileInfo) bool {
	id, ok := identityOf(info)
	if !ok {
		return false
	}
	w.seen[id] = true
	if real, err := filepath.EvalSymlinks(path); err == nil {
		w.realRoots = append(w.realRoots, real)
	}
	return true
}

// skipDirIsDone maps fs.SkipDir for the followed folder itself to nil: the
// walk skips that folder and carries on with its siblings.
func skipDirIsDone(err error) error {
	if errors.Is(err, fs.SkipDir) {
		return nil
	}
	return err
}
