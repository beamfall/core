// Package artwork generates and locates Media artwork derivatives. Core knows
// a small fixed artwork slot vocabulary (ADR-0003 artwork slots, ADR-0014
// derivative buckets).
package artwork

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/store"
)

// SweepJobKind is the durable job that fills in missing posters.
const SweepJobKind store.JobKind = "artwork-sweep"

const (
	SlotPoster   = "poster"
	SlotBackdrop = "backdrop"
	SlotThumb    = "thumb"
	SlotLogo     = "logo"
	SlotBanner   = "banner"
	SlotClearart = "clearart"
	SlotDisc     = "disc"
	// SlotContainerPoster is the poster of an ordered child container. The
	// token is fixed by the plugin SDK's artwork slot vocabulary.
	SlotContainerPoster = "season-poster"
)

const PreviewUnavailableField = "preview-unavailable"

// KnownSlots is the fixed Core artwork slot vocabulary. Plugins may emit
// other SDK slot names (portrait); Core ignores them until clients and
// serving paths know how to handle the shape. Backdrop stays one scalar slot.
var KnownSlots = []string{SlotPoster, SlotBackdrop, SlotThumb, SlotLogo, SlotBanner, SlotClearart, SlotDisc, SlotContainerPoster}

// posterWidth gives frame-grabbed posters enough resolution that the full
// bucket family (w320/w640/w1280) has real headroom.
const posterWidth = 1280

// BucketOriginal names the full-size file; it is always valid and never
// resized.
const BucketOriginal = "original"

// bucketWidths is the server's derivative bucket table: the
// fixed vocabulary clients ask by name — never by pixels. Widths are maxima;
// derivatives never upscale past the source.
//
// w400 and w1920 are the image-Media derivatives: the 400px
// grid thumbnail and the 1920px lightbox/full-screen preview the Photos plugin
// surfaces for still Media. They ride the same content-addressed, lazily
// generated, auth-gated serving path as the poster buckets (mediahttp's
// ValidBucket reads this table) — no image-specific serving route.
var bucketWidths = map[string]int{
	"w320":  320,
	"w400":  400,
	"w640":  640,
	"w1280": 1280,
	"w1920": 1920,
}

// ValidBucket reports whether name is in the derivative bucket vocabulary.
// The empty string means "original" (the bare route stays full-size).
func ValidBucket(name string) bool {
	if name == "" || name == BucketOriginal {
		return true
	}
	_, ok := bucketWidths[name]
	return ok
}

// ValidSlot reports whether name is in Core's artwork slot vocabulary.
func ValidSlot(name string) bool {
	for _, slot := range KnownSlots {
		if name == slot {
			return true
		}
	}
	return false
}

// FrameGrabber is artwork's slice of the FFmpeg seam (interface at the consumer).
type FrameGrabber interface {
	FrameGrab(ctx context.Context, src string, atSeconds float64, width int, dst string) error
}

// ImageScaler is artwork's slice of the FFmpeg seam for derivative resizing.
// The real *ffmpeg.Runner implements both; NewService discovers the scaler on
// the grabber so existing constructor call sites keep working unchanged.
type ImageScaler interface {
	ScaleImage(ctx context.Context, src string, width int, dst string) error
}

// EmbeddedArtworkExtractor is the optional FFmpeg seam for attached pictures.
type EmbeddedArtworkExtractor interface {
	ExtractEmbeddedArtwork(ctx context.Context, src string, width int, dst string) (bool, error)
}

// Service generates and locates artwork files under dataDir/artwork.
type Service struct {
	store    *store.Store
	grabber  FrameGrabber
	scaler   ImageScaler
	embedded EmbeddedArtworkExtractor
	dir      string
	sealed   SealedPredicate
	// uploadsMu serializes keeping uploaded originals, so two keeps of the
	// same bytes never race on one file.
	uploadsMu sync.Mutex
	encrypted EncryptedPredicate
	deriveMu  [64]derivativeLock
	// entityRules declares which Entity kinds inherit a poster (inherit.go);
	// entityPosterMu serializes an inherited copy against an imported Entity
	// poster so the Entity's own artwork is never overwritten by a copy.
	entityRules    []EntityPosterRule
	entityPosterMu sync.Mutex
	versions       versionCache
	failed         scaleFailures
}

type derivativeLock struct {
	once sync.Once
	ch   chan struct{}
}

// SealedPredicate reports whether a Library is currently Sealed (ADR-0098 area
// 2). A Sealed Library gets no plaintext artwork: poster generation and Media
// artwork import fail-closed (skip) for it. Composition wires it off
// libencrypt.Manager.Sealed; nil (the default) treats no Library as sealed.
type SealedPredicate func(libraryID store.LibraryID) bool

// EncryptedPredicate reports whether a Library is Encrypted (provisioned),
// whether it is currently Sealed OR Unsealed. A generated poster
// (a frame grabbed from the Media) and an imported Media artwork slot are
// plaintext derivatives of the user's Media, and no encrypted-plane write path
// exists yet, so both fail closed for every Encrypted Library
// rather than dropping plaintext on the shared plane while the Library is
// Unsealed. Composition wires it off libencrypt.Manager.Provisioned; nil (the
// default) treats no Library as encrypted.
type EncryptedPredicate func(libraryID store.LibraryID) bool

// NewService creates an artwork service rooted at dataDir/artwork.
func NewService(st *store.Store, grabber FrameGrabber, dataDir string) *Service {
	s := &Service{store: st, grabber: grabber, dir: filepath.Join(dataDir, "artwork")}
	if scaler, ok := grabber.(ImageScaler); ok {
		s.scaler = scaler
	}
	if embedded, ok := grabber.(EmbeddedArtworkExtractor); ok {
		s.embedded = embedded
	}
	return s
}

// SetSealed wires the Sealed Library predicate (ADR-0098 area 2). Nil disables it.
func (s *Service) SetSealed(sealed SealedPredicate) {
	s.sealed = sealed
}

// SetEncrypted wires the Encrypted Library predicate. Nil disables it.
func (s *Service) SetEncrypted(encrypted EncryptedPredicate) {
	s.encrypted = encrypted
}

// isSealed reports whether the Media's Library is currently Sealed. A lookup
// failure fails closed (treated as sealed): artwork must never write plaintext
// for a Library it cannot prove is unsealed.
func (s *Service) isSealed(ctx context.Context, id store.MediaID) bool {
	if s.sealed == nil {
		return false
	}
	libraryID, err := s.store.MediaLibraryID(ctx, id)
	if err != nil {
		return true
	}
	return s.sealed(libraryID)
}

// isEncrypted reports whether the Media's Library is Encrypted (provisioned),
// Sealed or Unsealed. A lookup failure fails closed (treated as encrypted):
// artwork must never write a plaintext derivative for a Library it cannot prove
// is unencrypted.
func (s *Service) isEncrypted(ctx context.Context, id store.MediaID) bool {
	if s.encrypted == nil {
		return false
	}
	libraryID, err := s.store.MediaLibraryID(ctx, id)
	if err != nil {
		return true
	}
	return s.encrypted(libraryID)
}

// PosterPath returns where a Media item's poster lives (whether or not it
// exists yet). Media IDs are server-issued (media-sha256-… or seed literals),
// but the path stays inside the artwork dir by construction.
func (s *Service) PosterPath(id store.MediaID) string {
	return s.ArtworkPath(id, SlotPoster)
}

// ArtworkPath returns where a Media item's artwork slot lives (whether or not
// it exists yet). Callers must pass a known slot; unknown slot names are not
// path-addressable.
func (s *Service) ArtworkPath(id store.MediaID, slot string) string {
	return filepath.Join(s.dir, filepath.Base(string(id)), slot+slotExt(slot))
}

