package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// Reads behind the Library Automation Contract (ADR-0159 §2): find Media by
// a file path or by a scraper match, and tell trashed Media from present ones.
// None of them filters visibility on its own except VisibleMediaTrashState;
// callers pass their ids through it before answering.

// MetadataScraper names one plugin scraper whose stored metadata matches are
// searched by candidate identifier.
type MetadataScraper struct {
	PluginID  string
	ScraperID string
}

// MediaIDsByFilePath returns the Media owning a file stored at path and not
// marked missing, on every readable catalog plane. The path must be absolute;
// it is cleaned before the exact match.
func (s *Store) MediaIDsByFilePath(ctx context.Context, path string) ([]MediaID, error) {
	if path == "" || !filepath.IsAbs(path) {
		return nil, ValidationError("path must be absolute")
	}
	path = filepath.Clean(path)
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	var ids []MediaID
	for _, plane := range s.allCatalogPlanesLocked() {
		found, err := queryMediaIDs(ctx, plane.reader,
			`SELECT DISTINCT media_id FROM media_file WHERE path = ? AND missing_at_ms IS NULL`, path)
		if err != nil {
			return nil, err
		}
		ids = append(ids, found...)
	}
	slices.Sort(ids)
	return slices.Compact(ids), nil
}

// MediaIDsByMetadataCandidate returns the Media whose stored metadata match
// came from one of scrapers with the given candidate identifier, on every
// readable catalog plane. Trashed Media are included.
func (s *Store) MediaIDsByMetadataCandidate(ctx context.Context, scrapers []MetadataScraper, candidate string) ([]MediaID, error) {
	candidate = strings.TrimSpace(candidate)
	if candidate == "" || len(scrapers) == 0 {
		return nil, nil
	}
	clauses := make([]string, 0, len(scrapers))
	args := make([]any, 0, 1+2*len(scrapers))
	args = append(args, candidate)
	for _, scraper := range scrapers {
		clauses = append(clauses, "(plugin_id = ? AND scraper_id = ?)")
		args = append(args, scraper.PluginID, scraper.ScraperID)
	}
	// #nosec G201 -- only fixed clause literals are interpolated; every value is a bound arg.
	query := fmt.Sprintf(`SELECT media_id FROM media_metadata_provenance WHERE candidate_id = ? AND (%s)`,
		strings.Join(clauses, " OR "))
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	var ids []MediaID
	for _, plane := range s.allCatalogPlanesLocked() {
		found, err := queryMediaIDs(ctx, plane.reader, query, args...)
		if err != nil {
			return nil, err
		}
		ids = append(ids, found...)
	}
	slices.Sort(ids)
	return slices.Compact(ids), nil
}

// VisibleMediaTrashState reports, for each of ids that the filter's Libraries
// and certification rules admit, whether it is trashed. Trashed Media are
// admitted here, unlike VisibleMediaBatch; ids the filter hides and purged ids
// are absent from the result, so the two are indistinguishable.
func (s *Store) VisibleMediaTrashState(ctx context.Context, ids []MediaID, filter LibraryFilter) (map[MediaID]bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	readers := s.mediaReadersLocked()
	readers.includeTrashed = true
	// The scan sees every row read; only the rows the filter then admits are
	// emitted, so the answer is built in emit.
	scanned := make(map[MediaID]bool, len(ids))
	trashed := make(map[MediaID]bool, len(ids))
	err := eachVisibleMedia(ctx, readers, ids, filter, "m.id, m.library_id, m.trashed_at_ms IS NOT NULL", func(rows *sql.Rows) (Media, error) {
		var media Media
		var isTrashed bool
		if err := rows.Scan(&media.ID, &media.LibraryID, &isTrashed); err != nil {
			return Media{}, err
		}
		scanned[media.ID] = isTrashed
		return media, nil
	}, func(media Media) {
		trashed[media.ID] = scanned[media.ID]
	})
	if err != nil {
		return nil, err
	}
	return trashed, nil
}

func queryMediaIDs(ctx context.Context, reader *sql.DB, query string, args ...any) ([]MediaID, error) {
	rows, err := reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []MediaID
	for rows.Next() {
		var id MediaID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
