package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

// V1Store is the /v1/ stable-contract surface's slice of the store (interface
// at the consumer, ADR-0016). Every read takes a LibraryFilter so the Reveal
// contract and Profile-binding hold exactly as they do for the GraphQL surface
// — the v1 handlers never bypass a filtered read path.
type V1Store interface {
	Libraries(ctx context.Context, filter store.LibraryFilter) ([]store.Library, error)
	SourceItems(ctx context.Context, filter store.LibraryFilter, query store.SourceQuery) ([]store.SourceItem, error)
	Media(ctx context.Context, id store.MediaID, filter store.LibraryFilter) (store.Media, error)
	VisibleMediaBatch(ctx context.Context, ids []store.MediaID, filter store.LibraryFilter) (map[store.MediaID]store.Media, error)
	MediaIDsByExternalID(ctx context.Context, scheme string, value string) ([]store.MediaID, error)
	MediaExternalIDsBatch(ctx context.Context, ids []store.MediaID) (map[store.MediaID][]store.MediaExternalID, error)
	MediaIDsByFilePath(ctx context.Context, path string) ([]store.MediaID, error)
	MediaIDsByMetadataCandidate(ctx context.Context, scrapers []store.MetadataScraper, candidate string) ([]store.MediaID, error)
	VisibleMediaTrashState(ctx context.Context, ids []store.MediaID, filter store.LibraryFilter) (map[store.MediaID]bool, error)
	ActiveSessions(ctx context.Context, now time.Time, filter store.LibraryFilter) ([]store.ActiveSession, error)
	GrantedSessions(ctx context.Context, now time.Time, filter store.LibraryFilter) ([]store.ActiveSession, error)
	Session(ctx context.Context, id store.SessionID) (store.Session, error)
	LibraryRoots(ctx context.Context, libraryID store.LibraryID) ([]string, error)
	Profile(ctx context.Context, id store.ProfileID) (store.Profile, error)
	AppendSessionControlEventWithActivity(ctx context.Context, target store.SessionID, payload store.SessionControlPayload, activity store.ActivityEntry, now time.Time) error
	BackupIngest(ctx context.Context, req store.BackupIngestRequest) (store.BackupIngestResult, error)
	BackupIngestStatus(ctx context.Context, profileID store.ProfileID, libraryID store.LibraryID) (store.BackupIngestPolicy, error)
	CreateBackupUpload(ctx context.Context, req store.BackupUploadCreate, now time.Time) (store.BackupUploadSession, error)
	BackupUpload(ctx context.Context, libraryID store.LibraryID, profileID store.ProfileID, id string, now time.Time) (store.BackupUploadSession, error)
	AppendBackupUploadChunk(ctx context.Context, libraryID store.LibraryID, profileID store.ProfileID, id string, chunk store.BackupUploadChunk, now time.Time) (store.BackupUploadSession, error)
	FinalizeBackupUpload(ctx context.Context, libraryID store.LibraryID, profileID store.ProfileID, id string, fin store.BackupUploadFinalize, now time.Time) (store.BackupUploadSession, error)
	CancelBackupUpload(ctx context.Context, libraryID store.LibraryID, profileID store.ProfileID, id string) error
}

// V1ScanEnqueuer enqueues a durable scan job for one (library, root) pair and
// returns the job ID. Scan-job construction lives at the composition root
// (server cannot import internal/scan, ARCHITECTURE.md §4).
type V1ScanEnqueuer func(ctx context.Context, libraryID store.LibraryID, root string) (store.JobID, error)

// mountV1 registers the ADR-0040 /v1/ stable-contract routes. Each route is
// per-route scope-gated against the closed five-scope vocabulary: a scoped
// developer key (Bearer bfk_…) must carry the named scope, mirroring the seam
// the SSE stream already uses. Session- and admin-token-authenticated
// callers carry no API scopes, so a route gated on an API scope rejects them —
// the /v1/ surface is the developer-key surface (HasAPIScope is false for any
// non-scoped-key Scope). The routes are always mounted; without a wired V1Store
// each read handler reports the surface unavailable (503) rather than serving
// an unfiltered read, exactly like the SSE stream's nil-store posture.
func (s *Server) mountV1() {
	for _, route := range v1RouteContracts {
		s.handle(route.Method, route.Pattern, route.RevealClass, s.v1Handler(route.OperationID))
	}
}

func (s *Server) v1Handler(operationID string) http.HandlerFunc {
	switch operationID {
	case "listLibraries":
		return s.v1Libraries
	case "listLibraryMedia":
		return s.v1LibraryMedia
	case "getMedia":
		return s.v1Media
	case "lookupMediaByExternalID":
		return s.v1MediaByExternalID
	case "lookupMediaByPath":
		return s.v1MediaByPath
	case "getAvailability":
		return s.v1Availability
	case "getPlaybackInfo":
		return s.v1PlaybackInfo
	case "reportProgress":
		return s.v1ReportProgress
	case "listSessions":
		return s.v1Sessions
	case "playbackControl":
		return s.v1PlaybackControl
	case "scanLibrary":
		return s.v1Scan
	case "getBackupStatus":
		return s.v1BackupStatus
	case "backupMedia":
		return s.v1BackupMedia
	case "createBackupUpload":
		return s.v1CreateBackupUpload
	case "getBackupUpload":
		return s.v1GetBackupUpload
	case "putBackupUploadChunk":
		return s.v1PutBackupUploadChunk
	case "finalizeBackupUpload":
		return s.v1FinalizeBackupUpload
	case "cancelBackupUpload":
		return s.v1CancelBackupUpload
	case "subscribeEvents":
		return s.v1EventStream
	default:
		panic("unknown /v1 operation: " + operationID)
	}
}

func (s *Server) v1EventStream(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.v1Scope(w, r, store.ScopeEventsSubscribe); !ok {
		return
	}
	s.eventStream(w, r, nil, "no-cache")
}

// SetV1Store wires the /v1/ surface's store. Like SetEvents, this is a
// composition-root setter so New keeps its signature (the conformance harness
// calls New directly); an unwired surface degrades honestly to 503.
func (s *Server) SetV1Store(v1 V1Store) {
	s.v1 = v1
}

// SetV1ProviderSchemes wires the scrapers whose stored metadata candidates
// are each provider scheme's IDs, so /v1/availability matches a container by
// the identifier its members' metadata match came from (CORE-4258). The map is
// built at the composition root from the plugin registry.
func (s *Server) SetV1ProviderSchemes(schemes map[string][]store.MetadataScraper) {
	s.v1ProviderSchemes = schemes
}

// SetV1ScanEnqueuer wires /v1/scans separately from the store reads so the
// server dependency shape matches what each handler uses.
func (s *Server) SetV1ScanEnqueuer(enqueue V1ScanEnqueuer) {
	s.v1ScanEnqueue = enqueue
}

// v1Scope resolves the request credential and enforces the per-route API scope.
// It returns the resolved Scope and true on success; on failure it has already
// written the response (401 for an unresolved credential, 403 for a scoped key
// missing the required scope) and returns false. A non-scoped-key credential —
// a session or admin token — never carries an API scope, so HasAPIScope is
// false and the request is rejected. Routes that also accept an enrolled
// device Session use v1Caller instead (ADR-0234 D1).
func (s *Server) v1Scope(w http.ResponseWriter, r *http.Request, required store.APIScope) (auth.Scope, bool) {
	scope, err := s.auth.ScopeFromRequest(r.Context(), r)
	if err != nil {
		writeScopeError(w, r, err, "invalid credential")
		return auth.Scope{}, false
	}
	if !scope.HasAPIScope(required) {
		writeError(w, r, http.StatusForbidden, "API key missing required scope: "+string(required))
		return auth.Scope{}, false
	}
	return scope, true
}