// slotExt is a slot's file extension. Logo, clearart and disc are drawn over
// other artwork, so they are stored as PNG to keep their alpha channel; every
// other slot is a JPEG.
func slotExt(slot string) string {
	switch slot {
	case SlotLogo, SlotClearart, SlotDisc:
		return ".png"
	}
	return ".jpg"
}

// legacyOverlayPath returns where the overlay slot at path was stored before
// overlay slots became PNG (<slot>.jpg), or "" when path is a JPEG slot.
func legacyOverlayPath(path string) string {
	if filepath.Ext(path) != ".png" {
		return ""
	}
	return strings.TrimSuffix(path, ".png") + ".jpg"
}

// storedSlotPath returns the file that holds a slot: path, or the JPEG an
// overlay slot was stored as before overlay slots became PNG. That JPEG is
// served until the slot is next imported; nothing rewrites it in bulk.
func storedSlotPath(path string) string {
	if legacy := legacyOverlayPath(path); legacy != "" && !regularFileExists(path) && regularFileExists(legacy) {
		return legacy
	}
	return path
}

// slotVersion is the version token of the file storedSlotPath names.
func (s *Service) slotVersion(path string) (string, bool) {
	if version, ok := s.versions.version(path); ok {
		return version, true
	}
	if legacy := legacyOverlayPath(path); legacy != "" {
		return s.versions.version(legacy)
	}
	return "", false
}

// EntityPosterPath returns where an Entity's poster lives (whether or not it
// exists yet). Entities get their own subdirectory so entity IDs can never
// collide with Media IDs in the artwork store.
func (s *Service) EntityPosterPath(id store.EntityID) string {
	return s.EntityArtworkPath(id, SlotPoster)
}

// EntityArtworkPath returns where an Entity's artwork slot lives.
func (s *Service) EntityArtworkPath(id store.EntityID, slot string) string {
	return filepath.Join(s.dir, "entity", filepath.Base(string(id)), slot+slotExt(slot))
}

// HasPoster reports whether a poster file exists for the Media item.
func (s *Service) HasPoster(id store.MediaID) bool {
	_, ok := s.ArtworkVersion(id, SlotPoster)
	return ok
}

// HasArtwork reports whether an artwork slot file exists for the Media item.
func (s *Service) HasArtwork(id store.MediaID, slot string) bool {
	_, ok := s.ArtworkVersion(id, slot)
	return ok
}

// IsGeneratedArtwork reports whether a present slot is a server-generated
// fallback rather than imported or locally supplied artwork.
func (s *Service) IsGeneratedArtwork(id store.MediaID, slot string) bool {
	return s.HasArtwork(id, slot) && regularFileExists(generatedMarkerPath(s.ArtworkPath(id, slot)))
}

func generatedMarkerPath(path string) string { return path + ".generated" }

// IsEmbeddedArtwork reports whether a present slot holds the cover extracted
// from the Media file itself rather than fetched or supplied artwork.
func (s *Service) IsEmbeddedArtwork(id store.MediaID, slot string) bool {
	return s.HasArtwork(id, slot) && regularFileExists(embeddedMarkerPath(s.ArtworkPath(id, slot)))
}

// embeddedMarkerPath marks a poster extracted from the Media file; any other
// import over the slot removes it.
func embeddedMarkerPath(path string) string { return path + ".embedded" }

// IsImportedArtwork reports whether a present slot holds artwork stored
// through ImportArtwork or a manual pick: fetched, pinned, uploaded or
// integration-supplied. Local sidecar artwork carries its lock instead.
func (s *Service) IsImportedArtwork(id store.MediaID, slot string) bool {
	return s.HasArtwork(id, slot) && regularFileExists(importedMarkerPath(s.ArtworkPath(id, slot)))
}

// importedMarkerPath marks a slot stored through importMediaArtwork. Slots
// imported before the marker existed have none.
func importedMarkerPath(path string) string { return path + ".imported" }

// manualMarkerPath marks a slot written through ImportManualArtwork under the
// directory lock, protecting newly pinned or uploaded picks in the window before
// store provenance commits (pinArtworkCandidate / upload).
func manualMarkerPath(path string) string { return path + ".manual" }

// HasEntityPoster reports whether a poster file exists for the Entity.
func (s *Service) HasEntityPoster(id store.EntityID) bool {
	_, ok := s.EntityArtworkVersion(id, SlotPoster)
	return ok
}

// HasEntityArtwork reports whether an artwork slot file exists for the Entity.
func (s *Service) HasEntityArtwork(id store.EntityID, slot string) bool {
	_, ok := s.EntityArtworkVersion(id, slot)
	return ok
}

// ArtworkVersion returns a cache-busting version token for a Media item's
// artwork slot, present only when the slot file really exists. The token is a
// content hash of the stored artwork bytes (ADR-0014 §2: artwork URLs must be
// content-addressed so BeamfallKit's image cache, Snapshots, and browsers
// "cache hard"). A content hash — not mtime and not a DB column — is what makes
// the URL stable across a re-scrape of identical bytes: a re-identify or
// re-scrape that rewrites the file with the same bytes leaves the token
// unchanged (mtime would churn it and force a needless cache miss), while a
// genuinely new poster yields a new token. It stays file-only because applied
// artwork is file-only (there is no artwork DB row, and a new artwork table
// near the guarded ADR-0011 schema freeze isn't justified by a cache token).
func (s *Service) ArtworkVersion(id store.MediaID, slot string) (string, bool) {
	if !ValidSlot(slot) {
		return "", false
	}
	return s.slotVersion(s.ArtworkPath(id, slot))
}

// EntityArtworkVersion is ArtworkVersion for an Entity artwork slot.
func (s *Service) EntityArtworkVersion(id store.EntityID, slot string) (string, bool) {
	if !ValidSlot(slot) {
		return "", false
	}
	return s.slotVersion(s.EntityArtworkPath(id, slot))
}

// slotFallback names the slot served in place of a requested slot whose own
// file is absent (ADR-0014 §2: per-slot fallback resolves at the endpoint —
// "poster → thumb → frame grab server-side" — so clients ask for a slot and
// never re-implement the chain). The poster is the always-generated base; the
// frame-grab tail of the chain is the sweep that fills the poster in the first
// place, so a present poster is the resolved end of every fallback here.
// Logo, banner, clearart and disc have no fallback: a poster drawn in a logo or
// disc position renders wrongly, so an absent slot serves nothing.
var slotFallback = map[string]string{
	SlotBackdrop:        SlotPoster,
	SlotThumb:           SlotPoster,
	SlotContainerPoster: SlotPoster,
}

// SlotFallback returns the slot served in place of a Media slot whose own file
// is absent, and whether the slot has one.
func SlotFallback(slot string) (string, bool) {
	fb, ok := slotFallback[slot]
	return fb, ok
}

// ResolveSlot returns the slot to actually serve for a requested Media slot and
// whether any artwork resolves: the requested slot when its file exists, else
// its per-slot fallback. ok=false means neither the slot nor its
// fallback has stored bytes — the caller serves nothing (reveal-safe: an absent
// slot is indistinguishable from a hidden one upstream).
func (s *Service) ResolveSlot(id store.MediaID, slot string) (string, bool) {
	if !ValidSlot(slot) {
		return "", false
	}
	if regularFileExists(storedSlotPath(s.ArtworkPath(id, slot))) {
		return slot, true
	}
	if fb, ok := slotFallback[slot]; ok && regularFileExists(s.ArtworkPath(id, fb)) {
		return fb, true
	}
	return "", false
}

