package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/genassets"
	"github.com/beamfall/core/internal/libencrypt"
	"github.com/beamfall/core/internal/mediahttp"
	"github.com/beamfall/core/internal/playback"
	"github.com/beamfall/core/internal/store"
)

// encryptedDerivativeReconciler is the app-layer implementation of the store's
// unseal→register derivative reconcile seam (ADR-0045 §reconcile, ENCPRIV-10d).
//
// It closes the crash-recovery plaintext-derivative leak: generation for an
// Encrypted Library is fail-closed on every plane, so once its
// metadata DB is unsealed and its media inventory is enumerable, NO plaintext
// derivative should exist on the shared plane. Any that does is a crash-stranded
// orphan (a derivative half-written before a crash sealed the Library, or a
// pre-10b leak), and every such artifact is purged here.
//
// The store hands it the full derivative-key set (Media IDs, fingerprints and
// uploaded candidate IDs) under the store lock, materialized once so this
// reconciler never calls back into the store (a re-entrant read would deadlock on
// the held write lock). Each derivative service owns its own path scheme and
// exposes a purge keyed the same way it writes, so the sweep cannot drift from
// the layout:
//
//   - artwork     — per-Media dir {dataDir}/artwork/<mediaID>/ (all slots+buckets,
//     except slot and upload originals sealed by SealEncryptedArtwork) and
//     uploaded previews under {dataDir}/artwork/candidate-<id>/
//   - generated   — per-fingerprint dir {dataDir}/generated/<fp>/ (trickplay,
//     preview, marker thumbs, waveform/loudness/silence,
//     image-enrich)
//   - subtitles   — per-fingerprint sidecars {dataDir}/subtitles/<fp>.<idx>.vtt
//   - playback    — per-Media precomputed HLS renditions
//     {playback-cache}/precompute:<mediaID>:…/
//   - transcode   — orphaned live-transcode session dirs {dataDir}/transcode/
//     session-<N>/ (plaintext HLS segments written during on-demand transcode).
//     Unlike the four classes above, session dirs carry no on-disk media/library
//     attribution (they are keyed by an in-memory counter), so this class is swept
//     as a set once per reconcile rather than per-Media — every dir not held by a
//     live session is an orphan and is purged.
//
// Ciphertext derivatives are the exception (ADR-0235, CORE-3761): sealed
// artwork originals stay, and the Library's encrypted
// subtitle cache {dataDir}/subtitles/encrypted/<library hash>/ and each live
// fingerprint's generated-asset dir keep every validly named object that
// carries a libencrypt header, and anything else in them (plaintext, staging
// temps, stray entries) is removed. The Library's encrypted precompute tree
// {playback-cache}/.precompute-encrypted/<library hex>/ keeps each generation
// whose members are all ciphertext and removes any other generation whole.
//
// FAIL CLOSED: if any purge errors, the whole reconcile returns non-nil and the
// store call site unwinds the registration, keeping the Library Sealed — the
// server never serves a plane whose derivatives are unaccounted for.
type encryptedDerivativeReconciler struct {
	artwork         *artwork.Service
	assets          *genassets.Service
	subtitles       *mediahttp.Handler
	sessions        *playback.Sessions
	precomputeCache string
}

// newEncryptedDerivativeReconciler builds the reconciler from the live derivative
// services, the transcode session manager, and the precompute cache root.
// precomputeCacheRoot may be empty (no precompute cache configured), in which case
// the precompute sweep is a no-op.
func newEncryptedDerivativeReconciler(art *artwork.Service, assets *genassets.Service, subtitles *mediahttp.Handler, sessions *playback.Sessions, precomputeCacheRoot string) *encryptedDerivativeReconciler {
	return &encryptedDerivativeReconciler{
		artwork:         art,
		assets:          assets,
		subtitles:       subtitles,
		sessions:        sessions,
		precomputeCache: precomputeCacheRoot,
	}
}

func (r *encryptedDerivativeReconciler) ReconcileArtworkCandidatePreviews(plaintextIDs []string) error {
	if r.artwork == nil {
		return nil
	}
	_, err := r.artwork.SweepCandidatePreviewCache(plaintextIDs)
	return err
}

func (r *encryptedDerivativeReconciler) FinishLibraryArtworkPublications(ctx context.Context, owner store.LibraryID, ids []store.MediaID) error {
	if r.artwork == nil {
		return nil
	}
	return r.artwork.FinishLibraryArtworkPublications(ctx, owner, ids)
}

func (r *encryptedDerivativeReconciler) DiscardArtworkPublications(ids []store.MediaID) error {
	if r.artwork == nil {
		return nil
	}
	return r.artwork.DiscardArtworkPublications(ids)
}

// ReconcileEncryptedTranscodeScratch runs before Store registers the plane.
func (r *encryptedDerivativeReconciler) ReconcileEncryptedTranscodeScratch(_ context.Context, libraryID store.LibraryID) error {
	if r.sessions != nil {
		if err := r.sessions.PurgeOrphanedTranscodeDirs(); err != nil {
			return fmt.Errorf("encrypted-library %s derivative reconcile: %w", libraryID, err)
		}
	}
	return nil
}

