package offlinepack

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

func TestDownloadGrant(t *testing.T) {
	ctx := t.Context()
	svc, authService, st, clock := newFixture(t)
	scope := scopeFor(t, authService, "session-default")
	build := func() store.OfflinePackID {
		t.Helper()
		pack, err := svc.BuildPack(ctx, scope, BuildPackRequest{TargetKind: TargetKindMedia, TargetRef: "media-alpha"})
		if err != nil {
			t.Fatal(err)
		}
		return pack.ID
	}
	packID, otherPack := build(), build()
	handler := NewHTTPHandlers(svc, authService)
	audit := &recordingAudit{}
	handler.SetAuditRecorder(audit)

	issue := func(t *testing.T) string {
		t.Helper()
		grant, expires, err := svc.IssueDownloadGrant(ctx, scope, store.OfflinePackDownloadTarget{PackID: packID, MediaID: "media-alpha"})
		if err != nil || grant == "" || !expires.Equal(svc.now().Add(downloadGrantLifetime)) {
			t.Fatalf("issue valid=%t, expiry=%v, error=%v", grant != "", expires, err)
		}
		return grant
	}
	fetch := func(method string, pack store.OfflinePackID, grant string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/pack/content/"+string(pack)+"/media-alpha", nil)
		req.Header.Set(DownloadGrantHeader, grant)
		rec := httptest.NewRecorder()
		handler.Content(rec, req)
		return rec
	}
	assertOutcome := func(t *testing.T, rec *httptest.ResponseRecorder, status int) {
		t.Helper()
		wantCiphertext := status == http.StatusOK && rec.Body.Len() > 0
		if rec.Code != status || bytes.HasPrefix(rec.Body.Bytes(), []byte("BFOP")) != wantCiphertext {
			t.Fatalf("response status=%d, len=%d, ciphertext=%t, want status=%d", rec.Code, rec.Body.Len(), bytes.HasPrefix(rec.Body.Bytes(), []byte("BFOP")), status)
		}
		if rec.Header().Get("Location") != "" || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unexpected response headers: %v", rec.Header())
		}
	}

	t.Run("cross-pack cannot redeem or burn a grant", func(t *testing.T) {
		audit.records = nil
		grant := issue(t)
		assertOutcome(t, fetch(http.MethodGet, otherPack, grant), http.StatusUnauthorized)
		rec := fetch(http.MethodGet, packID, grant)
		if rec.Code != http.StatusOK || !bytes.HasPrefix(rec.Body.Bytes(), []byte("BFOP")) {
			t.Fatalf("full GET status=%d len=%d", rec.Code, rec.Body.Len())
		}
		// Full delivery completes and spends the lease.
		assertOutcome(t, fetch(http.MethodGet, packID, grant), http.StatusUnauthorized)
		if len(audit.records) != 2 ||
			audit.records[0].Operation != downloadGrantAuditOperation ||
			audit.records[1].Operation != downloadLeaseCompleteOperation ||
			audit.records[0].Outcome != AuditSuccess || audit.records[1].Outcome != AuditSuccess ||
			audit.records[0].PackID != string(packID) || audit.records[1].PackID != string(packID) ||
			audit.records[0].Actor.ProfileID != string(scope.ProfileID) || audit.records[0].Actor.DeviceID != string(scope.DeviceID) ||
			!audit.records[0].At.Equal(clock()) {
			t.Fatalf("unexpected redemption audit: %+v", audit.records)
		}
	})
	t.Run("HEAD serves metadata without spending lease; cookies and POST cannot redeem", func(t *testing.T) {
		grant := issue(t)
		head := fetch(http.MethodHead, packID, grant)
		if head.Code != http.StatusOK || head.Body.Len() != 0 || head.Header().Get("ETag") == "" ||
			head.Header().Get("Accept-Ranges") != "bytes" || head.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("HEAD status=%d len=%d headers=%v", head.Code, head.Body.Len(), head.Header())
		}
		assertOutcome(t, fetch(http.MethodPost, packID, grant), http.StatusMethodNotAllowed)
		req := httptest.NewRequest(http.MethodGet, "/api/pack/content/"+string(packID)+"/media-alpha", nil)
		req.Header.Set("Cookie", DownloadGrantHeader+"="+grant)
		rec := httptest.NewRecorder()
		handler.Content(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("grant cookie status=%d", rec.Code)
		}
		// Lease is still alive after HEAD and cookie attempt.
		full := fetch(http.MethodGet, packID, grant)
		if full.Code != http.StatusOK || !bytes.HasPrefix(full.Body.Bytes(), []byte("BFOP")) {
			t.Fatalf("GET after HEAD status=%d len=%d", full.Code, full.Body.Len())
		}
	})
	t.Run("expires at the deadline", func(t *testing.T) {
		grant := issue(t)
		svc.now = func() time.Time { return clock().Add(downloadGrantLifetime) }
		t.Cleanup(func() { svc.now = clock })
		assertOutcome(t, fetch(http.MethodGet, packID, grant), http.StatusUnauthorized)
	})
	t.Run("audit failure fails closed without releasing bytes and stays retryable", func(t *testing.T) {
		grant := issue(t)
		handler.SetAuditRecorder(&recordingAudit{err: errors.New("injected audit failure")})
		t.Cleanup(func() { handler.SetAuditRecorder(audit) })
		assertOutcome(t, fetch(http.MethodGet, packID, grant), http.StatusServiceUnavailable)
		// Still fails closed while audit is broken.
		assertOutcome(t, fetch(http.MethodGet, packID, grant), http.StatusServiceUnavailable)
		// Once audit recovers, the unstarted lease serves normally.
		handler.SetAuditRecorder(audit)
		full := fetch(http.MethodGet, packID, grant)
		if full.Code != http.StatusOK || !bytes.HasPrefix(full.Body.Bytes(), []byte("BFOP")) {
			t.Fatalf("GET after audit recovery status=%d", full.Code)
		}
	})
	t.Run("member revocation cannot be undone by re-enabling", func(t *testing.T) {
		grant := issue(t)
		for _, disabled := range []bool{true, false} {
			if _, err := st.UpdateProfileSettings(ctx, scope.ProfileID, store.ProfileSettings{Disabled: &disabled}); err != nil {
				t.Fatal(err)
			}
			assertOutcome(t, fetch(http.MethodGet, packID, grant), http.StatusUnauthorized)
		}
	})
	t.Run("device revocation", func(t *testing.T) {
		grant := issue(t)
		if err := st.RevokeDevice(ctx, scope.DeviceID); err != nil {
			t.Fatal(err)
		}
		assertOutcome(t, fetch(http.MethodGet, packID, grant), http.StatusUnauthorized)
		if _, _, err := svc.IssueDownloadGrant(ctx, scope, store.OfflinePackDownloadTarget{PackID: packID, MediaID: "media-alpha"}); !errors.Is(err, ErrPackNotServable) {
			t.Fatalf("stale revoked device scope issued grant: %v", err)
		}
	})
}

