package graph

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	body := downloadGrantMutationBody(pack.ID, "media-alpha")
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
			expiry.Before(before.Add(20*time.Minute).Truncate(time.Millisecond)) || expiry.After(time.Now().Add(20*time.Minute)) {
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

func downloadGrantMutationBody(packID, mediaID string) string {
	return `{"query":"mutation Issue($id:String!,$mediaID:String!,$partOrdinal:Int!) { issueOfflinePackDownloadGrant(id:$id,mediaID:$mediaID,partOrdinal:$partOrdinal) { grant expiresAt } }","variables":{"id":"` +
		packID + `","mediaID":"` + mediaID + `","partOrdinal":0}}`
}

func TestIssueOfflinePackDownloadGrantErrorCodes(t *testing.T) {
	var fault *downloadGrantIssueFault
	handler, _, _, _ := newOfflinePackHandlerWith(t, func(st *store.Store) offlinepack.Store {
		fault = &downloadGrantIssueFault{Store: st}
		return fault
	})
	created, errs := post(t, handler, `{"query":"mutation { createOfflinePack { id } }","variables":{"targetKind":"media","targetRef":"media-alpha"}}`, authorizeViewer)
	if len(errs) != 0 {
		t.Fatalf("create pack: %#v", errs)
	}
	var pack OfflinePackInfo
	if err := json.Unmarshal(created["createOfflinePack"], &pack); err != nil || pack.ID == "" {
		t.Fatalf("decode pack: %+v, %v", pack, err)
	}
	check := func(id, mediaID string, want ErrorCode) {
		t.Helper()
		_, errs := post(t, handler, downloadGrantMutationBody(id, mediaID), authorizeViewer)
		if len(errs) != 1 || errs[0].Extensions.Code != want {
			t.Fatalf("grant errors = %+v, want %s", errs, want)
		}
	}
	check("pack-missing", "media-alpha", ErrorCodeNotFound)
	check(pack.ID, "media-missing", ErrorCodeNotFound)
	if _, errs := post(t, handler, downloadGrantMutationBody(pack.ID, "media-alpha"), authorizeViewer); len(errs) != 0 {
		t.Fatalf("baseline grant issuance: %+v", errs)
	}
	fault.visibilityErr = errors.New("injected pack visibility store outage")
	check(pack.ID, "media-alpha", ErrorCodeInternal)
	if !fault.visibilityFailed {
		t.Fatal("issuance did not reach the injected visibility failure")
	}
	fault.visibilityErr = nil
	fault.createErr = store.ErrOfflinePackDownloadThrottled
	check(pack.ID, "media-alpha", ErrorCodeThrottled)
	fault.createErr = nil
	if _, errs := post(t, handler, `{"query":"mutation { revokeOfflinePack { id } }","variables":{"id":"`+pack.ID+`"}}`, authorizeViewer); len(errs) != 0 {
		t.Fatalf("revoke pack: %+v", errs)
	}
	check(pack.ID, "media-alpha", ErrorCodeForbidden)
}

type downloadGrantIssueFault struct {
	offlinepack.Store
	visibilityErr    error
	visibilityFailed bool
	createErr        error
}

func (s *downloadGrantIssueFault) VisibleMediaBatch(ctx context.Context, ids []store.MediaID, filter store.LibraryFilter) (map[store.MediaID]store.Media, error) {
	if s.visibilityErr != nil {
		s.visibilityFailed = true
		return nil, s.visibilityErr
	}
	return s.Store.VisibleMediaBatch(ctx, ids, filter)
}

func (s *downloadGrantIssueFault) CreateOfflinePackDownloadGrant(ctx context.Context, hash [32]byte, binding store.OfflinePackDownloadBinding, libraries []store.LibraryID, now, expires time.Time) (bool, error) {
	if s.createErr != nil {
		return false, s.createErr
	}
	return s.Store.CreateOfflinePackDownloadGrant(ctx, hash, binding, libraries, now, expires)
}
