package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestRequestScopeRequiresSessionHeader(t *testing.T) {
	service := NewService(storetest.Open(t))
	req := httptest.NewRequest("GET", "/", nil)

	if _, err := service.ScopeFromRequest(context.Background(), req); err == nil {
		t.Fatal("ScopeFromRequest returned nil error")
	}
}

func TestAPITokenLibraryWritesRecheckRevocation(t *testing.T) {
	ctx := t.Context()
	st := storetest.Open(t)
	now := time.Now()
	token, credential, err := st.CreateAPIToken(ctx, "write authorization", now)
	if err != nil {
		t.Fatal(err)
	}
	scope, err := NewService(st).ScopeFromAPIToken(ctx, credential)
	if err != nil {
		t.Fatal(err)
	}
	filter := scope.LibraryWriteFilter(store.LibraryWriteManager)
	ids := []store.MediaID{"media-alpha"}
	fields := []store.MediaField{{Name: "summary", Type: store.EntityFieldText, Text: "token edit"}}
	batch, err := st.BulkEditApply(ctx, ids, fields, filter, now)
	if err != nil || batch.Affected != 1 {
		t.Fatalf("live token edit = %+v, %v", batch, err)
	}
	if err := st.RevokeAPIToken(ctx, token.ID); err != nil {
		t.Fatal(err)
	}
	fields[0].Text = "revoked token edit"
	batch, err = st.BulkEditApply(ctx, ids, fields, filter, now)
	if err == nil || batch.ID != "" || batch.Affected != 0 {
		t.Fatalf("revoked token edit = %+v, %v", batch, err)
	}
	if err := st.TrashMedia(ctx, ids[0], filter); err == nil {
		t.Fatal("revoked token trashed Media")
	}
	got, err := st.MediaFields(ctx, ids[0], scope.LibraryFilter())
	if err != nil || len(got) != 1 || got[0].Name != "summary" || got[0].Text != "token edit" {
		t.Fatalf("Media fields after refusals = %+v, %v", got, err)
	}
}

func TestRevealedAdultScopeCanReveal(t *testing.T) {
	service := NewService(storetest.Open(t))
	req := authenticatedRequest("session-revealed", "device-tv", "dev-tv-secret")

	scope, err := service.ScopeFromRequest(context.Background(), req)
	if err != nil {
		t.Fatalf("ScopeFromRequest returned error: %v", err)
	}
	if !scope.Revealed {
		t.Fatal("revealed adult scope is hidden")
	}
}

func TestRequestScopeRejectsBareSessionHeader(t *testing.T) {
	service := NewService(storetest.Open(t))
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("X-Beamfall-Session", "session-default")

	if _, err := service.ScopeFromRequest(context.Background(), req); err == nil {
		t.Fatal("ScopeFromRequest accepted bare session header")
	}
}

func TestUnrevealedAdultScopeIsHidden(t *testing.T) {
	service := NewService(storetest.Open(t))

	scope, err := service.Scope(context.Background(), "session-default")
	if err != nil {
		t.Fatalf("Scope returned error: %v", err)
	}
	if scope.Revealed {
		t.Fatal("unrevealed adult scope is revealed")
	}
}

func TestManagedScopeCannotReveal(t *testing.T) {
	service := NewService(storetest.Open(t))

	scope, err := service.Scope(context.Background(), "session-managed")
	if err != nil {
		t.Fatalf("Scope returned error: %v", err)
	}
	if scope.Revealed {
		t.Fatal("managed scope is revealed")
	}
	if got, want := scope.LibraryIDs, []store.LibraryID{"library-local"}; len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("LibraryIDs = %v, want %v", got, want)
	}
}

func TestRevokedDeviceScopeIsRejected(t *testing.T) {
	service := NewService(storetest.Open(t))

	if _, err := service.Scope(context.Background(), "session-revoked"); err == nil {
		t.Fatal("Scope accepted revoked device")
	}
}

func TestDisabledProfileInvalidatesEnrolledSessionScope(t *testing.T) {
	st := storetest.Open(t)
	disabled := true
	if _, err := st.UpdateProfileSettings(context.Background(), "profile-managed", store.ProfileSettings{Disabled: &disabled}); err != nil {
		t.Fatal(err)
	}
	service := NewService(st)
	req := authenticatedRequest("session-managed", "device-tv", "dev-tv-secret")

	if _, err := service.ScopeFromRequest(context.Background(), req); !errors.Is(err, store.ErrProfileDisabled) {
		t.Fatalf("ScopeFromRequest error = %v, want ErrProfileDisabled", err)
	}
}

