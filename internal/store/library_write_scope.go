package store

import (
	"context"
	"database/sql"
	"slices"
)

// LibraryWriteRequirements records the authorization requirements of a resolver.
type LibraryWriteRequirements uint8

const (
	LibraryWriteManager LibraryWriteRequirements = 1 << iota
	LibraryWriteAdult
)

type libraryWriteScope struct {
	profile      ProfileID
	session      SessionID
	requirements LibraryWriteRequirements
}

func (scope libraryWriteScope) bound() bool {
	return scope.profile != "" || scope.session != ""
}

// WithWriteScope binds a Profile and optional session to a request filter.
// A Profile-bound worker or key has no session and cannot Reveal.
func (f LibraryFilter) WithWriteScope(profile ProfileID, session SessionID, requirements LibraryWriteRequirements) LibraryFilter {
	f.writeScope = libraryWriteScope{profile: profile, session: session, requirements: requirements}
	return f
}

// SnapshotLibraryWriteFilter resolves policy before a Profile-bound worker
// admits a write. The mutation must still resolve live policy under its writer.
func (s *Store) SnapshotLibraryWriteFilter(ctx context.Context, filter LibraryFilter) (LibraryFilter, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return LibraryFilter{}, err
	}
	tx, err := s.catalogR.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return LibraryFilter{}, err
	}
	defer tx.Rollback()
	return s.liveLibraryWriteFilter(ctx, tx, filter)
}

// liveLibraryWriteFilter resolves authorization from one catalog snapshot.
// A mutation must hold the catalog writer through commit, including private
// writes (ADR-0010 Reveal, ADR-0113 ceilings and grants, ADR-0240 device role).
func (s *Store) liveLibraryWriteFilter(ctx context.Context, catalog *sql.Tx, filter LibraryFilter) (LibraryFilter, error) {
	scope := filter.writeScope
	if !scope.bound() {
		return filter, nil
	}
	var session Session
	var device Device
	if scope.session != "" {
		var err error
		session, err = readSession(ctx, catalog, scope.session)
		if err != nil {
			return LibraryFilter{}, err
		}
		if session.ProfileID != scope.profile {
			return LibraryFilter{}, ErrSessionProfileMismatch
		}
		if session.Kind != SessionKindEnrolled {
			return LibraryFilter{}, ErrSessionNotFound
		}
		device, err = readDevice(ctx, catalog, session.DeviceID)
		if err != nil {
			return LibraryFilter{}, err
		}
		if device.Revoked {
			return LibraryFilter{}, ErrDeviceRevoked
		}
		if device.PlayerProfileID != "" && device.PlayerProfileID != scope.profile {
			return LibraryFilter{}, ErrSessionProfileMismatch
		}
	}
	profile, err := readProfile(ctx, catalog, scope.profile)
	if err != nil {
		return LibraryFilter{}, err
	}
	if profile.Disabled {
		return LibraryFilter{}, ErrProfileDisabled
	}
	if scope.requirements&LibraryWriteAdult != 0 && profile.Kind != ProfileAdult {
		return LibraryFilter{}, errPlaneMediaNotFound
	}
	if scope.requirements&LibraryWriteManager != 0 &&
		(device.Role != DeviceRoleManager || device.PlayerProfileID != "" || profile.Kind == ProfilePlayer) {
		return LibraryFilter{}, errPlaneMediaNotFound
	}
	if !session.ExpiresAt.IsZero() && !s.serverNow().Before(session.ExpiresAt) {
		return LibraryFilter{}, ErrSessionExpired
	}

	allowed := make([]LibraryID, 0, len(profile.Library))
	for _, id := range profile.Library {
		if (len(filter.AllowedIDs) == 0 && filter.AllLibraries) || slices.Contains(filter.AllowedIDs, id) {
			allowed = append(allowed, id)
		}
	}
	filter.AllowedIDs, filter.AllLibraries = allowed, false
	filter.Revealed = filter.Revealed && session.Revealed && profile.Kind == ProfileAdult
	filter.Certification = s.CertificationConstraints(profile.CertificationCeilings)
	filter.PlaybackGate = true
	filter.GrantedMediaIDs = nil
	if profile.Kind == ProfileManaged {
		filter.GrantedMediaIDs, err = readGrantedMediaIDs(ctx, catalog, profile.ID)
		if err != nil {
			return LibraryFilter{}, err
		}
	}
	return filter, nil
}

// visibleLibraryWriteMedia checks the two policies independently. A grant in
// one policy cannot bypass a ceiling applied by the other.
func visibleLibraryWriteMedia(ctx context.Context, readers mediaReaders, ids []MediaID, request, live LibraryFilter) (map[MediaID]Media, error) {
	visible, err := visibleMediaBatch(ctx, readers, ids, live)
	if err != nil || len(visible) == 0 || !request.writeScope.bound() {
		return visible, err
	}
	request.PlaybackGate = true
	original, err := visibleMediaBatch(ctx, readers, ids, request)
	if err != nil {
		return nil, err
	}
	for id, medium := range visible {
		if prior, ok := original[id]; !ok || prior.LibraryID != medium.LibraryID {
			delete(visible, id)
		}
	}
	return visible, nil
}

// beginCatalogPlaneWrite reserves the catalog writer before the private writer.
// The catalog reservation survives cancellation until the private tx is settled.
func (s *Store) beginCatalogPlaneWrite(ctx context.Context, plane catalogPlane) (catalog, tx *sql.Tx, release func(), err error) {
	if !plane.encrypted {
		tx, err := s.catalogW.BeginTx(ctx, nil)
		if err != nil {
			return nil, nil, nil, err
		}
		return tx, tx, func() { _ = tx.Rollback() }, nil
	}
	catalog, releaseCatalog, err := beginCatalogPolicyTx(ctx, s.catalogW)
	if err != nil {
		return nil, nil, nil, err
	}
	tx, err = plane.writer.BeginTx(ctx, nil)
	if err != nil {
		releaseCatalog()
		return nil, nil, nil, err
	}
	return catalog, tx, func() {
		_ = tx.Rollback()
		releaseCatalog()
	}, nil
}

func (plane catalogPlane) writeMediaReaders(catalog, tx *sql.Tx) mediaReaders {
	readers := mediaReaders{catalog: catalog, skipShared: plane.encrypted}
	if plane.encrypted {
		readers.encrypted = func(id LibraryID) rowsQueryer {
			if id == plane.libraryID {
				return tx
			}
			return nil
		}
	}
	return readers
}
