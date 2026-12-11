package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"time"
)

// Seed from folder (CORE-2964). A Library may already hold years of feed
// downloads made by another app. The seed job (internal/ingest) matches each
// folder's files to a feed and associates them with a Subscription, so the
// poller never downloads them again. The store side is the file listing, the
// per-folder outcome rows and nothing else: it never moves or deletes a file.

// SeedFolderState is a seeded folder's outcome.
type SeedFolderState string

const (
	// SeedFolderPending waits for a Manager to accept or skip it.
	SeedFolderPending SeedFolderState = "pending"
	// SeedFolderAccepted was associated with SubscriptionID.
	SeedFolderAccepted SeedFolderState = "accepted"
	// SeedFolderSkipped was set aside by a Manager; reruns leave it alone.
	SeedFolderSkipped SeedFolderState = "skipped"
)

// SeedFolder is one evaluated folder. ProposedFeedURL is secret class: it may
// come from a file tag, so it is never logged.
type SeedFolder struct {
	LibraryID       LibraryID
	Folder          string
	State           SeedFolderState
	ProposedFeedURL string
	ProposedTitle   string
	SubscriptionID  SubscriptionID
	// FileCount is the folder's audio files; StrongCount those matched by
	// entry GUID or enclosure filename; MatchedCount every match including
	// title, date and duration; DuplicateCount files that matched an entry
	// another file already claimed.
	FileCount      int
	StrongCount    int
	MatchedCount   int
	DuplicateCount int
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// SeedFile is one live audio file of a plaintext Library under a seed folder.
type SeedFile struct {
	MediaID         MediaID
	Path            string
	Title           string
	DurationSeconds int
	// Associated reports that a Subscription already records this file as
	// one of its entries.
	Associated bool
}

// SeedFolderFiles lists the live, non-provisional audio files under folder,
// which must lie inside one of the Library's roots. Encrypted Libraries are
// refused: their files and feed state never enter the shared catalog.
func (s *Store) SeedFolderFiles(ctx context.Context, libraryID LibraryID, folder string) ([]SeedFile, error) {
	folder, err := s.seedFolderPath(ctx, libraryID, folder)
	if err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	low, high := seedPathRange(folder)
	seen := map[string]bool{}
	rows, err := s.catalogR.QueryContext(ctx, `
		SELECT path FROM subscription_seen_entry WHERE path >= ? AND path < ?
	`, low, high)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			_ = rows.Close()
			return nil, err
		}
		seen[path] = true
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	rows, err = s.catalogR.QueryContext(ctx, `
		SELECT mf.media_id, mf.path, m.title, m.duration_seconds
		FROM media_file mf
		JOIN media m ON m.id = mf.media_id
		WHERE m.library_id = ? AND m.media_class = ?
		  AND m.trashed_at_ms IS NULL AND mf.missing_at_ms IS NULL AND mf.provisional = 0
		  AND mf.path >= ? AND mf.path < ?
		ORDER BY mf.path
	`, libraryID, MediaClassAudio, low, high)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var files []SeedFile
	for rows.Next() {
		var f SeedFile
		if err := rows.Scan(&f.MediaID, &f.Path, &f.Title, &f.DurationSeconds); err != nil {
			return nil, err
		}
		if !pathWithinRoot(folder, f.Path) {
			continue
		}
		f.Associated = seen[f.Path]
		files = append(files, f)
	}
	return files, rows.Err()
}

// SeedFolderPath cleans folder and checks it can be seeded: an absolute path
// inside a root of a plaintext Library.
func (s *Store) SeedFolderPath(ctx context.Context, libraryID LibraryID, folder string) (string, error) {
	return s.seedFolderPath(ctx, libraryID, folder)
}

// seedFolderPath cleans folder and checks it lies inside a root of a
// plaintext Library.
func (s *Store) seedFolderPath(ctx context.Context, libraryID LibraryID, folder string) (string, error) {
	folder = strings.TrimSpace(folder)
	if folder == "" || !filepath.IsAbs(folder) {
		return "", ValidationError("seed folder must be an absolute path")
	}
	folder = filepath.Clean(folder)
	encrypted, err := s.LibraryEncrypted(ctx, libraryID)
	if err != nil {
		return "", err
	}
	if encrypted {
		return "", ErrEncryptedLibrarySubscription
	}
	roots, err := s.LibraryRoots(ctx, libraryID)
	if err != nil {
		return "", err
	}
	for _, root := range roots {
		if pathWithinRoot(root, folder) {
			return folder, nil
		}
	}
	return "", ValidationError("seed folder is not inside a Library root")
}

// seedPathRange is the half-open path range of everything below folder:
// '0' is the byte after the separator.
func seedPathRange(folder string) (string, string) {
	prefix := strings.TrimSuffix(folder, string(filepath.Separator))
	return prefix + string(filepath.Separator), prefix + string(rune(filepath.Separator+1))
}

