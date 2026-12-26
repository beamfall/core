package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const managedFileTrashDir = ".beamfall-trash"

// convertStagingDirName is the server-owned staging area under the data dir
// (outside every Library root) where the FFmpeg engine writes converted output
// before admission. Keeping the engine's output OUTSIDE any
// Library root until admission completes is what makes invariant 6 hold "by
// construction": the catalog only ever sees a file the store atomically moves
// into the root, never a half-written engine artifact, and a co-tenant process
// cannot read or replace the artifact in the root during the admission window
// (closing the write→admission TOCTOU).
const convertStagingDirName = "convert-staging"

// convertStagingRoot is the server-owned convert-staging directory: a fixed
// child of the data dir, so it is guaranteed outside every Library root.
func convertStagingRoot(dataDir string) string {
	return filepath.Join(dataDir, convertStagingDirName)
}

// prepareConvertStaging creates (idempotently) the server-owned convert-staging
// root mode 0700 and returns its path. The explicit Chmod after
// MkdirAll forces the 0700 posture even when a wider umask or a pre-existing
// looser directory would otherwise leave it group/other-accessible — the
// staging area must be owner-only so no co-tenant process can read or replace a
// converted artifact during the admission window. The directory lives under the
// data dir (s.dataDir), which is outside every Library root.
func (s *Store) prepareConvertStaging() (string, error) {
	if s.dataDir == "" {
		return "", errors.New("convert staging requires a data dir")
	}
	root := convertStagingRoot(s.dataDir)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	if err := os.Chmod(root, 0o700); err != nil {
		return "", err
	}
	return root, nil
}

// errManagedPathIdentity is the fail-closed refusal every root-scoped check in
// the managed-file path returns. An operation ending in it published nothing and
// left the Library root byte-identical to what it found.
var errManagedPathIdentity = errors.New("store: managed path changed identity during the operation")

// openManagedDir opens a directory as an operation root and proves the NAME
// still resolves to the directory the descriptor holds. Every later step in an
// admission, publish, rollback, or cleanup runs through that one descriptor, so
// the directory each step acts on is the same one that was validated — a
// directory renamed, deleted, or replaced between two steps is refused instead
// of silently becoming the target of the second step.
func openManagedDir(dir string) (*os.Root, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	if err := verifyManagedDirUnreplaced(root, dir); err != nil {
		_ = root.Close()
		return nil, err
	}
	return root, nil
}

// verifyManagedDirUnreplaced compares the directory the descriptor references
// against a fresh resolution of its name. os.SameFile is an inode-level identity
// comparison, so a replaced or unlinked root fails here while a root reached
// through a STABLE symlink still passes — both sides resolve to the same inode.
func verifyManagedDirUnreplaced(root *os.Root, name string) error {
	held, err := root.Stat(".")
	if err != nil {
		return err
	}
	current, err := os.Stat(name)
	if err != nil {
		return err
	}
	if !os.SameFile(held, current) {
		return errManagedPathIdentity
	}
	return nil
}

// convertStagingSuffix and importStagingSuffix name managed-file staging
// artifacts inside the shared staging root. Every startup sweep filters on
// these suffixes and never wipes unrelated entries in the directory wholesale.
const (
	convertStagingSuffix = ".convert-tmp"
	importStagingSuffix  = ".import-tmp"
)

// SweepConvertStaging removes convert-job and import staging residue left by
// generations that died before admission (ADR-0174 ownership succession: a
// staged artifact belongs to one lease generation, and after a restart no prior
// generation can still be executing). It runs once at startup, BEFORE job
// workers begin, and removes ONLY entries ending in ".convert-tmp" or
// ".import-tmp". A missing staging root (fresh data dir) is a no-op.
func (s *Store) SweepConvertStaging() (removed int, err error) {
	if s.dataDir == "" {
		return 0, nil
	}
	root := convertStagingRoot(s.dataDir)
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || (!strings.HasSuffix(name, convertStagingSuffix) && !strings.HasSuffix(name, importStagingSuffix)) {
			continue
		}
		if err := os.Remove(filepath.Join(root, name)); err != nil {
			return removed, err
		}
		removed++
	}
	return removed, nil
}

// stagedSource is an open handle on a staging artifact plus a descriptor on the
// staging directory, so the bytes that are copied and the file that is later
// removed are provably the same one.
type stagedSource struct {
	file *os.File
	root *os.Root
	name string
	id   fs.FileInfo
}

// openStagedSource opens a staging artifact as a stable reference. The final
// component must be a regular file, never a symlink: the staging area is
// server-owned, so a link appearing in it is a swap, not a layout choice.
func openStagedSource(stagingPath string) (*stagedSource, error) {
	dir := filepath.Dir(stagingPath)
	name := filepath.Base(stagingPath)
	root, err := openManagedDir(dir)
	if err != nil {
		return nil, err
	}
	entry, err := root.Lstat(name)
	if err != nil {
		_ = root.Close()
		return nil, err
	}
	if !entry.Mode().IsRegular() {
		_ = root.Close()
		return nil, errManagedPathIdentity
	}
	file, err := root.OpenFile(name, os.O_RDONLY, 0)
	if err != nil {
		_ = root.Close()
		return nil, err
	}
	opened, err := file.Stat()
	if err != nil {
		_ = file.Close()
		_ = root.Close()
		return nil, err
	}
	if !os.SameFile(entry, opened) {
		_ = file.Close()
		_ = root.Close()
		return nil, errManagedPathIdentity
	}
	return &stagedSource{file: file, root: root, name: name, id: opened}, nil
}

// fingerprintStagedFile samples and hashes a conversion artifact through the
// same stable reference openStagedSource proves.
func fingerprintStagedFile(ctx context.Context, stagingPath string) (sample, legacy string, err error) {
	staged, err := openStagedSource(stagingPath)
	if err != nil {
		return "", "", err
	}
	defer staged.close()
	hash := sha256.New()
	if _, err := io.Copy(hash, staged.file); err != nil {
		return "", "", err
	}
	sample, err = SampleMediaFileContentAt(ctx, staged.file, staged.id.Size())
	if err != nil {
		return "", "", err
	}
	return sample, "sha256:" + hex.EncodeToString(hash.Sum(nil)), nil
}

// remove deletes the staging artifact through the staging-directory descriptor,
// and only when the name still points at the file that was copied. A cleanup can
// therefore never delete a same-named file that arrived after the copy.
func (s *stagedSource) remove() {
	current, err := s.root.Lstat(s.name)
	if err != nil || !os.SameFile(s.id, current) {
		return
	}
	_ = s.root.Remove(s.name)
}

func (s *stagedSource) close() {
	if s.file != nil {
		_ = s.file.Close()
		s.file = nil
	}
	if s.root != nil {
		_ = s.root.Close()
		s.root = nil
	}
}

// copyIntoRootTemp writes src's bytes into a freshly created, uniquely named
// 0600 temp inside root and returns the temp's member name. O_EXCL is what makes
// the create fail closed: openat refuses any existing entry at the name,
// symlinks included, so the copy can never be redirected through a planted link.
func copyIntoRootTemp(root *os.Root, src *os.File, prefix string) (string, error) {
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return "", err
	}
	name := prefix + hex.EncodeToString(token[:])
	tmp, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(tmp, src); err != nil {
		_ = tmp.Close()
		_ = root.Remove(name)
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = root.Remove(name)
		return "", err
	}
	return name, nil
}

// newConvertStagingPath returns a fresh, unique staging path for one conversion
// under the server-owned 0700 staging root. The FFmpeg engine
// writes here — outside any Library root — and the store admits the result by
// atomically moving it into the Library root. The path carries no container
// extension (the converter reports the real container for naming at admission)
// and a random token so concurrent conversions never collide. The profile token
// is sanitized into the filename purely for operator legibility of staging.
func (s *Store) newConvertStagingPath(profile string) (string, error) {
	root, err := s.prepareConvertStaging()
	if err != nil {
		return "", err
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	name := sanitizeProfile(profile) + "-" + hex.EncodeToString(raw[:]) + convertStagingSuffix
	return filepath.Join(root, name), nil
}

const errImportFromLibrary = ValidationError("import source is already in the destination library")

// refuseImportFromLibrary refuses a source that lies in a root of library,
// whether or not it exists.
func (s *Store) refuseImportFromLibrary(ctx context.Context, libraryID LibraryID, source string, filter LibraryFilter) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	roots, err := s.visibleLibraryRootsLocked(ctx, libraryID, filter)
	if err != nil {
		return err
	}
	inside := func(dir string) bool {
		return slices.ContainsFunc(roots, func(root string) bool { return pathWithinRoot(root, dir) })
	}
	dir := filepath.Dir(source)
	real := dir
	if existing, rest, err := resolveFolder(dir); err == nil {
		real = filepath.Join(existing, rest)
	}
	if inside(real) {
		return errImportFromLibrary
	}
	if !inside(dir) {
		return nil
	}
	// A link leads out of the Library: a hidden folder may hold it.
	tree, err := s.managedTreeLocked(ctx, libraryID, filter)
	if err == nil && tree.unknown(source, nil) {
		err = errImportFromLibrary
	}
	return err
}

// ImportManagedFile stages an out-of-Library source file UNDER a destination
// Library root, turning it into a cataloged managed Media that the existing
// convert primitive (ConvertManagedFile/ResolveManagedMediaFile) accepts (apple
// ADR-0003 §1). The server never operates on an arbitrary disk path: the caller
// passes an opaque SERVER-MINTED import token (RegisterImportSource), which the
// store spends once for the session that minted it and refuses if it never
// vended it, vended it to another session, already spent it or let it expire
// ("unknown import token") — the ADR's server-side token-provenance gate. A
// spent token stays spent even when the import then fails; the caller registers
// the source again. The
// source is opened ONCE O_NOFOLLOW as the stable reference; every byte admitted
// comes from that fd, so a path-level symlink swap after the open is inert.
//
// container/codec/class are the probe-derived metadata the caller supplies
// (exactly as ConvertManagedFile sources them from its converter); class MUST be
// carried so audio/image imports are not silently defaulted to video. No `now`
// param: catalog admission stamps time.Now().UTC() internally.
//
// Symlink policy (ADR-0003 §1, secure default): a source whose FINAL component
// is a symlink is REJECTED. EvalSymlinks canonicalizes INTERMEDIATE components
// only for the out-of-library containment check; the actual open is O_NOFOLLOW
// on the fully-resolved physical path, which fails if that path's final
// component is (or is raced into) a symlink. This is the ADR-faithful
// "reject symlink escape" posture; it can be loosened to "follow unless it
// escapes" later without changing callers.
func (s *Store) ImportManagedFile(ctx context.Context, sessionID SessionID, libraryID LibraryID, importToken, destParentPath, container, codec string, class MediaClass, filter LibraryFilter) (ManagedPath, error) {
	sourcePath, err := s.consumeImportToken(sessionID, importToken)
	if err != nil {
		return ManagedPath{}, err
	}

	// Canonicalize the source's INTERMEDIATE components only, then open the
	// result O_NOFOLLOW (ADR-0003 §1 secure default):
	//   - EvalSymlinks on the PARENT directory resolves every intermediate
	//     symlink, so an intermediate symlink pointing into a Library root can no
	//     longer disguise an in-library source as out-of-library (the
	//     containment check below uses this fully-resolved physical path).
	//   - The FINAL component is rejoined UN-resolved and opened O_RDONLY|
	//     O_NOFOLLOW, so a source whose final component is a symlink is REJECTED
	//     (ELOOP) rather than silently followed — the secure, ADR-faithful
	//     posture. (A future ticket can loosen this to "follow unless it escapes"
	//     by EvalSymlinks-ing the whole path before the containment check.)
	// O_NOFOLLOW also guards against a final-component symlink-swap race between
	// canonicalization and open; the fd that survives is the stable reference.
	abs, err := filepath.Abs(filepath.Clean(sourcePath))
	if err != nil {
		return ManagedPath{}, err
	}
	// Before the source is opened, so that the answer does not tell whether a
	// file the caller may not see is there. The check below is the binding one.
	if err := s.refuseImportFromLibrary(ctx, libraryID, abs, filter); err != nil {
		return ManagedPath{}, err
	}
	parentDir, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		return ManagedPath{}, err
	}
	physical := filepath.Join(parentDir, filepath.Base(abs))
	srcFd, err := os.OpenFile(physical, os.O_RDONLY|oNoFollow, 0) // #nosec G304 -- physical is a managed path resolved under its library root, opened no-follow
	if err != nil {
		return ManagedPath{}, err
	}
	defer srcFd.Close()
	info, err := srcFd.Stat()
	if err != nil {
		return ManagedPath{}, err
	}
	if !info.Mode().IsRegular() {
		return ManagedPath{}, ValidationError("import source is not a regular file")
	}
	// Bind the open fd to the directory entry it came from, read back through a
	// descriptor on the parent. The containment check below reasons about the
	// STRING `physical`, so the import is only sound if the fd and that string
	// name the same file: without this, a source swapped between the open and the
	// check could be admitted under a containment verdict computed for a different
	// file. The parent's identity is proved at the same time, so a parent
	// directory replaced after canonicalization fails closed too.
	if err := verifySourceEntryIdentity(parentDir, filepath.Base(physical), info); err != nil {
		return ManagedPath{}, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return ManagedPath{}, err
	}

	// Reject a source that already lives under THIS library's visible roots: it
	// is already a managed file of the destination library — the caller must
	// rename/move, not import. (A source under a *different* library's root is a
	// legitimate cross-library copy; the destination is still validated to a
	// visible root of libraryID below.)
	roots, err := s.visibleLibraryRootsLocked(ctx, libraryID, filter)
	if err != nil {
		return ManagedPath{}, err
	}
	for _, root := range roots {
		if pathWithinRoot(root, physical) {
			return ManagedPath{}, errImportFromLibrary
		}
	}

	// Resolve the destination parent folder (must exist, be a folder, under a
	// visible root) and compute the in-root target. validateManagedName +
	// validateManagedTarget reject `..` escape and trash internals.
	tree, err := s.managedTreeLocked(ctx, libraryID, filter)
	if err != nil {
		return ManagedPath{}, err
	}
	parent, root, err := s.managedVisibleFolderLocked(ctx, tree, libraryID, destParentPath, filter, "destination path is not a folder")
	if err != nil {
		return ManagedPath{}, err
	}
	base := filepath.Base(physical)
	if err := validateManagedName(base); err != nil {
		return ManagedPath{}, err
	}
	target := filepath.Join(parent.Path, base)
	if err := validateManagedTarget(root, target); err != nil {
		return ManagedPath{}, err
	}
	if _, statErr := os.Lstat(target); statErr == nil {
		return ManagedPath{}, ValidationError("import target already exists")
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return ManagedPath{}, statErr
	}

	// Copy FROM THE OPEN SOURCE FD into the server-owned 0700 staging area
	// (outside every Library root), then admit into the root with a NO-REPLACE,
	// NO-PARTIAL admission. The copy is bound to the fd, so the admitted bytes
	// are exactly those the fstat'd stable reference points at.
	stagingRoot, err := s.prepareConvertStaging()
	if err != nil {
		return ManagedPath{}, err
	}
	stagingPath, err := newImportStagingPath(stagingRoot)
	if err != nil {
		return ManagedPath{}, err
	}
	defer os.Remove(stagingPath)
	fingerprint, legacyFingerprint, err := copyOpenFileToStaging(ctx, srcFd, stagingPath)
	if err != nil {
		return ManagedPath{}, err
	}
	// Reserve the target BEFORE it appears on disk and hold it until the
	// managed catalog admission settles: a scan that finds the file in between
	// is refused (ErrManagedAdmissionInFlight) instead of cataloging it through
	// the ordinary path, which would skip the duplicate refusal below and
	// repoint an existing row (CORE-1089).
	release, err := s.reserveManagedAdmission(target)
	if err != nil {
		return ManagedPath{}, err
	}
	defer release()
	if err := admitStagedFileNoReplace(stagingPath, target); err != nil {
		return ManagedPath{}, err
	}

	if s.managedImportStepHook != nil {
		s.managedImportStepHook("catalog")
	}

	// Catalog the now-on-disk file as managed Media via the existing audited
	// admission — the SAME admission the convert path uses — so
	// ResolveManagedMediaFile/ConvertManagedFile accept it. On failure, undo the
	// on-disk write so no un-cataloged orphan is left — unless another
	// admission has cataloged the file, which the undo must never delete.
	// s.mu is already held (read), so the admission runs the locked form.
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	_, _, err = s.admitManagedMediaFileLocked(ctx, ImportMediaFile{
		LibraryID:          libraryID,
		Path:               target,
		Title:              stem,
		Container:          container,
		Codec:              codec,
		Class:              class,
		ContentFingerprint: fingerprint,
		managedAdmission:   true,
		legacyFingerprint:  legacyFingerprint,
	})
	if err != nil {
		s.removeUncatalogedManagedTargetLocked(ctx, libraryID, target)
		return ManagedPath{}, fmt.Errorf("admit imported file: %w", err)
	}
	return ManagedPath{Path: target, Kind: "file"}, nil
}

