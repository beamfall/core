package artwork

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/beamfall/core/internal/store"
)

const (
	selectionDir           = ".artwork-selections"
	appliedSelectionSuffix = ".applied"
)

type artworkSelection struct {
	CandidateID string
	Manual      bool
	Revert      bool
	Data        []byte
}

type artworkDirectoryKey struct{ service *Service }

// WithMediaArtworkMutation keeps all writes to a Media's artwork directory
// serialized across the catalog and file portions of an operator mutation.
// The derived context is scoped to the synchronous callback.
func (s *Service) WithMediaArtworkMutation(ctx context.Context, id store.MediaID, use func(context.Context) error) error {
	dir := filepath.Dir(s.PosterPath(id))
	unlock, err := s.lockMediaArtwork(ctx, id)
	if err != nil {
		return err
	}
	defer unlock()
	ctx = context.WithValue(ctx, artworkDirectoryKey{s}, dir)
	return use(ctx)
}

func (s *Service) lockMediaArtwork(ctx context.Context, id store.MediaID) (func(), error) {
	dir := filepath.Dir(s.PosterPath(id))
	if ctx.Value(artworkDirectoryKey{s}) == dir {
		return func() {}, nil
	}
	unlock, err := s.lockDerivative(ctx, dir)
	if err != nil {
		return nil, err
	}
	if err := s.recoverArtworkSelections(ctx, id); err != nil {
		unlock()
		return nil, err
	}
	return unlock, nil
}

// WithArtworkPublication prepares one operator pick in memory. It writes a
// durable copy in the authorized Media's artwork directory before selecting
// the candidate in the catalog. The old active file stays intact until then.
func (s *Service) WithArtworkPublication(ctx context.Context, id store.MediaID, owner store.LibraryID, slot, sourceURL string, data []byte, manual bool, apply func(store.ArtworkFilePublication) error) error {
	if !ValidSlot(slot) {
		return store.ValidationError("unknown artwork slot")
	}
	release := s.store.HoldArtworkPublication()
	defer release()
	return s.WithMediaArtworkMutation(store.WithArtworkOwner(ctx, owner), id, func(ctx context.Context) error {
		dst := s.ArtworkPath(id, slot)
		path := artworkSelectionPath(filepath.Dir(dst), slot, owner)
		candidateID := store.ArtworkCandidateID(id, slot, strings.TrimSpace(sourceURL))
		if err := s.store.WithPlaintextMediaArtwork(ctx, id, owner, nil); err != nil {
			return err
		}
		current := regularFileExists(path+appliedSelectionSuffix) && hasArtworkSelection(dst, candidateID, "")
		return apply(store.ArtworkFilePublication{
			Stage: func() (func() error, error) {
				if _, err := s.importOwner(ctx, id); err != nil {
					return nil, err
				}
				if err := s.store.WithPlaintextMediaArtwork(ctx, id, owner, func() error {
					if lock, locked := readSlotLock(dst); !manual && locked {
						return &SlotLockedError{Slot: slot, Source: lock.Source}
					}
					return nil
				}); err != nil {
					return nil, err
				}
				abort := func() error { return discardArtworkSelection(path) }
				err := s.stageArtwork(ctx, dst, string(id), data, func(staged []byte) error {
					return s.store.WithPlaintextMediaArtwork(ctx, id, owner, func() error {
						record := artworkSelection{CandidateID: candidateID, Manual: manual, Data: staged}
						return writeArtworkSelection(path, record)
					})
				})
				return abort, err
			},
			Finish: func() error {
				return s.recoverArtworkSelection(context.WithoutCancel(ctx), id, owner, slot, path, false)
			},
			NeedsWrite: !current,
		})
	})
}

