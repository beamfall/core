package artwork

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/beamfall/core/internal/libencrypt"
	"github.com/beamfall/core/internal/store"
)

// encryptedArtworkObjectPrefix scopes the immutable object identity of every
// sealed Media artwork member, so a sealed file cannot be replayed as another
// Media's slot or upload.
const encryptedArtworkObjectPrefix = "artwork/media/"

const encryptedEntityArtworkObjectPrefix = "artwork/entity/"

// EncryptedSlotObjectID is the immutable object identity a sealed slot
// original is bound to. It names the slot, not the requested bucket: an
// Encrypted Library keeps only the sealed original, so every bucket request
// for the slot is served (and decrypted) from that one object (CORE-3761).
func EncryptedSlotObjectID(id store.MediaID, slot string) string {
	return encryptedArtworkObjectPrefix + string(id) + "/" + slot + "/original"
}

// EncryptedEntitySlotObjectID is the immutable object identity a sealed Entity
// slot original is bound to. Like EncryptedSlotObjectID, it names the slot,
// not the requested bucket: an Encrypted Library keeps only the sealed
// original, so every bucket request for the slot is served from that one
// object.
func EncryptedEntitySlotObjectID(id store.EntityID, slot string) string {
	return encryptedEntityArtworkObjectPrefix + string(id) + "/" + slot + "/original"
}

// EncryptedUploadObjectID is the immutable object identity of a sealed kept
// upload original, keyed by the upload's SHA-256 digest.
func EncryptedUploadObjectID(id store.MediaID, digest string) string {
	return encryptedArtworkObjectPrefix + string(id) + "/" + uploadedCandidateDir + "/" + digest
}

// HeaderCheck reports whether r starts with a ciphertext object header.
type HeaderCheck func(io.Reader) (bool, error)

// SealFunc seals the plaintext file at path in place, bound to objectID. It
// must write atomically (temp file in the same directory, then rename), so a
// crash leaves either the whole plaintext or the whole ciphertext.
type SealFunc func(path, objectID string) error

// SealMediaArtwork seals a Media item's stored slot originals and its kept
// upload originals in place, for an Encrypted Library's encrypt transition
// (CORE-3761). Members that already carry a ciphertext header are left alone,
// so a retry after a crash finishes the remaining plaintext members. Scaled
// buckets, selection journals and staging files are not sealed: they are
// derived or transient, and PurgePlaintextMediaArtwork removes them. A
// missing artwork directory is not an error.
func (s *Service) SealMediaArtwork(id store.MediaID, isCiphertext HeaderCheck, seal SealFunc) error {
	if !validArtworkID(string(id)) {
		return fmt.Errorf("artwork: invalid media id %q", id)
	}
	if isCiphertext == nil || seal == nil {
		return errors.New("artwork seal requires a header check and a sealer")
	}
	dir := s.mediaArtworkDir(id)
	root, mediaRoot, err := s.openMediaRoot(id)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	defer mediaRoot.Close()
	defer s.forgetDir(dir)
	members, err := s.sealableArtworkMembers(id)
	if err != nil {
		return err
	}
	// Seal in path order, not map order, so an interrupted transition leaves
	// a predictable prefix sealed: slot originals before the uploads/ folder.
	sealedIn := map[string]bool{}
	for _, path := range slices.Sorted(maps.Keys(members)) {
		objectID := members[path]
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		ciphertext, err := regularFileHasHeader(mediaRoot, rel, isCiphertext)
		if err != nil {
			return err
		}
		if ciphertext {
			continue
		}
		if err := seal(path, objectID); err != nil {
			return err
		}
		sealedIn[filepath.Dir(path)] = true
	}
	for parent := range sealedIn {
		if err := syncDir(parent); err != nil {
			return err
		}
	}
	return nil
}

