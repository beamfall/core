package scan

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/beamfall/core/internal/store"
)

// Rescan preview (CORE-1054). A preview walks a Library's roots the way a scan
// would and reports what the scan would change, without writing anything: no
// hashing, no probing, no store writes. It compares each walked file with the
// catalogued row through the scan's own fast-path triple (fingerprint present,
// size, millisecond mtime), so "update" means "the scan will re-hash this
// file", not "the content is known to differ".

// Preview change kinds, named by shape (invariant #1).
const (
	PreviewChangeAdd     = "add"
	PreviewChangeUpdate  = "update"
	PreviewChangeMissing = "missing"
)

// DefaultPreviewChangeLimit bounds the listed changes when the caller asks for
// none or for more than MaxPreviewChangeLimit. The counts always cover every
// change; only the list is bounded.
const (
	DefaultPreviewChangeLimit = 100
	MaxPreviewChangeLimit     = 500
)

// PreviewChange is one planned change: a file the scan would add, re-hash, or
// mark missing.
type PreviewChange struct {
	Kind string `json:"kind"`
	Path string `json:"path"`
}

// Preview is the planned outcome of rescanning a Library's roots.
type Preview struct {
	Adds      int `json:"adds"`
	Updates   int `json:"updates"`
	Missing   int `json:"missing"`
	Unchanged int `json:"unchanged"`
	// Changes lists planned changes in walk order (adds and updates), then
	// missing files, capped at the requested limit. Truncated reports that
	// the counts hold more changes than the list.
	Changes   []PreviewChange `json:"changes"`
	Truncated bool            `json:"truncated"`
	// MissingSkipped carries, per root or drive folder, why the scan would
	// keep its unseen files listed. They are then not counted as missing.
	MissingSkipped []string `json:"missingSkipped"`
}

// PreviewRoots walks roots for libraryID and returns the planned changes,
// listing at most limit of them. It applies the scan's directory exclusions,
// media gates and stability window, and its missing-pass guard. An unreadable
// root fails the preview, as it fails the scan. rule is the Library's image
// rule, so images count as items exactly when the scan imports them
// (CORE-0043, CORE-2180, CORE-2361).
func PreviewRoots(ctx context.Context, st *store.Store, libraryID store.LibraryID, roots []string, limit int, rule ImageRule) (Preview, error) {
	if st == nil {
		return Preview{}, errors.New("store is required")
	}
	if libraryID == "" {
		return Preview{}, errors.New("library ID is required")
	}
	if limit <= 0 || limit > MaxPreviewChangeLimit {
		limit = DefaultPreviewChangeLimit
	}
	stored := map[string]store.MediaFile{}
	if err := st.ForEachMediaFileForLibrary(ctx, libraryID, func(file store.MediaFile) error {
		stored[file.Path] = file
		return nil
	}); err != nil {
		return Preview{}, err
	}
	copies := []string{}
	if err := st.ForEachMediaFileCopyForLibrary(ctx, libraryID, func(path string, _ time.Time) error {
		copies = append(copies, path)
		return nil
	}); err != nil {
		return Preview{}, err
	}
	mounts, err := st.LibraryScanMounts(ctx, libraryID)
	if err != nil {
		return Preview{}, err
	}
	if mounts == nil {
		var files []catalogedFile
		for path, file := range stored {
			files = append(files, catalogedFile{path: path, device: file.Device})
		}
		for _, path := range copies {
			files = append(files, catalogedFile{path: path, further: true})
		}
		if mounts, err = placeFiles(ctx, st, libraryID, files, roots...); err != nil {
			return Preview{}, err
		}
	}
	p := previewState{preview: Preview{Changes: []PreviewChange{}, MissingSkipped: []string{}}, limit: limit, stored: stored, copies: copies, imageRule: rule, mounts: mounts}
	var missing []PreviewChange
	for _, root := range roots {
		rootMissing, err := p.walkRoot(ctx, root)
		if err != nil {
			return Preview{}, err
		}
		missing = append(missing, rootMissing...)
	}
	for _, change := range missing {
		p.record(change)
	}
	return p.preview, nil
}

type previewState struct {
	preview   Preview
	limit     int
	stored    map[string]store.MediaFile
	copies    []string
	imageRule ImageRule
	mounts    map[string]store.ScanMount
}

func (p *previewState) record(change PreviewChange) {
	switch change.Kind {
	case PreviewChangeAdd:
		p.preview.Adds++
	case PreviewChangeUpdate:
		p.preview.Updates++
	case PreviewChangeMissing:
		p.preview.Missing++
	}
	if len(p.preview.Changes) < p.limit {
		p.preview.Changes = append(p.preview.Changes, change)
		return
	}
	p.preview.Truncated = true
}

