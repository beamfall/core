package server

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
)

type mintedUploadGrant struct {
	Grant mediaUploadGrantView `json:"grant"`
	Token string               `json:"token"`
}

// grantUploadRequest is a manager-device request that presents an upload grant.
func grantUploadRequest(t *testing.T, method, path string, body []byte, offset int64, token string) *http.Request {
	t.Helper()
	req := mediaUploadRequest(t, method, path, body, offset)
	authorizeManager(req)
	req.Header.Set(MediaUploadGrantHeader, token)
	return req
}

func mintUploadGrantOverHTTP(t *testing.T, srv *Server, libraryID, prefix string) mintedUploadGrant {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"libraryID": libraryID, "pathPrefix": prefix})
	req := mediaUploadRequest(t, http.MethodPost, "/api/media/upload-grants", body, 0)
	authorizeManager(req)
	var minted mintedUploadGrant
	serveMediaUpload(t, srv, req, http.StatusCreated, &minted)
	if minted.Token == "" || minted.Grant.ID == "" || !minted.Grant.Active {
		t.Fatalf("minted = %+v", minted)
	}
	return minted
}

// stageGrantedUpload creates and fills an upload session under a grant.
func stageGrantedUpload(t *testing.T, srv *Server, token, name string, data []byte) string {
	t.Helper()
	create, _ := json.Marshal(map[string]any{"fileName": name, "size": len(data)})
	var status mediaUploadStatus
	serveMediaUpload(t, srv, grantUploadRequest(t, http.MethodPost, "/api/media/uploads", create, 0, token), http.StatusOK, &status)
	serveMediaUpload(t, srv, grantUploadRequest(t, http.MethodPut, "/api/media/uploads/"+status.UploadID, data, 0, token), http.StatusOK, &status)
	if status.Offset != int64(len(data)) {
		t.Fatalf("staged offset = %d", status.Offset)
	}
	return status.UploadID
}

func commitUnderGrant(t *testing.T, srv *Server, token string, items []map[string]string) []mediaUploadCommitResult {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"items": items})
	var commit struct{ Results []mediaUploadCommitResult }
	serveMediaUpload(t, srv, grantUploadRequest(t, http.MethodPost, "/api/media/uploads/commit", body, 0, token), http.StatusOK, &commit)
	return commit.Results
}