func TestDisabledProfileInvalidatesBoundScopedKey(t *testing.T) {
	st := storetest.Open(t)
	ctx := context.Background()
	_, key, err := st.CreateScopedAPIKey(ctx, "managed-reader", []store.APIScope{store.ScopeReadCatalog}, "profile-managed", time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	disabled := true
	if _, err := st.UpdateProfileSettings(ctx, "profile-managed", store.ProfileSettings{Disabled: &disabled}); err != nil {
		t.Fatal(err)
	}

	if _, err := NewService(st).ScopeFromScopedKey(ctx, key); !errors.Is(err, store.ErrProfileDisabled) {
		t.Fatalf("ScopeFromScopedKey error = %v, want ErrProfileDisabled", err)
	}
}

func TestManagerScopeCarriesManagerRole(t *testing.T) {
	service := NewService(storetest.Open(t))

	scope, err := service.Scope(context.Background(), "session-manager")
	if err != nil {
		t.Fatalf("Scope returned error: %v", err)
	}
	if scope.DeviceRole != store.DeviceRoleManager {
		t.Fatalf("DeviceRole = %q, want manager", scope.DeviceRole)
	}
	if scope.DistributionClass != store.DeviceDistributionDirect {
		t.Fatalf("DistributionClass = %q, want direct", scope.DistributionClass)
	}
}

func TestRequestScopeAcceptsMatchingDeviceCredential(t *testing.T) {
	service := NewService(storetest.Open(t))
	req := authenticatedRequest("session-default", "device-tv", "dev-tv-secret")

	scope, err := service.ScopeFromRequest(context.Background(), req)
	if err != nil {
		t.Fatalf("ScopeFromRequest returned error: %v", err)
	}
	if scope.DeviceID != "device-tv" {
		t.Fatalf("DeviceID = %q, want device-tv", scope.DeviceID)
	}
}

func TestRequestScopeRejectsDeviceCredentialMismatch(t *testing.T) {
	service := NewService(storetest.Open(t))
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("X-Beamfall-Session", "session-default")
	req.Header.Set("X-Beamfall-Device", "device-mac")
	req.Header.Set("X-Beamfall-Device-Secret", "dev-manager-secret")

	if _, err := service.ScopeFromRequest(context.Background(), req); err == nil {
		t.Fatal("ScopeFromRequest accepted credential for a different device")
	}
}

func TestRequestScopeRejectsWrongDeviceSecret(t *testing.T) {
	service := NewService(storetest.Open(t))
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("X-Beamfall-Session", "session-default")
	req.Header.Set("X-Beamfall-Device", "device-tv")
	req.Header.Set("X-Beamfall-Device-Secret", "wrong-secret")

	if _, err := service.ScopeFromRequest(context.Background(), req); err == nil {
		t.Fatal("ScopeFromRequest accepted wrong device secret")
	}
}

func TestRequestScopeRejectsPartialDeviceCredential(t *testing.T) {
	service := NewService(storetest.Open(t))
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("X-Beamfall-Session", "session-default")
	req.Header.Set("X-Beamfall-Device", "device-tv")

	if _, err := service.ScopeFromRequest(context.Background(), req); err == nil {
		t.Fatal("ScopeFromRequest accepted partial device credential")
	}
}

// bearerRequest builds a request carrying a Bearer credential, the shape a
// scoped developer key or admin API token authenticates
// with.
func bearerRequest(token string) *http.Request {
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	return req
}

// TestScopedKeyResolvesToScopeWithItsScopes proves the Bearer bfk_ path:
// a scoped developer key authenticates via VerifyScopedAPIKey
// and resolves to a Scope that carries the key's closed-vocabulary scope set,
// which per-route enforcement reads via HasAPIScope. An ingest-only key carries
// ingest and not read-catalog — the seam a route uses to let an ingest key
// trigger a scan but refuse a catalog read.
func TestScopedKeyResolvesToScopeWithItsScopes(t *testing.T) {
	st := storetest.Open(t)
	service := NewService(st)
	ctx := context.Background()
	_, key, err := st.CreateScopedAPIKey(ctx, "ingest-bot", []store.APIScope{store.ScopeIngest}, "", time.Now().UTC())
	if err != nil {
		t.Fatalf("CreateScopedAPIKey: %v", err)
	}

	scope, err := service.ScopeFromRequest(ctx, bearerRequest(key))
	if err != nil {
		t.Fatalf("ScopeFromRequest returned error: %v", err)
	}
	if !scope.IsScopedKey() {
		t.Fatal("scope is not recognized as a scoped key")
	}
	if !scope.HasAPIScope(store.ScopeIngest) {
		t.Fatal("ingest-only key lacks the ingest scope")
	}
	if scope.HasAPIScope(store.ScopeReadCatalog) {
		t.Fatal("ingest-only key must NOT carry read-catalog")
	}
	// A session or admin token carries no API scopes, so an API-scope gate
	// rejects them — the scope vocabulary is the developer-key surface only.
	sessionScope, err := service.Scope(ctx, "session-default")
	if err != nil {
		t.Fatal(err)
	}
	if sessionScope.IsScopedKey() || sessionScope.HasAPIScope(store.ScopeIngest) {
		t.Fatal("a session scope must not be treated as a scoped key")
	}
}

// TestScopedKeyRejectsInvalidAndRevoked proves a malformed, unknown, or revoked
// key never resolves a Scope (ADR-0040 §2.2 / VerifyScopedAPIKey's no-oracle
// contract): every failure path returns an error, not a partial principal.
func TestScopedKeyRejectsInvalidAndRevoked(t *testing.T) {
	st := storetest.Open(t)
	service := NewService(st)
	ctx := context.Background()

	if _, err := service.ScopeFromRequest(ctx, bearerRequest("bfk_not_a_real_key")); err == nil {
		t.Fatal("ScopeFromRequest accepted a malformed scoped key")
	}
	created, key, err := st.CreateScopedAPIKey(ctx, "soon-revoked", []store.APIScope{store.ScopeReadCatalog}, "", time.Now().UTC())
	if err != nil {
		t.Fatalf("CreateScopedAPIKey: %v", err)
	}
	if _, err := service.ScopeFromRequest(ctx, bearerRequest(key)); err != nil {
		t.Fatalf("live key rejected: %v", err)
	}
	if err := st.RevokeScopedAPIKey(ctx, created.ID); err != nil {
		t.Fatalf("RevokeScopedAPIKey: %v", err)
	}
	if _, err := service.ScopeFromRequest(ctx, bearerRequest(key)); err == nil {
		t.Fatal("ScopeFromRequest accepted a revoked scoped key")
	}
}

// TestProfileBoundScopedKeyInheritsProfileVisibility proves a Profile-bound key
// inherits exactly that Profile's Library grants — so the
// Reveal contract filters its reads (and thus its session list) to its own
// Profile, never the broader admin view. profile-managed is granted only
// library-local; an admin-scoped key (no binding) carries no Library
// restriction at all. A scoped key is never a standing Reveal.
func TestProfileBoundScopedKeyInheritsProfileVisibility(t *testing.T) {
	st := storetest.Open(t)
	service := NewService(st)
	ctx := context.Background()

	_, boundKey, err := st.CreateScopedAPIKey(ctx, "dash", []store.APIScope{store.ScopeReadSessions}, "profile-managed", time.Now().UTC())
	if err != nil {
		t.Fatalf("CreateScopedAPIKey (bound): %v", err)
	}
	bound, err := service.ScopeFromRequest(ctx, bearerRequest(boundKey))
	if err != nil {
		t.Fatalf("ScopeFromRequest (bound) returned error: %v", err)
	}
	if bound.ProfileID != "profile-managed" {
		t.Fatalf("bound key ProfileID = %q, want profile-managed", bound.ProfileID)
	}
	if got, want := bound.LibraryIDs, []store.LibraryID{"library-local"}; len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("bound key LibraryIDs = %v, want %v (only its Profile's grant)", got, want)
	}
	if bound.Revealed {
		t.Fatal("a Profile-bound scoped key must never be a standing Reveal")
	}
	// The binding travels into the store read policy: the key's session list is
	// filtered by exactly its Profile's libraries (library-archive is excluded).
	filter := bound.LibraryFilter()
	if len(filter.AllowedIDs) != 1 || filter.AllowedIDs[0] != "library-local" {
		t.Fatalf("bound key LibraryFilter.AllowedIDs = %v, want [library-local]", filter.AllowedIDs)
	}
	// A Profile-bound key is NOT the all-Libraries sentinel (H4): its visibility
	// is exactly its grant, so a zero-grant Profile fails closed.
	if bound.AllLibraries || filter.AllLibraries {
		t.Fatal("a Profile-bound scoped key must not carry the AllLibraries sentinel")
	}

	_, adminKey, err := st.CreateScopedAPIKey(ctx, "admin-dash", []store.APIScope{store.ScopeReadSessions}, "", time.Now().UTC())
	if err != nil {
		t.Fatalf("CreateScopedAPIKey (admin): %v", err)
	}
	admin, err := service.ScopeFromRequest(ctx, bearerRequest(adminKey))
	if err != nil {
		t.Fatalf("ScopeFromRequest (admin) returned error: %v", err)
	}
	if admin.ProfileID != "" {
		t.Fatalf("admin-scoped key carries a Profile binding: %q", admin.ProfileID)
	}
	if len(admin.LibraryIDs) != 0 {
		t.Fatalf("admin-scoped key carries Library restriction: %v", admin.LibraryIDs)
	}
	if admin.DeviceRole != store.DeviceRoleManager {
		t.Fatalf("admin-scoped key DeviceRole = %q, want manager-class", admin.DeviceRole)
	}
	// H4: an admin-scoped key's empty LibraryIDs means "every Library" only
	// because it carries the explicit sentinel — without it the empty grant
	// would fail closed and the admin would see nothing.
	if !admin.AllLibraries {
		t.Fatal("admin-scoped key must carry the AllLibraries sentinel")
	}
	if !admin.LibraryFilter().AllLibraries {
		t.Fatal("admin-scoped key LibraryFilter must carry the AllLibraries sentinel")
	}
}