// v1LibrarySummary is the wire shape for a Library on the /v1/ catalog surface.
// It is the reveal-filtered Library row reduced to stable, domain-agnostic
// fields (invariant #1): a Profile-bound key only ever sees the Libraries its
// Profile grants, and a restricted Library it has not revealed never appears
// (the store's Libraries read applies libraryVisible).
type v1LibrarySummary struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Restricted bool   `json:"restricted"`
}

type v1LibrariesResponse struct {
	Libraries  []v1LibrarySummary `json:"libraries"`
	NextCursor string             `json:"nextCursor,omitempty"`
}

func (s *Server) v1Libraries(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.v1Caller(w, r, store.ScopeReadCatalog)
	if !ok {
		return
	}
	if scope.IsPlayerBound() && !scope.WalkUpEnabled {
		writeError(w, r, http.StatusForbidden, "walk-up browsing is disabled")
		return
	}
	if s.v1 == nil {
		writeError(w, r, http.StatusServiceUnavailable, "catalog unavailable")
		return
	}
	page, err := parseV1Page(r, "listLibraries")
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	libraries, err := s.v1.Libraries(r.Context(), scope.LibraryFilter())
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "catalog read failed", err)
		return
	}
	start, end, nextCursor := page.window(len(libraries))
	out := make([]v1LibrarySummary, 0, end-start)
	for _, library := range libraries[start:end] {
		out = append(out, v1LibrarySummary{
			ID:         string(library.ID),
			Title:      library.Title,
			Restricted: library.IsRestricted,
		})
	}
	writeJSON(w, http.StatusOK, v1LibrariesResponse{Libraries: out, NextCursor: nextCursor})
}

// v1MediaItem is the wire shape for a Media row on the /v1/ catalog surface.
// It carries only generic, plugin-agnostic fields (invariant #1/#2): the wire
// entity is Media, never a domain label.
type v1MediaItem struct {
	ID              string `json:"id"`
	LibraryID       string `json:"libraryID"`
	Title           string `json:"title"`
	Summary         string `json:"summary,omitempty"`
	Year            int    `json:"year,omitempty"`
	DurationSeconds int    `json:"durationSeconds,omitempty"`
}

type v1LibraryMediaResponse struct {
	Media      []v1MediaItem `json:"media"`
	NextCursor string        `json:"nextCursor,omitempty"`
}

func (s *Server) v1LibraryMedia(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.v1Caller(w, r, store.ScopeReadCatalog)
	if !ok {
		return
	}
	if scope.IsPlayerBound() && !scope.WalkUpEnabled {
		writeError(w, r, http.StatusForbidden, "walk-up browsing is disabled")
		return
	}
	if s.v1 == nil {
		writeError(w, r, http.StatusServiceUnavailable, "catalog unavailable")
		return
	}
	libraryID := store.LibraryID(r.PathValue("libraryID"))
	if libraryID == "" {
		writeError(w, r, http.StatusBadRequest, "libraryID is required")
		return
	}
	page, err := parseV1Page(r, "listLibraryMedia")
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	// SourceItems applies the reveal filter and scopes to the named Library; a
	// Library outside the key's grants (or restricted and unrevealed) yields an
	// empty feed, never an error — hidden and missing stay indistinguishable.
	items, err := s.v1.SourceItems(r.Context(), scope.PlaybackFilter(), store.SourceQuery{
		Kind:      "all-items",
		LibraryID: libraryID,
		Limit:     page.limit + 1,
		Offset:    page.offset,
	})
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "catalog read failed", err)
		return
	}
	nextCursor := ""
	if len(items) > page.limit {
		items = items[:page.limit]
		nextCursor = page.nextCursor()
	}
	// The feed row carries no year or duration; one batch read under the same
	// filter fills them for the whole page.
	ids := make([]store.MediaID, len(items))
	for i, item := range items {
		ids[i] = item.ID
	}
	details, err := s.v1.VisibleMediaBatch(r.Context(), ids, scope.PlaybackFilter())
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "catalog read failed", err)
		return
	}
	out := make([]v1MediaItem, 0, len(items))
	for _, item := range items {
		detail := details[item.ID]
		out = append(out, v1MediaItem{
			ID:              string(item.ID),
			LibraryID:       string(libraryID),
			Title:           item.Title,
			Summary:         item.Summary,
			Year:            detail.Year,
			DurationSeconds: detail.DurationSeconds,
		})
	}
	writeJSON(w, http.StatusOK, v1LibraryMediaResponse{Media: out, NextCursor: nextCursor})
}

const (
	v1PageDefaultLimit = 50
	v1PageMaxLimit     = 100
)

func (s *Server) v1Media(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.v1Caller(w, r, store.ScopeReadCatalog)
	if !ok {
		return
	}
	if s.v1 == nil {
		writeError(w, r, http.StatusServiceUnavailable, "catalog unavailable")
		return
	}
	mediaID := store.MediaID(r.PathValue("mediaID"))
	if mediaID == "" {
		writeError(w, r, http.StatusBadRequest, "mediaID is required")
		return
	}
	if scope.IsPlayerBound() && !scope.WalkUpEnabled && !s.playerCommandedAllowed(r.Context(), scope, mediaID) {
		writeError(w, r, http.StatusForbidden, "walk-up browsing is disabled")
		return
	}
	media, err := s.v1.Media(r.Context(), mediaID, scope.PlaybackFilter())
	if errors.Is(err, store.ValidationError("media not found")) {
		// Media resolves a hidden or unknown id to the same not-found, so the
		// detail read is never an existence oracle for Media the key cannot see.
		writeError(w, r, http.StatusNotFound, "media not found")
		return
	}
	if err != nil {
		// Any other failure is the server's: reporting it as not-found would
		// tell the caller the Media is gone when the read merely failed.
		writeErrorCause(w, r, http.StatusInternalServerError, "catalog read failed", err)
		return
	}
	externalIDs, err := s.v1.MediaExternalIDsBatch(r.Context(), []store.MediaID{media.ID})
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "catalog read failed", err)
		return
	}
	writeJSON(w, http.StatusOK, newV1MediaDetail(media, externalIDs[media.ID]))
}

// v1ExternalID is one plugin-contributed identifier on a Media detail. Scheme
// is open vocabulary (lowercase letters, digits, '.', '-'): core names no
// scheme, plugins and integrations agree on them.
type v1ExternalID struct {
	Scheme string `json:"scheme"`
	Value  string `json:"value"`
}

// v1MediaDetail is the single-Media wire shape: the list item's fields plus
// the external identifiers that let an integration match its own records to
// Beamfall Media. The library list keeps the smaller v1MediaItem.
type v1MediaDetail struct {
	ID              string         `json:"id"`
	LibraryID       string         `json:"libraryID"`
	Title           string         `json:"title"`
	Summary         string         `json:"summary,omitempty"`
	Year            int            `json:"year,omitempty"`
	DurationSeconds int            `json:"durationSeconds,omitempty"`
	ExternalIDs     []v1ExternalID `json:"externalIDs,omitempty"`
}

// v1ExternalIDLimit caps the identifiers one Media detail returns. The store
// does not cap them, so the wire does, keeping the response bounded.
const v1ExternalIDLimit = 32