type failedLeaseConsumption struct{ Store }

func (failedLeaseConsumption) ConsumeOfflinePackDownloadGrant(context.Context, [sha256.Size]byte, store.OfflinePackDownloadBinding, time.Time) (bool, error) {
	return false, errors.New("injected catalog delete failure")
}

// shortWriter is a connection that drops after limit bytes of a response.
type shortWriter struct {
	*httptest.ResponseRecorder
	limit int
}

func (w *shortWriter) Write(p []byte) (int, error) {
	if len(p) <= w.limit {
		w.limit -= len(p)
		return w.ResponseRecorder.Write(p)
	}
	n, _ := w.ResponseRecorder.Write(p[:w.limit])
	w.limit = 0
	return n, errors.New("injected write failure")
}

func TestDownloadLeaseShortWriteRefundsAndResumes(t *testing.T) {
	const sent = 10
	svc, authService, _, _ := newFixture(t)
	scope := scopeFor(t, authService, "session-default")
	pack, err := svc.BuildPack(t.Context(), scope, BuildPackRequest{TargetKind: TargetKindMedia, TargetRef: "media-alpha"})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHTTPHandlers(svc, authService)
	handler.SetAuditRecorder(&recordingAudit{})
	token, err := svc.IssuePackGrant(t.Context(), scope, pack.ID)
	if err != nil {
		t.Fatal(err)
	}
	full := serveContent(t, handler, token, "media-alpha").Body.Bytes()
	grant, _, err := svc.IssueDownloadGrant(t.Context(), scope, store.OfflinePackDownloadTarget{PackID: pack.ID, MediaID: "media-alpha"})
	if err != nil {
		t.Fatal(err)
	}
	request := func() *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/api/pack/content/"+string(pack.ID)+"/media-alpha", nil)
		r.Header.Set(DownloadGrantHeader, grant)
		return r
	}
	// The cap is twice the Part: only a refund lets a third full request in.
	for attempt := range 3 {
		w := &shortWriter{ResponseRecorder: httptest.NewRecorder(), limit: sent}
		handler.Content(w, request())
		if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), full[:sent]) {
			t.Fatalf("attempt %d: status=%d len=%d", attempt, w.Code, w.Body.Len())
		}
	}
	resume := request()
	resume.Header.Set("Range", fmt.Sprintf("bytes=%d-", sent))
	rec := httptest.NewRecorder()
	handler.Content(rec, resume)
	if rec.Code != http.StatusPartialContent || !bytes.Equal(rec.Body.Bytes(), full[sent:]) {
		t.Fatalf("resume status=%d len=%d", rec.Code, rec.Body.Len())
	}
	if after := fetchDownloadGrant(handler, pack.ID, "media-alpha", grant); after.Code != http.StatusUnauthorized {
		t.Fatalf("completed grant status=%d, want 401", after.Code)
	}
}

