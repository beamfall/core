package artwork

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/beamfall/core/internal/store"
)

const (
	selectionDir           = ".artwork-selections"
	appliedSelectionSuffix = ".applied"
	unverifiedPosterPrefix = ".unverified-poster-"
)

var errArtworkRepairDeferred = errors.New("artwork repair deferred")

type artworkSelection struct {
	CandidateID string
	// Publication is the identity the catalog commit records. Recovery
	// completes the file only while the catalog still holds it.
	Publication string
	// SourceDigest identifies the picked bytes before normalization, so a
	// changed image at the same URL is not taken as already published.
	SourceDigest string
	Manual       bool
	Revert       bool
	Data         []byte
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
	if err := s.recoverArtworkSelections(ctx, id); err != nil && !errors.Is(err, errArtworkRepairDeferred) {
		unlock()
		return nil, err
	}
	return unlock, nil
}

// WithArtworkPublication prepares one operator pick in memory. It writes a
// durable copy in the authorized Media's artwork directory before selecting
// the candidate in the catalog. The old active file stays intact until then.
//
// The Library and the caller's write scope bound to ctx are checked before
// the image is normalized, and normalization holds no lock: not the backing
// barrier, the Media's artwork lock or a catalog writer. Everything checked
// is checked again under those locks before the journal is written, and the
// catalog commit rechecks the slot the Store reserved.
func (s *Service) WithArtworkPublication(ctx context.Context, id store.MediaID, owner store.LibraryID, slot, sourceURL string, data []byte, manual bool, apply func(store.ArtworkFilePublication) error) error {
	if !ValidSlot(slot) {
		return store.ValidationError("unknown artwork slot")
	}
	ctx = store.WithArtworkOwner(ctx, owner)
	dst := s.ArtworkPath(id, slot)
	if err := s.store.WithPlaintextMediaArtwork(ctx, id, owner, nil); err != nil {
		return err
	}
	staged, err := s.normalizeArtwork(ctx, dst, string(id), data)
	if err != nil {
		return err
	}
	release := s.store.HoldArtworkPublication()
	defer release()
	return s.WithMediaArtworkMutation(ctx, id, func(ctx context.Context) error {
		path := artworkSelectionPath(filepath.Dir(dst), slot, owner)
		candidateID := store.ArtworkCandidateID(id, slot, strings.TrimSpace(sourceURL))
		if err := s.store.WithPlaintextMediaArtwork(ctx, id, owner, nil); err != nil {
			return err
		}
		publication, err := newPublicationID()
		if err != nil {
			return err
		}
		sourceDigest := artworkDigest(data)
		current := appliedSelectionCurrent(path+appliedSelectionSuffix, dst, candidateID, sourceDigest)
		return apply(store.ArtworkFilePublication{
			ID: publication,
			Stage: func() (func() error, error) {
				if _, err := s.importOwner(ctx, id); err != nil {
					return nil, err
				}
				var abort func() error
				err := s.store.WithPlaintextMediaArtwork(ctx, id, owner, func() error {
					if lock, locked := readSlotLock(dst); !manual && locked {
						return &SlotLockedError{Slot: slot, Source: lock.Source}
					}
					abort = func() error { return discardArtworkSelection(path) }
					record := artworkSelection{
						CandidateID: candidateID, Publication: publication, SourceDigest: sourceDigest,
						Manual: manual, Data: staged,
					}
					return writeArtworkSelection(path, record)
				})
				return abort, err
			},
			Finish: func() error {
				// The catalog committed this pick under the caller's scope.
				done := store.WithoutArtworkWriteFilter(context.WithoutCancel(ctx))
				return s.recoverArtworkSelection(done, id, owner, slot, path, false)
			},
			NeedsWrite: !current,
		})
	})
}