// WithArtworkRevert records the file operation before clearing the durable
// selection. Recovery can complete the revert if the process stops between
// clearing the catalog and removing or replacing the active artwork.
func (s *Service) WithArtworkRevert(ctx context.Context, id store.MediaID, owner store.LibraryID, slot string, clear func(context.Context) error) error {
	if !ValidSlot(slot) {
		return store.ValidationError("unknown artwork slot")
	}
	release := s.store.HoldArtworkPublication()
	defer release()
	ctx = store.WithArtworkOwner(ctx, owner)
	return s.WithMediaArtworkMutation(ctx, id, func(ctx context.Context) error {
		path := artworkSelectionPath(filepath.Dir(s.ArtworkPath(id, slot)), slot, owner)
		err := s.store.WithPlaintextMediaArtwork(ctx, id, owner, func() error {
			return writeArtworkSelection(path, artworkSelection{Revert: true})
		})
		if errors.Is(err, store.ErrArtworkProtected) {
			// Encrypted Libraries have no plaintext file to revert.
			return clear(ctx)
		}
		if err != nil {
			return err
		}
		if err := clear(ctx); err != nil {
			// The refreshed lock read can fail after the clear commits.
			return err
		}
		return s.recoverArtworkSelection(context.WithoutCancel(ctx), id, owner, slot, path, false)
	})
}

func artworkSelectionPath(dir, slot string, owner store.LibraryID) string {
	sum := sha256.Sum256([]byte(owner))
	return filepath.Join(dir, selectionDir, slot+"-"+hex.EncodeToString(sum[:]))
}

func writeArtworkSelection(path string, record artworkSelection) error {
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := writeAtomicFile(path, raw); err != nil {
		return err
	}
	// A new Media directory or journal directory must survive along with
	// its staged member before the catalog can select the publication.
	mediaDir := filepath.Dir(filepath.Dir(path))
	artworkDir := filepath.Dir(mediaDir)
	return errors.Join(syncDir(mediaDir), syncDir(artworkDir), syncDir(filepath.Dir(artworkDir)))
}

func (s *Service) recoverArtworkSelections(ctx context.Context, id store.MediaID) error {
	dir := filepath.Dir(s.PosterPath(id))
	entries, err := os.ReadDir(filepath.Join(dir, selectionDir))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if len(entries) == 0 {
		return s.restoreUploadedPoster(ctx, id, "")
	}
	owner, err := s.store.MediaLibrary(ctx, id)
	if err != nil {
		return err
	}
	if expected := store.ExpectedArtworkOwner(ctx); expected != "" && expected != owner {
		return store.ValidationError("media not found")
	}
	slots := make(map[string]string, len(KnownSlots))
	for _, slot := range KnownSlots {
		slots[artworkSelectionPath(dir, slot, owner)] = slot
	}
	// ReadDir sorts by name, so pending changes settle before any retained
	// selection for the same slot is considered for restoration.
	for _, entry := range entries {
		path := filepath.Join(dir, selectionDir, entry.Name())
		journal, applied := strings.CutSuffix(path, appliedSelectionSuffix)
		if slot, ok := slots[journal]; ok {
			if err := s.recoverArtworkSelection(ctx, id, owner, slot, path, applied); err != nil {
				return err
			}
			continue
		}
		if err := s.store.WithPlaintextMediaArtwork(ctx, id, owner, func() error {
			return discardArtworkSelection(path)
		}); err != nil {
			return err
		}
	}
	return s.restoreUploadedPoster(ctx, id, owner)
}