// ErrManagedAdmissionInFlight refuses an ordinary (scan) import of a path that
// an ImportManagedFile or ConvertManagedFile has put on disk but not yet
// cataloged. The managed
// admission catalogs the file itself, so the scan skips the path and loses
// nothing; a later scan sees it as an ordinary cataloged file.
var ErrManagedAdmissionInFlight = errors.New("managed import of this path is in flight")

// reserveManagedAdmission marks target as an in-flight managed admission until
// the returned release runs. A second reservation of the same path is refused
// like any other existing target.
func (s *Store) reserveManagedAdmission(target string) (func(), error) {
	s.managedInflightMu.Lock()
	defer s.managedInflightMu.Unlock()
	if s.managedInflight[target] > 0 {
		return nil, ValidationError("import target already exists")
	}
	return s.holdManagedAdmissionLocked(target), nil
}

// holdManagedAdmission marks target as an in-flight managed admission until
// the returned release runs, without refusing a path another admission already
// holds. ConvertManagedFile uses it: its NO-REPLACE admission and succession
// journal already settle a collision with another generation of the same job,
// so the hold only has to keep scans out of the window (CORE-1831).
func (s *Store) holdManagedAdmission(target string) func() {
	s.managedInflightMu.Lock()
	defer s.managedInflightMu.Unlock()
	return s.holdManagedAdmissionLocked(target)
}

// holdManagedAdmissionLocked counts one hold on target. Caller holds
// managedInflightMu.
func (s *Store) holdManagedAdmissionLocked(target string) func() {
	if s.managedInflight == nil {
		s.managedInflight = map[string]int{}
	}
	s.managedInflight[target]++
	return func() {
		s.managedInflightMu.Lock()
		defer s.managedInflightMu.Unlock()
		s.managedInflight[target]--
		if s.managedInflight[target] <= 0 {
			delete(s.managedInflight, target)
		}
	}
}

// refuseManagedAdmissionInFlight returns ErrManagedAdmissionInFlight when path
// is reserved by an in-flight managed admission. A scan can only have read the
// file after its on-disk admission, which the reservation precedes, so a check
// that finds no reservation means the managed catalog write has already
// committed (or the file was never a managed import).
func (s *Store) refuseManagedAdmissionInFlight(path string) error {
	s.managedInflightMu.Lock()
	defer s.managedInflightMu.Unlock()
	if s.managedInflight[path] > 0 {
		return fmt.Errorf("%w: %s", ErrManagedAdmissionInFlight, path)
	}
	return nil
}

// removeUncatalogedManagedTargetLocked undoes a managed import's on-disk
// admission after its catalog admission failed. The file is removed only when
// no live catalog row names the path: a file another admission cataloged is
// never deleted, and when that cannot be proved (the lookup itself fails) the
// file is kept, since an orphan is picked up by the next scan while a deleted
// cataloged file is lost. The lookup ignores cancellation of ctx, which may be
// the very reason the admission failed. Caller holds s.mu (read).
func (s *Store) removeUncatalogedManagedTargetLocked(ctx context.Context, libraryID LibraryID, target string) {
	ctx = context.WithoutCancel(ctx)
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if err != nil {
		slog.Warn("managed import cleanup kept the admitted file", "path", target, "error", err)
		return
	}
	var cataloged int
	err = plane.reader.QueryRowContext(ctx,
		"SELECT 1 FROM media_file WHERE path = ? AND missing_at_ms IS NULL LIMIT 1", target,
	).Scan(&cataloged)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		_ = os.Remove(target)
	case err != nil:
		slog.Warn("managed import cleanup kept the admitted file", "path", target, "error", err)
	default:
		slog.Warn("managed import cleanup kept a file another admission cataloged", "path", target)
	}
}

// verifySourceEntryIdentity proves that name, resolved through a descriptor on
// dir, is a regular file and is the SAME file as the already-open handle the
// caller holds. It is the join between an fd-based read and a string-based
// policy check: the policy verdict is only transferable to the fd's bytes when
// the two are proven to be one file.
func verifySourceEntryIdentity(dir, name string, opened fs.FileInfo) error {
	root, err := openManagedDir(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	entry, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if !entry.Mode().IsRegular() || !os.SameFile(entry, opened) {
		return errManagedPathIdentity
	}
	return nil
}

// newImportStagingPath returns a fresh unique staging path under the server-owned
// 0700 staging root for one import (mirrors newConvertStagingPath, no profile
// token). Concurrent imports never collide on the random suffix.
func newImportStagingPath(stagingRoot string) (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return filepath.Join(stagingRoot, "import-"+hex.EncodeToString(raw[:])+".import-tmp"), nil
}

// copyOpenFileToStaging copies FROM the already-open source fd (the stable
// reference bound by ImportManagedFile) into a fresh 0600 staging file. It NEVER
// reopens the source by path, so the admitted bytes are exactly those the fd
// points at. It hashes the full bytes during the copy for legacy duplicate
// checks, then samples those bytes from the staging descriptor for identity.
//
// The write runs through a descriptor on the staging directory, so the file is
// created inside the directory that was proved rather than wherever the staging
// name resolves at write time.
func copyOpenFileToStaging(ctx context.Context, src *os.File, stagingPath string) (sample, legacy string, err error) {
	dir := filepath.Dir(stagingPath)
	name := filepath.Base(stagingPath)
	root, err := openManagedDir(dir)
	if err != nil {
		return "", "", err
	}
	defer root.Close()
	dst, err := root.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", "", err
	}
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(dst, hash), src)
	if err != nil {
		_ = dst.Close()
		_ = root.Remove(name)
		return "", "", err
	}
	sample, sampleErr := SampleMediaFileContentAt(ctx, dst, size)
	if err := errors.Join(sampleErr, dst.Close()); err != nil {
		_ = root.Remove(name)
		return "", "", err
	}
	return sample, "sha256:" + hex.EncodeToString(hash.Sum(nil)), nil
}

// admitStagedFileNoReplace positions a staged file into the Library root with a
// NO-REPLACE, NO-PARTIAL admission. Every admission path — import AND convert —
// uses it: an existing destination is never overwritten, because under
// ownership succession "its own output" may in fact belong to a
// NEWER lease generation of the same job, and a replace-capable admission would
// let a stale generation clobber the bytes under the successor's already
// cataloged file. os.Link is the commit primitive: atomic, and it fails with
// EEXIST when dst already exists.
//
// Fast path: when staging and the Library root share a filesystem, the staged
// inode is linked DIRECTLY at dst (hard links span directories within one
// filesystem), then the destination directory identity is re-proved and the
// landed name is required to BE the staged inode — the same proof the old
// rename admission carried. No byte copy happens in this common case. When the
// link crosses filesystems (EXDEV or an equivalent link refusal), it falls back
// to copying staging into a SIBLING TEMP of dst (so a fully-written file exists
// beside dst before any name is exposed in the root) and finalizing with
// os.Link inside the proven directory descriptor. On any failure the temp is
// removed (deferred unless committed), so no orphan partial is ever left and an
// existing dst is never touched.
//
// Copy, link, and cleanup all run through ONE descriptor on dst's directory, and
// the directory identity is re-proved immediately before the link — the only step
// that exposes a new name in the Library root. A destination directory replaced
// mid-admission is refused rather than becoming the place the file lands.
func admitStagedFileNoReplace(stagingPath, dst string) error {
	source, err := openStagedSource(stagingPath)
	if err != nil {
		return err
	}
	defer source.close()
	dstDir := filepath.Dir(dst)
	root, err := openManagedDir(dstDir)
	if err != nil {
		return err
	}
	defer root.Close()
	// Same-filesystem fast path: link the staged inode at dst without copying.
	// A cross-directory link cannot be expressed through os.Root (two roots), so
	// it is made safe the way the rename admission was: the staging entry is
	// already bound to an inode above, and after the link the destination member
	// is required to BE that inode, read back through the destination
	// descriptor. EEXIST is the no-replace refusal and is returned as-is.
	if linkErr := os.Link(stagingPath, dst); linkErr == nil {
		if err := verifyManagedDirUnreplaced(root, dstDir); err != nil {
			return err
		}
		landed, err := root.Lstat(filepath.Base(dst))
		if err != nil {
			return err
		}
		if !os.SameFile(source.id, landed) {
			return errManagedPathIdentity
		}
		source.remove()
		return nil
	} else if !errors.Is(linkErr, syscall.EXDEV) {
		// Includes EEXIST — the no-replace refusal — returned as-is.
		return linkErr
	}
	tmpName, err := copyIntoRootTemp(root, source.file, "."+filepath.Base(dst)+".import-")
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = root.Remove(tmpName)
		}
	}()
	if err := verifyManagedDirUnreplaced(root, dstDir); err != nil {
		return err
	}
	if err := root.Link(tmpName, filepath.Base(dst)); err != nil {
		return err
	}
	committed = true
	_ = root.Remove(tmpName)
	source.remove()
	return nil
}

// ManagedPath is the result shape for a Library-root-scoped folder/file
// mutation. Kind is "folder" or "file".
type ManagedPath struct {
	Path string
	Kind string
}

// ManagedPathRename is one managed file rename request.
type ManagedPathRename struct {
	Path string
	Name string
}

// ManagedTrash is one recoverable managed folder/file delete.
type ManagedTrash struct {
	TrashID      string
	OriginalPath string
	TrashPath    string
	Kind         string
}

// errManagedTrashEntryNotFound answers for an entry that is not there, and for
// one the caller cannot see.
const errManagedTrashEntryNotFound = ValidationError("managed trash entry not found")

type managedTrashCompanion struct {
	OriginalPath string `json:"originalPath"`
	TrashName    string `json:"trashName"`
}

type managedTrashManifest struct {
	ID           string                  `json:"id"`
	OriginalPath string                  `json:"originalPath"`
	TrashPath    string                  `json:"trashPath"`
	Kind         string                  `json:"kind"`
	DeletedAt    time.Time               `json:"deletedAt"`
	Companions   []managedTrashCompanion `json:"companions,omitempty"`
}