// v1ExternalIDLookupLimit caps the Media one external-ID lookup returns. An
// identifier normally names one Media; duplicate imports can share it until a
// dedupe pass resolves them.
const v1ExternalIDLookupLimit = 20

func newV1MediaDetail(media store.Media, ids []store.MediaExternalID) v1MediaDetail {
	detail := v1MediaDetail{
		ID:              string(media.ID),
		LibraryID:       string(media.LibraryID),
		Title:           media.Title,
		Summary:         media.Summary,
		Year:            media.Year,
		DurationSeconds: media.DurationSeconds,
	}
	for i, id := range ids {
		value, title := id.PublicFeedIdentity(detail.Title)
		detail.Title = title
		if i < v1ExternalIDLimit {
			detail.ExternalIDs = append(detail.ExternalIDs, v1ExternalID{Scheme: id.Scheme, Value: value})
		}
	}
	return detail
}

type v1MediaLookupResponse struct {
	Media []v1MediaDetail `json:"media"`
}

// v1MediaByExternalID answers "is this item in the library?" for an
// integration that knows an item only by another system's identifier. It
// returns the visible Media carrying scheme=value; Media outside the key's
// grants are dropped, so an empty list never says whether hidden Media exist.
func (s *Server) v1MediaByExternalID(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.v1Caller(w, r, store.ScopeReadCatalog)
	if !ok {
		return
	}
	if scope.IsPlayerBound() && !scope.WalkUpEnabled {
		writeError(w, r, http.StatusForbidden, "walk-up browsing is disabled")
		return
	}
	if s.v1 == nil {
		writeError(w, r, http.StatusServiceUnavailable, "catalog unavailable")
		return
	}
	query := r.URL.Query()
	scheme, value := strings.TrimSpace(query.Get("scheme")), strings.TrimSpace(query.Get("value"))
	if scheme == "" || value == "" {
		writeError(w, r, http.StatusBadRequest, "scheme and value are required")
		return
	}
	ids, err := s.v1.MediaIDsByExternalID(r.Context(), scheme, value)
	if err != nil {
		var validation store.ValidationError
		if errors.As(err, &validation) {
			writeError(w, r, http.StatusBadRequest, err.Error())
			return
		}
		writeErrorCause(w, r, http.StatusInternalServerError, "catalog read failed", err)
		return
	}
	s.writeV1MediaLookup(w, r, scope, ids)
}

// writeV1MediaLookup answers a lookup with the Media among ids the caller can
// see, at most v1ExternalIDLookupLimit, each with its external identifiers.
func (s *Server) writeV1MediaLookup(w http.ResponseWriter, r *http.Request, scope auth.Scope, ids []store.MediaID) {
	visible, err := s.v1.VisibleMediaBatch(r.Context(), ids, scope.PlaybackFilter())
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "catalog read failed", err)
		return
	}
	matched := make([]store.MediaID, 0, min(len(ids), v1ExternalIDLookupLimit))
	for _, id := range ids {
		if _, ok := visible[id]; ok && len(matched) < v1ExternalIDLookupLimit {
			matched = append(matched, id)
		}
	}
	externalIDs, err := s.v1.MediaExternalIDsBatch(r.Context(), matched)
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "catalog read failed", err)
		return
	}
	out := make([]v1MediaDetail, 0, len(matched))
	for _, id := range matched {
		out = append(out, newV1MediaDetail(visible[id], externalIDs[id]))
	}
	writeJSON(w, http.StatusOK, v1MediaLookupResponse{Media: out})
}

// v1MediaByPath answers "which Media owns this file?" for an integration that
// knows an item only by where it wrote it. It returns the visible Media owning
// a present file at that absolute server path; Media outside the key's grants
// are dropped, so an empty list never says whether hidden Media exist.
func (s *Server) v1MediaByPath(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.v1CatalogReader(w, r)
	if !ok {
		return
	}
	path := r.URL.Query().Get("path")
	if strings.TrimSpace(path) == "" {
		writeError(w, r, http.StatusBadRequest, "path is required")
		return
	}
	ids, err := s.v1.MediaIDsByFilePath(r.Context(), path)
	if err != nil {
		writeV1CatalogReadError(w, r, err)
		return
	}
	s.writeV1MediaLookup(w, r, scope, ids)
}

// Availability statuses (CORE-4258): every matched Media present, some of
// them, or none.
const (
	v1AvailabilityAvailable   = "available"
	v1AvailabilityPartial     = "partial"
	v1AvailabilityUnavailable = "unavailable"
)

// v1AvailabilityMediaLimit caps the present Media one availability answer
// lists; the counts still cover every match.
const v1AvailabilityMediaLimit = 50

// v1AvailabilityResponse answers whether the library holds an item. Known
// counts the matched Media in Libraries the caller can see, trashed ones
// included; Present counts the untrashed ones, which Media lists.
type v1AvailabilityResponse struct {
	Status  string        `json:"status"`
	Known   int           `json:"known"`
	Present int           `json:"present"`
	Media   []v1MediaItem `json:"media"`
}

// v1Availability answers "is this item, or how much of it, in the library?"
// for an external identifier or one Media. An identifier matches the Media
// carrying it and the Media whose metadata match a plugin scraper made under
// that scheme, so a container identifier counts its members. Trashed Media
// count as known but not present; purged and hidden Media count in neither, so
// the answer is never an existence oracle.
func (s *Server) v1Availability(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.v1CatalogReader(w, r)
	if !ok {
		return
	}
	query := r.URL.Query()
	scheme, value := strings.TrimSpace(query.Get("scheme")), strings.TrimSpace(query.Get("value"))
	mediaID := strings.TrimSpace(query.Get("mediaID"))
	byID := scheme != "" || value != ""
	if byID == (mediaID != "") || (byID && (scheme == "" || value == "")) {
		writeError(w, r, http.StatusBadRequest, "send either scheme and value, or mediaID")
		return
	}
	ids := []store.MediaID{store.MediaID(mediaID)}
	if byID {
		var err error
		if ids, err = s.v1.MediaIDsByExternalID(r.Context(), scheme, value); err != nil {
			writeV1CatalogReadError(w, r, err)
			return
		}
		candidates, err := s.v1.MediaIDsByMetadataCandidate(r.Context(), s.v1ProviderSchemes[scheme], value)
		if err != nil {
			writeV1CatalogReadError(w, r, err)
			return
		}
		ids = append(ids, candidates...)
		slices.Sort(ids)
		ids = slices.Compact(ids)
	}
	trashed, err := s.v1.VisibleMediaTrashState(r.Context(), ids, scope.LibraryFilter())
	if err != nil {
		writeV1CatalogReadError(w, r, err)
		return
	}
	present := make([]store.MediaID, 0, len(trashed))
	for _, id := range ids {
		if isTrashed, known := trashed[id]; known && !isTrashed {
			present = append(present, id)
		}
	}
	resp := v1AvailabilityResponse{Status: v1AvailabilityUnavailable, Known: len(trashed), Present: len(present), Media: []v1MediaItem{}}
	switch resp.Present {
	case 0:
	case resp.Known:
		resp.Status = v1AvailabilityAvailable
	default:
		resp.Status = v1AvailabilityPartial
	}
	listed := present[:min(len(present), v1AvailabilityMediaLimit)]
	visible, err := s.v1.VisibleMediaBatch(r.Context(), listed, scope.PlaybackFilter())
	if err != nil {
		writeV1CatalogReadError(w, r, err)
		return
	}
	for _, id := range listed {
		media, ok := visible[id]
		if !ok {
			continue
		}
		resp.Media = append(resp.Media, v1MediaItem{
			ID:              string(media.ID),
			LibraryID:       string(media.LibraryID),
			Title:           media.Title,
			Summary:         media.Summary,
			Year:            media.Year,
			DurationSeconds: media.DurationSeconds,
		})
	}
	writeJSON(w, http.StatusOK, resp)
}