const seedFolderColumns = `SELECT library_id, folder, state, proposed_feed_url, proposed_title, subscription_id,
	file_count, strong_count, matched_count, duplicate_count, created_at_ms, updated_at_ms
	FROM subscription_seed_folder`

// SubscriptionSeedFolder reads one folder's outcome; ok is false when the
// folder was never evaluated.
func (s *Store) SubscriptionSeedFolder(ctx context.Context, libraryID LibraryID, folder string) (SeedFolder, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return SeedFolder{}, false, err
	}
	row, err := scanSeedFolder(s.catalogR.QueryRowContext(ctx, seedFolderColumns+` WHERE library_id = ? AND folder = ?`,
		libraryID, filepath.Clean(folder)).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return SeedFolder{}, false, nil
	}
	return row, err == nil, err
}

// SubscriptionSeedFolders lists a Library's evaluated folders by path: the
// review list.
func (s *Store) SubscriptionSeedFolders(ctx context.Context, libraryID LibraryID) ([]SeedFolder, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	rows, err := s.catalogR.QueryContext(ctx, seedFolderColumns+` WHERE library_id = ? ORDER BY folder`, libraryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SeedFolder
	for rows.Next() {
		row, err := scanSeedFolder(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// RecordSubscriptionSeedFolder stores a folder's outcome. A row whose
// outcome is unchanged keeps its timestamps, so a rerun over the same files
// writes nothing. A skipped folder stays skipped, and a pending outcome never
// replaces an accepted one. changed reports whether a row was written.
func (s *Store) RecordSubscriptionSeedFolder(ctx context.Context, folder SeedFolder, now time.Time) (bool, error) {
	if folder.LibraryID == "" || strings.TrimSpace(folder.Folder) == "" {
		return false, ValidationError("seed folder needs a Library and a path")
	}
	switch folder.State {
	case SeedFolderPending, SeedFolderAccepted, SeedFolderSkipped:
	default:
		return false, ValidationError("seed folder state is invalid")
	}
	at := now.UTC().UnixMilli()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	result, err := s.catalogW.ExecContext(ctx, `
		INSERT INTO subscription_seed_folder(library_id, folder, state, proposed_feed_url, proposed_title,
		  subscription_id, file_count, strong_count, matched_count, duplicate_count, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(library_id, folder) DO UPDATE SET
		  state = excluded.state, proposed_feed_url = excluded.proposed_feed_url,
		  proposed_title = excluded.proposed_title, subscription_id = excluded.subscription_id,
		  file_count = excluded.file_count, strong_count = excluded.strong_count,
		  matched_count = excluded.matched_count, duplicate_count = excluded.duplicate_count,
		  updated_at_ms = excluded.updated_at_ms
		WHERE subscription_seed_folder.state <> 'skipped'
		  AND NOT (subscription_seed_folder.state = 'accepted' AND excluded.state = 'pending')
		  AND (subscription_seed_folder.state, subscription_seed_folder.proposed_feed_url,
		       subscription_seed_folder.proposed_title, subscription_seed_folder.subscription_id,
		       subscription_seed_folder.file_count, subscription_seed_folder.strong_count,
		       subscription_seed_folder.matched_count, subscription_seed_folder.duplicate_count)
		      IS NOT (excluded.state, excluded.proposed_feed_url, excluded.proposed_title, excluded.subscription_id,
		       excluded.file_count, excluded.strong_count, excluded.matched_count, excluded.duplicate_count)
	`, folder.LibraryID, filepath.Clean(folder.Folder), folder.State, folder.ProposedFeedURL, folder.ProposedTitle,
		folder.SubscriptionID, folder.FileCount, folder.StrongCount, folder.MatchedCount, folder.DuplicateCount, at, at)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	return affected > 0, err
}

// SkipSubscriptionSeedFolder sets a pending folder aside. Its files stay
// plain Library audio; reruns leave the folder alone.
func (s *Store) SkipSubscriptionSeedFolder(ctx context.Context, libraryID LibraryID, folder string, now time.Time) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	result, err := s.catalogW.ExecContext(ctx, `
		UPDATE subscription_seed_folder SET state = 'skipped', updated_at_ms = ?
		WHERE library_id = ? AND folder = ? AND state = 'pending'
	`, now.UTC().UnixMilli(), libraryID, filepath.Clean(folder))
	if err != nil {
		return err
	}
	return requireOneRow(result, ValidationError("no pending seed folder at that path"))
}

func scanSeedFolder(scan func(...any) error) (SeedFolder, error) {
	var f SeedFolder
	var created, updated int64
	if err := scan(&f.LibraryID, &f.Folder, &f.State, &f.ProposedFeedURL, &f.ProposedTitle, &f.SubscriptionID,
		&f.FileCount, &f.StrongCount, &f.MatchedCount, &f.DuplicateCount, &created, &updated); err != nil {
		return SeedFolder{}, err
	}
	f.CreatedAt = time.UnixMilli(created).UTC()
	f.UpdatedAt = time.UnixMilli(updated).UTC()
	return f, nil
}
