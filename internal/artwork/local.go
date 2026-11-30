package artwork

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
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
	// Digest is the SHA-256 of the poster this sidecar published. The marker
	// speaks for the active poster only while the poster still verifies
	// against it.
	Digest string `json:"digest,omitempty"`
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
	_, err := s.importMediaArtwork(ctx, id, slot, data, false, nil)
	return err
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
	owner, err := s.importOwner(ctx, id)
	if errors.Is(err, store.ErrArtworkProtected) {
		return nil
	}
	if err != nil {
		return err
	}
	unlock, err := s.lockMediaArtwork(ctx, id)
	if err != nil {
		return err
	}
	defer unlock()
	return s.revertManualArtworkLocked(ctx, id, owner, slot)
}

func (s *Service) revertManualArtworkLocked(ctx context.Context, id store.MediaID, owner store.LibraryID, slot string) error {
	dst := s.ArtworkPath(id, slot)
	guard := func(use func() error) error {
		return s.store.WithPlaintextMediaArtwork(ctx, id, owner, use)
	}
	var lock slotLock
	if err := guard(func() error {
		lock, _ = readSlotLock(dst)
		return nil
	}); err != nil {
		return err
	}
	if lock.Source == SourceLocal && lock.Path != "" {
		if root := s.sidecarRoot(ctx, owner, lock.Path); root != "" {
			if changed, err := s.importLocalLocked(ctx, dst, string(id), slot, root, lock.Path, nil, guard, true); err == nil && changed {
				return nil
			}
		}
	}
	return guard(func() error {
		for _, path := range []string{dst, legacyOverlayPath(dst)} {
			if path == "" {
				continue
			}
			for _, member := range []string{path, lockMarkerPath(path), dominantColorPath(path), path + ".source-fingerprint"} {
				if err := os.Remove(member); err != nil && !errors.Is(err, os.ErrNotExist) {
					return err
				}
			}
			if err := removeProvenanceMarkers(path); err != nil {
				return err
			}
			for bucket := range bucketWidths {
				member := filepath.Join(filepath.Dir(path), slot+"."+bucket+filepath.Ext(path))
				if err := os.Remove(member); err != nil && !errors.Is(err, os.ErrNotExist) {
					return err
				}
			}
			s.versions.forget(path)
		}
		err := syncDir(filepath.Dir(dst))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	})
}

