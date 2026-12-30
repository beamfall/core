package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/searchquery"
	"github.com/beamfall/core/internal/store"
)

type fakeMediaUploadPlanner struct {
	root      string
	committed []string
}

func (f *fakeMediaUploadPlanner) PlanMediaUploads(_ context.Context, _ store.LibraryFilter, _ store.LibraryID, targetFolder, mode string, items []MediaUploadPlanInput) ([]MediaUploadPlan, error) {
	base := f.root
	if targetFolder != "" {
		base = targetFolder
	}
	out := make([]MediaUploadPlan, 0, len(items))
	for _, item := range items {
		out = append(out, MediaUploadPlan{
			ClientID:      item.ClientID,
			FileName:      item.FileName,
			RelativeDir:   item.RelativeDir,
			Destination:   filepath.Join(base, "Proposed"),
			PlacementKind: "folder",
		})
	}
	return out, nil
}

func (f *fakeMediaUploadPlanner) ProposeMediaUploads(_ context.Context, _ store.LibraryFilter, _ store.LibraryID, uploads []store.MediaUpload) ([]MediaUploadProposal, error) {
	out := make([]MediaUploadProposal, 0, len(uploads))
	for _, u := range uploads {
		out = append(out, MediaUploadProposal{UploadID: u.ID, FileName: u.FileName, Destination: filepath.Join(f.root, "Proposed")})
	}
	return out, nil
}

func (f *fakeMediaUploadPlanner) SearchMediaUploadTargets(context.Context, store.LibraryFilter, store.LibraryID, string) ([]MediaUploadTarget, error) {
	return nil, nil
}

func (f *fakeMediaUploadPlanner) MediaUploadCommitted(_ context.Context, _ store.LibraryID, root string) error {
	f.committed = append(f.committed, root)
	return nil
}

func mediaUploadRequest(t *testing.T, method, path string, body []byte, offset int64) *http.Request {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	if method == http.MethodPut {
		req.Header.Set(MediaUploadOffsetHeader, strconv.FormatInt(offset, 10))
		req.Header.Set("Content-Type", "application/octet-stream")
	} else {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set(auth.CSRFHeader, "1")
	return req
}

func serveMediaUpload(t *testing.T, srv *Server, req *http.Request, want int, out any) {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != want {
		t.Fatalf("%s %s = %d, want %d: %s", req.Method, req.URL.Path, rec.Code, want, rec.Body.String())
	}
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			t.Fatalf("decode %s: %v", rec.Body.String(), err)
		}
	}
}

