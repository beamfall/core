package graph

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/beamfall/core/internal/offlinepack"
	"github.com/beamfall/core/internal/store"
)

func TestIssueOfflinePackDownloadGrantMutation(t *testing.T) {
	handler, st, _, svc := newOfflinePackHandlerWith(t, nil)
	created, errs := post(t, handler, `{"query":"mutation { createOfflinePack { id } }","variables":{"targetKind":"media","targetRef":"media-alpha"}}`, authorizeViewer)
	if len(errs) != 0 {
		t.Fatalf("create pack: %#v", errs)
	}
	var pack OfflinePackInfo
	if err := json.Unmarshal(created["createOfflinePack"], &pack); err != nil {
		t.Fatal(err)
	}
	body := `{"query":"mutation Issue($id:String!) { issueOfflinePackDownloadGrant(id:$id) { grant expiresAt } }","variables":{"id":"` + pack.ID + `"}}`
	for _, authenticated := range []bool{false, true} {
		req := httptest.NewRequest(http.MethodPost, "/api/graphql", bytes.NewBufferString(body))
		if authenticated {
			authorizeViewer(req)
		}
		rec := httptest.NewRecorder()
		before := time.Now()
		handler.ServeHTTP(rec, req)
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("grant mutation is cacheable")
		}
		if !authenticated {
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("unauthenticated mutation status=%d", rec.Code)
			}
			continue
		}
		var resp struct {
			Data   map[string]OfflinePackDownloadGrant
			Errors []graphError
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		grant := resp.Data["issueOfflinePackDownloadGrant"]
		expiry, err := time.Parse(time.RFC3339, grant.ExpiresAt)
		if rec.Code != http.StatusOK || len(resp.Errors) != 0 || grant.Grant == "" || err != nil ||
			!expiry.After(before) || expiry.After(time.Now().Add(3*time.Minute)) {
			t.Fatalf("issue status=%d, errors=%d, grant present=%t, expiry=%v, parse error=%v", rec.Code, len(resp.Errors), grant.Grant != "", expiry, err)
		}
		download := httptest.NewRequest(http.MethodGet, "/api/pack/content/"+pack.ID+"/media-alpha", nil)
		download.Header.Set(offlinepack.DownloadGrantHeader, grant.Grant)
		content := httptest.NewRecorder()
		offlinepack.NewHTTPHandlers(svc, handler.auth).Content(content, download)
		if content.Code != http.StatusOK || !bytes.HasPrefix(content.Body.Bytes(), []byte("BFOP")) {
			t.Fatalf("download status=%d, want 200 with ciphertext", content.Code)
		}
	}
	entries, err := st.ActivityEntries(t.Context(), store.ActivityQuery{
		ProfileID: "profile-default", IncludeMutationLifecycle: true, Limit: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 4 || entries[1].TargetType != "graphql:issueofflinepackdownloadgrant" ||
		entries[1].Action != store.ActivityMutationAttempt || entries[0].Action != store.ActivityMutationFinished ||
		entries[0].TargetType != "graphql:success" || entries[0].TargetID != entries[1].TargetID ||
		entries[1].OperationID != entries[1].TargetID+":attempt" || entries[0].OperationID != entries[0].TargetID+":finished" {
		t.Fatalf("missing issuance audit lifecycle: %+v", entries)
	}
}