// PurgePlaintextMediaArtwork is the Encrypted-Library form of
// PurgeMediaArtwork: it keeps each stored slot original and well-formed kept
// upload original that carries a ciphertext header, and hard-deletes
// everything else under the Media's artwork directory (plaintext members,
// scaled buckets, shadowed legacy slot files, selection journals and markers,
// staging temps). An emptied directory is removed.
func (s *Service) PurgePlaintextMediaArtwork(id store.MediaID, isCiphertext HeaderCheck) error {
	if !validArtworkID(string(id)) {
		return fmt.Errorf("artwork: invalid media id %q", id)
	}
	if isCiphertext == nil {
		return errors.New("artwork purge requires a header check")
	}
	dir := s.mediaArtworkDir(id)
	defer s.forgetDir(dir)
	root, mediaRoot, err := s.openMediaRoot(id)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	defer mediaRoot.Close()
	members, err := s.sealableArtworkMembers(id)
	if err != nil {
		return err
	}
	keep := map[string]bool{}
	for path := range members {
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		ciphertext, err := regularFileHasHeader(mediaRoot, rel, isCiphertext)
		if err != nil {
			return err
		}
		if ciphertext {
			keep[path] = true
		}
	}
	if err := pruneDirKeeping(mediaRoot, ".", dir, keep); err != nil {
		return err
	}
	f, err := mediaRoot.Open(".")
	if err == nil {
		remaining, readErr := f.ReadDir(-1)
		_ = f.Close()
		if readErr == nil && len(remaining) == 0 {
			if err := root.Remove(string(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

// mediaArtworkDir is the per-Media directory ArtworkPath writes into.
func (s *Service) mediaArtworkDir(id store.MediaID) string {
	if !validArtworkID(string(id)) {
		return ""
	}
	return filepath.Join(s.dir, string(id))
}

// sealableArtworkMembers maps each stored slot original and well-formed kept
// upload original of id to its sealed object identity. Only regular files
// count; a symlink or directory at a member path is never followed.
func (s *Service) sealableArtworkMembers(id store.MediaID) (map[string]string, error) {
	members := map[string]string{}
	for _, slot := range KnownSlots {
		path := storedSlotPath(s.ArtworkPath(id, slot))
		if lstatRegular(path) {
			members[path] = EncryptedSlotObjectID(id, slot)
		}
	}
	uploads := filepath.Join(s.mediaArtworkDir(id), uploadedCandidateDir)
	entries, err := os.ReadDir(uploads)
	if errors.Is(err, os.ErrNotExist) {
		return members, nil
	}
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		digest, ok := uploadDigest(entry.Name())
		path := filepath.Join(uploads, entry.Name())
		if ok && lstatRegular(path) {
			members[path] = EncryptedUploadObjectID(id, digest)
		}
	}
	return members, nil
}

// uploadDigest returns the SHA-256 hex digest a kept upload file is named by.
func uploadDigest(name string) (string, bool) {
	digest, ok := strings.CutSuffix(name, ".bin")
	if !ok || len(digest) != sha256.Size*2 || strings.ToLower(digest) != digest {
		return "", false
	}
	if _, err := hex.DecodeString(digest); err != nil {
		return "", false
	}
	return digest, true
}

func lstatRegular(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}

func (s *Service) openMediaRoot(id store.MediaID) (*os.Root, *os.Root, error) {
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return nil, nil, err
	}
	mediaRoot, err := root.OpenRoot(string(id))
	if err != nil {
		_ = root.Close()
		return nil, nil, err
	}
	return root, mediaRoot, nil
}

func regularFileHasHeader(mediaRoot *os.Root, relPath string, isCiphertext HeaderCheck) (bool, error) {
	entry, err := mediaRoot.Lstat(relPath)
	if err != nil {
		return false, err
	}
	if !entry.Mode().IsRegular() {
		return false, fmt.Errorf("artwork: %s is not a regular file", relPath)
	}
	f, err := mediaRoot.Open(relPath)
	if err != nil {
		return false, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return false, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(entry, opened) {
		return false, fmt.Errorf("artwork: %s changed while opening", relPath)
	}
	return isCiphertext(f)
}

// pruneDirKeeping removes every entry under relDir inside mediaRoot except the
// files in keep, descending into directories that hold a kept file and
// removing any directory left empty (other than ".", which the caller removes).
func pruneDirKeeping(mediaRoot *os.Root, relDir, absDir string, keep map[string]bool) error {
	f, err := mediaRoot.Open(relDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	entries, err := f.ReadDir(-1)
	_ = f.Close()
	if err != nil {
		return err
	}
	var joined error
	for _, entry := range entries {
		relPath := entry.Name()
		if relDir != "." {
			relPath = filepath.Join(relDir, entry.Name())
		}
		absPath := filepath.Join(absDir, entry.Name())
		switch {
		case keep[absPath] && entry.Type().IsRegular():
		case entry.IsDir() && holdsKept(absPath, keep):
			joined = errors.Join(joined, pruneDirKeeping(mediaRoot, relPath, absPath, keep))
		default:
			joined = errors.Join(joined, mediaRoot.RemoveAll(relPath))
		}
	}
	if joined != nil {
		return joined
	}
	if relDir == "." {
		return syncDir(absDir)
	}
	f, err = mediaRoot.Open(relDir)
	if err != nil {
		return err
	}
	remaining, err := f.ReadDir(-1)
	_ = f.Close()
	if err != nil {
		return err
	}
	if len(remaining) == 0 {
		return mediaRoot.Remove(relDir)
	}
	return syncDir(absDir)
}

func holdsKept(dir string, keep map[string]bool) bool {
	prefix := dir + string(filepath.Separator)
	for path := range keep {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return false
}

// RewrapEncryptedLibraryArtwork hands each sealed artwork member of the
// Media behind files to rewrap with its object identity, for an Encrypted
// Library's DEK rewrap. Plaintext members are skipped: the unseal reconcile
// seals or removes them, and rewrap only moves existing ciphertext to the new
// key (CORE-3761).
func (s *Service) RewrapEncryptedLibraryArtwork(ctx context.Context, files []store.MediaFile, rewrap func(path, immutableObjectID string) error) error {
	if rewrap == nil {
		return errors.New("artwork rewrap requires a rewrap func")
	}
	seen := map[store.MediaID]bool{}
	for _, file := range files {
		if seen[file.MediaID] || file.MediaID == "" {
			continue
		}
		if !validArtworkID(string(file.MediaID)) {
			return fmt.Errorf("artwork: invalid media id %q", file.MediaID)
		}
		seen[file.MediaID] = true
		if err := ctx.Err(); err != nil {
			return err
		}
		dir := s.mediaArtworkDir(file.MediaID)
		root, mediaRoot, err := s.openMediaRoot(file.MediaID)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		members, err := s.sealableArtworkMembers(file.MediaID)
		if err != nil {
			_ = mediaRoot.Close()
			_ = root.Close()
			return err
		}
		for path, objectID := range members {
			rel, err := filepath.Rel(dir, path)
			if err != nil {
				_ = mediaRoot.Close()
				_ = root.Close()
				return err
			}
			sealed, err := regularFileHasHeader(mediaRoot, rel, libencrypt.HasObjectHeader)
			if err != nil {
				_ = mediaRoot.Close()
				_ = root.Close()
				return err
			}
			if sealed {
				if err := rewrap(path, objectID); err != nil {
					_ = mediaRoot.Close()
					_ = root.Close()
					return err
				}
			}
		}
		_ = mediaRoot.Close()
		_ = root.Close()
		s.forgetDir(dir)
	}
	return nil
}