func TestDownloadLeaseRangeResumeETagIfRangeAndByteCap(t *testing.T) {
	ctx := t.Context()
	svc, authService, st, _ := newFixture(t)
	scope := scopeFor(t, authService, "session-default")
	pack, err := svc.BuildPack(ctx, scope, BuildPackRequest{TargetKind: TargetKindMedia, TargetRef: "media-alpha"})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHTTPHandlers(svc, authService)
	audit := &recordingAudit{}
	handler.SetAuditRecorder(audit)

	// Reference full ciphertext via token route.
	token, err := svc.IssuePackGrant(ctx, scope, pack.ID)
	if err != nil {
		t.Fatal(err)
	}
	fullRef := serveContent(t, handler, token, "media-alpha")
	if fullRef.Code != http.StatusOK {
		t.Fatalf("ref status=%d", fullRef.Code)
	}
	fullBytes := fullRef.Body.Bytes()
	totalSize := len(fullBytes)
	if totalSize < 64 {
		t.Fatalf("expected >= 64 byte BFOP ciphertext, got %d", totalSize)
	}

	t.Run("multi-chunk Range resume with ETag and If-Range", func(t *testing.T) {
		audit.records = nil
		grant, _, err := svc.IssueDownloadGrant(ctx, scope, store.OfflinePackDownloadTarget{PackID: pack.ID, MediaID: "media-alpha"})
		if err != nil {
			t.Fatal(err)
		}
		reqHead := httptest.NewRequest(http.MethodHead, "/api/pack/content/"+string(pack.ID)+"/media-alpha", nil)
		reqHead.Header.Set(DownloadGrantHeader, grant)
		headRec := httptest.NewRecorder()
		handler.Content(headRec, reqHead)
		if headRec.Code != http.StatusOK {
			t.Fatalf("HEAD status=%d", headRec.Code)
		}
		etag := headRec.Header().Get("ETag")
		wantETag := `"` + pack.ManifestSHA256 + `-0"`
		if etag != wantETag {
			t.Fatalf("ETag = %q, want %q", etag, wantETag)
		}
		if gotLen, err := strconv.Atoi(headRec.Header().Get("Content-Length")); err != nil || gotLen != totalSize {
			t.Fatalf("HEAD Content-Length = %q, want %d", headRec.Header().Get("Content-Length"), totalSize)
		}

		// Chunk 1: bytes 0-31 with matching If-Range.
		req1 := httptest.NewRequest(http.MethodGet, "/api/pack/content/"+string(pack.ID)+"/media-alpha", nil)
		req1.Header.Set(DownloadGrantHeader, grant)
		req1.Header.Set("Range", "bytes=0-31")
		req1.Header.Set("If-Range", etag)
		rec1 := httptest.NewRecorder()
		handler.Content(rec1, req1)
		if rec1.Code != http.StatusPartialContent || !bytes.Equal(rec1.Body.Bytes(), fullBytes[:32]) {
			t.Fatalf("chunk 1 status=%d len=%d", rec1.Code, rec1.Body.Len())
		}
		if len(audit.records) != 1 || audit.records[0].Operation != downloadGrantAuditOperation {
			t.Fatalf("after chunk 1 audit = %+v, want 1 start audit (not completed)", audit.records)
		}

		// Chunk 2: bytes 32-63 with matching If-Range (does not emit duplicate start audit).
		req2 := httptest.NewRequest(http.MethodGet, "/api/pack/content/"+string(pack.ID)+"/media-alpha", nil)
		req2.Header.Set(DownloadGrantHeader, grant)
		req2.Header.Set("Range", "bytes=32-63")
		req2.Header.Set("If-Range", etag)
		rec2 := httptest.NewRecorder()
		handler.Content(rec2, req2)
		if rec2.Code != http.StatusPartialContent || !bytes.Equal(rec2.Body.Bytes(), fullBytes[32:64]) {
			t.Fatalf("chunk 2 status=%d len=%d", rec2.Code, rec2.Body.Len())
		}
		if len(audit.records) != 1 {
			t.Fatalf("after chunk 2 audit = %+v, want still 1", audit.records)
		}

		// Final chunk: bytes 64-(totalSize-1) completes and spends the lease.
		req3 := httptest.NewRequest(http.MethodGet, "/api/pack/content/"+string(pack.ID)+"/media-alpha", nil)
		req3.Header.Set(DownloadGrantHeader, grant)
		req3.Header.Set("Range", fmt.Sprintf("bytes=64-%d", totalSize-1))
		req3.Header.Set("If-Range", etag)
		rec3 := httptest.NewRecorder()
		handler.Content(rec3, req3)
		if rec3.Code != http.StatusPartialContent || !bytes.Equal(rec3.Body.Bytes(), fullBytes[64:]) {
			t.Fatalf("chunk 3 status=%d len=%d", rec3.Code, rec3.Body.Len())
		}
		if len(audit.records) != 2 || audit.records[1].Operation != downloadLeaseCompleteOperation {
			t.Fatalf("after completion audit = %+v, want start + complete", audit.records)
		}
		// Lease is now spent.
		after := fetchDownloadGrant(handler, pack.ID, "media-alpha", grant)
		if after.Code != http.StatusUnauthorized {
			t.Fatalf("post-completion GET status=%d, want 401", after.Code)
		}
	})

	t.Run("mismatched If-Range serves full 200 representation", func(t *testing.T) {
		grant, _, err := svc.IssueDownloadGrant(ctx, scope, store.OfflinePackDownloadTarget{PackID: pack.ID, MediaID: "media-alpha"})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodGet, "/api/pack/content/"+string(pack.ID)+"/media-alpha", nil)
		req.Header.Set(DownloadGrantHeader, grant)
		req.Header.Set("Range", "bytes=0-31")
		req.Header.Set("If-Range", `"stale-etag"`)
		rec := httptest.NewRecorder()
		handler.Content(rec, req)
		if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), fullBytes) {
			t.Fatalf("mismatched If-Range status=%d len=%d, want 200 full %d", rec.Code, rec.Body.Len(), totalSize)
		}
	})

	t.Run("suffix and out of order ranges cannot complete a gap", func(t *testing.T) {
		grant, _, err := svc.IssueDownloadGrant(ctx, scope, store.OfflinePackDownloadTarget{PackID: pack.ID, MediaID: "media-alpha"})
		if err != nil {
			t.Fatal(err)
		}
		original := svc.store
		svc.store = failedLeaseConsumption{original}
		t.Cleanup(func() { svc.store = original })
		for _, span := range []string{"bytes=-1", "bytes=0-9", "bytes=5-11", fmt.Sprintf("bytes=12-%d", totalSize-2)} {
			req := httptest.NewRequest(http.MethodGet, "/api/pack/content/"+string(pack.ID)+"/media-alpha", nil)
			req.Header.Set(DownloadGrantHeader, grant)
			req.Header.Set("Range", span)
			rec := httptest.NewRecorder()
			NewHTTPHandlers(svc, authService).Content(rec, req)
			if rec.Code != http.StatusPartialContent {
				t.Fatalf("span %s status=%d", span, rec.Code)
			}
		}
		if rec := fetchDownloadGrant(NewHTTPHandlers(svc, authService), pack.ID, "media-alpha", grant); rec.Code != http.StatusUnauthorized {
			t.Fatalf("completed grant replayed after failed delete: %d", rec.Code)
		}
	})

	t.Run("byte cap stops excessive partial re-reads on one lease", func(t *testing.T) {
		grant, _, err := svc.IssueDownloadGrant(ctx, scope, store.OfflinePackDownloadTarget{PackID: pack.ID, MediaID: "media-alpha"})
		if err != nil {
			t.Fatal(err)
		}
		// Request bytes 0..(totalSize-2) repeatedly (never reaching final byte).
		// Cap is 2*totalSize; by the 4th attempt served >= limit -> 403 Forbidden.
		hitCap := false
		for range 5 {
			req := httptest.NewRequest(http.MethodGet, "/api/pack/content/"+string(pack.ID)+"/media-alpha", nil)
			req.Header.Set(DownloadGrantHeader, grant)
			req.Header.Set("Range", fmt.Sprintf("bytes=0-%d", totalSize-2))
			rec := httptest.NewRecorder()
			NewHTTPHandlers(svc, authService).Content(rec, req)
			if rec.Code == http.StatusForbidden {
				hitCap = true
				break
			}
		}
		if !hitCap {
			t.Fatal("lease byte cap never triggered 403 Forbidden")
		}
	})

	t.Run("live revocation mid-transfer stops chunk 2 immediately", func(t *testing.T) {
		grant, _, err := svc.IssueDownloadGrant(ctx, scope, store.OfflinePackDownloadTarget{PackID: pack.ID, MediaID: "media-alpha"})
		if err != nil {
			t.Fatal(err)
		}
		req1 := httptest.NewRequest(http.MethodGet, "/api/pack/content/"+string(pack.ID)+"/media-alpha", nil)
		req1.Header.Set(DownloadGrantHeader, grant)
		req1.Header.Set("Range", "bytes=0-15")
		rec1 := httptest.NewRecorder()
		handler.Content(rec1, req1)
		if rec1.Code != http.StatusPartialContent {
			t.Fatalf("chunk 1 status=%d", rec1.Code)
		}
		if err := st.RevokeDevice(ctx, scope.DeviceID); err != nil {
			t.Fatal(err)
		}
		req2 := httptest.NewRequest(http.MethodGet, "/api/pack/content/"+string(pack.ID)+"/media-alpha", nil)
		req2.Header.Set(DownloadGrantHeader, grant)
		req2.Header.Set("Range", "bytes=16-31")
		rec2 := httptest.NewRecorder()
		handler.Content(rec2, req2)
		if rec2.Code != http.StatusUnauthorized {
			t.Fatalf("post-revoke chunk 2 status=%d, want 401", rec2.Code)
		}
	})
}

