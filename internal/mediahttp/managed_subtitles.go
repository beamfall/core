package mediahttp

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/beamfall/core/internal/playback/subtitleingest"
	"github.com/beamfall/core/internal/store"
)

// The managed subtitle store (CORE-3103). A subtitle downloaded for a Library
// whose media folder Core must not or cannot write (a read-only share, a
// Custodial Library, an Encrypted Library) is stored under the data directory
// instead, one directory per Library:
//
//	{managedSubtitleDir}/<hex(sha256(libraryID))[:32]>/<32 random hex>.srt
//
// The sidecar row names it as "managed/<name>" and carries the owning Library,
// so it is listed and served like a scanned sidecar but never resolved against
// the media folder. An Encrypted Library's member is a libencrypt object
// (generated-asset class, bound to "managed-subtitle/<name>"): the downloaded
// bytes go from memory straight into the ciphertext writer, so no plaintext
// copy ever reaches the disk, and every read decrypts in memory. Directories are
// 0700 and plaintext members 0600; every create, read and remove goes through a
// descriptor on the store root, so a planted symlink cannot redirect it.

const (
	managedSubtitleObjectPrefix = "managed-subtitle/"
	managedSubtitleNameBytes    = 16
	managedSubtitleExt          = ".srt"
)

// errManagedSubtitlesUnavailable: the managed store is not configured, or an
// Encrypted Library's member cannot be sealed or opened because the cipher
// seams are not wired.
var errManagedSubtitlesUnavailable = errors.New("mediahttp: managed subtitle store is not available")

// SetManagedSubtitles wires the managed subtitle store root. Empty disables
// it: downloads then need a writable media folder, as before CORE-3103.
func (h *Handler) SetManagedSubtitles(dir string) {
	h.managedSubtitleDir = dir
}

// managedSubtitleLibraryRel is one Library's directory under the store root.
// The Library ID is hashed so it can never form a path element of its own.
func managedSubtitleLibraryRel(libraryID store.LibraryID) string {
	sum := sha256.Sum256([]byte(libraryID))
	return hex.EncodeToString(sum[:16])
}

// validManagedSubtitleName reports whether name has the shape the store writes:
// 32 lowercase hex digits and ".srt". Staging temps and anything else fail it.
func validManagedSubtitleName(name string) bool {
	stem, ok := strings.CutSuffix(name, managedSubtitleExt)
	if !ok || len(stem) != 2*managedSubtitleNameBytes {
		return false
	}
	for _, c := range stem {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func newManagedSubtitleName() (string, error) {
	var b [managedSubtitleNameBytes]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]) + managedSubtitleExt, nil
}

// managedSubtitleObjectID is the immutable identity an Encrypted Library's
// managed member is sealed under. It derives from the persisted row name,
// never from a path.
func managedSubtitleObjectID(name string) string {
	return managedSubtitleObjectPrefix + name
}

// ManagedSubtitleRoot is the managed subtitle store root as a directory
// locator, for the offset prune job, which is wired before the Handler exists
// and re-confines each member itself.
type ManagedSubtitleRoot string

// ManagedSubtitleDir returns one Library's managed directory. It reports false
// when the store is not configured.
func (root ManagedSubtitleRoot) ManagedSubtitleDir(libraryID store.LibraryID) (string, bool) {
	if root == "" || libraryID == "" {
		return "", false
	}
	return filepath.Join(string(root), managedSubtitleLibraryRel(libraryID)), true
}

// ManagedSubtitleDir returns one Library's managed directory.
func (h *Handler) ManagedSubtitleDir(libraryID store.LibraryID) (string, bool) {
	return ManagedSubtitleRoot(h.managedSubtitleDir).ManagedSubtitleDir(libraryID)
}

// managedSubtitlesAvailable reports whether a download for a Library with this
// protection can use the store.
func (h *Handler) managedSubtitlesAvailable(encrypted bool) bool {
	if h.managedSubtitleDir == "" {
		return false
	}
	return !encrypted || h.encryptedObjects != nil && h.encryptedBytes != nil
}