// v1CatalogReader authorizes a read-catalog request the way every /v1 catalog
// read does: the scope, walk-up browsing for a player-bound device, and a wired
// store.
func (s *Server) v1CatalogReader(w http.ResponseWriter, r *http.Request) (auth.Scope, bool) {
	scope, ok := s.v1Caller(w, r, store.ScopeReadCatalog)
	if !ok {
		return auth.Scope{}, false
	}
	if scope.IsPlayerBound() && !scope.WalkUpEnabled {
		writeError(w, r, http.StatusForbidden, "walk-up browsing is disabled")
		return auth.Scope{}, false
	}
	if s.v1 == nil {
		writeError(w, r, http.StatusServiceUnavailable, "catalog unavailable")
		return auth.Scope{}, false
	}
	return scope, true
}

// writeV1CatalogReadError reports a store validation error as the caller's
// bad request and anything else as a failed read.
func writeV1CatalogReadError(w http.ResponseWriter, r *http.Request, err error) {
	var validation store.ValidationError
	if errors.As(err, &validation) {
		writeError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	writeErrorCause(w, r, http.StatusInternalServerError, "catalog read failed", err)
}

// v1SessionItem is the wire shape for one active playback session on the /v1/
// sessions surface. Media-identifying fields (MediaID, Title, LibraryID) are
// empty when the session is playing Media the key cannot currently see,
// upholding ADR-0035 §7.
type v1SessionItem struct {
	SessionID       string `json:"sessionID"`
	ProfileID       string `json:"profileID"`
	DeviceName      string `json:"deviceName,omitempty"`
	MediaID         string `json:"mediaID,omitempty"`
	Title           string `json:"title,omitempty"`
	LibraryID       string `json:"libraryID,omitempty"`
	Transcoding     bool   `json:"transcoding"`
	PositionSeconds int    `json:"positionSeconds,omitempty"`
	DurationSeconds int    `json:"durationSeconds,omitempty"`
}

type v1SessionsResponse struct {
	Sessions   []v1SessionItem `json:"sessions"`
	NextCursor string          `json:"nextCursor,omitempty"`
}

func (s *Server) v1Sessions(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.v1Scope(w, r, store.ScopeReadSessions)
	if !ok {
		return
	}
	if s.v1 == nil {
		writeError(w, r, http.StatusServiceUnavailable, "sessions unavailable")
		return
	}
	page, err := parseV1Page(r, "listSessions")
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	sessions, err := s.v1.ActiveSessions(r.Context(), time.Now().UTC(), scope.LibraryFilter())
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "sessions read failed", err)
		return
	}
	out := make([]v1SessionItem, 0, len(sessions))
	for _, session := range sessions {
		// Profile-binding: a Profile-bound key sees only its own
		// Profile's sessions; an admin-scoped key (no Profile binding) sees all.
		// The store filters Media visibility but reports every session's row to
		// the operator dashboard, so the own-Profile narrowing is applied here.
		if scope.ProfileID != "" && session.ProfileID != scope.ProfileID {
			continue
		}
		mediaID := string(session.MediaID)
		if session.Title == "" {
			mediaID = ""
		}
		out = append(out, v1SessionItem{
			SessionID:       string(session.SessionID),
			ProfileID:       string(session.ProfileID),
			DeviceName:      session.DeviceName,
			MediaID:         mediaID,
			Title:           session.Title,
			LibraryID:       string(session.LibraryID),
			Transcoding:     session.Transcoding,
			PositionSeconds: session.PositionSeconds,
			DurationSeconds: session.DurationSeconds,
		})
	}
	start, end, nextCursor := page.window(len(out))
	writeJSON(w, http.StatusOK, v1SessionsResponse{Sessions: out[start:end], NextCursor: nextCursor})
}

type v1Page struct {
	operation string
	offset    int
	limit     int
}

func parseV1Page(r *http.Request, operation string) (v1Page, error) {
	page := v1Page{operation: operation, limit: v1PageDefaultLimit}
	if raw := r.URL.Query().Get("limit"); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > v1PageMaxLimit {
			return v1Page{}, fmt.Errorf("limit must be between 1 and %d", v1PageMaxLimit)
		}
		page.limit = limit
	}
	if raw := r.URL.Query().Get("cursor"); raw != "" {
		decoded, err := base64.RawURLEncoding.DecodeString(raw)
		if err != nil {
			return v1Page{}, errors.New("invalid cursor")
		}
		prefix := operation + ":"
		if !strings.HasPrefix(string(decoded), prefix) {
			return v1Page{}, errors.New("invalid cursor")
		}
		offset, err := strconv.Atoi(strings.TrimPrefix(string(decoded), prefix))
		if err != nil || offset < 0 {
			return v1Page{}, errors.New("invalid cursor")
		}
		page.offset = offset
	}
	return page, nil
}

