package offlinepack

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
		if _, _, err := svc.IssueDownloadGrant(ctx, scope, store.OfflinePackDownloadTarget{PackID: packID, MediaID: "media-alpha"}); !errors.Is(err, ErrPackNotServable) {
			t.Fatalf("stale revoked device scope issued grant: %v", err)
		}
	})
}

func TestDownloadGrantRefusesNonDeviceScope(t *testing.T) {
	svc, _, _, _ := newFixture(t)
	if _, _, err := svc.IssueDownloadGrant(t.Context(), auth.Scope{APITokenID: "api-test"}, store.OfflinePackDownloadTarget{PackID: "pack-test", MediaID: "media-alpha"}); !errors.Is(err, ErrPackNotServable) {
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