func TestTransferMintAndTransferContentEndpoints(t *testing.T) {
	ctx := t.Context()
	svc, authService, _, _ := newFixture(t)
	scope := scopeFor(t, authService, "session-default")
	pack, err := svc.BuildPack(ctx, scope, BuildPackRequest{TargetKind: TargetKindMedia, TargetRef: "media-alpha"})
	if err != nil {
		t.Fatal(err)
	}
	token, err := svc.IssuePackGrant(ctx, scope, pack.ID)
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHTTPHandlers(svc, authService)
	audit := &recordingAudit{}
	handler.SetAuditRecorder(audit)

	// Reference full ciphertext.
	refRec := serveContent(t, handler, token, "media-alpha")
	if refRec.Code != http.StatusOK {
		t.Fatalf("ref status=%d", refRec.Code)
	}
	wantBytes := refRec.Body.Bytes()

	// Mint using MobileURLSessionTransferDriver's exact JSON contract:
	// POST /api/pack/transfer {"contentPath": "/api/pack/content/<signed-grant>/<media_id>"}
	mintBody := fmt.Sprintf(`{"contentPath":"/api/pack/content/%s/media-alpha"}`, token)
	mintReq := httptest.NewRequest(http.MethodPost, "/api/pack/transfer", strings.NewReader(mintBody))
	mintReq.Header.Set("Content-Type", "application/json")
	authenticateOfflineRequest(mintReq)
	mintRec := httptest.NewRecorder()
	handler.TransferMint(mintRec, mintReq)
	if mintRec.Code != http.StatusOK || mintRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("TransferMint status=%d body=%s cache=%q", mintRec.Code, mintRec.Body.String(), mintRec.Header().Get("Cache-Control"))
	}
	var resp struct {
		Grant     string `json:"grant"`
		ExpiresAt string `json:"expiresAt"`
	}
	if err := json.Unmarshal(mintRec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode mint response: %v", err)
	}
	// Verify grant satisfies MobileTransferOriginRule.backgroundRequest charset & length (16..512, [A-Za-z0-9_-]).
	if len(resp.Grant) < 16 || len(resp.Grant) > 512 || resp.ExpiresAt == "" {
		t.Fatalf("unexpected mint response: %+v", resp)
	}
	for i := range len(resp.Grant) {
		c := resp.Grant[i]
		if (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' && c != '_' {
			t.Fatalf("grant contains disallowed character %q", c)
		}
	}
	if len(audit.records) != 1 || audit.records[0].Operation != downloadLeaseIssueOperation || audit.records[0].PackID != string(pack.ID) {
		t.Fatalf("mint audit = %+v", audit.records)
	}
	for _, tc := range []struct {
		path, grant string
		want        int
	}{
		{"media-alpha", resp.Grant, http.StatusOK},
		{"media-alpha", resp.Grant[:downloadGrantSecretLength], http.StatusOK},
		{"media-alpha/1", resp.Grant, http.StatusUnauthorized},
		{"media-alpha", resp.Grant[:downloadGrantSecretLength] + encodeTransferTarget(store.OfflinePackDownloadTarget{PackID: pack.ID, MediaID: "wrong"}), http.StatusUnauthorized},
	} {
		req := httptest.NewRequest(http.MethodHead, transferContentPrefix+string(pack.ID)+"/"+tc.path, nil)
		req.Header.Set(DownloadGrantHeader, tc.grant)
		rec := httptest.NewRecorder()
		handler.Content(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("content header for %s: got %d want %d", tc.path, rec.Code, tc.want)
		}
	}

	// Background URLSession sends NO session headers on HEAD/GET /api/pack/transfer/<grant>.
	headRec := httptest.NewRecorder()
	handler.TransferContent(headRec, httptest.NewRequest(http.MethodHead, "/api/pack/transfer/"+resp.Grant, nil))
	if headRec.Code != http.StatusOK || headRec.Header().Get("ETag") == "" || headRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("TransferContent HEAD status=%d headers=%v", headRec.Code, headRec.Header())
	}

	// Resume in two Range chunks without session headers.
	mid := len(wantBytes) / 2
	r1 := httptest.NewRequest(http.MethodGet, "/api/pack/transfer/"+resp.Grant, nil)
	r1.Header.Set("Range", fmt.Sprintf("bytes=0-%d", mid-1))
	r1.Header.Set("If-Range", headRec.Header().Get("ETag"))
	rec1 := httptest.NewRecorder()
	handler.TransferContent(rec1, r1)
	if rec1.Code != http.StatusPartialContent || !bytes.Equal(rec1.Body.Bytes(), wantBytes[:mid]) {
		t.Fatalf("transfer chunk 1 status=%d len=%d", rec1.Code, rec1.Body.Len())
	}

	r2 := httptest.NewRequest(http.MethodGet, "/api/pack/transfer/"+resp.Grant, nil)
	r2.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", mid, len(wantBytes)-1))
	r2.Header.Set("If-Range", headRec.Header().Get("ETag"))
	rec2 := httptest.NewRecorder()
	handler.TransferContent(rec2, r2)
	if rec2.Code != http.StatusPartialContent || !bytes.Equal(rec2.Body.Bytes(), wantBytes[mid:]) {
		t.Fatalf("transfer chunk 2 status=%d len=%d", rec2.Code, rec2.Body.Len())
	}

	// Structured {packId, mediaId, partOrdinal} mint form also works.
	structReq := httptest.NewRequest(http.MethodPost, "/api/pack/transfer",
		strings.NewReader(fmt.Sprintf(`{"packId":%q,"mediaId":"media-alpha","partOrdinal":0}`, pack.ID)))
	structReq.Header.Set("Content-Type", "application/json")
	authenticateOfflineRequest(structReq)
	structRec := httptest.NewRecorder()
	handler.TransferMint(structRec, structReq)
	if structRec.Code != http.StatusOK {
		t.Fatalf("structured TransferMint status=%d body=%s", structRec.Code, structRec.Body.String())
	}

	// Unauthenticated mint is rejected 401.
	unauthReq := httptest.NewRequest(http.MethodPost, "/api/pack/transfer", strings.NewReader(mintBody))
	unauthRec := httptest.NewRecorder()
	handler.TransferMint(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated TransferMint status=%d, want 401", unauthRec.Code)
	}
}