// sidecarRoot returns the Media's Library root that contains path, or "".
func (s *Service) sidecarRoot(ctx context.Context, libraryID store.LibraryID, path string) string {
	if s.store == nil || !filepath.IsAbs(path) {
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
	owner, err := s.importOwner(ctx, id)
	if errors.Is(err, store.ErrArtworkProtected) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	ctx = store.WithArtworkOwner(ctx, owner)
	guard := func(use func() error) error {
		return s.store.WithPlaintextMediaArtwork(ctx, id, owner, use)
	}
	var operatorOwned func() (bool, error)
	if s.store != nil {
		operatorOwned = func() (bool, error) { return s.store.ArtworkSlotManual(ctx, id, slot) }
	}
	var changed bool
	err = s.WithMediaArtworkMutation(ctx, id, func(ctx context.Context) error {
		var err error
		changed, err = s.importLocalLocked(ctx, s.ArtworkPath(id, slot), string(id), slot, root, path, operatorOwned, guard, false)
		return err
	})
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
	unlock, err := s.lockMediaArtwork(ctx, id)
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
	owner := store.ExpectedArtworkOwner(ctx)
	if owner == "" {
		owner = media.LibraryID
	}
	_ = s.store.WithPlaintextMediaArtwork(ctx, id, owner, func() error {
		_ = os.Remove(dst)
		_ = removeProvenanceMarkers(dst)
		for bucket := range bucketWidths {
			_ = os.Remove(filepath.Join(filepath.Dir(dst), SlotThumb+"."+bucket+filepath.Ext(dst)))
		}
		s.versions.forget(dst)
		return nil
	})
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
	owner, err := s.importOwner(ctx, id)
	if errors.Is(err, store.ErrArtworkProtected) {
		return nil
	}
	if err != nil {
		return err
	}
	ctx = store.WithArtworkOwner(ctx, owner)
	return s.WithMediaArtworkMutation(ctx, id, func(ctx context.Context) error {
		return s.releaseLocal(ctx, s.ArtworkPath(id, slot), observedAt, func(use func() error) error {
			return s.store.WithPlaintextMediaArtwork(ctx, id, owner, use)
		})
	})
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
	guard := s.entityArtworkGuard(ctx, id)
	if slot != SlotPoster {
		changed, err := s.importLocal(ctx, dst, string(id), slot, root, path, nil, guard)
		if errors.Is(err, store.ErrArtworkProtected) {
			return false, nil
		}
		return changed, err
	}
	s.entityPosterMu.Lock()
	defer s.entityPosterMu.Unlock()
	changed, err := s.importLocal(ctx, dst, string(id), slot, root, path, nil, guard)
	if errors.Is(err, store.ErrArtworkProtected) {
		return false, nil
	}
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
	return s.releaseLocal(ctx, s.EntityArtworkPath(id, slot), observedAt, unguardedArtwork)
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
func unguardedArtwork(use func() error) error { return use() }

func (s *Service) importLocal(ctx context.Context, dst, owner, slot, root, src string, operatorOwned func() (bool, error), guard func(func() error) error) (bool, error) {
	unlock, err := s.lockDerivative(ctx, filepath.Dir(dst))
	if err != nil {
		return false, err
	}
	defer unlock()
	return s.importLocalLocked(ctx, dst, owner, slot, root, src, operatorOwned, guard, false)
}

func (s *Service) importLocalLocked(ctx context.Context, dst, owner, slot, root, src string, operatorOwned func() (bool, error), guard func(func() error) error, force bool) (bool, error) {
	if !filepath.IsAbs(root) || !filepath.IsAbs(src) {
		return false, fmt.Errorf("local artwork path %q or root %q is not absolute", src, root)
	}
	rel, err := filepath.Rel(root, src)
	if err != nil || !filepath.IsLocal(rel) {
		return false, fmt.Errorf("local artwork %q is outside the library root", src)
	}
	if operatorOwned != nil {
		if owned, err := operatorOwned(); err != nil || owned {
			return false, err
		}
	}
	var want slotLock
	var data []byte
	var bind bool
	err = guard(func() error {
		libraryRoot, err := os.OpenRoot(root)
		if err != nil {
			return err
		}
		defer libraryRoot.Close()
		info, err := libraryRoot.Lstat(rel)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("local artwork %q is not a regular file", src)
		}
		if info.Size() == 0 || info.Size() > maxLocalArtworkBytes {
			return fmt.Errorf("local artwork %q has unsupported size %d", src, info.Size())
		}
		want = slotLock{Source: SourceLocal, Path: src, Size: info.Size(), ModTimeNS: info.ModTime().UnixNano()}
		// An unchanged sidecar never re-takes the slot, even from a later pick
		// that left its marker behind; the digest only matters to recovery.
		current, hadLock := readSlotLock(dst)
		legacy := current.Digest == ""
		current.Digest = ""
		if !force && hadLock && current == want && nonEmptyRegularFile(dst) && !regularFileExists(generatedMarkerPath(dst)) {
			if !legacy {
				return nil
			}
			// A pre-digest marker is bound below only if the active poster
			// is this sidecar's normalized image.
			bind = true
		}
		data, err = readLocalImage(libraryRoot, rel, src, info)
		return err
	})
	if err != nil || len(data) == 0 {
		return false, err
	}
	if bind {
		err = s.stageArtwork(ctx, dst, owner, data, func(staged []byte) error {
			return guard(func() error { return bindSlotLockDigest(dst, slot, want, artworkDigest(staged)) })
		})
		return false, err
	}
	err = s.stageArtwork(ctx, dst, owner, data, func(staged []byte) error {
		return guard(func() error {
			// A pending marker protects the slot if publication is interrupted.
			if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
				return err
			}
			if err := writeSlotLock(dst, slotLock{Source: SourceLocal, Path: src}); err != nil {
				return err
			}
			if err := s.publishArtwork(staged, dst, slot); err != nil {
				return err
			}
			s.recordDominantColor(dst, slot)
			if err := removeProvenanceMarkers(dst); err != nil {
				return err
			}
			want.Digest = artworkDigest(staged)
			return writeSlotLock(dst, want)
		})
	})
	return err == nil, err
}

