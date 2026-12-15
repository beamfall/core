package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
)

const (
	LibraryRequestMediaMovie = "movie"
	LibraryRequestMediaTV    = "tv"

	LibraryRequestStatusPending    = "pending"
	LibraryRequestStatusApproved   = "approved"
	LibraryRequestStatusProcessing = "processing"
	LibraryRequestStatusAvailable  = "available"
	LibraryRequestStatusDeclined   = "declined"

	RequestBridgeModeManual = "manual"
	RequestBridgeModeSeerr  = "seerr"
)

// ErrLibraryRequestNotFound is returned when a library request ID does not exist.
var ErrLibraryRequestNotFound = errors.New("library request not found")

var validLibraryRequestStatuses = map[string]bool{
	LibraryRequestStatusPending:    true,
	LibraryRequestStatusApproved:   true,
	LibraryRequestStatusProcessing: true,
	LibraryRequestStatusAvailable:  true,
	LibraryRequestStatusDeclined:   true,
}

var validRequestBridgeModes = map[string]bool{
	RequestBridgeModeManual: true,
	RequestBridgeModeSeerr:  true,
}

// LibraryRequestConfig holds the server-wide Library Requests and request-bridge
// configuration stored in request_bridge_config.
type LibraryRequestConfig struct {
	Enabled     bool      `json:"enabled"`
	Mode        string    `json:"mode"`
	SeerrURL    string    `json:"seerrURL"`
	SeerrAPIKey string    `json:"seerrAPIKey"`
	AutoApprove bool      `json:"autoApprove"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// LibraryRequest represents one household title request and its live local-library status.
type LibraryRequest struct {
	ID                string    `json:"id"`
	ProfileID         ProfileID `json:"profileID"`
	ProfileName       string    `json:"profileName,omitempty"`
	MediaType         string    `json:"mediaType"`
	ExternalID        string    `json:"externalID"`
	Title             string    `json:"title"`
	Year              int       `json:"year"`
	PosterURL         string    `json:"posterURL"`
	Overview          string    `json:"overview"`
	Seasons           []int     `json:"seasons"`
	Status            string    `json:"status"`
	ExternalRequestID string    `json:"externalRequestID,omitempty"`
	Note              string    `json:"note,omitempty"`
	InLibrary         bool      `json:"inLibrary"`
	LocalMediaID      string    `json:"localMediaID,omitempty"`
	LocalEntityID     string    `json:"localEntityID,omitempty"`
	CreatedAt         time.Time `json:"createdAt"`
	UpdatedAt         time.Time `json:"updatedAt"`
}

// CreateLibraryRequestInput specifies the fields for creating a neutral Library Request.
type CreateLibraryRequestInput struct {
	ProfileID         ProfileID
	MediaType         string
	ExternalID        string
	Title             string
	Year              int
	PosterURL         string
	Overview          string
	Seasons           []int
	Status            string
	ExternalRequestID string
	Note              string
}

// CatalogMatch describes whether a requested title already exists in Beamfall's local library.
type CatalogMatch struct {
	InLibrary     bool   `json:"inLibrary"`
	LocalMediaID  string `json:"localMediaID,omitempty"`
	LocalEntityID string `json:"localEntityID,omitempty"`
}

func (s *Store) ensureLibraryRequestSchema(ctx context.Context) error {
	if s == nil || s.catalogW == nil {
		return errors.New("catalog database is not open")
	}
	const ddl = `
CREATE TABLE IF NOT EXISTS library_request (
  id TEXT PRIMARY KEY,
  profile_id TEXT NOT NULL,
  media_type TEXT NOT NULL,
  external_id TEXT NOT NULL,
  title TEXT NOT NULL,
  year INTEGER NOT NULL DEFAULT 0,
  poster_url TEXT NOT NULL DEFAULT '',
  overview TEXT NOT NULL DEFAULT '',
  seasons_json TEXT NOT NULL DEFAULT '[]',
  status TEXT NOT NULL DEFAULT 'pending',
  external_request_id TEXT NOT NULL DEFAULT '',
  note TEXT NOT NULL DEFAULT '',
  created_at_ms INTEGER NOT NULL,
  updated_at_ms INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_library_request_active_ext
  ON library_request(media_type, external_id, status);
CREATE INDEX IF NOT EXISTS idx_library_request_profile_created
  ON library_request(profile_id, created_at_ms DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_library_request_created
  ON library_request(created_at_ms DESC, id DESC);

CREATE TABLE IF NOT EXISTS request_bridge_config (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  enabled INTEGER NOT NULL DEFAULT 0,
  mode TEXT NOT NULL DEFAULT 'manual',
  seerr_url TEXT NOT NULL DEFAULT '',
  seerr_api_key TEXT NOT NULL DEFAULT '',
  auto_approve INTEGER NOT NULL DEFAULT 0,
  updated_at_ms INTEGER NOT NULL
);`
	_, err := s.catalogW.ExecContext(ctx, ddl)
	return err
}

func randomLibraryRequestID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return "libreq-" + hex.EncodeToString(raw[:]), nil
}

func normalizeBridgeURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", ValidationError("bridge URL is invalid")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if (scheme != "http" && scheme != "https") || parsed.Host == "" {
		return "", ValidationError("bridge URL must be http or https with a host")
	}
	return strings.TrimRight(trimmed, "/"), nil
}

func normalizeSeasons(seasons []int) ([]int, error) {
	if len(seasons) == 0 {
		return []int{}, nil
	}
	seen := make(map[int]bool, len(seasons))
	out := make([]int, 0, len(seasons))
	for _, s := range seasons {
		if s < 0 {
			return nil, ValidationError("season numbers must be non-negative")
		}
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return out, nil
}

func parseSeasonsJSON(raw string) []int {
	if strings.TrimSpace(raw) == "" {
		return []int{}
	}
	var seasons []int
	if err := json.Unmarshal([]byte(raw), &seasons); err != nil || seasons == nil {
		return []int{}
	}
	return seasons
}

// LibraryRequestConfig returns the persisted Library Requests and request-bridge configuration.
func (s *Store) LibraryRequestConfig(ctx context.Context) (LibraryRequestConfig, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return LibraryRequestConfig{}, err
	}
	var (
		enabledInt     int
		mode           string
		seerrURL       string
		seerrAPIKey    string
		autoApproveInt int
		updatedMs      int64
	)
	err := s.catalogR.QueryRowContext(ctx, `
		SELECT enabled, mode, seerr_url, seerr_api_key, auto_approve, updated_at_ms
		FROM request_bridge_config
		WHERE id = 1
	`).Scan(&enabledInt, &mode, &seerrURL, &seerrAPIKey, &autoApproveInt, &updatedMs)
	if errors.Is(err, sql.ErrNoRows) {
		return LibraryRequestConfig{
			Enabled: false,
			Mode:    RequestBridgeModeManual,
		}, nil
	}
	if err != nil {
		return LibraryRequestConfig{}, err
	}
	if !validRequestBridgeModes[mode] {
		mode = RequestBridgeModeManual
	}
	var updatedAt time.Time
	if updatedMs > 0 {
		updatedAt = time.UnixMilli(updatedMs).UTC()
	}
	return LibraryRequestConfig{
		Enabled:     enabledInt != 0,
		Mode:        mode,
		SeerrURL:    seerrURL,
		SeerrAPIKey: seerrAPIKey,
		AutoApprove: autoApproveInt != 0,
		UpdatedAt:   updatedAt,
	}, nil
}

// SetLibraryRequestConfig validates and persists the Library Requests configuration.
func (s *Store) SetLibraryRequestConfig(ctx context.Context, cfg LibraryRequestConfig) (LibraryRequestConfig, error) {
	mode := strings.TrimSpace(strings.ToLower(cfg.Mode))
	if mode == "" {
		mode = RequestBridgeModeManual
	}
	if !validRequestBridgeModes[mode] {
		return LibraryRequestConfig{}, ValidationError("mode must be manual or seerr")
	}
	cleanURL, err := normalizeBridgeURL(cfg.SeerrURL)
	if err != nil {
		return LibraryRequestConfig{}, err
	}
	cleanKey := strings.TrimSpace(cfg.SeerrAPIKey)

	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return LibraryRequestConfig{}, err
	}
	if err := s.ensureLibraryRequestSchema(ctx); err != nil {
		return LibraryRequestConfig{}, err
	}

	nowMs := s.now().UTC().UnixMilli()
	enabledInt := 0
	if cfg.Enabled {
		enabledInt = 1
	}
	autoApproveInt := 0
	if cfg.AutoApprove {
		autoApproveInt = 1
	}

	_, err = s.catalogW.ExecContext(ctx, `
		INSERT INTO request_bridge_config (id, enabled, mode, seerr_url, seerr_api_key, auto_approve, updated_at_ms)
		VALUES (1, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			enabled = excluded.enabled,
			mode = excluded.mode,
			seerr_url = excluded.seerr_url,
			seerr_api_key = excluded.seerr_api_key,
			auto_approve = excluded.auto_approve,
			updated_at_ms = excluded.updated_at_ms
	`, enabledInt, mode, cleanURL, cleanKey, autoApproveInt, nowMs)
	if err != nil {
		return LibraryRequestConfig{}, err
	}
	return LibraryRequestConfig{
		Enabled:     cfg.Enabled,
		Mode:        mode,
		SeerrURL:    cleanURL,
		SeerrAPIKey: cleanKey,
		AutoApprove: cfg.AutoApprove,
		UpdatedAt:   time.UnixMilli(nowMs).UTC(),
	}, nil
}

// CreateLibraryRequest creates a new household Library Request or returns an
// existing active request for the same (mediaType, externalID). The boolean
// result is true when a new row was inserted.
func (s *Store) CreateLibraryRequest(ctx context.Context, in CreateLibraryRequestInput) (LibraryRequest, bool, error) {
	profileID := ProfileID(strings.TrimSpace(string(in.ProfileID)))
	if profileID == "" {
		return LibraryRequest{}, false, ValidationError("profile ID is required")
	}
	mediaType := strings.TrimSpace(strings.ToLower(in.MediaType))
	if mediaType != LibraryRequestMediaMovie && mediaType != LibraryRequestMediaTV {
		return LibraryRequest{}, false, ValidationError("mediaType must be movie or tv")
	}
	externalID := strings.TrimSpace(in.ExternalID)
	if externalID == "" {
		return LibraryRequest{}, false, ValidationError("externalID is required")
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return LibraryRequest{}, false, ValidationError("title is required")
	}
	if in.Year < 0 {
		return LibraryRequest{}, false, ValidationError("year must be non-negative")
	}
	status := strings.TrimSpace(strings.ToLower(in.Status))
	if status == "" {
		status = LibraryRequestStatusPending
	}
	if !validLibraryRequestStatuses[status] {
		return LibraryRequest{}, false, ValidationError("invalid library request status")
	}
	seasons, err := normalizeSeasons(in.Seasons)
	if err != nil {
		return LibraryRequest{}, false, err
	}
	seasonsBytes, err := json.Marshal(seasons)
	if err != nil {
		return LibraryRequest{}, false, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return LibraryRequest{}, false, err
	}
	if err := s.ensureLibraryRequestSchema(ctx); err != nil {
		return LibraryRequest{}, false, err
	}

	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return LibraryRequest{}, false, err
	}
	defer func() { _ = tx.Rollback() }()

	var existingID string
	err = tx.QueryRowContext(ctx, `
		SELECT id
		FROM library_request
		WHERE media_type = ? AND external_id = ?
		  AND status IN ('pending', 'approved', 'processing')
		ORDER BY created_at_ms DESC, id DESC
		LIMIT 1
	`, mediaType, externalID).Scan(&existingID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return LibraryRequest{}, false, err
	}
	if existingID != "" {
		if err := tx.Commit(); err != nil {
			return LibraryRequest{}, false, err
		}
		req, getErr := s.getLibraryRequestLocked(ctx, existingID)
		return req, false, getErr
	}

	id, err := randomLibraryRequestID()
	if err != nil {
		return LibraryRequest{}, false, err
	}
	nowMs := s.now().UTC().UnixMilli()
	_, err = tx.ExecContext(ctx, `
		INSERT INTO library_request (
			id, profile_id, media_type, external_id, title, year,
			poster_url, overview, seasons_json, status, external_request_id,
			note, created_at_ms, updated_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, id, string(profileID), mediaType, externalID, title, in.Year,
		strings.TrimSpace(in.PosterURL), strings.TrimSpace(in.Overview),
		string(seasonsBytes), status, strings.TrimSpace(in.ExternalRequestID),
		strings.TrimSpace(in.Note), nowMs, nowMs)
	if err != nil {
		return LibraryRequest{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return LibraryRequest{}, false, err
	}
	req, err := s.getLibraryRequestLocked(ctx, id)
	return req, true, err
}

func scanLibraryRequest(scanner interface {
	Scan(dest ...any) error
}) (LibraryRequest, error) {
	var (
		req         LibraryRequest
		profileID   string
		profileName sql.NullString
		seasonsJSON string
		createdMs   int64
		updatedMs   int64
	)
	err := scanner.Scan(
		&req.ID,
		&profileID,
		&profileName,
		&req.MediaType,
		&req.ExternalID,
		&req.Title,
		&req.Year,
		&req.PosterURL,
		&req.Overview,
		&seasonsJSON,
		&req.Status,
		&req.ExternalRequestID,
		&req.Note,
		&createdMs,
		&updatedMs,
	)
	if err != nil {
		return LibraryRequest{}, err
	}
	req.ProfileID = ProfileID(profileID)
	req.ProfileName = profileName.String
	req.Seasons = parseSeasonsJSON(seasonsJSON)
	req.CreatedAt = time.UnixMilli(createdMs).UTC()
	req.UpdatedAt = time.UnixMilli(updatedMs).UTC()
	return req, nil
}

func (s *Store) getLibraryRequestLocked(ctx context.Context, id string) (LibraryRequest, error) {
	row := s.catalogR.QueryRowContext(ctx, `
		SELECT r.id, r.profile_id, p.name, r.media_type, r.external_id, r.title, r.year,
		       r.poster_url, r.overview, r.seasons_json, r.status, r.external_request_id,
		       r.note, r.created_at_ms, r.updated_at_ms
		FROM library_request r
		LEFT JOIN profile p ON p.id = r.profile_id
		WHERE r.id = ?
	`, id)
	req, err := scanLibraryRequest(row)
	if errors.Is(err, sql.ErrNoRows) {
		return LibraryRequest{}, ErrLibraryRequestNotFound
	}
	if err != nil {
		return LibraryRequest{}, err
	}
	match, matchErr := s.matchLibraryCatalogItemLocked(ctx, req.MediaType, req.ExternalID, req.Title, req.Year)
	if matchErr == nil {
		req.InLibrary = match.InLibrary
		req.LocalMediaID = match.LocalMediaID
		req.LocalEntityID = match.LocalEntityID
	}
	return req, nil
}

// GetLibraryRequest returns a single Library Request annotated with live local-library status.
func (s *Store) GetLibraryRequest(ctx context.Context, id string) (LibraryRequest, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return LibraryRequest{}, ErrLibraryRequestNotFound
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return LibraryRequest{}, err
	}
	return s.getLibraryRequestLocked(ctx, id)
}

// ListLibraryRequests lists Library Requests (all when profileID is empty, or filtered
// to one profile), ordered newest first and annotated with live local-library matches.
func (s *Store) ListLibraryRequests(ctx context.Context, profileID ProfileID) ([]LibraryRequest, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	var (
		rows *sql.Rows
		err  error
	)
	pid := strings.TrimSpace(string(profileID))
	if pid == "" {
		rows, err = s.catalogR.QueryContext(ctx, `
			SELECT r.id, r.profile_id, p.name, r.media_type, r.external_id, r.title, r.year,
			       r.poster_url, r.overview, r.seasons_json, r.status, r.external_request_id,
			       r.note, r.created_at_ms, r.updated_at_ms
			FROM library_request r
			LEFT JOIN profile p ON p.id = r.profile_id
			ORDER BY r.created_at_ms DESC, r.id DESC
		`)
	} else {
		rows, err = s.catalogR.QueryContext(ctx, `
			SELECT r.id, r.profile_id, p.name, r.media_type, r.external_id, r.title, r.year,
			       r.poster_url, r.overview, r.seasons_json, r.status, r.external_request_id,
			       r.note, r.created_at_ms, r.updated_at_ms
			FROM library_request r
			LEFT JOIN profile p ON p.id = r.profile_id
			WHERE r.profile_id = ?
			ORDER BY r.created_at_ms DESC, r.id DESC
		`, pid)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]LibraryRequest, 0)
	for rows.Next() {
		req, scanErr := scanLibraryRequest(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, req)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		match, matchErr := s.matchLibraryCatalogItemLocked(ctx, out[i].MediaType, out[i].ExternalID, out[i].Title, out[i].Year)
		if matchErr == nil {
			out[i].InLibrary = match.InLibrary
			out[i].LocalMediaID = match.LocalMediaID
			out[i].LocalEntityID = match.LocalEntityID
		}
	}
	return out, nil
}

// UpdateLibraryRequestStatus transitions a Library Request's status and optionally records an operator note.
func (s *Store) UpdateLibraryRequestStatus(ctx context.Context, id, status, note string) (LibraryRequest, error) {
	id = strings.TrimSpace(id)
	status = strings.TrimSpace(strings.ToLower(status))
	if id == "" {
		return LibraryRequest{}, ErrLibraryRequestNotFound
	}
	if !validLibraryRequestStatuses[status] {
		return LibraryRequest{}, ValidationError("invalid library request status")
	}
	cleanNote := strings.TrimSpace(note)

	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return LibraryRequest{}, err
	}
	nowMs := s.now().UTC().UnixMilli()
	res, err := s.catalogW.ExecContext(ctx, `
		UPDATE library_request
		SET status = ?,
		    note = CASE WHEN ? != '' THEN ? ELSE note END,
		    updated_at_ms = ?
		WHERE id = ?
	`, status, cleanNote, cleanNote, nowMs, id)
	if err != nil {
		return LibraryRequest{}, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return LibraryRequest{}, err
	}
	if n == 0 {
		return LibraryRequest{}, ErrLibraryRequestNotFound
	}
	return s.getLibraryRequestLocked(ctx, id)
}

// SetLibraryRequestExternal updates the external bridge request ID and optionally status on a Library Request.
func (s *Store) SetLibraryRequestExternal(ctx context.Context, id, externalRequestID, status string) (LibraryRequest, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return LibraryRequest{}, ErrLibraryRequestNotFound
	}
	status = strings.TrimSpace(strings.ToLower(status))
	if status != "" && !validLibraryRequestStatuses[status] {
		return LibraryRequest{}, ValidationError("invalid library request status")
	}
	cleanExt := strings.TrimSpace(externalRequestID)

	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return LibraryRequest{}, err
	}
	nowMs := s.now().UTC().UnixMilli()
	res, err := s.catalogW.ExecContext(ctx, `
		UPDATE library_request
		SET external_request_id = CASE WHEN ? != '' THEN ? ELSE external_request_id END,
		    status = CASE WHEN ? != '' THEN ? ELSE status END,
		    updated_at_ms = ?
		WHERE id = ?
	`, cleanExt, cleanExt, status, status, nowMs, id)
	if err != nil {
		return LibraryRequest{}, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return LibraryRequest{}, err
	}
	if n == 0 {
		return LibraryRequest{}, ErrLibraryRequestNotFound
	}
	return s.getLibraryRequestLocked(ctx, id)
}