// CreateManagedFolder creates one folder beneath an existing Library root.
func (s *Store) CreateManagedFolder(ctx context.Context, libraryID LibraryID, parentPath, name string, filter LibraryFilter) (ManagedPath, error) {
	if err := validateManagedName(name); err != nil {
		return ManagedPath{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return ManagedPath{}, err
	}
	_, live, release, err := s.beginManagedLibraryWrite(ctx, libraryID, filter)
	if err != nil {
		return ManagedPath{}, err
	}
	defer release()
	tree, err := s.managedTreeLocked(ctx, libraryID, writePolicies(filter, live)...)
	if err != nil {
		return ManagedPath{}, err
	}
	parent, root, err := s.managedVisibleFolderLocked(ctx, tree, libraryID, parentPath, live, "parent path is not a folder")
	if err != nil {
		return ManagedPath{}, err
	}
	target := filepath.Join(parent.Path, name)
	if err := validateManagedTarget(root, target); err != nil {
		return ManagedPath{}, err
	}
	if _, err := os.Lstat(target); err == nil {
		return ManagedPath{}, ValidationError("target already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return ManagedPath{}, err
	}
	if err := s.checkLibraryWriteDeadline(live); err != nil {
		return ManagedPath{}, err
	}
	if err := os.Mkdir(target, 0o755); err != nil {
		return ManagedPath{}, err
	}
	return ManagedPath{Path: target, Kind: "folder"}, nil
}

// RenameManagedPath renames one folder/file in place under a visible Library root.
func (s *Store) RenameManagedPath(ctx context.Context, libraryID LibraryID, path, name string, filter LibraryFilter) (ManagedPath, error) {
	if err := validateManagedName(name); err != nil {
		return ManagedPath{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return ManagedPath{}, err
	}
	tx, live, release, err := s.beginManagedLibraryWrite(ctx, libraryID, filter)
	if err != nil {
		return ManagedPath{}, err
	}
	defer release()
	tree, err := s.managedTreeLocked(ctx, libraryID, writePolicies(filter, live)...)
	if err != nil {
		return ManagedPath{}, err
	}
	source, root, err := s.managedVisiblePathLocked(ctx, tree, libraryID, path, live)
	if err != nil {
		return ManagedPath{}, err
	}
	if source.Path == root {
		return ManagedPath{}, ValidationError("library root cannot be renamed")
	}
	hidden, err := s.hiddenMediaLocked(ctx, tx, libraryID, writePolicies(filter, live))
	if err != nil {
		return ManagedPath{}, err
	}
	if err := hidden.refuse(ctx, source.Path); err != nil {
		return ManagedPath{}, err
	}
	target := filepath.Join(filepath.Dir(source.Path), name)
	return s.renameManagedPathLocked(ctx, tx, live, hidden, libraryID, source, root, target)
}

// BatchRenameManagedPaths renames cataloged managed files as one journaled undo
// unit. Empty folders and uncataloged files are left to RenameManagedPath: the
// existing batch journal is keyed by Media, so only Media-backed file moves can
// be reversed by UndoBatch without a new schema arm.
func (s *Store) BatchRenameManagedPaths(ctx context.Context, libraryID LibraryID, renames []ManagedPathRename, filter LibraryFilter, now time.Time) (BulkOpBatch, error) {
	if len(renames) == 0 {
		return BulkOpBatch{}, ValidationError("at least one rename is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return BulkOpBatch{}, err
	}
	for _, rename := range renames {
		if err := validateManagedName(rename.Name); err != nil {
			return BulkOpBatch{}, err
		}
	}
	tx, live, release, err := s.beginManagedLibraryWrite(ctx, libraryID, filter)
	if err != nil {
		return BulkOpBatch{}, err
	}
	defer release()
	places, err := s.newLibraryPlaces(ctx, tx)
	if err != nil {
		return BulkOpBatch{}, err
	}
	hidden, err := s.hiddenLibraryMedia(ctx, tx, places, libraryID, writePolicies(filter, live)...)
	if err != nil {
		return BulkOpBatch{}, err
	}
	tree, err := s.managedTreeLocked(ctx, libraryID, writePolicies(filter, live)...)
	if err != nil {
		return BulkOpBatch{}, err
	}
	plan := make([]organizeMove, 0, len(renames))
	for _, rename := range renames {
		source, root, err := s.managedVisiblePathLocked(ctx, tree, libraryID, rename.Path, live)
		if err != nil {
			return BulkOpBatch{}, err
		}
		if source.Path == root {
			return BulkOpBatch{}, ValidationError("library root cannot be renamed")
		}
		if err := hidden.refuse(ctx, source.Path); err != nil {
			return BulkOpBatch{}, err
		}
		if source.Kind != "file" {
			return BulkOpBatch{}, ValidationError("batch rename only supports media files")
		}
		target := filepath.Join(filepath.Dir(source.Path), rename.Name)
		if err := validateManagedTarget(root, target); err != nil {
			return BulkOpBatch{}, err
		}
		if source.Path == target {
			continue
		}
		own, _, err := places.checkAction(libraryID, libraryID, FilePlanAction{
			Op: "rename", SourcePath: source.Path, TargetPath: target, destRoot: root,
		})
		if err != nil {
			return BulkOpBatch{}, err
		}
		own, mediaID, title, err := s.catalogedAs(ctx, places, own)
		if err != nil {
			return BulkOpBatch{}, err
		}
		if mediaID == "" {
			return BulkOpBatch{}, ValidationError("managed path is not cataloged media")
		}
		source.Path, root = own.path, own.spelled
		target = filepath.Join(filepath.Dir(source.Path), rename.Name)
		unit, err := s.resolveFileUnitLocked(ctx, tx, libraryID, source.Path, nil, nil)
		if err != nil {
			return BulkOpBatch{}, err
		}
		if err := hidden.leaveShared(ctx, &unit); err != nil {
			return BulkOpBatch{}, err
		}
		companions, err := s.planCompanionMoves(unit, target, root)
		if err != nil {
			return BulkOpBatch{}, err
		}
		plan = append(plan, organizeMove{
			mediaID:    mediaID,
			title:      title,
			oldPath:    source.Path,
			newPath:    target,
			companions: companions,
		})
	}
	if len(plan) == 0 {
		return BulkOpBatch{ID: "", Kind: opKindMove, Affected: 0}, nil
	}
	plan, err = s.prepareFileMoves(plan)
	if err != nil {
		return BulkOpBatch{}, err
	}

	batchID, err := newBatchID()
	if err != nil {
		return BulkOpBatch{}, err
	}
	if err := insertBatchTx(ctx, tx, batchID, opKindMove, now); err != nil {
		return BulkOpBatch{}, err
	}
	moved, err := applyFileMovesTx(ctx, tx, batchID, plan, now)
	if err != nil {
		return BulkOpBatch{}, err
	}
	if err := s.commitLibraryWrite(tx, live); err != nil {
		return BulkOpBatch{}, compensateFileMoves(err, plan[:moved])
	}
	for _, item := range plan[:moved] {
		if eventErr := s.appendMediaEventLocked(ctx, MediaEventUpdated, item.mediaID, nil, now); eventErr != nil {
			slog.Warn("media outbox event append failed", "kind", MediaEventUpdated, "media", item.mediaID, "error", eventErr)
		}
	}
	return BulkOpBatch{ID: batchID, Kind: opKindMove, Affected: moved}, nil
}

// MoveManagedPath moves one folder/file to an existing destination folder under
// the same visible Library root.
func (s *Store) MoveManagedPath(ctx context.Context, libraryID LibraryID, path, destinationParentPath string, filter LibraryFilter) (ManagedPath, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return ManagedPath{}, err
	}
	tx, live, release, err := s.beginManagedLibraryWrite(ctx, libraryID, filter)
	if err != nil {
		return ManagedPath{}, err
	}
	defer release()
	tree, err := s.managedTreeLocked(ctx, libraryID, writePolicies(filter, live)...)
	if err != nil {
		return ManagedPath{}, err
	}
	source, root, err := s.managedVisiblePathLocked(ctx, tree, libraryID, path, live)
	if err != nil {
		return ManagedPath{}, err
	}
	if source.Path == root {
		return ManagedPath{}, ValidationError("library root cannot be moved")
	}
	hidden, err := s.hiddenMediaLocked(ctx, tx, libraryID, writePolicies(filter, live))
	if err != nil {
		return ManagedPath{}, err
	}
	if err := hidden.refuse(ctx, source.Path); err != nil {
		return ManagedPath{}, err
	}
	parent, parentRoot, err := s.managedVisibleFolderLocked(ctx, tree, libraryID, destinationParentPath, live, "destination path is not a folder")
	if err != nil {
		return ManagedPath{}, err
	}
	if parentRoot != root {
		return ManagedPath{}, ValidationError("destination must be under the same library root")
	}
	if source.Kind == "folder" && pathWithinRoot(source.Path, parent.Path) {
		return ManagedPath{}, ValidationError("folder cannot be moved into itself")
	}
	target := filepath.Join(parent.Path, filepath.Base(source.Path))
	return s.renameManagedPathLocked(ctx, tx, live, hidden, libraryID, source, root, target)
}

// trashedMove is one file or folder moved into the trash.
type trashedMove struct {
	move     managedMove
	from, to string
}

// undoTrashing returns what a failed delete moved into trashDir. The folder and
// its manifest go only once nothing is left to recover from them.
func undoTrashing(trashDir string, moved []trashedMove, cause error) error {
	var left error
	for _, m := range slices.Backward(moved) {
		left = errors.Join(left, executeManagedMove(m.move, m.to, m.from))
	}
	if left != nil {
		return errors.Join(cause, fmt.Errorf("some files are still in the trash: %w", left))
	}
	_ = os.RemoveAll(trashDir)
	return cause
}

// DeleteManagedPath moves one folder/file into the Library-root-local managed
// trash and marks matching media_file records missing. RestoreManagedPath is the
// named recovery path.
func (s *Store) DeleteManagedPath(ctx context.Context, libraryID LibraryID, path string, filter LibraryFilter, now time.Time) (ManagedTrash, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return ManagedTrash{}, err
	}
	tx, live, release, err := s.beginManagedLibraryWrite(ctx, libraryID, filter)
	if err != nil {
		return ManagedTrash{}, err
	}
	defer release()
	tree, err := s.managedTreeLocked(ctx, libraryID, writePolicies(filter, live)...)
	if err != nil {
		return ManagedTrash{}, err
	}
	source, root, err := s.managedVisiblePathLocked(ctx, tree, libraryID, path, live)
	if err != nil {
		return ManagedTrash{}, err
	}
	if source.Path == root {
		return ManagedTrash{}, ValidationError("library root cannot be deleted")
	}
	// Restore brings back only a regular file or folder, so anything else (a
	// FIFO, socket or device) is refused here rather than trashed beyond
	// recovery: destruction stays recoverable (CORE-4770).
	if info, err := os.Lstat(source.Path); err != nil {
		return ManagedTrash{}, err
	} else if !info.Mode().IsRegular() && !info.IsDir() {
		return ManagedTrash{}, ValidationError("only files and folders can be deleted")
	}
	if err := s.refuseHiddenMediaLocked(ctx, tx, libraryID, writePolicies(filter, live), source.Path); err != nil {
		return ManagedTrash{}, err
	}
	if err := s.checkManagedAction(ctx, tx, libraryID, libraryID, FilePlanAction{Op: "trash", SourcePath: source.Path}); err != nil {
		return ManagedTrash{}, err
	}
	aliases, err := s.managedRootAliasesLocked(ctx, libraryID, root)
	if err != nil {
		return ManagedTrash{}, err
	}
	trashID, err := newManagedTrashID()
	if err != nil {
		return ManagedTrash{}, err
	}
	trashRoot := managedTrashRoot(root)
	trashDir := filepath.Join(trashRoot, trashID)
	trashPath := filepath.Join(trashDir, managedTrashEntryName)
	move, err := s.prepareManagedMove(source.Path, trashPath)
	if err != nil {
		return ManagedTrash{}, err
	}
	type trashedCompanionMove struct {
		originalPath string
		trashPath    string
		trashName    string
		move         managedMove
	}
	var companionMoves []trashedCompanionMove
	if source.Kind == "file" {
		folders := s.newUnitFolders(tx, libraryID, nil, nil, false)
		unit, unitErr := folders.resolve(ctx, source.Path)
		if unitErr != nil {
			return ManagedTrash{}, unitErr
		}
		needed, neededErr := folders.neededBy(ctx, []string{source.Path})
		if neededErr != nil {
			return ManagedTrash{}, neededErr
		}
		for i, c := range unit.Companions {
			if needed[c.Path] {
				continue // Another file still uses it.
			}
			trashName := fmt.Sprintf("%03d-%s", i, filepath.Base(c.Path))
			cTrashPath := filepath.Join(trashDir, managedTrashCompanionsName, trashName)
			cMove, prepErr := s.prepareManagedMove(c.Path, cTrashPath)
			if prepErr != nil {
				return ManagedTrash{}, prepErr
			}
			companionMoves = append(companionMoves, trashedCompanionMove{
				originalPath: c.Path,
				trashPath:    cTrashPath,
				trashName:    trashName,
				move:         cMove,
			})
		}
	}
	if err := s.checkLibraryWriteDeadline(live); err != nil {
		return ManagedTrash{}, err
	}
	// Restore and the sweep refuse trash reached through a symlink, so an entry
	// created under one could never be recovered or reclaimed (CORE-4770).
	if err := refuseManagedTrashAncestorSymlinks(trashRoot); err != nil {
		return ManagedTrash{}, err
	}
	if err := os.MkdirAll(trashDir, 0o700); err != nil {
		return ManagedTrash{}, err
	}
	if len(companionMoves) > 0 {
		if err := os.MkdirAll(filepath.Join(trashDir, managedTrashCompanionsName), 0o700); err != nil {
			_ = os.RemoveAll(trashDir)
			return ManagedTrash{}, err
		}
	}
	var moved []trashedMove
	unwind := func(cause error) error { return undoTrashing(trashDir, moved, cause) }
	// Record the manifest BEFORE the rename commits the move (hard invariant 6).
	// writeManagedTrashManifest fsyncs the manifest and its directory, so the
	// record is durable before the rename is even issued and a crash can only land
	// on a recoverable state: either the entry is still at its original path (the
	// manifest is a dangling record — restore refuses it non-destructively and the
	// sweep reclaims it once expired), or it is in the trash WITH the manifest that
	// makes it restorable. The reverse order left a window in which a renamed entry
	// had no manifest at all: invisible to both RestoreManagedPath and the sweep,
	// i.e. an unrecoverable orphan.
	manifestCompanions := make([]managedTrashCompanion, len(companionMoves))
	for i, cm := range companionMoves {
		manifestCompanions[i] = managedTrashCompanion{
			OriginalPath: cm.originalPath,
			TrashName:    cm.trashName,
		}
	}
	manifest := managedTrashManifest{
		ID:           trashID,
		OriginalPath: source.Path,
		TrashPath:    trashPath,
		Kind:         source.Kind,
		DeletedAt:    now.UTC(),
		Companions:   manifestCompanions,
	}
	if err := writeManagedTrashManifest(trashDir, manifest); err != nil {
		return ManagedTrash{}, unwind(err)
	}
	if err := executeManagedMove(move, source.Path, trashPath); err != nil {
		return ManagedTrash{}, unwind(err)
	}
	moved = append(moved, trashedMove{move: move, from: source.Path, to: trashPath})
	for _, cm := range companionMoves {
		if err := executeManagedMove(cm.move, cm.originalPath, cm.trashPath); err != nil {
			return ManagedTrash{}, unwind(err)
		}
		moved = append(moved, trashedMove{move: cm.move, from: cm.originalPath, to: cm.trashPath})
	}
	foldCase := s.managedPathFoldsCase(source.Path)
	trashed, err := managedMediaIDsTx(ctx, tx, aliases.spellings(source.Path), source.Kind, foldCase)
	if err != nil {
		return ManagedTrash{}, unwind(err)
	}
	for _, path := range aliases.spellings(source.Path) {
		if err := markManagedMediaMissingTx(ctx, tx, path, source.Kind, foldCase, now); err != nil {
			return ManagedTrash{}, unwind(err)
		}
	}
	if err := s.commitLibraryWrite(tx, live); err != nil {
		return ManagedTrash{}, unwind(err)
	}
	s.announceUpdatedLocked(ctx, trashed, now)
	return ManagedTrash{TrashID: trashID, OriginalPath: source.Path, TrashPath: trashPath, Kind: source.Kind}, nil
}

// SweepManagedFileTrash purges on-disk managed-file trash entries whose
// retention window has expired, mirroring the catalog purge (PurgeTrashedBefore)
// for the .beamfall-trash/managed-fileops/ directories DeleteManagedPath writes.
// An entry is purged only when its manifest DeletedAt + TrashRetention is at or
// before now — an in-window (not-yet-expired) entry is never touched, preserving
// the trash-enabled recoverable-by-default semantics (hard invariant 6). With
// trash disabled the sweep refuses with ErrTrashDisabledConfirmationRequired,
// skipped is true, and the shared trash-disabled skip counter increments once
// for the sweep. The irreversible purge is audited once with the
// affected count via the existing ActivityTrashPurge mutation path. Unreadable
// or malformed manifests are left in place: a purge must never destroy an entry
// it cannot prove is expired.
func (s *Store) SweepManagedFileTrash(ctx context.Context, now time.Time) (purged int, skipped bool, err error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return 0, false, err
	}
	if s.trashDisabled {
		s.trashDisabledSweepSkips.Add(1)
		return 0, true, ErrTrashDisabledConfirmationRequired
	}
	now = now.UTC()
	roots, err := s.allLibraryRootsLocked(ctx)
	if err != nil {
		return 0, false, err
	}
	for _, root := range roots {
		removed, err := purgeExpiredManagedTrash(managedTrashRoot(root), now)
		if err != nil {
			return purged, false, err
		}
		purged += removed
	}
	if purged > 0 {
		if err := appendActivitySQL(ctx, s.eventsW, ActivityEntry{
			OccurredAt: now,
			Action:     ActivityTrashPurge,
			TargetType: "managed_file_trash",
			TargetID:   strconv.Itoa(purged),
		}); err != nil {
			return purged, false, err
		}
	}
	return purged, false, nil
}

// allLibraryRootsLocked returns the canonicalized existing roots of every
// non-trashed Library, skipping configured roots that no longer exist on disk.
func (s *Store) allLibraryRootsLocked(ctx context.Context) ([]string, error) {
	libraries, err := loadLibraries(ctx, s.catalogR)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(libraries))
	for _, library := range libraries {
		configured, err := libraryRootsSQL(ctx, s.catalogR, library.ID)
		if err != nil {
			return nil, err
		}
		for _, raw := range configured {
			root, err := canonicalExistingPath(raw)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				return nil, err
			}
			out = append(out, root)
		}
	}
	return out, nil
}

