package qbittorrent

import (
	"context"
	"path/filepath"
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
	// library are the symlink-resolved roots of every Library. Config
	// validation already rejects overlapping download dirs, but Library roots
	// can drift after approval; this keeps the exclusion live at import time.
	library []string
}

// buildGuard resolves the current approved roots and every Library root into a
// rootGuard. Approved roots that do not resolve are dropped
// (an unresolvable root can contain no existing payload); a Library-root
// lookup failure is an error, because the Library exclusion cannot be proven.
func (i *Ingestor) buildGuard(ctx context.Context, approved []string) (rootGuard, error) {
	guard := rootGuard{}
	for _, root := range approved {
		resolved, err := filepath.EvalSymlinks(root)
		if err != nil {
			continue
		}
		guard.approved = append(guard.approved, resolved)
	}
	roots, err := i.catalog.AllLibraryRoots(ctx)
	if err != nil {
		return rootGuard{}, err
	}
	for _, root := range roots {
		resolved, resolveErr := filepath.EvalSymlinks(root)
		if resolveErr != nil {
			// A Library root that does not resolve cannot contain a
			// resolved payload path; keep its cleaned form anyway so the
			// exclusion still covers a literal-prefix match.
			resolved = filepath.Clean(root)
		}
		guard.library = append(guard.library, resolved)
	}
	for _, root := range guard.approved {
		if guard.containsLibrary(root) {
			i.logger.Warn("qbittorrent: approved download root contains a Library root; nothing is imported from it", "root", root)
		}
	}
	return guard, nil
}

// confinesPath reports whether path — with every symlink resolved — lies
// beneath (or at) an approved download root and outside every Library root.
// Any resolution failure is a refusal.
func (g rootGuard) confinesPath(path string) bool {
	_, _, ok := g.confine(path)
	return ok
}

// confine resolves path and returns an approved root it lies beneath and
// its path relative to that root. An approved root that contains a Library
// root is never used: a file opened beneath it could be redirected into the
// Library by a directory swap after the path check (CORE-4948). Any
// resolution failure is a refusal.
func (g rootGuard) confine(path string) (root, rel string, ok bool) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", "", false
	}
	for _, library := range g.library {
		if resolved == library || isSubpath(resolved, library) {
			return "", "", false
		}
	}
	for _, approved := range g.approved {
		if (resolved == approved || isSubpath(resolved, approved)) && !g.containsLibrary(approved) {
			rel, err = filepath.Rel(approved, resolved)
			if err != nil {
				return "", "", false
			}
			return approved, rel, true
		}
	}
	return "", "", false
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
// through a handle on the approved root it resolved under. Every component
// is resolved again by that open, beneath the root and never outside it, so
// a parent directory swapped for a symlink after the check cannot make the
// opened file one outside the approved roots (CORE-4948). The leaf must be a
// regular file, the identity is taken from the open handle, and after the
// open path must still confine and still name that file. On unix the handle stays open so no replacement can
// reuse the inode's number (CORE-4900). The caller closes it once the file
// is relocated.
func (g rootGuard) admitFile(path string) *admittedFile {
	root, rel, ok := g.confine(path)
	if !ok {
		return nil
	}
	if afterAdmissionConfined != nil {
		afterAdmissionConfined()
	}
	admitted := openAdmission(root, rel)
	if admitted == nil {
		return nil
	}
	// The root was opened by path, so a swap of the approved root itself (or
	// an ancestor) is not excluded by the handle: confirm path still confines
	// to an approved root and still names the opened file, which relocation
	// links or copies by path. A swap left in place fails the confinement; a
	// swap undone again leaves path naming a different file.
	if !g.confinesPath(path) || !admitted.stillAt(path) {
		_ = admitted.Close()
		return nil
	}
	return admitted
}

// afterAdmissionConfined, when set by a test, runs between the containment
// check and the open, where a directory swap would race admission.
var afterAdmissionConfined func()
