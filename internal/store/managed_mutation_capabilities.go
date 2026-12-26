package store

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type managedMoveStrategy uint8

const (
	managedMoveInvalid managedMoveStrategy = iota
	managedMoveNoop
	managedMoveAtomicRename
	managedMoveHardlink
	managedMoveVerifiedCopy
)

type managedMove struct {
	strategy managedMoveStrategy
	// caseOnly marks a rename between two spellings of one entry, by case or
	// by Unicode normalisation.
	caseOnly bool
	// source, when set, is the identity the moved file must have. A verified
	// copy compares the file it opens against it, so a source name redirected
	// after validation cannot copy another file (CORE-4770).
	source fs.FileInfo
	// sourceDir and sourceName, when set, name the source through an open
	// handle on its directory. The source is removed through that handle, and
	// only while it is still the expected file, so a directory name redirected
	// after validation cannot cost another file its contents (CORE-4770).
	sourceDir  *os.Root
	sourceName string
	// published, when set, receives the identity of the file a verified copy
	// published and its still-open handle, which the caller then owns and
	// closes. Keeping it open keeps that identity from being reused, so the
	// caller can tell its own copy from a later replacement (CORE-4770).
	published *managedPublished
}

func (s *Store) prepareManagedMove(source, target string) (managedMove, error) {
	if source == target {
		return managedMove{strategy: managedMoveNoop}, nil
	}
	info, err := os.Lstat(source)
	if err != nil {
		return managedMove{}, err
	}
	sourceCaps, err := s.capabilitiesForManagedMutation(source)
	if err != nil {
		return managedMove{}, err
	}
	targetCaps, err := s.capabilitiesForManagedMutation(target)
	if err != nil {
		return managedMove{}, err
	}
	return prepareManagedMoveForCapabilities(source, target, info, sourceCaps, targetCaps)
}

func prepareManagedMoveForCapabilities(
	source, target string,
	info os.FileInfo,
	sourceCaps, targetCaps MountCapabilities,
) (managedMove, error) {
	if sourceCaps.Mount != targetCaps.Mount {
		if info.Mode().IsRegular() &&
			targetCaps.AtomicRename == CapabilitySupported &&
			targetCaps.PermissionPreservation == CapabilitySupported {
			return managedMove{strategy: managedMoveVerifiedCopy}, nil
		}
		return managedMove{}, ValidationError(fmt.Sprintf(
			"mount %q cannot perform managed mutation to mount %q: missing capability %q",
			sourceCaps.Mount, targetCaps.Mount, "cross-mount atomic rename",
		))
	}

	foldCase := sourceCaps.CaseSensitive == CapabilityUnsupported
	foldUnicode := sourceCaps.UnicodeSensitive == CapabilityUnsupported
	caseOnly := (foldCase || foldUnicode) &&
		nameKey(source, foldCase, foldUnicode) == nameKey(target, foldCase, foldUnicode)
	if info.Mode().IsRegular() && !caseOnly && sourceCaps.Hardlinks == CapabilitySupported {
		return managedMove{strategy: managedMoveHardlink}, nil
	}
	if sourceCaps.AtomicRename != CapabilitySupported {
		return managedMove{}, missingMountCapability(sourceCaps, "atomic rename", sourceCaps.AtomicRename)
	}
	if sourceCaps.PermissionPreservation != CapabilitySupported {
		return managedMove{}, missingMountCapability(sourceCaps, "permission preservation", sourceCaps.PermissionPreservation)
	}
	return managedMove{strategy: managedMoveAtomicRename, caseOnly: caseOnly}, nil
}

func (s *Store) capabilitiesForManagedMutation(path string) (MountCapabilities, error) {
	probePath, err := existingMutationDirectory(path)
	if err != nil {
		return MountCapabilities{}, err
	}
	return s.mountCapabilityProbe.probe(probePath, false)
}

func existingMutationDirectory(path string) (string, error) {
	current := filepath.Clean(path)
	for {
		info, err := os.Stat(current)
		if err == nil && info.IsDir() {
			return current, nil
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", fmt.Errorf("managed mutation has no existing parent for %q", path)
		}
		current = parent
	}
}

func missingMountCapability(capabilities MountCapabilities, name string, status CapabilityStatus) error {
	return ValidationError(fmt.Sprintf(
		"mount %q cannot perform managed mutation: missing capability %q (probe reported %s)",
		capabilities.Mount, name, status,
	))
}

func executeManagedMove(move managedMove, source, target string) error {
	return executeManagedMoveVia(hostManagedMoveFS{}, move, source, target)
}

