package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

const maxFolderTreeDepth = 3

// FolderEntry is one read-only server folder-tree node for the Manage folder
// picker. It is intentionally generic: folder/file shape, no domain vocabulary.
type FolderEntry struct {
	Name       string
	Path       string
	Kind       string
	Size       int64
	ModifiedAt time.Time
	Children   []FolderEntry
}

// FolderTree returns a bounded read-only view rooted in a visible Library's
// configured roots. A caller may omit root to list configured Library roots, or
// provide a root that must resolve under one of those roots. Symlink-resolved
// containment prevents a picker request from escaping the Library root set.
func (s *Store) FolderTree(ctx context.Context, libraryID LibraryID, root string, depth int, filter LibraryFilter) (FolderEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return FolderEntry{}, err
	}
	library, visible, err := s.healthLibraryLocked(ctx, libraryID, filter)
	if err != nil {
		return FolderEntry{}, err
	}
	if !visible {
		return FolderEntry{}, ValidationError("unknown library")
	}
	roots, err := libraryRootsSQL(ctx, s.catalogR, libraryID)
	if err != nil {
		return FolderEntry{}, err
	}
	if len(roots) == 0 {
		return FolderEntry{}, ValidationError("library has no roots")
	}
	hidden, err := s.hiddenTreeLocked(ctx, library, filter)
	if err != nil {
		return FolderEntry{}, err
	}
	places, err := s.newLibraryPlaces(ctx, s.catalogR)
	if err != nil {
		return FolderEntry{}, err
	}
	companions, err := s.hiddenLibraryMedia(ctx, s.catalogR, places, libraryID, filter)
	if err != nil {
		return FolderEntry{}, err
	}
	leaveOut := func(path string, folder bool) bool {
		if folder {
			return hidden.folder(path)
		}
		return hidden.file(path) || companions.refuse(ctx, path) != nil
	}
	depth = clampFolderTreeDepth(depth)
	if strings.TrimSpace(root) == "" {
		children := make([]FolderEntry, 0, len(roots))
		for _, configured := range roots {
			entry, err := folderEntry(configured, max(0, depth-1), leaveOut)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					children = append(children, FolderEntry{
						Name: filepath.Base(filepath.Clean(configured)),
						Path: filepath.Clean(configured),
						Kind: "folder",
					})
					continue
				}
				return FolderEntry{}, err
			}
			children = append(children, entry)
		}
		return FolderEntry{Name: "Library roots", Kind: "folder", Children: children}, nil
	}

	selected, rootOK, err := hidden.containedVisible(root, roots)
	if err != nil {
		return FolderEntry{}, err
	}
	if !rootOK {
		return FolderEntry{}, ValidationError("folder is outside the library roots")
	}
	isRoot := slices.ContainsFunc(roots, func(configured string) bool {
		base, err := canonicalExistingPath(configured)
		return err == nil && base == selected
	})
	if !isRoot {
		info, err := os.Lstat(selected)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return FolderEntry{}, err
		}
		if err != nil || leaveOut(selected, info.IsDir()) {
			return FolderEntry{}, os.ErrNotExist
		}
	}
	return folderEntry(selected, depth, leaveOut)
}

func clampFolderTreeDepth(depth int) int {
	switch {
	case depth < 0:
		return 0
	case depth > maxFolderTreeDepth:
		return maxFolderTreeDepth
	default:
		return depth
	}
}

func containedFolderRoot(root string, roots []string) (string, bool, error) {
	selected, err := canonicalExistingPath(root)
	if err != nil {
		return "", false, err
	}
	for _, configured := range roots {
		base, err := canonicalExistingPath(configured)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return "", false, err
		}
		if pathWithinRoot(base, selected) {
			return selected, true, nil
		}
	}
	return "", false, nil
}

func canonicalExistingPath(path string) (string, error) {
	abs, err := filepath.Abs(filepath.Clean(path))
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

func folderEntry(path string, depth int, leaveOut func(path string, folder bool) bool) (FolderEntry, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return FolderEntry{}, err
	}
	kind := "file"
	if info.IsDir() {
		kind = "folder"
	}
	entry := FolderEntry{
		Name:       info.Name(),
		Path:       filepath.Clean(path),
		Kind:       kind,
		Size:       info.Size(),
		ModifiedAt: info.ModTime().UTC(),
	}
	if !info.IsDir() || depth <= 0 {
		return entry, nil
	}
	children, err := os.ReadDir(path)
	if err != nil {
		return FolderEntry{}, err
	}
	sort.Slice(children, func(i, j int) bool {
		leftFolder := children[i].IsDir()
		rightFolder := children[j].IsDir()
		if leftFolder != rightFolder {
			return leftFolder
		}
		return strings.ToLower(children[i].Name()) < strings.ToLower(children[j].Name())
	})
	entry.Children = make([]FolderEntry, 0, len(children))
	for _, child := range children {
		if child.Name() == managedFileTrashDir {
			continue
		}
		childPath := filepath.Join(path, child.Name())
		if leaveOut(childPath, child.IsDir()) {
			continue
		}
		childEntry, err := folderEntry(childPath, depth-1, leaveOut)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return FolderEntry{}, err
		}
		entry.Children = append(entry.Children, childEntry)
	}
	return entry, nil
}
