package artwork

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/beamfall/core/internal/store"
)

// SourceLocal is the lock source for artwork imported from a curated image
// file beside the Media (CORE-0359). Local artwork outranks scraped and
// generated artwork; only a manual pick replaces it (ADR-0072).
const SourceLocal = "local"

// maxLocalArtworkBytes caps how much of a sidecar image is read into memory.
const maxLocalArtworkBytes = 32 << 20

// ErrSlotLocked reports that an artwork slot holds locked artwork that a
// lower-precedence writer (a scrape) must not replace.
var ErrSlotLocked = errors.New("artwork slot is locked")

// SlotLockedError names the locked slot and the source that locked it. It
// matches ErrSlotLocked under errors.Is.
type SlotLockedError struct {
	Slot   string
	Source string
}

func (e *SlotLockedError) Error() string {
	return fmt.Sprintf("artwork slot %q is locked by %s artwork", e.Slot, e.Source)
}

// Is makes errors.Is(err, ErrSlotLocked) hold for every SlotLockedError.
func (e *SlotLockedError) Is(target error) bool { return target == ErrSlotLocked }

// slotLock is the file-backed lock marker stored beside a slot file. It records
// where locked artwork came from so a rescan can tell an unchanged sidecar from
// an edited one without a schema column (no migration).
type slotLock struct {
	Source    string `json:"source"`
	Path      string `json:"path,omitempty"`
	Size      int64  `json:"size,omitempty"`
	ModTimeNS int64  `json:"mtime_ns,omitempty"`
}

func lockMarkerPath(slotPath string) string { return slotPath + ".lock" }

// slotLockMarker returns the lock marker to read for slotPath: its own, or
// when it has none, the one beside the JPEG an overlay slot was stored as
// before overlay slots became PNG. New markers are always written beside
// slotPath.
func slotLockMarker(slotPath string) string {
	marker := lockMarkerPath(slotPath)
	legacy := legacyOverlayPath(slotPath)
	if legacy == "" {
		return marker
	}
	if _, err := os.Lstat(marker); err == nil {
		return marker
	}
	if _, err := os.Lstat(lockMarkerPath(legacy)); err == nil {
		return lockMarkerPath(legacy)
	}
	return marker
}

// readSlotLock reports the lock marker beside slotPath. An unreadable or
// unparseable marker still locks the slot: it fails closed against scrapes,
// and a rescan of a matching sidecar rewrites it.
func readSlotLock(slotPath string) (slotLock, bool) {
	marker := slotLockMarker(slotPath)
	info, err := os.Lstat(marker)
	if err != nil {
		return slotLock{}, false
	}
	lock := slotLock{Source: SourceLocal}
	if !info.Mode().IsRegular() || info.Size() > 64<<10 {
		return lock, true
	}
	// #nosec G304 -- marker is derived from the server-owned artwork root and a validated slot.
	data, err := os.ReadFile(marker)
	if err != nil {
		return lock, true
	}
	var parsed slotLock
	if json.Unmarshal(data, &parsed) != nil || parsed.Source == "" {
		return lock, true
	}
	return parsed, true
}

// IsArtworkLocked reports whether a Media item's slot carries a lock marker.
func (s *Service) IsArtworkLocked(id store.MediaID, slot string) bool {
	if !ValidSlot(slot) {
		return false
	}
	_, locked := readSlotLock(s.ArtworkPath(id, slot))
	return locked
}

// IsEntityArtworkLocked reports whether an Entity's slot carries a lock marker.
func (s *Service) IsEntityArtworkLocked(id store.EntityID, slot string) bool {
	if !ValidSlot(slot) {
		return false
	}
	_, locked := readSlotLock(s.EntityArtworkPath(id, slot))
	return locked
}