func writeSlotLock(dst string, lock slotLock) error {
	marker, err := json.Marshal(lock)
	if err != nil {
		return err
	}
	return writeAtomicFile(lockMarkerPath(dst), marker)
}

func (s *Service) releaseLocal(ctx context.Context, dst string, observedAt time.Time, guard func(func() error) error) error {
	unlock, err := s.lockDerivative(ctx, filepath.Dir(dst))
	if err != nil {
		return err
	}
	defer unlock()
	return guard(func() error {
		current, ok := readSlotLock(dst)
		if !ok || current.Source != SourceLocal || !localLockPredates(dst, observedAt) {
			return nil
		}
		return removeLocalLock(dst)
	})
}

// bindSlotLockDigest gives a pre-digest marker for want a digest, so it
// either verifies the active poster or never speaks for it, and later
// discovery passes skip the unchanged sidecar instead of re-normalizing it
// (CORE-3764). digest is the sidecar's normalized image.
//
//   - The poster has that digest: the marker verifies it.
//   - A pick holds the poster (a manual marker, or a selection journal for
//     the slot with exactly the poster's bytes): the marker records the
//     sidecar's digest and so retires, and the pick's journal keeps its claim.
//   - Otherwise the sidecar is unchanged (size and mtime match) and nothing
//     else claims the poster, so it is this sidecar under an older
//     normalizer: the marker binds to the poster's digest. It stays
//     protected and is released when the sidecar goes away.
//
// An unreadable poster or any other marker is left alone. The marker keeps
// its mtime, which dates the import for release checks.
func bindSlotLockDigest(dst, slot string, want slotLock, digest string) error {
	current, ok := readSlotLock(dst)
	if !ok || current != want || regularFileExists(generatedMarkerPath(dst)) {
		return nil
	}
	active, err := fileDigest(dst)
	if err != nil {
		return nil
	}
	info, err := os.Stat(slotLockMarker(dst))
	if err != nil {
		return err
	}
	want.Digest = active
	if active != digest {
		// Unreadable pick evidence leaves the marker unbound, which holds
		// any journal, rather than binding it over a pick.
		held, err := posterHeldByPick(dst, slot, active)
		if err != nil {
			return err
		}
		if held {
			want.Digest = digest
		}
	}
	if err := writeSlotLock(dst, want); err != nil {
		return err
	}
	return os.Chtimes(slotLockMarker(dst), info.ModTime(), info.ModTime())
}

// posterHeldByPick reports positive evidence that a pick, not a sidecar,
// published the active poster: its manual marker, or a pending or retained
// selection journal for slot whose bytes are exactly the poster's. Only a
// missing journal directory or file counts as no evidence; any other read
// error is returned.
func posterHeldByPick(dst, slot, active string) (bool, error) {
	if regularFileExists(manualMarkerPath(dst)) {
		return true, nil
	}
	dir := filepath.Join(filepath.Dir(dst), selectionDir)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		name := strings.TrimSuffix(entry.Name(), appliedSelectionSuffix)
		owner, ok := strings.CutPrefix(name, slot+"-")
		if !ok || len(owner) != sha256.Size*2 || !entry.Type().IsRegular() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name())) // #nosec G304 -- slot journal is under the server-owned artwork directory.
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, err
		}
		// Recovery discards an unparseable journal, so it is no evidence.
		var record artworkSelection
		if json.Unmarshal(raw, &record) == nil && !record.Revert && artworkDigest(record.Data) == active {
			return true, nil
		}
	}
	return false, nil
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
