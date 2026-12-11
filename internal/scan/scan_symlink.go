package scan

import (
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

// dirIdentity names a directory by device and inode, so two paths to one
// folder (a bind mount, a second symlink) compare equal.
type dirIdentity struct {
	dev, ino uint64
}

// symlinkWalk is one scan walk's view of the folders it has already listed:
// the real path of the root and of every followed symlink target, and their
// device/inode identities (CORE-0364).
type symlinkWalk struct {
	fn        fs.WalkDirFunc
	realRoots []string
	seen      map[dirIdentity]bool
}

// walkScanTree is filepath.WalkDir that also follows a symlinked folder,
// once: the walk descends it under the link's own path, so catalogued paths
// stay inside the Library root. A link whose target is already listed (the
// root, an ancestor, a folder reached through another link) is skipped,
// which is what ends a symlink loop. A platform without device/inode
// identities follows no links.
func walkScanTree(root string, fn fs.WalkDirFunc) error {
	w := &symlinkWalk{fn: fn, seen: map[dirIdentity]bool{}}
	if info, err := os.Stat(root); err == nil {
		w.remember(root, info)
	}
	return w.walk(root)
}

func (w *symlinkWalk) walk(root string) error {
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.Type()&fs.ModeSymlink == 0 {
			return w.fn(path, entry, err)
		}
		return w.follow(path)
	})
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
	if w.listed(real, info) {
		slog.Debug("scan: skipping symlinked folder already walked", "path", path, "target", real)
		return nil
	}
	if !w.remember(real, info) {
		return nil
	}
	entry := fs.FileInfoToDirEntry(info)
	if err := w.fn(path, entry, nil); err != nil {
		return skipDirIsDone(err)
	}
	children, readErr := os.ReadDir(path)
	if readErr != nil {
		return skipDirIsDone(w.fn(path, entry, readErr))
	}
	for _, child := range children {
		if err := w.walk(filepath.Join(path, child.Name())); err != nil {
			return err
		}
	}
	return nil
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
