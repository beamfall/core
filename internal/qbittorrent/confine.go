package qbittorrent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// rootGuard is the per-pass containment context for endpoint-nominated payload
// paths. Every path a Source reports is untrusted: a compromised
// or MITM'd qBittorrent endpoint can nominate any readable path as a
// completed download. The guard admits only paths whose fully resolved form
// lies beneath a canonical operator-approved download root AND outside every
// Library root, and it refuses symlink leaves outright (no-follow), so
// a link swapped in after resolution can never be fingerprinted or
// hardlinked as if it were the checked file.
type rootGuard struct {
	// approved are the symlink-resolved approved download roots. Empty means
	// nothing can pass (fail-closed until ingest is configured with roots).
	approved []string
	// pinned holds a handle on each approved root, index for index, opened
	// once when the guard is built. Admission resolves a payload beneath
	// these handles and never by the root's path again, so a root or an
	// ancestor swapped later cannot redirect it (CORE-4948).
	pinned []*os.Root
	// library are the symlink-resolved roots of every Library. Config
	// validation already rejects overlapping download dirs, but Library roots
	// can drift after approval; this keeps the exclusion live at import time.
	library []string
}

// buildGuard resolves the current approved roots and every Library root into a
// rootGuard, and pins a handle on each approved root. Approved roots that do
// not resolve or cannot be pinned are dropped (an unresolvable root can
// contain no existing payload); a Library-root lookup failure is an error,
// because the Library exclusion cannot be proven. The caller closes the
// guard when the pass ends.
func (i *Ingestor) buildGuard(ctx context.Context, approved []string) (rootGuard, error) {
	var resolvedApproved []string
	for _, root := range approved {
		resolved, err := resolveAbs(root)
		if err != nil {
			continue
		}
		resolvedApproved = append(resolvedApproved, resolved)
	}
	roots, err := i.catalog.AllLibraryRoots(ctx)
	if err != nil {
		return rootGuard{}, err
	}
	var library []string
	for _, root := range roots {
		resolved, resolveErr := resolveAbs(root)
		if resolveErr != nil {
			// A Library root that does not resolve cannot contain a
			// resolved payload path; keep its cleaned form anyway so the
			// exclusion still covers a literal-prefix match.
			resolved = absOrClean(root)
		}
		library = append(library, resolved)
	}
	guard := newRootGuard(resolvedApproved, library, func(root string, err error) {
		i.logger.Warn("qbittorrent: cannot open approved download root; nothing is imported from it", "root", root, "err", err)
	})
	for _, root := range guard.approved {
		if guard.containsLibrary(root) {
			i.logger.Warn("qbittorrent: approved download root contains a Library root; nothing is imported from it", "root", root)
		}
	}
	return guard, nil
}

// newRootGuard pins each resolved approved root and returns the guard. A root
// that cannot be pinned is reported to unpinned and left out.
func newRootGuard(approved, library []string, unpinned func(root string, err error)) rootGuard {
	guard := rootGuard{library: library}
	for _, root := range approved {
		dir, err := pinRoot(root)
		if err != nil {
			if unpinned != nil {
				unpinned(root, err)
			}
			continue
		}
		guard.approved = append(guard.approved, root)
		guard.pinned = append(guard.pinned, dir)
	}
	return guard
}

// close releases the pinned root handles. Files already admitted stay open.
func (g rootGuard) close() {
	for _, dir := range g.pinned {
		_ = dir.Close()
	}
}

