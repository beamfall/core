package server

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/beamfall/core/internal/scan"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func testV1ScanEnqueuer(st *store.Store) V1ScanEnqueuer {
	return func(ctx context.Context, libraryID store.LibraryID, root string) (store.JobID, error) {
		job, err := scan.NewJob(scan.JobRequest{LibraryID: libraryID, Root: root, CreatedAt: time.Now().UTC()})
		if err != nil {
			return "", err
		}
		created, err := st.EnqueueJob(ctx, job)
		if err != nil {
			return "", err
		}
		return created.ID, nil
	}
}

// mintKey creates a scoped developer API key on the test store and returns the
// full bfk_ string for the Authorization header. profileID "" mints an
// admin-scoped (unbound) key.
func mintKey(t *testing.T, st *store.Store, name string, profileID store.ProfileID, scopes ...store.APIScope) string {
	t.Helper()
	_, key, err := st.CreateScopedAPIKey(context.Background(), name, scopes, profileID, time.Now().UTC())
	if err != nil {
		t.Fatalf("CreateScopedAPIKey(%s): %v", name, err)
	}
	return key
}

func v1Get(t *testing.T, srv *Server, path, key string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func v1Post(t *testing.T, srv *Server, path, key, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := newJSONRequest(http.MethodPost, path, bytes.NewReader([]byte(body)))
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

// TestV1RequiresMatchingScope pins per-route scope enforcement: a read-catalog
// key reads the catalog, an ingest-only key is 403 on it, and an ingest key can
// hit the scan trigger but not the catalog. A session credential (no API
// scopes) is rejected from every /v1/ route.
func TestV1RequiresMatchingScope(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)

	catalogKey := mintKey(t, st, "catalog", "", store.ScopeReadCatalog)
	ingestKey := mintKey(t, st, "ingest", "", store.ScopeIngest)

	// read-catalog key reads /v1/libraries.
	if rec := v1Get(t, srv, "/v1/libraries", catalogKey); rec.Code != http.StatusOK {
		t.Fatalf("catalog key GET /v1/libraries = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	// ingest-only key is forbidden on the catalog read.
	if rec := v1Get(t, srv, "/v1/libraries", ingestKey); rec.Code != http.StatusForbidden {
		t.Fatalf("ingest key GET /v1/libraries = %d, want 403: %s", rec.Code, rec.Body.String())
	}

	// read-catalog key is forbidden on the ingest trigger.
	scanRoot := filepath.Join(t.TempDir(), "scan-root")
	if err := os.MkdirAll(scanRoot, 0o750); err != nil {
		t.Fatalf("mkdir scan root: %v", err)
	}
	if err := st.SetLibraryRoots(context.Background(), "library-local", []string{scanRoot}); err != nil {
		t.Fatalf("SetLibraryRoots: %v", err)
	}
	scanReq := func(key string) *httptest.ResponseRecorder {
		body := bytes.NewReader([]byte(`{"libraryID":"library-local","root":` + strconv.Quote(scanRoot) + `}`))
		req := newJSONRequest(http.MethodPost, "/v1/scans", body)
		req.Header.Set("Authorization", "Bearer "+key)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}
	if rec := scanReq(catalogKey); rec.Code != http.StatusForbidden {
		t.Fatalf("catalog key POST /v1/scans = %d, want 403: %s", rec.Code, rec.Body.String())
	}

	// ingest key hits the scan trigger (202 + a job id).
	rec := scanReq(ingestKey)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("ingest key POST /v1/scans = %d, want 202: %s", rec.Code, rec.Body.String())
	}
	var scanResp struct {
		JobIDs []string `json:"jobIDs"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &scanResp); err != nil {
		t.Fatalf("decode scan response: %v", err)
	}
	if len(scanResp.JobIDs) != 1 || scanResp.JobIDs[0] == "" {
		t.Fatalf("jobIDs = %#v, want one non-empty id", scanResp.JobIDs)
	}

	// An enrolled device Session reads the catalog (ADR-0234 D1) but carries no
	// API scopes, so the automation routes reject it.
	req := httptest.NewRequest(http.MethodGet, "/v1/libraries", nil)
	authorizeViewer(req)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("device session GET /v1/libraries = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	req = newJSONRequest(http.MethodPost, "/v1/scans", strings.NewReader(`{"libraryID":"library-local","root":`+strconv.Quote(scanRoot)+`}`))
	authorizeViewer(req)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("device session POST /v1/scans = %d, want 403: %s", rec.Code, rec.Body.String())
	}

	// No credential at all is 401.
	if rec := v1Get(t, srv, "/v1/libraries", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no credential GET /v1/libraries = %d, want 401: %s", rec.Code, rec.Body.String())
	}
}

func TestV1ScanRequiresPersistedLibraryRoot(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	scanRoot := filepath.Join(t.TempDir(), "scan-root")
	if err := os.MkdirAll(scanRoot, 0o750); err != nil {
		t.Fatalf("mkdir scan root: %v", err)
	}
	if err := st.SetLibraryRoots(context.Background(), "library-local", []string{scanRoot}); err != nil {
		t.Fatalf("SetLibraryRoots: %v", err)
	}
	key := mintKey(t, st, "ingest", "", store.ScopeIngest)

	otherRoot := filepath.Join(t.TempDir(), "other")
	if rec := v1Post(t, srv, "/v1/scans", key, `{"libraryID":"library-local","root":`+strconv.Quote(otherRoot)+`}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("outside root POST /v1/scans = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	rec := v1Post(t, srv, "/v1/scans", key, `{"libraryID":"library-local","root":`+strconv.Quote(scanRoot)+`}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("persisted root POST /v1/scans = %d, want 202: %s", rec.Code, rec.Body.String())
	}
}

// TestV1ScanPartialEnqueueReportsQueuedJobs pins that an enqueue failing
// part-way through a Library's roots still answers 500, but names the jobs
// already queued so the caller is not left blind to them.
func TestV1ScanPartialEnqueueReportsQueuedJobs(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	first := filepath.Join(t.TempDir(), "first")
	second := filepath.Join(t.TempDir(), "second")
	if err := st.SetLibraryRoots(context.Background(), "library-local", []string{first, second}); err != nil {
		t.Fatalf("SetLibraryRoots: %v", err)
	}
	key := mintKey(t, st, "ingest", "", store.ScopeIngest)

	for _, tc := range []struct {
		name     string
		failRoot string
		wantIDs  []string
	}{
		{name: "second root fails", failRoot: second, wantIDs: []string{"job-" + first}},
		{name: "first root fails", failRoot: first, wantIDs: []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv.SetV1ScanEnqueuer(func(_ context.Context, _ store.LibraryID, root string) (store.JobID, error) {
				if root == tc.failRoot {
					return "", errors.New("queue full")
				}
				return store.JobID("job-" + root), nil
			})
			rec := v1Post(t, srv, "/v1/scans", key, `{"libraryID":"library-local"}`)
			if rec.Code != http.StatusInternalServerError {
				t.Fatalf("POST /v1/scans = %d, want 500: %s", rec.Code, rec.Body.String())
			}
			var body struct {
				Error  string    `json:"error"`
				JobIDs *[]string `json:"jobIDs"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode failure body: %v", err)
			}
			if body.Error != "scan enqueue failed" {
				t.Fatalf("error = %q, want scan enqueue failed", body.Error)
			}
			if body.JobIDs == nil {
				t.Fatalf("failure body has no jobIDs array: %s", rec.Body.String())
			}
			if strings.Join(*body.JobIDs, ",") != strings.Join(tc.wantIDs, ",") {
				t.Fatalf("jobIDs = %#v, want %#v", *body.JobIDs, tc.wantIDs)
			}
		})
	}
}

func TestV1EventsRequiresEventsSubscribeScopedKey(t *testing.T) {
	srv, st := newTestServerWithStore(t)

	req := httptest.NewRequest(http.MethodGet, "/v1/events", nil)
	authorizeViewer(req)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("session GET /v1/events = %d, want 403: %s", rec.Code, rec.Body.String())
	}

	catalogKey := mintKey(t, st, "catalog", "", store.ScopeReadCatalog)
	if rec := v1Get(t, srv, "/v1/events", catalogKey); rec.Code != http.StatusForbidden {
		t.Fatalf("catalog key GET /v1/events = %d, want 403: %s", rec.Code, rec.Body.String())
	}

	eventKey := mintKey(t, st, "events", "", store.ScopeEventsSubscribe)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	req = httptest.NewRequest(http.MethodGet, "/v1/events", nil).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+eventKey)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("event key GET /v1/events = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

// TestV1CatalogIsRevealFiltered pins that a Profile-bound catalog key sees only
// its Profile's Libraries: the managed Profile (profile-managed) is granted only
// library-local, so the restricted library-archive never appears, and a Media
// in it resolves to 404.
func TestV1CatalogIsRevealFiltered(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)

	// profile-managed: granted only library-local (development seed).
	managedKey := mintKey(t, st, "managed-catalog", "profile-managed", store.ScopeReadCatalog)

	rec := v1Get(t, srv, "/v1/libraries", managedKey)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var libs struct {
		Libraries []v1LibrarySummary `json:"libraries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &libs); err != nil {
		t.Fatalf("decode libraries: %v", err)
	}
	if len(libs.Libraries) != 1 || libs.Libraries[0].ID != "library-local" {
		t.Fatalf("libraries = %#v, want only library-local", libs.Libraries)
	}

	rec = v1Get(t, srv, "/v1/libraries/library-local/media", managedKey)
	if rec.Code != http.StatusOK {
		t.Fatalf("media list status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var mediaList v1LibraryMediaResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &mediaList); err != nil {
		t.Fatalf("decode media list: %v", err)
	}
	if len(mediaList.Media) == 0 || mediaList.Media[0].LibraryID != "library-local" {
		t.Fatalf("media list = %#v, want non-empty items with libraryID", mediaList.Media)
	}

	// media-archive lives in the restricted library-archive the managed Profile
	// cannot see: the detail read is 404 (hidden and missing stay identical).
	if rec := v1Get(t, srv, "/v1/media/media-archive", managedKey); rec.Code != http.StatusNotFound {
		t.Fatalf("managed key GET /v1/media/media-archive = %d, want 404: %s", rec.Code, rec.Body.String())
	}
	// media-alpha lives in library-local: visible.
	if rec := v1Get(t, srv, "/v1/media/media-alpha", managedKey); rec.Code != http.StatusOK {
		t.Fatalf("managed key GET /v1/media/media-alpha = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

func TestV1SessionsCursorPagination(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	ctx := context.Background()
	future := time.Now().UTC().Add(time.Hour)
	if err := st.RecordStreamToken(ctx, "session-default", "profile-default", "device-tv", "media-direct", "media-alpha", false, future); err != nil {
		t.Fatalf("RecordStreamToken (default): %v", err)
	}
	if err := st.RecordStreamToken(ctx, "session-managed", "profile-managed", "device-tv", "media-direct", "media-alpha", false, future); err != nil {
		t.Fatalf("RecordStreamToken (managed): %v", err)
	}
	key := mintKey(t, st, "sessions-pagination", "", store.ScopeReadSessions)

	first := v1Get(t, srv, "/v1/sessions?limit=1", key)
	if first.Code != http.StatusOK {
		t.Fatalf("first page status = %d, want 200: %s", first.Code, first.Body.String())
	}
	var firstPage v1SessionsResponse
	if err := json.Unmarshal(first.Body.Bytes(), &firstPage); err != nil {
		t.Fatalf("decode first page: %v", err)
	}
	if len(firstPage.Sessions) != 1 || firstPage.NextCursor == "" {
		t.Fatalf("first page = %#v, want one session and a cursor", firstPage)
	}

	second := v1Get(t, srv, "/v1/sessions?limit=1&cursor="+firstPage.NextCursor, key)
	if second.Code != http.StatusOK {
		t.Fatalf("second page status = %d, want 200: %s", second.Code, second.Body.String())
	}
	var secondPage v1SessionsResponse
	if err := json.Unmarshal(second.Body.Bytes(), &secondPage); err != nil {
		t.Fatalf("decode second page: %v", err)
	}
	if len(secondPage.Sessions) != 1 || secondPage.Sessions[0].SessionID == firstPage.Sessions[0].SessionID {
		t.Fatalf("second page = %#v, want a distinct session", secondPage)
	}

	invalid := v1Get(t, srv, "/v1/sessions?cursor=not-a-cursor", key)
	if invalid.Code != http.StatusBadRequest {
		t.Fatalf("invalid cursor status = %d, want 400: %s", invalid.Code, invalid.Body.String())
	}
}

// TestV1SessionsProfileBound pins that a Profile-bound read-sessions key sees
// only its own Profile's active sessions, while an admin-scoped key sees all.
func TestV1SessionsProfileBound(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	ctx := context.Background()
	future := time.Now().UTC().Add(time.Hour)

	// One active session per Profile (seeded directly into the Stream Token
	// ledger, the live-sessions read view).
	if err := st.RecordStreamToken(ctx, "session-default", "profile-default", "device-tv", "media-direct", "media-alpha", false, future); err != nil {
		t.Fatalf("RecordStreamToken (default): %v", err)
	}
	if err := st.RecordStreamToken(ctx, "session-managed", "profile-managed", "device-tv", "media-direct", "media-alpha", false, future); err != nil {
		t.Fatalf("RecordStreamToken (managed): %v", err)
	}

	// Profile-bound key (profile-default) sees only its own session.
	boundKey := mintKey(t, st, "bound-sessions", "profile-default", store.ScopeReadSessions)
	rec := v1Get(t, srv, "/v1/sessions", boundKey)
	if rec.Code != http.StatusOK {
		t.Fatalf("bound key status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var bound struct {
		Sessions []v1SessionItem `json:"sessions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &bound); err != nil {
		t.Fatalf("decode bound sessions: %v", err)
	}
	if len(bound.Sessions) != 1 || bound.Sessions[0].ProfileID != "profile-default" {
		t.Fatalf("bound sessions = %#v, want only profile-default", bound.Sessions)
	}

	// Admin-scoped key (no Profile binding) sees both sessions.
	adminKey := mintKey(t, st, "admin-sessions", "", store.ScopeReadSessions)
	rec = v1Get(t, srv, "/v1/sessions", adminKey)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin key status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var all struct {
		Sessions []v1SessionItem `json:"sessions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &all); err != nil {
		t.Fatalf("decode admin sessions: %v", err)
	}
	if len(all.Sessions) != 2 {
		t.Fatalf("admin sessions = %#v, want both profiles (2)", all.Sessions)
	}
}

func TestV1AmbientRemoteProfileScopedAttachControlAndAuthorityLoss(t *testing.T) {
	srv, st := newTestServerWithStore(t)
	ctx := context.Background()
	future := time.Now().UTC().Add(time.Hour)
	if err := st.RecordStreamToken(ctx, "session-default", "profile-default", "device-tv", "media-direct", "media-alpha", false, future); err != nil {
		t.Fatalf("RecordStreamToken: %v", err)
	}
	readKey := mintKey(t, st, "ambient-read", "profile-default", store.ScopeReadSessions)
	controlKey := mintKey(t, st, "ambient-control", "profile-default", store.ScopePlaybackControl)

	rec := v1Get(t, srv, "/v1/sessions", readKey)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/sessions = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var sessions struct {
		Sessions []v1SessionItem `json:"sessions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &sessions); err != nil {
		t.Fatalf("decode sessions: %v", err)
	}
	if len(sessions.Sessions) != 1 || sessions.Sessions[0].SessionID != "session-default" || sessions.Sessions[0].MediaID != "media-alpha" {
		t.Fatalf("sessions = %#v, want attached ambient target session-default/media-alpha", sessions.Sessions)
	}

	rec = v1Post(t, srv, "/v1/playback-control", controlKey, `{"sessionID":"session-default","command":"pause"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST /v1/playback-control = %d, want 202: %s", rec.Code, rec.Body.String())
	}
	if body := collectSSE(t, srv, authorizeViewer); !strings.Contains(body, "event: "+store.SessionControlKind) || !strings.Contains(body, "pause") {
		t.Fatalf("same-Profile event stream missing ambient transport command:\n%s", body)
	}

	if err := st.TerminateSession(ctx, "session-default"); err != nil {
		t.Fatalf("TerminateSession: %v", err)
	}
	rec = v1Get(t, srv, "/v1/sessions", readKey)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/sessions after authority loss = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	sessions.Sessions = nil
	if err := json.Unmarshal(rec.Body.Bytes(), &sessions); err != nil {
		t.Fatalf("decode sessions after authority loss: %v", err)
	}
	if len(sessions.Sessions) != 0 {
		t.Fatalf("sessions after authority loss = %#v, want none", sessions.Sessions)
	}
	rec = v1Post(t, srv, "/v1/playback-control", controlKey, `{"sessionID":"session-default","command":"resume"}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("POST /v1/playback-control after authority loss = %d, want 404: %s", rec.Code, rec.Body.String())
	}
	req := httptest.NewRequest(http.MethodGet, "/api/events", nil)
	authorizeViewer(req)
	sse := httptest.NewRecorder()
	srv.ServeHTTP(sse, req)
	if sse.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/events after authority loss = %d, want 401: %s", sse.Code, sse.Body.String())
	}
}

func TestV1PlaybackControlRequiresScopeAndCredential(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	catalogKey := mintKey(t, st, "catalog", "profile-default", store.ScopeReadCatalog)
	body := `{"sessionID":"session-default","command":"pause"}`

	if rec := v1Post(t, srv, "/v1/playback-control", "", body); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no credential POST /v1/playback-control = %d, want 401: %s", rec.Code, rec.Body.String())
	}
	if rec := v1Post(t, srv, "/v1/playback-control", catalogKey, body); rec.Code != http.StatusForbidden {
		t.Fatalf("catalog key POST /v1/playback-control = %d, want 403: %s", rec.Code, rec.Body.String())
	}
}

func TestV1PlaybackControlPublishesTransportCommand(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"pause", "resume", "stop", "skip-media", "skip-track", "mute", "unmute"} {
		t.Run(command, func(t *testing.T) {
			srv, st := newTestServerWithStore(t)
			ctx := context.Background()
			future := time.Now().UTC().Add(time.Hour)
			if err := st.RecordStreamToken(ctx, "session-default", "profile-default", "device-tv", "media-direct", "media-alpha", false, future); err != nil {
				t.Fatalf("RecordStreamToken: %v", err)
			}
			key := mintKey(t, st, "control", "profile-default", store.ScopePlaybackControl)

			rec := v1Post(t, srv, "/v1/playback-control", key, `{"sessionID":"session-default","command":"`+command+`"}`)
			if rec.Code != http.StatusAccepted {
				t.Fatalf("POST /v1/playback-control = %d, want 202: %s", rec.Code, rec.Body.String())
			}
			var resp struct {
				SessionID string `json:"sessionID"`
				Command   string `json:"command"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if resp.SessionID != "session-default" || resp.Command != command {
				t.Fatalf("response = %#v, want session-default/%s", resp, command)
			}
			events := sessionControlEvents(t, st)
			if len(events) != 1 {
				t.Fatalf("session-control events = %d, want 1", len(events))
			}
			if events[0].AggregateID != "session-default" {
				t.Fatalf("event AggregateID = %q, want session-default", events[0].AggregateID)
			}
			var payload store.SessionControlPayload
			if err := json.Unmarshal(events[0].Payload, &payload); err != nil {
				t.Fatalf("decode event payload: %v", err)
			}
			if payload.Command != command || payload.ProfileID != "profile-default" || payload.MediaID != "media-alpha" {
				t.Fatalf("payload = %#v, want command/profile-default/media-alpha", payload)
			}
			if len(payload.PlayingMediaIDs) != 1 || payload.PlayingMediaIDs[0] != "media-alpha" {
				t.Fatalf("payload playingMediaIDs = %v, want [media-alpha]", payload.PlayingMediaIDs)
			}
			entries := sessionControlActivity(t, st)
			if len(entries) != 1 {
				t.Fatalf("session-control activity entries = %d, want 1", len(entries))
			}
			if entries[0].APIKeyID == "" || entries[0].ProfileID != "profile-default" || entries[0].TargetID != "session-default" {
				t.Fatalf("activity entry = %+v, want scoped key attribution for profile-default/session-default", entries[0])
			}
		})
	}
}

func TestV1PlaybackControlAdminScopedKeyCanControlVisibleActiveSessions(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	ctx := context.Background()
	future := time.Now().UTC().Add(time.Hour)
	if err := st.RecordStreamToken(ctx, "session-managed", "profile-managed", "device-tv", "media-direct", "media-alpha", false, future); err != nil {
		t.Fatalf("RecordStreamToken: %v", err)
	}
	key := mintKey(t, st, "control-admin", "", store.ScopePlaybackControl)

	rec := v1Post(t, srv, "/v1/playback-control", key, `{"sessionID":"session-managed","command":"pause"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST /v1/playback-control = %d, want 202: %s", rec.Code, rec.Body.String())
	}
	events := sessionControlEvents(t, st)
	if len(events) != 1 {
		t.Fatalf("session-control events = %d, want 1", len(events))
	}
	var payload store.SessionControlPayload
	if err := json.Unmarshal(events[0].Payload, &payload); err != nil {
		t.Fatalf("decode event payload: %v", err)
	}
	if payload.ProfileID != "profile-managed" || payload.MediaID != "media-alpha" {
		t.Fatalf("payload = %#v, want managed profile/media-alpha", payload)
	}
	entries := sessionControlActivity(t, st)
	if len(entries) != 1 {
		t.Fatalf("session-control activity entries = %d, want 1", len(entries))
	}
	if entries[0].APIKeyID == "" || entries[0].ProfileID != "profile-managed" || entries[0].TargetID != "session-managed" {
		t.Fatalf("activity entry = %+v, want scoped key attribution for managed profile/session-managed", entries[0])
	}
}

func TestV1PlaybackControlAfterProfileSwitchTargetsCurrentProfileOnly(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	ctx := context.Background()
	zeta, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID:          "library-local",
		Path:               "/media/v1-zeta.mp4",
		Title:              "V1 Zeta Media",
		Container:          "mp4",
		Codec:              "h264",
		Class:              store.MediaClassVideo,
		ContentFingerprint: "sha256:v1-zeta",
	})
	if err != nil {
		t.Fatalf("ImportMediaFile: %v", err)
	}
	future := time.Now().UTC().Add(time.Hour)
	// Simulate an active session that switched from profile-default (leaving a still-valid
	// stream token in the ledger) to profile-managed (with a newer stream token).
	if err := st.RecordStreamToken(ctx, "session-default", "profile-default", "device-tv", "media-direct", "media-alpha", false, future); err != nil {
		t.Fatalf("RecordStreamToken old profile: %v", err)
	}
	if err := st.SetSessionProfile(ctx, "session-default", "profile-managed"); err != nil {
		t.Fatalf("SetSessionProfile: %v", err)
	}
	if err := st.RecordStreamToken(ctx, "session-default", "profile-managed", "device-tv", "media-direct", zeta.ID, false, future); err != nil {
		t.Fatalf("RecordStreamToken new profile: %v", err)
	}

	oldProfileKey := mintKey(t, st, "control-old", "profile-default", store.ScopePlaybackControl)
	if rec := v1Post(t, srv, "/v1/playback-control", oldProfileKey, `{"sessionID":"session-default","command":"pause"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("old profile key POST /v1/playback-control = %d, want 404: %s", rec.Code, rec.Body.String())
	}

	newProfileKey := mintKey(t, st, "control-new", "profile-managed", store.ScopePlaybackControl)
	rec := v1Post(t, srv, "/v1/playback-control", newProfileKey, `{"sessionID":"session-default","command":"pause"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("new profile key POST /v1/playback-control = %d, want 202: %s", rec.Code, rec.Body.String())
	}
	events := sessionControlEvents(t, st)
	if len(events) != 1 {
		t.Fatalf("session-control events = %d, want 1", len(events))
	}
	var payload store.SessionControlPayload
	if err := json.Unmarshal(events[0].Payload, &payload); err != nil {
		t.Fatalf("decode event payload: %v", err)
	}
	if payload.ProfileID != "profile-managed" || payload.MediaID != zeta.ID {
		t.Fatalf("payload = %#v, want profile-managed/%s", payload, zeta.ID)
	}
	if len(payload.PlayingMediaIDs) != 1 || payload.PlayingMediaIDs[0] != zeta.ID {
		t.Fatalf("payload playingMediaIDs = %v, want [%s]", payload.PlayingMediaIDs, zeta.ID)
	}
}

func TestV1PlaybackControlRejectsInvalidOrUnavailableTargets(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		seed func(t *testing.T, st *store.Store)
		body string
		want int
	}{
		{
			name: "missing sessionID",
			body: `{"command":"pause"}`,
			want: http.StatusBadRequest,
		},
		{
			name: "unknown command",
			body: `{"sessionID":"session-default","command":"teleport"}`,
			want: http.StatusBadRequest,
		},
		{
			// The /v1 body carries no arguments, so argument-bearing verbs
			// (CORE-1678) are a 400 naming the missing argument.
			name: "seek without position",
			body: `{"sessionID":"session-default","command":"seek"}`,
			want: http.StatusBadRequest,
		},
		{
			name: "play-media without media",
			body: `{"sessionID":"session-default","command":"play-media"}`,
			want: http.StatusBadRequest,
		},
		{
			// join-group and leave-group need a groupID the /v1 body cannot carry.
			name: "join-group without group",
			body: `{"sessionID":"session-default","command":"join-group"}`,
			want: http.StatusBadRequest,
		},
		{
			name: "leave-group without group",
			body: `{"sessionID":"session-default","command":"leave-group"}`,
			want: http.StatusBadRequest,
		},
		{
			name: "inactive session",
			body: `{"sessionID":"session-default","command":"pause"}`,
			want: http.StatusNotFound,
		},
		{
			name: "cross profile session",
			seed: func(t *testing.T, st *store.Store) {
				t.Helper()
				if err := st.RecordStreamToken(context.Background(), "session-managed", "profile-managed", "device-tv", "media-direct", "media-alpha", false, time.Now().UTC().Add(time.Hour)); err != nil {
					t.Fatalf("RecordStreamToken: %v", err)
				}
			},
			body: `{"sessionID":"session-managed","command":"pause"}`,
			want: http.StatusNotFound,
		},
		{
			name: "hidden media session",
			seed: func(t *testing.T, st *store.Store) {
				t.Helper()
				if err := st.RecordStreamToken(context.Background(), "session-default", "profile-default", "device-tv", "media-direct", "media-archive", true, time.Now().UTC().Add(time.Hour)); err != nil {
					t.Fatalf("RecordStreamToken: %v", err)
				}
			},
			body: `{"sessionID":"session-default","command":"pause"}`,
			want: http.StatusNotFound,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, st := newTestServerWithStore(t)
			if tt.seed != nil {
				tt.seed(t, st)
			}
			key := mintKey(t, st, "control", "profile-default", store.ScopePlaybackControl)
			rec := v1Post(t, srv, "/v1/playback-control", key, tt.body)
			if rec.Code != tt.want {
				t.Fatalf("POST /v1/playback-control = %d, want %d: %s", rec.Code, tt.want, rec.Body.String())
			}
			if got := len(sessionControlEvents(t, st)); got != 0 {
				t.Fatalf("session-control events = %d, want 0", got)
			}
			if got := len(sessionControlActivity(t, st)); got != 0 {
				t.Fatalf("session-control activity entries = %d, want 0", got)
			}
		})
	}
}

type fakeBackupV1Store struct {
	*store.Store
	status BackupStatus
	err    error
	called bool
	size   int64
	body   []byte
	class  store.MediaClass
}

type BackupStatus = store.BackupIngestPolicy

type noopBackupEncryptor struct{}

func (noopBackupEncryptor) EncryptFile(_, _, _ string) error { return nil }

func (f *fakeBackupV1Store) BackupIngest(ctx context.Context, req store.BackupIngestRequest) (store.BackupIngestResult, error) {
	f.called = true
	f.size = req.SizeBytes
	f.class = req.Class
	body, readErr := io.ReadAll(req.PlainReader)
	if readErr != nil {
		return store.BackupIngestResult{}, readErr
	}
	f.body = body
	if f.err != nil {
		return store.BackupIngestResult{}, f.err
	}
	return store.BackupIngestResult{
		Media:       store.Media{ID: "media-uploaded", LibraryID: req.LibraryID},
		Fingerprint: "sha256:test",
	}, nil
}

func (f *fakeBackupV1Store) BackupIngestStatus(ctx context.Context, profileID store.ProfileID, libraryID store.LibraryID) (store.BackupIngestPolicy, error) {
	if f.status.ProfileID == "" {
		f.status.ProfileID = profileID
	}
	if f.status.LibraryID == "" {
		f.status.LibraryID = libraryID
	}
	return f.status, nil
}

func TestV1BackupRequiresBackupScopeAndProfileBinding(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	srv.SetBackupIngestEncryptor(noopBackupEncryptor{})
	srv.SetV1Store(&fakeBackupV1Store{Store: st})
	body, contentType := backupMultipartBody(t, map[string]string{"libraryID": "library-local", "class": "video"}, "upload.bin", []byte("media bytes"), "application/octet-stream")

	catalogKey := mintKey(t, st, "catalog", "profile-default", store.ScopeReadCatalog)
	if rec := v1PostMultipart(t, srv, "/v1/backups/media", catalogKey, body, contentType); rec.Code != http.StatusForbidden {
		t.Fatalf("catalog key POST /v1/backups/media = %d, want 403: %s", rec.Code, rec.Body.String())
	}

	adminBackupKey := mintKey(t, st, "backup-admin", "", store.ScopeBackup)
	body, contentType = backupMultipartBody(t, map[string]string{"libraryID": "library-local", "class": "video"}, "upload.bin", []byte("media bytes"), "application/octet-stream")
	if rec := v1PostMultipart(t, srv, "/v1/backups/media", adminBackupKey, body, contentType); rec.Code != http.StatusForbidden {
		t.Fatalf("admin-scoped backup key POST /v1/backups/media = %d, want 403: %s", rec.Code, rec.Body.String())
	}

	profileBackupKey := mintKey(t, st, "backup-profile", "profile-default", store.ScopeBackup)
	rec := v1Get(t, srv, "/v1/backups/library-local/status", profileBackupKey)
	if rec.Code != http.StatusOK {
		t.Fatalf("profile backup key GET status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

func TestV1BackupOwnDataLibraryGateAndSecurePhase(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	fake := &fakeBackupV1Store{Store: st}
	srv.SetV1Store(fake)
	key := mintKey(t, st, "backup-profile", "profile-managed", store.ScopeBackup)

	if rec := v1Get(t, srv, "/v1/backups/library-archive/status", key); rec.Code != http.StatusNotFound {
		t.Fatalf("out-of-scope status = %d, want 404: %s", rec.Code, rec.Body.String())
	}

	body, contentType := backupMultipartBody(t, map[string]string{"libraryID": "library-local", "class": "video"}, "upload.bin", []byte("media bytes"), "application/octet-stream")
	rec := v1PostMultipart(t, srv, "/v1/backups/media", key, body, contentType)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "secure phase") {
		t.Fatalf("unwired secure phase = %d %s, want 503 secure phase", rec.Code, rec.Body.String())
	}
	if fake.called {
		t.Fatal("backup store called without secure-phase encryptor")
	}

	srv.SetBackupIngestEncryptor(noopBackupEncryptor{})
	body, contentType = backupMultipartBody(t, map[string]string{"libraryID": "library-archive", "class": "video"}, "upload.bin", []byte("media bytes"), "application/octet-stream")
	rec = v1PostMultipart(t, srv, "/v1/backups/media", key, body, contentType)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("out-of-scope upload = %d, want 404: %s", rec.Code, rec.Body.String())
	}
	if fake.called {
		t.Fatal("backup store called for out-of-scope library")
	}
}

func TestV1BackupStreamsUploadBodyIntoIngest(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	srv.SetBackupIngestEncryptor(noopBackupEncryptor{})
	fake := &fakeBackupV1Store{Store: st}
	srv.SetV1Store(fake)
	key := mintKey(t, st, "backup-profile", "profile-default", store.ScopeBackup)
	upload := bytes.Repeat([]byte("x"), maxBackupMultipartMemory+1024)
	body, contentType := backupMultipartBody(t, map[string]string{"libraryID": "library-local", "class": "video"}, "upload.bin", upload, "application/octet-stream")

	rec := v1PostMultipart(t, srv, "/v1/backups/media", key, body, contentType)

	if rec.Code != http.StatusCreated {
		t.Fatalf("streaming upload POST = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	if fake.size != int64(len(upload)) || !bytes.Equal(fake.body, upload) {
		t.Fatalf("ingest got size=%d body=%d, want %d full bytes", fake.size, len(fake.body), len(upload))
	}
}

func TestV1BackupIngestFailureIsGenericServerError(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	srv.SetBackupIngestEncryptor(noopBackupEncryptor{})
	leakedPath := filepath.Join(t.TempDir(), "private", "ciphertext.partial")
	srv.SetV1Store(&fakeBackupV1Store{
		Store: st,
		err:   &os.PathError{Op: "rename", Path: leakedPath, Err: syscall.EIO},
	})
	key := mintKey(t, st, "backup-profile", "profile-default", store.ScopeBackup)
	body, contentType := backupMultipartBody(t, map[string]string{"libraryID": "library-local", "class": "video"}, "upload.bin", []byte("media bytes"), "application/octet-stream")

	rec := v1PostMultipart(t, srv, "/v1/backups/media", key, body, contentType)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("backup ingest filesystem failure = %d, want 500: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Body.String(); !strings.Contains(got, "backup ingest failed") || strings.Contains(got, leakedPath) {
		t.Fatalf("backup ingest filesystem failure body = %q, want generic error without path %q", got, leakedPath)
	}
}

func TestV1BackupMalformedMultipartIsBadRequest(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	srv.SetBackupIngestEncryptor(noopBackupEncryptor{})
	srv.SetV1Store(&fakeBackupV1Store{Store: st})
	key := mintKey(t, st, "backup-profile", "profile-default", store.ScopeBackup)

	rec := v1PostMultipart(t, srv, "/v1/backups/media", key, []byte("not multipart"), "multipart/form-data; boundary=missing")

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("malformed backup multipart = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

func TestV1BackupPausedAndImageDecodeFailuresAreExplicit(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	srv.SetBackupIngestEncryptor(noopBackupEncryptor{})
	fake := &fakeBackupV1Store{
		Store:  st,
		status: store.BackupIngestPolicy{Paused: true},
		err:    store.ErrBackupIngestPaused,
	}
	srv.SetV1Store(fake)
	key := mintKey(t, st, "backup-profile", "profile-default", store.ScopeBackup)

	status := v1Get(t, srv, "/v1/backups/library-local/status", key)
	if status.Code != http.StatusOK || !strings.Contains(status.Body.String(), `"paused":true`) {
		t.Fatalf("backup status = %d %s, want paused true", status.Code, status.Body.String())
	}
	body, contentType := backupMultipartBody(t, map[string]string{"libraryID": "library-local", "class": "image"}, "bad.png", []byte("not an image"), "image/png")
	rec := v1PostMultipart(t, srv, "/v1/backups/media", key, body, contentType)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad image POST /v1/backups/media = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if fake.called {
		t.Fatal("backup store called after hostile image decode failure")
	}

	body, contentType = backupMultipartBody(t, map[string]string{"libraryID": "library-local", "class": "image"}, "huge.png", hugePNGHeader(t, 10001, 10000), "image/png")
	rec = v1PostMultipart(t, srv, "/v1/backups/media", key, body, contentType)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "dimensions") {
		t.Fatalf("huge image POST = %d %s, want 400 dimensions", rec.Code, rec.Body.String())
	}

	body, contentType = backupMultipartBody(t, map[string]string{"libraryID": "library-local", "class": "video"}, "upload.bin", []byte("media bytes"), "application/octet-stream")
	rec = v1PostMultipart(t, srv, "/v1/backups/media", key, body, contentType)
	if rec.Code != http.StatusLocked || !strings.Contains(rec.Body.String(), `"paused":true`) {
		t.Fatalf("paused backup POST = %d %s, want 423 paused true", rec.Code, rec.Body.String())
	}
}

func TestV1BackupImageSniffReplaysPrefixIntoIngest(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	srv.SetBackupIngestEncryptor(noopBackupEncryptor{})
	fake := &fakeBackupV1Store{Store: st}
	srv.SetV1Store(fake)
	key := mintKey(t, st, "backup-profile", "profile-default", store.ScopeBackup)
	upload := append(hugePNGHeader(t, 32, 24), bytes.Repeat([]byte("x"), 512)...)
	body, contentType := backupMultipartBody(t, map[string]string{"libraryID": "library-local", "class": "image"}, "upload.png", upload, "image/png")

	rec := v1PostMultipart(t, srv, "/v1/backups/media", key, body, contentType)

	if rec.Code != http.StatusCreated {
		t.Fatalf("image backup POST = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	if fake.class != store.MediaClassImage || !bytes.Equal(fake.body, upload) {
		t.Fatalf("ingest class/body = %q/%d, want image/%d replayed bytes", fake.class, len(fake.body), len(upload))
	}
}

// pacingReader releases body bytes in small delayed chunks so a real HTTP
// client/server round trip over TCP takes measurably longer than a short
// server ReadTimeout, modeling a slow uplink.
type pacingReader struct {
	remaining []byte
	chunk     int
	delay     time.Duration
}

func (p *pacingReader) Read(buf []byte) (int, error) {
	if len(p.remaining) == 0 {
		return 0, io.EOF
	}
	time.Sleep(p.delay)
	n := p.chunk
	if n > len(buf) {
		n = len(buf)
	}
	if n > len(p.remaining) {
		n = len(p.remaining)
	}
	copy(buf, p.remaining[:n])
	p.remaining = p.remaining[n:]
	return n, nil
}

// TestV1BackupUploadOutlivesShortServerReadTimeout pins
// BUGREV0925-CORE-BACKUP-UPLOAD-DEADLINE-1: a backup upload whose body
// arrives slower than the server's global http.Server.ReadTimeout must still
// complete, because v1BackupMedia extends the connection's read deadline
// before it reads the body.
func TestV1BackupUploadOutlivesShortServerReadTimeout(t *testing.T) {
	// Not parallel: it has a short network deadline.
	srv, st := newTestServerWithStore(t)
	srv.SetBackupIngestEncryptor(noopBackupEncryptor{})
	fake := &fakeBackupV1Store{Store: st}
	srv.SetV1Store(fake)
	key := mintKey(t, st, "backup-profile", "profile-default", store.ScopeBackup)
	upload := bytes.Repeat([]byte("x"), 4096)
	body, contentType := backupMultipartBody(t, map[string]string{"libraryID": "library-local", "class": "video"}, "upload.bin", upload, "application/octet-stream")

	ts := httptest.NewUnstartedServer(srv)
	ts.Config.ReadTimeout = 200 * time.Millisecond
	ts.Start()
	defer ts.Close()

	req, err := http.NewRequest(http.MethodPost, ts.URL+"/v1/backups/media", &pacingReader{remaining: body, chunk: 200, delay: 40 * time.Millisecond})
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Authorization", "Bearer "+key)

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("backup upload trickled past the %s server ReadTimeout: %v", ts.Config.ReadTimeout, err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("trickled backup upload = %d, want 201: %s", resp.StatusCode, respBody)
	}
	if fake.size != int64(len(upload)) {
		t.Fatalf("ingest size = %d, want %d", fake.size, len(upload))
	}
}

// TestV1BackupUploadDeadlineDoesNotWeakenOtherRoutesTimeout pins acceptance
// criterion 2: only the backup upload route extends its read deadline. The
// scan trigger route, reading its body no faster than the backup upload
// above, must still be aborted by the server's short ReadTimeout.
func TestV1BackupUploadDeadlineDoesNotWeakenOtherRoutesTimeout(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	scanRoot := t.TempDir()
	if err := st.SetLibraryRoots(context.Background(), "library-local", []string{scanRoot}); err != nil {
		t.Fatalf("SetLibraryRoots: %v", err)
	}
	key := mintKey(t, st, "ingest", "", store.ScopeIngest)
	// Insignificant JSON whitespace pads the body to the same size class as
	// the backup-upload test above without changing what it decodes to: an
	// empty Root, which the handler resolves to the persisted scanRoot and
	// enqueues — so if the read deadline were (wrongly) extended here too,
	// this would complete and return 202, exactly the failure this test
	// checks for.
	jsonBody := []byte(`{"libraryID":"library-local"` + strings.Repeat(" ", 4096) + `}`)

	ts := httptest.NewUnstartedServer(srv)
	ts.Config.ReadTimeout = 200 * time.Millisecond
	ts.Start()
	defer ts.Close()

	req, err := http.NewRequest(http.MethodPost, ts.URL+"/v1/scans", &pacingReader{remaining: jsonBody, chunk: 200, delay: 40 * time.Millisecond})
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)

	resp, err := ts.Client().Do(req)
	if err == nil {
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusAccepted {
			t.Fatalf("scan trigger with a body trickled past the %s server ReadTimeout returned 202, want the short timeout to abort a route that does not extend its read deadline", ts.Config.ReadTimeout)
		}
	}
}

func v1PostMultipart(t *testing.T, srv *Server, path, key string, body []byte, contentType string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func backupMultipartBody(t *testing.T, fields map[string]string, filename string, fileBody []byte, contentType string) ([]byte, string) {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for key, value := range fields {
		if err := writer.WriteField(key, value); err != nil {
			t.Fatalf("WriteField: %v", err)
		}
	}
	header := make(textproto.MIMEHeader)
	header.Set("Content-Disposition", `form-data; name="file"; filename="`+filename+`"`)
	header.Set("Content-Type", contentType)
	part, err := writer.CreatePart(header)
	if err != nil {
		t.Fatalf("CreatePart: %v", err)
	}
	if _, err := io.Copy(part, bytes.NewReader(fileBody)); err != nil {
		t.Fatalf("write part: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("multipart close: %v", err)
	}
	return body.Bytes(), writer.FormDataContentType()
}

func hugePNGHeader(t *testing.T, width, height uint32) []byte {
	t.Helper()
	var body bytes.Buffer
	body.Write([]byte("\x89PNG\r\n\x1a\n"))
	writePNGChunk(t, &body, "IHDR", func() []byte {
		data := make([]byte, 13)
		binary.BigEndian.PutUint32(data[0:4], width)
		binary.BigEndian.PutUint32(data[4:8], height)
		data[8] = 8
		data[9] = 2
		return data
	}())
	return body.Bytes()
}

func writePNGChunk(t *testing.T, body *bytes.Buffer, kind string, data []byte) {
	t.Helper()
	if len(kind) != 4 {
		t.Fatalf("png chunk kind %q must be four bytes", kind)
	}
	_ = binary.Write(body, binary.BigEndian, uint32(len(data))) // #nosec G115 -- test fixture payload is a few bytes
	body.WriteString(kind)
	body.Write(data)
	sum := crc32.NewIEEE()
	_, _ = sum.Write([]byte(kind))
	_, _ = sum.Write(data)
	_ = binary.Write(body, binary.BigEndian, sum.Sum32())
}

func sessionControlEvents(t *testing.T, st *store.Store) []store.OutboxEvent {
	t.Helper()
	events, err := st.ReadEventOutbox(context.Background(), 0, 1000)
	if err != nil {
		t.Fatalf("ReadEventOutbox: %v", err)
	}
	out := make([]store.OutboxEvent, 0, len(events))
	for _, event := range events {
		if event.Kind == store.SessionControlKind {
			out = append(out, event)
		}
	}
	return out
}

func sessionControlActivity(t *testing.T, st *store.Store) []store.ActivityEntry {
	t.Helper()
	entries, err := st.ActivityEntries(context.Background(), store.ActivityQuery{Filter: store.LibraryFilter{Revealed: true, AllLibraries: true}})
	if err != nil {
		t.Fatalf("ActivityEntries: %v", err)
	}
	out := make([]store.ActivityEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.Action == store.ActivitySessionControl {
			out = append(out, entry)
		}
	}
	return out
}

// TestOpenAPISpecMatchesRoutes pins that the published OpenAPI spec is valid
// JSON and stays consistent with the registered /v1/ routes: every mounted /v1/
// route (method+path) appears as a spec path operation, and every spec /v1/
// operation declares the credentials its route contract accepts and, when it
// accepts a scoped key, the scope its handler enforces.
func TestOpenAPISpecMatchesRoutes(t *testing.T) {
	t.Parallel()
	specPath := filepath.Join("..", "..", "docs", "api", "openapi.json")
	raw, err := os.ReadFile(specPath) // #nosec G304 -- path is a test temp path built by the test, not external input
	if err != nil {
		t.Fatalf("read spec: %v", err)
	}
	var spec struct {
		OpenAPI string `json:"openapi"`
		Paths   map[string]map[string]struct {
			RequiredScope string         `json:"x-required-scope"`
			Credentials   []V1Credential `json:"x-credentials"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(raw, &spec); err != nil {
		t.Fatalf("spec is not valid JSON: %v", err)
	}
	if spec.OpenAPI == "" {
		t.Fatalf("spec has no openapi version field")
	}

	// Map mounted /v1/ routes to the spec's path syntax: the server's
	// "{libraryID}" segments are already OpenAPI-style, so a route's pattern is
	// its spec path verbatim.
	srv := newTestServer(t)
	mounted := map[string]bool{} // "GET /v1/libraries" -> true
	for _, route := range srv.Routes() {
		if len(route.Pattern) < 4 || route.Pattern[:4] != "/v1/" {
			continue
		}
		mounted[route.Method+" "+route.Pattern] = true
	}
	if len(mounted) == 0 {
		t.Fatal("no /v1/ routes mounted")
	}

	// Every mounted /v1/ route must be documented.
	documented := map[string]bool{}
	for path, ops := range spec.Paths {
		for method := range ops {
			key := upperMethod(method) + " " + path
			documented[key] = true
		}
	}
	for route := range mounted {
		if !documented[route] {
			t.Errorf("mounted /v1/ route %q is not in the OpenAPI spec", route)
		}
	}
	contracts := map[string]V1RouteContract{}
	for _, route := range v1RouteContracts {
		contracts[route.Method+" "+route.Pattern] = route
	}
	// Every documented /v1/ operation must be a mounted route and match its
	// route contract's credentials and scope.
	for path, ops := range spec.Paths {
		for method, op := range ops {
			key := upperMethod(method) + " " + path
			if !mounted[key] {
				t.Errorf("spec documents %q but no such /v1/ route is mounted", key)
			}
			contract, ok := contracts[key]
			if !ok {
				continue
			}
			if !slices.Equal(op.Credentials, contract.Credentials) {
				t.Errorf("spec operation %q x-credentials = %v, route contract accepts %v", key, op.Credentials, contract.Credentials)
			}
			if op.RequiredScope != string(contract.Scope) {
				t.Errorf("spec operation %q x-required-scope = %q, route contract requires %q", key, op.RequiredScope, contract.Scope)
			}
		}
	}
}

// TestV1RouteContractsDeclareCredentials pins the credential rules of the route
// table: every route accepts at least one credential, a route that accepts a
// scoped key or an upload grant (minted from one) names the scope it requires,
// and a device-only route names none.
func TestV1RouteContractsDeclareCredentials(t *testing.T) {
	t.Parallel()
	for _, route := range v1RouteContracts {
		if len(route.Credentials) == 0 {
			t.Errorf("%s accepts no credential", route.OperationID)
		}
		acceptsKey := slices.Contains(route.Credentials, V1CredentialScopedKey) || slices.Contains(route.Credentials, V1CredentialUploadGrant)
		if acceptsKey && route.Scope == "" {
			t.Errorf("%s accepts a scoped key but requires no scope", route.OperationID)
		}
		if !acceptsKey && route.Scope != "" {
			t.Errorf("%s requires scope %q but accepts no scoped key", route.OperationID, route.Scope)
		}
	}
}

func upperMethod(m string) string {
	switch m {
	case "get":
		return http.MethodGet
	case "post":
		return http.MethodPost
	case "put":
		return http.MethodPut
	case "delete":
		return http.MethodDelete
	case "patch":
		return http.MethodPatch
	default:
		return m
	}
}

// TestV1LibraryMediaCarriesYearAndDuration pins CORE-1160: a list item carries
// the year and duration the detail read returns, and omits a value the server
// does not know.
func TestV1LibraryMediaCarriesYearAndDuration(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	dated, err := st.CreateManualMedia(context.Background(), store.ManualMedia{
		LibraryID: "library-local", Title: "Dated Media", Year: 1999,
	})
	if err != nil {
		t.Fatalf("CreateManualMedia: %v", err)
	}
	key := mintKey(t, st, "list-fields", "profile-managed", store.ScopeReadCatalog)

	rec := v1Get(t, srv, "/v1/libraries/library-local/media", key)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var list struct {
		Media []map[string]any `json:"media"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode: %v", err)
	}
	byID := map[string]map[string]any{}
	for _, item := range list.Media {
		byID[item["id"].(string)] = item
	}
	alpha, ok := byID["media-alpha"]
	if !ok {
		t.Fatalf("media-alpha missing from %s", rec.Body.String())
	}
	if alpha["durationSeconds"] != float64(120) {
		t.Fatalf("media-alpha durationSeconds = %v, want 120", alpha["durationSeconds"])
	}
	if _, present := alpha["year"]; present {
		t.Fatalf("media-alpha has no known year, but the item carries %v", alpha["year"])
	}
	if got := byID[string(dated)]["year"]; got != float64(1999) {
		t.Fatalf("dated media year = %v, want 1999 in %s", got, rec.Body.String())
	}

	// The list and the detail read agree field for field.
	for id, item := range byID {
		detail := v1Get(t, srv, "/v1/media/"+id, key)
		if detail.Code != http.StatusOK {
			t.Fatalf("detail %s status = %d", id, detail.Code)
		}
		var want map[string]any
		if err := json.Unmarshal(detail.Body.Bytes(), &want); err != nil {
			t.Fatalf("decode detail: %v", err)
		}
		for _, field := range []string{"year", "durationSeconds"} {
			if item[field] != want[field] {
				t.Fatalf("%s %s: list = %v, detail = %v", id, field, item[field], want[field])
			}
		}
	}
}

// TestV1PlaybackControlAnchorSetListsOnlyVisibleMedia: a session holding tokens
// for an open and a restricted Media publishes only the one the unrevealed key
// can see as the receiver's anchor set, so a receiver playing the hidden one
// refuses the command and its id never travels.
func TestV1PlaybackControlAnchorSetListsOnlyVisibleMedia(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	ctx := context.Background()
	future := time.Now().UTC().Add(time.Hour)
	for _, token := range []struct {
		media      store.MediaID
		restricted bool
	}{{"media-alpha", false}, {"media-archive", true}} {
		if err := st.RecordStreamToken(ctx, "session-default", "profile-default", "device-tv", "media-direct", token.media, token.restricted, future); err != nil {
			t.Fatalf("RecordStreamToken(%s): %v", token.media, err)
		}
	}
	key := mintKey(t, st, "control", "profile-default", store.ScopePlaybackControl)

	rec := v1Post(t, srv, "/v1/playback-control", key, `{"sessionID":"session-default","command":"pause"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST /v1/playback-control = %d, want 202: %s", rec.Code, rec.Body.String())
	}
	events := sessionControlEvents(t, st)
	if len(events) != 1 {
		t.Fatalf("session-control events = %d, want 1", len(events))
	}
	var payload store.SessionControlPayload
	if err := json.Unmarshal(events[0].Payload, &payload); err != nil {
		t.Fatalf("decode event payload: %v", err)
	}
	if payload.MediaID != "media-alpha" || len(payload.PlayingMediaIDs) != 1 || payload.PlayingMediaIDs[0] != "media-alpha" {
		t.Fatalf("payload media/playing = %q/%v, want media-alpha/[media-alpha]", payload.MediaID, payload.PlayingMediaIDs)
	}
}

// TestV1SessionsExcludeIdlePlaybacksButControlReachesThem covers CORE-2346:
// /v1/sessions applies the same 2-minute activity window as Console
// liveSessions, while /v1/playback-control still reaches a paused playback
// through GrantedSessions.
func TestV1SessionsExcludeIdlePlaybacksButControlReachesThem(t *testing.T) {
	t.Parallel()
	dataDir := storetest.MigratedDataDir(t)
	srv, st := newTestServerWithStoreAt(t, dataDir)
	ctx := context.Background()
	future := time.Now().UTC().Add(time.Hour)
	if err := st.RecordStreamToken(ctx, "session-default", "profile-default", "device-tv", "media-direct", "media-alpha", false, future); err != nil {
		t.Fatalf("RecordStreamToken: %v", err)
	}
	readKey := mintKey(t, st, "read-idle", "profile-default", store.ScopeReadSessions)
	controlKey := mintKey(t, st, "control-idle", "profile-default", store.ScopePlaybackControl)

	rec := v1Get(t, srv, "/v1/sessions", readKey)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/sessions = %d: %s", rec.Code, rec.Body.String())
	}
	var listed v1SessionsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil {
		t.Fatalf("decode /v1/sessions: %v", err)
	}
	if len(listed.Sessions) != 1 {
		t.Fatalf("active /v1/sessions = %#v, want 1", listed.Sessions)
	}

	storetest.BackdateStreamTokenActivity(t, dataDir, "session-default", time.Now().Add(-store.LiveSessionActivityWindow-time.Minute))

	rec = v1Get(t, srv, "/v1/sessions", readKey)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/sessions (idle) = %d: %s", rec.Code, rec.Body.String())
	}
	listed.Sessions = nil
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil {
		t.Fatalf("decode /v1/sessions (idle): %v", err)
	}
	if len(listed.Sessions) != 0 {
		t.Fatalf("idle /v1/sessions = %#v, want none", listed.Sessions)
	}

	rec = v1Post(t, srv, "/v1/playback-control", controlKey, `{"sessionID":"session-default","command":"pause"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST /v1/playback-control (idle) = %d, want 202: %s", rec.Code, rec.Body.String())
	}
}

func TestV1SessionsRevealSuppressesRestrictedMedia(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	ctx := context.Background()
	future := time.Now().UTC().Add(time.Hour)
	if err := st.RecordStreamToken(ctx, "session-default", "profile-default", "device-tv", "media-direct", "media-archive", true, future); err != nil {
		t.Fatalf("RecordStreamToken: %v", err)
	}
	boundKey := mintKey(t, st, "bound-sessions-reveal", "profile-default", store.ScopeReadSessions)

	rec := v1Get(t, srv, "/v1/sessions", boundKey)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/sessions = %d: %s", rec.Code, rec.Body.String())
	}
	var listed v1SessionsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil {
		t.Fatalf("decode /v1/sessions: %v", err)
	}
	if len(listed.Sessions) != 1 || listed.Sessions[0].SessionID != "session-default" {
		t.Fatalf("/v1/sessions = %#v, want session-default", listed.Sessions)
	}
	s := listed.Sessions[0]
	if s.MediaID != "" || s.Title != "" || s.LibraryID != "" {
		t.Fatalf("unrevealed /v1/sessions leaked restricted media identity: %q/%q/%q", s.MediaID, s.Title, s.LibraryID)
	}
}

const testBackupUploadID = "0123456789abcdef0123456789abcdef"

// fakeBackupUploadV1Store serves the resumable backup-upload routes from a
// canned session so the HTTP surface (auth, range parsing, status and header
// mapping) is pinned independently of the store's session engine.
type fakeBackupUploadV1Store struct {
	*store.Store
	session   store.BackupUploadSession
	errs      map[string]error
	calls     []string
	create    store.BackupUploadCreate
	chunk     store.BackupUploadChunk
	chunkBody []byte
	fin       store.BackupUploadFinalize
}

func newFakeBackupUploadStore(st *store.Store) *fakeBackupUploadV1Store {
	return &fakeBackupUploadV1Store{Store: st, errs: map[string]error{}, session: store.BackupUploadSession{
		ID: testBackupUploadID, LibraryID: "library-local", ProfileID: "profile-default",
		SHA256: strings.Repeat("a", 64), SizeBytes: 20, ContentType: "video/mp4", CommittedBytes: 5,
		ExpiresAt: time.Unix(1_900_000_000, 0).UTC(),
	}}
}

func (f *fakeBackupUploadV1Store) result(name string) (store.BackupUploadSession, error) {
	f.calls = append(f.calls, name)
	return f.session, f.errs[name]
}

func (f *fakeBackupUploadV1Store) CreateBackupUpload(_ context.Context, req store.BackupUploadCreate, _ time.Time) (store.BackupUploadSession, error) {
	f.create = req
	return f.result("create")
}

func (f *fakeBackupUploadV1Store) BackupUpload(_ context.Context, _ store.LibraryID, _ store.ProfileID, _ string, _ time.Time) (store.BackupUploadSession, error) {
	return f.result("get")
}

func (f *fakeBackupUploadV1Store) AppendBackupUploadChunk(_ context.Context, _ store.LibraryID, _ store.ProfileID, _ string, chunk store.BackupUploadChunk, _ time.Time) (store.BackupUploadSession, error) {
	f.chunk = chunk
	body, err := io.ReadAll(chunk.Body)
	if err != nil {
		f.calls = append(f.calls, "put")
		return f.session, err
	}
	f.chunkBody = body
	return f.result("put")
}

func (f *fakeBackupUploadV1Store) FinalizeBackupUpload(_ context.Context, _ store.LibraryID, _ store.ProfileID, _ string, fin store.BackupUploadFinalize, _ time.Time) (store.BackupUploadSession, error) {
	f.fin = fin
	return f.result("finalize")
}

func (f *fakeBackupUploadV1Store) CancelBackupUpload(_ context.Context, _ store.LibraryID, _ store.ProfileID, _ string) error {
	_, err := f.result("cancel")
	return err
}

func backupUploadServer(t *testing.T) (*Server, *fakeBackupUploadV1Store, string) {
	t.Helper()
	srv, st := newTestServerWithStore(t)
	srv.SetBackupIngestEncryptor(noopBackupEncryptor{})
	fake := newFakeBackupUploadStore(st)
	srv.SetV1Store(fake)
	return srv, fake, mintKey(t, st, "backup-profile", "profile-default", store.ScopeBackup)
}

func backupUploadRequest(t *testing.T, srv *Server, method, path, key string, body []byte, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := newJSONRequest(method, path, bytes.NewReader(body))
	if method == http.MethodPut {
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

// backupUploadGrant mints an upload grant through getBackupUpload, as a client
// does before its first chunk, and clears the fake's call log (CORE-4186).
func backupUploadGrant(t *testing.T, srv *Server, fake *fakeBackupUploadV1Store, key string) string {
	t.Helper()
	rec := backupUploadRequest(t, srv, http.MethodGet, backupUploadPath, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("mint upload grant = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var got v1BackupUploadResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.UploadGrant == nil || got.UploadGrant.Token == "" {
		t.Fatalf("getBackupUpload minted no upload grant: %s", rec.Body.String())
	}
	fake.calls = nil
	return got.UploadGrant.Token
}

// withUploadGrant returns headers plus the upload grant header.
func withUploadGrant(grant string, headers map[string]string) map[string]string {
	out := map[string]string{backupUploadGrantHeader: grant}
	for name, value := range headers {
		out[name] = value
	}
	return out
}

// The backup upload paths expand the route patterns, so the conformance
// route-coverage scan sees these behavior tests against each pattern.
var (
	backupUploadPathFor      = strings.NewReplacer("{libraryID}", "library-local", "{uploadID}", testBackupUploadID)
	backupUploadsPath        = backupUploadPathFor.Replace("/v1/backups/{libraryID}/uploads")
	backupUploadPath         = backupUploadPathFor.Replace("/v1/backups/{libraryID}/uploads/{uploadID}")
	backupUploadFinalizePath = backupUploadPathFor.Replace("/v1/backups/{libraryID}/uploads/{uploadID}/finalize")
)

func TestV1BackupUploadRequiresProfileBoundBackupScope(t *testing.T) {
	t.Parallel()
	srv, fake, profileKey := backupUploadServer(t)
	body := []byte(`{"sha256":"` + strings.Repeat("a", 64) + `","size":20,"contentType":"video/mp4"}`)

	catalogKey := mintKey(t, fake.Store, "catalog", "profile-default", store.ScopeReadCatalog)
	adminBackupKey := mintKey(t, fake.Store, "backup-admin", "", store.ScopeBackup)
	for name, key := range map[string]string{"catalog key": catalogKey, "admin backup key": adminBackupKey} {
		if rec := backupUploadRequest(t, srv, http.MethodPost, backupUploadsPath, key, body, nil); rec.Code != http.StatusForbidden {
			t.Fatalf("%s create = %d, want 403: %s", name, rec.Code, rec.Body.String())
		}
		if rec := backupUploadRequest(t, srv, http.MethodGet, backupUploadPath, key, nil, nil); rec.Code != http.StatusForbidden {
			t.Fatalf("%s get = %d, want 403: %s", name, rec.Code, rec.Body.String())
		}
	}
	if rec := backupUploadRequest(t, srv, http.MethodPost, backupUploadsPath, "", body, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous create = %d, want 401", rec.Code)
	}
	if len(fake.calls) != 0 {
		t.Fatalf("store called for refused credentials: %v", fake.calls)
	}

	managedKey := mintKey(t, fake.Store, "backup-managed", "profile-managed", store.ScopeBackup)
	if rec := backupUploadRequest(t, srv, http.MethodPost, "/v1/backups/library-archive/uploads", managedKey, body, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("out-of-scope library create = %d, want 404: %s", rec.Code, rec.Body.String())
	}

	fake.session.Created = true
	rec := backupUploadRequest(t, srv, http.MethodPost, backupUploadsPath, profileKey, body, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("profile key create = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	if fake.create.ProfileID != "profile-default" || fake.create.LibraryID != "library-local" || fake.create.SizeBytes != 20 || fake.create.ContentType != "video/mp4" {
		t.Fatalf("create request = %+v", fake.create)
	}
}

func TestV1BackupUploadCreateResumeAndStatusHeaders(t *testing.T) {
	t.Parallel()
	srv, _, key := backupUploadServer(t)
	body := []byte(`{"sha256":"` + strings.Repeat("a", 64) + `","size":20,"contentType":"video/mp4"}`)

	rec := backupUploadRequest(t, srv, http.MethodPost, backupUploadsPath, key, body, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("resumed create = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var got v1BackupUploadResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.UploadID != testBackupUploadID || got.Offset != 5 || got.Size != 20 || got.Complete || got.MaxChunkBytes != store.BackupUploadMaxChunk {
		t.Fatalf("create body = %+v", got)
	}

	// HEAD resumes from the headers alone; net/http drops its body on the wire.
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		rec := backupUploadRequest(t, srv, method, backupUploadPath, key, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d, want 200: %s", method, rec.Code, rec.Body.String())
		}
		if rec.Header().Get("Upload-Offset") != "5" || rec.Header().Get("Upload-Length") != "20" || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s headers = %v", method, rec.Header())
		}
	}

	srv.SetBackupIngestEncryptor(nil)
	if rec := backupUploadRequest(t, srv, http.MethodPost, backupUploadsPath, key, body, nil); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("create without encryptor = %d, want 503", rec.Code)
	}
}

func TestV1BackupUploadChunkRangeParsing(t *testing.T) {
	t.Parallel()
	sha := strings.Repeat("b", 64)
	tests := []struct {
		name          string
		headers       map[string]string
		body          string
		unknownLength bool
		want          int
		wantChunk     store.BackupUploadChunk
	}{
		{name: "content range with total", headers: map[string]string{"Content-Range": "bytes 5-9/20", "Upload-Chunk-SHA256": sha}, body: "hello", want: http.StatusOK, wantChunk: store.BackupUploadChunk{Offset: 5, Length: 5, Total: 20, SHA256: sha}},
		{name: "content range unknown total", headers: map[string]string{"Content-Range": "bytes 0-4/*", "Upload-Chunk-SHA256": sha}, body: "hello", want: http.StatusOK, wantChunk: store.BackupUploadChunk{Offset: 0, Length: 5, SHA256: sha}},
		{name: "upload offset", headers: map[string]string{"Upload-Offset": "3", "Upload-Chunk-SHA256": sha}, body: "abcd", want: http.StatusOK, wantChunk: store.BackupUploadChunk{Offset: 3, Length: 4, SHA256: sha}},
		{name: "missing chunk sha", headers: map[string]string{"Upload-Offset": "0"}, body: "abcd", want: http.StatusBadRequest},
		{name: "inverted range", headers: map[string]string{"Content-Range": "bytes 9-5/20", "Upload-Chunk-SHA256": sha}, body: "hello", want: http.StatusBadRequest},
		{name: "total inside range", headers: map[string]string{"Content-Range": "bytes 0-4/4", "Upload-Chunk-SHA256": sha}, body: "hello", want: http.StatusBadRequest},
		{name: "length disagrees with range", headers: map[string]string{"Content-Range": "bytes 0-9/20", "Upload-Chunk-SHA256": sha}, body: "hello", want: http.StatusBadRequest},
		{name: "no position", headers: map[string]string{"Upload-Chunk-SHA256": sha}, body: "hello", want: http.StatusBadRequest},
		{name: "negative offset", headers: map[string]string{"Upload-Offset": "-1", "Upload-Chunk-SHA256": sha}, body: "hello", want: http.StatusBadRequest},
		{name: "offset without length", headers: map[string]string{"Upload-Offset": "0", "Upload-Chunk-SHA256": sha}, body: "hello", unknownLength: true, want: http.StatusLengthRequired},
		{name: "oversized chunk", headers: map[string]string{"Content-Range": "bytes 0-67108864/*", "Upload-Chunk-SHA256": sha}, body: "hello", unknownLength: true, want: http.StatusRequestEntityTooLarge},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, fake, key := backupUploadServer(t)
			grant := backupUploadGrant(t, srv, fake, key)
			req := newJSONRequest(http.MethodPut, backupUploadPath, strings.NewReader(tt.body))
			req.Header.Set("Content-Type", "application/octet-stream")
			req.Header.Set(backupUploadGrantHeader, grant)
			for name, value := range tt.headers {
				req.Header.Set(name, value)
			}
			if tt.unknownLength {
				req.ContentLength = -1
			}
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			if rec.Code != tt.want {
				t.Fatalf("PUT = %d, want %d: %s", rec.Code, tt.want, rec.Body.String())
			}
			if tt.want != http.StatusOK {
				if len(fake.calls) != 0 {
					t.Fatalf("store called for refused chunk: %v", fake.calls)
				}
				return
			}
			got := fake.chunk
			got.Body = nil
			if got.Encryptor == nil {
				t.Fatal("chunk reached the store without the backup encryptor")
			}
			got.Encryptor = nil
			if got != tt.wantChunk {
				t.Fatalf("chunk = %+v, want %+v", got, tt.wantChunk)
			}
			if string(fake.chunkBody) != tt.body {
				t.Fatalf("chunk body = %q, want %q", fake.chunkBody, tt.body)
			}
			if rec.Header().Get("Upload-Offset") != "5" {
				t.Fatalf("Upload-Offset = %q, want committed 5", rec.Header().Get("Upload-Offset"))
			}
		})
	}
}

func TestV1BackupUploadErrorMapping(t *testing.T) {
	t.Parallel()
	sha := strings.Repeat("c", 64)
	finalizeBody := []byte(`{"fileName":"clip.mp4"}`)
	tests := []struct {
		name       string
		op         string
		err        error
		want       int
		wantOffset bool
	}{
		{name: "unknown session", op: "get", err: store.ErrBackupUploadNotFound, want: http.StatusNotFound},
		{name: "offset conflict", op: "put", err: store.ErrBackupUploadOffsetConflict, want: http.StatusConflict, wantOffset: true},
		{name: "chunk checksum", op: "put", err: store.ErrBackupUploadChecksumMismatch, want: http.StatusBadRequest, wantOffset: true},
		{name: "chunk past size", op: "put", err: store.ErrBackupUploadTooLarge, want: http.StatusRequestEntityTooLarge},
		{name: "incomplete finalize", op: "finalize", err: store.ErrBackupUploadIncomplete, want: http.StatusConflict, wantOffset: true},
		{name: "digest mismatch", op: "finalize", err: store.ErrBackupUploadDigestMismatch, want: http.StatusUnprocessableEntity},
		{name: "hostile image", op: "finalize", err: store.ValidationError("image decode rejected upload"), want: http.StatusBadRequest},
		{name: "too many sessions", op: "create", err: store.ErrBackupUploadTooMany, want: http.StatusTooManyRequests},
		{name: "paused", op: "create", err: store.ErrBackupIngestPaused, want: http.StatusLocked},
		{name: "quota", op: "create", err: store.ErrBackupIngestQuotaExceeded, want: http.StatusInsufficientStorage},
		{name: "headroom", op: "finalize", err: store.ErrBackupIngestHeadroom, want: http.StatusInsufficientStorage},
		{name: "sealed chunk", op: "put", err: store.ErrBackupKeyUnavailable, want: http.StatusLocked},
		{name: "sealed finalize", op: "finalize", err: store.ErrBackupKeyUnavailable, want: http.StatusLocked},
		{name: "cancel unknown", op: "cancel", err: store.ErrBackupUploadNotFound, want: http.StatusNotFound},
		{name: "internal", op: "create", err: errors.New("disk on fire /secret/path"), want: http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, fake, key := backupUploadServer(t)
			grant := backupUploadGrant(t, srv, fake, key)
			fake.errs[tt.op] = tt.err
			var rec *httptest.ResponseRecorder
			switch tt.op {
			case "get":
				rec = backupUploadRequest(t, srv, http.MethodGet, backupUploadPath, key, nil, nil)
			case "put":
				rec = backupUploadRequest(t, srv, http.MethodPut, backupUploadPath, "", []byte("hello"), withUploadGrant(grant, map[string]string{"Upload-Offset": "9", "Upload-Chunk-SHA256": sha}))
			case "finalize":
				rec = backupUploadRequest(t, srv, http.MethodPost, backupUploadFinalizePath, "", finalizeBody, withUploadGrant(grant, nil))
			case "create":
				rec = backupUploadRequest(t, srv, http.MethodPost, backupUploadsPath, key, []byte(`{"sha256":"`+sha+`","size":20,"contentType":"video/mp4"}`), nil)
			case "cancel":
				rec = backupUploadRequest(t, srv, http.MethodDelete, backupUploadPath, key, nil, nil)
			}
			if rec.Code != tt.want {
				t.Fatalf("%s = %d, want %d: %s", tt.op, rec.Code, tt.want, rec.Body.String())
			}
			if got := rec.Header().Get("Upload-Offset"); tt.wantOffset && got != "5" {
				t.Fatalf("Upload-Offset = %q, want committed 5", got)
			}
			if strings.Contains(rec.Body.String(), "/secret/path") {
				t.Fatalf("internal error leaked its cause: %s", rec.Body.String())
			}
		})
	}
}

func TestV1BackupUploadFinalizeGatesImagesAndCancelIsNoContent(t *testing.T) {
	t.Parallel()
	srv, fake, key := backupUploadServer(t)
	fake.session.ContentType = "image/jpeg"
	rec := backupUploadRequest(t, srv, http.MethodPost, backupUploadFinalizePath, "", []byte(`{"fileName":"IMG_0001.jpg"}`), withUploadGrant(backupUploadGrant(t, srv, fake, key), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("finalize = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if fake.fin.Inspect == nil || fake.fin.Class != store.MediaClassImage || fake.fin.Title != "IMG_0001.jpg" || fake.fin.Encryptor == nil {
		t.Fatalf("image finalize = %+v", fake.fin)
	}
	var validation store.ValidationError
	if err := fake.fin.Inspect(strings.NewReader("not an image")); !errors.As(err, &validation) {
		t.Fatalf("Inspect(garbage) = %v, want ValidationError", err)
	}

	fake.session.ContentType = "video/mp4"
	if rec := backupUploadRequest(t, srv, http.MethodPost, backupUploadFinalizePath, "", []byte(`{"fileName":"clip.mp4"}`), withUploadGrant(backupUploadGrant(t, srv, fake, key), nil)); rec.Code != http.StatusOK {
		t.Fatalf("video finalize = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if fake.fin.Inspect != nil {
		t.Fatal("video finalize ran the image gate")
	}

	if rec := backupUploadRequest(t, srv, http.MethodDelete, backupUploadPath, key, nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("cancel = %d, want 204: %s", rec.Code, rec.Body.String())
	}
}

// TestV1BackupUploadCreateRejectsImagesTheGateCannotDecode refuses an image
// type finalize's gate would reject only after every byte was uploaded.
func TestV1BackupUploadCreateRejectsImagesTheGateCannotDecode(t *testing.T) {
	t.Parallel()
	srv, fake, key := backupUploadServer(t)
	for contentType, want := range map[string]int{
		"image/heic":               http.StatusOK,
		"image/webp":               http.StatusBadRequest,
		"image/svg+xml":            http.StatusBadRequest,
		"IMAGE/HEIF; q=1":          http.StatusOK,
		"image/x-adobe-dng":        http.StatusOK,
		"image/x-canon-cr3":        http.StatusOK,
		"image/jpeg":               http.StatusOK,
		"image/png; charset=x":     http.StatusOK,
		"image/gif":                http.StatusOK,
		"video/quicktime":          http.StatusOK,
		"application/octet-stream": http.StatusOK,
	} {
		fake.create = store.BackupUploadCreate{}
		body := []byte(`{"sha256":"` + strings.Repeat("a", 64) + `","size":20,"contentType":"` + contentType + `"}`)
		rec := backupUploadRequest(t, srv, http.MethodPost, backupUploadsPath, key, body, nil)
		if rec.Code != want {
			t.Fatalf("%q create = %d, want %d: %s", contentType, rec.Code, want, rec.Body.String())
		}
		if reached := fake.create.ContentType != ""; reached != (want == http.StatusOK) {
			t.Fatalf("%q reached the store = %v", contentType, reached)
		}
	}
}