// ResolveEntitySlot is ResolveSlot for an Entity artwork slot.
func (s *Service) ResolveEntitySlot(id store.EntityID, slot string) (string, bool) {
	if !ValidSlot(slot) {
		return "", false
	}
	if regularFileExists(storedSlotPath(s.EntityArtworkPath(id, slot))) {
		return slot, true
	}
	if fb, ok := slotFallback[slot]; ok && regularFileExists(s.EntityArtworkPath(id, fb)) {
		return fb, true
	}
	return "", false
}

// contentVersion hashes the file's bytes into a compact, URL-safe version
// token (base-36 of the leading sha256 bytes). Identical bytes always hash to
// the same token; any change to the bytes changes it — the cache-busting
// content-address contract.
func contentVersion(path string) (string, error) {
	f, err := os.Open(path) // #nosec G304 -- caller-supplied artwork path under the data dir.
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	sum := h.Sum(nil)
	// The leading 64 bits are ample for a cache key (collision risk is
	// negligible for artwork volumes); base-36 keeps the query string short.
	return strconv.FormatUint(binary.BigEndian.Uint64(sum[:8]), 36), nil
}

// RemoveEntityArtwork deletes an Entity's artwork directory — poster plus any
// cached derivatives — after the store purged the Entity (orphan GC). Missing
// directories are fine: most Entities never had artwork.
func (s *Service) RemoveEntityArtwork(id store.EntityID) error {
	return s.removeArtworkDir(filepath.Dir(s.EntityPosterPath(id)))
}

// PurgeMediaArtwork removes a Media item's entire artwork directory — every slot
// plus every scaled bucket derivative — through the same path scheme ArtworkPath
// writes, so the purge can never drift from the layout. It is the reconcile hook
// for the Encrypted-Library crash-recovery sweep (ADR-0045 §reconcile,
// ENCPRIV-10d): an Encrypted Library must have no plaintext artwork on the shared
// plane, so any directory found here is a crash-stranded leak. A missing
// directory is fine (the common case — no leak). It routes a hard delete rather
// than the recoverable trash: leaked plaintext artwork of an encrypted photo is
// exactly what invariant #5 forbids at rest, and it is losslessly regenerable
// from the sealed original, so recoverability (invariant #6) does not apply to it.
func (s *Service) PurgeMediaArtwork(id store.MediaID) error {
	return s.removeArtworkDir(filepath.Join(s.dir, filepath.Base(string(id))))
}

// removeArtworkDir deletes one owner's artwork directory and forgets its
// memoised version tokens.
func (s *Service) removeArtworkDir(dir string) error {
	err := os.RemoveAll(dir)
	s.versions.forgetDir(dir)
	return err
}

// candidatePrefix namespaces fetched-candidate-preview cache directories under
// the artwork store so the reconciliation sweep can recognize and own them.
const candidatePrefix = "candidate-"

// CandidateCacheID is the synthetic Media ID a fetched artwork candidate's
// preview is cached under. Caching keys previews by candidate ID, which keeps
// the cache directory addressable for the SweepCandidatePreviewCache reconciler.
func CandidateCacheID(candidateID string) store.MediaID {
	return store.MediaID(candidatePrefix + candidateID)
}

// UploadedSourcePrefix marks the synthetic SourceURL of an artwork candidate a
// manager uploaded. It names the upload's SHA-256 and is never fetched over the
// network: the original bytes stay in the owning Media's artwork directory
// (KeepUploadedCandidate), so purging that Media's artwork removes them too.
const UploadedSourcePrefix = store.UploadedArtworkSourcePrefix

// uploadedCandidateDir holds kept upload originals inside a Media's artwork
// directory. Slot files and their derivatives are plain files beside it.
const uploadedCandidateDir = "uploads"

// ErrUploadedCandidateMissing reports that an uploaded candidate's original
// bytes were never kept (an upload from before CORE-2937, or one into a Sealed
// or encrypted Library) or no longer match the candidate's SourceURL.
var ErrUploadedCandidateMissing = errors.New("uploaded artwork is no longer available")

// UploadedSourceURL is the synthetic SourceURL for uploaded artwork bytes.
func UploadedSourceURL(data []byte) string {
	sum := sha256.Sum256(data)
	return UploadedSourcePrefix + hex.EncodeToString(sum[:])
}

// IsUploadedSource reports whether a candidate SourceURL names an upload.
func IsUploadedSource(sourceURL string) bool {
	return strings.HasPrefix(sourceURL, UploadedSourcePrefix)
}

// uploadedCandidatePath is where an upload's original is kept, or "" when
// sourceURL is not a well-formed upload source.
func (s *Service) uploadedCandidatePath(id store.MediaID, sourceURL string) string {
	digest, ok := strings.CutPrefix(sourceURL, UploadedSourcePrefix)
	if !ok || len(digest) != sha256.Size*2 {
		return ""
	}
	if _, err := hex.DecodeString(digest); err != nil {
		return ""
	}
	return filepath.Join(s.dir, filepath.Base(string(id)), uploadedCandidateDir, digest+".bin")
}

// KeepUploadedCandidate keeps an uploaded candidate's original bytes under the
// owning Media so the candidate can be previewed and pinned again later
// (CORE-2937). Media in a Sealed or encrypted Library keeps nothing, so no
// plaintext copy lands on disk there. Originals are never removed one by one:
// a kept file is content-addressed and harmless if its upload was rolled back,
// and it goes with the Media's artwork directory (PurgeMediaArtwork).
func (s *Service) KeepUploadedCandidate(ctx context.Context, id store.MediaID, data []byte) error {
	if len(data) == 0 {
		return errors.New("artwork data is empty")
	}
	if s.isSealed(ctx, id) || s.isEncrypted(ctx, id) {
		return nil
	}
	sourceURL := UploadedSourceURL(data)
	s.uploadsMu.Lock()
	defer s.uploadsMu.Unlock()
	if _, err := s.UploadedCandidate(id, sourceURL); err == nil {
		return nil
	}
	dst := s.uploadedCandidatePath(id, sourceURL)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	// Checked on both sides of the rename, as ImportArtwork does, so a Library
	// encrypted meanwhile keeps no plaintext original. The guard fails closed
	// (a canceled request reads as protected), so a protected result only
	// skips this original: the Media's other artwork is left to the
	// encrypted-Library reconciler.
	guard := func() error {
		if s.isSealed(ctx, id) || s.isEncrypted(ctx, id) {
			return errProtectedArtwork
		}
		return nil
	}
	if err := writeAtomicFile(dst, data, guard); err != nil {
		if errors.Is(err, errProtectedArtwork) {
			// writeAtomicFile tried to remove anything it published; make
			// sure no plaintext original survived that.
			if rmErr := os.Remove(dst); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
				return rmErr
			}
			return nil
		}
		return err
	}
	return nil
}

// UploadedCandidate returns the kept original of an uploaded candidate. It
// fails with ErrUploadedCandidateMissing when none was kept or when the file
// does not hash to the candidate's SourceURL.
func (s *Service) UploadedCandidate(id store.MediaID, sourceURL string) ([]byte, error) {
	path := s.uploadedCandidatePath(id, sourceURL)
	if path == "" {
		return nil, ErrUploadedCandidateMissing
	}
	data, err := os.ReadFile(path) // #nosec G304 -- path is built from a validated hex digest under the artwork dir
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrUploadedCandidateMissing
		}
		return nil, err
	}
	if len(data) == 0 || UploadedSourceURL(data) != sourceURL {
		return nil, ErrUploadedCandidateMissing
	}
	return data, nil
}

