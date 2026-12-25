package scan

import (
	"io/fs"
	"log/slog"
	"path/filepath"

	"github.com/beamfall/core/internal/scan/scanignore"
)

// scanIgnores is one walk's view of the fixed excluded folders plus the
// operator's ignore markers and .beamfallignore globs (CORE-0364). The scan,
// the rescan preview and the first-scan estimate each make one per walk.
type scanIgnores struct {
	root         string
	matcher      *scanignore.Matcher
	approvedDirs *approvedScanDirs
}

func newScanIgnores(root string) scanIgnores {
	return scanIgnores{
		root:         filepath.Clean(root),
		matcher:      scanignore.New(root),
		approvedDirs: newApprovedScanDirs(),
	}
}

// skip reports whether the walk leaves entry out, and the error WalkDir must
// get for it: fs.SkipDir for a folder, nil for a file.
func (g scanIgnores) skip(path string, entry fs.DirEntry) (bool, error) {
	// The walk root is what the caller chose to scan, whatever it is named
	// (a scan armed at a Library's .incoming folder starts there).
	if filepath.Clean(path) != g.root {
		if err := skipExcludedScanDirectory(entry.Name(), entry.IsDir()); err != nil {
			return true, err
		}
	}
	if !g.matcher.Skip(path, entry.IsDir()) {
		return false, nil
	}
	if entry.IsDir() {
		slog.Debug("scan: skipping ignored folder", "path", path)
		return true, fs.SkipDir
	}
	slog.Debug("scan: skipping ignored file", "path", path)
	return true, nil
}