// purgeExpiredManagedTrash removes every managed-trash entry directory under
// trashRoot whose manifest DeletedAt + TrashRetention is at or before now, and
// returns the count removed. An in-window entry is skipped (its window has not
// expired), and an entry with an unreadable/malformed manifest is left in place
// so the purge never destroys what it cannot prove is expired.
//
// The enumeration and every removal run through ONE descriptor on the trash
// root, and each candidate must still be a real DIRECTORY (never a symlink) at
// removal time. A recursive delete is the most destructive step in this file, so
// it is the one that must never follow a name: a trash entry replaced by a link
// to a Library folder between the listing and the purge would otherwise delete
// live media.
func purgeExpiredManagedTrash(trashRoot string, now time.Time) (int, error) {
	// openManagedDir accepts a directory reached through a stable symlink; the
	// trash Core creates is never one, so a linked trash directory would point
	// the sweep's removals at another folder. It is skipped, not an error, so
	// one Library root cannot stop the sweep of every other (CORE-4770).
	if err := refuseManagedTrashAncestorSymlinks(trashRoot); errors.Is(err, errManagedPathIdentity) {
		return 0, nil
	} else if err != nil {
		return 0, err
	}
	if managedTrashSweepBeforeOpen != nil {
		managedTrashSweepBeforeOpen()
	}
	root, err := openManagedDir(trashRoot)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	defer root.Close()
	// The open follows a symlink swapped in after the check above, so the
	// names are checked again and the opened directory must be the one the
	// trash path now names: a handle on any other folder is skipped
	// (CORE-4770).
	if same, err := managedTrashRootStillNamed(root, trashRoot); err != nil || !same {
		return 0, err
	}
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	purged := 0
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		removed, err := purgeExpiredManagedTrashEntry(root, entry.Name(), now)
		if err != nil {
			return purged, err
		}
		if removed {
			purged++
		}
	}
	return purged, nil
}

// purgeExpiredManagedTrashEntry removes the trash entry directory name under
// trashRoot if its manifest says it has expired. The directory whose manifest
// was read is held open until the removal, and removed only while the name
// still reaches it, so a directory swapped in after the expiry was read is not
// deleted on another entry's expiry (CORE-4770). An unreadable entry is
// skipped, not an error.
func purgeExpiredManagedTrashEntry(trashRoot *os.Root, name string, now time.Time) (bool, error) {
	dir, err := trashRoot.OpenRoot(name)
	if err != nil {
		return false, nil
	}
	defer dir.Close()
	dirInfo, err := dir.Stat(".")
	if err != nil {
		return false, nil
	}
	deletedAt, err := readManagedTrashExpiry(dir, name)
	if err != nil || deletedAt.Add(TrashRetention).After(now) {
		return false, nil
	}
	if managedTrashSweepBeforeRemove != nil {
		managedTrashSweepBeforeRemove(name)
	}
	current, err := trashRoot.Lstat(name)
	if err != nil || !current.IsDir() || !os.SameFile(current, dirInfo) {
		return false, nil
	}
	if err := trashRoot.RemoveAll(name); err != nil {
		return false, err
	}
	return true, nil
}

// managedTrashSweepBeforeRemove, when set by a test, runs after the sweep has
// read an entry's expiry and before it removes the entry.
var managedTrashSweepBeforeRemove func(name string)