// SweepCandidatePreviewCache reconciles the candidate-preview cache on disk
// against the live candidate set, removing the directory for every cached
// candidate whose row no longer exists (orphan GC for fetched artwork-candidate
// previews). It runs after the retention purge commits, so a crash mid-purge
// self-heals on the next sweep: the only files removed are ones whose owning
// row is already gone. liveIDs is the set of candidate IDs still in the table.
// Returns the number of orphan directories removed.
func (s *Service) SweepCandidatePreviewCache(liveIDs []string) (int, error) {
	live := make(map[string]struct{}, len(liveIDs))
	for _, id := range liveIDs {
		live[id] = struct{}{}
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	removed := 0
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasPrefix(name, candidatePrefix) {
			continue
		}
		id := strings.TrimPrefix(name, candidatePrefix)
		if _, ok := live[id]; ok {
			continue
		}
		if err := s.removeArtworkDir(filepath.Join(s.dir, name)); err != nil {
			return removed, err
		}
		removed++
	}
	return removed, nil
}

func regularFileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func nonEmptyRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

// derivativeFresh reports whether a cached derivative at path exists and is no
// older than its original (origModTime). A missing derivative or one predating
// the original is stale and must be regenerated.
func derivativeFresh(path string, origModTime time.Time) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	return !info.ModTime().Before(origModTime)
}

// PosterDerivative returns the on-disk path to serve for a bucket of the
// Media item's poster, lazily generating and caching the derivative next to
// the full-size file on first request. The empty bucket and BucketOriginal
// return the full-size path; unknown buckets are an error. Generation
// failures (no scaler, no source, ffmpeg error) honestly fall back to the
// full-size path — never a broken image.
func (s *Service) PosterDerivative(ctx context.Context, id store.MediaID, bucket string) (string, error) {
	return s.ArtworkDerivative(ctx, id, SlotPoster, bucket)
}

// ArtworkDerivative returns the on-disk path to serve for a Media item's
// artwork slot and derivative bucket.
func (s *Service) ArtworkDerivative(ctx context.Context, id store.MediaID, slot, bucket string) (string, error) {
	if !ValidSlot(slot) {
		return "", fmt.Errorf("unknown artwork slot %q", slot)
	}
	return s.derivative(ctx, storedSlotPath(s.ArtworkPath(id, slot)), string(id), slot, bucket)
}

// EntityPosterDerivative is PosterDerivative for an Entity's poster: the same
// bucket vocabulary, lazy generation, and honest full-size fallback.
func (s *Service) EntityPosterDerivative(ctx context.Context, id store.EntityID, bucket string) (string, error) {
	return s.EntityArtworkDerivative(ctx, id, SlotPoster, bucket)
}

// EntityArtworkDerivative is ArtworkDerivative for an Entity artwork slot.
func (s *Service) EntityArtworkDerivative(ctx context.Context, id store.EntityID, slot, bucket string) (string, error) {
	if !ValidSlot(slot) {
		return "", fmt.Errorf("unknown artwork slot %q", slot)
	}
	return s.derivative(ctx, storedSlotPath(s.EntityArtworkPath(id, slot)), string(id), slot, bucket)
}

// derivative backs the Media and Entity artwork derivative paths; owner is
// the ID logged when generation falls back.
func (s *Service) derivative(ctx context.Context, original, owner, slot, bucket string) (string, error) {
	return s.derivativeWith(ctx, s.lockDerivative, original, owner, slot, bucket)
}

// derivativeWith is derivative with the directory lock supplied, so a caller
// that already holds it can pass heldDerivativeLock.
func (s *Service) derivativeWith(ctx context.Context, lock derivativeLocker, original, owner, slot, bucket string) (string, error) {
	if bucket == "" || bucket == BucketOriginal {
		return original, nil
	}
	width, ok := bucketWidths[bucket]
	if !ok {
		return "", fmt.Errorf("unknown artwork bucket %q", bucket)
	}
	// A bucket has its original's format, so an overlay's buckets keep alpha.
	dst := filepath.Join(filepath.Dir(original), slot+"."+bucket+filepath.Ext(original))
	origInfo, err := os.Stat(original)
	if err != nil || !origInfo.Mode().IsRegular() {
		return original, nil
	}
	// A bucket at least as wide as the source can only be a same-size copy of
	// it (scalers never upscale): serve the original and drop any copy an
	// earlier version wrote (CORE-3528). A stored bucket wider than the
	// source was built from the media file (DeriveImage), so it stays.
	if w, ok := sourceWidth(original); ok && width >= w {
		redundant, err := s.dropRedundantDerivative(ctx, lock, original, dst, width)
		if err != nil {
			return original, err
		}
		if redundant {
			return original, nil
		}
	}
	// A cached derivative is fresh only when it is at least as new as its
	// original; a rewritten original (replaced artwork — the URL's ?v changes
	// but the cached bytes don't) must regenerate the bucket.
	if derivativeFresh(dst, origInfo.ModTime()) {
		return dst, nil
	}
	failureKey := newScaleFailureKey(original, origInfo)
	if s.scaler == nil || s.failed.failed(failureKey) {
		return original, nil
	}
	unlock, err := lock(ctx, filepath.Dir(original))
	if err != nil {
		return original, err
	}
	defer unlock()
	if derivativeFresh(dst, origInfo.ModTime()) {
		return dst, nil
	}
	if s.failed.failed(failureKey) {
		return original, nil
	}
	if err := s.scaleImageAtomic(ctx, original, width, dst, nil); err != nil {
		// A cancelled request says nothing about the original; anything else
		// is remembered for this exact file version so the scaler is not
		// respawned on every request for an undecodable original.
		if ctx.Err() == nil && s.failed.record(failureKey) {
			slog.Warn("artwork derivative generation failed; serving original until it changes",
				"owner", owner, "slot", slot, "bucket", bucket, "error", err.Error())
		}
		return original, nil
	}
	return dst, nil
}

// imageDerivativeVersion is stamped into the DeriveImage fingerprint marker.
// Bump it when the scaler's output for an unchanged source changes, so existing
// derivatives regenerate once. v2: RAW previews, EXIF orientation and sRGB
// conversion (CORE-0310).
const imageDerivativeVersion = "v2"

