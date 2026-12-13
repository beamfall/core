package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"
)

// LibraryWriteRequirements records the authorization requirements of a resolver.
type LibraryWriteRequirements uint8

const (
	LibraryWriteManager LibraryWriteRequirements = 1 << iota
	LibraryWriteAdult
	LibraryWriteAdmin
)

type libraryWriteScope struct {
	profile      ProfileID
	session      SessionID
	apiTokenID   string
	requirements LibraryWriteRequirements
	expiresAt    time.Time
	adminUntil   time.Time
}

func (scope libraryWriteScope) bound() bool {
	return scope.profile != "" || scope.session != "" || scope.apiTokenID != ""
}

// WithWriteScope binds a Profile and optional session to a request filter.
// A Profile-bound worker or key has no session and cannot Reveal.
func (f LibraryFilter) WithWriteScope(profile ProfileID, session SessionID, requirements LibraryWriteRequirements) LibraryFilter {
	f.writeScope = libraryWriteScope{profile: profile, session: session, requirements: requirements}
	return f
}

// WithAPITokenWriteScope binds a dispatch-authorized admin API token by ID.
func (f LibraryFilter) WithAPITokenWriteScope(id string) LibraryFilter {
	f.writeScope = libraryWriteScope{apiTokenID: id}
	return f
}

func (scope libraryWriteScope) checkDeadline(now time.Time) error {
	if !scope.expiresAt.IsZero() && !now.Before(scope.expiresAt) {
		return ErrSessionExpired
	}
	if scope.requirements&LibraryWriteAdmin != 0 && !now.Before(scope.adminUntil) {
		return errPlaneMediaNotFound
	}
	return nil
}

// commitLibraryWrite checks time-based policy while the catalog writer still
// excludes concurrent credential and policy changes.
func (s *Store) commitLibraryWrite(tx *sql.Tx, live LibraryFilter) error {
	return s.commitLibraryWriteAt(tx, live, s.serverNow())
}

// commitLibraryWriteAt is commitLibraryWrite against an instant the caller
// already checked, so a write that committed another plane on that check
// cannot be refused by a later clock read (CORE-3767).
func (s *Store) commitLibraryWriteAt(tx *sql.Tx, live LibraryFilter, now time.Time) error {
	if live.writeScope.session != "" {
		if err := live.writeScope.checkDeadline(now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// checkLibraryWriteDeadline is commitLibraryWrite's time check for a write
// that commits on another writer while the catalog writer is still reserved.
func (s *Store) checkLibraryWriteDeadline(live LibraryFilter) error {
	if live.writeScope.session != "" {
		return live.writeScope.checkDeadline(s.serverNow())
	}
	return nil
}

// beginLiveLibraryWrite reserves the catalog writer and resolves the live
// write policy under it. The caller writes through catalog, or through a
// second writer reserved after it, and settles that write before release.
func (s *Store) beginLiveLibraryWrite(ctx context.Context, filter LibraryFilter) (catalog *sql.Tx, live LibraryFilter, release func(), err error) {
	catalog, release, err = beginCatalogPolicyTx(ctx, s.catalogW)
	if err != nil {
		return nil, LibraryFilter{}, nil, err
	}
	live, err = s.liveLibraryWriteFilter(ctx, catalog, filter)
	if err != nil {
		release()
		return nil, LibraryFilter{}, nil, err
	}
	return catalog, live, release, nil
}

// checkLibraryWritePolicies runs check under the live policy and, for a bound
// request, under the request policy too, so neither widens the other.
func checkLibraryWritePolicies(request, live LibraryFilter, check func(LibraryFilter) error) error {
	if err := check(live); err != nil {
		return err
	}
	if !request.writeScope.bound() {
		return nil
	}
	return check(request)
}

// liveWriteMediaReaders reads shared Media under the reserved catalog writer
// and private Media from the open Encrypted Library planes.
func (s *Store) liveWriteMediaReaders(catalog *sql.Tx) mediaReaders {
	return mediaReaders{catalog: catalog, encrypted: s.encryptedMediaReaderLocked}
}

// liveWriteMedia returns id when both the request and the live policy admit it.
func (s *Store) liveWriteMedia(ctx context.Context, catalog *sql.Tx, id MediaID, request, live LibraryFilter) (Media, error) {
	visible, err := visibleLibraryWriteMedia(ctx, s.liveWriteMediaReaders(catalog), []MediaID{id}, request, live)
	if err != nil {
		return Media{}, err
	}
	media, ok := visible[id]
	if !ok {
		return Media{}, errPlaneMediaNotFound
	}
	return media, nil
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
	if scope.apiTokenID != "" {
		var revoked bool
		err := catalog.QueryRowContext(ctx, `SELECT revoked FROM api_token WHERE id = ?`, scope.apiTokenID).Scan(&revoked)
		if errors.Is(err, sql.ErrNoRows) || revoked {
			return LibraryFilter{}, errInvalidAPIToken
		}
		return filter, err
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
	if scope.requirements&(LibraryWriteAdult|LibraryWriteAdmin) != 0 && profile.Kind != ProfileAdult {
		return LibraryFilter{}, errPlaneMediaNotFound
	}
	if scope.requirements&(LibraryWriteManager|LibraryWriteAdmin) != 0 &&
		(device.Role != DeviceRoleManager || device.PlayerProfileID != "" || profile.Kind == ProfilePlayer) {
		return LibraryFilter{}, errPlaneMediaNotFound
	}
	scope.expiresAt, scope.adminUntil = session.ExpiresAt, session.AdminUntil
	if err := scope.checkDeadline(s.serverNow()); err != nil {
		return LibraryFilter{}, err
	}
	filter.writeScope = scope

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
	request.PlaybackGate = true
	return visibleScopedWriteMedia(ctx, readers, ids, request, live)
}

// profileStateWriteFilter keeps the request's playback gate for a write of
// the caller's own state (favorites, watch state, own Collections): Media its
// ceiling shows locked stays markable, as the request read admitted it.
func profileStateWriteFilter(request, live LibraryFilter) LibraryFilter {
	live.PlaybackGate = request.PlaybackGate
	return live
}

// visibleProfileStateWriteMedia is visibleLibraryWriteMedia for a write of
// the caller's own state, under profileStateWriteFilter.
func visibleProfileStateWriteMedia(ctx context.Context, readers mediaReaders, ids []MediaID, request, live LibraryFilter) (map[MediaID]Media, error) {
	return visibleScopedWriteMedia(ctx, readers, ids, request, profileStateWriteFilter(request, live))
}

func visibleScopedWriteMedia(ctx context.Context, readers mediaReaders, ids []MediaID, request, live LibraryFilter) (map[MediaID]Media, error) {
	visible, err := visibleMediaBatch(ctx, readers, ids, live)
	if err != nil || len(visible) == 0 || !request.writeScope.bound() {
		return visible, err
	}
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