// RestoreManagedPath restores a prior DeleteManagedPath result by trash id.
func (s *Store) RestoreManagedPath(ctx context.Context, libraryID LibraryID, trashID string, filter LibraryFilter, now time.Time) (ManagedPath, error) {
	if err := validateManagedTrashID(trashID); err != nil {
		return ManagedPath{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return ManagedPath{}, err
	}
	tx, live, release, err := s.beginManagedLibraryWrite(ctx, libraryID, filter)
	if err != nil {
		return ManagedPath{}, err
	}
	defer release()
	roots, err := s.visibleLibraryRootsLocked(ctx, libraryID, live)
	if err != nil {
		return ManagedPath{}, err
	}
	var manifest managedTrashManifest
	var pinned pinnedManagedTrashEntry
	var trashDir string
	var root string
	// A root whose trash is unsafe or holds a forged record is skipped, so it
	// cannot block restoring a real entry from another root; the refusal is
	// returned only when no root has the entry.
	var refused error
	// Each candidate root is opened before its trash is validated, and the
	// handle is kept for the move, so replacing the root folder itself during
	// restore cannot redirect the move (CORE-4770).
	var libraryRoot *os.Root
	defer func() {
		if libraryRoot != nil {
			_ = libraryRoot.Close()
		}
		pinned.close()
	}()
	for _, candidateRoot := range roots {
		candidateDir := filepath.Join(managedTrashRoot(candidateRoot), trashID)
		candidateHandle, err := os.OpenRoot(candidateRoot)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return ManagedPath{}, err
		}
		candidate, err := openManagedTrashEntry(candidateDir)
		if err == nil {
			if err = sameManagedRoot(candidateHandle, candidateRoot); err != nil {
				candidate.close()
			}
		}
		if err == nil {
			pinned = candidate
			manifest = candidate.manifest
			trashDir = candidateDir
			root = candidateRoot
			libraryRoot = candidateHandle
			break
		}
		_ = candidateHandle.Close()
		var validation ValidationError
		switch {
		case errors.Is(err, os.ErrNotExist):
		case errors.Is(err, errManagedPathIdentity) || errors.As(err, &validation) || errors.Is(err, fs.ErrPermission):
			if refused == nil {
				refused = err
			}
		default:
			return ManagedPath{}, err
		}
	}
	if manifest.ID == "" {
		if refused != nil {
			return ManagedPath{}, refused
		}
		return ManagedPath{}, errManagedTrashEntryNotFound
	}
	if !pathWithinRoot(root, manifest.OriginalPath) || isManagedTrashInternal(root, manifest.OriginalPath) {
		return ManagedPath{}, ValidationError("restore target escapes the library root")
	}
	hidden, err := s.hiddenMediaLocked(ctx, tx, libraryID, writePolicies(filter, live))
	if err != nil {
		return ManagedPath{}, err
	}
	if err := hidden.refuseReturn(ctx, manifest.OriginalPath); errors.Is(err, errPlaneMediaNotFound) {
		return ManagedPath{}, errManagedTrashEntryNotFound
	} else if err != nil {
		return ManagedPath{}, err
	}
	places, err := s.newLibraryPlaces(ctx, tx)
	if err != nil {
		return ManagedPath{}, err
	}
	own, err := places.owner(libraryID, manifest.OriginalPath)
	if err != nil {
		return ManagedPath{}, err
	}
	if err := places.available(own); err != nil {
		return ManagedPath{}, err
	}
	aliases, err := s.managedRootAliasesLocked(ctx, libraryID, root)
	if err != nil {
		return ManagedPath{}, err
	}
	if _, err := os.Lstat(manifest.OriginalPath); err == nil {
		return ManagedPath{}, ValidationError("restore target already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return ManagedPath{}, err
	}
	if pinned.entry == nil {
		return ManagedPath{}, &fs.PathError{Op: "restore", Path: manifest.TrashPath, Err: fs.ErrNotExist}
	}
	move, err := s.prepareManagedMove(manifest.TrashPath, manifest.OriginalPath)
	if err != nil {
		return ManagedPath{}, err
	}
	// A rollback moves the restored file back, so the forward move is bound to
	// the validated entry and the rollback, below, to what the move published.
	rollbackMove := move
	var copied managedPublished
	defer func() {
		if copied.file != nil {
			_ = copied.file.Close()
		}
	}()
	move.source = pinned.entry
	move.sourceDir = pinned.dir
	move.sourceName = managedTrashEntryName
	move.published = &copied
	// The move, its rollback and the trash cleanup act through the pinned
	// handle on the Library root with root-relative names, not on the absolute
	// paths checked above. A trash entry, trash directory or target parent
	// swapped for a symlink after validation therefore cannot pull a file in
	// from, or push one out to, anywhere outside the Library root (CORE-4770).
	trashRel, err := managedRootRelative(root, manifest.TrashPath)
	if err != nil {
		return ManagedPath{}, err
	}
	originalRel, err := managedRootRelative(root, manifest.OriginalPath)
	if err != nil {
		return ManagedPath{}, err
	}
	trashDirRel, err := managedRootRelative(root, trashDir)
	if err != nil {
		return ManagedPath{}, err
	}
	if err := s.checkLibraryWriteDeadline(live); err != nil {
		return ManagedPath{}, err
	}
	if managedRestoreBeforeMove != nil {
		managedRestoreBeforeMove()
	}
	// The handle keeps names inside the Library root but follows symlinks
	// within it, so a trash directory swapped for a link to another Library
	// folder would hand the move that folder's entry. Refuse unless the names
	// still reach the validated directory and entry (CORE-4770).
	if err := pinnedTrashEntryUnchanged(libraryRoot, trashDirRel, trashRel, pinned); err != nil {
		return ManagedPath{}, err
	}
	//nolint:gosec // G301: a restored parent is an ordinary Library folder, so it keeps the traversable mode it had before deletion.
	if err := libraryRoot.MkdirAll(filepath.Dir(originalRel), 0o755); err != nil {
		return ManagedPath{}, err
	}
	if err := executeManagedMoveInRoot(move, libraryRoot, trashRel, originalRel); err != nil {
		return ManagedPath{}, err
	}
	// A rename or hard link keeps the validated entry's inode; a verified copy
	// published a new file whose open handle it handed back. Either way that
	// identity, not the path, is what was restored and what a rollback may
	// move back.
	restored := pinned.entry
	if move.strategy == managedMoveVerifiedCopy {
		restored = copied.info
	}
	if managedRestoreAfterMove != nil {
		managedRestoreAfterMove()
	}
	rollbackMove.source = restored
	rollback := func(cause error) error {
		// The rollback puts the entry back only into the validated entry
		// directory: one swapped for a link to another trash entry would hand
		// the media to that entry's expiry (CORE-4770).
		if err := pinnedTrashDirUnchanged(libraryRoot, trashDirRel, trashRel, pinned); err != nil {
			return errors.Join(cause, fmt.Errorf("restore rollback refused, the trash entry directory changed; the entry remains at %q in the Library root: %w", originalRel, err))
		}
		return rollbackManagedRestore(rollbackMove, libraryRoot, originalRel, trashRel, cause)
	}
	// Validation refused a symlinked or otherwise irregular entry (a Windows
	// junction reports ModeIrregular, not ModeSymlink), but one swapped in
	// afterwards would be moved as the link itself; put it back rather than
	// publish it.
	if info, err := libraryRoot.Lstat(originalRel); err != nil {
		return ManagedPath{}, rollback(err)
	} else if !info.Mode().IsRegular() && !info.IsDir() {
		return ManagedPath{}, rollback(errManagedPathIdentity)
	} else if restored == nil || !os.SameFile(info, restored) {
		// Anything else at the target was not what the move published,
		// whatever path the move took; the rollback refuses to move it.
		return ManagedPath{}, rollback(errManagedPathIdentity)
	}
	// The handle keeps the move inside the Library root but still follows a
	// symlink within it, so a target parent swapped for one could have put the
	// entry somewhere else, even back inside its own trash directory, where the
	// cleanup below would remove it. Refuse unless every parent is a real
	// directory (CORE-4770).
	if err := managedParentsAreDirectories(libraryRoot, originalRel); err != nil {
		return ManagedPath{}, rollback(err)
	}
	// The move went through the pinned handle; if the Library root was renamed
	// or replaced meanwhile, the catalog would record media at a path that no
	// longer holds it, so refuse before committing (CORE-4770).
	if err := sameManagedRoot(libraryRoot, root); err != nil {
		return ManagedPath{}, rollback(err)
	}
	type restoredCompanion struct {
		trashRel string
		origRel  string
		move     managedMove
	}
	var restoredCompanions []restoredCompanion
	rollbackAll := func(cause error) error {
		for j := len(restoredCompanions) - 1; j >= 0; j-- {
			rc := restoredCompanions[j]
			_ = executeManagedMoveInRoot(rc.move, libraryRoot, rc.origRel, rc.trashRel)
		}
		return rollback(cause)
	}
	for _, c := range manifest.Companions {
		if !pathWithinRoot(root, c.OriginalPath) || isManagedTrashInternal(root, c.OriginalPath) {
			return ManagedPath{}, rollbackAll(ValidationError("companion restore target escapes the library root"))
		}
		cOrigRel, relErr := managedRootRelative(root, c.OriginalPath)
		if relErr != nil {
			return ManagedPath{}, rollbackAll(relErr)
		}
		cTrashRel := filepath.Join(trashDirRel, managedTrashCompanionsName, c.TrashName)
		if _, statErr := libraryRoot.Lstat(cTrashRel); errors.Is(statErr, os.ErrNotExist) {
			continue
		} else if statErr != nil {
			return ManagedPath{}, rollbackAll(statErr)
		}
		if err := libraryRoot.MkdirAll(filepath.Dir(cOrigRel), 0o755); err != nil {
			return ManagedPath{}, rollbackAll(err)
		}
		cMove, prepErr := s.prepareManagedMove(filepath.Join(trashDir, managedTrashCompanionsName, c.TrashName), c.OriginalPath)
		if prepErr != nil {
			return ManagedPath{}, rollbackAll(prepErr)
		}
		if err := pinned.moveCompanionOut(cMove, libraryRoot, trashDirRel, c.TrashName, cOrigRel); err != nil {
			return ManagedPath{}, rollbackAll(err)
		}
		restoredCompanions = append(restoredCompanions, restoredCompanion{
			trashRel: cTrashRel,
			origRel:  cOrigRel,
			move:     cMove,
		})
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	foldCase := s.managedPathFoldsCase(manifest.OriginalPath)
	preserve := func(aliasPath string, row managedMediaRow) bool {
		return restoredMediaRowMatchesDisk(ctx, libraryRoot, originalRel, aliasPath, row)
	}
	if err := restoreManagedMediaAliasesTx(ctx, tx, aliases.spellings(manifest.OriginalPath), manifest.Kind, foldCase, manifest.DeletedAt, now, preserve); err != nil {
		return ManagedPath{}, rollbackAll(err)
	}
	back, err := managedMediaIDsTx(ctx, tx, aliases.spellings(manifest.OriginalPath), manifest.Kind, foldCase)
	if err != nil {
		return ManagedPath{}, rollbackAll(err)
	}
	if err := s.commitLibraryWrite(tx, live); err != nil {
		return ManagedPath{}, rollbackAll(err)
	}
	s.announceUpdatedLocked(ctx, back, now)
	// Clean up empty companions subdir if present.
	if len(manifest.Companions) > 0 {
		_ = pinned.dir.Remove(managedTrashCompanionsName)
	}
	// The manifest and the metadata a share client left beside it (.DS_Store,
	// Thumbs.db) are removed through the validated directory's own handle, so
	// a trash directory redirected after the checks above loses nothing; the
	// directory is then removed by name only while the name still reaches it
	// (CORE-4770). Without the leftovers gone the directory would stay with no
	// manifest, which the sweep never reclaims.
	// A manifest replaced since validation is not the restore's to remove, so
	// it and its entry directory stay.
	if current, err := pinned.dir.Lstat("manifest.json"); err == nil && os.SameFile(current, pinned.manifestInfo) {
		if err := pinned.dir.Remove("manifest.json"); err == nil {
			clearManagedTrashDir(pinned.dir)
			if current, err := libraryRoot.Lstat(trashDirRel); err == nil && os.SameFile(current, pinned.dirInfo) {
				_ = libraryRoot.Remove(trashDirRel)
			}
		}
	}
	return ManagedPath{Path: manifest.OriginalPath, Kind: manifest.Kind}, nil
}

// clearManagedTrashDir removes, through dir's handle, the metadata files share
// clients write while browsing (Finder, Explorer) from a restored entry's
// directory once its entry and manifest are gone. Anything else is kept, and
// keeps the directory. It is best effort: a leftover it cannot remove only
// keeps the directory.
func clearManagedTrashDir(dir *os.Root) {
	self, err := dir.Open(".")
	if err != nil {
		return
	}
	names, err := self.Readdirnames(-1)
	_ = self.Close()
	if err != nil {
		return
	}
	for _, name := range names {
		if !isShareClientMetadata(name) {
			continue
		}
		if info, err := dir.Lstat(name); err == nil && info.Mode().IsRegular() {
			_ = dir.Remove(name)
		}
	}
}

// isShareClientMetadata reports whether name is a file macOS or Windows
// clients create on their own in a folder they browse.
func isShareClientMetadata(name string) bool {
	switch strings.ToLower(name) {
	case ".ds_store", "thumbs.db", "desktop.ini":
		return true
	}
	return strings.HasPrefix(name, "._")
}

// pinnedTrashEntryUnchanged refuses a restore whose trash names, resolved
// again through the Library root, no longer reach the validated entry: every
// directory above the entry must be a real directory, the entry directory the
// pinned one, and the entry the validated file or folder.
func pinnedTrashEntryUnchanged(root *os.Root, trashDirRel, trashRel string, pinned pinnedManagedTrashEntry) error {
	if err := pinnedTrashDirUnchanged(root, trashDirRel, trashRel, pinned); err != nil {
		return err
	}
	entry, err := root.Lstat(trashRel)
	if err != nil {
		return err
	}
	if !os.SameFile(entry, pinned.entry) {
		return errManagedPathIdentity
	}
	return nil
}

// pinnedTrashDirUnchanged refuses unless every directory above the entry is a
// real directory and the entry directory is still the pinned one.
func pinnedTrashDirUnchanged(root *os.Root, trashDirRel, trashRel string, pinned pinnedManagedTrashEntry) error {
	if err := managedParentsAreDirectories(root, trashRel); err != nil {
		return err
	}
	dir, err := root.Lstat(trashDirRel)
	if err != nil {
		return err
	}
	if !os.SameFile(dir, pinned.dirInfo) {
		return errManagedPathIdentity
	}
	return nil
}

// managedParentsAreDirectories refuses rel unless each of its parent
// directories inside root is a real directory rather than a symlink, junction
// or other irregular entry.
func managedParentsAreDirectories(root *os.Root, rel string) error {
	for dir := filepath.Dir(rel); dir != "." && dir != string(filepath.Separator); dir = filepath.Dir(dir) {
		info, err := root.Lstat(dir)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return errManagedPathIdentity
		}
	}
	return nil
}

// sameManagedRoot refuses a pinned root handle that no longer names the
// directory at path, so validation by path and the move by handle act on the
// same Library root.
func sameManagedRoot(handle *os.Root, path string) error {
	pinned, err := handle.Stat(".")
	if err != nil {
		return err
	}
	current, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !os.SameFile(pinned, current) {
		return errManagedPathIdentity
	}
	return nil
}

// managedRestoreRollbackMove moves a refused restore back into the trash. Tests
// replace it to make the rollback fail.
var managedRestoreRollbackMove = executeManagedMoveInRoot

// rollbackManagedRestore moves the restored entry back to the trash after the
// restore is refused. A failed rollback is reported with the refusal, naming
// where the media now is, so the inconsistency is not silently lost.
func rollbackManagedRestore(move managedMove, root *os.Root, originalRel, trashRel string, cause error) error {
	// Only the file the restore published goes back to the trash: one swapped
	// in at its name since is not the restore's to move, and would otherwise be
	// left for the retention sweep to delete (CORE-4770).
	if current, err := root.Lstat(originalRel); err != nil {
		return errors.Join(cause, fmt.Errorf("restore rollback refused, %q is unreadable: %w", originalRel, err))
	} else if move.source == nil || !os.SameFile(current, move.source) {
		return errors.Join(cause, fmt.Errorf("restore rollback refused, %q no longer holds the restored entry: %w", originalRel, errManagedPathIdentity))
	}
	if err := managedRestoreRollbackMove(move, root, originalRel, trashRel); err != nil {
		return errors.Join(cause, fmt.Errorf("restore rollback failed, the entry remains at %q in the Library root instead of the trash: %w", originalRel, err))
	}
	return cause
}

// managedTrashSweepBeforeOpen, when set by a test, runs between the sweep's
// symlink check of a trash root and its open.
var managedTrashSweepBeforeOpen func()

// managedRestoreBeforeMove, when set by a test, runs after RestoreManagedPath
// has validated its trash entry and before it moves anything, so a test can
// swap the filesystem in that window.
var managedRestoreBeforeMove func()

// managedRestoreAfterMove, when set by a test, runs right after
// RestoreManagedPath has moved the entry and before it checks what it
// published.
var managedRestoreAfterMove func()

// managedRootRelative names path relative to root for an os.Root handle on
// root, refusing a path that is root itself or lies outside it.
func managedRootRelative(root, path string) (string, error) {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return "", err
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", ValidationError("managed path escapes the library root")
	}
	return rel, nil
}