// restoreUploadedPoster covers uploads pinned before applied journals were
// retained. Normalize outside the catalog writer and recheck the selection
// and its owner before storing or publishing the result.
func (s *Service) restoreUploadedPoster(ctx context.Context, id store.MediaID, owner store.LibraryID) error {
	dst := s.PosterPath(id)
	dir := filepath.Dir(dst)
	if _, err := os.Stat(filepath.Join(dir, uploadedCandidateDir)); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if owner == "" {
		var err error
		owner, err = s.store.MediaLibrary(ctx, id)
		if err != nil {
			return err
		}
	}
	path := artworkSelectionPath(dir, SlotPoster, owner) + appliedSelectionSuffix
	if regularFileExists(path) {
		return nil
	}
	var selectedID, selectedSource string
	err := s.store.WithArtworkSelection(ctx, id, owner, SlotPoster, func(candidateID, sourceURL string, manual bool) error {
		if manual && candidateID != "" && IsUploadedSource(sourceURL) {
			selectedID, selectedSource = candidateID, sourceURL
		}
		return nil
	})
	if err != nil || selectedID == "" {
		return err
	}
	if hasArtworkSelection(dst, selectedID, "") || intactLegacyUploadedPoster(dst) {
		return nil
	}
	original, err := s.UploadedCandidate(id, selectedSource)
	if errors.Is(err, ErrUploadedCandidateMissing) {
		return nil
	}
	if err != nil {
		return err
	}
	ifStillSelected := func(use func() error) error {
		return s.store.WithArtworkSelection(ctx, id, owner, SlotPoster, func(candidateID, sourceURL string, manual bool) error {
			if !manual || candidateID != selectedID || sourceURL != selectedSource {
				return nil
			}
			return use()
		})
	}
	err = s.stageArtwork(ctx, dst, string(id), original, func(staged []byte) error {
		record := artworkSelection{CandidateID: selectedID, Manual: true, Data: staged}
		digest := artworkDigest(staged)
		return ifStillSelected(func() error {
			if err := writeArtworkSelection(path, record); err != nil {
				return err
			}
			return s.publishArtworkSelection(dst, SlotPoster, record, digest)
		})
	})
	if !errors.Is(err, exec.ErrNotFound) {
		return err
	}
	slog.WarnContext(ctx, "deferring legacy uploaded poster repair", "media", id, "error", err)
	return ifStillSelected(func() error {
		// The durable catalog pin and its verified upload are the retry
		// record. Drop the unverified active file so inheritance cannot copy it.
		return discardArtworkSelection(dst)
	})
}

// Legacy imports wrote both provenance markers after publishing the poster.
// A newer poster may be an interrupted replacement with old markers left behind.
func intactLegacyUploadedPoster(dst string) bool {
	if _, err := os.Lstat(selectionMarkerPath(dst)); !errors.Is(err, os.ErrNotExist) || regularFileExists(generatedMarkerPath(dst)) {
		return false
	}
	poster, err := os.Stat(dst)
	if err != nil || !poster.Mode().IsRegular() || poster.Size() == 0 {
		return false
	}
	for _, path := range []string{manualMarkerPath(dst), importedMarkerPath(dst)} {
		marker, err := os.Stat(path)
		if err != nil || !marker.Mode().IsRegular() || marker.ModTime().Before(poster.ModTime()) {
			return false
		}
	}
	return true
}

func (s *Service) recoverArtworkSelection(ctx context.Context, id store.MediaID, owner store.LibraryID, slot, path string, applied bool) error {
	// The Media directory lock keeps the journal and active file stable while
	// checking them. Take the catalog writer only to recheck the decision and
	// settle any file changes it authorizes.
	raw, readErr := os.ReadFile(path) // #nosec G304 -- slot journal is under the server-owned artwork directory.
	var record artworkSelection
	if readErr == nil {
		readErr = json.Unmarshal(raw, &record)
	}
	dst := s.ArtworkPath(id, slot)
	var digest string
	var current bool
	if readErr == nil && !record.Revert {
		digest = artworkDigest(record.Data)
		current = applied && hasArtworkSelection(dst, record.CandidateID, digest)
	}

	var revert bool
	err := s.store.WithArtworkSelection(ctx, id, owner, slot, func(candidateID, _ string, manual bool) error {
		if errors.Is(readErr, os.ErrNotExist) {
			return nil
		}
		if readErr != nil {
			return readErr
		}
		if !applied && record.Revert && candidateID == "" && !manual {
			if err := discardArtworkSelection(path + appliedSelectionSuffix); err != nil {
				return err
			}
			revert = true
			return nil
		}
		if !record.Revert && manual && candidateID != "" && candidateID == record.CandidateID {
			if current {
				return nil
			}
			if err := s.publishArtworkSelection(dst, slot, record, digest); err != nil {
				return err
			}
			if applied {
				return nil
			}
			// Retain the committed bytes for eviction recovery. A staged
			// replacement can never overwrite them before its catalog commit.
			if err := os.Rename(path, path+appliedSelectionSuffix); err != nil {
				return err
			}
			return syncDir(filepath.Dir(path))
		}
		return discardArtworkSelection(path)
	})
	if err != nil || !revert {
		return err
	}
	if err := s.revertManualArtworkLocked(ctx, id, owner, slot); err != nil {
		return err
	}
	return discardArtworkSelection(path)
}

