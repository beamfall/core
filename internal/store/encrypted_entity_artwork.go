package store

import (
	"context"
	"database/sql"
	"errors"
)

// encryptedExclusiveEntitySQL selects the shared-catalog Entities whose
// artwork must not stay on the shared artwork plane: their own Library is
// Encrypted and no relation ties them to a plaintext Library. A relation to
// a Media of a plaintext Library, trashed or not, or to or from an Entity of
// a plaintext Library keeps the Entity shared, and its artwork stays.
// Trashed Entities are included: their artwork outlives the trash.
const encryptedExclusiveEntitySQL = `
	SELECT e.id FROM entity e JOIN library l ON l.id = e.library_id
	WHERE l.encrypted != 0
	AND NOT EXISTS (
		SELECT 1 FROM entity_relation r
		JOIN media m ON m.id = r.to_media_id
		JOIN library ml ON ml.id = m.library_id
		WHERE r.from_entity_id = e.id AND ml.encrypted = 0)
	AND NOT EXISTS (
		SELECT 1 FROM entity_relation r
		JOIN entity o ON o.id = r.to_entity_id
		JOIN library ol ON ol.id = o.library_id
		WHERE r.from_entity_id = e.id AND ol.encrypted = 0)
	AND NOT EXISTS (
		SELECT 1 FROM entity_relation r
		JOIN entity o ON o.id = r.from_entity_id
		JOIN library ol ON ol.id = o.library_id
		WHERE r.to_entity_id = e.id AND ol.encrypted = 0)
`

// encryptedEntityArtworkPurger is the reconciler capability that removes the
// shared-plane artwork of Entities exclusive to Encrypted Libraries.
type encryptedEntityArtworkPurger interface {
	PurgeEncryptedEntityArtwork([]EntityID) error
}

// reconcileEncryptedEntityArtworkLocked removes the shared-plane artwork of
// every Entity exclusive to an Encrypted Library, so encrypting a Library
// leaves no plaintext Entity artwork behind. It runs wherever the Media
// artwork reconcile runs: at the backing flip, at startup and at unseal.
// Entity artwork is regenerated from providers, library files and Media
// posters, so nothing the user supplied is lost. The caller holds mu, so no
// guarded Entity artwork write is in flight; WithPlaintextEntityArtwork
// refuses the writes that would follow.
func (s *Store) reconcileEncryptedEntityArtworkLocked(ctx context.Context) error {
	purger, ok := s.encDerivativeReconciler.(encryptedEntityArtworkPurger)
	if !ok {
		return nil
	}
	ids, err := s.encryptedExclusiveEntityIDsLocked(ctx)
	if err != nil || len(ids) == 0 {
		return err
	}
	return purger.PurgeEncryptedEntityArtwork(ids)
}

// encryptedExclusiveEntityIDsLocked lists the shared-catalog Entities chosen
// by encryptedExclusiveEntitySQL and every Entity of an open Encrypted
// Library plane that the shared catalog does not keep shared.
func (s *Store) encryptedExclusiveEntityIDsLocked(ctx context.Context) ([]EntityID, error) {
	ids, err := queryIDs[EntityID](ctx, s.catalogR, encryptedExclusiveEntitySQL)
	if err != nil {
		return nil, err
	}
	for _, plane := range s.registeredEncryptedPlanesLocked() {
		private, err := queryIDs[EntityID](ctx, plane.reader, "SELECT id FROM entity")
		if err != nil {
			return nil, err
		}
		for _, id := range private {
			exclusive, err := s.entityArtworkExclusiveLocked(ctx, id)
			if err != nil {
				return nil, err
			}
			if exclusive {
				ids = append(ids, id)
			}
		}
	}
	return ids, nil
}

// entityArtworkExclusiveLocked reports whether the reconcile purges the
// Entity's artwork: the shared catalog selects it as exclusive to an
// Encrypted Library, or the shared catalog lacks it and an open Encrypted
// Library plane holds it.
func (s *Store) entityArtworkExclusiveLocked(ctx context.Context, id EntityID) (bool, error) {
	var found int
	err := s.catalogR.QueryRowContext(ctx, "SELECT 1 FROM entity WHERE id = ?", id).Scan(&found)
	if err == nil {
		err = s.catalogR.QueryRowContext(ctx, "SELECT 1 FROM ("+encryptedExclusiveEntitySQL+") WHERE id = ?", id).Scan(&found)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return err == nil, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	for _, plane := range s.registeredEncryptedPlanesLocked() {
		err := plane.reader.QueryRowContext(ctx, "SELECT 1 FROM entity WHERE id = ?", id).Scan(&found)
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
	}
	return false, nil
}

// WithPlaintextEntityArtwork runs use, a write of the Entity's shared-plane
// artwork, only while the Entity is not exclusive to an Encrypted Library,
// and returns ErrArtworkProtected otherwise. It holds mu across use, so a
// backing flip waits for the write and its reconcile then removes the
// result, or the flip lands first and the write is refused. Like the Media
// publication guard, callers hold the artwork directory lock and take this
// inside it. An Entity no plane holds is not refused: nothing would purge it.
func (s *Store) WithPlaintextEntityArtwork(ctx context.Context, id EntityID, use func() error) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	exclusive, err := s.entityArtworkExclusiveLocked(context.WithoutCancel(ctx), id)
	if err != nil {
		return err
	}
	if exclusive {
		return ErrArtworkProtected
	}
	return use()
}

// unlistedEntityArtworkSweeper is the reconciler capability that removes the
// shared-plane artwork directory of every Entity not in keep.
type unlistedEntityArtworkSweeper interface {
	SweepUnlistedEntityArtwork(keep []EntityID) error
}

// ReconcileUnlistedEntityArtwork removes, at startup, the shared-plane
// artwork of every Entity that no open catalog holds (CORE-3799). The
// reconcile at the backing flip and at unseal reads Entity ids from the
// shared catalog and the open Encrypted Library planes, so it cannot see the
// Entities of a Sealed plane. A passphrase-mode Library encrypted before that
// reconcile existed would keep their plaintext artwork until the operator
// unsealed it.
//
// Every Entity lives in the shared catalog or an Encrypted Library plane, so
// an artwork directory named for no shared-catalog or open-plane Entity
// belongs to a Sealed plane or to no Entity at all. A plane-only Entity is
// exclusive to its Encrypted Library: a plane refuses relations into another
// Library and entityArtworkExclusiveLocked selects it, so the unseal
// reconcile would purge the same directory; this sweep only moves that purge
// ahead of the unseal. Every Entity of a plaintext Library, and every Entity
// a plaintext Library shares, is in the shared catalog, so its artwork is
// kept. The app calls this once at boot, before the boot unseal and before
// any worker starts, so it never races an Entity being created.
func (s *Store) ReconcileUnlistedEntityArtwork(ctx context.Context) error {
	s.artworkBackingMu.Lock()
	defer s.artworkBackingMu.Unlock()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	sweeper, ok := s.encDerivativeReconciler.(unlistedEntityArtworkSweeper)
	if !ok {
		return nil
	}
	var keep []EntityID
	for _, plane := range s.allCatalogPlanesLocked() {
		ids, err := queryIDs[EntityID](ctx, plane.reader, "SELECT id FROM entity")
		if err != nil {
			return err
		}
		keep = append(keep, ids...)
	}
	return sweeper.SweepUnlistedEntityArtwork(keep)
}