// renameManagedPathLocked moves source to target and repoints its catalog
// paths in tx, the live write already holding the catalog writer, so a policy
// change cannot land between the move and the commit.
func (s *Store) renameManagedPathLocked(ctx context.Context, tx *sql.Tx, live LibraryFilter, hidden hiddenMedia, libraryID LibraryID, source ManagedPath, root, target string) (ManagedPath, error) {
	if source.Path == target {
		return source, nil
	}
	if err := validateManagedTarget(root, target); err != nil {
		return ManagedPath{}, err
	}
	if err := s.checkManagedAction(ctx, tx, libraryID, libraryID, FilePlanAction{
		Op: "rename", SourcePath: source.Path, TargetPath: target, destRoot: root,
	}); err != nil {
		return ManagedPath{}, err
	}
	aliases, err := s.managedRootAliasesLocked(ctx, libraryID, root)
	if err != nil {
		return ManagedPath{}, err
	}
	move, err := s.prepareManagedMove(source.Path, target)
	if err != nil {
		return ManagedPath{}, err
	}
	var companions []companionMovePlan
	if source.Kind == "file" {
		unit, unitErr := s.resolveFileUnitLocked(ctx, tx, libraryID, source.Path, nil, nil)
		if unitErr != nil {
			return ManagedPath{}, unitErr
		}
		if err := hidden.leaveShared(ctx, &unit); err != nil {
			return ManagedPath{}, err
		}
		companions, err = s.planCompanionMoves(unit, target, root)
		if err != nil {
			return ManagedPath{}, err
		}
	}
	if err := s.checkLibraryWriteDeadline(live); err != nil {
		return ManagedPath{}, err
	}
	if err := executeManagedMove(move, source.Path, target); err != nil {
		return ManagedPath{}, err
	}
	movedCompanions := 0
	rollbackRename := func() {
		for j := movedCompanions - 1; j >= 0; j-- {
			_ = executeManagedMove(companions[j].move, companions[j].newPath, companions[j].oldPath)
		}
		_ = executeManagedMove(move, target, source.Path)
	}
	renamedRels := make([][2]string, 0, len(companions))
	for _, c := range companions {
		if err := executeManagedMove(c.move, c.oldPath, c.newPath); err != nil {
			rollbackRename()
			return ManagedPath{}, err
		}
		movedCompanions++
		if c.oldRel != c.newRel {
			renamedRels = append(renamedRels, [2]string{c.oldRel, c.newRel})
		}
	}
	srcFoldCase := s.managedPathFoldsCase(source.Path)
	dstFoldCase := s.managedPathFoldsCase(target)
	oldPaths, newPaths := aliases.spellings(source.Path), aliases.spellings(target)
	moved, err := managedMediaIDsTx(ctx, tx, oldPaths, source.Kind, srcFoldCase)
	if err != nil {
		rollbackRename()
		return ManagedPath{}, err
	}
	if err := updateManagedMediaPathAliasesTx(ctx, tx, oldPaths, newPaths, source.Kind, srcFoldCase, dstFoldCase, time.Now().UTC()); err != nil {
		rollbackRename()
		return ManagedPath{}, err
	}
	if source.Kind == "file" && len(renamedRels) > 0 {
		for _, newPath := range newPaths {
			if err := updateSidecarCaptionRelPathsTx(ctx, tx, newPath, renamedRels); err != nil {
				rollbackRename()
				return ManagedPath{}, err
			}
		}
	}
	if source.Kind == "folder" {
		if err := s.migrateFolderMetadataOnMoveTx(ctx, tx, libraryID, libraryID, root, root, source.Path, target, time.Now().UTC()); err != nil {
			rollbackRename()
			return ManagedPath{}, err
		}
	}
	if err := s.commitLibraryWrite(tx, live); err != nil {
		rollbackRename()
		return ManagedPath{}, err
	}
	s.announceUpdatedLocked(ctx, moved, time.Now())
	return ManagedPath{Path: target, Kind: source.Kind}, nil
}

// beginManagedLibraryWrite reserves the catalog writer and resolves the live
// write scope before any filesystem step of a managed-path mutation. The
// Library must stay visible under the request and the live policy; callers
// resolve paths with the returned live policy and hold the reservation across
// the filesystem step and the catalog commit.
func (s *Store) beginManagedLibraryWrite(ctx context.Context, libraryID LibraryID, filter LibraryFilter) (*sql.Tx, LibraryFilter, func(), error) {
	tx, live, release, err := s.beginLiveLibraryWrite(ctx, filter)
	if err != nil {
		return nil, LibraryFilter{}, nil, err
	}
	err = checkLibraryWritePolicies(filter, live, func(policy LibraryFilter) error {
		visible, err := s.libraryVisibleLocked(ctx, libraryID, policy)
		if err != nil {
			return err
		}
		if !visible {
			return ValidationError("unknown library")
		}
		return nil
	})
	if err != nil {
		release()
		return nil, LibraryFilter{}, nil, err
	}
	return tx, live, release, nil
}

func (s *Store) managedExistingPathLocked(ctx context.Context, libraryID LibraryID, path string, filter LibraryFilter) (ManagedPath, string, error) {
	roots, err := s.visibleLibraryRootsLocked(ctx, libraryID, filter)
	if err != nil {
		return ManagedPath{}, "", err
	}
	selected, rootOK, err := containedFolderRoot(path, roots)
	if err != nil {
		return ManagedPath{}, "", err
	}
	if !rootOK {
		return ManagedPath{}, "", ValidationError("path is outside the library roots")
	}
	// One root may lie below another: the innermost holds the path.
	root := ""
	for _, candidate := range roots {
		if pathWithinRoot(candidate, selected) && len(candidate) > len(root) {
			root = candidate
		}
	}
	if root == "" {
		return ManagedPath{}, "", ValidationError("path is outside the library roots")
	}
	if isManagedTrashInternal(root, selected) {
		return ManagedPath{}, "", ValidationError("managed trash internals cannot be mutated")
	}
	info, err := os.Lstat(selected)
	if err != nil {
		return ManagedPath{}, "", err
	}
	kind := "file"
	if info.IsDir() {
		kind = "folder"
	}
	return ManagedPath{Path: selected, Kind: kind}, root, nil
}

func (s *Store) mediaForManagedFilePath(ctx context.Context, libraryID LibraryID, path string) (MediaID, string, error) {
	var mediaID MediaID
	var title string
	err := s.catalogR.QueryRowContext(ctx, `
		SELECT m.id, m.title
		FROM media m
		JOIN media_file f ON f.media_id = m.id AND f.path = ? AND f.missing_at_ms IS NULL
		WHERE m.library_id = ? AND m.trashed_at_ms IS NULL`+mediaExcludeExtrasClause+`
		ORDER BY m.id
		LIMIT 1
	`, path, libraryID).Scan(&mediaID, &title)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ValidationError("managed path is not cataloged media")
	}
	return mediaID, title, err
}

func (s *Store) visibleLibraryRootsLocked(ctx context.Context, libraryID LibraryID, filter LibraryFilter) ([]string, error) {
	visible, err := s.libraryVisibleLocked(ctx, libraryID, filter)
	if err != nil {
		return nil, err
	}
	if !visible {
		return nil, ValidationError("unknown library")
	}
	roots, err := libraryRootsSQL(ctx, s.catalogR, libraryID)
	if err != nil {
		return nil, err
	}
	if len(roots) == 0 {
		return nil, ValidationError("library has no roots")
	}
	out := make([]string, 0, len(roots))
	for _, configured := range roots {
		root, err := canonicalExistingPath(configured)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, err
		}
		out = append(out, root)
	}
	if len(out) == 0 {
		return nil, ValidationError("library has no existing roots")
	}
	return out, nil
}

// managedRootAliases maps a path under a canonical (symlink-resolved) Library
// root to the saved spellings of that root. Roots are saved unresolved and the
// scanner catalogs media_file paths under the saved spelling, while managed
// operations resolve paths with EvalSymlinks, so a root saved through a symlink
// (macOS /var -> /private/var, a symlinked media folder) has its rows under a
// spelling the canonical path never matches (CORE-4439). Managed imports
// catalog the canonical spelling, so catalog updates match every spelling.
type managedRootAliases struct {
	canonical string
	saved     []string
}

// managedRootAliasesLocked returns the configured roots of libraryID that are
// spelled differently from canonicalRoot but resolve to it.
func (s *Store) managedRootAliasesLocked(ctx context.Context, libraryID LibraryID, canonicalRoot string) (managedRootAliases, error) {
	aliases := managedRootAliases{canonical: canonicalRoot}
	configured, err := libraryRootsSQL(ctx, s.catalogR, libraryID)
	if err != nil {
		return managedRootAliases{}, err
	}
	for _, root := range configured {
		saved := filepath.Clean(root)
		if saved == canonicalRoot {
			continue
		}
		resolved, err := canonicalExistingPath(saved)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return managedRootAliases{}, err
		}
		if resolved == canonicalRoot {
			aliases.saved = append(aliases.saved, saved)
		}
	}
	return aliases, nil
}

// spellings returns path followed by its spelling under each saved alias, in a
// stable order, so the old and new spellings of a move pair up by index.
func (a managedRootAliases) spellings(path string) []string {
	out := []string{path}
	if !pathWithinRoot(a.canonical, path) {
		return out
	}
	rel, err := filepath.Rel(a.canonical, path)
	if err != nil {
		return out
	}
	for _, saved := range a.saved {
		out = append(out, filepath.Join(saved, rel))
	}
	return out
}