// DeriveImage publishes the still-image poster and the two ADR-0043 buckets.
// The fingerprint marker is written last, so a scan checkpoint can only pass
// work whose complete derivative set is durable and current.
func (s *Service) DeriveImage(ctx context.Context, id store.MediaID, path, fingerprint string) error {
	if id == "" || path == "" || fingerprint == "" {
		return errors.New("image derivative requires media ID, path, and fingerprint")
	}
	if s.isSealed(ctx, id) || s.isEncrypted(ctx, id) {
		return nil
	}
	if s.scaler == nil {
		return errors.New("no image scaler configured")
	}
	poster := s.PosterPath(id)
	unlock, err := s.lockDerivative(ctx, filepath.Dir(poster))
	if err != nil {
		return err
	}
	defer unlock()
	marker := poster + ".source-fingerprint"
	stamp := imageDerivativeVersion + ":" + fingerprint
	buckets := []string{"w400", "w1920"}
	// #nosec G304 -- marker is derived from the server-owned artwork root and validated Media ID.
	data, err := os.ReadFile(marker)
	recorded := strings.TrimSpace(string(data))
	// A pre-version marker (the bare fingerprint) still covers a poster the
	// user imported over the generated one: the version bump regenerates only
	// what the scaler made, never a selection.
	imported := !regularFileExists(generatedMarkerPath(poster))
	current := err == nil && nonEmptyRegularFile(poster) && (recorded == stamp || (recorded == fingerprint && imported))
	var missing []string
	if current {
		for _, bucket := range buckets {
			// Under a pre-version marker every bucket predates the current
			// scaler, however new its modification time: rebuild them all.
			if recorded != stamp || !nonEmptyRegularFile(filepath.Join(filepath.Dir(poster), SlotPoster+"."+bucket+".jpg")) {
				missing = append(missing, bucket)
			}
		}
		if len(missing) == 0 {
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(poster), 0o700); err != nil {
		return err
	}
	guard := func() error {
		// Check both sides of every atomic rename below. The encrypted-library
		// lifecycle reconciler remains the backstop for a transition after the
		// post-rename check has completed.
		if s.isSealed(ctx, id) || s.isEncrypted(ctx, id) {
			return errProtectedArtwork
		}
		return nil
	}
	if current && imported {
		// The user's poster for this source stays: rebuild only the buckets
		// that importing it removed, from the poster itself.
		return s.deriveBucketsFrom(ctx, id, poster, missing, marker, stamp, guard)
	}
	err = s.scaleImageAtomic(ctx, path, posterWidth, poster, guard)
	s.versions.forget(poster)
	if err != nil {
		if errors.Is(err, errProtectedArtwork) {
			return s.PurgeMediaArtwork(id)
		}
		_ = s.store.UpsertMediaFields(ctx, id, []store.MediaField{{Name: PreviewUnavailableField, Type: store.EntityFieldFlag, Flag: true}})
		return fmt.Errorf("decoding image preview for %s: %w", id, err)
	}
	if err := writeAtomicFile(generatedMarkerPath(poster), nil, guard); err != nil {
		if errors.Is(err, errProtectedArtwork) {
			return s.PurgeMediaArtwork(id)
		}
		return err
	}
	return s.deriveBucketsFrom(ctx, id, path, buckets, marker, stamp, guard)
}

// deriveBucketsFrom scales src into the poster's named width buckets, then
// records stamp as the derivatives' source fingerprint.
func (s *Service) deriveBucketsFrom(ctx context.Context, id store.MediaID, src string, buckets []string, marker, stamp string, guard func() error) error {
	dir := filepath.Dir(marker)
	for _, bucket := range buckets {
		dst := filepath.Join(dir, SlotPoster+"."+bucket+".jpg")
		if err := s.scaleImageAtomic(ctx, src, bucketWidths[bucket], dst, guard); err != nil {
			if errors.Is(err, errProtectedArtwork) {
				return s.PurgeMediaArtwork(id)
			}
			_ = s.store.UpsertMediaFields(ctx, id, []store.MediaField{{Name: PreviewUnavailableField, Type: store.EntityFieldFlag, Flag: true}})
			return fmt.Errorf("generating image derivative %s for %s: %w", bucket, id, err)
		}
	}
	if err := writeAtomicFile(marker, []byte(stamp+"\n"), guard); err != nil {
		if errors.Is(err, errProtectedArtwork) {
			return s.PurgeMediaArtwork(id)
		}
		return err
	}
	return s.store.UpsertMediaFields(ctx, id, []store.MediaField{{Name: PreviewUnavailableField, Type: store.EntityFieldFlag, Flag: false}})
}

func (s *Service) lockDerivative(ctx context.Context, path string) (func(), error) {
	lock := s.derivativeLockFor(path)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-lock.ch:
		return func() { lock.ch <- struct{}{} }, nil
	}
}

// derivativeLockFor returns the striped lock guarding the directory path.
func (s *Service) derivativeLockFor(path string) *derivativeLock {
	sum := sha256.Sum256([]byte(path))
	lock := &s.deriveMu[binary.LittleEndian.Uint64(sum[:8])%uint64(len(s.deriveMu))]
	lock.once.Do(func() {
		lock.ch = make(chan struct{}, 1)
		lock.ch <- struct{}{}
	})
	return lock
}

// derivativeLocker acquires a derivative directory lock.
type derivativeLocker func(ctx context.Context, path string) (func(), error)

// heldDerivativeLock is the derivativeLocker for a caller that already holds
// the directory lock.
func heldDerivativeLock(context.Context, string) (func(), error) { return func() {}, nil }

var errProtectedArtwork = errors.New("library became protected during artwork generation")

func (s *Service) scaleImageAtomic(ctx context.Context, src string, width int, dst string, beforePublish func() error) error {
	// The scaler picks the output format from the extension, so the temp file
	// carries dst's.
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".image-derive-*"+filepath.Ext(dst))
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if err := tmp.Close(); err != nil {
		return err
	}
	defer os.Remove(tmpName)
	if err := s.scaler.ScaleImage(ctx, src, width, tmpName); err != nil {
		return err
	}
	if err := syncFile(tmpName); err != nil {
		return err
	}
	if beforePublish != nil {
		if err := beforePublish(); err != nil {
			return err
		}
	}
	if err := os.Rename(tmpName, dst); err != nil {
		return err
	}
	if beforePublish != nil {
		if err := beforePublish(); err != nil {
			_ = os.Remove(dst)
			_ = syncDir(filepath.Dir(dst))
			return err
		}
	}
	return syncDir(filepath.Dir(dst))
}

func writeAtomicFile(path string, data []byte, beforePublish func() error) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".image-fingerprint-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if beforePublish != nil {
		if err := beforePublish(); err != nil {
			return err
		}
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	if beforePublish != nil {
		if err := beforePublish(); err != nil {
			_ = os.Remove(path)
			_ = syncDir(filepath.Dir(path))
			return err
		}
	}
	return syncDir(filepath.Dir(path))
}

func syncFile(path string) error {
	// #nosec G304 -- path is a server-created temporary file under the artwork root.
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	return file.Sync()
}

func syncDir(path string) error {
	// #nosec G304 -- path is the server-owned artwork directory being published.
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

// GenerateDerivatives pre-generates the full bucket set for a Media item's
// poster (ADR-0014: derivatives come from generation time, not per-request;
// the lazy route path stays as the backfill). Failures fall back per bucket.
func (s *Service) GenerateDerivatives(ctx context.Context, id store.MediaID) {
	for bucket := range bucketWidths {
		if ctx.Err() != nil {
			return
		}
		_, _ = s.PosterDerivative(ctx, id, bucket)
	}
}

// GeneratePoster grabs one frame from the Media item's primary file. The
// server-internal filter sees every Library: posters for restricted media are
// generated at rest and reveal-filtered at the serving boundary. A poster
// locked by local artwork is kept: no embedded cover is extracted and no frame
// is grabbed.
func (s *Service) GeneratePoster(ctx context.Context, id store.MediaID) error {
	if s.grabber == nil {
		return errors.New("no frame grabber configured")
	}
	unlock, err := s.lockDerivative(ctx, filepath.Dir(s.PosterPath(id)))
	if err != nil {
		return err
	}
	defer unlock()
	if s.localPosterLocked(id) {
		return nil
	}
	serverFilter := store.LibraryFilter{Revealed: true, AllLibraries: true}
	media, err := s.store.Media(ctx, id, serverFilter)
	if err != nil {
		return fmt.Errorf("loading media %s: %w", id, err)
	}
	// Sealed Libraries get no plaintext poster (ADR-0098 area 2): skip generation
	// entirely — no frame is grabbed and no file is written.
	if s.sealed != nil && s.sealed(media.LibraryID) {
		return nil
	}
	// Encrypted Libraries fail closed the same way even while Unsealed (ADR-0045
	// §2.3): a grabbed poster is a plaintext derivative with no encrypted-plane
	// write path yet, so refuse rather than write it to the shared plane.
	if s.encrypted != nil && s.encrypted(media.LibraryID) {
		return nil
	}
	file, err := s.store.PrimaryMediaFile(ctx, id, serverFilter)
	if err != nil {
		return fmt.Errorf("loading primary file for %s: %w", id, err)
	}
	found, err := s.importEmbeddedPoster(ctx, id, file)
	if err != nil {
		return err
	}
	if found {
		return nil
	}
	// Audio streams cannot yield a video frame; no embedded cover means
	// no generated poster rather than a failing frame grab on every sweep.
	if media.Class == store.MediaClassAudio {
		return nil
	}
	dst := s.PosterPath(id)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	marker := generatedMarkerPath(dst)
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		return err
	}
	generated := false
	defer func() {
		s.versions.forget(dst)
		if !generated {
			_ = os.Remove(marker)
		}
	}()
	if media.Class == store.MediaClassImage {
		if s.scaler == nil {
			return errors.New("no image scaler configured")
		}
		err := s.scaler.ScaleImage(ctx, file.Path, posterWidth, dst)
		_ = s.store.UpsertMediaFields(ctx, id, []store.MediaField{{
			Name: PreviewUnavailableField,
			Type: store.EntityFieldFlag,
			Flag: err != nil,
		}})
		if err != nil {
			return fmt.Errorf("decoding image preview for %s: %w", id, err)
		}
		generated = true
		return nil
	}
	// A tenth of the way in skips title cards without seeking deep into long
	// files; very short or unprobed media grabs near the start.
	atSeconds := float64(media.DurationSeconds) / 10
	if atSeconds < 1 {
		atSeconds = 0
	}
	if err := s.grabber.FrameGrab(ctx, file.Path, atSeconds, posterWidth, dst); err != nil {
		return err
	}
	generated = true
	return nil
}