func (p v1Page) nextCursor() string {
	raw := fmt.Sprintf("%s:%d", p.operation, p.offset+p.limit)
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func (p v1Page) window(length int) (start, end int, nextCursor string) {
	start = min(p.offset, length)
	end = min(start+p.limit, length)
	if end < length {
		nextCursor = p.nextCursor()
	}
	return start, end, nextCursor
}

type v1PlaybackControlRequest struct {
	SessionID string `json:"sessionID"`
	Command   string `json:"command"`
}

type v1PlaybackControlResponse struct {
	SessionID string `json:"sessionID"`
	Command   string `json:"command"`
}

func (s *Server) v1PlaybackControl(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	r.Body = http.MaxBytesReader(w, r.Body, maxControlBody)
	scope, ok := s.v1Scope(w, r, store.ScopePlaybackControl)
	if !ok {
		return
	}
	if s.v1 == nil {
		writeError(w, r, http.StatusServiceUnavailable, "playback control unavailable")
		return
	}
	var req v1PlaybackControlRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeDecodeError(w, r, err)
		return
	}
	sessionID := store.SessionID(strings.TrimSpace(req.SessionID))
	command := strings.TrimSpace(req.Command)
	if sessionID == "" {
		writeError(w, r, http.StatusBadRequest, "sessionID is required")
		return
	}
	// The /v1 body carries no per-command arguments, so only the argument-free
	// verbs (and skip-* with its default "next" direction) pass here; seek,
	// set-volume, track selection, play-media, display-message, join-group and
	// leave-group answer 400 naming the missing argument and are reached through
	// GraphQL controlSession.
	if _, err := store.ValidateSessionControlArgs(command, store.SessionControlArgs{}); err != nil {
		writeError(w, r, http.StatusBadRequest, err.Error())
		return
	}

	session, err := s.v1.Session(r.Context(), sessionID)
	if err != nil && !errors.Is(err, store.ErrSessionNotFound) {
		// Only a missing row is "not found": a failed read must not tell the
		// caller the session is gone.
		writeErrorCause(w, r, http.StatusInternalServerError, "session read failed", err)
		return
	}
	if err != nil || (scope.ProfileID != "" && session.ProfileID != scope.ProfileID) {
		writeError(w, r, http.StatusNotFound, "session not found")
		return
	}
	active, err := s.v1.GrantedSessions(r.Context(), time.Now().UTC(), scope.LibraryFilter())
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "sessions read failed", err)
		return
	}
	// Every visible row's Media for the session's current Profile goes in the
	// receiver's anchor set (a session holds tokens for a prefetched next item
	// too); grants from an earlier Profile on the same device session are
	// excluded so a Profile switch cannot misroute control or leak MediaIDs.
	var target store.ActiveSession
	var playing []store.MediaID
	foundVisible := false
	for _, activeSession := range active {
		if activeSession.SessionID != sessionID || activeSession.ProfileID != session.ProfileID {
			continue
		}
		if activeSession.Title == "" {
			continue
		}
		if !foundVisible {
			target = activeSession
			foundVisible = true
		}
		playing = append(playing, activeSession.MediaID)
	}
	if !foundVisible {
		writeError(w, r, http.StatusNotFound, "session not found")
		return
	}
	// A player display is driven only through controlRendererSession by its
	// controllers (ADR-0240 D3, D4). This route has no controller identity or
	// revision, so every player target answers exactly like a missing session.
	targetProfile, err := s.v1.Profile(r.Context(), session.ProfileID)
	if err != nil && !errors.Is(err, store.ValidationError("profile not found")) {
		writeErrorCause(w, r, http.StatusInternalServerError, "profile read failed", err)
		return
	}
	if err != nil || targetProfile.Kind == store.ProfilePlayer {
		writeError(w, r, http.StatusNotFound, "session not found")
		return
	}

	payload, err := store.NewSessionControlPayload(command, store.SessionControlArgs{}, scope.DeviceID, session.ProfileID, target.MediaID)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	payload.PlayingMediaIDs = playing
	now := time.Now().UTC()
	if err := s.v1.AppendSessionControlEventWithActivity(r.Context(), sessionID, payload, store.ActivityEntry{
		OccurredAt: now,
		Action:     store.ActivitySessionControl,
		// A scoped API key is the actor (APIKeyID). ProfileID anchors the row to
		// the target Profile so self-scoped activity reads can see that their
		// session was controlled without seeing the operator-only key id.
		ProfileID:  session.ProfileID,
		TargetType: "session",
		TargetID:   string(sessionID),
		APIKeyID:   scope.APIKeyID,
	}, now); err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "playback control failed", err)
		return
	}
	writeJSON(w, http.StatusAccepted, v1PlaybackControlResponse{SessionID: string(sessionID), Command: command})
}

// v1ScanRequest is the POST /v1/scans body: a Library to scan and an optional
// root. An empty root scans the Library's persisted roots, mirroring the
// GraphQL scanLibrary mutation.
type v1ScanRequest struct {
	LibraryID string `json:"libraryID"`
	Root      string `json:"root"`
}

type v1ScanResponse struct {
	JobIDs []string `json:"jobIDs"`
}

// v1ScanFailureResponse is the 500 body when an enqueue fails part-way: the
// usual error envelope plus the IDs of the jobs already queued (possibly none).
type v1ScanFailureResponse struct {
	Error  string   `json:"error"`
	JobIDs []string `json:"jobIDs"`
}

const v1ScanJobLimit = 200

func (s *Server) v1Scan(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	r.Body = http.MaxBytesReader(w, r.Body, maxControlBody)
	scope, ok := s.v1Scope(w, r, store.ScopeIngest)
	if !ok {
		return
	}
	if s.v1 == nil || s.v1ScanEnqueue == nil {
		writeError(w, r, http.StatusServiceUnavailable, "ingest unavailable")
		return
	}
	var req v1ScanRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeDecodeError(w, r, err)
		return
	}
	libraryID := store.LibraryID(strings.TrimSpace(req.LibraryID))
	if libraryID == "" {
		writeError(w, r, http.StatusBadRequest, "libraryID is required")
		return
	}
	// Gate on the same Library-visibility check scanLibrary applies: a Library
	// the key cannot currently see is "unknown" (never an existence oracle), so
	// the enqueue is refused before touching Library-scoped state.
	libraries, err := s.v1.Libraries(r.Context(), scope.LibraryFilter())
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "library read failed", err)
		return
	}
	known := false
	for _, library := range libraries {
		if library.ID == libraryID {
			known = true
			break
		}
	}
	if !known {
		writeError(w, r, http.StatusNotFound, "unknown library")
		return
	}
	persisted, err := s.v1.LibraryRoots(r.Context(), libraryID)
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "library roots read failed", err)
		return
	}
	if len(persisted) == 0 {
		writeError(w, r, http.StatusBadRequest, "library has no roots")
		return
	}
	roots := persisted
	if root := strings.TrimSpace(req.Root); root != "" {
		if !stringInSlice(root, persisted) {
			writeError(w, r, http.StatusBadRequest, "root is not configured for library")
			return
		}
		roots = []string{root}
	}
	if len(roots) > v1ScanJobLimit {
		writeError(w, r, http.StatusBadRequest, "too many library roots; specify one root")
		return
	}
	jobIDs := make([]string, 0, len(roots))
	for _, root := range roots {
		jobID, err := s.v1ScanEnqueue(r.Context(), libraryID, root)
		if err != nil {
			// Jobs queued before the failure stay queued, so the error names
			// them; a caller can track or skip those roots on retry.
			logRequestFailure(r.Context(), r, http.StatusInternalServerError, "scan enqueue failed", err)
			writeJSON(w, http.StatusInternalServerError, v1ScanFailureResponse{Error: "scan enqueue failed", JobIDs: jobIDs})
			return
		}
		jobIDs = append(jobIDs, string(jobID))
	}
	writeJSON(w, http.StatusAccepted, v1ScanResponse{JobIDs: jobIDs})
}

func stringInSlice(needle string, haystack []string) bool {
	for _, item := range haystack {
		if item == needle {
			return true
		}
	}
	return false
}

const (
	maxBackupUploadBody      = 64 << 20
	maxBackupMultipartMemory = 1 << 20
	maxBackupImageSniffBytes = 1 << 20
	maxBackupImagePixels     = 100_000_000
	backupSecurePhaseName    = "backup secure phase"

	// backupUploadReadDeadline bounds how long a single backup upload's body
	// read may take, extended past the server's global 60s ReadTimeout
	// (internal/app/app.go) so a maxBackupUploadBody (64 MiB) body still
	// finishes on a slow-uplink floor of ~600 Kbit/s sustained.
	backupUploadReadDeadline = 15 * time.Minute
)

type v1BackupStatusResponse struct {
	LibraryID  string `json:"libraryID"`
	Paused     bool   `json:"paused"`
	QuotaBytes int64  `json:"quotaBytes"`
}

func (s *Server) v1BackupStatus(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.v1Scope(w, r, store.ScopeBackup)
	if !ok {
		return
	}
	if s.v1 == nil {
		writeError(w, r, http.StatusServiceUnavailable, "backup ingest unavailable")
		return
	}
	if scope.ProfileID == "" {
		writeError(w, r, http.StatusForbidden, "backup scope must be profile-bound")
		return
	}
	libraryID := store.LibraryID(strings.TrimSpace(r.PathValue("libraryID")))
	if libraryID == "" {
		writeError(w, r, http.StatusBadRequest, "libraryID is required")
		return
	}
	if !s.v1BackupLibraryAllowed(w, r, scope, libraryID) {
		return
	}
	policy, err := s.v1.BackupIngestStatus(r.Context(), scope.ProfileID, libraryID)
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "backup status read failed", err)
		return
	}
	writeJSON(w, http.StatusOK, v1BackupStatusResponse{
		LibraryID:  string(libraryID),
		Paused:     policy.Paused,
		QuotaBytes: policy.QuotaBytes,
	})
}