// openManagedRoot opens the store root through one descriptor and checks it is
// still the configured directory. A missing store returns (nil, nil).
func (h *Handler) openManagedRoot() (*os.Root, error) {
	if h.managedSubtitleDir == "" {
		return nil, nil
	}
	root, err := os.OpenRoot(h.managedSubtitleDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	if err := verifyRootUnreplaced(root, h.managedSubtitleDir); err != nil {
		_ = root.Close()
		return nil, err
	}
	return root, nil
}

// ensureManagedSubtitleDir creates one Library's directory through a descriptor
// on the store root and refuses it unless it is a real directory.
func (h *Handler) ensureManagedSubtitleDir(libraryID store.LibraryID) (string, error) {
	if h.managedSubtitleDir == "" {
		return "", errManagedSubtitlesUnavailable
	}
	if err := os.MkdirAll(h.managedSubtitleDir, 0o700); err != nil {
		return "", err
	}
	root, err := h.openManagedRoot()
	if err != nil {
		return "", err
	}
	if root == nil {
		return "", os.ErrNotExist
	}
	defer root.Close()
	rel := managedSubtitleLibraryRel(libraryID)
	if err := root.Mkdir(rel, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	info, err := root.Lstat(rel)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%w: %s is not a directory", errRootScope, rel)
	}
	return filepath.Join(h.managedSubtitleDir, rel), nil
}

// writeManagedSubtitle stores body as a new member of the Library's directory
// and returns its name. An Encrypted Library's body is sealed from memory; any
// other is written exclusively, 0600. On error nothing is left behind.
func (h *Handler) writeManagedSubtitle(libraryID store.LibraryID, encrypted bool, body []byte) (string, error) {
	if !h.managedSubtitlesAvailable(encrypted) {
		return "", errManagedSubtitlesUnavailable
	}
	dir, err := h.ensureManagedSubtitleDir(libraryID)
	if err != nil {
		return "", err
	}
	name, err := newManagedSubtitleName()
	if err != nil {
		return "", err
	}
	member, err := newRootedPath(dir, name)
	if err != nil {
		return "", err
	}
	if encrypted {
		if err := h.encryptedObjects.EncryptObject(libraryID, bytes.NewReader(body), member.String(), encryptedClassGeneratedAsset, managedSubtitleObjectID(name)); err != nil {
			_ = removeRootedMember(member)
			return "", err
		}
		return name, nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if err := verifyRootUnreplaced(root, dir); err != nil {
		return "", err
	}
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	_, werr := f.Write(body)
	cerr := f.Close()
	if werr != nil || cerr != nil {
		_ = root.Remove(name)
		return "", errors.Join(werr, cerr)
	}
	return name, nil
}

// readManagedSubtitle returns a managed member's bytes through the same ingest
// boundary a scanned sidecar takes (size ceiling before the read, then the
// content guard). An Encrypted Library's member is decrypted in memory; a
// member that does not decrypt, or a plaintext read of a sealed one, fails.
func (h *Handler) readManagedSubtitle(libraryID store.LibraryID, encrypted bool, name, format string) ([]byte, error) {
	if !validManagedSubtitleName(name) {
		return nil, errRootScope
	}
	dir, ok := h.ManagedSubtitleDir(libraryID)
	if !ok {
		return nil, os.ErrNotExist
	}
	member, err := newRootedPath(dir, name)
	if err != nil {
		return nil, err
	}
	if !encrypted {
		return readGuardedSidecar(member, format)
	}
	if h.encryptedBytes == nil {
		return nil, errManagedSubtitlesUnavailable
	}
	if !rootedRegularFileExists(member) {
		return nil, os.ErrNotExist
	}
	raw, err := h.encryptedBytes.DecryptBytes(libraryID, member.String(), encryptedClassGeneratedAsset, managedSubtitleObjectID(name))
	if err != nil {
		return nil, err
	}
	if err := subtitleingest.CheckSize(format, int64(len(raw))); err != nil {
		clear(raw)
		return nil, err
	}
	if err := subtitleingest.Guard(format, raw); err != nil {
		clear(raw)
		return nil, err
	}
	return raw, nil
}

// removeManagedSubtitle removes one member. A missing member is fine.
func (h *Handler) removeManagedSubtitle(libraryID store.LibraryID, name string) error {
	if !validManagedSubtitleName(name) {
		return errRootScope
	}
	dir, ok := h.ManagedSubtitleDir(libraryID)
	if !ok {
		return nil
	}
	member, err := newRootedPath(dir, name)
	if err != nil {
		return err
	}
	if err := removeRootedMember(member); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// SealManagedSubtitles seals, in place under the Library key, every member of
// a Library that has become Encrypted and still carries no libencrypt object
// header (CORE-4480): a subtitle downloaded while the Library was plaintext.
// seal must replace the file atomically, so a crash leaves each member whole
// plaintext or whole ciphertext, never both; members already sealed are
// skipped, so the next unseal finishes an interrupted run. The row naming a
// member is untouched, so the track plays again once sealed. It runs at
// unseal, while the store holds its lock, and so never calls into the store;
// it is followed by ReconcileManagedSubtitles, which removes whatever a failed
// or unavailable seal left in plaintext.
func (h *Handler) SealManagedSubtitles(ctx context.Context, libraryID store.LibraryID, isCiphertext func(io.Reader) (bool, error), seal func(path, immutableObjectID string) error) error {
	if libraryID == "" || isCiphertext == nil || seal == nil {
		return errors.New("mediahttp: seal needs a library, a ciphertext check and a seal func")
	}
	root, err := h.openManagedRoot()
	if err != nil || root == nil {
		return err
	}
	defer root.Close()
	rel := managedSubtitleLibraryRel(libraryID)
	dir, err := root.OpenRoot(rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer dir.Close()
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return err
	}
	base := filepath.Join(h.managedSubtitleDir, rel)
	var joined error
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return errors.Join(joined, err)
		}
		name := entry.Name()
		if !entry.Type().IsRegular() || !validManagedSubtitleName(name) {
			continue
		}
		sealed, err := rootedFileIsCiphertext(dir, name, isCiphertext)
		if err != nil {
			joined = errors.Join(joined, err)
			continue
		}
		if sealed {
			continue
		}
		joined = errors.Join(joined, seal(filepath.Join(base, name), managedSubtitleObjectID(name)))
	}
	return joined
}

// SweepManagedSubtitles reconciles every Library's managed directory with the
// rows that name its members (CORE-4480). Deleting Media cascades its rows
// away but leaves the member files, so a member no row names is removed. A
// Library whose rows cannot be listed (Sealed, or its plane disabled) keeps
// every member, a plaintext one awaiting its seal included: nothing is deleted
// without proof that it is orphaned.
func (h *Handler) SweepManagedSubtitles(ctx context.Context) error {
	if h.managedSubtitleDir == "" {
		return nil
	}
	libraries, err := h.store.Libraries(ctx, store.LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil {
		return err
	}
	h.managedSubtitleMu.Lock()
	defer h.managedSubtitleMu.Unlock()
	var joined error
	for _, library := range libraries {
		if err := ctx.Err(); err != nil {
			return errors.Join(joined, err)
		}
		names, err := h.store.ManagedSidecarNames(ctx, library.ID)
		if err != nil {
			continue
		}
		joined = errors.Join(joined, h.removeUnnamedManagedSubtitles(library.ID, names))
	}
	return joined
}

// removeUnnamedManagedSubtitles removes the validly named regular members of
// one Library's directory that keep is missing. Other entries are left to the
// unseal reconcile.
func (h *Handler) removeUnnamedManagedSubtitles(libraryID store.LibraryID, keep []string) error {
	root, err := h.openManagedRoot()
	if err != nil || root == nil {
		return err
	}
	defer root.Close()
	dir, err := root.OpenRoot(managedSubtitleLibraryRel(libraryID))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer dir.Close()
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return err
	}
	var joined error
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() || !validManagedSubtitleName(name) || slices.Contains(keep, name) {
			continue
		}
		if err := dir.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			joined = errors.Join(joined, err)
		}
	}
	return joined
}