func TestMediaUploadGrantUploadsPastTheAdminWindow(t *testing.T) {
	srv, st := newTestServerWithStore(t)
	ctx := context.Background()
	root := t.TempDir()
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	canonical, _ := filepath.EvalSymlinks(root)
	srv.mediaUploadPlanner = &fakeMediaUploadPlanner{root: canonical}
	minted := mintUploadGrantOverHTTP(t, srv, "library-local", "Device import/")

	// The Admin Session lapses; the grant keeps working.
	if err := st.SetSessionAdminUntil(ctx, "session-manager", time.Unix(0, 0).Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	create, _ := json.Marshal(map[string]any{"libraryID": "library-local", "fileName": "x.jpg", "size": 1})
	plain := mediaUploadRequest(t, http.MethodPost, "/api/media/uploads", create, 0)
	authorizeManager(plain)
	serveMediaUpload(t, srv, plain, http.StatusForbidden, nil)

	dir := filepath.Join(canonical, "Device import")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.jpg"), []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	first := stageGrantedUpload(t, srv, minted.Token, "a.jpg", []byte("new"))
	results := commitUnderGrant(t, srv, minted.Token, []map[string]string{{"uploadID": first, "destination": ""}})
	if len(results) != 1 || results[0].Error != "" || results[0].Path == filepath.Join(dir, "a.jpg") {
		t.Fatalf("keep-both commit = %+v", results)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "a.jpg")); string(got) != "original" { // #nosec G304 -- test temp dir
		t.Fatalf("existing file overwritten: %q", got)
	}

	// Overwrite, another prefix and another Library are refused.
	second := stageGrantedUpload(t, srv, minted.Token, "b.jpg", []byte("b"))
	results = commitUnderGrant(t, srv, minted.Token, []map[string]string{
		{"uploadID": second, "destination": "", "conflict": "replace"},
		{"uploadID": second, "destination": filepath.Join(canonical, "Elsewhere")},
		{"uploadID": second, "destination": "../Elsewhere"},
	})
	for i, result := range results {
		if result.Error == "" {
			t.Fatalf("result %d committed outside the grant: %+v", i, results)
		}
	}
	other, _ := json.Marshal(map[string]any{"libraryID": "library-archive", "fileName": "c.jpg", "size": 1})
	serveMediaUpload(t, srv, grantUploadRequest(t, http.MethodPost, "/api/media/uploads", other, 0, minted.Token), http.StatusForbidden, nil)

	// A grant does not reach admin-only routes.
	propose, _ := json.Marshal(map[string]any{"libraryID": "library-local", "uploadIDs": []string{second}})
	serveMediaUpload(t, srv, grantUploadRequest(t, http.MethodPost, "/api/media/uploads/proposals", propose, 0, minted.Token), http.StatusForbidden, nil)
	serveMediaUpload(t, srv, grantUploadRequest(t, http.MethodDelete, "/api/media/uploads/"+second, nil, 0, minted.Token), http.StatusForbidden, nil)
	serveMediaUpload(t, srv, grantUploadRequest(t, http.MethodGet, "/api/media/upload-grants", nil, 0, minted.Token), http.StatusForbidden, nil)

	activity, err := st.ActivityEntries(ctx, store.ActivityQuery{Filter: store.LibraryFilter{AllLibraries: true}, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, entry := range activity {
		if entry.TargetID == minted.Grant.ID {
			counts[entry.Action]++
		}
	}
	// One mint; uses: two staged sessions and one commit (refusals are not uses).
	if counts[store.ActivityMediaUploadGrantCreate] != 1 || counts[store.ActivityMediaUploadGrantUse] != 3 {
		t.Fatalf("grant audit = %v", counts)
	}
}

func TestMediaUploadGrantRevokeAndMintRules(t *testing.T) {
	srv, st := newTestServerWithStore(t)
	ctx := context.Background()
	if err := st.SetLibraryRoots(ctx, "library-local", []string{t.TempDir()}); err != nil {
		t.Fatal(err)
	}

	// Only an Admin Session mints.
	body, _ := json.Marshal(map[string]any{"libraryID": "library-local", "pathPrefix": "Device import"})
	req := mediaUploadRequest(t, http.MethodPost, "/api/media/upload-grants", body, 0)
	authorizeViewer(req)
	serveMediaUpload(t, srv, req, http.StatusForbidden, nil)

	minted := mintUploadGrantOverHTTP(t, srv, "library-local", "Device import")
	req = mediaUploadRequest(t, http.MethodGet, "/api/media/upload-grants", nil, 0)
	authorizeManager(req)
	var listed struct{ Grants []mediaUploadGrantView }
	serveMediaUpload(t, srv, req, http.StatusOK, &listed)
	if len(listed.Grants) != 1 || listed.Grants[0].ID != minted.Grant.ID || listed.Grants[0].PathPrefix != "Device import" {
		t.Fatalf("listed = %+v", listed)
	}

	// The grant belongs to the session that minted it.
	create, _ := json.Marshal(map[string]any{"fileName": "a.jpg", "size": 1})
	req = mediaUploadRequest(t, http.MethodPost, "/api/media/uploads", create, 0)
	authorizeViewer(req)
	req.Header.Set(MediaUploadGrantHeader, minted.Token)
	serveMediaUpload(t, srv, req, http.StatusForbidden, nil)

	req = mediaUploadRequest(t, http.MethodDelete, "/api/media/upload-grants/"+minted.Grant.ID, nil, 0)
	authorizeManager(req)
	var revoked struct{ Grant mediaUploadGrantView }
	serveMediaUpload(t, srv, req, http.StatusOK, &revoked)
	if revoked.Grant.Active || revoked.Grant.RevokedAt == nil {
		t.Fatalf("revoked = %+v", revoked)
	}
	serveMediaUpload(t, srv, grantUploadRequest(t, http.MethodPost, "/api/media/uploads", create, 0, minted.Token), http.StatusForbidden, nil)

	// Custodial Libraries cannot take a grant.
	if err := st.SetLibraryBacking(ctx, "library-local", true, false); err != nil {
		t.Fatal(err)
	}
	req = mediaUploadRequest(t, http.MethodPost, "/api/media/upload-grants", body, 0)
	authorizeManager(req)
	serveMediaUpload(t, srv, req, http.StatusBadRequest, nil)
}