func TestAttestationChallengeAndRegisterDeviceKeyHTTP(t *testing.T) {
	svc, authService, _, clock := newFixture(t)
	now := clock()
	// Align fixture cert validity with service clock (1970-01-01 + 1000s in newFixture).
	oldTestNow := testNow
	testNow = now
	t.Cleanup(func() { testNow = oldTestNow })
	f := newAttestationFixture(t)

	empty, err := ParseAttestationStatusList([]byte(`{"entries":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	challenges := NewAttestationChallenges(func() time.Time { return now })
	digest := sha256.Sum256([]byte("test signer"))
	apps := []AndroidApplication{{Package: "com.beamfall.android", SigningCertSHA256: fmt.Sprintf("%x", digest)}}
	android, err := NewAndroidKeyAttestationVerifier(AndroidKeyAttestationOptions{
		AllowedApplications: apps,
		Now:                 func() time.Time { return now },
		roots:               []*x509.Certificate{f.root},
		Status:              func(context.Context) (*AttestationStatusList, error) { return empty, nil },
		Challenges:          challenges,
	})
	if err != nil {
		t.Fatal(err)
	}
	regPath := filepath.Join(t.TempDir(), "verified-keys.json")
	regKey := []byte("0123456789abcdef0123456789abcdef")
	registry, err := NewVerifiedDeviceKeyRegistry(regPath, regKey)
	if err != nil {
		t.Fatal(err)
	}
	multi := NewMultiPlatformAttestationVerifier(android, nil)
	multi.SetVerifiedDeviceKeyRegistry(registry)
	svc.SetDeviceKeyAttestationVerifier(multi)

	handler := NewHTTPHandlers(svc, authService)
	handler.SetAttestationChallenges(challenges)
	handler.SetVerifiedDeviceKeyRegistry(registry)

	// 1. Request ephemeral attestation challenge.
	chReq := httptest.NewRequest(http.MethodPost, "/api/pack/attestation-challenge", nil)
	authenticateOfflineRequest(chReq)
	chRec := httptest.NewRecorder()
	handler.AttestationChallenge(chRec, chReq)
	if chRec.Code != http.StatusOK || chRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("AttestationChallenge status=%d body=%s", chRec.Code, chRec.Body.String())
	}
	var chResp struct {
		Challenge string `json:"challenge"`
		ExpiresAt string `json:"expiresAt"`
	}
	if err := json.Unmarshal(chRec.Body.Bytes(), &chResp); err != nil || chResp.Challenge == "" {
		t.Fatalf("challenge decode: %v, %+v", err, chResp)
	}
	nonceBytes, err := base64.RawURLEncoding.DecodeString(chResp.Challenge)
	if err != nil {
		t.Fatal(err)
	}

	// 2. Register device key using the ephemeral challenge.
	spec := defaultLeaf()
	spec.challenge = string(nonceBytes)
	spec.appPackages = []string{apps[0].Package}
	spec.appCertDigests = [][]byte{digest[:]}
	spec.notAfter = now.Add(time.Hour)
	chain := f.chain(t, spec)
	pubKey := f.devicePublicKey(t)

	regBody, _ := json.Marshal(map[string]string{
		"publicKey":   base64.RawURLEncoding.EncodeToString(pubKey),
		"attestation": base64.RawURLEncoding.EncodeToString(chain),
	})
	// A failed registry load must not turn a durable registration into a
	// successful memory-only one, nor burn the single-use challenge.
	volatile, err := NewVerifiedDeviceKeyRegistry("", nil)
	if err != nil {
		t.Fatal(err)
	}
	handler.SetVerifiedDeviceKeyRegistry(volatile)
	unavailableReq := httptest.NewRequest(http.MethodPost, "/api/pack/device-key", bytes.NewReader(regBody))
	authenticateOfflineRequest(unavailableReq)
	unavailableRec := httptest.NewRecorder()
	handler.RegisterDeviceKey(unavailableRec, unavailableReq)
	if unavailableRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("memory-only registration status=%d", unavailableRec.Code)
	}
	handler.SetVerifiedDeviceKeyRegistry(registry)
	regReq := httptest.NewRequest(http.MethodPost, "/api/pack/device-key", bytes.NewReader(regBody))
	authenticateOfflineRequest(regReq)
	regRec := httptest.NewRecorder()
	handler.RegisterDeviceKey(regRec, regReq)
	if regRec.Code != http.StatusOK || regRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("RegisterDeviceKey status=%d body=%s", regRec.Code, regRec.Body.String())
	}

	// 3. Replaying the exact same attestation fails (single-use nonce consumed).
	replayReq := httptest.NewRequest(http.MethodPost, "/api/pack/device-key", bytes.NewReader(regBody))
	authenticateOfflineRequest(replayReq)
	replayRec := httptest.NewRecorder()
	handler.RegisterDeviceKey(replayRec, replayReq)
	if replayRec.Code != http.StatusForbidden {
		t.Fatalf("replay RegisterDeviceKey status=%d, want 403", replayRec.Code)
	}
	referenceBody, err := json.Marshal(map[string]string{
		"publicKey":   base64.RawURLEncoding.EncodeToString(pubKey),
		"attestation": base64.RawURLEncoding.EncodeToString(RegisteredDeviceKeyAttestation),
	})
	if err != nil {
		t.Fatal(err)
	}
	referenceReq := httptest.NewRequest(http.MethodPost, "/api/pack/device-key", bytes.NewReader(referenceBody))
	authenticateOfflineRequest(referenceReq)
	referenceRec := httptest.NewRecorder()
	handler.RegisterDeviceKey(referenceRec, referenceReq)
	if referenceRec.Code != http.StatusForbidden {
		t.Fatalf("registered key reference refreshed registration: status=%d, want 403", referenceRec.Code)
	}

	// 4. Persisted verified key survives reload and authorizes RegisteredDeviceKeyAttestation.
	reloaded, err := NewVerifiedDeviceKeyRegistry(regPath, regKey)
	if err != nil {
		t.Fatalf("reload verified key registry: %v", err)
	}
	multiAfterRestart := NewMultiPlatformAttestationVerifier(android, nil)
	multiAfterRestart.SetVerifiedDeviceKeyRegistry(reloaded)
	if err := multiAfterRestart.VerifyDeviceKey(context.Background(), "device-tv", pubKey, RegisteredDeviceKeyAttestation); err != nil {
		t.Fatalf("persisted verified device key failed after restart: %v", err)
	}
	checkDenied := func(reason string) {
		t.Helper()
		if err := multiAfterRestart.VerifyDeviceKey(t.Context(), "device-tv", pubKey, RegisteredDeviceKeyAttestation); err == nil {
			t.Fatalf("registered key bypassed %s", reason)
		}
	}
	android.opts.AllowedApplications = []AndroidApplication{{Package: "other", SigningCertSHA256: apps[0].SigningCertSHA256}}
	checkDenied("allowlist change")
	android.opts.AllowedApplications = apps
	android.opts.Status = func(context.Context) (*AttestationStatusList, error) { return empty, errors.New("stale") }
	checkDenied("stale status")
	android.opts.Status = func(context.Context) (*AttestationStatusList, error) {
		return ParseAttestationStatusList([]byte(`{"entries":{"2":{"status":"REVOKED"}}}`))
	}
	checkDenied("revoked intermediate")
}

func TestDownloadGrantRefusesNonDeviceScope(t *testing.T) {
	svc, _, _, _ := newFixture(t)
	if _, _, err := svc.IssueDownloadGrant(t.Context(), auth.Scope{APITokenID: "api-test"}, store.OfflinePackDownloadTarget{PackID: "pack-test", MediaID: "media-alpha"}); !errors.Is(err, ErrPackNotServable) {
		t.Fatalf("API token scope returned %v", err)
	}
}

func TestDownloadGrantOnlyServesIntendedFrozenPart(t *testing.T) {
	ctx := t.Context()
	svc, authService, st, _ := newFixture(t)
	scope := scopeFor(t, authService, "session-default")
	if err := st.SetSessionRevealed(ctx, scope.SessionID, true); err != nil {
		t.Fatal(err)
	}
	scope = scopeFor(t, authService, scope.SessionID)
	partDir := t.TempDir()
	for ordinal, part := range []string{"first", "second"} {
		partPath := filepath.Join(partDir, part+".bin")
		if err := os.WriteFile(partPath, []byte(part+" part"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := st.AddMediaFileVersion(ctx, "media-alpha", store.MediaFile{
			Path: partPath, ContentFingerprint: "fp-media-alpha-grant-" + part,
			VersionLabel: "alternate", PartOrdinal: ordinal,
		}, nil); err != nil {
			t.Fatal(err)
		}
	}
	pack, err := svc.BuildPack(ctx, scope, BuildPackRequest{
		TargetKind: TargetKindMedia, TargetRef: "media-alpha,media-archive", ManifestParts: true,
		SelectedVersions: map[store.MediaID]string{"media-alpha": "alternate"},
	})
	if err != nil {
		t.Fatal(err)
	}
	items, err := st.OfflinePackItems(ctx, pack.ID)
	if err != nil || len(items) != 3 || items[1].SelectedVersion != "alternate" || items[1].PartOrdinal != 1 {
		t.Fatalf("unexpected frozen parts: %+v, %v", items, err)
	}
	target := store.OfflinePackDownloadTarget{PackID: pack.ID, MediaID: "media-alpha", PartOrdinal: 1}
	grant, _, err := svc.IssueDownloadGrant(ctx, scope, target)
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHTTPHandlers(svc, authService)
	for _, path := range []string{"media-archive", "media-alpha", "media-alpha/1"} {
		rec := fetchDownloadGrant(handler, pack.ID, path, grant)
		want := http.StatusUnauthorized
		if path == "media-alpha/1" {
			want = http.StatusOK
		}
		if rec.Code != want || bytes.HasPrefix(rec.Body.Bytes(), []byte("BFOP")) != (want == http.StatusOK) {
			t.Fatalf("%s: status=%d, want %d", path, rec.Code, want)
		}
	}
}

func TestDownloadGrantRevealRelockAndProfileSwitch(t *testing.T) {
	ctx := t.Context()
	svc, authService, st, _ := newFixture(t)
	session := store.SessionID("session-default")
	if err := st.SetSessionRevealed(ctx, session, true); err != nil {
		t.Fatal(err)
	}
	scope := scopeFor(t, authService, session)
	issue := func(id store.MediaID) (store.OfflinePackID, string) {
		t.Helper()
		pack, err := svc.BuildPack(ctx, scope, BuildPackRequest{TargetKind: TargetKindMedia, TargetRef: string(id)})
		if err != nil {
			t.Fatal(err)
		}
		grant, _, err := svc.IssueDownloadGrant(ctx, scope, store.OfflinePackDownloadTarget{PackID: pack.ID, MediaID: id})
		if err != nil {
			t.Fatal(err)
		}
		return pack.ID, grant
	}
	publicPack, publicGrant := issue("media-alpha")
	privatePack, privateGrant := issue("media-archive")
	switchedPack, switchedGrant := issue("media-alpha")
	handler := NewHTTPHandlers(svc, authService)
	if err := st.SetSessionRevealed(ctx, session, false); err != nil {
		t.Fatal(err)
	}
	if rec := fetchDownloadGrant(handler, publicPack, "media-alpha", publicGrant); rec.Code != http.StatusOK {
		t.Fatalf("unrestricted grant lost on relock: status=%d", rec.Code)
	}
	if err := st.SetSessionRevealed(ctx, session, true); err != nil {
		t.Fatal(err)
	}
	if rec := fetchDownloadGrant(handler, privatePack, "media-archive", privateGrant); rec.Code != http.StatusUnauthorized {
		t.Fatalf("Reveal grant revived after relock: status=%d", rec.Code)
	}
	for _, profile := range []store.ProfileID{"profile-managed", scope.ProfileID} {
		if err := st.SetSessionProfile(ctx, session, profile); err != nil {
			t.Fatal(err)
		}
	}
	if rec := fetchDownloadGrant(handler, switchedPack, "media-alpha", switchedGrant); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unrestricted grant revived after profile switch: status=%d", rec.Code)
	}
}

func TestDownloadGrantRevokedWhenMemberLibraryBecomesRestricted(t *testing.T) {
	ctx := t.Context()
	svc, authService, st, _ := newFixture(t)
	session := store.SessionID("session-default")
	if err := st.UpdateLibraryRestricted(ctx, "library-archive", false); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSessionRevealed(ctx, session, true); err != nil {
		t.Fatal(err)
	}
	scope := scopeFor(t, authService, session)
	pack, err := svc.BuildPack(ctx, scope, BuildPackRequest{TargetKind: TargetKindMedia, TargetRef: "media-alpha,media-archive"})
	if err != nil {
		t.Fatal(err)
	}
	target := store.OfflinePackDownloadTarget{PackID: pack.ID, MediaID: "media-alpha"}
	grant, _, err := svc.IssueDownloadGrant(ctx, scope, target)
	if err != nil {
		t.Fatal(err)
	}
	otherPack, err := svc.BuildPack(ctx, scope, BuildPackRequest{TargetKind: TargetKindMedia, TargetRef: string(target.MediaID)})
	if err != nil {
		t.Fatal(err)
	}
	otherTarget := store.OfflinePackDownloadTarget{PackID: otherPack.ID, MediaID: target.MediaID}
	otherGrant, _, err := svc.IssueDownloadGrant(ctx, scope, otherTarget)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateLibraryRestricted(ctx, "library-archive", true); err != nil {
		t.Fatal(err)
	}
	handler := NewHTTPHandlers(svc, authService)
	for _, revealed := range []bool{false, true} {
		if err := st.SetSessionRevealed(ctx, session, revealed); err != nil {
			t.Fatal(err)
		}
		rec := fetchDownloadGrant(handler, pack.ID, string(target.MediaID), grant)
		if rec.Code != http.StatusUnauthorized || bytes.HasPrefix(rec.Body.Bytes(), []byte("BFOP")) {
			t.Errorf("revoked grant with Reveal=%t: status=%d, want unauthorized without ciphertext", revealed, rec.Code)
		}
	}
	if rec := fetchDownloadGrant(handler, otherPack.ID, string(otherTarget.MediaID), otherGrant); rec.Code != http.StatusOK {
		t.Fatalf("unaffected grant: status=%d, want %d", rec.Code, http.StatusOK)
	}
	fresh, _, err := svc.IssueDownloadGrant(ctx, scopeFor(t, authService, session), target)
	if err != nil {
		t.Fatal(err)
	}
	if rec := fetchDownloadGrant(handler, pack.ID, string(target.MediaID), fresh); rec.Code != http.StatusOK || !bytes.HasPrefix(rec.Body.Bytes(), []byte("BFOP")) {
		t.Fatalf("fresh grant after Reveal: status=%d, want ciphertext", rec.Code)
	}
}

func TestDownloadGrantRedemptionScopeFailure(t *testing.T) {
	ctx := t.Context()
	svc, authService, st, clock := newFixture(t)
	scope := scopeFor(t, authService, "session-managed")
	device, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.RegisterDeviceKey(ctx, string(scope.DeviceID), device.PublicKey().Bytes(), []byte("attested")); err != nil {
		t.Fatal(err)
	}
	pack, err := svc.BuildPack(ctx, scope, BuildPackRequest{TargetKind: TargetKindMedia, TargetRef: "media-alpha"})
	if err != nil {
		t.Fatal(err)
	}
	grant, _, err := svc.IssueDownloadGrant(ctx, scope, store.OfflinePackDownloadTarget{PackID: pack.ID, MediaID: "media-alpha"})
	if err != nil {
		t.Fatal(err)
	}
	readFailure := &downloadScopeFailure{Scoper: authService}
	handler := NewHTTPHandlers(svc, readFailure)
	readFailure.err = errors.New("injected session storage outage")
	if rec := fetchDownloadGrant(handler, pack.ID, "media-alpha", grant); rec.Code != http.StatusInternalServerError {
		t.Fatalf("session storage outage: status=%d", rec.Code)
	}
	if !readFailure.failed {
		t.Fatal("redemption did not reach the injected session lookup failure")
	}
	readFailure.err = store.ErrSessionNotFound
	if rec := fetchDownloadGrant(handler, pack.ID, "media-alpha", grant); rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing session: status=%d", rec.Code)
	}
	readFailure.err = nil
	if err := st.SetProfileAccessWindows(ctx, scope.ProfileID, []store.ProfileAccessWindow{
		{Weekday: (int(clock().Local().Weekday()) + 1) % 7, StartMinute: 0, EndMinute: 1440},
	}); err != nil {
		t.Fatal(err)
	}
	if rec := fetchDownloadGrant(handler, pack.ID, "media-alpha", grant); rec.Code != http.StatusForbidden ||
		rec.Header().Get(auth.DenialReasonHeader) != auth.DenialReasonAccessScheduleEnded {
		t.Fatalf("ended schedule: status=%d, reason=%q", rec.Code, rec.Header().Get(auth.DenialReasonHeader))
	}
	if err := st.SetProfileAccessWindows(ctx, scope.ProfileID, nil); err != nil {
		t.Fatal(err)
	}
	if rec := fetchDownloadGrant(handler, pack.ID, "media-alpha", grant); rec.Code != http.StatusOK {
		t.Fatalf("previous failures burned grant: status=%d", rec.Code)
	}
}

type downloadScopeFailure struct {
	Scoper
	err    error
	failed bool
}

func (s *downloadScopeFailure) Scope(ctx context.Context, id store.SessionID) (auth.Scope, error) {
	if s.err != nil {
		s.failed = true
		return auth.Scope{}, s.err
	}
	return s.Scoper.Scope(ctx, id)
}

func TestDownloadGrantIssueThrottlesBeforePackReads(t *testing.T) {
	svc, authService, st, clock := newFixture(t)
	scope := scopeFor(t, authService, "session-default")
	counted := &downloadGrantCountPackReads{Store: st}
	svc.store = counted
	target := store.OfflinePackDownloadTarget{PackID: "missing", MediaID: "media-alpha"}
	for range downloadGrantIssueBurst {
		if _, _, err := svc.IssueDownloadGrant(t.Context(), scope, target); !errors.Is(err, store.ErrOfflinePackNotFound) {
			t.Fatalf("within burst: %v", err)
		}
	}
	if _, _, err := svc.IssueDownloadGrant(t.Context(), scope, target); !errors.Is(err, store.ErrOfflinePackDownloadThrottled) {
		t.Fatalf("above burst: %v", err)
	}
	if counted.reads != downloadGrantIssueBurst {
		t.Fatalf("throttled issuance read the pack: %d reads", counted.reads)
	}
	svc.now = func() time.Time { return clock().Add(time.Second) }
	if _, _, err := svc.IssueDownloadGrant(t.Context(), scope, target); !errors.Is(err, store.ErrOfflinePackNotFound) {
		t.Fatalf("after throttling window: %v", err)
	}
}

type downloadGrantCountPackReads struct {
	Store
	reads int
}

func (s *downloadGrantCountPackReads) OfflinePackByID(ctx context.Context, id store.OfflinePackID, profile store.ProfileID) (store.OfflinePack, error) {
	s.reads++
	return s.Store.OfflinePackByID(ctx, id, profile)
}

func fetchDownloadGrant(handler *HTTPHandlers, packID store.OfflinePackID, path, grant string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/api/pack/content/"+string(packID)+"/"+path, nil)
	req.Header.Set(DownloadGrantHeader, grant)
	rec := httptest.NewRecorder()
	handler.Content(rec, req)
	return rec
}
