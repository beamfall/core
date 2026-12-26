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

	"github.com/beamfall/core/internal/ffmpeg"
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
	// SlotPortrait and SlotSquare are the plugin SDK's portrait and square
	// art slots (CORE-0469); both are JPEG.
	SlotPortrait = "portrait"
	SlotSquare   = "square"
	// SlotContainerPoster is the poster of an ordered child container. The
	// token is fixed by the plugin SDK's artwork slot vocabulary.
	SlotContainerPoster = "season-poster"
)

const PreviewUnavailableField = "preview-unavailable"

// KnownSlots is the fixed Core artwork slot vocabulary. Plugins may emit
// other SDK slot names; Core ignores them until clients and
// serving paths know how to handle the shape. Backdrop stays one scalar slot.
var KnownSlots = []string{SlotPoster, SlotBackdrop, SlotThumb, SlotLogo, SlotBanner, SlotClearart, SlotDisc, SlotContainerPoster, SlotPortrait, SlotSquare}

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
	FrameArtwork(ctx context.Context, src string, atSeconds float64, width int) ([]byte, error)
}

// ImageScaler is artwork's slice of the FFmpeg seam for derivative resizing.
// The real *ffmpeg.Runner implements both; NewService discovers the scaler on
// the grabber so existing constructor call sites keep working unchanged.
type ImageScaler interface {
	ScaleArtwork(ctx context.Context, src string, width int, png bool) ([]byte, error)
	NormalizeArtwork(ctx context.Context, data []byte, width int, png bool) ([]byte, error)
}

// EmbeddedArtworkExtractor is the optional FFmpeg seam for attached pictures.
type EmbeddedArtworkExtractor interface {
	EmbeddedArtwork(ctx context.Context, src string, width int) ([]byte, error)
}

// Service generates and locates artwork files under dataDir/artwork.
type Service struct {
	store     *store.Store
	grabber   FrameGrabber
	scaler    ImageScaler
	embedded  EmbeddedArtworkExtractor
	dir       string
	sealed    SealedPredicate
	encrypted EncryptedPredicate
	deriveMu  [64]derivativeLock
	// entityRules declares which Entity kinds inherit a poster (inherit.go);
	// entityPosterMu serializes an inherited copy against an imported Entity
	// poster so the Entity's own artwork is never overwritten by a copy.
	entityRules    []EntityPosterRule
	entityPosterMu sync.Mutex
	versions       versionCache
	colors         colorCache
	failed         scaleFailures
	// normalizeSlots bounds concurrent FFmpeg normalizations. Normalization
	// runs outside every artwork lock (CORE-3748), so without it a Manager
	// could start one FFmpeg process per request.
	normalizeSlots  chan struct{}
	ffmpegSlotsOnce sync.Once
	ffmpegSlots     chan struct{}
}

// maxConcurrentNormalizations is how many artwork normalizations may run
// FFmpeg at once.
const maxConcurrentNormalizations = 2

// maxConcurrentFFmpeg bounds concurrent FFmpeg derivative/poster/derive jobs.
const maxConcurrentFFmpeg = 2