// ImportEmbeddedPoster extracts an attached picture from the primary media
// file and marks it embedded (IsEmbeddedArtwork). Identify keeps it over
// fetched artwork for audio and image Media; for video it is only a fallback
// the provider poster replaces. It fills only a missing or generated poster,
// checked under the directory lock, so it never replaces artwork another
// import stored first.
func (s *Service) ImportEmbeddedPoster(ctx context.Context, id store.MediaID) (bool, error) {
	if s.embedded == nil || s.isSealed(ctx, id) || s.isEncrypted(ctx, id) {
		return false, nil
	}
	file, err := s.store.PrimaryMediaFile(ctx, id, store.LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		return false, err
	}
	unlock, err := s.lockDerivative(ctx, filepath.Dir(s.PosterPath(id)))
	if err != nil {
		return false, err
	}
	defer unlock()
	if s.HasArtwork(id, SlotPoster) && !s.IsGeneratedArtwork(id, SlotPoster) {
		return false, nil
	}
	return s.importEmbeddedPoster(ctx, id, file)
}

// RefreshEmbeddedPoster reconciles the poster after folder cover discovery
// found no sidecar. A formerly local poster stays in place until an embedded
// replacement is published. If there is no replacement, release only its lock.
func (s *Service) RefreshEmbeddedPoster(ctx context.Context, id store.MediaID, observedAt time.Time) error {
	if s.isSealed(ctx, id) || s.isEncrypted(ctx, id) {
		return nil
	}
	if s.embedded == nil {
		return s.ReleaseLocalArtwork(ctx, id, SlotPoster, observedAt)
	}
	dst := s.PosterPath(id)
	unlock, err := s.lockDerivative(ctx, filepath.Dir(dst))
	if err != nil {
		return err
	}
	defer unlock()

	marker, locked := readSlotLock(dst)
	if locked && (marker.Source != SourceLocal || !localLockPredates(dst, observedAt)) {
		return nil
	}
	manual, err := s.store.ArtworkSlotManual(ctx, id, SlotPoster)
	if err != nil {
		return err
	}
	if !manual && !regularFileExists(manualMarkerPath(dst)) {
		file, err := s.store.PrimaryMediaFile(ctx, id, store.LibraryFilter{Revealed: true, AllLibraries: true})
		if err != nil {
			return err
		}
		if !locked && embeddedPosterMatches(dst, file.ContentFingerprint) {
			return nil
		}
		if _, err := s.writeEmbeddedPoster(ctx, id, file); err != nil {
			return err
		}
	}
	if locked {
		return removeLocalLock(dst)
	}
	return nil
}

func embeddedPosterMatches(dst, fingerprint string) bool {
	if fingerprint == "" || !nonEmptyRegularFile(dst) {
		return false
	}
	// #nosec G304 -- the marker is under the server-owned artwork root.
	source, err := os.ReadFile(embeddedMarkerPath(dst))
	return err == nil && string(source) == fingerprint
}

// localPosterLocked reports whether the poster slot holds locked artwork.
func (s *Service) localPosterLocked(id store.MediaID) bool {
	_, locked := readSlotLock(s.PosterPath(id))
	return locked && nonEmptyRegularFile(s.PosterPath(id))
}

// importEmbeddedPoster runs with the poster directory lock held.
func (s *Service) importEmbeddedPoster(ctx context.Context, id store.MediaID, file store.MediaFile) (bool, error) {
	if s.embedded == nil || s.localPosterLocked(id) {
		return false, nil
	}
	return s.writeEmbeddedPoster(ctx, id, file)
}

// writeEmbeddedPoster runs under the poster directory lock. The caller decides
// whether a local lock may be replaced.
func (s *Service) writeEmbeddedPoster(ctx context.Context, id store.MediaID, file store.MediaFile) (bool, error) {
	dst := s.PosterPath(id)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return false, err
	}
	found, err := s.embedded.ExtractEmbeddedArtwork(ctx, file.Path, posterWidth, dst)
	s.versions.forget(dst)
	if err != nil || !found {
		return false, err
	}
	if err := syncFile(dst); err != nil {
		return false, err
	}
	for _, marker := range []string{generatedMarkerPath(dst), importedMarkerPath(dst)} {
		if err := os.Remove(marker); err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	s.recordDominantColor(dst, SlotPoster)
	s.clearImportedAudioThumbLocked(ctx, id)
	for bucket := range bucketWidths {
		_ = os.Remove(filepath.Join(filepath.Dir(dst), SlotPoster+"."+bucket+".jpg"))
	}
	if err := writeAtomicFile(embeddedMarkerPath(dst), []byte(file.ContentFingerprint), nil); err != nil {
		return false, err
	}
	return true, nil
}

type sweepPayload struct {
	Version  int             `json:"version"`
	MediaIDs []store.MediaID `json:"media_ids,omitempty"`
}

type sweepCheckpoint struct {
	Version   int    `json:"version"`
	LastID    string `json:"last_id,omitempty"`
	Generated int    `json:"generated"`
	Failed    int    `json:"failed"`
	// The Entity pass that follows the Media pass of a whole-catalog sweep:
	// the rule being swept, the last Entity visited under it, and the
	// posters inherited so far.
	EntityRule   int    `json:"entity_rule,omitempty"`
	EntityLastID string `json:"entity_last_id,omitempty"`
	Inherited    int    `json:"inherited,omitempty"`
}

const sweepJobBatchSize = 10

// NewSweepJob builds the deduped background job that generates missing posters.
func NewSweepJob(createdAt time.Time) (store.Job, error) {
	payload, err := json.Marshal(sweepPayload{Version: 1})
	if err != nil {
		return store.Job{}, err
	}
	return store.Job{
		Kind:      SweepJobKind,
		Class:     store.JobClassBackground,
		DedupeKey: string(SweepJobKind),
		Payload:   payload,
		CreatedAt: createdAt,
	}, nil
}

// NewSelectedSweepJob builds a background job that generates posters only for
// the supplied Media IDs. The dedupe key is scoped to that exact sorted set, so
// selected UI remediation cannot collapse into the global sweep.
func NewSelectedSweepJob(mediaIDs []store.MediaID, createdAt time.Time) (store.Job, error) {
	ids := make([]string, 0, len(mediaIDs))
	seen := map[store.MediaID]bool{}
	for _, id := range mediaIDs {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, string(id))
	}
	sort.Strings(ids)
	selected := make([]store.MediaID, len(ids))
	for i, id := range ids {
		selected[i] = store.MediaID(id)
	}
	payload, err := json.Marshal(sweepPayload{Version: 1, MediaIDs: selected})
	if err != nil {
		return store.Job{}, err
	}
	return store.Job{
		Kind:      SweepJobKind,
		Class:     store.JobClassBackground,
		DedupeKey: string(SweepJobKind) + ":selected:" + strings.Join(ids, ","),
		Payload:   payload,
		CreatedAt: createdAt,
	}, nil
}

