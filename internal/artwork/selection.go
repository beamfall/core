package artwork

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/beamfall/core/internal/store"
)

const selectionDir = ".artwork-selections"

type artworkSelection struct {
	CandidateID string
	Manual      bool
	Revert      bool
	Data        []byte
}

type artworkDirectoryKey struct{}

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
	ctx = context.WithValue(ctx, artworkDirectoryKey{}, dir)
	return use(ctx)
}

func (s *Service) lockMediaArtwork(ctx context.Context, id store.MediaID) (func(), error) {
	dir := filepath.Dir(s.PosterPath(id))
	unlock, err := s.lockDerivative(ctx, dir)
	if err != nil {
		return nil, err
	}
	if ctx.Value(artworkDirectoryKey{}) != dir {
		if err := s.recoverArtworkSelections(ctx, id); err != nil {
			unlock()
			return nil, err
		}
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
	return s.WithMediaArtworkMutation(store.WithArtworkOwner(ctx, owner), id, func(ctx context.Context) error {
		dst := s.ArtworkPath(id, slot)
		path := artworkSelectionPath(filepath.Dir(dst), slot, owner)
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
						record := artworkSelection{CandidateID: store.ArtworkCandidateID(id, slot, sourceURL), Manual: manual, Data: staged}
						return writeArtworkSelection(path, record)
					})
				})
				return abort, err
			},
			Finish:     func() error { return s.recoverArtworkSelection(context.WithoutCancel(ctx), id, owner, slot, path) },
			NeedsWrite: !nonEmptyRegularFile(storedSlotPath(dst)),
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
			return errors.Join(err, discardArtworkSelection(path))
		}
		return s.recoverArtworkSelection(context.WithoutCancel(ctx), id, owner, slot, path)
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
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return nil
	}
	current, err := s.store.Media(ctx, id, store.LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil {
		return err
	}
	if expected := store.ExpectedArtworkOwner(ctx); expected != "" && expected != current.LibraryID {
		return store.ValidationError("media not found")
	}
	slots := make(map[string]string, len(KnownSlots))
	for _, slot := range KnownSlots {
		slots[artworkSelectionPath(dir, slot, current.LibraryID)] = slot
	}
	for _, entry := range entries {
		path := filepath.Join(dir, selectionDir, entry.Name())
		if slot, ok := slots[path]; ok {
			if err := s.recoverArtworkSelection(ctx, id, current.LibraryID, slot, path); err != nil {
				return err
			}
			continue
		}
		if err := s.store.WithPlaintextMediaArtwork(ctx, id, current.LibraryID, func() error {
			return discardArtworkSelection(path)
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) recoverArtworkSelection(ctx context.Context, id store.MediaID, owner store.LibraryID, slot, path string) error {
	var record artworkSelection
	err := s.store.WithPlaintextMediaArtwork(ctx, id, owner, func() error {
		raw, err := os.ReadFile(path) // #nosec G304 -- slot journal is under the server-owned artwork directory.
		if err != nil {
			return err
		}
		return json.Unmarshal(raw, &record)
	})
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if record.Revert {
		cleared, err := s.store.ArtworkRevertCommitted(ctx, id, owner, slot)
		if err != nil {
			return err
		}
		if cleared {
			if err := s.revertManualArtworkLocked(ctx, id, owner, slot); err != nil {
				return err
			}
		}
		return discardArtworkSelection(path)
	}
	return s.store.WithArtworkSelection(ctx, id, owner, slot, record.CandidateID, func(selected bool) error {
		if selected {
			dst := s.ArtworkPath(id, slot)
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
		}
		return discardArtworkSelection(path)
	})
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

// RecoverArtworkPublications materializes committed selections on startup,
// before workers or readers can act on the old active file.
func (s *Service) RecoverArtworkPublications(ctx context.Context) error {
	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		id := store.MediaID(entry.Name())
		err := s.WithMediaArtworkMutation(ctx, id, func(context.Context) error { return nil })
		if err != nil && !errors.Is(err, store.ErrArtworkProtected) &&
			!errors.Is(err, store.ValidationError("media not found")) {
			return err
		}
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