// TestProfileBoundScopedKeyEnforcesManagedSchedule pins CORE-AUDIT-1: a
// Profile-bound scoped key shares managed schedule enforcement with sessions,
// but has no session-scoped extension grant to lift the block.
func TestProfileBoundScopedKeyEnforcesManagedSchedule(t *testing.T) {
	st := storetest.Open(t)
	ctx := context.Background()

	at := time.Date(2026, time.June, 15, 10, 0, 0, 0, time.Local) // Monday 10:00 local
	service := NewServiceWithClock(st, func() time.Time { return at })
	atMinute := at.Hour()*60 + at.Minute()
	if err := st.SetProfileAccessWindows(ctx, "profile-managed", []store.ProfileAccessWindow{
		{Weekday: int(at.Weekday()), StartMinute: 0, EndMinute: atMinute},
	}); err != nil {
		t.Fatal(err)
	}
	req, err := st.CreateExtensionRequest(ctx, store.ExtensionRequestInput{
		ProfileID:           "profile-managed",
		RequestingSessionID: "session-managed",
		TriggerSource:       "schedule",
		Now:                 at,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RespondExtensionRequest(ctx, req.ID, req.ApprovalNonce(), "profile-default", store.ExtensionApproved, 30, at); err != nil {
		t.Fatal(err)
	}
	_, key, err := st.CreateScopedAPIKey(ctx, "managed-dash", []store.APIScope{store.ScopeReadSessions}, "profile-managed", at)
	if err != nil {
		t.Fatalf("CreateScopedAPIKey: %v", err)
	}
	if _, err := service.ScopeFromRequest(ctx, bearerRequest(key)); err != ErrAccessOutsideSchedule {
		t.Fatalf("ScopeFromRequest err = %v, want ErrAccessOutsideSchedule", err)
	}
}

// TestOpsAPITokenScopeIsAllLibraries pins the H4 contract for the ops-class
// admin API token (auth.ScopeFromAPIToken) — the path with zero prior test
// coverage. Its empty LibraryIDs is the hidden-world "every Library" grant, so
// it MUST resolve the AllLibraries sentinel; without it the token would fail
// closed and every ops read would silently return nothing. It is still never a
// standing Reveal (the Reveal contract is per-session, PIN-gated).
func TestOpsAPITokenScopeIsAllLibraries(t *testing.T) {
	st := storetest.Open(t)
	service := NewService(st)
	ctx := context.Background()

	_, token, err := st.CreateAPIToken(ctx, "ops", time.Now().UTC())
	if err != nil {
		t.Fatalf("CreateAPIToken: %v", err)
	}
	scope, err := service.ScopeFromRequest(ctx, bearerRequest(token))
	if err != nil {
		t.Fatalf("ScopeFromRequest (api token) returned error: %v", err)
	}
	if scope.ProfileID != "" {
		t.Fatalf("ops API token carries a Profile binding: %q", scope.ProfileID)
	}
	if len(scope.LibraryIDs) != 0 {
		t.Fatalf("ops API token carries Library restriction: %v", scope.LibraryIDs)
	}
	if !scope.AllLibraries || !scope.LibraryFilter().AllLibraries {
		t.Fatal("ops API token must carry the AllLibraries sentinel (hidden-world, every Library)")
	}
	if scope.Revealed || scope.LibraryFilter().Revealed {
		t.Fatal("a standing ops API token must never be a standing Reveal")
	}
}

func authenticatedRequest(sessionID, deviceID, deviceSecret string) *http.Request {
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("X-Beamfall-Session", sessionID)
	req.Header.Set("X-Beamfall-Device", deviceID)
	req.Header.Set("X-Beamfall-Device-Secret", deviceSecret)
	return req
}

func TestScopeRejectsExpiredSession(t *testing.T) {
	// feature:session-lifecycle
	st := storetest.Open(t)
	err := st.EnrollDevice(
		context.Background(),
		store.Device{ID: "device-expired", Name: "Expired", Role: store.DeviceRoleViewer, SecretHash: store.HashDeviceSecret("expired-secret")},
		store.Session{
			ID:        "session-expired",
			DeviceID:  "device-expired",
			ProfileID: "profile-default",
			ExpiresAt: time.Unix(100, 0).UTC(),
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	service := NewServiceWithClock(st, func() time.Time { return time.Unix(101, 0).UTC() })

	if _, err := service.Scope(context.Background(), "session-expired"); err == nil {
		t.Fatal("Scope accepted expired session")
	}
}

// TestScopeRejectsZeroExpirySession: a session row with no expires_at must
// read as expired, not as a never-expiring credential (CORE-0556).
func TestScopeRejectsZeroExpirySession(t *testing.T) {
	// feature:session-lifecycle
	st := storetest.Open(t)
	err := st.EnrollDevice(
		context.Background(),
		store.Device{ID: "device-zero", Name: "Zero", Role: store.DeviceRoleViewer, SecretHash: store.HashDeviceSecret("zero-secret")},
		store.Session{ID: "session-zero", DeviceID: "device-zero", ProfileID: "profile-default"},
	)
	if err != nil {
		t.Fatal(err)
	}
	service := NewServiceWithClock(st, func() time.Time { return time.Unix(99, 0).UTC() })

	if _, err := service.Scope(context.Background(), "session-zero"); !errors.Is(err, store.ErrSessionExpired) {
		t.Fatalf("Scope err = %v, want ErrSessionExpired", err)
	}
	if _, err := service.ScopeFromRequest(context.Background(), authenticatedRequest("session-zero", "device-zero", "zero-secret")); !errors.Is(err, store.ErrSessionExpired) {
		t.Fatalf("ScopeFromRequest err = %v, want ErrSessionExpired", err)
	}
}

func TestScopeAcceptsUnexpiredSession(t *testing.T) {
	st := storetest.Open(t)
	err := st.EnrollDevice(
		context.Background(),
		store.Device{ID: "device-fresh", Name: "Fresh", Role: store.DeviceRoleViewer, SecretHash: store.HashDeviceSecret("fresh-secret")},
		store.Session{
			ID:        "session-fresh",
			DeviceID:  "device-fresh",
			ProfileID: "profile-default",
			ExpiresAt: time.Unix(100, 0).UTC(),
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	service := NewServiceWithClock(st, func() time.Time { return time.Unix(99, 0).UTC() })

	if _, err := service.Scope(context.Background(), "session-fresh"); err != nil {
		t.Fatalf("Scope rejected unexpired session: %v", err)
	}
}

func TestScopeRejectsBindingCycleDuringResolution(t *testing.T) {
	st := storetest.Open(t)
	ctx := t.Context()
	now := time.Unix(100, 0).UTC()
	device := store.Device{
		ID: "device-binding-cycle", Name: "Display", Role: store.DeviceRoleViewer,
		SecretHash: store.HashDeviceSecret("binding-cycle-secret"),
	}
	session := store.Session{ID: "session-binding-cycle", DeviceID: device.ID, ProfileID: "profile-default", ExpiresAt: now.Add(time.Hour)}
	if err := st.EnrollDevice(ctx, device, session); err != nil {
		t.Fatal(err)
	}
	player, err := st.CreateProfile(ctx, "Display", store.ProfilePlayer, store.LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	service := NewServiceWithClock(st, func() time.Time { return now })
	if _, err := service.Scope(ctx, session.ID); err != nil {
		t.Fatalf("fixture failed to resolve scope: %v", err)
	}
	service.now = func() time.Time {
		service.now = func() time.Time { return now }
		// The expiry check runs after reading the session and before reading
		// the Device. Advance the binding generation during that window.
		if _, err := st.SetDevicePlayerBinding(ctx, device.ID, player.ID, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ClearDevicePlayerBinding(ctx, device.ID); err != nil {
			t.Fatal(err)
		}
		return now
	}
	if _, err := service.Scope(ctx, session.ID); err == nil {
		t.Fatal("Scope paired an ended session with the new binding generation")
	}
}

func TestScopeRejectsSessionAtExpiryBoundary(t *testing.T) {
	st := storetest.Open(t)
	err := st.EnrollDevice(
		context.Background(),
		store.Device{ID: "device-boundary", Name: "Boundary", Role: store.DeviceRoleViewer, SecretHash: store.HashDeviceSecret("boundary-secret")},
		store.Session{
			ID:        "session-boundary",
			DeviceID:  "device-boundary",
			ProfileID: "profile-default",
			ExpiresAt: time.Unix(100, 0).UTC(),
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	service := NewServiceWithClock(st, func() time.Time { return time.Unix(100, 0).UTC() })

	if _, err := service.Scope(context.Background(), "session-boundary"); err == nil {
		t.Fatal("Scope accepted session at expiry boundary")
	}
}

func TestScopeResolvesCertificationCeilings(t *testing.T) {
	st := storetest.Open(t)
	service := NewService(st)
	service.SetCertificationScales(map[string][]string{
		"filmtv": {"low", "mid", "high"},
	})
	ctx := context.Background()
	if _, err := st.SetProfileCertificationCeiling(ctx, "profile-default", store.ProfileCertificationCeiling{
		PluginID: "filmtv", Ceiling: "mid", AllowUnrated: true,
	}); err != nil {
		t.Fatal(err)
	}
	// A ceiling against a plugin with no wired scale resolves fail-closed.
	if _, err := st.SetProfileCertificationCeiling(ctx, "profile-default", store.ProfileCertificationCeiling{
		PluginID: "ghost", Ceiling: "anything",
	}); err != nil {
		t.Fatal(err)
	}

	scope, err := service.ScopeFromRequest(ctx, authenticatedRequest("session-default", "device-tv", "dev-tv-secret"))
	if err != nil {
		t.Fatalf("ScopeFromRequest returned error: %v", err)
	}
	if len(scope.Certification) != 2 {
		t.Fatalf("constraints = %#v, want 2", scope.Certification)
	}
	byPlugin := map[string]store.CertificationConstraint{}
	for _, constraint := range scope.Certification {
		byPlugin[constraint.PluginID] = constraint
	}
	filmtv := byPlugin["filmtv"]
	if len(filmtv.Allowed) != 2 || filmtv.Allowed[0] != "low" || filmtv.Allowed[1] != "mid" || !filmtv.AllowUnrated {
		t.Fatalf("filmtv constraint = %#v, want allowed prefix [low mid] + AllowUnrated", filmtv)
	}
	ghost := byPlugin["ghost"]
	if len(ghost.Allowed) != 0 || ghost.AllowUnrated {
		t.Fatalf("ghost constraint = %#v, want fail-closed empty allowed set", ghost)
	}

	// The constraints travel into the store read policy.
	filter := scope.LibraryFilter()
	if len(filter.Certification) != 2 {
		t.Fatalf("LibraryFilter constraints = %#v", filter.Certification)
	}

	// A Profile with no ceilings yields no constraints.
	managed, err := service.ScopeFromRequest(ctx, authenticatedRequest("session-managed", "device-tv", "dev-tv-secret"))
	if err != nil {
		t.Fatal(err)
	}
	if len(managed.Certification) != 0 {
		t.Fatalf("unconstrained profile constraints = %#v", managed.Certification)
	}
}

// TestReauthorizeProfileScopeRebuildsFromTheCurrentProfile pins that a scope
// re-derived from a Profile's current record takes its ceilings and Library
// grants, narrows Reveal and admin for a non-adult Profile, and refuses a
// disabled or different Profile.
func TestReauthorizeProfileScopeRebuildsFromTheCurrentProfile(t *testing.T) {
	st := storetest.Open(t)
	service := NewService(st)
	service.SetCertificationScales(map[string][]string{"filmtv": {"low", "mid", "high"}})
	ctx := context.Background()
	scope, err := service.Scope(ctx, "session-default")
	if err != nil {
		t.Fatal(err)
	}
	if len(scope.Certification) != 0 {
		t.Fatalf("seed scope certification = %#v, want none", scope.Certification)
	}
	profile, err := st.Profile(ctx, scope.ProfileID)
	if err != nil {
		t.Fatal(err)
	}
	profile.CertificationCeilings = []store.ProfileCertificationCeiling{{PluginID: "filmtv", Ceiling: "low", FilterVisibility: "hide"}}
	profile.Library = []store.LibraryID{"library-other"}

	current, err := service.ReauthorizeProfileScope(ctx, scope, profile)
	if err != nil {
		t.Fatalf("ReauthorizeProfileScope: %v", err)
	}
	if len(current.Certification) != 1 || len(current.Certification[0].Allowed) != 1 || current.Certification[0].Allowed[0] != "low" {
		t.Fatalf("certification = %#v, want filmtv allowing [low]", current.Certification)
	}
	if len(current.LibraryIDs) != 1 || current.LibraryIDs[0] != "library-other" || current.SessionID != scope.SessionID {
		t.Fatalf("scope = %#v, want the Profile's current Library grant on the same session", current)
	}

	scope.Revealed, scope.Admin, scope.AdminUntil = true, true, time.Now().Add(time.Hour)
	managed := profile
	managed.Kind = store.ProfileManaged
	current, err = service.ReauthorizeProfileScope(ctx, scope, managed)
	if err != nil {
		t.Fatalf("ReauthorizeProfileScope(managed): %v", err)
	}
	if current.Revealed || current.Admin || !current.AdminUntil.IsZero() || current.Profile != store.ProfileManaged {
		t.Fatalf("managed scope = %#v, want no Reveal and no admin", current)
	}

	disabled := profile
	disabled.Disabled = true
	if _, err := service.ReauthorizeProfileScope(ctx, scope, disabled); !errors.Is(err, store.ErrProfileDisabled) {
		t.Fatalf("disabled Profile err = %v, want ErrProfileDisabled", err)
	}
	other := profile
	other.ID = "profile-other"
	if _, err := service.ReauthorizeProfileScope(ctx, scope, other); err == nil {
		t.Fatal("a different Profile re-authorized the scope")
	}
}

// TestBeginAdminSessionLocksOutAfterRepeatedFailures asserts the admin re-auth
// throttle: after the free-attempt budget of failed password
// attempts the session is locked (ErrAdminLocked), and the lane resets once the
// attempt window has elapsed. feature:admin-session
func TestBeginAdminSessionLocksOutAfterRepeatedFailures(t *testing.T) {
	st := storetest.Open(t)
	now := time.Unix(1_000_000, 0).UTC()
	if err := st.SetAdminPassword(context.Background(), "right-password", now); err != nil {
		t.Fatal(err)
	}
	clock := now
	service := NewServiceWithClock(st, func() time.Time { return clock })
	scope, err := service.ScopeFromRequest(context.Background(),
		authenticatedRequest("session-manager", "device-mac", "dev-manager-secret"))
	if err != nil {
		t.Fatal(err)
	}

	// The free-attempt budget of wrong guesses, each rejected with
	// ErrAdminPassword and not yet locked out.
	for i := 0; i < adminBackoff.FreeAttempts; i++ {
		if _, err := service.BeginAdminSession(context.Background(), scope, "wrong"); err != ErrAdminPassword {
			t.Fatalf("attempt %d err = %v, want ErrAdminPassword", i, err)
		}
	}
	// The next attempt — even with the CORRECT password — is locked out by the
	// exponential backoff that arms past the free-attempt budget.
	if _, err := service.BeginAdminSession(context.Background(), scope, "right-password"); err != ErrAdminLocked {
		t.Fatalf("post-budget err = %v, want ErrAdminLocked", err)
	}

	// After the attempt window elapses, the lane resets and the correct password
	// works again.
	clock = now.Add(adminAttemptWindow + time.Minute)
	until, err := service.BeginAdminSession(context.Background(), scope, "right-password")
	if err != nil {
		t.Fatalf("post-window err = %v, want success", err)
	}
	if !until.After(clock) {
		t.Fatalf("admin window end %v not after now %v", until, clock)
	}

	// The opened window is reflected in the resolved scope.
	adminScope, err := service.ScopeFromRequest(context.Background(),
		authenticatedRequest("session-manager", "device-mac", "dev-manager-secret"))
	if err != nil {
		t.Fatal(err)
	}
	if !adminScope.Admin {
		t.Fatal("scope.Admin false after successful admin re-auth")
	}

	// Once the admin window passes, the scope is no longer admin.
	clock = until.Add(time.Second)
	lapsed, err := service.ScopeFromRequest(context.Background(),
		authenticatedRequest("session-manager", "device-mac", "dev-manager-secret"))
	if err != nil {
		t.Fatal(err)
	}
	if lapsed.Admin {
		t.Fatal("scope.Admin still true after admin window lapsed")
	}
}

// TestBeginAdminSessionRequiresOwnerProfile pins ADR-0007 §2/§4: once an owner
// Profile is designated, only that Profile may open an Admin Session; a server
// with no owner designated falls back to admitting any adult Profile, so a
// migration can never brick Admin access. A non-owner adult is rejected with
// the same ErrAdminPassword as a bad password (no owner-identity oracle).
// feature:admin-session
func TestBeginAdminSessionRequiresOwnerProfile(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	now := time.Unix(2_000_000, 0).UTC()
	if err := st.SetAdminPassword(ctx, "right-password", now); err != nil {
		t.Fatal(err)
	}
	clock := now
	service := NewServiceWithClock(st, func() time.Time { return clock })
	scope, err := service.ScopeFromRequest(ctx,
		authenticatedRequest("session-manager", "device-mac", "dev-manager-secret"))
	if err != nil {
		t.Fatal(err)
	}

	// Lockout-safety fallback: no owner designated → any adult Profile may
	// open the window (the pre-0069 behaviour).
	if _, err := service.BeginAdminSession(ctx, scope, "right-password"); err != nil {
		t.Fatalf("no-owner fallback err = %v, want success", err)
	}

	// Designate the caller's own Profile as owner → it still works.
	if err := st.SetProfileOwner(ctx, scope.ProfileID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.BeginAdminSession(ctx, scope, "right-password"); err != nil {
		t.Fatalf("owner admin err = %v, want success", err)
	}

	// Move ownership to a different adult Profile → the caller is now denied.
	other, err := st.CreateProfile(ctx, "Other Owner", store.ProfileAdult,
		store.LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetProfileOwner(ctx, other.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.BeginAdminSession(ctx, scope, "right-password"); err != ErrAdminPassword {
		t.Fatalf("non-owner admin err = %v, want ErrAdminPassword", err)
	}
}

// TestProfileSwitchInvalidatesAdminSession pins ADR-0085's Profile-switch
// invalidation: the Admin Session window is scoped to the selected owner-adult
// Profile and must not survive rebinding the same browser session.
// feature:admin-session
func TestProfileSwitchInvalidatesAdminSession(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	now := time.Unix(2_500_000, 0).UTC()
	if err := st.SetAdminPassword(ctx, "right-password", now); err != nil {
		t.Fatal(err)
	}
	service := NewServiceWithClock(st, func() time.Time { return now })
	scope, err := service.ScopeFromRequest(ctx,
		authenticatedRequest("session-manager", "device-mac", "dev-manager-secret"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.BeginAdminSession(ctx, scope, "right-password"); err != nil {
		t.Fatalf("BeginAdminSession err = %v, want success", err)
	}
	adminScope, err := service.ScopeFromRequest(ctx,
		authenticatedRequest("session-manager", "device-mac", "dev-manager-secret"))
	if err != nil {
		t.Fatal(err)
	}
	if !adminScope.Admin || adminScope.AdminUntil.IsZero() {
		t.Fatalf("admin scope = %#v, want active Admin Session with expiry", adminScope)
	}

	if err := st.SetSessionProfile(ctx, scope.SessionID, "profile-managed"); err != nil {
		t.Fatal(err)
	}
	switched, err := service.ScopeFromRequest(ctx,
		authenticatedRequest("session-manager", "device-mac", "dev-manager-secret"))
	if err != nil {
		t.Fatal(err)
	}
	if switched.Admin || !switched.AdminUntil.IsZero() {
		t.Fatalf("admin survived Profile switch: %#v", switched)
	}
}

// TestBeginAdminSessionBackoffGrowsAndResets pins the exponential-backoff curve
// of ADR-0012 §3 on the admin re-auth lane: past the free-attempt budget the
// lockout doubles per consecutive failure, and a successful re-auth resets the
// lane to its free budget again. feature:admin-session
func TestBeginAdminSessionBackoffGrowsAndResets(t *testing.T) {
	st := storetest.Open(t)
	now := time.Unix(1_000_000, 0).UTC()
	if err := st.SetAdminPassword(context.Background(), "right-password", now); err != nil {
		t.Fatal(err)
	}
	clock := now
	service := NewServiceWithClock(st, func() time.Time { return clock })
	scope, err := service.ScopeFromRequest(context.Background(),
		authenticatedRequest("session-manager", "device-mac", "dev-manager-secret"))
	if err != nil {
		t.Fatal(err)
	}

	// failOnce drives one wrong-password attempt at the current clock and returns
	// the lockout horizon the lane reports immediately afterward (zero == open).
	failOnce := func() time.Time {
		t.Helper()
		if _, e := service.BeginAdminSession(context.Background(), scope, "wrong"); e != ErrAdminPassword && e != ErrAdminLocked {
			t.Fatalf("unexpected wrong-password err = %v", e)
		}
		until, e := st.AuthBackoffUntil(context.Background(), adminAttemptAction, adminAttemptKey(scope), clock, adminBackoff)
		if e != nil {
			t.Fatal(e)
		}
		return until
	}

	// The failures below the budget impose no lockout.
	for i := 0; i < adminBackoff.FreeAttempts-1; i++ {
		if until := failOnce(); !until.IsZero() {
			t.Fatalf("free attempt %d already locked until %v", i, until)
		}
	}

	// The budget-th failure arms BaseDelay; the next consecutive failure doubles it.
	firstLock := failOnce()
	firstDelay := firstLock.Sub(clock)
	if firstDelay <= 0 {
		t.Fatalf("first post-budget failure did not arm a lockout (delay %v)", firstDelay)
	}
	// Advance past the lockout so the next attempt is allowed to run and fail.
	clock = firstLock.Add(time.Second)
	secondLock := failOnce()
	secondDelay := secondLock.Sub(clock)
	if secondDelay <= firstDelay {
		t.Fatalf("backoff did not grow: second delay %v not greater than first %v", secondDelay, firstDelay)
	}

	// A successful re-auth resets the lane: the next failure is free again.
	clock = secondLock.Add(time.Second)
	if _, err := service.BeginAdminSession(context.Background(), scope, "right-password"); err != nil {
		t.Fatalf("re-auth after backoff err = %v, want success", err)
	}
	clock = clock.Add(time.Second)
	if until := failOnce(); !until.IsZero() {
		t.Fatalf("lane not reset after success: locked until %v", until)
	}
}

// TestManagedScopeEnforcesAccessSchedule covers the enforcement deny-path of
// the access-schedules subsystem: a managed Profile is
// refused a resolved Scope when the server-local instant falls outside its
// allowed time windows, allowed inside one, and — additive default — always
// allowed when it has no windows at all. The clock is anchored in server-local
// time so the weekday/minute the enforcement reads is deterministic.
// feature:access-schedules
func TestManagedScopeEnforcesAccessSchedule(t *testing.T) {
	st := storetest.Open(t)
	ctx := context.Background()

	// A fixed local instant: 10:00 on its weekday (minute 600). The deny window
	// is one minute that does NOT contain 600; the allow window straddles it.
	at := time.Date(2026, time.June, 15, 10, 0, 0, 0, time.Local) // a Monday, 10:00 local
	service := NewServiceWithClock(st, func() time.Time { return at })
	weekday := int(at.Weekday())
	atMinute := at.Hour()*60 + at.Minute() // 600

	// No windows: the always-allowed additive default — a managed Profile with
	// no schedule resolves exactly as before this subsystem existed.
	if _, err := service.Scope(ctx, "session-managed"); err != nil {
		t.Fatalf("Scope rejected a managed profile with no access schedule: %v", err)
	}

	// A window that excludes the current minute denies the session entirely.
	if err := st.SetProfileAccessWindows(ctx, "profile-managed", []store.ProfileAccessWindow{
		{Weekday: weekday, StartMinute: 0, EndMinute: atMinute}, // [00:00, 10:00) — excludes 10:00 (half-open)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Scope(ctx, "session-managed"); !errors.Is(err, ErrAccessOutsideSchedule) {
		t.Fatalf("outside-window Scope err = %v, want ErrAccessOutsideSchedule", err)
	}

	// A window containing the current minute admits the session.
	if err := st.SetProfileAccessWindows(ctx, "profile-managed", []store.ProfileAccessWindow{
		{Weekday: weekday, StartMinute: atMinute - 30, EndMinute: atMinute + 30}, // [09:30, 10:30)
	}); err != nil {
		t.Fatal(err)
	}
	scope, err := service.Scope(ctx, "session-managed")
	if err != nil {
		t.Fatalf("inside-window Scope rejected the session: %v", err)
	}
	if scope.ProfileID != "profile-managed" {
		t.Fatalf("ProfileID = %q, want profile-managed", scope.ProfileID)
	}

	// Clearing the schedule restores the always-allowed default.
	if err := st.SetProfileAccessWindows(ctx, "profile-managed", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Scope(ctx, "session-managed"); err != nil {
		t.Fatalf("Scope rejected after the schedule was cleared: %v", err)
	}

	// An adult Profile is never time-gated, even with the same clock — only
	// managed Profiles carry a schedule, and SetProfileAccessWindows refuses a
	// non-managed target so an adult session can never be locked out this way.
	if _, err := service.Scope(ctx, "session-managed"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Scope(ctx, "session-default"); err != nil {
		t.Fatalf("adult Scope was time-gated: %v", err)
	}
}

// TestApprovedExtensionLiftsScheduleBlock is PUSH-2 acceptance (d): an approved,
// unexpired extension grant scoped to the managed session lifts the
// access-schedule block in auth.Resolve for the granted window, and only for
// that session. ADR-0039 §2.2 — the extension is per-Session and time-bounded.
func TestApprovedExtensionLiftsScheduleBlock(t *testing.T) {
	st := storetest.Open(t)
	ctx := context.Background()

	at := time.Date(2026, time.June, 15, 10, 0, 0, 0, time.Local) // Monday 10:00 local
	service := NewServiceWithClock(st, func() time.Time { return at })
	weekday := int(at.Weekday())
	atMinute := at.Hour()*60 + at.Minute()

	// A schedule that excludes the current minute — the managed session is blocked.
	if err := st.SetProfileAccessWindows(ctx, "profile-managed", []store.ProfileAccessWindow{
		{Weekday: weekday, StartMinute: 0, EndMinute: atMinute}, // [00:00, 10:00) excludes 10:00
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Scope(ctx, "session-managed"); !errors.Is(err, ErrAccessOutsideSchedule) {
		t.Fatalf("pre-grant Scope err = %v, want ErrAccessOutsideSchedule", err)
	}

	// Raise + approve an extension scoped to session-managed, granting 30 minutes
	// from `at` — the grant window now covers `at`.
	req, err := st.CreateExtensionRequest(ctx, store.ExtensionRequestInput{
		ProfileID:           "profile-managed",
		RequestingSessionID: "session-managed",
		TriggerSource:       "schedule",
		Now:                 at,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RespondExtensionRequest(ctx, req.ID, req.ApprovalNonce(), "profile-default", store.ExtensionApproved, 30, at); err != nil {
		t.Fatal(err)
	}

	// The block is now lifted for session-managed.
	if _, err := service.Scope(ctx, "session-managed"); err != nil {
		t.Fatalf("post-approval Scope still blocked: %v", err)
	}

	// Session-scoping: a DIFFERENT managed session of the same Profile is NOT
	// lifted by this grant. Enroll a second session for profile-managed.
	// session-revoked is on a revoked device, so enrolling it may fail for device
	// reasons before the schedule check; assert via the store grant directly
	// instead: the grant is for session-managed only.
	_ = st.SetSessionProfile(ctx, "session-revoked", "profile-managed")
	granted, err := st.ActiveExtensionGrant(ctx, "profile-managed", "session-other", at)
	if err != nil {
		t.Fatal(err)
	}
	if granted {
		t.Fatal("grant for session-managed wrongly applies to a different session")
	}

	// Time-bounded: once the 30-minute grant window passes, the block resumes.
	after := NewServiceWithClock(st, func() time.Time { return at.Add(31 * time.Minute) })
	if _, err := after.Scope(ctx, "session-managed"); !errors.Is(err, ErrAccessOutsideSchedule) {
		t.Fatalf("expired-grant Scope err = %v, want ErrAccessOutsideSchedule (grant window closed)", err)
	}
}

func TestCredentialClassFollowsScopeRouting(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*http.Request)
		want  string
	}{
		{"anonymous", func(*http.Request) {}, CredentialAnonymous},
		{"admin token", func(r *http.Request) { r.Header.Set("Authorization", "Bearer bft_abc") }, CredentialAPIToken},
		{"scoped key", func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+store.ScopedKeyPrefix+"abc") }, CredentialScopedKey},
		{"session header", func(r *http.Request) { r.Header.Set("X-Beamfall-Session", "s") }, CredentialSession},
		{"session cookie", func(r *http.Request) { r.AddCookie(&http.Cookie{Name: SessionCookie, Value: "s"}) }, CredentialSession}, //nolint:gosec // test request cookie
		{"bearer wins over session", func(r *http.Request) {
			r.Header.Set("X-Beamfall-Session", "s")
			r.Header.Set("Authorization", "Bearer bft_abc")
		}, CredentialAPIToken},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, "/api/graphql", nil)
		tc.setup(req)
		if got := CredentialClass(req); got != tc.want {
			t.Fatalf("%s: CredentialClass = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestScopeResolutionNotesRefusalReasons(t *testing.T) {
	service := NewService(storetest.Open(t))
	cases := []struct {
		name string
		req  *http.Request
		want RefusalReason
	}{
		{"wrong device secret", authenticatedRequest("session-default", "device-tv", "canary-wrong-secret"), RefusalDeviceSecretInvalid},
		{"unknown session", authenticatedRequest("session-missing", "device-tv", "dev-tv-secret"), RefusalSessionInvalid},
		{"device mismatch", authenticatedRequest("session-default", "device-mac", "dev-manager-secret"), RefusalDeviceMismatch},
		{"bad admin token", func() *http.Request {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Header.Set("Authorization", "Bearer canary-token")
			return req
		}(), RefusalAPITokenInvalid},
		{"cookie without device", func() *http.Request {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.AddCookie(&http.Cookie{Name: SessionCookie, Value: "session-default"}) //nolint:gosec // test request cookie
			return req
		}(), RefusalCredentialIncomplete},
	}
	for _, tc := range cases {
		ctx := WithRefusalNote(context.Background())
		if _, err := service.ScopeFromRequest(ctx, tc.req); err == nil {
			t.Fatalf("%s: ScopeFromRequest succeeded", tc.name)
		}
		refusal, ok := RefusalFromContext(ctx)
		if !ok || refusal != (Refusal{Operation: "credential", Reason: tc.want}) {
			t.Fatalf("%s: refusal = %+v (noted %v), want credential/%s", tc.name, refusal, ok, tc.want)
		}
	}

	// A request with no credential at all is not a refusal.
	ctx := WithRefusalNote(context.Background())
	if _, err := service.ScopeFromRequest(ctx, httptest.NewRequest(http.MethodGet, "/", nil)); err == nil {
		t.Fatal("anonymous ScopeFromRequest succeeded")
	}
	if refusal, ok := RefusalFromContext(ctx); ok {
		t.Fatalf("anonymous request noted refusal %+v", refusal)
	}
}

// TestAbandonedRequestIsNotACredentialRefusal pins CORE-2166: a stream byte
// request the client aborts (a browser player cancelling a range or segment
// fetch) fails its store reads with the context's error, and that must not be
// audited as profile_unavailable or any other credential refusal. The request
// still fails, and a live request for a disabled Profile is still refused and
// noted as profile_unavailable.
func TestAbandonedRequestIsNotACredentialRefusal(t *testing.T) {
	st := storetest.Open(t)
	service := NewService(st)

	abandoned, cancel := context.WithCancel(WithRefusalNote(context.Background()))
	cancel()
	if _, err := service.Scope(abandoned, "session-managed"); err == nil {
		t.Fatal("Scope succeeded on an abandoned request")
	}
	if refusal, ok := RefusalFromContext(abandoned); ok {
		t.Fatalf("abandoned request noted refusal %+v", refusal)
	}

	// A lookup that answered is audited even when the client cancelled after
	// it answered: cancelling does not hide a refused credential.
	answered, cancelAnswered := context.WithCancel(WithRefusalNote(context.Background()))
	cancelAnswered()
	noteLookupRefusal(answered, RefusalSessionInvalid, store.ErrSessionNotFound)
	if refusal, _ := RefusalFromContext(answered); refusal != (Refusal{Operation: "credential", Reason: RefusalSessionInvalid}) {
		t.Fatalf("not-found under a cancelled context refusal = %+v, want credential/session_invalid", refusal)
	}

	disabled := true
	if _, err := st.UpdateProfileSettings(context.Background(), "profile-managed", store.ProfileSettings{Disabled: &disabled}); err != nil {
		t.Fatal(err)
	}
	live := WithRefusalNote(context.Background())
	if _, err := service.Scope(live, "session-managed"); !errors.Is(err, store.ErrProfileDisabled) {
		t.Fatalf("disabled Profile Scope err = %v, want ErrProfileDisabled", err)
	}
	if refusal, _ := RefusalFromContext(live); refusal != (Refusal{Operation: "credential", Reason: RefusalProfileUnavailable}) {
		t.Fatalf("disabled Profile refusal = %+v, want credential/profile_unavailable", refusal)
	}
}

func TestNoteRefusalKeepsFirstUnlessDecisive(t *testing.T) {
	NoteRefusal(context.Background(), "credential", RefusalSessionInvalid, false) // no note installed: no-op

	ctx := WithRefusalNote(context.Background())
	NoteRefusal(ctx, "credential", RefusalSessionInvalid, false)
	NoteRefusal(ctx, "credential", RefusalDeviceRevoked, false)
	if refusal, _ := RefusalFromContext(ctx); refusal.Reason != RefusalSessionInvalid {
		t.Fatalf("second non-decisive note replaced the first: %+v", refusal)
	}
	NoteRefusal(ctx, "admin_session", RefusalAdminLocked, true)
	NoteRefusal(ctx, "credential", RefusalDeviceRevoked, false)
	NoteRefusal(ctx, "enroll", RefusalPairingCodeInvalid, true)
	want := Refusal{Operation: "admin_session", Reason: RefusalAdminLocked, Decisive: true}
	if refusal, _ := RefusalFromContext(ctx); refusal != want {
		t.Fatalf("refusal = %+v, want %+v", refusal, want)
	}
}

func TestBeginAdminSessionNotesDecisiveRefusals(t *testing.T) {
	st := storetest.Open(t)
	now := time.Unix(1_000_000, 0).UTC()
	if err := st.SetAdminPassword(context.Background(), "right-password", now); err != nil {
		t.Fatal(err)
	}
	service := NewServiceWithClock(st, func() time.Time { return now })
	scope, err := service.ScopeFromRequest(context.Background(),
		authenticatedRequest("session-manager", "device-mac", "dev-manager-secret"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithRefusalNote(context.Background())
	if _, err := service.BeginAdminSession(ctx, scope, "wrong"); err != ErrAdminPassword {
		t.Fatalf("err = %v, want ErrAdminPassword", err)
	}
	want := Refusal{Operation: "admin_session", Reason: RefusalAdminPasswordRejected, Decisive: true}
	if refusal, _ := RefusalFromContext(ctx); refusal != want {
		t.Fatalf("refusal = %+v, want %+v", refusal, want)
	}
	for i := 1; i < adminBackoff.FreeAttempts; i++ {
		_, _ = service.BeginAdminSession(context.Background(), scope, "wrong")
	}
	ctx = WithRefusalNote(context.Background())
	if _, err := service.BeginAdminSession(ctx, scope, "right-password"); err != ErrAdminLocked {
		t.Fatalf("err = %v, want ErrAdminLocked", err)
	}
	want = Refusal{Operation: "admin_session", Reason: RefusalAdminLocked, Decisive: true}
	if refusal, _ := RefusalFromContext(ctx); refusal != want {
		t.Fatalf("refusal = %+v, want %+v", refusal, want)
	}
}

func TestIsEnrolledDeviceSession(t *testing.T) {
	cases := []struct {
		name  string
		scope Scope
		want  bool
	}{
		{"enrolled session", Scope{SessionID: "s", SessionKind: store.SessionKindEnrolled}, true},
		{"integration session", Scope{SessionID: "s", SessionKind: store.SessionKindIntegration}, false},
		{"scoped key", Scope{APIKeyID: "k"}, false},
		{"admin token", Scope{APITokenID: "t"}, false},
		{"session with key", Scope{SessionID: "s", SessionKind: store.SessionKindEnrolled, APIKeyID: "k"}, false},
		{"session with admin token", Scope{SessionID: "s", SessionKind: store.SessionKindEnrolled, APITokenID: "t"}, false},
		{"empty", Scope{}, false},
	}
	for _, tc := range cases {
		if got := tc.scope.IsEnrolledDeviceSession(); got != tc.want {
			t.Errorf("%s: IsEnrolledDeviceSession() = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestSessionAuthContextMatchesSeparateLookups(t *testing.T) {
	st := storetest.Open(t)
	ctx := t.Context()
	authCtx, err := st.SessionAuthContext(ctx, "session-manager")
	if err != nil {
		t.Fatalf("SessionAuthContext: %v", err)
	}
	wantSession, err := st.Session(ctx, "session-manager")
	if err != nil {
		t.Fatal(err)
	}
	wantDevice, err := st.Device(ctx, wantSession.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	wantProfile, err := st.Profile(ctx, wantSession.ProfileID)
	if err != nil {
		t.Fatal(err)
	}
	if !authCtx.HasDevice || !authCtx.HasProfile {
		t.Fatalf("HasDevice=%v HasProfile=%v, want both true", authCtx.HasDevice, authCtx.HasProfile)
	}
	if authCtx.Session.ID != wantSession.ID || authCtx.Session.DeviceID != wantSession.DeviceID || authCtx.Session.ProfileID != wantSession.ProfileID {
		t.Fatalf("session = %+v, want %+v", authCtx.Session, wantSession)
	}
	if authCtx.Device != wantDevice {
		t.Fatalf("device = %+v, want %+v", authCtx.Device, wantDevice)
	}
	if authCtx.Profile.ID != wantProfile.ID || len(authCtx.Profile.Library) != len(wantProfile.Library) || len(authCtx.Profile.CertificationCeilings) != len(wantProfile.CertificationCeilings) {
		t.Fatalf("profile = %+v, want %+v", authCtx.Profile, wantProfile)
	}
}

func TestRemoteOriginAndResolvedScopeNote(t *testing.T) {
	ctx := t.Context()
	if RemoteOrigin(ctx) {
		t.Fatal("RemoteOrigin(unmarked) = true, want false")
	}
	if !RemoteOrigin(WithRemoteOrigin(ctx)) {
		t.Fatal("RemoteOrigin(WithRemoteOrigin) = false, want true")
	}

	if _, ok := ResolvedScopeFromContext(ctx); ok {
		t.Fatal("ResolvedScopeFromContext(unmarked) = true, want false")
	}
	noted := WithResolvedScopeNote(ctx)
	first := Scope{SessionID: "s1", ProfileID: "p1"}
	second := Scope{SessionID: "s2", ProfileID: "p2"}
	noteResolvedScope(noted, first)
	noteResolvedScope(noted, second)
	got, ok := ResolvedScopeFromContext(noted)
	if !ok || got.SessionID != first.SessionID || got.ProfileID != first.ProfileID {
		t.Fatalf("ResolvedScopeFromContext = (%+v, %v), want (%+v, true)", got, ok, first)
	}
}

func TestScopeWithDeviceCredentialRejectsInvalidSecret(t *testing.T) {
	service := NewService(storetest.Open(t))
	ctx := WithRefusalNote(t.Context())
	if _, err := service.ScopeWithDeviceCredential(ctx, "session-revealed", "device-tv", "wrong-secret"); err == nil {
		t.Fatal("ScopeWithDeviceCredential accepted wrong device secret")
	}
	want := Refusal{Operation: "credential", Reason: RefusalDeviceSecretInvalid}
	if refusal, _ := RefusalFromContext(ctx); refusal != want {
		t.Fatalf("refusal = %+v, want %+v", refusal, want)
	}
}

func TestDeviceExpiryFirstRefusal(t *testing.T) {
	st := storetest.Open(t)
	ctx := WithRefusalNote(t.Context())
	now := time.Now().UTC()
	days := 30
	start := now.AddDate(0, 0, -31)
	if _, err := st.SetConsoleConfig(ctx, store.ConsoleConfigPatch{DeviceExpiryDays: &days}, start); err != nil {
		t.Fatal(err)
	}
	if err := st.DeviceConnection(ctx, "device-tv", start); err != nil {
		t.Fatal(err)
	}
	service := NewServiceWithClock(st, func() time.Time { return now })
	if _, err := service.ScopeFromRequest(ctx, authenticatedRequest("session-default", "device-tv", "dev-tv-secret")); !errors.Is(err, store.ErrDeviceRevoked) {
		t.Fatalf("unexpected refusal: %v", err)
	}
	if r, ok := RefusalFromContext(ctx); !ok || r.Reason != RefusalDeviceRevoked {
		t.Fatalf("missing first refusal: %+v", r)
	}
}

func TestDeviceExpiryRequiresAuthenticatedActivity(t *testing.T) {
	for _, authenticated := range []bool{false, true} {
		name := "internal lookup"
		if authenticated {
			name = "authenticated connection"
		}
		t.Run(name, func(t *testing.T) {
			st := storetest.Open(t)
			ctx := t.Context()
			now := time.Now().UTC()
			start := now.AddDate(0, 0, -29)
			days := 30
			if _, err := st.SetConsoleConfig(ctx, store.ConsoleConfigPatch{DeviceExpiryDays: &days}, start); err != nil {
				t.Fatal(err)
			}
			if err := st.DeviceConnection(ctx, "device-tv", start); err != nil {
				t.Fatal(err)
			}
			service := NewServiceWithClock(st, func() time.Time { return now })
			if authenticated {
				if _, err := service.ScopeFromRequest(ctx, authenticatedRequest("session-default", "device-tv", "dev-tv-secret")); err != nil {
					t.Fatal(err)
				}
			} else if _, err := service.Scope(ctx, "session-default"); err != nil {
				t.Fatal(err)
			}
			if err := st.ExpireIdleDevices(ctx, now.AddDate(0, 0, 2)); err != nil {
				t.Fatal(err)
			}
			device, err := st.Device(ctx, "device-tv")
			if err != nil || device.Revoked == authenticated {
				t.Fatalf("authenticated=%v revoked=%v err=%v", authenticated, device.Revoked, err)
			}
		})
	}
}