// pinRoot opens a handle on the symlink-free absolute path root and confirms
// it is the directory that path names with no symlink anywhere in it, so a
// root or an ancestor swapped for a symlink cannot redirect the handle
// (CORE-4948). Where the platform resolves a whole path refusing every
// symlink in one call (Linux openat2, macOS O_NOFOLLOW_ANY), that directory's
// identity is taken first and compared with the handle opened by path: the
// Beamfall user needs only search access to the ancestors. Linux without
// openat2 opens the path one component at a time instead, with the same
// result. Elsewhere pinRoot falls back to walkRoot, which needs read access to
// every ancestor.
func pinRoot(root string) (*os.Root, error) {
	held, err := symlinkFreeOpen(root)
	if errors.Is(err, errNoSymlinkFreeOpen) {
		return walkRoot(root)
	}
	if err != nil {
		return nil, err
	}
	// Hold the symlink-free handle until the comparison: while it is open
	// its inode cannot be freed and reused by a directory swapped in.
	defer func() { _ = held.Close() }()
	want, err := held.Stat()
	if err != nil {
		return nil, err
	}
	if beforePinOpen != nil {
		beforePinOpen(filepath.Base(root))
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	if err := sameDir(dir, want); err != nil {
		_ = dir.Close()
		return nil, err
	}
	return dir, nil
}

// errNoSymlinkFreeOpen reports that the platform cannot open a path refusing
// every symlink in it in one call.
var errNoSymlinkFreeOpen = errors.New("qbittorrent: no symlink-free open on this platform")

// sameDir confirms the handle dir is the directory want describes.
func sameDir(dir *os.Root, want os.FileInfo) error {
	got, err := dir.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(want, got) {
		return errRootMoved
	}
	return nil
}

// walkRoot opens a handle on root without trusting that path as a whole. It
// walks down from the volume root one component at a time, each step relative
// to the handle before it: a component must Lstat as a directory, and the
// handle opened for it must be that same directory. A component swapped for a
// symlink, before or during the walk, fails one of the two. os.Root opens
// each directory on the way, so every ancestor must be readable by the
// Beamfall user.
func walkRoot(root string) (*os.Root, error) {
	volume := filepath.VolumeName(root)
	top := volume + string(filepath.Separator)
	dir, err := os.OpenRoot(top)
	if err != nil {
		return nil, err
	}
	rest := strings.Trim(strings.TrimPrefix(root, volume), string(filepath.Separator))
	if rest == "" {
		return dir, nil
	}
	for _, name := range strings.Split(rest, string(filepath.Separator)) {
		next, err := pinStep(dir, name)
		_ = dir.Close()
		if err != nil {
			return nil, err
		}
		dir = next
	}
	return dir, nil
}

// errRootMoved reports a component of an approved root that was not, or did
// not stay, the directory its name led to.
var errRootMoved = errors.New("qbittorrent: approved download root changed while it was opened")

// pinStep opens the directory name beneath dir and confirms it is the one a
// no-follow Lstat saw there.
func pinStep(dir *os.Root, name string) (*os.Root, error) {
	before, err := dir.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !before.IsDir() {
		return nil, errRootMoved
	}
	if beforePinOpen != nil {
		beforePinOpen(name)
	}
	next, err := dir.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	if err := sameDir(next, before); err != nil {
		_ = next.Close()
		return nil, err
	}
	return next, nil
}

// confinesPath reports whether path — with every symlink resolved — lies
// beneath (or at) an approved download root and outside every Library root.
// Any resolution failure is a refusal.
func (g rootGuard) confinesPath(path string) bool {
	resolved, err := resolveAbs(path)
	if err != nil {
		return false
	}
	_, _, ok := g.locate(resolved)
	return ok
}

// confineLeaf resolves the symlinks in path's parent, never its leaf, and
// returns the index of an approved root the result lies beneath and its path
// relative to that root. Leaving the leaf unresolved lets the open beneath
// the root see a symlink leaf and refuse it. Any resolution failure is a
// refusal.
func (g rootGuard) confineLeaf(path string) (root int, rel string, ok bool) {
	parent, err := resolveAbs(filepath.Dir(path))
	if err != nil {
		return 0, "", false
	}
	return g.locate(filepath.Join(parent, filepath.Base(path)))
}

// locate returns the index of an approved root the symlink-free path resolved
// lies beneath and its path relative to that root, refusing any path at or
// beneath a Library root. An approved root that contains a Library root is
// never used: a file opened beneath it could be redirected into the Library
// by a directory swap after the path check (CORE-4948).
func (g rootGuard) locate(resolved string) (root int, rel string, ok bool) {
	for _, library := range g.library {
		if resolved == library || isSubpath(resolved, library) {
			return 0, "", false
		}
	}
	for index, approved := range g.approved {
		if (resolved == approved || isSubpath(resolved, approved)) && !g.containsLibrary(approved) {
			rel, err := filepath.Rel(approved, resolved)
			if err != nil {
				return 0, "", false
			}
			return index, rel, true
		}
	}
	return 0, "", false
}

// containsLibrary reports whether root is, or contains, a Library root.
func (g rootGuard) containsLibrary(root string) bool {
	for _, library := range g.library {
		if library == root || isSubpath(library, root) {
			return true
		}
	}
	return false
}

// admitFile confines path and returns the regular file it names, opened
// beneath the handle pinned on the approved root it resolved under. The open
// resolves every component again beneath that handle and never outside it,
// and the handle is the directory approved when the guard was built, so
// neither a parent directory nor the approved root (or an ancestor) swapped
// after the check can make the opened file one outside the approved roots
// (CORE-4948). Nothing is resolved by path after the open: relocation
// compares what it links or copies with the identity taken from the opened
// handle. On unix the handle stays open so no replacement can reuse the
// inode's number (CORE-4900). The caller closes it once the file is
// relocated.
func (g rootGuard) admitFile(path string) *admittedFile {
	root, rel, ok := g.confineLeaf(path)
	if !ok || root >= len(g.pinned) {
		return nil
	}
	if afterAdmissionConfined != nil {
		afterAdmissionConfined()
	}
	return openAdmission(g.pinned[root], rel)
}

// afterAdmissionConfined, when set by a test, runs between the containment
// check and the open, where a directory swap would race admission.
var afterAdmissionConfined func()

// beforePinOpen, when set by a test, runs between taking a component's
// identity and opening it, in pinRoot and in walkRoot's steps, where a
// directory swap would race the pin.
var beforePinOpen func(name string)

// resolveAbs makes path absolute against the working directory and resolves
// every symlink in it, so approved roots, Library roots and payload paths are
// all compared, and pinned, in the same absolute form.
func resolveAbs(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

// absOrClean returns path made absolute, or cleaned when that fails.
func absOrClean(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return filepath.Clean(path)
}