// executeManagedMoveInRoot runs a prepared move with source and target named
// relative to root. Every step resolves inside root and refuses a symlink that
// leads out of it, so a name swapped between validation and the move cannot pull
// a file in from, or push one out to, anywhere outside root (CORE-4770).
func executeManagedMoveInRoot(move managedMove, root *os.Root, source, target string) error {
	return executeManagedMoveVia(rootManagedMoveFS{root: root}, move, source, target)
}

func executeManagedMoveVia(fsys managedMoveFS, move managedMove, source, target string) error {
	if move.strategy == managedMoveNoop {
		return nil
	}
	if move.strategy != managedMoveAtomicRename &&
		move.strategy != managedMoveHardlink &&
		move.strategy != managedMoveVerifiedCopy {
		return errors.New("managed mutation strategy was not prepared")
	}
	return executeManagedMoveOn(fsys, move, source, target)
}

// managedMoveFS is the filesystem a managed move acts through: absolute host
// paths, or names relative to an os.Root.
type managedMoveFS interface {
	MkdirAll(name string, perm os.FileMode) error
	Lstat(name string) (os.FileInfo, error)
	Rename(oldname, newname string) error
	Link(oldname, newname string) error
	Remove(name string) error
	Open(name string) (*os.File, error)
	OpenFile(name string, flag int, perm os.FileMode) (*os.File, error)
	// CreateTemp creates a new file in dir as os.CreateTemp does and returns it
	// with its name in this filesystem's terms.
	CreateTemp(dir, pattern string) (*os.File, string, error)
}

// hostManagedMoveFS acts on absolute host paths. rename, when set, replaces
// os.Rename so tests can inject a failure.
type hostManagedMoveFS struct {
	rename func(string, string) error
}

func (hostManagedMoveFS) MkdirAll(name string, perm os.FileMode) error {
	return os.MkdirAll(name, perm)
}
func (hostManagedMoveFS) Lstat(name string) (os.FileInfo, error) { return os.Lstat(name) }
func (fsys hostManagedMoveFS) Rename(oldname, newname string) error {
	if fsys.rename != nil {
		return fsys.rename(oldname, newname)
	}
	return os.Rename(oldname, newname)
}
func (hostManagedMoveFS) Link(oldname, newname string) error { return os.Link(oldname, newname) }
func (hostManagedMoveFS) Remove(name string) error           { return os.Remove(name) }

// Open and CreateTemp return files that can be renamed or removed while open,
// on Windows too: a verified-copy move publishes its copy and removes its
// source while holding both open (CORE-4770).
func (hostManagedMoveFS) Open(name string) (*os.File, error) { return openSharingDelete(name) }

//nolint:gosec // name comes from a prepared managed move whose production callers validate or derive it within managed Library/trash roots.
func (hostManagedMoveFS) OpenFile(name string, flag int, perm os.FileMode) (*os.File, error) {
	return os.OpenFile(name, flag, perm)
}
func (hostManagedMoveFS) CreateTemp(dir, pattern string) (*os.File, string, error) {
	file, err := createTempSharingDelete(dir, pattern)
	if err != nil {
		return nil, "", err
	}
	return file, file.Name(), nil
}

// rootManagedMoveFS acts on names relative to root and cannot leave it.
type rootManagedMoveFS struct {
	root *os.Root
}

func (fsys rootManagedMoveFS) MkdirAll(name string, perm os.FileMode) error {
	return fsys.root.MkdirAll(name, perm)
}
func (fsys rootManagedMoveFS) Lstat(name string) (os.FileInfo, error) { return fsys.root.Lstat(name) }
func (fsys rootManagedMoveFS) Rename(oldname, newname string) error {
	return fsys.root.Rename(oldname, newname)
}
func (fsys rootManagedMoveFS) Link(oldname, newname string) error {
	return fsys.root.Link(oldname, newname)
}
func (fsys rootManagedMoveFS) Remove(name string) error           { return fsys.root.Remove(name) }
func (fsys rootManagedMoveFS) Open(name string) (*os.File, error) { return fsys.root.Open(name) }
func (fsys rootManagedMoveFS) OpenFile(name string, flag int, perm os.FileMode) (*os.File, error) {
	return fsys.root.OpenFile(name, flag, perm)
}