func (s *Service) acquireFFmpegSlot(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.ffmpegSlotsOnce.Do(func() {
		if s.ffmpegSlots == nil {
			s.ffmpegSlots = make(chan struct{}, maxConcurrentFFmpeg)
		}
	})
	select {
	case s.ffmpegSlots <- struct{}{}:
		return func() { <-s.ffmpegSlots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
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
	s := &Service{
		store:          st,
		grabber:        grabber,
		dir:            filepath.Join(dataDir, "artwork"),
		normalizeSlots: make(chan struct{}, maxConcurrentNormalizations),
		ffmpegSlots:    make(chan struct{}, maxConcurrentFFmpeg),
	}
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

// PosterPath returns where a Media item's poster lives (whether or not it
// exists yet). Media IDs are server-issued (media-sha256-… or seed literals),
// but the path stays inside the artwork dir by construction.
func (s *Service) PosterPath(id store.MediaID) string {
	return s.ArtworkPath(id, SlotPoster)
}

// validArtworkID reports whether id is a non-empty single path segment with
// no directory separators, traversal segments, or NUL bytes.
func validArtworkID(id string) bool {
	if id == "" || id == "." || id == ".." {
		return false
	}
	return !strings.ContainsAny(id, "/\\\x00")
}

// ArtworkPath returns where a Media item's artwork slot lives (whether or not
// it exists yet). Callers must pass a valid single-segment ID and a known
// slot; invalid IDs or unknown slot names are not path-addressable.
func (s *Service) ArtworkPath(id store.MediaID, slot string) string {
	if !validArtworkID(string(id)) || !ValidSlot(slot) {
		return ""
	}
	return filepath.Join(s.dir, string(id), slot+slotExt(slot))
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
	if !validArtworkID(string(id)) || !ValidSlot(slot) {
		return ""
	}
	return filepath.Join(s.dir, "entity", string(id), slot+slotExt(slot))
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

// ArtworkVersions returns the cache-busting version token for every present
// slot of a Media item in one directory read, or nil when none exist.
func (s *Service) ArtworkVersions(id store.MediaID) map[string]string {
	return s.dirSlotVersions(filepath.Join(s.dir, filepath.Base(string(id))))
}

// EntityArtworkVersions is ArtworkVersions for an Entity.
func (s *Service) EntityArtworkVersions(id store.EntityID) map[string]string {
	return s.dirSlotVersions(filepath.Join(s.dir, "entity", filepath.Base(string(id))))
}

func (s *Service) dirSlotVersions(dir string) map[string]string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var present map[string]struct{}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if present == nil {
			present = make(map[string]struct{}, len(entries))
		}
		present[entry.Name()] = struct{}{}
	}
	if len(present) == 0 {
		return nil
	}
	var versions map[string]string
	for _, slot := range KnownSlots {
		primary := slot + slotExt(slot)
		var v string
		var ok bool
		if _, exists := present[primary]; exists {
			v, ok = s.versions.version(filepath.Join(dir, primary))
		}
		if !ok {
			if legacy := legacyOverlayPath(primary); legacy != "" {
				if _, exists := present[legacy]; exists {
					v, ok = s.versions.version(filepath.Join(dir, legacy))
				}
			}
		}
		if ok {
			if versions == nil {
				versions = make(map[string]string, len(present))
			}
			versions[slot] = v
		}
	}
	return versions
}

func (s *Service) forgetPath(path string) {
	s.versions.forget(path)
	s.colors.forget(path)
}

func (s *Service) forgetDir(dir string) {
	s.versions.forgetDir(dir)
	s.colors.forgetDir(dir)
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

// SweepUnlistedEntityArtwork removes every Entity artwork directory whose
// name is not that of an Entity in keep, and reports how many it removed. It
// matches directory names the way EntityArtworkPath derives them. Entries
// that are not directories are left alone. A missing Entity artwork root is
// fine: no Entity has artwork yet.
func (s *Service) SweepUnlistedEntityArtwork(keep []store.EntityID) (int, error) {
	kept := make(map[string]struct{}, len(keep))
	for _, id := range keep {
		kept[filepath.Base(string(id))] = struct{}{}
	}
	root := filepath.Join(s.dir, "entity")
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	removed := 0
	var joined error
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if _, ok := kept[entry.Name()]; ok {
			continue
		}
		if err := s.removeArtworkDir(filepath.Join(root, entry.Name())); err != nil {
			joined = errors.Join(joined, err)
			continue
		}
		removed++
	}
	return removed, joined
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
	if !validArtworkID(string(id)) {
		return fmt.Errorf("artwork: invalid media id %q", id)
	}
	return s.removeArtworkDir(filepath.Join(s.dir, string(id)))
}

// removeArtworkDir deletes one owner's artwork directory inside s.dir and
// forgets its memoised version tokens.
func (s *Service) removeArtworkDir(dir string) error {
	rel, err := filepath.Rel(s.dir, dir)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("artwork: directory %q escapes artwork root", dir)
	}
	root, err := os.OpenRoot(s.dir)
	if errors.Is(err, os.ErrNotExist) {
		s.forgetDir(dir)
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.RemoveAll(rel); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	s.forgetDir(dir)
	return nil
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
	if !validArtworkID(string(id)) {
		return ""
	}
	digest, ok := strings.CutPrefix(sourceURL, UploadedSourcePrefix)
	if !ok || len(digest) != sha256.Size*2 {
		return ""
	}
	if _, err := hex.DecodeString(digest); err != nil {
		return ""
	}
	return filepath.Join(s.dir, string(id), uploadedCandidateDir, digest+".bin")
}

// KeepUploadedCandidate keeps an uploaded candidate's original bytes under the
// owning Media so the candidate can be previewed and pinned again later
// (CORE-2937). Media in a Sealed or encrypted Library keeps nothing, so no
// plaintext copy lands on disk there. Originals are never removed one by one:
// a kept file is content-addressed and harmless if its upload was rolled back,
// and it goes with the Media's artwork directory (PurgeMediaArtwork). An
// interrupted keep leaves an undo record that RecoverUploadUndo settles at
// startup, removing the original only if no candidate row names it.
func (s *Service) KeepUploadedCandidate(ctx context.Context, id store.MediaID, data []byte) error {
	if len(data) == 0 {
		return errors.New("artwork data is empty")
	}
	libraryID, err := s.importOwner(ctx, id)
	if errors.Is(err, store.ErrArtworkProtected) {
		return nil
	}
	if err != nil {
		return err
	}
	sourceURL := UploadedSourceURL(data)
	// The fence is read before the artwork lock is held: if the Media moves on
	// meanwhile, recovery sees a mismatch and keeps the files.
	fence, _, err := s.store.ReadArtworkFence(ctx, id, KnownSlots)
	if err != nil {
		return err
	}
	err = s.store.WithPlaintextMediaArtwork(ctx, id, libraryID, func() error {
		dst := s.uploadedCandidatePath(id, sourceURL)
		if _, err := s.UploadedCandidate(id, sourceURL); err == nil {
			// A copy that no row names yet (a rolled-back upload of the same
			// bytes) is refreshed so the orphan sweep's grace covers this
			// upload's own candidate write.
			now := time.Now()
			_ = os.Chtimes(dst, now, now)
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}
		// The original is new: record it first so a crash before the
		// record settles can still undo an orphan (CORE-3751).
		undo, err := writePinUndo(filepath.Dir(filepath.Dir(dst)), sourceURL, fence)
		if err != nil {
			return err
		}
		if err := writeAtomicFile(dst, data); err != nil {
			_ = settlePinUndo(undo)
			return err
		}
		return settlePinUndo(undo)
	})
	if errors.Is(err, store.ErrArtworkProtected) {
		return nil
	}
	return err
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

// UploadedOriginalSweepGrace is how old a kept upload original must be before
// SweepUploadedOriginals may remove it: the keep lands before the candidate row
// commits, so a younger file may belong to a write still in flight.
const UploadedOriginalSweepGrace = time.Hour

// SweepUploadedOriginals removes kept upload originals
// (<dir>/<mediaID>/uploads/<sha256>.bin) that no uploaded candidate row names,
// the leftovers of rolled-back uploads (CORE-2941). refs is read before the
// sweep lists files, and a file younger than grace is kept, so a concurrent
// KeepUploadedCandidate of the same bytes is never raced. Only a plaintext
// original that hashes to its name is removed: sealed originals stay. Returns
// the number of files removed.
func (s *Service) SweepUploadedOriginals(refs []store.ArtworkUploadRef, grace time.Duration, now time.Time) (int, error) {
	live := make(map[string]struct{}, len(refs))
	for _, ref := range refs {
		if path := s.uploadedCandidatePath(ref.MediaID, ref.SourceURL); path != "" {
			live[path] = struct{}{}
		}
	}
	dirs, err := os.ReadDir(s.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	removed := 0
	for _, dir := range dirs {
		if !dir.IsDir() || strings.HasPrefix(dir.Name(), candidatePrefix) {
			continue
		}
		uploads := filepath.Join(s.dir, dir.Name(), uploadedCandidateDir)
		files, err := os.ReadDir(uploads)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return removed, err
		}
		for _, file := range files {
			digest, ok := strings.CutSuffix(file.Name(), ".bin")
			path := filepath.Join(uploads, file.Name())
			if _, isLive := live[path]; !ok || isLive || !file.Type().IsRegular() {
				continue
			}
			info, err := file.Info()
			if err != nil || now.Sub(info.ModTime()) < grace {
				continue
			}
			data, err := os.ReadFile(path) // #nosec G304 -- path is built from a directory listing under the artwork dir
			if err != nil || UploadedSourceURL(data) != UploadedSourcePrefix+digest {
				continue
			}
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return removed, err
			}
			removed++
		}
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
	if s.store != nil {
		owner, err := s.importOwner(ctx, id)
		if err != nil {
			return "", err
		}
		var path string
		err = s.WithArtworkDerivative(ctx, id, id, owner, false, slot, bucket, func(_ string, derivative string) error {
			path = derivative
			return nil
		})
		return path, err
	}
	return s.derivative(ctx, storedSlotPath(s.ArtworkPath(id, slot)), string(id), slot, bucket)
}

// WithArtworkDerivative resolves and acquires a Media artwork member under
// the authorized owner's catalog guard. cacheID is the Media ID for a live
// slot and the synthetic artwork directory ID for a candidate preview.
func (s *Service) WithArtworkDerivative(ctx context.Context, id, cacheID store.MediaID, owner store.LibraryID, encrypted bool, slot, bucket string, use func(slot, path string) error) error {
	if !ValidSlot(slot) || !ValidBucket(bucket) {
		return os.ErrNotExist
	}
	unlock, err := s.lockDerivative(ctx, filepath.Dir(s.ArtworkPath(cacheID, slot)))
	if err != nil {
		return err
	}
	defer unlock()
	if cacheID == id && !encrypted {
		if err := s.recoverArtworkSelections(store.WithArtworkOwner(ctx, owner), id); err != nil && !errors.Is(err, errArtworkRepairDeferred) {
			return err
		}
	}
	guard := func(use func() error) error {
		return s.store.WithMediaArtwork(ctx, id, owner, encrypted, use)
	}
	var original string
	err = guard(func() error {
		if cacheID == id {
			resolved, ok := s.ResolveSlot(id, slot)
			if !ok {
				return os.ErrNotExist
			}
			slot = resolved
		}
		original = storedSlotPath(s.ArtworkPath(cacheID, slot))
		return nil
	})
	if err != nil {
		return err
	}
	if encrypted {
		// An Encrypted Library keeps only the sealed original of each slot
		// (CORE-3761); every bucket is served from it, bound to
		// EncryptedSlotObjectID.
		return guard(func() error { return use(slot, original) })
	}
	path, err := s.derivativeLocked(ctx, original, string(cacheID), slot, bucket, guard)
	if err != nil {
		return err
	}
	return guard(func() error { return use(slot, path) })
}

// EntityPosterDerivative is PosterDerivative for an Entity's poster: the same
// bucket vocabulary, lazy generation, and honest full-size fallback.
func (s *Service) EntityPosterDerivative(ctx context.Context, id store.EntityID, bucket string) (string, error) {
	return s.EntityArtworkDerivative(ctx, id, SlotPoster, bucket)
}

// WithEntityArtworkDerivative resolves and acquires an Entity artwork member
// under the derivative lock. An Encrypted Library keeps only the sealed
// original of each slot, so every bucket is served from it, bound to
// EncryptedEntitySlotObjectID.
func (s *Service) WithEntityArtworkDerivative(ctx context.Context, id store.EntityID, encrypted bool, slot, bucket string, use func(slot, path string) error) error {
	if !ValidSlot(slot) || !ValidBucket(bucket) {
		return os.ErrNotExist
	}
	unlock, err := s.lockDerivative(ctx, filepath.Dir(s.EntityArtworkPath(id, slot)))
	if err != nil {
		return err
	}
	defer unlock()
	resolved, ok := s.ResolveEntitySlot(id, slot)
	if !ok {
		return os.ErrNotExist
	}
	original := storedSlotPath(s.EntityArtworkPath(id, resolved))
	if encrypted {
		return use(resolved, original)
	}
	path, err := s.derivativeLocked(ctx, original, string(id), resolved, bucket, s.entityArtworkGuard(ctx, id))
	if err != nil {
		return err
	}
	return use(resolved, path)
}

// EntityArtworkDerivative is ArtworkDerivative for an Entity artwork slot.
func (s *Service) EntityArtworkDerivative(ctx context.Context, id store.EntityID, slot, bucket string) (string, error) {
	if !ValidSlot(slot) {
		return "", fmt.Errorf("unknown artwork slot %q", slot)
	}
	original := storedSlotPath(s.EntityArtworkPath(id, slot))
	unlock, err := s.lockDerivative(ctx, filepath.Dir(original))
	if err != nil {
		return "", err
	}
	defer unlock()
	return s.derivativeLocked(ctx, original, string(id), slot, bucket, s.entityArtworkGuard(ctx, id))
}

// derivative backs the Media and Entity artwork derivative paths; owner is
// the ID logged when generation falls back.
func (s *Service) derivative(ctx context.Context, original, owner, slot, bucket string) (string, error) {
	unlock, err := s.lockDerivative(ctx, filepath.Dir(original))
	if err != nil {
		return "", err
	}
	defer unlock()
	return s.derivativeLocked(ctx, original, owner, slot, bucket, unguardedArtwork)
}

func (s *Service) derivativeLocked(ctx context.Context, original, owner, slot, bucket string, guard func(func() error) error) (string, error) {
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
		var redundant bool
		if err := guard(func() error {
			var err error
			redundant, err = dropRedundantDerivative(original, dst, width)
			return err
		}); err != nil {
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
	release, err := s.acquireFFmpegSlot(ctx)
	if err != nil {
		return original, nil
	}
	data, err := s.scaler.ScaleArtwork(ctx, original, width, filepath.Ext(dst) == ".png")
	release()
	if err != nil {
		// A cancelled request says nothing about the original; anything else
		// is remembered for this exact file version so the scaler is not
		// respawned on every request for an undecodable original.
		if ctx.Err() == nil && s.failed.record(failureKey) {
			slog.Warn("artwork derivative generation failed; serving original until it changes",
				"owner", owner, "slot", slot, "bucket", bucket, "error", err.Error())
		}
		return original, nil
	}
	err = guard(func() error {
		return writeAtomicFile(dst, data)
	})
	return dst, err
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
	owner, err := s.importOwner(ctx, id)
	if errors.Is(err, store.ErrArtworkProtected) {
		return nil
	}
	if err != nil {
		return err
	}
	ctx = store.WithArtworkOwner(ctx, owner)
	if err := s.store.WithMediaArtworkSource(ctx, id, owner, path, fingerprint, nil); err != nil {
		return err
	}
	if s.scaler == nil {
		return errors.New("no image scaler configured")
	}
	poster := s.PosterPath(id)
	unlock, err := s.lockMediaArtwork(ctx, id)
	if err != nil {
		return err
	}
	defer unlock()
	marker := poster + ".source-fingerprint"
	turns, err := s.store.MediaOrientationOverride(ctx, id)
	if err != nil {
		return err
	}
	stamp := imageDerivativeVersion + ":" + fingerprint
	if turns != 0 {
		// A manager's rotation (CORE-2991) is part of what the derivatives
		// are made from, so changing it regenerates them.
		stamp += ":r" + strconv.Itoa(turns)
	}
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
	type imageOutput struct {
		path string
		data []byte
	}
	var outputs []imageOutput
	bucketSource := path
	manual, err := s.store.ArtworkSlotManual(ctx, id, SlotPoster)
	if err != nil {
		return err
	}
	keepPoster := current && imported || (manual || s.localPosterLocked(id)) && nonEmptyRegularFile(poster)
	if keepPoster {
		bucketSource = poster
		if current {
			buckets = missing
		}
	} else {
		release, err := s.acquireFFmpegSlot(ctx)
		if err != nil {
			return err
		}
		data, err := s.scaler.ScaleArtwork(ffmpeg.WithQuarterTurns(ctx, turns), path, posterWidth, false)
		release()
		if err != nil {
			_ = s.setPreviewUnavailable(ctx, id, true)
			return fmt.Errorf("decoding image preview for %s: %w", id, err)
		}
		outputs = append(outputs, imageOutput{poster, data}, imageOutput{generatedMarkerPath(poster), nil})
	}
	bucketCtx := ctx
	if !keepPoster {
		// Buckets cut from the original need the rotation too; buckets cut
		// from a kept poster inherit whatever that poster already shows.
		bucketCtx = ffmpeg.WithQuarterTurns(ctx, turns)
	}
	for _, bucket := range buckets {
		release, err := s.acquireFFmpegSlot(ctx)
		if err != nil {
			return err
		}
		data, err := s.scaler.ScaleArtwork(bucketCtx, bucketSource, bucketWidths[bucket], false)
		release()
		if err != nil {
			_ = s.setPreviewUnavailable(ctx, id, true)
			return fmt.Errorf("generating image derivative %s for %s: %w", bucket, id, err)
		}
		outputs = append(outputs, imageOutput{filepath.Join(filepath.Dir(poster), SlotPoster+"."+bucket+".jpg"), data})
	}
	if _, err := s.importOwner(ctx, id); err != nil {
		if errors.Is(err, store.ErrArtworkProtected) {
			return nil
		}
		return err
	}
	err = s.store.WithMediaArtworkSource(ctx, id, owner, path, fingerprint, func() error {
		if err := os.MkdirAll(filepath.Dir(poster), 0o700); err != nil {
			return err
		}
		for _, output := range outputs {
			if err := writeAtomicFile(output.path, output.data); err != nil {
				return err
			}
		}
		s.forgetPath(poster)
		return writeAtomicFile(marker, []byte(stamp+"\n"))
	})
	if err != nil {
		return err
	}
	return s.setPreviewUnavailable(ctx, id, false)
}

// RotateImage turns a photo's derivatives by quarterTurns clockwise (negative
// is counter-clockwise) without touching the original file (CORE-2991). The
// override is stored first so a rescan keeps it; the poster and buckets are
// then rebuilt from the file's primary part. It returns the new total, 0 to 3.
func (s *Service) RotateImage(ctx context.Context, id store.MediaID, quarterTurns int) (int, error) {
	serverFilter := store.LibraryFilter{Revealed: true, AllLibraries: true}
	media, err := s.store.Media(ctx, id, serverFilter)
	if err != nil {
		return 0, store.ValidationError("media not found")
	}
	if media.Class != store.MediaClassImage {
		return 0, store.ValidationError("only photos can be rotated")
	}
	file, err := s.store.PrimaryMediaFile(ctx, id, serverFilter)
	if err != nil {
		return 0, fmt.Errorf("loading primary file for %s: %w", id, err)
	}
	if file.Path == "" || file.ContentFingerprint == "" {
		return 0, store.ValidationError("photo has no readable file")
	}
	total, err := s.store.RotateMediaOrientation(ctx, id, quarterTurns)
	if err != nil {
		return 0, err
	}
	return total, s.DeriveImage(ctx, id, file.Path, file.ContentFingerprint)
}

func (s *Service) setPreviewUnavailable(ctx context.Context, id store.MediaID, unavailable bool) error {
	return s.store.UpsertMediaFields(ctx, id, []store.MediaField{{
		Name: PreviewUnavailableField, Type: store.EntityFieldFlag, Flag: unavailable,
	}})
}

func (s *Service) lockDerivative(ctx context.Context, path string) (func(), error) {
	if ctx.Value(artworkDirectoryKey{s}) == path {
		return func() {}, nil
	}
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

func writeAtomicFile(path string, data []byte) error {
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
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	return syncDir(filepath.Dir(path))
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
	unlock, err := s.lockMediaArtwork(ctx, id)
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
	if expected := store.ExpectedArtworkOwner(ctx); expected != "" && expected != media.LibraryID {
		return store.ValidationError("media not found")
	}
	if _, err := s.importOwner(ctx, id); err != nil {
		if errors.Is(err, store.ErrArtworkProtected) {
			return nil
		}
		return err
	}
	ctx = store.WithArtworkOwner(ctx, media.LibraryID)
	// Taking the directory lock reconciles the selected bytes after eviction.
	// A manual selection without retained bytes still owns the slot.
	manual, err := s.store.ArtworkSlotManual(ctx, id, SlotPoster)
	if err != nil || manual {
		return err
	}
	if s.grabber == nil {
		return errors.New("no frame grabber configured")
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
	if err := s.store.WithMediaArtworkSource(ctx, id, media.LibraryID, file.Path, file.ContentFingerprint, nil); err != nil {
		return err
	}
	var data []byte
	if media.Class == store.MediaClassImage {
		if s.scaler == nil {
			return errors.New("no image scaler configured")
		}
		turns, turnsErr := s.store.MediaOrientationOverride(ctx, id)
		if turnsErr != nil {
			return turnsErr
		}
		release, slotErr := s.acquireFFmpegSlot(ctx)
		if slotErr != nil {
			return slotErr
		}
		data, err = s.scaler.ScaleArtwork(ffmpeg.WithQuarterTurns(ctx, turns), file.Path, posterWidth, false)
		release()
		_ = s.setPreviewUnavailable(ctx, id, err != nil)
		if err != nil {
			return fmt.Errorf("decoding image preview for %s: %w", id, err)
		}
	} else {
		// A tenth of the way in skips title cards without a long seek.
		atSeconds := float64(media.DurationSeconds) / 10
		if atSeconds < 1 {
			atSeconds = 0
		}
		release, slotErr := s.acquireFFmpegSlot(ctx)
		if slotErr != nil {
			return slotErr
		}
		data, err = s.grabber.FrameArtwork(ctx, file.Path, atSeconds, posterWidth)
		release()
		if err != nil {
			return err
		}
	}
	dst := s.PosterPath(id)
	return s.store.WithMediaArtworkSource(ctx, id, media.LibraryID, file.Path, file.ContentFingerprint, func() error {
		if err := s.publishArtwork(data, dst, SlotPoster); err != nil {
			return err
		}
		return writeAtomicFile(generatedMarkerPath(dst), nil)
	})
}

// ImportEmbeddedPoster extracts an attached picture from the primary media
// file and marks it embedded (IsEmbeddedArtwork). Identify keeps it over
// fetched artwork for audio and image Media; for video it is only a fallback
// the provider poster replaces. It fills only a missing or generated poster,
// checked under the directory lock, so it never replaces artwork another
// import stored first.
func (s *Service) ImportEmbeddedPoster(ctx context.Context, id store.MediaID) (bool, error) {
	if s.embedded == nil {
		return false, nil
	}
	owner, err := s.importOwner(ctx, id)
	if errors.Is(err, store.ErrArtworkProtected) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	ctx = store.WithArtworkOwner(ctx, owner)
	file, err := s.store.PrimaryMediaFile(ctx, id, store.LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		return false, err
	}
	unlock, err := s.lockMediaArtwork(ctx, id)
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
	owner, err := s.importOwner(ctx, id)
	if errors.Is(err, store.ErrArtworkProtected) {
		return nil
	}
	if err != nil {
		return err
	}
	ctx = store.WithArtworkOwner(ctx, owner)
	if s.embedded == nil {
		return s.ReleaseLocalArtwork(ctx, id, SlotPoster, observedAt)
	}
	dst := s.PosterPath(id)
	unlock, err := s.lockMediaArtwork(ctx, id)
	if err != nil {
		return err
	}
	defer unlock()

	// Only a marker that still verifies the active poster, or the pending
	// marker of an interrupted import, may be released, and only if it
	// predates the discovery pass. A stale or unverified one fails closed and
	// leaves the poster alone. A completed pre-digest marker whose sidecar is
	// gone locks nothing. This check only reads the marker.
	marker, locked := readSlotLock(dst)
	if locked && !legacySidecarGone(marker) {
		releasable := pendingSlotLock(marker) || sidecarState(dst) == sidecarActive
		if !releasable || !localLockPredates(dst, observedAt) {
			return nil
		}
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
		return s.store.WithPlaintextMediaArtwork(ctx, id, owner, func() error { return removeLocalLock(dst) })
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
	owner := store.ExpectedArtworkOwner(ctx)
	if err := s.store.WithMediaArtworkSource(ctx, id, owner, file.Path, file.ContentFingerprint, nil); err != nil {
		return false, err
	}
	data, err := s.embedded.EmbeddedArtwork(ctx, file.Path, posterWidth)
	if err != nil || len(data) == 0 {
		return false, err
	}
	dst := s.PosterPath(id)
	err = s.store.WithMediaArtworkSource(ctx, id, owner, file.Path, file.ContentFingerprint, func() error {
		if err := s.publishArtwork(data, dst, SlotPoster); err != nil {
			return err
		}
		if err := removeProvenanceMarkers(dst); err != nil {
			return err
		}
		s.recordDominantColor(dst, SlotPoster)
		return writeAtomicFile(embeddedMarkerPath(dst), []byte(file.ContentFingerprint))
	})
	if err != nil {
		return false, err
	}
	s.clearImportedAudioThumbLocked(ctx, id)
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
	// The prune pass after the Entity pass: the last entity/ directory
	// visited and the same-size derivatives removed (CORE-3541).
	PruneLast string `json:"prune_last,omitempty"`
	Pruned    int    `json:"pruned,omitempty"`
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
			hadPoster := service.HasPoster(id)
			failed := false
			// Settle the selected poster before accepting any existing
			// file for derivatives or Entity inheritance.
			err := service.WithMediaArtworkMutation(ctx, id, func(ctx context.Context) error {
				if !service.HasPoster(id) {
					failed = service.GeneratePoster(ctx, id) != nil
				}
				return nil
			})
			if ctx.Err() != nil {
				break
			}
			if err != nil && !deferArtworkRecovery(err) {
				return jobs.Result{}, err
			}
			// Steady state matches ADR-0014: the sweep owns derivative
			// generation; cache hits make this a stat on later passes.
			hasPoster := err == nil && service.HasPoster(id)
			if hasPoster {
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
			} else if !hadPoster && hasPoster {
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
			if !more && sweepErr == nil && ctx.Err() == nil {
				more = service.pruneEntityDerivatives(ctx, &checkpoint)
			}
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

func (s *Service) importOwner(ctx context.Context, id store.MediaID) (store.LibraryID, error) {
	if s.store == nil {
		return "", store.ValidationError("media not found")
	}
	libraryID, err := s.store.MediaLibrary(ctx, id)
	expected := store.ExpectedArtworkOwner(ctx)
	if expected != "" && (err != nil || libraryID != expected) {
		return "", store.ValidationError("media not found")
	}
	if err != nil {
		if s.sealed != nil || s.encrypted != nil {
			return "", store.ErrArtworkProtected
		}
		return "", err
	}
	if (s.sealed != nil && s.sealed(libraryID)) || (s.encrypted != nil && s.encrypted(libraryID)) {
		return "", store.ErrArtworkProtected
	}
	return libraryID, nil
}

func (s *Service) importMediaArtwork(ctx context.Context, id store.MediaID, slot string, data []byte, honourLock bool, ok func() bool) (bool, error) {
	if !ValidSlot(slot) {
		return false, fmt.Errorf("unknown artwork slot %q", slot)
	}
	libraryID, err := s.importOwner(ctx, id)
	if honourLock && errors.Is(err, store.ErrArtworkProtected) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	dst := s.ArtworkPath(id, slot)
	unlock, err := s.lockMediaArtwork(ctx, id)
	if err != nil {
		return false, err
	}
	defer unlock()
	checkLock := func(manual bool) error {
		if lock, locked := readSlotLock(dst); honourLock && locked {
			return &SlotLockedError{Slot: slot, Source: lock.Source}
		}
		if honourLock && manual {
			return ErrSlotLocked
		}
		return nil
	}
	err = s.store.WithPlaintextArtworkSlot(ctx, id, libraryID, slot, checkLock)
	if honourLock && errors.Is(err, store.ErrArtworkProtected) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if ok != nil && !ok() {
		return false, nil
	}
	err = s.stageArtwork(ctx, dst, string(id), data, func(staged []byte) error {
		return s.store.WithPlaintextArtworkSlot(ctx, id, libraryID, slot, func(manual bool) error {
			if err := checkLock(manual); err != nil {
				return err
			}
			if err := s.publishArtwork(staged, dst, slot); err != nil {
				return err
			}
			s.recordDominantColor(dst, slot)
			if err := removeProvenanceMarkers(dst); err != nil {
				return err
			}
			if !honourLock {
				if err := os.WriteFile(manualMarkerPath(dst), nil, 0o600); err != nil {
					return err
				}
			}
			return os.WriteFile(importedMarkerPath(dst), nil, 0o600)
		})
	})
	return err == nil, err
}

// removeProvenanceMarkers drops the previous slot file's provenance markers.
func removeProvenanceMarkers(dst string) error {
	for _, marker := range []string{generatedMarkerPath(dst), embeddedMarkerPath(dst), importedMarkerPath(dst), manualMarkerPath(dst), selectionMarkerPath(dst)} {
		if err := os.Remove(marker); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// ImportCandidateArtwork stores a preview under its synthetic cache ID after
// checking the owning Media, whose Library must still allow plaintext.
func (s *Service) ImportCandidateArtwork(ctx context.Context, mediaID store.MediaID, libraryID store.LibraryID, candidateID string, data []byte) error {
	ctx = store.WithArtworkOwner(ctx, libraryID)
	if _, err := s.importOwner(ctx, mediaID); err != nil {
		return err
	}
	id := CandidateCacheID(candidateID)
	dst := s.ArtworkPath(id, SlotPoster)
	unlock, err := s.lockDerivative(ctx, filepath.Dir(dst))
	if err != nil {
		return err
	}
	defer unlock()
	if err := s.store.WithPlaintextMediaArtwork(ctx, mediaID, libraryID, nil); err != nil {
		return err
	}
	return s.stageArtwork(ctx, dst, string(id), data, func(staged []byte) error {
		return s.store.WithPlaintextMediaArtwork(ctx, mediaID, libraryID, func() error {
			return s.publishArtwork(staged, dst, SlotPoster)
		})
	})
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
	dst := s.EntityPosterPath(id)
	normalized, err := s.normalizeArtwork(ctx, dst, string(id), data)
	if err != nil {
		return err
	}
	s.entityPosterMu.Lock()
	defer s.entityPosterMu.Unlock()
	unlock, err := s.lockDerivative(ctx, filepath.Dir(dst))
	if err != nil {
		return err
	}
	defer unlock()
	if lock, locked := readSlotLock(dst); locked {
		return &SlotLockedError{Slot: SlotPoster, Source: lock.Source}
	}
	err = s.entityArtworkGuard(ctx, id)(func() error {
		if err := s.publishArtwork(normalized, dst, SlotPoster); err != nil {
			return err
		}
		s.recordDominantColor(dst, SlotPoster)
		if err := os.Remove(inheritedMarkerPath(dst)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	})
	if errors.Is(err, store.ErrArtworkProtected) {
		return nil
	}
	return err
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
	err = s.stageArtwork(ctx, dst, string(id), data, func(staged []byte) error {
		return s.entityArtworkGuard(ctx, id)(func() error {
			return s.publishArtwork(staged, dst, slot)
		})
	})
	if errors.Is(err, store.ErrArtworkProtected) {
		return nil
	}
	return err
}

// entityArtworkGuard is the publication guard for an Entity's shared-plane
// artwork: the write runs only while the store does not count the Entity as
// exclusive to an Encrypted Library, and is refused with
// store.ErrArtworkProtected otherwise (CORE-3788). Callers take it inside the
// directory lock, as the Media guard is taken.
func (s *Service) entityArtworkGuard(ctx context.Context, id store.EntityID) func(func() error) error {
	if s.store == nil {
		return unguardedArtwork
	}
	return func(use func() error) error {
		return s.store.WithPlaintextEntityArtwork(ctx, id, use)
	}
}

// importArtwork backs the Media and Entity artwork import paths; owner is the
// ID reported when normalization fails.
func (s *Service) importArtwork(ctx context.Context, dst, owner, slot string, data []byte) error {
	return s.stageArtwork(ctx, dst, owner, data, func(staged []byte) error {
		return s.publishArtwork(staged, dst, slot)
	})
}

// stageArtwork keeps both the input and normalized result in memory until
// the caller can publish under its owner guard.
func (s *Service) stageArtwork(ctx context.Context, dst, owner string, data []byte, publish func([]byte) error) error {
	normalized, err := s.normalizeArtwork(ctx, dst, owner, data)
	if err != nil {
		return err
	}
	return publish(normalized)
}

// normalizeArtwork converts picked bytes in memory into the form stored at
// dst. It touches no file and takes no lock; it waits for one of the bounded
// normalization slots, or returns early when ctx ends.
func (s *Service) normalizeArtwork(ctx context.Context, dst, owner string, data []byte) ([]byte, error) {
	if len(data) == 0 {
		return nil, errors.New("artwork data is empty")
	}
	if s.scaler == nil {
		return data, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case s.normalizeSlots <- struct{}{}:
		defer func() { <-s.normalizeSlots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	normalized, err := s.scaler.NormalizeArtwork(ctx, data, posterWidth, filepath.Ext(dst) == ".png")
	if err != nil {
		return nil, fmt.Errorf("normalizing imported artwork for %s: %w", owner, err)
	}
	return normalized, nil
}

// ClearImportStaging removes scratch files left by interrupted imports, which
// may hold an upload's plaintext source. Call it at startup before the artwork
// service is used; a failure must stop startup, not be logged and skipped.
func (s *Service) ClearImportStaging() error {
	root, err := os.OpenRoot(s.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("erase artwork import scratch %s: %w", filepath.Join(s.dir, ".imports"), err)
	}
	defer root.Close()
	if err := root.RemoveAll(".imports"); err != nil {
		return fmt.Errorf("erase artwork import scratch %s: %w", filepath.Join(s.dir, ".imports"), err)
	}
	return nil
}

func (s *Service) publishArtwork(staged []byte, dst, slot string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	if err := writeAtomicFile(dst, staged); err != nil {
		return err
	}
	s.forgetPath(dst)
	for bucket := range bucketWidths {
		_ = os.Remove(filepath.Join(filepath.Dir(dst), slot+"."+bucket+filepath.Ext(dst)))
	}
	if legacy := legacyOverlayPath(dst); legacy != "" {
		s.removeLegacyOverlay(dst, legacy, slot)
	}
	return nil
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
	s.forgetPath(legacy)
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
func dropRedundantDerivative(original, dst string, width int) (bool, error) {
	if _, err := os.Lstat(dst); err != nil {
		return true, nil
	}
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
