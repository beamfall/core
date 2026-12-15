package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/beamfall/core/internal/chapters"
)

// Media document kinds (CORE-2965); the media_document kind CHECK holds the
// same set.
const (
	MediaDocumentChapters   = "chapters"
	MediaDocumentTranscript = "transcript"
	MediaDocumentLyrics     = "lyrics"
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
	return kind == MediaDocumentChapters || kind == MediaDocumentTranscript || kind == MediaDocumentLyrics
}

// PutMediaDocument stores doc, replacing any document of its kind for its
// Media item. Media in an Encrypted Library store none: the call is a no-op.
func (s *Store) PutMediaDocument(ctx context.Context, doc MediaDocument) error {
	return s.PublishMediaDocument(ctx, doc, nil, nil)
}

// PublishMediaDocument commits the document and its derived data together.
// A nil chapter list leaves markers alone. A non-nil empty list clears them.
func (s *Store) PublishMediaDocument(ctx context.Context, doc MediaDocument, chapters []Marker, fields []MediaField) error {
	return s.publishMediaDocument(ctx, doc, chapters, fields, false)
}

func (s *Store) publishMediaDocument(ctx context.Context, doc MediaDocument, chapters []Marker, fields []MediaField, legacyOnly bool) error {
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
	// Recheck eligibility before touching derived data. A concurrent
	// publication supersedes a repair based on an older body.
	var eligible bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM media m JOIN library l ON l.id = m.library_id
		WHERE m.id = ? AND m.trashed_at_ms IS NULL AND l.encrypted = 0
			AND (NOT ? OR EXISTS (
				SELECT 1 FROM media_document d WHERE d.media_id = m.id AND d.kind = ? AND d.published = 0
			))
	)`, doc.MediaID, legacyOnly, doc.Kind).Scan(&eligible)
	if err != nil || !eligible {
		return err
	}
	if doc.Kind == MediaDocumentChapters {
		if err := backfillLegacyChapterSourcesTx(ctx, tx, doc.MediaID); err != nil {
			return err
		}
	}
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

func backfillLegacyChapterSourcesTx(ctx context.Context, tx *sql.Tx, mediaID MediaID) error {
	var body []byte
	var fetchedAtMS int64
	err := tx.QueryRowContext(ctx, `
		SELECT body, fetched_at_ms FROM media_document
		WHERE media_id = ? AND kind = ? AND EXISTS (
			SELECT 1 FROM marker m
			WHERE m.media_id = media_document.media_id AND m.provenance = ?
				AND m.id GLOB 'marker-detected-*' AND m.source_marker_id IS NULL
				AND m.created_at_ms = media_document.fetched_at_ms
		)
	`, mediaID, MediaDocumentChapters, string(ProvenanceManual)).Scan(&body, &fetchedAtMS)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	// The old ID records the chapter's position in the document that created
	// the marker. Publication used the same timestamp for both rows, and a
	// manual edit preserved the marker's creation time.
	for ordinal, chapter := range chapters.ParseDocument(body) {
		legacyID := deterministicDetectedMarkerID(mediaID, ChapterDocumentMarkerMethod, ordinal)
		sourceID := detectedChapterMarkerID(Marker{
			MediaID: mediaID, Method: ChapterDocumentMarkerMethod, Title: chapter.Title, StartSeconds: chapter.StartSeconds,
		})
		if _, err := tx.ExecContext(ctx, `
			UPDATE marker SET source_marker_id = ?
			WHERE id = ? AND media_id = ? AND provenance = ? AND source_marker_id IS NULL
				AND created_at_ms = ?
		`, sourceID, legacyID, mediaID, string(ProvenanceManual), fetchedAtMS); err != nil {
			return err
		}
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

// RepairSubscriptionDocuments publishes derived data from legacy bodies, even
// for entries that have rolled out of the feed. It processes one body at a time.
func (s *Store) RepairSubscriptionDocuments(ctx context.Context, id SubscriptionID, derive func(MediaDocument) ([]Marker, []MediaField)) error {
	keys, err := s.unpublishedSubscriptionDocumentKeys(ctx, id)
	if err != nil {
		return err
	}
	for _, key := range keys {
		doc, found, err := s.unpublishedMediaDocument(ctx, key)
		if err != nil {
			return err
		}
		if !found {
			continue
		}
		markers, fields := derive(doc)
		if err := s.publishMediaDocument(ctx, doc, markers, fields, true); err != nil {
			return err
		}
	}
	return nil
}

type mediaDocumentKey struct {
	mediaID MediaID
	kind    string
}

const unpublishedSubscriptionDocuments = `
	FROM subscription_entry se
	JOIN media_document d ON d.media_id = se.media_id
	JOIN media m ON m.id = d.media_id
	JOIN library l ON l.id = m.library_id
	WHERE se.subscription_id = ? AND d.published = 0 AND m.trashed_at_ms IS NULL AND l.encrypted = 0`

// HasUnpublishedSubscriptionDocuments reports whether a local body can still
// be repaired, including bodies for entries that have rolled out of the feed.
func (s *Store) HasUnpublishedSubscriptionDocuments(ctx context.Context, id SubscriptionID) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	var pending bool
	err := s.catalogR.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 `+unpublishedSubscriptionDocuments+`)`, id).Scan(&pending)
	return pending, err
}

func (s *Store) unpublishedSubscriptionDocumentKeys(ctx context.Context, id SubscriptionID) ([]mediaDocumentKey, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	rows, err := s.catalogR.QueryContext(ctx, `SELECT DISTINCT d.media_id, d.kind `+unpublishedSubscriptionDocuments+`
		ORDER BY d.media_id, d.kind`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys []mediaDocumentKey
	for rows.Next() {
		var key mediaDocumentKey
		if err := rows.Scan(&key.mediaID, &key.kind); err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return keys, rows.Err()
}

func (s *Store) unpublishedMediaDocument(ctx context.Context, key mediaDocumentKey) (MediaDocument, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return MediaDocument{}, false, err
	}
	row := s.catalogR.QueryRowContext(ctx, `
		SELECT d.source_url, d.media_type, d.body, d.fetched_at_ms FROM media_document d
		JOIN media m ON m.id = d.media_id
		JOIN library l ON l.id = m.library_id
		WHERE d.media_id = ? AND d.kind = ? AND d.published = 0 AND m.trashed_at_ms IS NULL AND l.encrypted = 0
	`, key.mediaID, key.kind)
	return scanMediaDocument(row, key.mediaID, key.kind)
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
	row := s.catalogR.QueryRowContext(ctx, `
		SELECT source_url, media_type, body, fetched_at_ms FROM media_document
		WHERE media_id = ? AND kind = ?
	`, mediaID, kind)
	return scanMediaDocument(row, mediaID, kind)
}

func scanMediaDocument(row *sql.Row, mediaID MediaID, kind string) (MediaDocument, bool, error) {
	doc := MediaDocument{MediaID: mediaID, Kind: kind}
	var fetchedAt int64
	err := row.Scan(&doc.SourceURL, &doc.MediaType, &doc.Body, &fetchedAt)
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
