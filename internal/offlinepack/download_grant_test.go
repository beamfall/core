package offlinepack

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"net/http/httptest"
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
		grant, expires, err := svc.IssueDownloadGrant(ctx, scope, packID)
		if err != nil || grant == "" || !expires.Equal(svc.now().Add(3*time.Minute)) {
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
		if rec.Code != status || bytes.HasPrefix(rec.Body.Bytes(), []byte("BFOP")) != (status == http.StatusOK) {
			t.Fatalf("response status=%d, ciphertext=%t, want status=%d", rec.Code, bytes.HasPrefix(rec.Body.Bytes(), []byte("BFOP")), status)
		}
		if rec.Header().Get("Location") != "" || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unexpected response headers: %v", rec.Header())
		}
	}

	t.Run("cross-pack cannot redeem or burn a grant", func(t *testing.T) {
		grant := issue(t)
		assertOutcome(t, fetch(http.MethodGet, otherPack, grant), http.StatusUnauthorized)
		assertOutcome(t, fetch(http.MethodGet, packID, grant), http.StatusOK)
		assertOutcome(t, fetch(http.MethodGet, packID, grant), http.StatusUnauthorized)
		if len(audit.records) != 1 || audit.records[0].Operation != downloadGrantAuditOperation ||
			audit.records[0].Outcome != AuditSuccess || audit.records[0].PackID != string(packID) ||
			audit.records[0].Actor.ProfileID != string(scope.ProfileID) || audit.records[0].Actor.DeviceID != string(scope.DeviceID) {
			t.Fatalf("unexpected redemption audit: %+v", audit.records)
		}
	})
	t.Run("HEAD and cookies cannot redeem", func(t *testing.T) {
		grant := issue(t)
		assertOutcome(t, fetch(http.MethodHead, packID, grant), http.StatusMethodNotAllowed)
		req := httptest.NewRequest(http.MethodGet, "/api/pack/content/"+string(packID)+"/media-alpha", nil)
		req.Header.Set("Cookie", DownloadGrantHeader+"="+grant)
		rec := httptest.NewRecorder()
		handler.Content(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("grant cookie status=%d", rec.Code)
		}
		assertOutcome(t, fetch(http.MethodGet, packID, grant), http.StatusOK)
	})
	t.Run("expires at the deadline", func(t *testing.T) {
		grant := issue(t)
		svc.now = func() time.Time { return clock().Add(3 * time.Minute) }
		t.Cleanup(func() { svc.now = clock })
		assertOutcome(t, fetch(http.MethodGet, packID, grant), http.StatusUnauthorized)
	})
	t.Run("concurrent requests have exactly one winner", func(t *testing.T) {
		grant := issue(t)
		gate := &gatedDownloadGrantConsume{Store: st, arrived: make(chan struct{}, 2), release: make(chan struct{})}
		svc.store = gate
		defer func() { svc.store = st }()
		responses := make(chan *httptest.ResponseRecorder, 2)
		for range 2 {
			go func() { responses <- fetch(http.MethodGet, packID, grant) }()
		}
		timeout := time.NewTimer(10 * time.Second)
		defer timeout.Stop()
		for range 2 {
			select {
			case <-gate.arrived:
			case <-timeout.C:
				close(gate.release)
				<-responses
				<-responses
				t.Fatal("both requests must reach the atomic consume")
			}
		}
		close(gate.release)
		first, second := <-responses, <-responses
		if second.Code == http.StatusOK {
			first, second = second, first
		}
		assertOutcome(t, first, http.StatusOK)
		assertOutcome(t, second, http.StatusUnauthorized)
	})
	t.Run("audit failure spends the grant without releasing bytes", func(t *testing.T) {
		grant := issue(t)
		handler.SetAuditRecorder(&recordingAudit{err: errors.New("injected audit failure")})
		t.Cleanup(func() { handler.SetAuditRecorder(audit) })
		assertOutcome(t, fetch(http.MethodGet, packID, grant), http.StatusServiceUnavailable)
		assertOutcome(t, fetch(http.MethodGet, packID, grant), http.StatusUnauthorized)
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
		if _, _, err := svc.IssueDownloadGrant(ctx, scope, packID); !errors.Is(err, ErrPackNotServable) {
			t.Fatalf("stale revoked device scope issued grant: %v", err)
		}
	})
}

func TestDownloadGrantRefusesNonDeviceScope(t *testing.T) {
	svc, _, _, _ := newFixture(t)
	if _, _, err := svc.IssueDownloadGrant(t.Context(), auth.Scope{APITokenID: "api-test"}, "pack-test"); !errors.Is(err, ErrPackNotServable) {
		t.Fatalf("API token scope returned %v", err)
	}
}

// Hold the first request until the second has passed the same live checks.
type gatedDownloadGrantConsume struct {
	Store
	arrived chan struct{}
	release chan struct{}
}

func (s *gatedDownloadGrantConsume) ConsumeOfflinePackDownloadGrant(ctx context.Context, hash [sha256.Size]byte, binding store.OfflinePackDownloadBinding, now time.Time) (bool, error) {
	s.arrived <- struct{}{}
	<-s.release
	return s.Store.ConsumeOfflinePackDownloadGrant(ctx, hash, binding, now)
}
