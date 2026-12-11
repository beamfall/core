package scan

import (
	"io/fs"
	"log/slog"

	"github.com/beamfall/core/internal/scan/scanignore"
)

// scanIgnores is one walk's view of the fixed excluded folders plus the
// operator's ignore markers and .beamfallignore globs (CORE-0364). The scan,
// the rescan preview and the first-scan estimate each make one per walk.
type scanIgnores struct {
	matcher *scanignore.Matcher
	root    string
}

func newScanIgnores(root string) scanIgnores {
	return scanIgnores{matcher: scanignore.New(root), root: root}
}

// skip reports whether the walk leaves entry out, and the error WalkDir must
// get for it: fs.SkipDir for a folder, nil for a file.
func (g scanIgnores) skip(path string, entry fs.DirEntry) (bool, error) {
	// A walk never skips its own root: a scan rooted at the Incoming Folder
	// (a dot directory) must index it.
	if path != g.root {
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