func validateManagedName(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return ValidationError("name is required")
	}
	if strings.ContainsRune(name, 0) || strings.ContainsAny(name, `/\`) {
		return ValidationError("name must be a single path segment")
	}
	if name == "." || name == ".." || name == managedFileTrashDir || filepath.Base(name) != name {
		return ValidationError("name must be a safe path segment")
	}
	return nil
}

func validateManagedTarget(root, target string) error {
	target = filepath.Clean(target)
	if !pathWithinRoot(root, target) {
		return ValidationError("target escapes the library root")
	}
	if isManagedTrashInternal(root, target) {
		return ValidationError("managed trash internals cannot be mutated")
	}
	return nil
}

func isManagedTrashInternal(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel == managedFileTrashDir || strings.HasPrefix(rel, managedFileTrashDir+string(filepath.Separator))
}

// managedTrashEntryName is the fixed name of the trashed file or folder inside
// its entry directory, beside manifest.json.
const managedTrashEntryName = "entry"

// managedTrashCompanionsName is the folder beside it with the files that came along.
const managedTrashCompanionsName = "companions"

func managedTrashRoot(root string) string {
	return filepath.Join(root, managedFileTrashDir, "managed-fileops")
}

// writeManagedTrashManifest records the trash manifest atomically and durably:
// the JSON is written to a sibling temp in the entry's own directory, fsynced,
// renamed over manifest.json, and the directory fsynced so the name is durable
// too. A crash therefore never exposes a truncated manifest — manifest.json is
// either absent or complete. A plain os.WriteFile could leave malformed JSON that
// openManagedTrashEntry rejects, which SweepManagedFileTrash then refuses to
// purge and RestoreManagedPath cannot read: neither restorable nor purgeable.
//
// The temp write, the rename, and the cleanup all run through one descriptor on
// the entry directory, so the durable record lands in the directory that was
// proved — a trash entry directory replaced mid-write cannot capture the
// manifest, and the rollback removal cannot reach outside it.
func writeManagedTrashManifest(dir string, manifest managedTrashManifest) error {
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	root, err := openManagedDir(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	const tmpName = ".manifest.json.tmp"
	if err := root.Remove(tmpName); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := writeRootFileSync0600(root, tmpName, data); err != nil {
		_ = root.Remove(tmpName)
		return err
	}
	if err := verifyManagedDirUnreplaced(root, dir); err != nil {
		_ = root.Remove(tmpName)
		return err
	}
	if err := root.Rename(tmpName, "manifest.json"); err != nil {
		_ = root.Remove(tmpName)
		return err
	}
	return syncDir(dir)
}

// writeRootFileSync0600 creates one 0600 file inside root and fsyncs it before
// returning, so the caller's rename publishes durable content. O_EXCL keeps the
// create fail-closed against a planted entry at the temp name.
func writeRootFileSync0600(root *os.Root, name string, data []byte) error {
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

// pinnedManagedTrashEntry is a validated trash entry: its manifest, an open
// handle on its entry directory, that directory's identity and the identity of
// its entry (nil when the entry is missing). Restore keeps it so the file it
// moves and the manifest it removes are the ones validated, not whatever the
// same names resolve to later (CORE-4770).
type pinnedManagedTrashEntry struct {
	manifest managedTrashManifest
	dir      *os.Root
	dirInfo  fs.FileInfo
	entry    fs.FileInfo
	// manifestInfo is the identity of the manifest file that was read, so
	// cleanup removes that file and not one renamed over it since;
	// manifestFile keeps it open so that identity cannot be reused meanwhile.
	manifestInfo fs.FileInfo
	manifestFile *os.File
	// entryFile keeps the validated entry open from validation until restore
	// returns, through any rollback, so its identity cannot be reused by a
	// replacement in between.
	entryFile *os.File
}

// close releases the handles a pinned entry holds.
func (pinned *pinnedManagedTrashEntry) close() {
	if pinned.entryFile != nil {
		_ = pinned.entryFile.Close()
		pinned.entryFile = nil
	}
	if pinned.manifestFile != nil {
		_ = pinned.manifestFile.Close()
		pinned.manifestFile = nil
	}
	if pinned.dir != nil {
		_ = pinned.dir.Close()
		pinned.dir = nil
	}
}

// openManagedTrashEntry validates one trash entry and returns it pinned. The
// caller closes it. A manifest whose name is a symlink is refused rather than
// followed: the restore path acts on the OriginalPath it finds there, so a
// substituted manifest would redirect a restore to a name the delete never
// recorded.
func openManagedTrashEntry(dir string) (pinnedManagedTrashEntry, error) {
	pinned, err := readPinnedManagedTrashEntry(dir)
	if err != nil {
		pinned.close()
	}
	return pinned, err
}

func readPinnedManagedTrashEntry(dir string) (pinnedManagedTrashEntry, error) {
	var pinned pinnedManagedTrashEntry
	// openManagedDir accepts a directory reached through a stable symlink, which
	// is right for a Library root but not for the trash Core creates inside it:
	// a symlinked entry directory or trash ancestor would read a manifest and an
	// entry from outside the Library (CORE-4770).
	if err := refuseManagedTrashSymlinks(dir); err != nil {
		return pinned, err
	}
	root, err := openManagedDir(dir)
	if err != nil {
		return pinned, err
	}
	pinned.dir = root
	if pinned.dirInfo, err = root.Stat("."); err != nil {
		return pinned, err
	}
	entry, err := root.Lstat("manifest.json")
	if err != nil {
		return pinned, err
	}
	if !entry.Mode().IsRegular() {
		return pinned, errManagedPathIdentity
	}
	// The manifest is read through the file the check above identified, so
	// its contents and the identity cleanup relies on are one file.
	file, data, err := openManagedManifestFile(root, entry)
	if err != nil {
		return pinned, err
	}
	pinned.manifestInfo, pinned.manifestFile = entry, file
	var manifest managedTrashManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		// Malformed content is a forged or damaged record, refused like one so
		// it cannot block restoring the real entry from another root.
		return pinned, errors.Join(ValidationError("managed trash manifest is invalid"), err)
	}
	if manifest.ID == "" || manifest.OriginalPath == "" || manifest.TrashPath == "" || manifest.Kind == "" {
		return pinned, ValidationError("managed trash manifest is invalid")
	}
	// The manifest lives in a Library folder, so its content is not trusted to
	// name paths. DeleteManagedPath always writes the entry's own ID and
	// <dir>/entry; anything else was not written by Core and could point a
	// restore at a file outside the trash (CORE-4770).
	// TrashPath must match exactly, not after cleaning: restore moves the stored
	// string, and a spelling such as <dir>/link/../entry cleans to the expected
	// path while resolving through link.
	if manifest.ID != filepath.Base(dir) || manifest.TrashPath != filepath.Join(dir, managedTrashEntryName) {
		return pinned, ValidationError("managed trash manifest does not match its entry")
	}
	if !manifest.namesFilesOfOneFolder() {
		return pinned, ValidationError("managed trash manifest does not match its entry")
	}
	// A missing entry is the recoverable dangling-record state the sweep must
	// still reclaim; restore then fails on the absent source. A symlinked entry
	// would let a restore pull its target into the Library.
	entry, err = root.Lstat(managedTrashEntryName)
	// Only a regular file or folder is restorable; a symlink, a Windows
	// junction (reported as ModeIrregular) or a device is refused.
	if err == nil && !entry.Mode().IsRegular() && !entry.IsDir() {
		return pinned, errManagedPathIdentity
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return pinned, err
	}
	if err == nil {
		// Holding the entry open needs read access, which a rename or hard link
		// does not: a file the server could trash but not read stays
		// restorable, checked by identity alone.
		file, err := root.OpenFile(managedTrashEntryName, os.O_RDONLY|oNonblock, 0)
		switch {
		case errors.Is(err, fs.ErrPermission):
		case err != nil:
			return pinned, err
		default:
			pinned.entryFile = file
			opened, err := file.Stat()
			if err != nil {
				return pinned, err
			}
			if !os.SameFile(opened, entry) {
				return pinned, errManagedPathIdentity
			}
		}
		pinned.entry = entry
	}
	pinned.manifest = manifest
	return pinned, nil
}

// namesFilesOfOneFolder reports whether a manifest names its files as Core does:
// by clean absolute paths, with the companions in the folder of the file they
// came with, each under a plain name in the trash.
func (m managedTrashManifest) namesFilesOfOneFolder() bool {
	clean := func(path string) bool { return filepath.IsAbs(path) && filepath.Clean(path) == path }
	return clean(m.OriginalPath) && !slices.ContainsFunc(m.Companions, func(c managedTrashCompanion) bool {
		return !clean(c.OriginalPath) || filepath.Dir(c.OriginalPath) != filepath.Dir(m.OriginalPath) ||
			!filepath.IsLocal(c.TrashName) || c.TrashName == "." || filepath.Base(c.TrashName) != c.TrashName
	})
}

// moveEntryOut moves the validated entry to targetRel. root is the Library root
// whose trash holds it in the folder trashDirRel, and all names are resolved in
// it. A name that no longer reaches what was validated is refused.
func (pinned *pinnedManagedTrashEntry) moveEntryOut(move managedMove, root *os.Root, trashDirRel, targetRel string) error {
	if pinned.entry == nil {
		return &fs.PathError{Op: "restore", Path: pinned.manifest.TrashPath, Err: fs.ErrNotExist}
	}
	rel := filepath.Join(trashDirRel, managedTrashEntryName)
	if err := pinnedTrashEntryUnchanged(root, trashDirRel, rel, *pinned); err != nil {
		return err
	}
	move.source, move.sourceDir, move.sourceName = pinned.entry, pinned.dir, managedTrashEntryName
	return executeManagedMoveInRoot(move, root, rel, targetRel)
}

// moveCompanionOut is moveEntryOut for the companion called name. Neither it
// nor the folder of companions may be a link: either could lead to a file that
// was never trashed.
func (pinned *pinnedManagedTrashEntry) moveCompanionOut(move managedMove, root *os.Root, trashDirRel, name, targetRel string) error {
	folder, err := pinned.dir.Lstat(managedTrashCompanionsName)
	if err != nil {
		return err
	}
	if !folder.IsDir() {
		return errManagedPathIdentity
	}
	dir, err := pinned.dir.OpenRoot(managedTrashCompanionsName)
	if err != nil {
		return err
	}
	defer dir.Close()
	if opened, err := dir.Stat("."); err != nil {
		return err
	} else if !os.SameFile(opened, folder) {
		return errManagedPathIdentity
	}
	companion, err := dir.Lstat(name)
	if err != nil {
		return err
	}
	if !companion.Mode().IsRegular() {
		return errManagedPathIdentity
	}
	rel := filepath.Join(trashDirRel, managedTrashCompanionsName, name)
	if err := managedParentsAreDirectories(root, rel); err != nil {
		return err
	}
	if current, err := root.Lstat(rel); err != nil {
		return err
	} else if !os.SameFile(current, companion) {
		return errManagedPathIdentity
	}
	move.source, move.sourceDir, move.sourceName = companion, dir, name
	return executeManagedMoveInRoot(move, root, rel, targetRel)
}

// openManagedManifestFile reads manifest.json from root only while it is still
// the regular file want identifies, and returns it still open; the caller
// closes it.
func openManagedManifestFile(root *os.Root, want fs.FileInfo) (*os.File, []byte, error) {
	file, err := root.Open("manifest.json")
	if err != nil {
		return nil, nil, err
	}
	info, err := file.Stat()
	if err != nil {
		return nil, nil, errors.Join(err, file.Close())
	}
	if !info.Mode().IsRegular() || !os.SameFile(info, want) {
		return nil, nil, errors.Join(errManagedPathIdentity, file.Close())
	}
	data, err := io.ReadAll(file)
	if err != nil {
		return nil, nil, errors.Join(err, file.Close())
	}
	return file, data, nil
}

// readManagedTrashExpiry reads when the trash entry dir holds was deleted. The
// sweep needs only that, not a restorable entry: a manifest written before its
// Library folder moved, or beside an entry restore would refuse, must still
// expire. So of restore's manifest checks it applies those a move cannot
// invalidate: the fields are present and the ID is the directory's own name.
// TrashPath is absolute and changes when the Library moves; the sweep never
// acts on it, removing only the directory it read. The manifest is read
// through the entry directory's handle and its name is not followed if it is
// a symlink.
func readManagedTrashExpiry(dir *os.Root, name string) (time.Time, error) {
	entry, err := dir.Lstat("manifest.json")
	if err != nil {
		return time.Time{}, err
	}
	if !entry.Mode().IsRegular() {
		return time.Time{}, errManagedPathIdentity
	}
	file, data, err := openManagedManifestFile(dir, entry)
	if err != nil {
		return time.Time{}, err
	}
	_ = file.Close()
	var manifest managedTrashManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return time.Time{}, err
	}
	if manifest.ID == "" || manifest.OriginalPath == "" || manifest.TrashPath == "" || manifest.Kind == "" {
		return time.Time{}, ValidationError("managed trash manifest is invalid")
	}
	if manifest.ID != name {
		return time.Time{}, ValidationError("managed trash manifest does not match its entry")
	}
	return manifest.DeletedAt, nil
}

// refuseManagedTrashSymlinks refuses an entry directory, or either trash
// directory above it, that is not a real directory. The Library root itself may
// still be reached through a symlink.
func refuseManagedTrashSymlinks(dir string) error {
	for _, path := range []string{filepath.Dir(filepath.Dir(dir)), filepath.Dir(dir), dir} {
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return errManagedPathIdentity
		}
	}
	return nil
}

// refuseManagedTrashAncestorSymlinks refuses a trash directory under a Library
// root that exists as anything but a real directory. A missing one is fine:
// DeleteManagedPath creates it.
func refuseManagedTrashAncestorSymlinks(trashRoot string) error {
	for _, path := range []string{filepath.Dir(trashRoot), trashRoot} {
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return errManagedPathIdentity
		}
	}
	return nil
}

// managedTrashRootStillNamed reports whether root, opened from trashRoot, is
// the directory trashRoot names now with no symlink in its last two
// components. A vanished or linked trash path reports false without error.
func managedTrashRootStillNamed(root *os.Root, trashRoot string) (bool, error) {
	if err := refuseManagedTrashAncestorSymlinks(trashRoot); errors.Is(err, errManagedPathIdentity) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	named, err := os.Lstat(trashRoot)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	opened, err := root.Stat(".")
	if err != nil {
		return false, err
	}
	return named.IsDir() && os.SameFile(named, opened), nil
}

// validateManagedTrashID accepts only the form newManagedTrashID generates.
// Anything looser can name the trash root itself: "." joins to it, and a
// restore of it would remove every other entry (CORE-4770).
func validateManagedTrashID(id string) error {
	if id == "" {
		return ValidationError("trashID is required")
	}
	if len(id) != managedTrashIDLen || strings.Trim(id, "0123456789abcdef") != "" {
		return ValidationError("trashID is invalid")
	}
	return nil
}

// managedTrashIDLen is the hex length of newManagedTrashID's 16 random bytes.
const managedTrashIDLen = 32

func newManagedTrashID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

// updateManagedMediaPathAliasesTx repoints media_file rows across all root
// alias spellings for a single managed move or rename, sharing one exclusion
// set so a case-only alias spelling processed after the rows have moved never
// marks the just-moved rows missing.
func updateManagedMediaPathAliasesTx(ctx context.Context, tx *sql.Tx, oldPaths, newPaths []string, kind string, srcFoldCase, dstFoldCase bool, now time.Time) error {
	count := min(len(oldPaths), len(newPaths))
	exclude := map[string]bool{}
	for _, oldPath := range oldPaths[:count] {
		rows, err := managedMediaRows(ctx, tx, oldPath, kind, srcFoldCase, `missing_at_ms IS NULL`)
		if err != nil {
			return err
		}
		for _, row := range rows {
			exclude[row.fingerprint] = true
		}
	}
	for i := 0; i < len(oldPaths) && i < len(newPaths); i++ {
		if err := updateManagedMediaPathsTx(ctx, tx, oldPaths[i], newPaths[i], kind, srcFoldCase, dstFoldCase, now, exclude); err != nil {
			return err
		}
	}
	return nil
}

// updateManagedMediaPathsTx repoints the media_file rows a managed move or
// rename relocated. It also clears their stored mtime: the move keeps bytes,
// size and mtime, so the next scan would otherwise take the unchanged-file fast
// path and never re-derive metadata that depends on the path (CORE-1838). The
// cleared mtime sends each moved file through one full scan, which keeps its
// identity by content fingerprint and restores the mtime.
//
// Callers invoke this only after a disk check has confirmed newPath did not
// exist on disk (or, for a case-only rename, named the same inode). Any live
// media_file row still occupying newPath (or beneath it for a folder) is stale
// and is marked missing before the move updates paths, except rows whose
// content_fingerprint is in exclude (rows moving within the same batch or alias
// set). srcFoldCase governs matching source rows; dstFoldCase governs stale
// cleanup on the destination volume.
func updateManagedMediaPathsTx(ctx context.Context, tx *sql.Tx, oldPath, newPath, kind string, srcFoldCase, dstFoldCase bool, now time.Time, exclude map[string]bool) error {
	pairs, err := managedMediaPathPairs(ctx, tx, oldPath, newPath, kind, srcFoldCase)
	if err != nil {
		return err
	}
	rows, err := managedMediaRows(ctx, tx, oldPath, kind, srcFoldCase, `missing_at_ms IS NULL`)
	if err != nil {
		return err
	}
	// Exclude every row being moved by this call in addition to any sibling
	// rows the caller passed for a multi-item batch or alias set, so a
	// case-only rename or overlapping path never marks a moving row missing.
	skip := exclude
	if len(rows) > 0 {
		skip = make(map[string]bool, len(exclude)+len(rows))
		for fp := range exclude {
			skip[fp] = true
		}
		for _, row := range rows {
			skip[row.fingerprint] = true
		}
	}
	// Skip marking missing for an uncataloged case-only rename: on a
	// case-insensitive volume oldPath and newPath name the same file, so a live
	// row at newPath may already describe the file that was just renamed back.
	if len(pairs) > 0 || !srcFoldCase || !dstFoldCase || !strings.EqualFold(oldPath, newPath) {
		if err := markStaleManagedMediaMissingTx(ctx, tx, newPath, kind, dstFoldCase, now, skip); err != nil {
			return err
		}
	}
	return repointMediaFilesTx(ctx, tx, pairs)
}

func repointMediaFilesTx(ctx context.Context, tx *sql.Tx, pairs map[string]string) error {
	for old, next := range pairs {
		if err := repointMediaFileTx(ctx, tx, "", old, next); err != nil {
			return err
		}
	}
	return nil
}

// repointMediaFileTx records that a file moved, for one Media or, without an
// ID, for the one its path names. The file counts as seen now: a scan that runs
// meanwhile can have passed its new folder and would mark it missing. It has no
// recorded identity until a scan reads it there, because the move can have put
// it on another drive, and a scan tells by the device number which drive a file
// left with (CORE-5048).
//
// The missing rows of bytes the same Media had at the path go along. A scan
// tells by them that a file with those bytes is a copy, see
// fingerprintSupersededInPlaceTx. Those of other Media stay for the trash.
func repointMediaFileTx(ctx context.Context, tx *sql.Tx, mediaID MediaID, oldPath, newPath string) error {
	_, err := tx.ExecContext(ctx, `
		UPDATE media_file
		SET path = ?, mtime_ms = 0, last_seen_at_ms = max(last_seen_at_ms, ?),
		    stat_device = 0, stat_inode = 0, stat_ctime_ns = 0
		WHERE path = ? AND media_id = COALESCE(NULLIF(?, ''),
		    (SELECT live.media_id FROM media_file live WHERE live.path = ? AND live.missing_at_ms IS NULL))
	`, newPath, timeToMillis(time.Now().UTC()), oldPath, mediaID, oldPath)
	return err
}

// markStaleManagedMediaMissingTx hides live media_file rows at or under path
// except those whose content_fingerprint is in exclude (rows moving within the
// same batch or being restored). Callers invoke this only after confirming the
// target path did not exist on disk. It refuses a row of a file that may be on a
// drive that is away: that file is not deleted, and the caller undoes its move.
func markStaleManagedMediaMissingTx(ctx context.Context, tx *sql.Tx, path, kind string, foldCase bool, now time.Time, exclude map[string]bool) error {
	return markStaleManagedMediaMissingFilteredTx(ctx, tx, path, kind, foldCase, now, exclude, nil)
}

func markStaleManagedMediaMissingFilteredTx(ctx context.Context, tx *sql.Tx, path, kind string, foldCase bool, now time.Time, exclude map[string]bool, preserve func(managedMediaRow) bool) error {
	rows, err := managedMediaRows(ctx, tx, path, kind, foldCase, `missing_at_ms IS NULL`)
	if err != nil {
		return err
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	missingAt := timeToMillis(now.UTC())
	var places *libraryPlaces
	for _, row := range rows {
		if exclude[row.fingerprint] {
			continue
		}
		if preserve != nil && preserve(row) {
			continue
		}
		if places == nil {
			if places, err = readLibraryPlaces(ctx, tx); err != nil {
				return err
			}
		}
		if point := places.awayDrive(row.path); point != "" {
			return ValidationError("the drive is not available: " + point)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE media_file SET missing_at_ms = ? WHERE content_fingerprint = ? AND missing_at_ms IS NULL`, missingAt, row.fingerprint); err != nil {
			return err
		}
	}
	return nil
}

