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
	return guard, nil
}

// confinesPath reports whether path — with every symlink resolved — lies
// beneath (or at) an approved download root and outside every Library root.
// Any resolution failure is a refusal.
func (g rootGuard) confinesPath(path string) bool {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	underApproved := false
	for _, root := range g.approved {
		if resolved == root || isSubpath(resolved, root) {
			underApproved = true
			break
		}
	}
	if !underApproved {
		return false
	}
	for _, root := range g.library {
		if resolved == root || isSubpath(resolved, root) {
			return false
		}
	}
	return true
}

// admitFile adds a no-follow leaf check to confinesPath and returns the
// regular file admitted by the guard. The file is opened before the check and
// its identity is taken from the open handle, then the path is confined and
// checked to still name that inode. On unix the handle stays open so no
// replacement can reuse that inode's number (CORE-4900). The caller closes
// it once the file is relocated. Each step resolves parent directories
// afresh, so a parent swapped for a symlink mid-admission is not yet
// excluded (CORE-4948).
func (g rootGuard) admitFile(path string) *admittedFile {
	admitted := openAdmission(path)
	if admitted == nil {
		return nil
	}
	// confinesPath resolves the path afresh: confirm it still names the
	// opened file afterwards.
	if !g.confinesPath(path) || !admitted.stillAt(path) {
		_ = admitted.Close()
		return nil
	}
	return admitted
}