// SweepHandler returns the job handler that fills in missing posters,
// checkpointing by Media ID so a preempted sweep resumes where it stopped.
// A whole-catalog sweep then gives Entities of the declared kinds a poster
// inherited from their sources (SetEntityPosterRules), with its own
// checkpoint.
func SweepHandler(service *Service) jobs.Handler {
	return func(ctx context.Context, job store.Job) (jobs.Result, error) {
		var payload sweepPayload
		if len(job.Payload) > 0 {
			if err := json.Unmarshal(job.Payload, &payload); err != nil {
				return jobs.Result{}, err
			}
		}
		var checkpoint sweepCheckpoint
		if len(job.Checkpoint) > 0 {
			if err := json.Unmarshal(job.Checkpoint, &checkpoint); err != nil {
				return jobs.Result{}, err
			}
		}
		ids := payload.MediaIDs
		pagedAll := len(ids) == 0
		if len(ids) == 0 {
			var err error
			ids, err = service.store.MediaIDsAfter(ctx, store.MediaID(checkpoint.LastID), sweepJobBatchSize+1)
			if err != nil {
				return jobs.Result{}, err
			}
		}
		processed := 0
		for _, id := range ids {
			if !pagedAll && checkpoint.LastID != "" && string(id) <= checkpoint.LastID {
				continue
			}
			if ctx.Err() != nil {
				break
			}
			generated := false
			failed := false
			if !service.HasPoster(id) {
				if err := service.GeneratePoster(ctx, id); err != nil {
					failed = true
				} else if service.HasPoster(id) {
					generated = true
				}
			}
			// Steady state matches ADR-0014: the sweep owns derivative
			// generation; cache hits make this a stat on later passes.
			if service.HasPoster(id) {
				if service.IsEmbeddedArtwork(id, SlotPoster) || service.IsArtworkLocked(id, SlotPoster) {
					service.ClearImportedAudioThumb(ctx, id)
				}
				service.GenerateDerivatives(ctx, id)
				// Records the colour of a poster that has none, or whose
				// bytes changed; a current record makes this a small read.
				_, _ = service.DominantColor(id)
			}
			if ctx.Err() != nil {
				break // Retry the interrupted item, including its derivatives.
			}
			if failed {
				checkpoint.Failed++
			} else if generated {
				checkpoint.Generated++
			}
			checkpoint.LastID = string(id)
			processed++
			if processed >= sweepJobBatchSize {
				break
			}
		}
		more := (pagedAll && len(ids) > processed) || (!pagedAll && processed >= sweepJobBatchSize)
		var sweepErr error
		if pagedAll && !more && ctx.Err() == nil {
			more, sweepErr = service.inheritEntityPosters(ctx, &checkpoint)
		}
		checkpoint.Version = 1
		data, err := json.Marshal(checkpoint)
		if err != nil {
			return jobs.Result{}, err
		}
		progress := store.JobProgress{
			Current: int64(checkpoint.Generated + checkpoint.Inherited),
			Unit:    "posters",
			Message: "Generating artwork",
		}
		if err := service.store.UpdateJobCheckpoint(context.WithoutCancel(ctx), job.ID, job.LeaseOwner, data, progress, time.Now().UTC()); err != nil {
			return jobs.Result{Checkpoint: data}, err
		}
		if sweepErr != nil {
			return jobs.Result{Checkpoint: data}, sweepErr
		}
		if more || ctx.Err() != nil {
			return jobs.Result{Checkpoint: data}, jobs.ErrYielded
		}
		return jobs.Result{Checkpoint: data}, nil
	}
}

// ImportPoster stores fetched artwork bytes as the Media item's poster
// (scraped artwork application, ADR-0009). The image is normalized to JPEG
// at posterWidth through the scaler when one is configured (raw bytes are
// stored verbatim otherwise), and stale bucket derivatives are invalidated
// so the next request regenerates from the new poster.
func (s *Service) ImportPoster(ctx context.Context, id store.MediaID, data []byte) error {
	return s.ImportArtwork(ctx, id, SlotPoster, data)
}

// ImportArtwork stores fetched artwork bytes as the Media item's requested
// slot (scraped artwork application, ADR-0009). A slot locked by local artwork
// is refused with a *SlotLockedError (ADR-0072), so the caller does not mark
// its candidate applied; ImportManualArtwork is the manual-pick bypass.
func (s *Service) ImportArtwork(ctx context.Context, id store.MediaID, slot string, data []byte) error {
	_, err := s.importMediaArtwork(ctx, id, slot, data, true, nil)
	return err
}

// ImportArtworkIf is ImportArtwork that first asks ok, under the slot's
// directory lock, whether the import should still happen, so a decision made
// before a slow fetch cannot overwrite artwork another import stored in the
// meantime. It reports whether the bytes were stored. ok runs with the lock
// held and must not call back into the artwork Service's importers.
func (s *Service) ImportArtworkIf(ctx context.Context, id store.MediaID, slot string, data []byte, ok func() bool) (bool, error) {
	return s.importMediaArtwork(ctx, id, slot, data, true, ok)
}

func (s *Service) importMediaArtwork(ctx context.Context, id store.MediaID, slot string, data []byte, honourLock bool, ok func() bool) (bool, error) {
	if !ValidSlot(slot) {
		return false, fmt.Errorf("unknown artwork slot %q", slot)
	}
	// Sealed Libraries get no plaintext poster on disk (ADR-0098 area 2): skip the
	// import fail-closed so no plaintext artwork file is written.
	if s.isSealed(ctx, id) {
		return false, nil
	}
	// Encrypted Libraries fail closed even while Unsealed: the
	// imported slot is a plaintext artwork derivative of the user's Media with no
	// encrypted-plane write path yet, so refuse rather than write it to disk.
	if s.isEncrypted(ctx, id) {
		return false, nil
	}
	dst := s.ArtworkPath(id, slot)
	unlock, err := s.lockDerivative(ctx, filepath.Dir(dst))
	if err != nil {
		return false, err
	}
	defer unlock()
	if lock, locked := readSlotLock(dst); honourLock && locked {
		return false, &SlotLockedError{Slot: slot, Source: lock.Source}
	}
	if ok != nil && !ok() {
		return false, nil
	}
	if err := s.importArtwork(ctx, dst, string(id), slot, data); err != nil {
		return false, err
	}
	s.recordDominantColor(dst, slot)
	// The marker follows the bytes: an interruption before it leaves the new
	// image looking replaceable, so a later scrape fetches again, rather than
	// leaving the old embedded cover or frame grab looking imported for good.
	if err := removeProvenanceMarkers(dst); err != nil {
		return false, err
	}
	if !honourLock {
		if err := os.WriteFile(manualMarkerPath(dst), nil, 0o600); err != nil {
			return false, err
		}
	}
	return true, os.WriteFile(importedMarkerPath(dst), nil, 0o600)
}