// ReconcileManagedSubtitles is the unseal-time sweep of an Encrypted Library's
// managed directory. It keeps every validly named regular member that carries a
// libencrypt object header and removes everything else, so a plaintext member
// (a subtitle downloaded while the Library was still plaintext, or a stray
// entry) never survives on an Encrypted Library. It never calls into the key
// manager, so it is safe while the store holds its lock during unseal.
func (h *Handler) ReconcileManagedSubtitles(libraryID store.LibraryID, isCiphertext func(io.Reader) (bool, error)) error {
	if libraryID == "" || isCiphertext == nil {
		return errors.New("mediahttp: reconcile needs a library and a ciphertext check")
	}
	root, err := h.openManagedRoot()
	if err != nil || root == nil {
		return err
	}
	defer root.Close()
	dir, err := root.OpenRoot(managedSubtitleLibraryRel(libraryID))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer dir.Close()
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return err
	}
	var joined error
	for _, entry := range entries {
		name := entry.Name()
		if entry.Type().IsRegular() && validManagedSubtitleName(name) {
			keep, err := rootedFileIsCiphertext(dir, name, isCiphertext)
			if err != nil {
				joined = errors.Join(joined, err)
				continue
			}
			if keep {
				continue
			}
		}
		if err := dir.RemoveAll(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			joined = errors.Join(joined, err)
		}
	}
	return joined
}

