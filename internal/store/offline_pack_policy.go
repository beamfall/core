package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// ErrOfflinePackAuthorizationChanged means the final authorization reads
// could have observed different policy or Media visibility snapshots.
var ErrOfflinePackAuthorizationChanged = errors.New("offline pack authorization changed")

// CreateAuthorizedOfflinePack runs the caller's final authorization and manifest
// signing before publishing a pack. A write to any catalog read by the check
// invalidates the result, including a write that restores an old value.
func (s *Store) CreateAuthorizedOfflinePack(ctx context.Context, pack OfflinePack, items []OfflinePackItem, now time.Time, authorize func() (string, error)) (OfflinePack, error) {
	snapshot, err := s.offlinePackPolicySnapshot(ctx, pack.LibraryIDs)
	for _, read := range snapshot {
		defer read.db.Close()
		defer read.conn.Close()
	}
	if err != nil {
		return OfflinePack{}, err
	}
	pack.Manifest, err = authorize()
	if err != nil {
		return OfflinePack{}, err
	}
	return s.createOfflinePack(ctx, pack, items, now, snapshot)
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
			return ErrOfflinePackAuthorizationChanged
		}
	}
	return nil
}