// removeProvenanceMarkers drops the generated, embedded, imported and manual
// markers once new artwork replaces or removes the slot file.
func removeProvenanceMarkers(dst string) error {
	for _, marker := range []string{generatedMarkerPath(dst), embeddedMarkerPath(dst), importedMarkerPath(dst), manualMarkerPath(dst)} {
		if err := os.Remove(marker); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// CandidatePreview returns a candidate's preview for the requested bucket.
// On a cache miss, load supplies the original bytes before publication.
func (s *Service) CandidatePreview(ctx context.Context, candidate store.ArtworkCandidate, bucket string, load func() ([]byte, error)) (string, error) {
	var data []byte
	if load != nil {
		var err error
		data, err = load()
		if err != nil {
			return "", err
		}
	}
	id := CandidateCacheID(candidate.ID)
	poster := s.ArtworkPath(id, SlotPoster)
	lock := s.lockDerivative
	var path string
	publish := func() error {
		if load != nil {
			if err := s.importArtwork(ctx, poster, string(id), SlotPoster, data); err != nil {
				return err
			}
		}
		var err error
		path, err = s.derivativeWith(ctx, lock, storedSlotPath(poster), string(id), SlotPoster, bucket)
		return err
	}
	if IsUploadedSource(candidate.SourceURL) {
		// Both import and lazy bucket generation write plaintext from the
		// upload, even when the request found a cached original. Take the
		// derivative lock before the Store lock, the order every other
		// generation path uses: waiting for a derivative lock while holding
		// the Store lock deadlocks against a holder that writes the Store.
		unlock, err := s.lockDerivative(ctx, filepath.Dir(poster))
		if err != nil {
			return "", err
		}
		defer unlock()
		lock = heldDerivativeLock
		err = s.store.WithPlaintextArtworkCandidatePreview(ctx, candidate.MediaID, publish)
		return path, err
	}
	// Scraped candidates contain remote artwork, so their preview cache
	// keeps its existing policy. The handler already checks Sealed state.
	err := publish()
	return path, err
}

// ImportEntityPoster stores fetched artwork bytes as the Entity's poster —
// the write path identify's entity hydration lands EntityMap ArtworkPath
// images through. Same normalization and derivative invalidation as
// ImportPoster. A poster locked by local artwork is refused with a
// *SlotLockedError, and an Entity of a Sealed or Encrypted Library (or one
// whose Library cannot be resolved while either gate is set) gets nothing.
//
// The imported poster is the Entity's own: it replaces an inherited copy and
// clears the inherited mark, after which the sweep leaves it alone.
func (s *Service) ImportEntityPoster(ctx context.Context, id store.EntityID, data []byte) error {
	if s.entityProtected(ctx, id) {
		return nil
	}
	s.entityPosterMu.Lock()
	defer s.entityPosterMu.Unlock()
	dst := s.EntityPosterPath(id)
	unlock, err := s.lockDerivative(ctx, filepath.Dir(dst))
	if err != nil {
		return err
	}
	defer unlock()
	if lock, locked := readSlotLock(dst); locked {
		return &SlotLockedError{Slot: SlotPoster, Source: lock.Source}
	}
	if err := s.importArtwork(ctx, dst, string(id), SlotPoster, data); err != nil {
		return err
	}
	s.recordDominantColor(dst, SlotPoster)
	if err := os.Remove(inheritedMarkerPath(dst)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// ImportEntityArtwork stores fetched artwork bytes in one of the Entity's
// artwork slots — the write path a container map's ArtworkMap images land
// through. The poster slot is ImportEntityPoster; every other slot gets the
// same gates: an unknown slot is an error, a slot locked by local artwork is
// refused with a *SlotLockedError, and an Entity of a Sealed or Encrypted
// Library (or one whose Library cannot be resolved while either gate is set)
// gets nothing.
func (s *Service) ImportEntityArtwork(ctx context.Context, id store.EntityID, slot string, data []byte) error {
	if slot == SlotPoster {
		return s.ImportEntityPoster(ctx, id, data)
	}
	if !ValidSlot(slot) {
		return fmt.Errorf("unknown artwork slot %q", slot)
	}
	if s.entityProtected(ctx, id) {
		return nil
	}
	dst := s.EntityArtworkPath(id, slot)
	unlock, err := s.lockDerivative(ctx, filepath.Dir(dst))
	if err != nil {
		return err
	}
	defer unlock()
	if lock, locked := readSlotLock(dst); locked {
		return &SlotLockedError{Slot: slot, Source: lock.Source}
	}
	return s.importArtwork(ctx, dst, string(id), slot, data)
}

// importArtwork backs the Media and Entity artwork import paths; owner is the
// ID reported when normalization fails.
func (s *Service) importArtwork(ctx context.Context, dst, owner, slot string, data []byte) error {
	if err := s.writeArtworkImage(ctx, dst, owner, data); err != nil {
		s.versions.forget(dst)
		return err
	}
	s.invalidateImportedArtwork(dst, slot)
	return nil
}

// writeArtworkImage normalizes bytes without updating slot markers or derivatives.
func (s *Service) writeArtworkImage(ctx context.Context, dst, owner string, data []byte) error {
	if len(data) == 0 {
		return errors.New("artwork data is empty")
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	tmp := dst + ".import.tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	defer os.Remove(tmp)
	if s.scaler != nil {
		if err := s.scaler.ScaleImage(ctx, tmp, posterWidth, dst); err != nil {
			return fmt.Errorf("normalizing imported artwork for %s: %w", owner, err)
		}
		return nil
	}
	return os.Rename(tmp, dst)
}

func (s *Service) invalidateImportedArtwork(dst, slot string) {
	s.versions.forget(dst)
	for bucket := range bucketWidths {
		_ = os.Remove(filepath.Join(filepath.Dir(dst), slot+"."+bucket+filepath.Ext(dst)))
	}
	if legacy := legacyOverlayPath(dst); legacy != "" {
		s.removeLegacyOverlay(dst, legacy, slot)
	}
}

// removeLegacyOverlay drops the JPEG an overlay slot was stored as before
// overlay slots became PNG, with its buckets and markers, once the PNG at dst
// is in place. A lock on the old file moves to the new one, so a manual pick
// over locked local artwork stays locked.
func (s *Service) removeLegacyOverlay(dst, legacy, slot string) {
	if _, err := os.Lstat(lockMarkerPath(dst)); err != nil {
		_ = os.Rename(lockMarkerPath(legacy), lockMarkerPath(dst))
	}
	for _, path := range []string{legacy, generatedMarkerPath(legacy), embeddedMarkerPath(legacy), importedMarkerPath(legacy), manualMarkerPath(legacy), lockMarkerPath(legacy)} {
		_ = os.Remove(path)
	}
	for bucket := range bucketWidths {
		_ = os.Remove(filepath.Join(filepath.Dir(legacy), slot+"."+bucket+".jpg"))
	}
	s.versions.forget(legacy)
}

// sourceWidth reports the pixel width of a JPEG or PNG at path from its
// header alone. Other or undecodable sources report false and keep the
// scaler's behaviour.
func sourceWidth(path string) (int, bool) {
	f, err := os.Open(path) // #nosec G304 -- caller-supplied artwork path under the data dir.
	if err != nil {
		return 0, false
	}
	defer f.Close()
	cfg, format, err := image.DecodeConfig(f)
	if err != nil || (format != "jpeg" && format != "png") {
		return 0, false
	}
	return cfg.Width, true
}

// dropRedundantDerivative reports whether the bucket at dst adds nothing over
// original, removing a stored same-size copy. It decides under the directory
// lock, so a concurrent import or generation cannot lose a valid derivative.
func (s *Service) dropRedundantDerivative(ctx context.Context, lock derivativeLocker, original, dst string, width int) (bool, error) {
	if _, err := os.Lstat(dst); err != nil {
		return true, nil
	}
	unlock, err := lock(ctx, filepath.Dir(original))
	if err != nil {
		return false, err
	}
	defer unlock()
	srcW, ok := sourceWidth(original)
	if !ok || width < srcW {
		return false, nil
	}
	if dstW, ok := sourceWidth(dst); ok && dstW > srcW {
		return false, nil
	}
	if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	return true, nil
}
