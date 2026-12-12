package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ErrOfflinePackAuthorizationChanged means the final policy or Media
// visibility could no longer authorize publication at commit.
var ErrOfflinePackAuthorizationChanged = errors.New("offline pack authorization changed")

// errOfflinePackPolicyWritten is the one refusal CreateAuthorizedOfflinePack
// retries: a catalog the snapshot read was written by another connection.
var errOfflinePackPolicyWritten = fmt.Errorf("%w: a policy catalog was written", ErrOfflinePackAuthorizationChanged)

// offlinePackAuthorizationAttempts bounds CreateAuthorizedOfflinePack's
// authorizations, the first included.
const offlinePackAuthorizationAttempts = 3

// OfflinePackPublication binds the final policy reads to a commit-time clock
// and to the encrypted Libraries' Seal state. Guard must invoke commit while
// holding that state stable, or return an error without invoking it.
type OfflinePackPublication struct {
	SessionID SessionID
	Now       func() time.Time
	Guard     func(commit func() error) error
}

// CreateAuthorizedOfflinePack runs the caller's final authorization and manifest
// signing before publishing a pack. A write to any catalog read by the check
// invalidates that authorization, including a write that restores an old value.
//
// data_version cannot tell another build's progress write from a policy
// change (CORE-3735), so that one refusal is retried: each retry takes a fresh
// snapshot, re-runs the caller's whole authorization against it and repeats
// every commit-time check. A retry whose authorization fails, or that comes
// back with a different Reveal expiry, refuses with
// ErrOfflinePackAuthorizationChanged. Every other refusal (Reveal or schedule
// expiry at commit, a Seal or plane change) is final.
func (s *Store) CreateAuthorizedOfflinePack(ctx context.Context, pack OfflinePack, items []OfflinePackItem, now time.Time, publication OfflinePackPublication, authorize func() (string, time.Time, error)) (OfflinePack, error) {
	if publication.Guard == nil {
		return OfflinePack{}, ErrOfflinePackAuthorizationChanged
	}
	if publication.Now == nil {
		publication.Now = time.Now
	}
	var firstRevealUntil time.Time
	var err error
	for attempt := range offlinePackAuthorizationAttempts {
		var created OfflinePack
		created, err = s.createAuthorizedOfflinePackOnce(ctx, pack, items, now, publication, func() (string, time.Time, error) {
			manifest, revealUntil, err := authorize()
			if attempt == 0 {
				firstRevealUntil = revealUntil
				return manifest, revealUntil, err
			}
			if err != nil {
				return "", time.Time{}, fmt.Errorf("%w: %w", ErrOfflinePackAuthorizationChanged, err)
			}
			if !revealUntil.Equal(firstRevealUntil) {
				return "", time.Time{}, fmt.Errorf("%w: Reveal expiry moved", ErrOfflinePackAuthorizationChanged)
			}
			return manifest, revealUntil, nil
		})
		if !errors.Is(err, errOfflinePackPolicyWritten) {
			return created, err
		}
	}
	return OfflinePack{}, err
}

func (s *Store) createAuthorizedOfflinePackOnce(ctx context.Context, pack OfflinePack, items []OfflinePackItem, now time.Time, publication OfflinePackPublication, authorize func() (string, time.Time, error)) (OfflinePack, error) {
	snapshot, err := s.offlinePackPolicySnapshot(ctx, pack.LibraryIDs)
	for _, read := range snapshot {
		defer read.db.Close()
		defer read.conn.Close()
	}
	if err != nil {
		return OfflinePack{}, err
	}
	manifest, revealUntil, err := authorize()
	if err != nil {
		return OfflinePack{}, err
	}
	pack.Manifest = manifest
	return s.createOfflinePack(ctx, pack, items, now, &offlinePackAuthorization{
		snapshot: snapshot, publication: publication, revealUntil: revealUntil,
	})
}

type offlinePackAuthorization struct {
	snapshot    []offlinePackPolicyRead
	publication OfflinePackPublication
	revealUntil time.Time
}

func (a *offlinePackAuthorization) commit(ctx context.Context, tx *sql.Tx, profileID ProfileID, kind ProfileKind) error {
	if a == nil {
		return tx.Commit()
	}
	var windows []ProfileAccessWindow
	var extensionUntil time.Time
	if kind == ProfileManaged {
		var err error
		windows, err = readProfileAccessWindows(ctx, tx, profileID)
		if err != nil {
			return err
		}
		if len(windows) != 0 && a.publication.SessionID != "" {
			extensionUntil, err = extensionGrantExpiresAt(ctx, tx, profileID, a.publication.SessionID)
			if err != nil {
				return err
			}
		}
	}
	return a.publication.Guard(func() error {
		at := a.publication.Now()
		if !a.revealUntil.IsZero() && !at.Before(a.revealUntil) {
			return ErrOfflinePackAuthorizationChanged
		}
		if !AllowedAt(windows, at.Local()) && (extensionUntil.IsZero() || !at.Before(extensionUntil)) {
			return ErrOfflinePackAuthorizationChanged
		}
		return tx.Commit()
	})
}

type offlinePackPolicyRead struct {
	db        *sql.DB
	conn      *sql.Conn
	version   int64
	libraryID LibraryID
	plane     *sql.DB
}

func (s *Store) offlinePackPolicySnapshot(ctx context.Context, libraries []LibraryID) ([]offlinePackPolicyRead, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	catalog, err := captureOfflinePackPolicyRead(ctx, s.catalogPath)
	if err != nil {
		return nil, err
	}
	snapshot := []offlinePackPolicyRead{catalog}
	for _, id := range libraries {
		plane, err := s.catalogPlaneForLibraryLocked(ctx, id)
		if err != nil {
			return snapshot, err
		}
		if !plane.encrypted {
			continue
		}
		read, err := captureOfflinePackPolicyRead(ctx, s.encryptedDBs[id].workingPath)
		if err != nil {
			return snapshot, err
		}
		read.libraryID, read.plane = id, plane.reader
		snapshot = append(snapshot, read)
	}
	return snapshot, nil
}

func captureOfflinePackPolicyRead(ctx context.Context, path string) (offlinePackPolicyRead, error) {
	// data_version is comparable only on the same SQLite connection. Use a
	// dedicated connection so concurrent builds cannot exhaust the read pool.
	db, err := sql.Open("sqlite", sqliteDSN(path, []string{"busy_timeout(10000)"}, "")+"&mode=ro")
	if err != nil {
		return offlinePackPolicyRead{}, err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		_ = db.Close()
		return offlinePackPolicyRead{}, err
	}
	var version int64
	if err := conn.QueryRowContext(ctx, "PRAGMA data_version").Scan(&version); err != nil {
		_ = conn.Close()
		_ = db.Close()
		return offlinePackPolicyRead{}, err
	}
	return offlinePackPolicyRead{db: db, conn: conn, version: version}, nil
}

func (s *Store) checkOfflinePackPolicyLocked(ctx context.Context, snapshot []offlinePackPolicyRead) error {
	for _, read := range snapshot {
		if read.plane != nil {
			current := s.encryptedDBs[read.libraryID]
			if current == nil || current.reader != read.plane {
				return ErrOfflinePackAuthorizationChanged
			}
		}
		var version int64
		if err := read.conn.QueryRowContext(ctx, "PRAGMA data_version").Scan(&version); err != nil {
			return err
		}
		if version != read.version {
			return errOfflinePackPolicyWritten
		}
	}
	return nil
}