// markManagedMediaMissingTx hides the live rows at or under path. Rows already
// missing keep their own time, so a restore can tell which rows this deletion
// hid.
func markManagedMediaMissingTx(ctx context.Context, tx *sql.Tx, path, kind string, foldCase bool, now time.Time) error {
	paths, err := managedMediaPaths(ctx, tx, path, kind, foldCase)
	if err != nil {
		return err
	}
	for _, mediaPath := range paths {
		if _, err := tx.ExecContext(ctx, `UPDATE media_file SET missing_at_ms = ? WHERE path = ? AND missing_at_ms IS NULL`, timeToMillis(now.UTC()), mediaPath); err != nil {
			return err
		}
	}
	return nil
}

// restoredMediaRowMatchesDisk reports whether row matches a regular file
// actually restored on disk inside libraryRoot at originalRel (or beneath it
// for a folder restore). Only called lazily when stale-row cleanup finds an
// unexcluded live row at or under the restored path.
func restoredMediaRowMatchesDisk(ctx context.Context, libraryRoot *os.Root, originalRel, aliasPath string, row managedMediaRow) bool {
	if libraryRoot == nil {
		return false
	}
	matches, err := mediaRowMatchesFile(ctx, libraryRoot, filepath.Join(originalRel, row.path[min(len(aliasPath), len(row.path)):]), row)
	return err == nil && matches
}

// mediaRowMatchesFile compares the bytes of the file at rel with row. An error
// means that they could not be compared.
func mediaRowMatchesFile(ctx context.Context, libraryRoot *os.Root, rel string, row managedMediaRow) (bool, error) {
	if err := managedParentsAreDirectories(libraryRoot, rel); err != nil {
		return false, err
	}
	info, err := libraryRoot.Lstat(rel)
	if err != nil {
		return false, err
	}
	// Opening a FIFO waits for a writer, whatever ctx says.
	if !info.Mode().IsRegular() {
		return false, errManagedPathIdentity
	}
	file, err := libraryRoot.Open(rel)
	if err != nil {
		return false, err
	}
	defer file.Close()
	openedInfo, err := file.Stat()
	if err != nil {
		return false, err
	}
	if !openedInfo.Mode().IsRegular() || !os.SameFile(info, openedInfo) {
		return false, errManagedPathIdentity
	}
	var fingerprint string
	switch {
	case strings.HasPrefix(row.fingerprint, "sample1:"):
		fingerprint, err = SampleMediaFileContentAt(ctx, file, openedInfo.Size())
	case strings.HasPrefix(row.fingerprint, "sha256:"):
		fingerprint, err = HashMediaFileContentReader(ctx, file)
	default:
		err = errors.ErrUnsupported
	}
	return err == nil && fingerprint == row.fingerprint, err
}

// restoreManagedMediaAliasesTx brings back deleted rows across all root alias
// spellings using one shared exclusion set so a case-only alias spelling
// processed after the rows are restored never marks them missing again. When
// preserve is non-nil, unexcluded live rows matching the restored file bytes on
// disk are also kept live and cached across alias spellings.
func restoreManagedMediaAliasesTx(ctx context.Context, tx *sql.Tx, paths []string, kind string, foldCase bool, deletedAt, now time.Time, preserve func(aliasPath string, row managedMediaRow) bool) error {
	exclude := map[string]bool{}
	reclaimingPaths := map[string]bool{}
	for _, path := range paths {
		rows, err := managedMediaRows(ctx, tx, path, kind, foldCase, `missing_at_ms = ?`, timeToMillis(deletedAt.UTC()))
		if err != nil {
			return err
		}
		for _, row := range rows {
			exclude[row.fingerprint] = true
			reclaimingPaths[row.path] = true
		}
	}
	for _, path := range paths {
		var preserveAtAlias func(managedMediaRow) bool
		if preserve != nil {
			aliasPath := path
			preserveAtAlias = func(row managedMediaRow) bool {
				// Never preserve a live row whose exact path a deleted row
				// is about to reclaim (e.g., sample1: original vs sha256:
				// replacement of identical bytes), or restoring breaks
				// media_file_available_path_uq.
				if reclaimingPaths[row.path] {
					return false
				}
				if preserve(aliasPath, row) {
					exclude[row.fingerprint] = true
					return true
				}
				return false
			}
		}
		if err := restoreManagedMediaTx(ctx, tx, path, kind, foldCase, deletedAt, now, exclude, preserveAtAlias); err != nil {
			return err
		}
	}
	return nil
}

// restoreManagedMediaTx lists files put back from the trash again, as seen now,
// so that a scan that has passed their folder does not mark them missing. Of the
// rows a path can have, only the one trashed at deletedAt comes back: the others
// are of files whose bytes were replaced there. When a live file has taken the
// path or the slot in the Media since, the row stays as it is. The file must
// still leave the trash, and the next scan catalogs it.
//
// Callers invoke this only after a disk check has confirmed path did not exist
// on disk, so any live row still at (or under) path is stale and is marked
// missing before the deleted rows are brought back, except rows whose
// content_fingerprint is in exclude (rows being restored across alias spellings)
// or rows preserve confirms match the restored bytes on disk (already
// reactivated by a prior scan of identical bytes).
func restoreManagedMediaTx(ctx context.Context, tx *sql.Tx, path, kind string, foldCase bool, deletedAt, now time.Time, exclude map[string]bool, preserve func(managedMediaRow) bool) error {
	rows, err := managedMediaRows(ctx, tx, path, kind, foldCase, `missing_at_ms = ?`, timeToMillis(deletedAt.UTC()))
	if err != nil {
		return err
	}
	skip := exclude
	if len(rows) > 0 {
		skip = make(map[string]bool, len(exclude)+len(rows))
		for fp := range exclude {
			skip[fp] = true
		}
		for _, row := range rows {
			skip[row.fingerprint] = true
		}
	}
	if err := markStaleManagedMediaMissingFilteredTx(ctx, tx, path, kind, foldCase, now, skip, preserve); err != nil {
		return err
	}
	return relistManagedMediaTx(ctx, tx, rows)
}

// relistManagedMediaTx lists the missing rows again whose path and slot in the
// Media no live file has taken.
func relistManagedMediaTx(ctx context.Context, tx *sql.Tx, rows []managedMediaRow) error {
	restored := make(map[string]bool, len(rows))
	for _, row := range rows {
		if restored[row.path] {
			continue
		}
		restored[row.path] = true
		if _, err := tx.ExecContext(ctx, `
			UPDATE media_file AS f SET missing_at_ms = NULL, last_seen_at_ms = max(last_seen_at_ms, ?)
			WHERE f.rowid = ?
			  AND NOT EXISTS (
			    SELECT 1 FROM media_file live WHERE live.missing_at_ms IS NULL AND live.path = f.path)
			  AND NOT EXISTS (
			    SELECT 1 FROM media_file live WHERE live.missing_at_ms IS NULL
			      AND live.media_id = f.media_id AND live.version_label = f.version_label
			      AND (live.part_ordinal = f.part_ordinal OR live.part_role = 'motion' AND f.part_role = 'motion'))
		`, timeToMillis(time.Now().UTC()), row.id); err != nil {
			return err
		}
	}
	return nil
}

func managedMediaPathPairs(ctx context.Context, tx *sql.Tx, oldPath, newPath, kind string, foldCase bool) (map[string]string, error) {
	paths, err := managedMediaPaths(ctx, tx, oldPath, kind, foldCase)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(paths))
	for _, path := range paths {
		if len(path) == len(oldPath) {
			out[path] = newPath
			continue
		}
		// managedMediaPaths matched oldPath plus a separator as a prefix that
		// differs at most in ASCII case, so its byte length is unchanged.
		out[path] = filepath.Join(newPath, path[len(oldPath)+1:])
	}
	return out, nil
}

// managedMediaPaths returns the paths of the available media_file rows at path
// or, for kind "folder", under it. See managedMediaRows.
func managedMediaPaths(ctx context.Context, tx *sql.Tx, path, kind string, foldCase bool) ([]string, error) {
	rows, err := managedMediaRows(ctx, tx, path, kind, foldCase, `missing_at_ms IS NULL`)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, row := range rows {
		paths = append(paths, row.path)
	}
	return paths, nil
}

type managedMediaRow struct {
	id          int64
	fingerprint string
	path        string
}

// managedMediaRows returns the media_file rows that match path exactly (for any
// kind) or under path as a directory prefix (for kind == "folder"), of those
// that meet the condition where, last seen first. "missing_at_ms IS NULL" lets
// the partial index media_file_available_path_uq serve the lookup. No index
// serves missing rows, so ask for those of a whole operation at once.
//
// SQLite LIKE folds ASCII case, so on a case-sensitive volume the folder
// pattern also matches a case-distinct sibling (/Photos/ matches /photos/x).
// LIKE only narrows the candidates; every row is re-checked against the
// directory boundary before it is returned. foldCase follows the volume: when
// it folds case, /Photos and /photos name one folder, so saved paths under
// either spelling are descendants (an external case-only rename must not strand
// them); otherwise the comparison is exact and byte-wise.
func managedMediaRows(ctx context.Context, tx *sql.Tx, path, kind string, foldCase bool, where string, args ...any) ([]managedMediaRow, error) {
	prefix := path + string(filepath.Separator)
	match := `path = ?`
	switch {
	case kind == "folder":
		match = `(path = ? OR path LIKE ? ESCAPE '\')`
		args = append(args, path, escapeSQLLike(prefix)+"%")
	case foldCase:
		match = `path LIKE ? ESCAPE '\'`
		args = append(args, escapeSQLLike(path))
	default:
		args = append(args, path)
	}
	//nolint:gosec // G202: where and match are fixed text; every value is bound as an argument.
	rows, err := tx.QueryContext(ctx, `SELECT rowid, content_fingerprint, path FROM media_file WHERE `+where+` AND `+match+` ORDER BY last_seen_at_ms DESC, rowid DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []managedMediaRow
	for rows.Next() {
		var row managedMediaRow
		if err := rows.Scan(&row.id, &row.fingerprint, &row.path); err != nil {
			return nil, err
		}
		if managedPathWithin(row.path, path, prefix, foldCase) {
			out = append(out, row)
		}
	}
	return out, rows.Err()
}

// managedPathWithin reports whether mediaPath is path itself or lies under
// prefix (path plus a separator), comparing ASCII case-insensitively when
// foldCase is set. LIKE only folds ASCII, so a folded match keeps the byte length.
func managedPathWithin(mediaPath, path, prefix string, foldCase bool) bool {
	if !foldCase {
		return mediaPath == path || strings.HasPrefix(mediaPath, prefix)
	}
	if len(mediaPath) == len(path) {
		return strings.EqualFold(mediaPath, path)
	}
	return len(mediaPath) > len(prefix) && strings.EqualFold(mediaPath[:len(prefix)], prefix)
}

// managedPathFoldsCase reports whether the volume holding path treats names
// that differ only in case as one entry. An unknown probe keeps the exact,
// case-sensitive match so a case-distinct sibling is never rewritten.
func (s *Store) managedPathFoldsCase(path string) bool {
	caps, err := s.capabilitiesForManagedMutation(path)
	return err == nil && caps.CaseSensitive == CapabilityUnsupported
}

// escapeSQLLike escapes '%' and '_' wildcards and the escape character '\' in s
// for use in a SQL LIKE pattern with ESCAPE '\'.
func escapeSQLLike(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, c := range s {
		switch c {
		case '\\', '%', '_':
			b.WriteByte('\\')
		}
		b.WriteRune(c)
	}
	return b.String()
}