type v1BackupMediaResponse struct {
	MediaID     string `json:"mediaID"`
	LibraryID   string `json:"libraryID"`
	Fingerprint string `json:"fingerprint"`
	Paused      bool   `json:"paused"`
}

func (s *Server) v1BackupMedia(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	if err := http.NewResponseController(w).SetReadDeadline(time.Now().Add(backupUploadReadDeadline)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		writeErrorCause(w, r, http.StatusInternalServerError, "backup upload deadline failed", err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBackupUploadBody)
	scope, ok := s.v1Scope(w, r, store.ScopeBackup)
	if !ok {
		return
	}
	if s.v1 == nil {
		writeError(w, r, http.StatusServiceUnavailable, "backup ingest unavailable")
		return
	}
	if s.backupEncryptor == nil {
		writeError(w, r, http.StatusServiceUnavailable, backupSecurePhaseName+" unavailable")
		return
	}
	if scope.ProfileID == "" {
		writeError(w, r, http.StatusForbidden, "backup scope must be profile-bound")
		return
	}
	if err := r.ParseMultipartForm(maxBackupMultipartMemory); err != nil {
		writeError(w, r, http.StatusBadRequest, "multipart backup upload is required")
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	libraryID := store.LibraryID(strings.TrimSpace(r.FormValue("libraryID")))
	if libraryID == "" {
		writeError(w, r, http.StatusBadRequest, "libraryID is required")
		return
	}
	if !s.v1BackupLibraryAllowed(w, r, scope, libraryID) {
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, r, http.StatusBadRequest, "file is required")
		return
	}
	defer file.Close()
	if header.Size <= 0 {
		writeError(w, r, http.StatusBadRequest, "file is empty")
		return
	}
	class := store.MediaClass(strings.TrimSpace(r.FormValue("class")))
	contentType := header.Header.Get("Content-Type")
	plainReader := io.Reader(file)
	if class == store.MediaClassImage || strings.HasPrefix(contentType, "image/") {
		prefix, err := readBackupPrefix(file, maxBackupImageSniffBytes)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, "backup file read failed")
			return
		}
		cfg, _, err := image.DecodeConfig(bytes.NewReader(prefix))
		if err != nil {
			writeError(w, r, http.StatusBadRequest, "image decode rejected upload")
			return
		}
		if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width) > maxBackupImagePixels/int64(cfg.Height) {
			writeError(w, r, http.StatusBadRequest, "image dimensions exceed backup limit")
			return
		}
		if class == "" {
			class = store.MediaClassImage
		}
		plainReader = io.MultiReader(bytes.NewReader(prefix), file)
	}
	result, err := s.v1.BackupIngest(r.Context(), store.BackupIngestRequest{
		LibraryID:   libraryID,
		ProfileID:   scope.ProfileID,
		Title:       r.FormValue("title"),
		Container:   firstNonEmpty(strings.TrimSpace(r.FormValue("container")), backupContainerFromFilename(header.Filename)),
		Codec:       strings.TrimSpace(r.FormValue("codec")),
		Class:       class,
		SizeBytes:   header.Size,
		ModTime:     time.Now().UTC(),
		Filter:      scope.LibraryFilter(),
		Encryptor:   s.backupEncryptor,
		PlainReader: plainReader,
		PairingKey:  r.FormValue("pairingKey"),
		PartRole:    strings.TrimSpace(r.FormValue("partRole")),
	})
	if err != nil {
		var validationErr store.ValidationError
		switch {
		case errors.Is(err, store.ErrBackupKeyUnavailable):
			writeError(w, r, http.StatusLocked, "backup library is sealed")
		case errors.Is(err, store.ErrBackupIngestPaused):
			writeJSON(w, http.StatusLocked, v1BackupMediaResponse{LibraryID: string(libraryID), Paused: true})
		case errors.Is(err, store.ErrBackupIngestQuotaExceeded):
			writeError(w, r, http.StatusInsufficientStorage, "backup quota exceeded")
		case errors.Is(err, store.ErrBackupIngestHeadroom):
			writeError(w, r, http.StatusInsufficientStorage, "backup disk headroom exhausted")
		case errors.As(err, &validationErr):
			writeError(w, r, http.StatusBadRequest, validationErr.Error())
		default:
			writeErrorCause(w, r, http.StatusInternalServerError, "backup ingest failed", err)
		}
		return
	}
	writeJSON(w, http.StatusCreated, v1BackupMediaResponse{
		MediaID:     string(result.Media.ID),
		LibraryID:   string(result.Media.LibraryID),
		Fingerprint: result.Fingerprint,
	})
}

func readBackupPrefix(r io.Reader, limit int64) ([]byte, error) {
	var buf bytes.Buffer
	_, err := io.CopyN(&buf, r, limit)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (s *Server) v1BackupLibraryAllowed(w http.ResponseWriter, r *http.Request, scope auth.Scope, libraryID store.LibraryID) bool {
	libraries, err := s.v1.Libraries(r.Context(), scope.LibraryFilter())
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "library read failed", err)
		return false
	}
	for _, library := range libraries {
		if library.ID == libraryID {
			return true
		}
	}
	writeError(w, r, http.StatusNotFound, "unknown library")
	return false
}

func backupContainerFromFilename(filename string) string {
	ext := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(filepath.Ext(filename))), ".")
	if ext == "" {
		return "bin"
	}
	return ext
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// Resumable camera-backup upload (CORE-0087, ADR-0045 §2.11). A client
// declares an original by size, sha256 and content type, PUTs contiguous
// chunks each carrying its own sha256, asks for the committed offset after any
// interruption (GET or HEAD), and finalizes once every byte is committed.
// /v1/backups/media stays the single-request path for small originals.

const (
	backupUploadOffsetHeader      = "Upload-Offset"
	backupUploadLengthHeader      = "Upload-Length"
	backupUploadChunkSHA256Header = "Upload-Chunk-SHA256"
)

type v1BackupUploadCreateRequest struct {
	SHA256      string `json:"sha256"`
	Size        int64  `json:"size"`
	ContentType string `json:"contentType"`
}

type v1BackupUploadFinalizeRequest struct {
	Title     string `json:"title,omitempty"`
	FileName  string `json:"fileName,omitempty"`
	Class     string `json:"class,omitempty"`
	Container string `json:"container,omitempty"`
	Codec     string `json:"codec,omitempty"`
}

type v1BackupUploadResponse struct {
	UploadID      string    `json:"uploadID"`
	LibraryID     string    `json:"libraryID"`
	SHA256        string    `json:"sha256"`
	Size          int64     `json:"size"`
	ContentType   string    `json:"contentType"`
	Offset        int64     `json:"offset"`
	Complete      bool      `json:"complete"`
	Deduplicated  bool      `json:"deduplicated"`
	MediaID       string    `json:"mediaID,omitempty"`
	ExpiresAt     time.Time `json:"expiresAt"`
	MaxChunkBytes int64     `json:"maxChunkBytes"`
	// UploadGrant is the credential for this session's chunk PUTs and
	// finalize (CORE-4186). createBackupUpload and getBackupUpload mint one
	// while the session is open; other responses omit it.
	UploadGrant *v1BackupUploadGrant `json:"uploadGrant,omitempty"`
}