// DeleteLibraryRequest removes a Library Request by ID.
func (s *Store) DeleteLibraryRequest(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return ErrLibraryRequestNotFound
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	res, err := s.catalogW.ExecContext(ctx, `DELETE FROM library_request WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrLibraryRequestNotFound
	}
	return nil
}

// MatchLibraryCatalogItem checks whether a title is already present in Beamfall's
// local unencrypted, non-trashed catalog using external IDs first and normalized
// title + year as a fallback.
func (s *Store) MatchLibraryCatalogItem(ctx context.Context, mediaType, externalID, title string, year int) (CatalogMatch, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return CatalogMatch{}, err
	}
	return s.matchLibraryCatalogItemLocked(ctx, mediaType, externalID, title, year)
}

func parseExternalLookupKey(raw string) (scheme, value string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", ""
	}
	if prefix, rest, ok := strings.Cut(raw, ":"); ok {
		s := strings.ToLower(strings.TrimSpace(prefix))
		v := strings.TrimSpace(rest)
		if s != "" && v != "" {
			return s, v
		}
	}
	return "tmdb", raw
}

func normalizeLibraryMatchTitle(title string) string {
	var b strings.Builder
	b.Grow(len(title))
	spacePending := false
	for _, r := range strings.ToLower(strings.TrimSpace(title)) {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			if spacePending && b.Len() > 0 {
				b.WriteByte(' ')
			}
			b.WriteRune(r)
			spacePending = false
		} else if b.Len() > 0 {
			spacePending = true
		}
	}
	return b.String()
}

func longestNormalizedToken(normTitle string) string {
	best := ""
	for _, tok := range strings.Fields(normTitle) {
		if len(tok) > len(best) {
			best = tok
		}
	}
	return best
}

func (s *Store) resolveRootEntityForMediaLocked(ctx context.Context, mediaID string) string {
	var entityID string
	err := s.catalogR.QueryRowContext(ctx, `
		SELECT e.id
		FROM entity_relation r
		JOIN entity e ON e.id = r.from_entity_id
		JOIN library l ON l.id = e.library_id
		WHERE r.to_media_id = ?
		  AND e.trashed_at_ms IS NULL
		  AND l.trashed_at_ms IS NULL
		  AND l.encrypted = 0
		ORDER BY r.from_entity_id
		LIMIT 1
	`, mediaID).Scan(&entityID)
	if err != nil || entityID == "" {
		return ""
	}
	var parentID string
	err = s.catalogR.QueryRowContext(ctx, `
		SELECT p.id
		FROM entity_relation r
		JOIN entity p ON p.id = r.from_entity_id
		JOIN library l ON l.id = p.library_id
		WHERE r.to_entity_id = ?
		  AND p.trashed_at_ms IS NULL
		  AND l.trashed_at_ms IS NULL
		  AND l.encrypted = 0
		ORDER BY r.from_entity_id
		LIMIT 1
	`, entityID).Scan(&parentID)
	if err == nil && parentID != "" {
		return parentID
	}
	return entityID
}

func (s *Store) matchLibraryCatalogItemLocked(ctx context.Context, mediaType, externalID, title string, year int) (CatalogMatch, error) {
	if scheme, value := parseExternalLookupKey(externalID); scheme != "" && value != "" {
		var mediaID string
		err := s.catalogR.QueryRowContext(ctx, `
			SELECT m.id
			FROM media_external_id x
			JOIN media m ON m.id = x.media_id
			JOIN library l ON l.id = m.library_id
			WHERE x.scheme = ? AND x.value = ?
			  AND m.trashed_at_ms IS NULL
			  AND l.trashed_at_ms IS NULL
			  AND l.encrypted = 0
			ORDER BY m.id
			LIMIT 1
		`, scheme, value).Scan(&mediaID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return CatalogMatch{}, err
		}
		if mediaID != "" {
			return CatalogMatch{
				InLibrary:     true,
				LocalMediaID:  mediaID,
				LocalEntityID: s.resolveRootEntityForMediaLocked(ctx, mediaID),
			}, nil
		}
	}

	normTitle := normalizeLibraryMatchTitle(title)
	if normTitle == "" {
		return CatalogMatch{}, nil
	}
	token := longestNormalizedToken(normTitle)
	likePattern := "%" + escapeSQLLike(token) + "%"

	matchEntity := func() (CatalogMatch, bool, error) {
		rows, err := s.catalogR.QueryContext(ctx, `
			SELECT e.id, e.title, COALESCE(y.value, 0)
			FROM entity e
			JOIN library l ON l.id = e.library_id
			LEFT JOIN entity_field_int y ON y.entity_id = e.id AND y.field = 'year'
			WHERE e.trashed_at_ms IS NULL
			  AND l.trashed_at_ms IS NULL
			  AND l.encrypted = 0
			  AND LOWER(e.title) LIKE ? ESCAPE '\'
			ORDER BY e.id
			LIMIT 25
		`, likePattern)
		if err != nil {
			return CatalogMatch{}, false, err
		}
		defer rows.Close()
		for rows.Next() {
			var (
				eid        string
				etitle     string
				entityYear int
			)
			if err := rows.Scan(&eid, &etitle, &entityYear); err != nil {
				return CatalogMatch{}, false, err
			}
			if normalizeLibraryMatchTitle(etitle) != normTitle {
				continue
			}
			if year > 0 && entityYear > 0 && entityYear != year {
				continue
			}
			return CatalogMatch{InLibrary: true, LocalEntityID: eid}, true, nil
		}
		return CatalogMatch{}, false, rows.Err()
	}

	matchMedia := func() (CatalogMatch, bool, error) {
		rows, err := s.catalogR.QueryContext(ctx, `
			SELECT m.id, m.title, m.year
			FROM media m
			JOIN library l ON l.id = m.library_id
			WHERE m.trashed_at_ms IS NULL
			  AND l.trashed_at_ms IS NULL
			  AND l.encrypted = 0
			  AND LOWER(m.title) LIKE ? ESCAPE '\'
			ORDER BY m.id
			LIMIT 25
		`, likePattern)
		if err != nil {
			return CatalogMatch{}, false, err
		}
		defer rows.Close()
		for rows.Next() {
			var (
				mid       string
				mtitle    string
				mediaYear int
			)
			if err := rows.Scan(&mid, &mtitle, &mediaYear); err != nil {
				return CatalogMatch{}, false, err
			}
			if normalizeLibraryMatchTitle(mtitle) != normTitle {
				continue
			}
			if year > 0 && mediaYear > 0 && mediaYear != year {
				continue
			}
			return CatalogMatch{
				InLibrary:     true,
				LocalMediaID:  mid,
				LocalEntityID: s.resolveRootEntityForMediaLocked(ctx, mid),
			}, true, nil
		}
		return CatalogMatch{}, false, rows.Err()
	}

	if strings.EqualFold(mediaType, LibraryRequestMediaTV) {
		if match, ok, err := matchEntity(); err != nil || ok {
			return match, err
		}
		if match, ok, err := matchMedia(); err != nil || ok {
			return match, err
		}
		return CatalogMatch{}, nil
	}

	if match, ok, err := matchMedia(); err != nil || ok {
		return match, err
	}
	if match, ok, err := matchEntity(); err != nil || ok {
		return match, err
	}
	return CatalogMatch{}, nil
}
