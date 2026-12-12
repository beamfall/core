package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
)

// PackGeneration is an owner's current Offline Pack generation (CORE-3620,
// offline ownership C3): one random value per owner, replaced in the catalog
// transaction of every deletion that removes that owner's pack rows. A create
// that names another generation is refused, and a build admitted under an
// older generation seals nothing.
type PackGeneration string

// ErrPackGenerationMismatch is returned when a create names a generation that
// is not the owner's current one, when a build's generation was replaced while
// it ran, or when the owner no longer exists. Nothing is written.
var ErrPackGenerationMismatch = errors.New("offline pack generation mismatch")

func newPackGeneration() (PackGeneration, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return PackGeneration("pg-" + hex.EncodeToString(raw[:])), nil
}

// ensurePackGenerationTx returns the owner and current generation of the
// Profile, minting the generation on first use. A Profile that no longer
// exists has no owner and reads as ErrPackGenerationMismatch.
func ensurePackGenerationTx(ctx context.Context, tx *sql.Tx, profileID ProfileID) (ProfileOwnerID, PackGeneration, error) {
	var owner string
	err := tx.QueryRowContext(ctx, `SELECT owner_id FROM profile WHERE id = ?`, profileID).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && owner == "") {
		return "", "", ErrPackGenerationMismatch
	}
	if err != nil {
		return "", "", err
	}
	fresh, err := newPackGeneration()
	if err != nil {
		return "", "", err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO offline_pack_owner_generation (owner_id, generation) VALUES (?, ?)
		ON CONFLICT(owner_id) DO NOTHING`, owner, string(fresh)); err != nil {
		return "", "", err
	}
	var current PackGeneration
	if err := tx.QueryRowContext(ctx, `
		SELECT generation FROM offline_pack_owner_generation WHERE owner_id = ?`, owner).Scan(&current); err != nil {
		return "", "", err
	}
	return ProfileOwnerID(owner), current, nil
}

// replacePackGenerationTx gives the Profile's owner a new generation. It runs
// in the transaction that removes the owner's pack rows, so a build admitted
// before the deletion cannot seal after it. A Profile with no owner is left
// alone.
func replacePackGenerationTx(ctx context.Context, tx *sql.Tx, profileID ProfileID) error {
	fresh, err := newPackGeneration()
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO offline_pack_owner_generation (owner_id, generation)
		SELECT owner_id, ? FROM profile WHERE id = ? AND owner_id <> ''
		ON CONFLICT(owner_id) DO UPDATE SET generation = excluded.generation`, string(fresh), profileID)
	return err
}

// CurrentPackGeneration returns the Profile owner's current pack generation,
// minting it on first use. A Profile that no longer exists answers
// ErrPackGenerationMismatch.
func (s *Store) CurrentPackGeneration(ctx context.Context, profileID ProfileID) (PackGeneration, error) {
	if profileID == "" {
		return "", ValidationError("profile ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return "", err
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	_, current, err := ensurePackGenerationTx(ctx, tx, profileID)
	if err != nil {
		return "", err
	}
	return current, tx.Commit()
}

// sealablePackOwnerTx admits a pack seal (CORE-3620). It fills an empty
// ClientKey and PackGeneration from the pending build row, then requires the
// Profile's owner to still exist, to match pack.OwnerID when one is set, and
// the admitted generation to be the owner's current one. A seal with no
// generation and no build row is admitted at this transaction. Any refusal is
// ErrPackGenerationMismatch, and the caller writes nothing.
func sealablePackOwnerTx(ctx context.Context, tx *sql.Tx, pack *OfflinePack) (ProfileOwnerID, error) {
	var rowKey string
	var rowGeneration PackGeneration
	err := tx.QueryRowContext(ctx, `
		SELECT client_key, pack_generation FROM offline_pack_build WHERE pack_id = ? AND profile_id = ?
	`, pack.ID, pack.ProfileID).Scan(&rowKey, &rowGeneration)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if pack.ClientKey == "" {
		pack.ClientKey = rowKey
	}
	if pack.PackGeneration == "" {
		pack.PackGeneration = rowGeneration
	}
	owner, current, err := ensurePackGenerationTx(ctx, tx, pack.ProfileID)
	if err != nil {
		return "", err
	}
	if pack.OwnerID != "" && pack.OwnerID != owner {
		return "", ErrPackGenerationMismatch
	}
	if pack.PackGeneration != "" && pack.PackGeneration != current {
		return "", ErrPackGenerationMismatch
	}
	return owner, nil
}

// OfflinePackList is a Profile's Offline Pack list with its owner's pack
// generation (CORE-3620, C9 and W3): the builds that have not sealed and the
// sealed packs, newest-updated first.
type OfflinePackList struct {
	PackGeneration PackGeneration
	Builds         []OfflinePackBuild
	Packs          []OfflinePack
}

// OfflinePackListForProfile reads the Profile owner's pack generation, its
// pending builds and its packs in one catalog transaction, minting the
// generation on first use. A deletion that removes the owner's pack rows
// replaces the generation in its own catalog transaction, so it lands wholly
// before or wholly after this read: the list never pairs a generation with
// rows from the other side of a deletion. A Profile that no longer exists
// answers ErrPackGenerationMismatch.
func (s *Store) OfflinePackListForProfile(ctx context.Context, profileID ProfileID) (OfflinePackList, error) {
	if profileID == "" {
		return OfflinePackList{}, ValidationError("profile ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return OfflinePackList{}, err
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return OfflinePackList{}, err
	}
	defer tx.Rollback()
	_, generation, err := ensurePackGenerationTx(ctx, tx, profileID)
	if err != nil {
		return OfflinePackList{}, err
	}
	if s.offlinePackListHook != nil {
		s.offlinePackListHook()
	}
	builds, err := queryOfflinePackBuildsForProfile(ctx, tx, profileID)
	if err != nil {
		return OfflinePackList{}, err
	}
	packs, err := queryOfflinePacksForProfile(ctx, tx, profileID)
	if err != nil {
		return OfflinePackList{}, err
	}
	if err := tx.Commit(); err != nil {
		return OfflinePackList{}, err
	}
	return OfflinePackList{PackGeneration: generation, Builds: builds, Packs: packs}, nil
}
