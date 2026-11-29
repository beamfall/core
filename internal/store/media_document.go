package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Media document kinds (CORE-2965); the media_document kind CHECK holds the
// same set.
const (
	MediaDocumentChapters   = "chapters"
	MediaDocumentTranscript = "transcript"
)

// Detected Marker methods for chapters that do not come from the file
// itself (CORE-2965). ChapterImportMarkerMethod is the file's own chapters.
const (
	ChapterDocumentMarkerMethod = "chapter-document"
	ChapterNotesMarkerMethod    = "chapter-notes"
)

// MaxMediaDocumentBytes bounds a stored document body.
const MaxMediaDocumentBytes = 4 << 20

// MediaDocument is a remote document stored for one Media item.
type MediaDocument struct {
	MediaID   MediaID
	Kind      string
	SourceURL string
	MediaType string
	Body      []byte
	FetchedAt time.Time
}

func validMediaDocumentKind(kind string) bool {
	return kind == MediaDocumentChapters || kind == MediaDocumentTranscript
}

// PutMediaDocument stores doc, replacing any document of its kind for its
// Media item. Media in an Encrypted Library store none: the call is a no-op.
func (s *Store) PutMediaDocument(ctx context.Context, doc MediaDocument) error {
	return s.PublishMediaDocument(ctx, doc, nil, nil)
}

// PublishMediaDocument commits the document and its derived data together.
// A nil chapter list leaves markers alone. A non-nil empty list clears them.
func (s *Store) PublishMediaDocument(ctx context.Context, doc MediaDocument, chapters []Marker, fields []MediaField) error {
	doc.SourceURL = strings.TrimSpace(doc.SourceURL)
	switch {
	case doc.MediaID == "":
		return ValidationError("media ID is required")
	case !validMediaDocumentKind(doc.Kind):
		return ValidationError("unknown media document kind")
	case doc.SourceURL == "":
		return ValidationError("media document source URL is required")
	case len(doc.Body) > MaxMediaDocumentBytes:
		return ValidationError("media document is too large")
	}
	if doc.Body == nil {
		doc.Body = []byte{}
	}
	if chapters != nil {
		prepared, err := prepareDetectedMarkers(doc.MediaID, ChapterDocumentMarkerMethod, chapters)
		if err != nil {
			return err
		}
		chapters = prepared
	}
	if err := validateMediaFields(fields); err != nil {
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, doc.MediaID)
	if err != nil {
		return err
	}
	if plane.encrypted {
		return nil
	}
	tx, err := plane.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if chapters != nil {
		if err := replaceDetectedMarkersTx(ctx, tx, doc.MediaID, ChapterDocumentMarkerMethod, chapters, doc.FetchedAt); err != nil {
			return err
		}
	}
	wroteFields, err := upsertMediaFieldsTx(ctx, tx, doc.MediaID, fields, MutationSourceHydrated, false)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO media_document(media_id, kind, source_url, media_type, body, fetched_at_ms, published)
		VALUES (?, ?, ?, ?, ?, ?, 1)
		ON CONFLICT(media_id, kind) DO UPDATE SET
			source_url = excluded.source_url,
			media_type = excluded.media_type,
			body = excluded.body,
			fetched_at_ms = excluded.fetched_at_ms,
			published = excluded.published
	`, doc.MediaID, doc.Kind, doc.SourceURL, strings.TrimSpace(doc.MediaType), doc.Body, doc.FetchedAt.UTC().UnixMilli()); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if wroteFields {
		s.emitMediaUpdated(ctx, doc.MediaID)
	}
	return nil
}

// MediaDocumentSources returns the source URL of every fully published
// document for mediaID, keyed by kind, so the poller can skip those URLs.
// It is an ingest read and carries no reveal filter.
func (s *Store) MediaDocumentSources(ctx context.Context, mediaID MediaID) (map[string]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	rows, err := s.catalogR.QueryContext(ctx, `SELECT kind, source_url FROM media_document WHERE media_id = ? AND published = 1`, mediaID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var kind, source string
		if err := rows.Scan(&kind, &source); err != nil {
			return nil, err
		}
		out[kind] = source
	}
	return out, rows.Err()
}

// MediaDocumentFor returns one visible Media item's stored document of kind.
// ok is false when none is stored. Reveal-filtered like every read.
func (s *Store) MediaDocumentFor(ctx context.Context, mediaID MediaID, kind string, filter LibraryFilter) (MediaDocument, bool, error) {
	if mediaID == "" {
		return MediaDocument{}, false, ValidationError("media ID is required")
	}
	if !validMediaDocumentKind(kind) {
		return MediaDocument{}, false, ValidationError("unknown media document kind")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return MediaDocument{}, false, err
	}
	if _, err := s.visibleMediaSQL(ctx, mediaID, filter); err != nil {
		return MediaDocument{}, false, err
	}
	doc := MediaDocument{MediaID: mediaID, Kind: kind}
	var fetchedAt int64
	err := s.catalogR.QueryRowContext(ctx, `
		SELECT source_url, media_type, body, fetched_at_ms FROM media_document
		WHERE media_id = ? AND kind = ?
	`, mediaID, kind).Scan(&doc.SourceURL, &doc.MediaType, &doc.Body, &fetchedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return MediaDocument{}, false, nil
	}
	if err != nil {
		return MediaDocument{}, false, err
	}
	doc.FetchedAt = time.UnixMilli(fetchedAt).UTC()
	return doc, true, nil
}

// chapterMethodRank orders the detected chapter sources: a chapters document
// the publisher wrote beats the file's own chapters, which beat timestamps
// read from the item's description. Zero is not a chapter source.
func chapterMethodRank(method string) int {
	switch method {
	case ChapterDocumentMarkerMethod:
		return 3
	case ChapterImportMarkerMethod:
		return 2
	case ChapterNotesMarkerMethod:
		return 1
	}
	return 0
}

// PreferredChapterMarkers drops detected chapter Markers whose source is
// outranked by another source present in markers (CORE-2965), so one
// Media item never shows two chapter lists. Manual Markers and every other
// detected method pass through; order is kept.
func PreferredChapterMarkers(markers []Marker) []Marker {
	best := 0
	for _, marker := range markers {
		if marker.Provenance == ProvenanceDetected {
			best = max(best, chapterMethodRank(marker.Method))
		}
	}
	if best == 0 {
		return markers
	}
	out := make([]Marker, 0, len(markers))
	for _, marker := range markers {
		if marker.Provenance == ProvenanceDetected {
			if rank := chapterMethodRank(marker.Method); rank != 0 && rank < best {
				continue
			}
		}
		out = append(out, marker)
	}
	return out
}