func TestMediaUploadRoutesStageProposeAndCommit(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	root := t.TempDir()
	if err := st.SetLibraryRoots(context.Background(), "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	canonical, _ := filepath.EvalSymlinks(root)
	planner := &fakeMediaUploadPlanner{root: canonical}
	srv.mediaUploadPlanner = planner
	data := []byte("media-bytes")

	create, _ := json.Marshal(map[string]any{"libraryID": "library-local", "fileName": "clip.mkv", "size": len(data)})
	var status mediaUploadStatus
	req := mediaUploadRequest(t, http.MethodPost, "/api/media/uploads", create, 0)
	authorizeManager(req)
	serveMediaUpload(t, srv, req, http.StatusOK, &status)
	if status.UploadID == "" || status.Offset != 0 || status.ChunkSize != MediaUploadChunkBytes {
		t.Fatalf("create = %+v", status)
	}
	chunk := "/api/media/uploads/" + status.UploadID

	req = mediaUploadRequest(t, http.MethodPut, chunk, data[:4], 0)
	authorizeManager(req)
	serveMediaUpload(t, srv, req, http.StatusOK, &status)
	req = mediaUploadRequest(t, http.MethodPut, chunk, data[4:], 0)
	authorizeManager(req)
	serveMediaUpload(t, srv, req, http.StatusConflict, &status)
	if status.Offset != 4 {
		t.Fatalf("conflict offset = %d, want 4", status.Offset)
	}
	req = mediaUploadRequest(t, http.MethodPut, chunk, data[4:], 4)
	authorizeManager(req)
	serveMediaUpload(t, srv, req, http.StatusOK, &status)

	var proposals struct{ Proposals []MediaUploadProposal }
	body, _ := json.Marshal(map[string]any{"libraryID": "library-local", "uploadIDs": []string{status.UploadID}})
	req = mediaUploadRequest(t, http.MethodPost, "/api/media/uploads/proposals", body, 0)
	authorizeManager(req)
	serveMediaUpload(t, srv, req, http.StatusOK, &proposals)
	if len(proposals.Proposals) != 1 || proposals.Proposals[0].UploadID != status.UploadID {
		t.Fatalf("proposals = %+v", proposals)
	}

	body, _ = json.Marshal(map[string]any{"libraryID": "library-local", "query": "clip"})
	req = mediaUploadRequest(t, http.MethodPost, "/api/media/uploads/targets", body, 0)
	authorizeManager(req)
	serveMediaUpload(t, srv, req, http.StatusOK, nil)

	body, _ = json.Marshal(map[string]any{"libraryID": "library-local", "query": strings.Repeat("x", searchquery.MaxRunes+1)})
	req = mediaUploadRequest(t, http.MethodPost, "/api/media/uploads/targets", body, 0)
	authorizeManager(req)
	serveMediaUpload(t, srv, req, http.StatusBadRequest, nil)

	body, _ = json.Marshal(map[string]any{"libraryID": "library-local", "query": strings.Repeat(" ", searchquery.MaxRunes+1)})
	req = mediaUploadRequest(t, http.MethodPost, "/api/media/uploads/targets", body, 0)
	authorizeManager(req)
	serveMediaUpload(t, srv, req, http.StatusBadRequest, nil)

	var commit struct{ Results []mediaUploadCommitResult }
	body, _ = json.Marshal(map[string]any{"items": []map[string]string{
		{"uploadID": status.UploadID, "destination": proposals.Proposals[0].Destination},
		{"uploadID": "00000000000000000000000000000000", "destination": canonical},
	}})
	req = mediaUploadRequest(t, http.MethodPost, "/api/media/uploads/commit", body, 0)
	authorizeManager(req)
	serveMediaUpload(t, srv, req, http.StatusOK, &commit)
	if len(commit.Results) != 2 || commit.Results[0].Error != "" || commit.Results[1].Error == "" {
		t.Fatalf("commit = %+v", commit)
	}
	placed := filepath.Join(canonical, "Proposed", "clip.mkv")
	if commit.Results[0].Path != placed {
		t.Fatalf("placed at %q, want %q", commit.Results[0].Path, placed)
	}
	if got, err := os.ReadFile(placed); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("placed bytes = %q, %v", got, err)
	}
	if len(planner.committed) != 1 || planner.committed[0] != canonical {
		t.Fatalf("scan roots = %v", planner.committed)
	}
	activity, err := st.ActivityEntries(context.Background(), store.ActivityQuery{Filter: store.LibraryFilter{AllLibraries: true}, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, entry := range activity {
		if entry.Action == store.ActivityManagedFileCreate && entry.TargetID == placed {
			found = true
		}
	}
	if !found {
		t.Fatalf("no managed_file.create activity for %s", placed)
	}
}

func TestMediaUploadRoutesRequireAdminSession(t *testing.T) {
	t.Parallel()
	srv, _ := newTestServerWithStore(t)
	create, _ := json.Marshal(map[string]any{"libraryID": "library-local", "fileName": "clip.mkv", "size": 1})

	req := mediaUploadRequest(t, http.MethodPost, "/api/media/uploads", create, 0)
	authorizeViewer(req)
	serveMediaUpload(t, srv, req, http.StatusForbidden, nil)

	req = mediaUploadRequest(t, http.MethodPost, "/api/media/uploads", create, 0)
	req.Header.Del(auth.CSRFHeader)
	authorizeManager(req)
	serveMediaUpload(t, srv, req, http.StatusForbidden, nil)
}

func TestMediaUploadChunkOutlivesServerReadTimeout(t *testing.T) {
	// Not parallel: it has a short network deadline.
	srv, st := newTestServerWithStore(t)
	if err := st.SetLibraryRoots(context.Background(), "library-local", []string{t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte("x"), 1200)
	create, _ := json.Marshal(map[string]any{"libraryID": "library-local", "fileName": "clip.mkv", "size": len(data)})
	var status mediaUploadStatus
	req := mediaUploadRequest(t, http.MethodPost, "/api/media/uploads", create, 0)
	authorizeManager(req)
	serveMediaUpload(t, srv, req, http.StatusOK, &status)

	ts := httptest.NewUnstartedServer(srv)
	ts.Config.ReadTimeout = 200 * time.Millisecond
	ts.Start()
	defer ts.Close()

	body := &pacingReader{remaining: data, chunk: 100, delay: 40 * time.Millisecond}
	req, err := http.NewRequest(http.MethodPut, ts.URL+"/api/media/uploads/"+status.UploadID, body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(MediaUploadOffsetHeader, "0")
	req.Header.Set(auth.CSRFHeader, "1")
	authorizeManager(req)
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("slow chunk = %d: %s", resp.StatusCode, body)
	}
	if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
		t.Fatal(err)
	}
	if status.Offset != int64(len(data)) {
		t.Fatalf("offset = %d, want %d", status.Offset, len(data))
	}
}

func TestMediaUploadPlanRoute(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	root := t.TempDir()
	if err := st.SetLibraryRoots(context.Background(), "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	canonical, _ := filepath.EvalSymlinks(root)
	srv.mediaUploadPlanner = &fakeMediaUploadPlanner{root: canonical}

	body, _ := json.Marshal(map[string]any{
		"libraryID":    "library-local",
		"targetFolder": canonical,
		"mode":         "auto",
		"items": []map[string]any{
			{"clientID": "c1", "fileName": "Blade Runner (1982).mkv", "relativeDir": "Movies"},
		},
	})

	req := mediaUploadRequest(t, http.MethodPost, "/api/media/uploads/plan", body, 0)
	authorizeViewer(req)
	serveMediaUpload(t, srv, req, http.StatusForbidden, nil)

	req = mediaUploadRequest(t, http.MethodPost, "/api/media/uploads/plan", body, 0)
	authorizeManager(req)
	var res struct {
		Plans []MediaUploadPlan `json:"plans"`
	}
	serveMediaUpload(t, srv, req, http.StatusOK, &res)
	if len(res.Plans) != 1 || res.Plans[0].ClientID != "c1" || res.Plans[0].Destination == "" {
		t.Fatalf("plans = %#v, want 1 non-empty plan", res.Plans)
	}
}

func TestFolderArtworkUploadAndServeRoutes(t *testing.T) {
	t.Parallel()
	srv, st := newArtworkUploadTestServer(t)
	root := t.TempDir()
	sub := filepath.Join(root, "Sci-Fi")
	if err := os.MkdirAll(sub, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(context.Background(), "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}

	png := pngArtwork(t, 24, 24)
	body, ct := backupMultipartBody(
		t,
		map[string]string{"libraryID": "library-local", "folderPath": sub},
		"cover.png",
		png,
		"image/png",
	)
	req := httptest.NewRequest(http.MethodPost, "/api/media/folder-artwork/upload", bytes.NewReader(body))
	req.Header.Set("Content-Type", ct)
	req.Header.Set(auth.CSRFHeader, "1")
	authorizeManager(req)

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("folder artwork upload status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Uploaded bool   `json:"uploaded"`
		CoverURL string `json:"coverURL"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.Uploaded || !strings.HasPrefix(out.CoverURL, "/api/media/folder-artwork/") {
		t.Fatalf("unexpected upload response: %#v", out)
	}

	getReq := httptest.NewRequest(http.MethodGet, out.CoverURL, nil)
	authorizeManager(getReq)
	getRec := httptest.NewRecorder()
	srv.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200: %s", out.CoverURL, getRec.Code, getRec.Body.String())
	}
	if !bytes.Equal(getRec.Body.Bytes(), png) {
		t.Fatalf("served cover bytes mismatch: got %d bytes, want %d", getRec.Body.Len(), len(png))
	}
}
