package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/fnv"
	"maps"
	"os"
	"slices"
	"strings"
	"time"
)

// libraryScanMountsConfigPrefix keys a Library's recorded mounts in server_config;
// an Encrypted Library keeps them on its own plane instead, since mount points
// name private folders.
const (
	libraryScanMountsConfigPrefix = "library.scan-mounts."
	encryptedScanMountsKey        = "scan_mounts"
)

// ScanMount is a drive that holds a Library's files, as its scans last knew it
// (CORE-5048). Scans record them by mount point, the one last seen there first.
type ScanMount struct {
	// Filesystem is an opaque ID of the filesystem mounted there, "" when files
	// may be on a drive that no scan has seen.
	Filesystem string `json:"filesystem,omitempty"`
	// Devices are the device numbers its files were seen with since every one of
	// them last carried the same.
	Devices []int64 `json:"devices,omitempty"`
	// Scanned is set once a finished scan left no file there with the device
	// number of the folder that the drive is mounted on. Until then, files with
	// that number can be on the drive too.
	Scanned bool `json:"scanned,omitempty"`
	// Held is the set of the Library's files there, as the scan that first
	// missed the drive wrote it. It is empty while the drive is there.
	Held []byte `json:"held,omitempty"`
	// Others are the drives seen at the same mount point before, while files that
	// they held stay listed. The drive itself can be among them too, for files
	// that it was not known to hold otherwise.
	Others []ScanMount `json:"others,omitempty"`
}

// Equal reports whether both records say the same.
func (m ScanMount) Equal(other ScanMount) bool {
	return m.Filesystem == other.Filesystem && slices.Equal(m.Devices, other.Devices) && m.Scanned == other.Scanned &&
		bytes.Equal(m.Held, other.Held) && slices.EqualFunc(m.Others, other.Others, ScanMount.Equal)
}

// ScanMountKey is what Held keeps of a path, as eight big-endian bytes.
func ScanMountKey(path string) uint64 {
	hash := fnv.New64a()
	_, _ = hash.Write([]byte(path))
	return hash.Sum64()
}

// hasDriveOf reports whether the drive that a scan last found the file listed at
// path on is mounted at point now. Without it, or when that cannot be told before
// the next scan, a file missing from disk may be on the drive that is away.
func (m ScanMount) hasDriveOf(point, path string) bool {
	if !mountedAt(point) || m.Filesystem == "" {
		return false
	}
	// Listing the folder first makes an automounter mount it.
	entries, listErr := os.ReadDir(point)
	filesystem, err := FilesystemID(point)
	if errors.Is(err, errors.ErrUnsupported) {
		return true // No scan records a mount there.
	}
	if err != nil || filesystem != m.Filesystem {
		return false
	}
	// The ID has a ":" when it names the drive, not only the type of it. Then
	// the device number has to tell, and an empty folder is a drive that is away.
	if !strings.Contains(filesystem, ":") {
		if listErr != nil || len(entries) == 0 {
			return false
		}
		info, err := os.Stat(point) //nolint:gosec // recorded by a scan of the Library.
		if err != nil {
			return false
		}
		device, _, err := mountProbeLocation(point, info)
		if err != nil || !slices.ContainsFunc(m.Devices, func(known int64) bool { return mountProbeDeviceKey(uint64(known)) == device }) { // #nosec G115 -- raw dev_t bits.
			return false
		}
	}
	key := binary.BigEndian.AppendUint64(nil, ScanMountKey(path))
	for _, other := range m.Others {
		for held := range slices.Chunk(other.Held, len(key)) {
			if bytes.Equal(held, key) {
				return false
			}
		}
	}
	return true
}

type scanMountsRecord struct {
	Mounts map[string]ScanMount `json:"mounts"`
}

// LibraryScanMounts reads the Library's recorded mounts, nil when no scan has
// recorded any yet.
func (s *Store) LibraryScanMounts(ctx context.Context, libraryID LibraryID) (map[string]ScanMount, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if err != nil {
		return nil, err
	}
	return readScanMounts(ctx, plane, plane.reader)
}

// UpdateLibraryScanMounts applies update to the Library's recorded mounts in
// one transaction, so scans of different roots do not undo each other, and
// returns the result.
func (s *Store) UpdateLibraryScanMounts(ctx context.Context, libraryID LibraryID, update func(mounts map[string]ScanMount)) (map[string]ScanMount, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if err != nil {
		return nil, err
	}
	tx, err := plane.writer.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	before, err := readScanMounts(ctx, plane, tx)
	if err != nil {
		return nil, err
	}
	mounts := map[string]ScanMount{}
	maps.Copy(mounts, before)
	update(mounts)
	if before != nil && maps.EqualFunc(before, mounts, ScanMount.Equal) {
		return mounts, nil
	}
	value, err := json.Marshal(scanMountsRecord{Mounts: mounts})
	if err != nil {
		return nil, err
	}
	if plane.encrypted {
		_, err = tx.ExecContext(ctx, `
			INSERT INTO encrypted_library_metadata(key, value) VALUES (?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value
		`, encryptedScanMountsKey, string(value))
	} else {
		_, err = tx.ExecContext(ctx, `
			INSERT INTO server_config(key, value, updated_at_ms) VALUES (?, ?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at_ms = excluded.updated_at_ms
		`, libraryScanMountsConfigPrefix+string(libraryID), string(value), time.Now().UnixMilli())
	}
	if err != nil {
		return nil, err
	}
	return mounts, tx.Commit()
}

func readScanMounts(ctx context.Context, plane catalogPlane, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (map[string]ScanMount, error) {
	query, key := `SELECT value FROM server_config WHERE key = ?`, libraryScanMountsConfigPrefix+string(plane.libraryID)
	if plane.encrypted {
		query, key = `SELECT value FROM encrypted_library_metadata WHERE key = ?`, encryptedScanMountsKey
	}
	var value string
	err := q.QueryRowContext(ctx, query, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	record := scanMountsRecord{Mounts: map[string]ScanMount{}}
	if err := json.Unmarshal([]byte(value), &record); err != nil {
		return nil, err
	}
	return record.Mounts, nil
}

// ForEachMediaFileCopyForLibrary streams the path and last-seen time of every
// further copy of the Library's live files.
func (s *Store) ForEachMediaFileCopyForLibrary(ctx context.Context, libraryID LibraryID, yield func(path string, lastSeenAt time.Time) error) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if err != nil {
		return err
	}
	rows, err := plane.reader.QueryContext(ctx, `
		SELECT DISTINCT c.path, c.last_seen_at_ms FROM media_file_copy c
		JOIN media_file f ON f.content_fingerprint = c.content_fingerprint
		JOIN media m ON m.id = f.media_id
		WHERE m.library_id = ? AND m.trashed_at_ms IS NULL
	`, libraryID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var path string
		var lastSeen int64
		if err := rows.Scan(&path, &lastSeen); err != nil {
			return err
		}
		if err := yield(path, millisToTime(lastSeen)); err != nil {
			return err
		}
	}
	return rows.Err()
}
