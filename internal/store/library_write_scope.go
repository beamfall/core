package store

import (
	"context"
	"database/sql"
	"slices"
)

// WithWriteScope binds an authenticated filter to its Profile and session.
// A Profile-bound key has no session and cannot Reveal. Filters used by
// server jobs and unbound API credentials have neither identity.
func (f LibraryFilter) WithWriteScope(profile ProfileID, session SessionID) LibraryFilter {
	f.writeProfile = profile
	f.writeSession = session
	return f
}

// liveLibraryWriteFilter narrows a request filter to current catalog policy
// (CORE-3164). The caller holds the catalog writer through the mutation's
// commit, including when the write targets an encrypted plane.
func (s *Store) liveLibraryWriteFilter(ctx context.Context, catalog *sql.Tx, filter LibraryFilter) (LibraryFilter, error) {
	if filter.writeProfile == "" && filter.writeSession == "" {
		return filter, nil
	}
	var revealed bool
	if filter.writeSession != "" {
		session, err := readSession(ctx, catalog, filter.writeSession)
		if err != nil {
			return LibraryFilter{}, err
		}
		if session.ProfileID != filter.writeProfile {
			return LibraryFilter{}, ErrSessionProfileMismatch
		}
		if session.DeviceID != "" {
			device, err := readDevice(ctx, catalog, session.DeviceID)
			if err != nil {
				return LibraryFilter{}, err
			}
			if device.Revoked {
				return LibraryFilter{}, ErrDeviceRevoked
			}
		}
		if !session.ExpiresAt.IsZero() && !s.now().Before(session.ExpiresAt) {
			return LibraryFilter{}, ErrSessionExpired
		}
		revealed = session.Revealed
	}
	profile, err := readProfile(ctx, catalog, filter.writeProfile)
	if err != nil {
		return LibraryFilter{}, err
	}
	if profile.Disabled {
		return LibraryFilter{}, ErrProfileDisabled
	}
	allowed := make([]LibraryID, 0, len(filter.AllowedIDs))
	for _, id := range profile.Library {
		if (filter.AllLibraries && len(filter.AllowedIDs) == 0) || slices.Contains(filter.AllowedIDs, id) {
			allowed = append(allowed, id)
		}
	}
	filter.AllowedIDs = allowed
	filter.AllLibraries = false
	filter.Revealed = filter.Revealed && revealed && profile.Kind == ProfileAdult
	return filter, nil
}

// beginCatalogPlaneWrite takes the shared writer first so an encrypted write
// can hold catalog policy stable through its commit. close releases both
// transactions and can also be called before publishing post-commit effects.
func (s *Store) beginCatalogPlaneWrite(ctx context.Context, plane catalogPlane) (catalog, tx *sql.Tx, closeWrite func(), err error) {
	if !plane.encrypted {
		tx, err := s.catalogW.BeginTx(ctx, nil)
		if err != nil {
			return nil, nil, nil, err
		}
		return tx, tx, func() { _ = tx.Rollback() }, nil
	}
	catalog, closeCatalog, err := beginCatalogPolicyTx(ctx, s.catalogW)
	if err != nil {
		return nil, nil, nil, err
	}
	tx, err = plane.writer.BeginTx(ctx, nil)
	if err != nil {
		closeCatalog()
		return nil, nil, nil, err
	}
	return catalog, tx, func() {
		_ = tx.Rollback()
		closeCatalog()
	}, nil
}

// visibleSharedMediaForWriteTx is for mutations whose payload stays on the
// shared plane. It also excludes shared copies awaiting encrypted evacuation.
func visibleSharedMediaForWriteTx(ctx context.Context, tx *sql.Tx, id MediaID, filter LibraryFilter) (Media, error) {
	readers := mediaReaders{catalog: tx}
	visible, err := visibleMediaBatch(ctx, readers, []MediaID{id}, filter)
	if err != nil {
		return Media{}, err
	}
	media, ok := visible[id]
	if !ok {
		return Media{}, errPlaneMediaNotFound
	}
	var encrypted bool
	if err := tx.QueryRowContext(ctx, `SELECT encrypted FROM library WHERE id = ?`, media.LibraryID).Scan(&encrypted); err != nil {
		return Media{}, err
	}
	if encrypted {
		return Media{}, errPlaneMediaNotFound
	}
	return media, nil
}