// ImportManualArtwork stores operator-picked artwork bytes in a Media slot.
// A manual pick outranks every lock (ADR-0072), so unlike ImportArtwork it
// replaces locked local artwork. The lock marker is kept, so a sidecar does
// not take the slot back while the operator owns it; RevertManualArtwork
// re-imports it.
func (s *Service) ImportManualArtwork(ctx context.Context, id store.MediaID, slot string, data []byte) error {
	s.manualArtworkMu.Lock()
	defer s.manualArtworkMu.Unlock()
	_, err := s.importMediaArtwork(ctx, id, slot, data, false, nil)
	return err
}

// WithManualArtworkLock serializes a prepared pick and any rollback with
// other writers of the artwork directory.
func (s *Service) WithManualArtworkLock(ctx context.Context, id store.MediaID, slot string, apply func() error) error {
	if !ValidSlot(slot) {
		return os.ErrNotExist
	}
	s.manualArtworkMu.Lock()
	defer s.manualArtworkMu.Unlock()
	dst := s.ArtworkPath(id, slot)
	unlock, err := s.lockDerivative(ctx, filepath.Dir(dst))
	if err != nil {
		return err
	}
	defer unlock()
	defer s.versions.forgetDir(filepath.Dir(dst))
	return apply()
}

// manualArtworkScratch is private to a pin and is removed before any live slot
// files change. Start-up also removes scratch left by an interrupted process.
func (s *Service) manualArtworkScratch() string {
	return filepath.Join(s.dir, ".manual-artwork-scratch")
}

func (s *Service) normalizeManualArtwork(ctx context.Context, slot string, data []byte) (_ []byte, err error) {
	if s.scaler == nil {
		return data, nil
	}
	root := s.manualArtworkScratch()
	dir, err := os.MkdirTemp(root, "image-")
	if err != nil {
		return nil, err
	}
	defer func() {
		err = errors.Join(err, os.RemoveAll(dir), syncDir(root))
	}()
	src := filepath.Join(dir, "source")
	if err := os.WriteFile(src, data, 0o600); err != nil {
		return nil, err
	}
	dst := filepath.Join(dir, "normalized"+slotExt(slot))
	if err := s.scaler.ScaleImage(ctx, src, posterWidth, dst); err != nil {
		return nil, err
	}
	return os.ReadFile(dst) // #nosec G304 -- server-created path in the private scratch directory.
}

// CleanInterruptedManualArtwork clears plaintext scratch before artwork
// writers or encrypted Library reconciliation can start.
func (s *Service) CleanInterruptedManualArtwork() error {
	dataDir := filepath.Dir(s.dir)
	// Earlier development builds also left scratch in the cache and data roots.
	for _, dir := range []string{
		s.manualArtworkScratch(),
		filepath.Join(dataDir, "cache", "manual-artwork-staging"),
		filepath.Join(dataDir, "artwork-publications"),
	} {
		if err := os.RemoveAll(dir); err != nil {
			return fmt.Errorf("remove manual artwork normalization scratch: %w", err)
		}
	}
	return nil
}

// ManualArtworkCurrent reports whether a repeat upload still has a usable
// manual slot. The caller holds the artwork directory lock.
func (s *Service) ManualArtworkCurrent(id store.MediaID, slot string) bool {
	dst := s.ArtworkPath(id, slot)
	return nonEmptyRegularFile(dst) && regularFileExists(manualMarkerPath(dst))
}