func v1BackupUploadBody(session store.BackupUploadSession) v1BackupUploadResponse {
	return v1BackupUploadResponse{
		UploadID:      session.ID,
		LibraryID:     string(session.LibraryID),
		SHA256:        session.SHA256,
		Size:          session.SizeBytes,
		ContentType:   session.ContentType,
		Offset:        session.CommittedBytes,
		Complete:      session.Complete,
		Deduplicated:  session.Deduplicated,
		MediaID:       string(session.MediaID),
		ExpiresAt:     session.ExpiresAt.UTC(),
		MaxChunkBytes: store.BackupUploadMaxChunk,
	}
}

func writeBackupUpload(w http.ResponseWriter, status int, session store.BackupUploadSession) {
	setBackupUploadHeaders(w, session)
	writeJSON(w, status, v1BackupUploadBody(session))
}

// writeBackupUploadWithGrant answers createBackupUpload and getBackupUpload:
// the session plus a freshly minted upload grant while it is open.
func (s *Server) writeBackupUploadWithGrant(w http.ResponseWriter, r *http.Request, status int, scope auth.Scope, session store.BackupUploadSession) {
	grant, err := s.issueBackupUploadGrant(scope, session)
	if errors.Is(err, errBackupUploadGrantsFull) {
		writeError(w, r, http.StatusTooManyRequests, "too many live upload grants")
		return
	}
	if err != nil {
		writeBackupUploadError(w, r, session.LibraryID, store.BackupUploadSession{}, err)
		return
	}
	body := v1BackupUploadBody(session)
	body.UploadGrant = grant
	setBackupUploadHeaders(w, session)
	writeJSON(w, status, body)
}

func setBackupUploadHeaders(w http.ResponseWriter, session store.BackupUploadSession) {
	if session.ID == "" {
		return
	}
	w.Header().Set(backupUploadOffsetHeader, strconv.FormatInt(session.CommittedBytes, 10))
	w.Header().Set(backupUploadLengthHeader, strconv.FormatInt(session.SizeBytes, 10))
	w.Header().Set("Cache-Control", "no-store")
}

// v1BackupUploadScope authenticates a backup-upload route and resolves its
// Library: a profile-bound backup-scope key that can see the Library.
func (s *Server) v1BackupUploadScope(w http.ResponseWriter, r *http.Request) (auth.Scope, store.LibraryID, bool) {
	scope, ok := s.v1Scope(w, r, store.ScopeBackup)
	if !ok {
		return auth.Scope{}, "", false
	}
	if s.v1 == nil {
		writeError(w, r, http.StatusServiceUnavailable, "backup ingest unavailable")
		return auth.Scope{}, "", false
	}
	if scope.ProfileID == "" {
		writeError(w, r, http.StatusForbidden, "backup scope must be profile-bound")
		return auth.Scope{}, "", false
	}
	libraryID := store.LibraryID(strings.TrimSpace(r.PathValue("libraryID")))
	if libraryID == "" {
		writeError(w, r, http.StatusBadRequest, "libraryID is required")
		return auth.Scope{}, "", false
	}
	if !s.v1BackupLibraryAllowed(w, r, scope, libraryID) {
		return auth.Scope{}, "", false
	}
	return scope, libraryID, true
}

func (s *Server) v1CreateBackupUpload(w http.ResponseWriter, r *http.Request) {
	scope, libraryID, ok := s.v1BackupUploadScope(w, r)
	if !ok {
		return
	}
	if s.backupEncryptor == nil {
		writeError(w, r, http.StatusServiceUnavailable, backupSecurePhaseName+" unavailable")
		return
	}
	var req v1BackupUploadCreateRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeDecodeError(w, r, err)
		return
	}
	if !backupImageTypeInspectable(req.ContentType) {
		writeError(w, r, http.StatusBadRequest, "image type cannot pass the backup image gate; send image/jpeg, image/png or image/gif")
		return
	}
	session, err := s.v1.CreateBackupUpload(r.Context(), store.BackupUploadCreate{
		LibraryID:   libraryID,
		ProfileID:   scope.ProfileID,
		SHA256:      req.SHA256,
		SizeBytes:   req.Size,
		ContentType: req.ContentType,
		Filter:      scope.LibraryFilter(),
	}, time.Now().UTC())
	if err != nil {
		writeBackupUploadError(w, r, libraryID, session, err)
		return
	}
	status := http.StatusOK
	if session.Created {
		status = http.StatusCreated
	}
	s.writeBackupUploadWithGrant(w, r, status, scope, session)
}

func (s *Server) v1GetBackupUpload(w http.ResponseWriter, r *http.Request) {
	scope, libraryID, ok := s.v1BackupUploadScope(w, r)
	if !ok {
		return
	}
	session, err := s.v1.BackupUpload(r.Context(), libraryID, scope.ProfileID, r.PathValue("uploadID"), time.Now().UTC())
	if err != nil {
		writeBackupUploadError(w, r, libraryID, session, err)
		return
	}
	s.writeBackupUploadWithGrant(w, r, http.StatusOK, scope, session)
}

func (s *Server) v1PutBackupUploadChunk(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	if err := http.NewResponseController(w).SetReadDeadline(time.Now().Add(backupUploadReadDeadline)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		writeErrorCause(w, r, http.StatusInternalServerError, "backup upload deadline failed", err)
		return
	}
	scope, libraryID, ok := s.v1BackupUploadGrantScope(w, r)
	if !ok {
		return
	}
	chunk, status, msg := parseBackupUploadChunk(r)
	if status != 0 {
		writeError(w, r, status, msg)
		return
	}
	if s.backupEncryptor == nil {
		writeError(w, r, http.StatusServiceUnavailable, backupSecurePhaseName+" unavailable")
		return
	}
	chunk.Encryptor = s.backupEncryptor
	chunk.Body = http.MaxBytesReader(w, r.Body, store.BackupUploadMaxChunk)
	session, err := s.v1.AppendBackupUploadChunk(r.Context(), libraryID, scope.ProfileID, r.PathValue("uploadID"), chunk, time.Now().UTC())
	if err != nil {
		writeBackupUploadError(w, r, libraryID, session, err)
		return
	}
	writeBackupUpload(w, http.StatusOK, session)
}