// WithArtworkRevert records the file operation before clearing the durable
// selection. Recovery can complete the revert if the process stops between
// clearing the catalog and removing or replacing the active artwork. clear
// must call journal only once the write is authorized, inside the catalog
// transaction that clears the selection.
func (s *Service) WithArtworkRevert(ctx context.Context, id store.MediaID, owner store.LibraryID, slot string, clear func(ctx context.Context, journal func() (string, error)) error) error {
	if !ValidSlot(slot) {
		return store.ValidationError("unknown artwork slot")
	}
	release := s.store.HoldArtworkPublication()
	defer release()
	ctx = store.WithArtworkOwner(ctx, owner)
	return s.WithMediaArtworkMutation(ctx, id, func(ctx context.Context) error {
		path := artworkSelectionPath(filepath.Dir(s.ArtworkPath(id, slot)), slot, owner)
		var journaled bool
		err := clear(ctx, func() (string, error) {
			revertID, err := newPublicationID()
			if err != nil {
				return "", err
			}
			journaled = true
			return revertID, writeArtworkSelection(path, artworkSelection{Publication: revertID, Revert: true})
		})
		if !journaled {
			// Refused, or an encrypted Library with no plaintext file.
			return err
		}
		// The commit or the refreshed lock read can fail after the journal
		// is written. Recovery settles the file from the durable decision.
		return errors.Join(err, s.recoverArtworkSelection(context.WithoutCancel(ctx), id, owner, slot, path, false))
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
		err := s.restoreUploadedPoster(ctx, id, "")
		if errors.Is(err, store.ErrArtworkProtected) {
			// Catalog-only operations can still run on encrypted Media.
			return nil
		}
		return err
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
	var unverified []string
	// ReadDir sorts by name, so pending changes settle before any retained
	// selection for the same slot is considered for restoration.
	for _, entry := range entries {
		path := filepath.Join(dir, selectionDir, entry.Name())
		if entry.IsDir() && strings.HasPrefix(entry.Name(), unverifiedPosterPrefix) {
			unverified = append(unverified, entry.Name())
			continue
		}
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
	if err := s.restoreUploadedPoster(ctx, id, owner); err != nil {
		return err
	}
	// A completed repair or a new catalog decision supersedes these copies.
	if len(unverified) > 0 {
		root, err := os.OpenRoot(s.dir)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		defer root.Close()
		for _, name := range unverified {
			if err := root.RemoveAll(filepath.Join(string(id), selectionDir, name)); err != nil {
				return err
			}
		}
		return syncDir(filepath.Join(dir, selectionDir))
	}
	return nil
}

// restoreUploadedPoster covers uploads pinned before applied journals were
// retained. A plain unlock leaves the upload applied and eligible for repair.
// Normalize outside the catalog writer and recheck the selection and its
// owner before storing or publishing the result.
func (s *Service) restoreUploadedPoster(ctx context.Context, id store.MediaID, owner store.LibraryID) error {
	dst := s.PosterPath(id)
	dir := filepath.Dir(dst)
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
	var selectedID, selectedSource, selectedPublication string
	err := s.store.WithArtworkSelection(ctx, id, owner, SlotPoster, func(sel store.ArtworkSlotSelection) error {
		// A completed sidecar import replaced the upload. A manual lock does
		// not say which image it pins, and an upload still active under a
		// stale sidecar lock needs no restore.
		if sel.CandidateID != "" && IsUploadedSource(sel.SourceURL) && sidecarState(dst) == sidecarNone {
			selectedID, selectedSource, selectedPublication = sel.CandidateID, sel.SourceURL, sel.Publication
		}
		return nil
	})
	if err != nil || selectedID == "" {
		return err
	}
	// The old provenance markers carry no candidate identity. An interrupted
	// upload can leave them next to a poster the catalog never selected.
	if hasArtworkSelection(dst, selectedID, "") {
		return nil
	}
	ifStillSelected := func(use func() error) error {
		return s.store.WithArtworkSelection(ctx, id, owner, SlotPoster, func(sel store.ArtworkSlotSelection) error {
			if sel.CandidateID != selectedID || sel.SourceURL != selectedSource || sel.Publication != selectedPublication {
				return nil
			}
			return use()
		})
	}
	original, err := s.UploadedCandidate(id, selectedSource)
	if err == nil {
		err = s.stageArtwork(ctx, dst, string(id), original, func(staged []byte) error {
			record := artworkSelection{CandidateID: selectedID, Publication: selectedPublication, Manual: true, Data: staged}
			digest := artworkDigest(staged)
			return ifStillSelected(func() error {
				if err := writeArtworkSelection(path, record); err != nil {
					return err
				}
				return s.publishArtworkSelection(dst, SlotPoster, record, digest)
			})
		})
	}
	if !errors.Is(err, exec.ErrNotFound) && !errors.Is(err, ErrUploadedCandidateMissing) {
		return err
	}
	return ifStillSelected(func() error {
		// The active file may be the only surviving copy. Keep it out of
		// serving and inheritance while retaining it for repair.
		if moveErr := holdUnverifiedPoster(dst); moveErr != nil {
			return moveErr
		}
		s.forgetPath(dst)
		slog.WarnContext(ctx, "deferring legacy uploaded poster repair", "media", id, "error", err)
		return fmt.Errorf("%w: %w", errArtworkRepairDeferred, err)
	})
}

// sidecarClaim says what a local sidecar lock marker proves about the active
// poster. Reading it never writes: only a guarded re-import may bind a
// pre-digest marker to the poster (see importLocalLocked).
type sidecarClaim int

const (
	// sidecarNone: no completed local import speaks for the active poster.
	sidecarNone sidecarClaim = iota
	// sidecarActive: the marker's digest verifies the active poster.
	sidecarActive
	// sidecarUnverified: a pre-digest marker whose sidecar may still exist,
	// or a poster that could not be read. Callers fail closed.
	sidecarUnverified
)

// sidecarState classifies the poster's local lock marker. A digest marker
// that a rename stripped or that survived a later pick never matches, so the
// journal or applied candidate wins.
func sidecarState(dst string) sidecarClaim {
	lock, ok := readSlotLock(dst)
	if !ok || lock.Source != SourceLocal || !nonEmptyRegularFile(dst) || regularFileExists(generatedMarkerPath(dst)) {
		return sidecarNone
	}
	if lock.Digest == "" {
		if lock.Size <= 0 || lock.Path == "" || legacySidecarGone(lock) {
			return sidecarNone
		}
		return sidecarUnverified
	}
	digest, err := fileDigest(dst)
	if err != nil {
		return sidecarUnverified
	}
	if lock.Digest == digest {
		return sidecarActive
	}
	return sidecarNone
}

// pendingSlotLock reports whether lock is the marker an interrupted local
// import leaves before it publishes, which names no completed sidecar.
func pendingSlotLock(lock slotLock) bool {
	return lock.Source == SourceLocal && lock.Digest == "" && lock.Size <= 0
}

// legacySidecarGone reports whether a completed pre-digest marker's sidecar
// no longer exists, so it no longer speaks for any poster. Only a missing
// path counts; any other Lstat failure leaves the marker in force.
func legacySidecarGone(lock slotLock) bool {
	if lock.Source != SourceLocal || lock.Digest != "" || lock.Size <= 0 || lock.Path == "" {
		return false
	}
	_, err := os.Lstat(lock.Path)
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

func fileDigest(path string) (string, error) {
	file, err := os.Open(path) // #nosec G304 -- slot is under the server-owned artwork directory.
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func holdUnverifiedPoster(dst string) error {
	if _, err := os.Lstat(dst); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	// A generated fallback is derived data, not the only copy of an upload.
	if regularFileExists(generatedMarkerPath(dst)) {
		return nil
	}
	dir := filepath.Dir(dst)
	journalDir := filepath.Join(dir, selectionDir)
	// Keep the first unverified copy; later sweeps must not add more.
	entries, err := os.ReadDir(journalDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), unverifiedPosterPrefix) {
			continue
		}
		_, err := os.Lstat(filepath.Join(journalDir, entry.Name(), filepath.Base(dst)))
		if err == nil {
			return nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if err := os.MkdirAll(journalDir, 0o700); err != nil {
		return err
	}
	holding, err := os.MkdirTemp(journalDir, unverifiedPosterPrefix)
	if err != nil {
		return err
	}
	defer os.Remove(holding) // Only an empty directory can be removed here.
	if err := errors.Join(syncDir(dir), syncDir(journalDir)); err != nil {
		return err
	}
	if err := os.Rename(dst, filepath.Join(holding, filepath.Base(dst))); err != nil {
		return err
	}
	return errors.Join(syncDir(holding), syncDir(dir))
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
	err := s.store.WithArtworkSelection(ctx, id, owner, slot, func(sel store.ArtworkSlotSelection) error {
		candidateID, publication, manual := sel.CandidateID, sel.Publication, sel.Manual
		if errors.Is(readErr, os.ErrNotExist) {
			return nil
		}
		if readErr != nil {
			return readErr
		}
		// Only a revert the catalog committed may remove the active file: a
		// refused commit rolls back the identity its journal names.
		if !applied && record.Revert && record.Publication != "" && sel.Revert == record.Publication &&
			candidateID == "" && !manual {
			if err := discardArtworkSelection(path + appliedSelectionSuffix); err != nil {
				return err
			}
			revert = true
			return nil
		}
		// An applied upload remains the poster after a plain unlock.
		uploadedPoster := slot == SlotPoster && IsUploadedSource(sel.SourceURL)
		// A local sidecar imported after the unlock replaced the upload. The
		// retained copy must not be republished over it. Only a verified
		// active selection means the sidecar lock is stale: a manual lock
		// taken after the import pins the sidecar, not the upload.
		// A pre-digest marker may name either image: hold the journal, and
		// republish nothing, until a guarded re-import verifies it.
		if applied && !record.Revert && uploadedPoster && !current {
			switch sidecarState(dst) {
			case sidecarActive:
				return discardArtworkSelection(path)
			case sidecarUnverified:
				return nil
			}
		}
		// Only the publication the catalog committed may be completed. A
		// pending journal must name it; a retained one names the commit that
		// was already verified, or "" for a pick made before identities.
		committed := candidateID != "" && candidateID == record.CandidateID &&
			publication == record.Publication && (applied || publication != "")
		if !record.Revert && (manual || uploadedPoster) && committed {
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

func newPublicationID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

// appliedSelectionCurrent reports whether the retained selection holds the
// same picked bytes and is still the verified active file.
func appliedSelectionCurrent(path, dst, candidateID, sourceDigest string) bool {
	raw, err := os.ReadFile(path) // #nosec G304 -- slot journal is under the server-owned artwork directory.
	var record artworkSelection
	if err != nil || json.Unmarshal(raw, &record) != nil {
		return false
	}
	return record.CandidateID == candidateID && record.SourceDigest == sourceDigest &&
		hasArtworkSelection(dst, candidateID, artworkDigest(record.Data))
}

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
// encryption. Deferred repairs keep the Library backing intact for retry.
func (s *Service) FinishLibraryArtworkPublications(ctx context.Context, owner store.LibraryID, ids []store.MediaID) error {
	ctx = store.WithArtworkOwner(ctx, owner)
	for _, id := range ids {
		// The normal Media lock allows work to continue after deferral.
		unlock, err := s.lockDerivative(ctx, filepath.Dir(s.PosterPath(id)))
		if err != nil {
			return err
		}
		err = s.recoverArtworkSelections(ctx, id)
		unlock()
		if err != nil {
			return err
		}
	}
	return nil
}

// DiscardArtworkPublications removes interrupted plaintext staging while the
// store keeps the Media ineligible for plaintext writes.
func (s *Service) DiscardArtworkPublications(ids []store.MediaID) error {
	if len(ids) == 0 {
		return nil
	}
	for _, id := range ids {
		if !validArtworkID(string(id)) {
			return fmt.Errorf("artwork: invalid media id %q", id)
		}
	}
	root, err := os.OpenRoot(s.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	for _, id := range ids {
		dir := filepath.Dir(s.PosterPath(id))
		if err := root.RemoveAll(filepath.Join(string(id), selectionDir)); err != nil {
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