func (s *Service) publishArtworkSelection(dst, slot string, record artworkSelection, digest string) error {
	if err := s.publishArtwork(record.Data, dst, slot); err != nil {
		return err
	}
	s.recordDominantColor(dst, slot)
	if err := removeProvenanceMarkers(dst); err != nil {
		return err
	}
	if record.Manual {
		if err := writeAtomicFile(manualMarkerPath(dst), nil); err != nil {
			return err
		}
	}
	if err := writeAtomicFile(importedMarkerPath(dst), nil); err != nil {
		return err
	}
	return writeAtomicFile(selectionMarkerPath(dst), []byte(record.CandidateID+":"+digest))
}

func artworkDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func selectionMarkerPath(dst string) string { return dst + ".selection" }

// hasArtworkSelection verifies both the candidate and the published bytes.
// Eviction or replacement can leave a provenance marker behind.
func hasArtworkSelection(dst, candidateID, retainedDigest string) bool {
	marker, err := os.ReadFile(selectionMarkerPath(dst)) // #nosec G304 -- marker is under the server-owned artwork directory.
	if err != nil {
		return false
	}
	want, ok := strings.CutPrefix(string(marker), candidateID+":")
	if !ok || (retainedDigest != "" && want != retainedDigest) ||
		!nonEmptyRegularFile(dst) || regularFileExists(generatedMarkerPath(dst)) {
		return false
	}
	file, err := os.Open(dst) // #nosec G304 -- slot is under the server-owned artwork directory.
	if err != nil {
		return false
	}
	defer file.Close()
	hash := sha256.New()
	_, err = io.Copy(hash, file)
	return err == nil && want == hex.EncodeToString(hash.Sum(nil))
}

func discardArtworkSelection(path string) error {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return syncDir(filepath.Dir(path))
}

func deferArtworkRecovery(err error) bool {
	return errors.Is(err, store.ErrArtworkProtected) || errors.Is(err, store.ValidationError("media not found"))
}

// RecoverArtworkPublications attempts every journal at startup. Unavailable
// Media stay deferred until the next artwork access after restore or unseal.
func (s *Service) RecoverArtworkPublications(ctx context.Context) error {
	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var joined error
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		id := store.MediaID(entry.Name())
		err := s.WithMediaArtworkMutation(ctx, id, func(context.Context) error { return nil })
		if err != nil && !deferArtworkRecovery(err) {
			joined = errors.Join(joined, fmt.Errorf("media %s: %w", id, err))
		}
	}
	return joined
}

// FinishLibraryArtworkPublications drains the same journal before enabling
// encryption. If an owning Media is unavailable, leave both the journal and
// the Library backing intact so restore can reconcile it first.
func (s *Service) FinishLibraryArtworkPublications(ctx context.Context, owner store.LibraryID, ids []store.MediaID) error {
	ctx = store.WithArtworkOwner(ctx, owner)
	for _, id := range ids {
		unlock, err := s.lockMediaArtwork(ctx, id)
		if err != nil {
			return err
		}
		unlock()
	}
	return nil
}

// DiscardArtworkPublications removes interrupted plaintext staging while the
// store keeps the Media ineligible for plaintext writes.
func (s *Service) DiscardArtworkPublications(ids []store.MediaID) error {
	for _, id := range ids {
		dir := filepath.Dir(s.PosterPath(id))
		if err := os.RemoveAll(filepath.Join(dir, selectionDir)); err != nil {
			return err
		}
		for _, stagingDir := range []string{dir, filepath.Join(dir, uploadedCandidateDir)} {
			if err := discardArtworkTempFiles(stagingDir); err != nil {
				return err
			}
		}
	}
	return nil
}

func discardArtworkTempFiles(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".image-fingerprint-") {
			if err := discardArtworkSelection(filepath.Join(dir, entry.Name())); err != nil {
				return err
			}
		}
	}
	return syncDir(dir)
}