// parseBackupUploadChunk reads the chunk's range from Content-Range
// ("bytes <first>-<last>/<size|*>") or, failing that, Upload-Offset plus
// Content-Length, and its required per-chunk sha256.
func parseBackupUploadChunk(r *http.Request) (store.BackupUploadChunk, int, string) {
	chunk := store.BackupUploadChunk{SHA256: strings.TrimSpace(r.Header.Get(backupUploadChunkSHA256Header))}
	if chunk.SHA256 == "" {
		return chunk, http.StatusBadRequest, backupUploadChunkSHA256Header + " is required"
	}
	if raw := strings.TrimSpace(r.Header.Get("Content-Range")); raw != "" {
		spec, ok := strings.CutPrefix(raw, "bytes ")
		rangePart, totalPart, okTotal := strings.Cut(spec, "/")
		firstPart, lastPart, okRange := strings.Cut(rangePart, "-")
		first, errFirst := strconv.ParseInt(firstPart, 10, 64)
		last, errLast := strconv.ParseInt(lastPart, 10, 64)
		if !ok || !okTotal || !okRange || errFirst != nil || errLast != nil || first < 0 || last < first {
			return chunk, http.StatusBadRequest, "Content-Range must be bytes <first>-<last>/<size>"
		}
		if totalPart != "*" {
			total, err := strconv.ParseInt(totalPart, 10, 64)
			if err != nil || total <= last {
				return chunk, http.StatusBadRequest, "Content-Range must be bytes <first>-<last>/<size>"
			}
			chunk.Total = total
		}
		chunk.Offset, chunk.Length = first, last-first+1
		if r.ContentLength >= 0 && r.ContentLength != chunk.Length {
			return chunk, http.StatusBadRequest, "Content-Length does not match Content-Range"
		}
	} else {
		offset, err := strconv.ParseInt(strings.TrimSpace(r.Header.Get(backupUploadOffsetHeader)), 10, 64)
		if err != nil || offset < 0 {
			return chunk, http.StatusBadRequest, "Content-Range or " + backupUploadOffsetHeader + " is required"
		}
		if r.ContentLength <= 0 {
			return chunk, http.StatusLengthRequired, "Content-Length is required"
		}
		chunk.Offset, chunk.Length = offset, r.ContentLength
	}
	if chunk.Length > store.BackupUploadMaxChunk {
		return chunk, http.StatusRequestEntityTooLarge, "chunk exceeds the backup upload chunk limit"
	}
	return chunk, 0, ""
}

func (s *Server) v1FinalizeBackupUpload(w http.ResponseWriter, r *http.Request) {
	scope, libraryID, ok := s.v1BackupUploadGrantScope(w, r)
	if !ok {
		return
	}
	if s.backupEncryptor == nil {
		writeError(w, r, http.StatusServiceUnavailable, backupSecurePhaseName+" unavailable")
		return
	}
	var req v1BackupUploadFinalizeRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeDecodeError(w, r, err)
		return
	}
	id := r.PathValue("uploadID")
	now := time.Now().UTC()
	current, err := s.v1.BackupUpload(r.Context(), libraryID, scope.ProfileID, id, now)
	if err != nil {
		writeBackupUploadError(w, r, libraryID, current, err)
		return
	}
	class := store.MediaClass(strings.TrimSpace(req.Class))
	var inspect func(io.Reader) error
	if class == store.MediaClassImage || strings.HasPrefix(current.ContentType, "image/") {
		if class == "" {
			class = store.MediaClassImage
		}
		inspect = inspectBackupImage
	}
	session, err := s.v1.FinalizeBackupUpload(r.Context(), libraryID, scope.ProfileID, id, store.BackupUploadFinalize{
		Title:     firstNonEmpty(strings.TrimSpace(req.Title), strings.TrimSpace(req.FileName)),
		Container: firstNonEmpty(strings.TrimSpace(req.Container), backupContainerFromFilename(req.FileName)),
		Codec:     strings.TrimSpace(req.Codec),
		Class:     class,
		ModTime:   now,
		Filter:    scope.LibraryFilter(),
		Encryptor: s.backupEncryptor,
		Inspect:   inspect,
	}, now)
	if err != nil {
		writeBackupUploadError(w, r, libraryID, session, err)
		return
	}
	s.uploadGrants.revokeSession(libraryID, scope.ProfileID, id)
	writeBackupUpload(w, http.StatusOK, session)
}

// backupInspectableImageTypes are the image types inspectBackupImage can
// decode: the formats registered by this file's image imports. Finalize runs
// that gate on every image, so any other image type would be rejected only
// after all of its bytes were uploaded.
var backupInspectableImageTypes = map[string]bool{"image/jpeg": true, "image/png": true, "image/gif": true}

// backupImageTypeInspectable reports whether a declared content type can pass
// finalize's image gate. A type that does not parse, or is not an image, is
// left for the store to judge.
func backupImageTypeInspectable(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(strings.TrimSpace(contentType))
	if err != nil || !strings.HasPrefix(mediaType, "image/") {
		return true
	}
	return backupInspectableImageTypes[mediaType]
}

// inspectBackupImage applies backupMedia's hostile-image gate to staged bytes.
func inspectBackupImage(staged io.Reader) error {
	prefix, err := readBackupPrefix(staged, maxBackupImageSniffBytes)
	if err != nil {
		return err
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(prefix))
	if err != nil {
		return store.ValidationError("image decode rejected upload")
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width) > maxBackupImagePixels/int64(cfg.Height) {
		return store.ValidationError("image dimensions exceed backup limit")
	}
	return nil
}

func (s *Server) v1CancelBackupUpload(w http.ResponseWriter, r *http.Request) {
	scope, libraryID, ok := s.v1BackupUploadScope(w, r)
	if !ok {
		return
	}
	if err := s.v1.CancelBackupUpload(r.Context(), libraryID, scope.ProfileID, r.PathValue("uploadID")); err != nil {
		writeBackupUploadError(w, r, libraryID, store.BackupUploadSession{}, err)
		return
	}
	s.uploadGrants.revokeSession(libraryID, scope.ProfileID, r.PathValue("uploadID"))
	w.WriteHeader(http.StatusNoContent)
}

func writeBackupUploadError(w http.ResponseWriter, r *http.Request, libraryID store.LibraryID, session store.BackupUploadSession, err error) {
	var validationErr store.ValidationError
	var maxBytes *http.MaxBytesError
	switch {
	case errors.Is(err, store.ErrBackupUploadNotFound):
		writeError(w, r, http.StatusNotFound, "backup upload not found")
	case errors.Is(err, store.ErrBackupUploadOffsetConflict):
		setBackupUploadHeaders(w, session)
		writeError(w, r, http.StatusConflict, "chunk does not continue the committed offset")
	case errors.Is(err, store.ErrBackupUploadIncomplete):
		setBackupUploadHeaders(w, session)
		writeError(w, r, http.StatusConflict, "backup upload is missing bytes")
	case errors.Is(err, store.ErrBackupUploadChecksumMismatch):
		setBackupUploadHeaders(w, session)
		writeError(w, r, http.StatusBadRequest, "chunk does not match "+backupUploadChunkSHA256Header)
	case errors.Is(err, store.ErrBackupUploadDigestMismatch):
		writeError(w, r, http.StatusUnprocessableEntity, "backup upload does not match its sha256")
	case errors.Is(err, store.ErrBackupUploadTooLarge), errors.As(err, &maxBytes):
		writeError(w, r, http.StatusRequestEntityTooLarge, "backup upload exceeds its size limit")
	case errors.Is(err, store.ErrBackupUploadTooMany):
		writeError(w, r, http.StatusTooManyRequests, "too many open backup uploads")
	case errors.Is(err, store.ErrBackupKeyUnavailable):
		writeError(w, r, http.StatusLocked, "backup library is sealed")
	case errors.Is(err, store.ErrBackupIngestPaused):
		writeJSON(w, http.StatusLocked, v1BackupMediaResponse{LibraryID: string(libraryID), Paused: true})
	case errors.Is(err, store.ErrBackupIngestQuotaExceeded):
		writeError(w, r, http.StatusInsufficientStorage, "backup quota exceeded")
	case errors.Is(err, store.ErrBackupIngestHeadroom):
		writeError(w, r, http.StatusInsufficientStorage, "backup disk headroom exhausted")
	case errors.As(err, &validationErr):
		setBackupUploadHeaders(w, session)
		writeError(w, r, http.StatusBadRequest, validationErr.Error())
	default:
		writeErrorCause(w, r, http.StatusInternalServerError, "backup upload failed", err)
	}
}
