package store

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// Asked for by name, what a caller may not see answers as what does not exist,
// also where the answer is about its kind or place: a different one would
// confirm a guessed name.

// limited reports whether the tree hides anything.
func (t hiddenTree) limited() bool { return len(t.files) > 0 }

// hides reports whether path, a file or folder, is hidden.
func (t hiddenTree) hides(path string) bool { return t.folder(path) || t.file(path) }

// unknown reports whether err, from looking for path, may only say that there is
// no such path: there is none, or it lies in something hidden.
func (t hiddenTree) unknown(path string, err error) bool {
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return true
	}
	abs, absErr := filepath.Abs(path)
	if !t.limited() || absErr != nil {
		return false
	}
	for ; abs != filepath.Dir(abs); abs = filepath.Dir(abs) {
		if t.hides(abs) {
			return true
		}
	}
	return false
}

// containedVisible is containedFolderRoot for a path that a caller asks for. It
// answers os.ErrNotExist for a hidden one; the roots are never hidden.
func (t hiddenTree) containedVisible(path string, roots []string) (string, bool, error) {
	selected, ok, err := containedFolderRoot(path, roots)
	if err == nil && !ok {
		err = errOutsideRoots
	}
	switch {
	case err != nil && t.unknown(path, err):
		return "", false, os.ErrNotExist
	case errors.Is(err, errOutsideRoots):
		return "", false, nil
	case err != nil:
		return "", false, err
	}
	for _, configured := range roots {
		if root, err := canonicalExistingPath(configured); err == nil && root == selected {
			return selected, true, nil
		}
	}
	if t.hides(selected) {
		return "", false, os.ErrNotExist
	}
	return selected, true, nil
}

const errOutsideRoots = ValidationError("folder is outside the library roots")

// managedTreeLocked is the hidden tree for a request that names paths of library.
func (s *Store) managedTreeLocked(ctx context.Context, libraryID LibraryID, policies ...LibraryFilter) (hiddenTree, error) {
	library, visible, err := s.healthLibraryLocked(ctx, libraryID, policies[0])
	if err != nil {
		return hiddenTree{}, err
	}
	if !visible {
		return hiddenTree{}, ValidationError("unknown library")
	}
	return s.hiddenTreeLocked(ctx, library, policies...)
}

// managedVisiblePathLocked is managedExistingPathLocked for a path that a caller
// names. A hidden one and one that does not exist both read as unknown Media, as
// hiddenMedia.refuse does.
func (s *Store) managedVisiblePathLocked(ctx context.Context, hidden hiddenTree, libraryID LibraryID, path string, filter LibraryFilter) (ManagedPath, string, error) {
	found, root, err := s.managedExistingPathLocked(ctx, libraryID, path, filter)
	if err != nil {
		if hidden.unknown(path, err) {
			err = errPlaneMediaNotFound
		}
		return ManagedPath{}, "", err
	}
	if found.Path != root && hidden.hides(found.Path) {
		return ManagedPath{}, "", errPlaneMediaNotFound
	}
	return found, root, nil
}

// managedVisibleFolderLocked is managedVisiblePathLocked for a folder. A file is
// refused with notFolder, unless it may belong to hidden Media.
func (s *Store) managedVisibleFolderLocked(ctx context.Context, hidden hiddenTree, libraryID LibraryID, path string, filter LibraryFilter, notFolder ValidationError) (ManagedPath, string, error) {
	found, root, err := s.managedVisiblePathLocked(ctx, hidden, libraryID, path, filter)
	if err == nil && found.Kind != "folder" {
		err = notFolder
		if hidden.limited() {
			err = errPlaneMediaNotFound
		}
	}
	return found, root, err
}

func isFolder(path string) bool {
	info, err := os.Lstat(path) //nolint:gosec // checked to lie in a Library root.
	return err == nil && info.IsDir()
}