// walkRoot classifies every walked file under root and returns the root's
// missing files, which the caller records after all walks so the list keeps
// adds and updates first.
func (p *previewState) walkRoot(ctx context.Context, root string) ([]PreviewChange, error) {
	if err := checkScanRootReadable(root); err != nil {
		return nil, err
	}
	root = filepath.Clean(root)
	seen := map[string]bool{}
	walked := 0
	// The scan judges present files after its imports, so the files this walk
	// would add count as present.
	var files []catalogedFile
	ignores := newScanIgnores(root)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if walkErr != nil {
			if entry != nil && entry.IsDir() && path != root {
				return filepath.SkipDir
			}
			return nil
		}
		if skip, skipErr := ignores.skip(path, entry); skip {
			return skipErr
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return nil
		}
		path = filepath.Clean(path)
		if !previewSupportedMediaFile(path, info, p.imageRule) || now().Sub(info.ModTime()) < stabilityWindow {
			return nil
		}
		walked++
		seen[path] = true
		file, known := p.stored[path]
		switch {
		case !known:
			files = append(files, catalogedFile{path: path})
			p.record(PreviewChange{Kind: PreviewChangeAdd, Path: path})
		case previewUnchanged(file, info):
			p.preview.Unchanged++
		default:
			p.record(PreviewChange{Kind: PreviewChangeUpdate, Path: path})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for path, file := range p.stored {
		if seen[path] || !p.imageRule.skips(path) {
			files = append(files, catalogedFile{path: path, device: file.Device, unseen: !seen[path]})
		}
	}
	for _, path := range p.copies {
		files = append(files, catalogedFile{path: path, unseen: !seen[path], further: true})
	}
	plan := planMissing(root, files, walked, p.mounts, ignores.matcher.RulesSkip)
	folders, others := plan.keptFolders()
	for _, folder := range folders {
		p.preview.MissingSkipped = append(p.preview.MissingSkipped, folder+": "+plan.keep[folder])
	}
	if others > 0 {
		p.preview.MissingSkipped = append(p.preview.MissingSkipped, fmt.Sprintf("%s: files are kept under %d more folders", root, others))
	}
	if plan.skip != "" {
		p.preview.MissingSkipped = append(p.preview.MissingSkipped, root+": "+plan.skip)
		return nil, nil
	}
	missing := make([]PreviewChange, 0, len(plan.missing))
	for _, path := range plan.missing {
		missing = append(missing, PreviewChange{Kind: PreviewChangeMissing, Path: path})
	}
	sort.Slice(missing, func(i, j int) bool { return missing[i].Path < missing[j].Path })
	return missing, nil
}

func previewSupportedMediaFile(path string, info fs.FileInfo, rule ImageRule) bool {
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), ".")
	return info.Mode().IsRegular() && titleFromPath(path) != "" && mediaExtensions[ext] && !rule.skips(path)
}

// previewUnchanged is the scan's fast-path test (workerTask.fill): a file the
// scan would skip without hashing.
func previewUnchanged(file store.MediaFile, info fs.FileInfo) bool {
	return file.ContentFingerprint != "" &&
		file.SizeBytes == info.Size() &&
		store.MediaFileModTimeMatches(file.ModTime, info.ModTime())
}

// LibraryStateDigest fingerprints what a preview was planned against: the
// roots and every live catalogued file of the Library with its fingerprint,
// size, mtime and last-seen time. Any scan, import, missing-mark or root
// change in between moves the digest, so a commit can refuse a stale preview.
// A file changing on disk without a catalog write does not move it; the scan
// the commit starts reads the disk as it is then.
func LibraryStateDigest(ctx context.Context, st *store.Store, libraryID store.LibraryID, roots []string) (string, error) {
	if st == nil {
		return "", errors.New("store is required")
	}
	hash := sha256.New()
	sortedRoots := append([]string(nil), roots...)
	sort.Strings(sortedRoots)
	for _, root := range sortedRoots {
		fmt.Fprintf(hash, "root\x00%s\x00", filepath.Clean(root))
	}
	err := st.ForEachMediaFileForLibrary(ctx, libraryID, func(file store.MediaFile) error {
		fmt.Fprintf(hash, "file\x00%s\x00%s\x00%s\x00%s\x00%d\x00%d\x00%d\x00%d\x00",
			file.MediaID, file.Path, file.ContentFingerprint, file.VersionLabel, file.PartOrdinal,
			file.SizeBytes, file.ModTime.UnixMilli(), file.LastSeenAt.UnixMilli())
		return nil
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