// RewrapManagedSubtitles re-encrypts every member of an Encrypted Library's
// managed directory during a DEK rewrap. A downloaded subtitle is not
// regenerable, so it is rewrapped rather than purged. A validly named member
// without an object header is plaintext that must not exist on an Encrypted
// Library: it is removed, never rewrapped or read. Other entries are skipped:
// the next unseal reconcile removes them.
func (h *Handler) RewrapManagedSubtitles(libraryID store.LibraryID, isCiphertext func(io.Reader) (bool, error), rewrap func(path, immutableObjectID string) error) error {
	if libraryID == "" || isCiphertext == nil || rewrap == nil {
		return errors.New("mediahttp: rewrap needs a library, a ciphertext check and a rewrap func")
	}
	root, err := h.openManagedRoot()
	if err != nil || root == nil {
		return err
	}
	defer root.Close()
	rel := managedSubtitleLibraryRel(libraryID)
	dir, err := root.OpenRoot(rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer dir.Close()
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return err
	}
	base := filepath.Join(h.managedSubtitleDir, rel)
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() || !validManagedSubtitleName(name) {
			continue
		}
		sealed, err := rootedFileIsCiphertext(dir, name, isCiphertext)
		if err != nil {
			return err
		}
		if !sealed {
			if err := dir.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			continue
		}
		if err := rewrap(filepath.Join(base, name), managedSubtitleObjectID(name)); err != nil {
			return err
		}
	}
	return nil
}

// PurgeManagedSubtitles removes one Library's whole managed subtitle
// directory. Library purge calls it; the DEK rewrap must not, since a
// downloaded subtitle cannot be regenerated (RewrapManagedSubtitles keeps it).
// A missing directory is a no-op.
func (h *Handler) PurgeManagedSubtitles(ctx context.Context, libraryID store.LibraryID) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if libraryID == "" {
		return errors.New("mediahttp: managed purge needs a library")
	}
	root, err := h.openManagedRoot()
	if err != nil || root == nil {
		return err
	}
	defer root.Close()
	return root.RemoveAll(managedSubtitleLibraryRel(libraryID))
}