// CreateTemp mirrors os.CreateTemp: a random decimal of at most ten digits
// replacing the last "*" (or appended), created exclusively with mode 0600. The
// short token keeps the temporary name within the same component-length budget
// os.CreateTemp leaves for long Library file names.
func (fsys rootManagedMoveFS) CreateTemp(dir, pattern string) (*os.File, string, error) {
	prefix, suffix := pattern, ""
	if i := strings.LastIndex(pattern, "*"); i >= 0 {
		prefix, suffix = pattern[:i], pattern[i+1:]
	}
	for range 10000 {
		name := filepath.Join(dir, prefix+strconv.FormatUint(uint64(rand.Uint32()), 10)+suffix) //nolint:gosec // G404: uniqueness comes from O_EXCL inside the os.Root, as in os.CreateTemp; the name is not a secret.
		file, err := fsys.root.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return nil, "", err
		}
		return file, name, nil
	}
	return nil, "", &os.PathError{Op: "createtemp", Path: filepath.Join(dir, pattern), Err: os.ErrExist}
}

func executeManagedMoveWithRename(
	move managedMove,
	source, target string,
	rename func(string, string) error,
) error {
	return executeManagedMoveOn(hostManagedMoveFS{rename: rename}, move, source, target)
}

func executeManagedMoveOn(fsys managedMoveFS, move managedMove, source, target string) error {
	if err := fsys.MkdirAll(filepath.Dir(target), 0o750); err != nil {
		return err
	}
	if info, err := fsys.Lstat(target); err == nil {
		sourceInfo, sourceErr := fsys.Lstat(source)
		if !move.caseOnly || sourceErr != nil || !os.SameFile(sourceInfo, info) {
			return errors.New("managed mutation target already exists: " + target)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if move.strategy == managedMoveAtomicRename {
		if move.caseOnly {
			return executeCaseOnlyRename(fsys, source, target)
		}
		return fsys.Rename(source, target)
	}
	if move.strategy == managedMoveVerifiedCopy {
		return executeVerifiedCopyMove(fsys, move, source, target)
	}
	if err := fsys.Link(source, target); err != nil {
		return err
	}
	// A hard link keeps the inode, so a target that is not the expected file
	// was linked from a redirected source or replaced since. Its identity is
	// not one the move can vouch for, so it is left in place, as is the
	// source; only the validated file is ever withdrawn (CORE-4770).
	if move.source != nil {
		if linked, err := fsys.Lstat(target); err != nil {
			return err
		} else if !os.SameFile(linked, move.source) {
			return errManagedPathIdentity
		}
	}
	if err := removeManagedMoveSource(fsys, move, source, move.source); err != nil {
		return errors.Join(err, withdrawManagedTarget(fsys, target, move.source))
	}
	return nil
}

// managedPublished is the file a verified copy published: its identity and an
// open handle that pins it.
type managedPublished struct {
	info fs.FileInfo
	file *os.File
}

// recoverManagedMoveSource recreates a removed source from the open copy, at
// its name in the pinned source directory when there is one, and never over a
// file that has appeared there since.
func recoverManagedMoveSource(fsys managedMoveFS, move managedMove, source string, copy *os.File, perm os.FileMode) error {
	open, name := fsys.OpenFile, source
	if move.sourceDir != nil {
		open, name = move.sourceDir.OpenFile, move.sourceName
	}
	recovered, err := open(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	if _, err := copy.Seek(0, io.SeekStart); err != nil {
		return errors.Join(err, recovered.Close())
	}
	if _, err := io.Copy(recovered, copy); err != nil {
		return errors.Join(err, recovered.Close())
	}
	return errors.Join(recovered.Sync(), recovered.Close())
}

// withdrawManagedTarget removes a name a move published, but only while it is
// still the file the move put there (want, when set): a replacement found at
// the name is preserved and reported rather than deleted (CORE-4770).
func withdrawManagedTarget(fsys managedMoveFS, name string, want fs.FileInfo) error {
	if want != nil {
		current, err := fsys.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !os.SameFile(current, want) {
			return errManagedPathIdentity
		}
	}
	return fsys.Remove(name)
}

// removeManagedMoveSource removes a moved file's source: through the move's
// pinned source directory when it has one, otherwise by name, and only while
// the source is still want (when want is set).
func removeManagedMoveSource(fsys managedMoveFS, move managedMove, source string, want fs.FileInfo) error {
	lstat, remove, name := fsys.Lstat, fsys.Remove, source
	if move.sourceDir != nil {
		lstat, remove, name = move.sourceDir.Lstat, move.sourceDir.Remove, move.sourceName
	}
	if want != nil {
		current, err := lstat(name)
		if err != nil {
			return err
		}
		if !os.SameFile(current, want) {
			return errManagedPathIdentity
		}
	}
	return remove(name)
}

func executeCaseOnlyRename(fsys managedMoveFS, source, target string) error {
	token, err := newManagedTrashID()
	if err != nil {
		return err
	}
	temporary := filepath.Join(filepath.Dir(source), ".beamfall-case-rename-"+token)
	if err := fsys.Rename(source, temporary); err != nil {
		return err
	}
	if err := fsys.Rename(temporary, target); err != nil {
		return errors.Join(err, fsys.Rename(temporary, source))
	}
	return nil
}

func executeVerifiedCopyMove(fsys managedMoveFS, move managedMove, source, target string) error {
	pinned := move.source
	// Open follows a symlink, so the entry is first checked to be a regular
	// file and the opened file then checked to be that same file: a source
	// swapped for a symlink cannot have another file's contents copied in its
	// place (CORE-4770).
	expected, err := fsys.Lstat(source)
	if err != nil {
		return err
	}
	if !expected.Mode().IsRegular() {
		return errManagedPathIdentity
	}
	sourceFile, err := fsys.Open(source)
	if err != nil {
		return err
	}
	defer sourceFile.Close()
	sourceInfo, err := sourceFile.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(expected, sourceInfo) || (pinned != nil && !os.SameFile(pinned, sourceInfo)) {
		return errManagedPathIdentity
	}
	temporary, temporaryPath, err := fsys.CreateTemp(filepath.Dir(target), "."+filepath.Base(target)+".move-*")
	if err != nil {
		return err
	}
	// The copy stays open until the source is removed, and is hashed and
	// identified through that handle: its identity cannot be reused while it
	// is open, so only this copy is published, and the published contents are
	// checked again before the source goes (CORE-4770).
	copied, err := temporary.Stat()
	if err != nil {
		_ = temporary.Close()
		_ = fsys.Remove(temporaryPath)
		return err
	}
	published, handedOff := false, false
	defer func() {
		if !handedOff {
			_ = temporary.Close()
		}
		if !published {
			_ = withdrawManagedTarget(fsys, temporaryPath, copied)
		}
	}()
	if _, err := io.Copy(temporary, sourceFile); err != nil {
		return err
	}
	if err := temporary.Chmod(sourceInfo.Mode().Perm()); err != nil {
		return err
	}
	if err := temporary.Sync(); err != nil {
		return err
	}
	targetSize, targetDigest, err := managedMoveDigest(temporary)
	if err != nil {
		return err
	}
	// The source stays open until it is removed, so the identity its removal
	// is checked against cannot be reused by a replacement meanwhile.
	sourceSize, sourceDigest, err := managedMoveDigest(sourceFile)
	if err != nil {
		return err
	}
	if sourceSize != targetSize || sourceDigest != targetDigest {
		return errors.New("managed mutation copy verification failed")
	}
	if _, err := fsys.Lstat(target); err == nil {
		return errors.New("managed mutation target already exists: " + target)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if current, err := fsys.Lstat(temporaryPath); err != nil {
		return err
	} else if !os.SameFile(current, copied) {
		return errManagedPathIdentity
	}
	if err := fsys.Rename(temporaryPath, target); err != nil {
		return err
	}
	published = true
	if size, digest, err := managedMoveDigest(temporary); err != nil {
		return errors.Join(err, withdrawManagedTarget(fsys, target, copied))
	} else if size != sourceSize || digest != sourceDigest {
		return errors.Join(errors.New("managed mutation copy changed before the source was removed"), withdrawManagedTarget(fsys, target, copied))
	}
	// The published name is checked after the final hash, immediately before
	// the source goes: a file that is not the open copy was swapped in at the
	// temporary name or the target since, so it is left where it is and the
	// source kept.
	if current, err := fsys.Lstat(target); err != nil {
		return err
	} else if !os.SameFile(current, copied) {
		return errManagedPathIdentity
	}
	// Remove the source only while it is still the file that was copied, so a
	// replacement swapped in during the copy is not deleted in its place.
	if err := removeManagedMoveSource(fsys, move, source, sourceInfo); err != nil {
		return errors.Join(err, withdrawManagedTarget(fsys, target, copied))
	}
	// A target replaced in the instant before the source went would leave the
	// media only in the open copy, so it is written back at the source name
	// rather than reported as moved.
	if current, err := fsys.Lstat(target); err != nil || !os.SameFile(current, copied) {
		return errors.Join(errManagedPathIdentity, err, recoverManagedMoveSource(fsys, move, source, temporary, sourceInfo.Mode().Perm()))
	}
	if move.published != nil {
		move.published.info, move.published.file = copied, temporary
		handedOff = true
	}
	return nil
}

func managedMoveDigest(file *os.File) (int64, [sha256.Size]byte, error) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return 0, [sha256.Size]byte{}, err
	}
	hash := sha256.New()
	size, err := io.Copy(hash, file)
	if err != nil {
		return 0, [sha256.Size]byte{}, err
	}
	var digest [sha256.Size]byte
	copy(digest[:], hash.Sum(nil))
	return size, digest, nil
}