// ReconcileEncryptedDerivatives purges every plaintext derivative belonging to
// the just-unsealed Encrypted Library's Media. It never partially succeeds
// silently: every purge error for every class is joined and returned, so the
// store fails the unseal closed rather than register a plane with a surviving
// leak. Each class is swept independently (a failure in one does not skip the
// others) so a single unwritable directory still surfaces alongside the rest.
func (r *encryptedDerivativeReconciler) ReconcileEncryptedDerivatives(ctx context.Context, libraryID store.LibraryID, keys []store.MediaDerivativeKey) error {
	var joined error
	for _, key := range keys {
		joined = errors.Join(joined, r.purgeMedia(libraryID, key))
	}
	if r.subtitles != nil {
		joined = errors.Join(joined, r.subtitles.ReconcileEncryptedSubtitles(libraryID, libencrypt.HasObjectHeader))
		// A managed subtitle stored while the Library was still plaintext
		// (CORE-3103) is removed here, so no plaintext survives beside
		// the sealed members.
		joined = errors.Join(joined, r.subtitles.ReconcileManagedSubtitles(libraryID, libencrypt.HasObjectHeader))
	}
	joined = errors.Join(joined, playback.ReconcileEncryptedPrecomputedRenditions(r.precomputeCache, libraryID, libencrypt.HasObjectHeader))
	// Every live fingerprint is now attributed, so the Library's generated-asset
	// ledger is complete and a purge may trust it (CORE-2193).
	if joined == nil && r.assets != nil {
		joined = r.assets.MarkEncryptedReferencesComplete(libraryID)
	}
	if joined != nil {
		return fmt.Errorf("encrypted-library %s derivative reconcile: %w", libraryID, joined)
	}
	return nil
}

var _ store.EncryptedArtworkSealer = (*encryptedDerivativeReconciler)(nil)

// SealEncryptedArtwork seals each Media's active slot originals and kept
// upload originals, and the Library's plaintext managed subtitles (CORE-4480),
// in place under the Library key before
// ReconcileEncryptedDerivatives purges the rest, so encrypting a Library keeps
// manager-chosen artwork with no plaintext copy at rest (CORE-3761). Members
// already sealed are skipped, so a retried unseal finishes a crashed one.
func (r *encryptedDerivativeReconciler) SealEncryptedArtwork(ctx context.Context, libraryID store.LibraryID, keys []store.MediaDerivativeKey, sealer store.EncryptedObjectSealer) error {
	var joined error
	if r.artwork != nil {
		for _, key := range keys {
			if err := ctx.Err(); err != nil {
				return err
			}
			joined = errors.Join(joined, r.artwork.SealMediaArtwork(key.MediaID, libencrypt.HasObjectHeader, func(path, objectID string) error {
				return sealer.SealObjectFile(ctx, libraryID, path, path, string(libencrypt.ObjectClassGeneratedAsset), objectID)
			}))
		}
	}
	if r.subtitles != nil {
		// A subtitle downloaded while the Library was still plaintext moves
		// under the Library key (CORE-4480); the reconcile that follows removes
		// whatever stays plaintext. The same seal func encrypts in place, so a
		// crash leaves each member whole plaintext or whole ciphertext.
		joined = errors.Join(joined, r.subtitles.SealManagedSubtitles(ctx, libraryID, libencrypt.HasObjectHeader, func(path, objectID string) error {
			return sealer.SealObjectFile(ctx, libraryID, path, path, string(libencrypt.ObjectClassGeneratedAsset), objectID)
		}))
	}
	if joined != nil {
		return fmt.Errorf("encrypted-library %s artwork seal: %w", libraryID, joined)
	}
	return nil
}

// purgeMedia removes the per-Media classes (artwork, precompute), its uploaded
// candidate previews, and the fingerprint-keyed classes
// (generated assets, subtitle sidecars) once per content fingerprint. A
// generated-asset directory that keeps ciphertext is attributed to libraryID,
// so the Library's purge can remove it (CORE-2193).
func (r *encryptedDerivativeReconciler) purgeMedia(libraryID store.LibraryID, key store.MediaDerivativeKey) error {
	var joined error
	if r.artwork != nil {
		// Sealed slot and upload originals stay (SealEncryptedArtwork,
		// CORE-3761); every plaintext member is removed.
		joined = errors.Join(joined, r.artwork.PurgePlaintextMediaArtwork(key.MediaID, libencrypt.HasObjectHeader))
		for _, candidateID := range key.UploadedCandidateIDs {
			joined = errors.Join(joined, r.artwork.PurgeMediaArtwork(artwork.CandidateCacheID(candidateID)))
		}
	}
	joined = errors.Join(joined, playback.PurgePrecomputedRenditionsForMedia(r.precomputeCache, key.MediaID))
	for _, fingerprint := range key.Fingerprints {
		if r.assets != nil {
			joined = errors.Join(joined, r.assets.ReconcileEncryptedFingerprint(libraryID, fingerprint, libencrypt.HasObjectHeader))
		}
		if r.subtitles != nil {
			joined = errors.Join(joined, r.subtitles.PurgeSubtitlesForFingerprint(fingerprint))
		}
	}
	return joined
}

// PurgeEncryptedEntityArtwork removes the shared-plane artwork directory of
// each Entity the store found exclusive to an Encrypted Library (CORE-3788).
// Entity artwork is provider, library-file or Media-derived and regenerates,
// so the purge is a hard delete. Every Entity is attempted and the errors
// are joined, so one failure does not leave the rest in place.
func (r *encryptedDerivativeReconciler) PurgeEncryptedEntityArtwork(ids []store.EntityID) error {
	if r.artwork == nil {
		return nil
	}
	var joined error
	for _, id := range ids {
		joined = errors.Join(joined, r.artwork.RemoveEntityArtwork(id))
	}
	return joined
}

// SweepUnlistedEntityArtwork removes the shared-plane artwork directory of
// every Entity outside keep, the Entities of the shared catalog and the open
// Encrypted Library planes. The store calls it at boot, while every Encrypted
// Library is still Sealed (CORE-3799).
func (r *encryptedDerivativeReconciler) SweepUnlistedEntityArtwork(keep []store.EntityID) error {
	if r.artwork == nil {
		return nil
	}
	_, err := r.artwork.SweepUnlistedEntityArtwork(keep)
	return err
}