// ApplyAuthorizedManualArtwork normalizes and installs a manual pick under
// the artwork and catalog writers. On error the caller can restore the prior
// slot from memory before releasing either lock.
func (s *Service) ApplyAuthorizedManualArtwork(ctx context.Context, id store.MediaID, slot string, data []byte) (func() error, error) {
	dst := s.ArtworkPath(id, slot)
	scratch := s.manualArtworkScratch()
	rollback, err := snapshotManualArtwork(dst, slot, scratch)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(scratch, 0o700); err != nil {
		return nil, err
	}
	data, err = s.normalizeManualArtwork(ctx, slot, data)
	if err != nil {
		return nil, fmt.Errorf("normalizing imported artwork for %s: %w", id, err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return nil, err
	}
	if err := writeAtomicFileInDir(scratch, dst, data, nil); err != nil {
		return rollback, err
	}
	if err := s.invalidateImportedArtwork(dst, slot); err != nil {
		return rollback, err
	}
	if err := removeProvenanceMarkers(dst); err != nil {
		return rollback, err
	}
	for _, marker := range []string{manualMarkerPath(dst), importedMarkerPath(dst)} {
		if err := writeAtomicFile(marker, nil, nil); err != nil {
			return rollback, err
		}
	}
	return rollback, syncDir(s.dir)
}

// snapshotManualArtwork keeps the files that a pin can change in memory.
// An obstructed slot is refused before any of its files are replaced.
func snapshotManualArtwork(dst, slot, scratch string) (func() error, error) {
	type savedFile struct {
		path string
		data []byte
		info os.FileInfo
	}
	var files []savedFile
	for _, original := range []string{dst, legacyOverlayPath(dst)} {
		if original == "" {
			continue
		}
		paths := []string{original, lockMarkerPath(original), manualMarkerPath(original),
			importedMarkerPath(original), generatedMarkerPath(original), embeddedMarkerPath(original)}
		for bucket := range bucketWidths {
			paths = append(paths, filepath.Join(filepath.Dir(original), slot+"."+bucket+filepath.Ext(original)))
		}
		for _, path := range paths {
			info, err := os.Lstat(path)
			if errors.Is(err, os.ErrNotExist) {
				files = append(files, savedFile{path: path})
				continue
			}
			if err != nil {
				return nil, err
			}
			if !info.Mode().IsRegular() {
				return nil, &os.PathError{Op: "snapshot artwork", Path: path, Err: os.ErrInvalid}
			}
			data, err := os.ReadFile(path) // #nosec G304 -- server-derived paths beneath the artwork root.
			if err != nil {
				return nil, err
			}
			files = append(files, savedFile{path: path, data: data, info: info})
		}
	}
	return func() error {
		var errs []error
		for _, file := range files {
			if file.info == nil {
				if err := os.Remove(file.path); err != nil && !errors.Is(err, os.ErrNotExist) {
					errs = append(errs, err)
				}
				continue
			}
			if err := writeAtomicFileInDir(scratch, file.path, file.data, nil); err != nil {
				errs = append(errs, err)
				continue
			}
			mtime := file.info.ModTime()
			errs = append(errs, os.Chtimes(file.path, mtime, mtime))
		}
		return errors.Join(append(errs, syncDir(filepath.Dir(dst)))...)
	}, nil
}

// RevertManualArtwork gives a Media slot back from an operator pick. When the
// slot's lock marker names a local sidecar inside one of the Media's Library
// roots, that sidecar is imported again at once. Otherwise, or when the
// re-import fails, the slot file and its markers are removed so the next
// refresh, embedded cover or frame grab fills the slot. The picked bytes stay
// recoverable as an artwork candidate.
func (s *Service) RevertManualArtwork(ctx context.Context, id store.MediaID, slot string) error {
	if !ValidSlot(slot) {
		return fmt.Errorf("unknown artwork slot %q", slot)
	}
	dst := s.ArtworkPath(id, slot)
	if lock, locked := readSlotLock(dst); locked && lock.Source == SourceLocal && lock.Path != "" {
		if root := s.sidecarRoot(ctx, id, lock.Path); root != "" {
			// Removing only the slot file keeps the marker, so importLocal
			// sees a missing slot and imports the sidecar again.
			if err := s.removeSlotFiles(ctx, dst, false); err != nil {
				return err
			}
			if _, err := s.ImportLocalArtwork(ctx, id, slot, root, lock.Path); err == nil {
				return nil
			}
		}
	}
	return s.removeSlotFiles(ctx, dst, true)
}

// sidecarRoot returns the Media's Library root that contains path, or "".
func (s *Service) sidecarRoot(ctx context.Context, id store.MediaID, path string) string {
	if s.store == nil || !filepath.IsAbs(path) {
		return ""
	}
	libraryID, err := s.store.MediaLibraryID(ctx, id)
	if err != nil {
		return ""
	}
	roots, err := s.store.LibraryRoots(ctx, libraryID)
	if err != nil {
		return ""
	}
	for _, root := range roots {
		if rel, err := filepath.Rel(root, path); err == nil && filepath.IsAbs(root) && filepath.IsLocal(rel) {
			return root
		}
	}
	return ""
}

// removeSlotFiles removes a slot file and its generated marker and, when
// markers is set, its lock markers too.
func (s *Service) removeSlotFiles(ctx context.Context, dst string, markers bool) error {
	unlock, err := s.lockDerivative(ctx, filepath.Dir(dst))
	if err != nil {
		return err
	}
	defer unlock()
	paths := []string{dst}
	if markers {
		paths = append(paths, slotLockMarker(dst), lockMarkerPath(dst))
	}
	for _, path := range paths {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return removeProvenanceMarkers(dst)
}

// ImportLocalArtwork imports a curated sidecar image file into a Media slot
// and locks the slot with source local. It reports whether the slot changed:
// an unchanged sidecar (same path, size and modification time as the lock
// marker, with the slot file still present) is a no-op. Sealed and Encrypted
// Libraries import nothing and get no marker (ADR-0045). The sidecar must be
// an absolute path inside the absolute library root, it is opened through
// that root so no symlink can lead outside it, the file itself must be a
// regular file (a symlink is refused) within the size cap, and its bytes must
// be a JPEG, PNG or WebP image.
func (s *Service) ImportLocalArtwork(ctx context.Context, id store.MediaID, slot, root, path string) (bool, error) {
	if !ValidSlot(slot) {
		return false, fmt.Errorf("unknown artwork slot %q", slot)
	}
	if s.isSealed(ctx, id) || s.isEncrypted(ctx, id) {
		return false, nil
	}
	var operatorOwned func() (bool, error)
	if s.store != nil {
		operatorOwned = func() (bool, error) { return s.store.ArtworkSlotManual(ctx, id, slot) }
	}
	changed, err := s.importLocal(ctx, s.ArtworkPath(id, slot), string(id), slot, root, path, operatorOwned)
	if err == nil && slot == SlotPoster {
		s.ClearImportedAudioThumb(ctx, id)
	}
	return changed, err
}

// ClearImportedAudioThumb removes an unlocked, non-manual provider-imported
// thumb on an audio Media when its poster slot holds local or embedded artwork,
// so thumb lookups fall back to the winning poster instead of serving stale
// Cover Art Archive imagery.
func (s *Service) ClearImportedAudioThumb(ctx context.Context, id store.MediaID) {
	if s.store == nil || !s.IsImportedArtwork(id, SlotThumb) {
		return
	}
	dst := s.ArtworkPath(id, SlotThumb)
	unlock, err := s.lockDerivative(ctx, filepath.Dir(dst))
	if err != nil {
		return
	}
	defer unlock()
	s.clearImportedAudioThumbLocked(ctx, id)
}

// clearImportedAudioThumbLocked runs with the Media's artwork directory lock held.
func (s *Service) clearImportedAudioThumbLocked(ctx context.Context, id store.MediaID) {
	if s.store == nil {
		return
	}
	dst := s.ArtworkPath(id, SlotThumb)
	if _, locked := readSlotLock(dst); locked || regularFileExists(manualMarkerPath(dst)) || !regularFileExists(importedMarkerPath(dst)) {
		return
	}
	media, err := s.store.Media(ctx, id, store.LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil || media.Class != store.MediaClassAudio {
		return
	}
	manual, err := s.store.ArtworkSlotManual(ctx, id, SlotThumb)
	if err != nil || manual {
		return
	}
	_ = os.Remove(dst)
	_ = removeProvenanceMarkers(dst)
	for bucket := range bucketWidths {
		_ = os.Remove(filepath.Join(filepath.Dir(dst), SlotThumb+"."+bucket+filepath.Ext(dst)))
	}
	s.versions.forget(dst)
}

// ReleaseLocalArtwork removes a Media slot's local lock when no sidecar
// matches the slot any more. observedAt is when the caller looked for
// sidecars: a lock written at or after it is kept, so a stale caller cannot
// unlock artwork a newer import just locked. The artwork itself stays; later
// scrapes may replace it again.
func (s *Service) ReleaseLocalArtwork(ctx context.Context, id store.MediaID, slot string, observedAt time.Time) error {
	if !ValidSlot(slot) {
		return fmt.Errorf("unknown artwork slot %q", slot)
	}
	return s.releaseLocal(ctx, s.ArtworkPath(id, slot), observedAt)
}

// ImportEntityLocalArtwork is ImportLocalArtwork for an Entity slot, used for
// ordered container artwork. The Entity's Library gates it the same way and a
// lookup failure fails closed. A local poster is the Entity's own, so like
// ImportEntityPoster it clears the inherited mark and the sweep leaves it
// alone.
func (s *Service) ImportEntityLocalArtwork(ctx context.Context, id store.EntityID, slot, root, path string) (bool, error) {
	if !ValidSlot(slot) {
		return false, fmt.Errorf("unknown artwork slot %q", slot)
	}
	if s.entityProtected(ctx, id) {
		return false, nil
	}
	dst := s.EntityArtworkPath(id, slot)
	if slot != SlotPoster {
		return s.importLocal(ctx, dst, string(id), slot, root, path, nil)
	}
	s.entityPosterMu.Lock()
	defer s.entityPosterMu.Unlock()
	changed, err := s.importLocal(ctx, dst, string(id), slot, root, path, nil)
	if err != nil {
		return changed, err
	}
	if err := os.Remove(inheritedMarkerPath(dst)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return changed, err
	}
	return changed, nil
}

// ReleaseEntityLocalArtwork is ReleaseLocalArtwork for an Entity slot.
func (s *Service) ReleaseEntityLocalArtwork(ctx context.Context, id store.EntityID, slot string, observedAt time.Time) error {
	if !ValidSlot(slot) {
		return fmt.Errorf("unknown artwork slot %q", slot)
	}
	return s.releaseLocal(ctx, s.EntityArtworkPath(id, slot), observedAt)
}

// entityProtected reports whether the Entity's Library is Sealed or Encrypted,
// failing closed when the Library cannot be resolved.
func (s *Service) entityProtected(ctx context.Context, id store.EntityID) bool {
	if s.sealed == nil && s.encrypted == nil {
		return false
	}
	entity, err := s.store.Entity(ctx, id, store.LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		return true
	}
	return (s.sealed != nil && s.sealed(entity.LibraryID)) || (s.encrypted != nil && s.encrypted(entity.LibraryID))
}

// importLocal imports one sidecar into the slot file dst and locks it with
// source local, unless the sidecar is unchanged since the last import.
// operatorOwned, when set, is asked before a changed sidecar is imported: an
// operator pick (store.ArtworkSlotManual) outranks a sidecar until the
// operator reverts it, so the slot is left alone.
func (s *Service) importLocal(ctx context.Context, dst, owner, slot, root, src string, operatorOwned func() (bool, error)) (bool, error) {
	if !filepath.IsAbs(root) || !filepath.IsAbs(src) {
		return false, fmt.Errorf("local artwork path %q or root %q is not absolute", src, root)
	}
	rel, err := filepath.Rel(root, src)
	if err != nil || !filepath.IsLocal(rel) {
		return false, fmt.Errorf("local artwork %q is outside the library root", src)
	}
	libraryRoot, err := os.OpenRoot(root)
	if err != nil {
		return false, err
	}
	defer libraryRoot.Close()
	info, err := libraryRoot.Lstat(rel)
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("local artwork %q is not a regular file", src)
	}
	if info.Size() == 0 || info.Size() > maxLocalArtworkBytes {
		return false, fmt.Errorf("local artwork %q has unsupported size %d", src, info.Size())
	}
	unlock, err := s.lockDerivative(ctx, filepath.Dir(dst))
	if err != nil {
		return false, err
	}
	defer unlock()
	want := slotLock{Source: SourceLocal, Path: src, Size: info.Size(), ModTimeNS: info.ModTime().UnixNano()}
	current, hadLock := readSlotLock(dst)
	if hadLock && current == want && nonEmptyRegularFile(dst) && !regularFileExists(generatedMarkerPath(dst)) {
		return false, nil
	}
	if operatorOwned != nil {
		if owned, err := operatorOwned(); err != nil || owned {
			return false, err
		}
	}
	data, err := readLocalImage(libraryRoot, rel, src, info)
	if err != nil {
		return false, err
	}
	// Lock before publishing: a pending marker (no size or time, so it never
	// matches a sidecar) protects the slot if the import is interrupted, and
	// the next rescan retries it.
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return false, err
	}
	if err := writeSlotLock(dst, slotLock{Source: SourceLocal, Path: src}); err != nil {
		return false, err
	}
	if err := s.importArtwork(ctx, dst, owner, slot, data); err != nil {
		if !hadLock {
			_ = os.Remove(lockMarkerPath(dst))
		}
		return false, err
	}
	s.recordDominantColor(dst, slot)
	if err := removeProvenanceMarkers(dst); err != nil {
		return false, err
	}
	if err := writeSlotLock(dst, want); err != nil {
		return false, err
	}
	return true, nil
}

func writeSlotLock(dst string, lock slotLock) error {
	marker, err := json.Marshal(lock)
	if err != nil {
		return err
	}
	return writeAtomicFile(lockMarkerPath(dst), marker, nil)
}

func (s *Service) releaseLocal(ctx context.Context, dst string, observedAt time.Time) error {
	unlock, err := s.lockDerivative(ctx, filepath.Dir(dst))
	if err != nil {
		return err
	}
	defer unlock()
	current, ok := readSlotLock(dst)
	if !ok || current.Source != SourceLocal || !localLockPredates(dst, observedAt) {
		return nil
	}
	return removeLocalLock(dst)
}

func localLockPredates(dst string, observedAt time.Time) bool {
	// A lock written after the caller looked for sidecars belongs to a newer
	// import the caller never saw.
	info, err := os.Stat(slotLockMarker(dst))
	return err == nil && info.ModTime().Before(observedAt)
}

func removeLocalLock(dst string) error {
	if err := os.Remove(slotLockMarker(dst)); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return syncDir(filepath.Dir(dst))
}

// readLocalImage reads a sidecar through the library root, so no path
// component can resolve outside it, and checks that the opened file is the
// regular file the Lstat saw rather than one swapped in afterwards.
func readLocalImage(libraryRoot *os.Root, rel, src string, lstat os.FileInfo) ([]byte, error) {
	file, err := libraryRoot.Open(rel)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(lstat, opened) {
		return nil, fmt.Errorf("local artwork %q changed while it was read", src)
	}
	data, err := io.ReadAll(io.LimitReader(file, maxLocalArtworkBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data) > maxLocalArtworkBytes {
		return nil, fmt.Errorf("local artwork %q has unsupported size %d", src, len(data))
	}
	if !isLocalImageFormat(data) {
		return nil, fmt.Errorf("local artwork %q is not a JPEG, PNG or WebP image", src)
	}
	return data, nil
}

// isLocalImageFormat accepts only the JPEG, PNG and WebP signatures.
func isLocalImageFormat(data []byte) bool {
	switch {
	case len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF:
		return true
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return true
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return true
	}
	return false
}
