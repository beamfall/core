package streamtoken

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
)

type failingCircleSessionCache struct {
	StateStore
	err error
}

func (f failingCircleSessionCache) ShadowPrincipal(context.Context, string, string) (store.ShadowPrincipal, error) {
	return store.ShadowPrincipal{ID: "shadow-1"}, nil
}

func (f failingCircleSessionCache) CacheCircleSession(context.Context, store.CircleSessionCache) error {
	return f.err
}

func TestOpenSessionPropagatesCacheFailure(t *testing.T) {
	cacheErr := errors.New("cache write failed")
	service := NewCircleService(failingCircleSessionCache{err: cacheErr}, nil, nil, nil)
	principal, err := service.OpenSession(t.Context(), "circle-1", "remote-1", "session-1", CurrentRevision, "spki-1")
	if !errors.Is(err, cacheErr) || principal.ID != "" {
		t.Fatalf("OpenSession() returned principal %q and error %v", principal.ID, err)
	}
}

func TestShadowPrincipalUsesLiveOwnerPolicyAndOwnerClock(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir(), store.Options{SeedDevelopmentData: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetProfileOwner(ctx, "profile-default"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateCircle(ctx, "circle-1"); err != nil {
		t.Fatal(err)
	}
	principal, err := st.BindShadowPrincipal(ctx, store.BindShadowPrincipalInput{
		CircleID: "circle-1", RemoteProfileID: "remote-managed", RemoteProfileBinding: "binding-managed",
		PolicyProfileID: "profile-managed", ActorProfileID: "profile-default",
	})
	if err != nil {
		t.Fatal(err)
	}
	ownerNow := time.Date(2026, 8, 17, 10, 0, 0, 0, time.Local) // Monday, server-local.
	if err := st.SetProfileAccessWindows(ctx, "profile-managed", []store.ProfileAccessWindow{{
		Weekday: int(ownerNow.Weekday()), StartMinute: 9 * 60, EndMinute: 11 * 60,
	}}); err != nil {
		t.Fatal(err)
	}
	tokens := NewService([]byte("circle-service-test-key"), func() time.Time { return ownerNow })
	tokens.SetCircleLeaseResolver(st)
	service := NewCircleService(st, tokens, func() time.Time { return ownerNow }, nil)
	if _, err := service.OpenSession(ctx, "circle-1", "remote-managed", "session-1", CurrentRevision, "spki-1"); err != nil {
		t.Fatal(err)
	}
	authorization, err := service.Authorize(ctx, AuthorizationRequest{
		CircleID: "circle-1", CircleSessionID: "session-1", RemoteProfileID: "remote-managed",
		Operation: OperationCatalogRead, LeaseScope: CircleScopeCatalogRead,
		NegotiatedRevision: CurrentRevision, GuestServerSPKIPin: "spki-1",
	})
	if err != nil || authorization.Grant.ShadowPrincipalID != principal.ID {
		t.Fatalf("catalog authorization = %+v, %v", authorization, err)
	}
	request, err := service.CreateAccessRequest(ctx, "circle-1", "remote-managed", "media-alpha")
	if err != nil || request.ProfileID != "profile-managed" {
		t.Fatalf("access request = %+v, %v", request, err)
	}
	status, err := service.AccessRequestStatus(ctx, "circle-1", "remote-managed", request.ID)
	if err != nil || status.ID != request.ID {
		t.Fatalf("access request status = %+v, %v", status, err)
	}
	ownerNow = ownerNow.Add(2 * time.Hour)
	if _, err := service.Authorize(ctx, AuthorizationRequest{
		CircleID: "circle-1", CircleSessionID: "session-1", RemoteProfileID: "remote-managed",
		Operation: OperationCatalogRead, LeaseScope: CircleScopeCatalogRead,
		NegotiatedRevision: CurrentRevision, GuestServerSPKIPin: "spki-1",
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("owner-clock schedule denial = %v", err)
	}
}

// A managed Profile's access windows are server-local wall-clock times, as in
// auth.enforceProfileAccessSchedule: the circle policy reads them in the owner
// server's zone even though the owner clock it is handed is UTC.
func TestCirclePolicyAccessWindowsAreServerLocal(t *testing.T) {
	previous := time.Local
	time.Local = time.FixedZone("owner-local", 9*60*60)
	t.Cleanup(func() { time.Local = previous })

	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir(), store.Options{SeedDevelopmentData: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetProfileOwner(ctx, "profile-default"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateCircle(ctx, "circle-local-window"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.BindShadowPrincipal(ctx, store.BindShadowPrincipalInput{
		CircleID: "circle-local-window", RemoteProfileID: "remote-managed", RemoteProfileBinding: "binding-managed",
		PolicyProfileID: "profile-managed", ActorProfileID: "profile-default",
	}); err != nil {
		t.Fatal(err)
	}
	// 09:00-11:00 on Monday, server-local (UTC+9 here).
	if err := st.SetProfileAccessWindows(ctx, "profile-managed", []store.ProfileAccessWindow{{
		Weekday: int(time.Monday), StartMinute: 9 * 60, EndMinute: 11 * 60,
	}}); err != nil {
		t.Fatal(err)
	}
	ownerNow := time.Date(2026, 8, 17, 1, 30, 0, 0, time.UTC) // Monday 10:30 server-local.
	tokens := NewService([]byte("circle-local-window-key"), func() time.Time { return ownerNow })
	tokens.SetCircleLeaseResolver(st)
	service := NewCircleService(st, tokens, func() time.Time { return ownerNow }, nil)
	if _, err := service.OpenSession(ctx, "circle-local-window", "remote-managed", "session-1", CurrentRevision, "spki-1"); err != nil {
		t.Fatal(err)
	}
	catalogRead := AuthorizationRequest{
		CircleID: "circle-local-window", CircleSessionID: "session-1", RemoteProfileID: "remote-managed",
		Operation: OperationCatalogRead, LeaseScope: CircleScopeCatalogRead,
		NegotiatedRevision: CurrentRevision, GuestServerSPKIPin: "spki-1",
	}
	if _, err := service.Authorize(ctx, catalogRead); err != nil {
		t.Fatalf("authorization inside the server-local window (01:30 UTC = 10:30 local) = %v", err)
	}
	ownerNow = time.Date(2026, 8, 17, 10, 0, 0, 0, time.UTC) // Monday 19:00 server-local.
	if _, err := service.Authorize(ctx, catalogRead); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("authorization outside the server-local window (10:00 UTC = 19:00 local) = %v, want ErrPolicyDenied", err)
	}
}

// TestCircleOwnerClockIgnoresSkewedGuestClock supplies guest endpoints whose
// clocks are three days ahead or behind the owner. The guest clock is consumed
// only on the guest side because Circle requests carry no time input. A
// deliberate mutation wiring guest.now into NewCircleService failed with:
// "circle_service_test.go:123: owner authorization with guest clock +72h = circle policy denied".
func TestCircleOwnerClockIgnoresSkewedGuestClock(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir(), store.Options{SeedDevelopmentData: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetProfileOwner(ctx, "profile-default"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateCircle(ctx, "circle-owner-clock"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.BindShadowPrincipal(ctx, store.BindShadowPrincipalInput{
		CircleID: "circle-owner-clock", RemoteProfileID: "remote-managed", RemoteProfileBinding: "binding-managed",
		PolicyProfileID: "profile-managed", ActorProfileID: "profile-default", Revealed: false,
	}); err != nil {
		t.Fatal(err)
	}
	ownerNow := time.Date(2026, 8, 17, 10, 0, 0, 0, time.Local) // Monday, server-local.
	if err := st.SetProfileAccessWindows(ctx, "profile-managed", []store.ProfileAccessWindow{{
		Weekday: int(ownerNow.Weekday()), StartMinute: 9 * 60, EndMinute: 11 * 60,
	}}); err != nil {
		t.Fatal(err)
	}
	tokens := NewService([]byte("circle-owner-clock-test-key"), func() time.Time { return ownerNow })
	tokens.SetCircleLeaseResolver(st)
	owner := NewCircleService(st, tokens, func() time.Time { return ownerNow }, nil)

	for _, skew := range []time.Duration{-72 * time.Hour, 72 * time.Hour} {
		t.Run(skew.String(), func(t *testing.T) {
			guest := struct {
				now func() time.Time
			}{now: func() time.Time { return ownerNow.Add(skew) }}
			guestNow := guest.now()
			if guestNow.Weekday() == ownerNow.Weekday() {
				t.Fatalf("guest clock did not cross the owner schedule boundary: owner=%v guest=%v", ownerNow, guestNow)
			}
			sessionID := "session-" + skew.String()
			if _, err := owner.OpenSession(ctx, "circle-owner-clock", "remote-managed", sessionID, CurrentRevision, "spki-1"); err != nil {
				t.Fatal(err)
			}
			authorization, err := owner.Authorize(ctx, AuthorizationRequest{
				CircleID: "circle-owner-clock", CircleSessionID: sessionID, RemoteProfileID: "remote-managed",
				Operation: OperationCatalogRead, LeaseScope: CircleScopeCatalogRead,
				NegotiatedRevision: CurrentRevision, GuestServerSPKIPin: "spki-1",
			})
			if err != nil {
				t.Fatalf("owner authorization with guest clock %+dh = %v", int(skew.Hours()), err)
			}
			if !authorization.Grant.IssuedAt.Equal(ownerNow) || !authorization.Grant.ExpiresAt.Equal(ownerNow.Add(CircleLeaseTTL)) {
				t.Fatalf("lease times used guest clock %v: issued=%v expires=%v", guestNow, authorization.Grant.IssuedAt, authorization.Grant.ExpiresAt)
			}
			if _, err := owner.Authorize(ctx, AuthorizationRequest{
				CircleID: "circle-owner-clock", CircleSessionID: sessionID, RemoteProfileID: "remote-managed",
				Operation: OperationPlaybackAuthorize, LeaseScope: CircleScopeMediaStream,
				NegotiatedRevision: CurrentRevision, GuestServerSPKIPin: "spki-1", MediaID: "media-archive",
			}); !errors.Is(err, ErrMediaIneligible) {
				t.Fatalf("unrevealed playback with guest clock %+dh = %v", int(skew.Hours()), err)
			}
		})
	}
}

func TestShadowPrincipalRevealAndRevocationDestroyAuthorization(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir(), store.Options{SeedDevelopmentData: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetProfileOwner(ctx, "profile-default"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateCircle(ctx, "circle-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.BindShadowPrincipal(ctx, store.BindShadowPrincipalInput{
		CircleID: "circle-1", RemoteProfileID: "remote-adult", RemoteProfileBinding: "binding-adult",
		PolicyProfileID: "profile-default", ActorProfileID: "profile-default", Revealed: false,
	}); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 8, 18, 12, 0, 0, 0, time.UTC)
	tokens := NewService([]byte("circle-service-test-key"), func() time.Time { return now })
	tokens.SetCircleLeaseResolver(st)
	service := NewCircleService(st, tokens, func() time.Time { return now }, nil)
	principal, err := service.OpenSession(ctx, "circle-1", "remote-adult", "session-1", CurrentRevision, "spki-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Authorize(ctx, AuthorizationRequest{
		CircleID: "circle-1", CircleSessionID: "session-1", RemoteProfileID: "remote-adult",
		Operation: OperationPlaybackAuthorize, LeaseScope: CircleScopeMediaStream,
		NegotiatedRevision: CurrentRevision, GuestServerSPKIPin: "spki-1", MediaID: "media-archive",
	}); !errors.Is(err, ErrMediaIneligible) {
		t.Fatalf("unrevealed restricted playback = %v", err)
	}
	if _, err := st.RebindShadowPrincipal(ctx, store.BindShadowPrincipalInput{
		CircleID: "circle-1", RemoteProfileID: "remote-adult", RemoteProfileBinding: "binding-adult",
		PolicyProfileID: "profile-default", ActorProfileID: "profile-default", Revealed: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CircleSession(ctx, "circle-1", "session-1"); !errors.Is(err, store.ErrCircleSessionNotFound) {
		t.Fatalf("rebind retained old principal session %q: %v", principal.ID, err)
	}
	if _, err := st.RevokeCircle(ctx, "circle-1", "profile-default", now); err != nil {
		t.Fatal(err)
	}
	if _, err := service.OpenSession(ctx, "circle-1", "remote-adult", "session-2", CurrentRevision, "spki-1"); !errors.Is(err, ErrPrincipalUnresolved) {
		t.Fatalf("revoked circle reopened = %v", err)
	}
}

type circleServiceStateStub struct {
	principal     store.ShadowPrincipal
	principalErr  error
	cacheErr      error
	session       store.CircleSessionCache
	sessionErr    error
	profile       store.Profile
	profileErr    error
	windows       []store.ProfileAccessWindow
	windowsErr    error
	media         store.Media
	mediaErr      error
	gotFilter     store.LibraryFilter
	createReq     store.AccessRequest
	createReqErr  error
	accessReq     store.AccessRequest
	accessReqErr  error
	membership    store.CircleMembership
	membershipErr error
}

func (s *circleServiceStateStub) Circle(context.Context, string) (store.CircleMembership, error) {
	return s.membership, s.membershipErr
}

func (s *circleServiceStateStub) ShadowPrincipal(context.Context, string, string) (store.ShadowPrincipal, error) {
	return s.principal, s.principalErr
}

func (s *circleServiceStateStub) CacheCircleSession(context.Context, store.CircleSessionCache) error {
	return s.cacheErr
}

func (s *circleServiceStateStub) CircleSession(context.Context, string, string) (store.CircleSessionCache, error) {
	return s.session, s.sessionErr
}

func (s *circleServiceStateStub) Profile(context.Context, store.ProfileID) (store.Profile, error) {
	return s.profile, s.profileErr
}

func (s *circleServiceStateStub) ProfileAccessWindows(context.Context, store.ProfileID) ([]store.ProfileAccessWindow, error) {
	return s.windows, s.windowsErr
}

func (s *circleServiceStateStub) Media(_ context.Context, _ store.MediaID, filter store.LibraryFilter) (store.Media, error) {
	s.gotFilter = filter
	return s.media, s.mediaErr
}

func (s *circleServiceStateStub) CreateAccessRequest(context.Context, store.AccessRequestInput) (store.AccessRequest, error) {
	return s.createReq, s.createReqErr
}

func (s *circleServiceStateStub) AccessRequestByID(context.Context, string, time.Time) (store.AccessRequest, error) {
	return s.accessReq, s.accessReqErr
}

func newStubCircleState() *circleServiceStateStub {
	return &circleServiceStateStub{
		principal:  store.ShadowPrincipal{ID: "shadow-1", PolicyProfileID: "profile-1", Revealed: true},
		session:    store.CircleSessionCache{CircleID: "circle-1", SessionID: "session-1", ShadowPrincipalID: "shadow-1", NegotiatedRevision: CurrentRevision, GuestSPKIPin: "spki-1"},
		profile:    store.Profile{ID: "profile-1", Library: []store.LibraryID{"lib-1"}},
		membership: store.CircleMembership{ID: "circle-1", CredentialGeneration: 1},
		media:      store.Media{ID: "media-1"},
		createReq:  store.AccessRequest{ID: "req-1", ProfileID: "profile-1"},
		accessReq:  store.AccessRequest{ID: "req-1", ProfileID: "profile-1"},
	}
}

func TestStorePolicyEvaluateAndFilterBranches(t *testing.T) {
	now := time.Date(2026, 8, 18, 12, 0, 0, 0, time.UTC)
	principal := store.ShadowPrincipal{ID: "shadow-1", PolicyProfileID: "profile-1", Revealed: true}

	t.Run("profile lookup error denied", func(t *testing.T) {
		state := newStubCircleState()
		state.profileErr = errors.New("db error")
		policy := StorePolicy{Store: state}
		if _, err := policy.Evaluate(t.Context(), PolicyAction{Operation: OperationCatalogRead, Principal: principal, OwnerNow: now}); !errors.Is(err, ErrPolicyDenied) {
			t.Fatalf("got %v, want ErrPolicyDenied", err)
		}
	})

	t.Run("disabled profile denied", func(t *testing.T) {
		state := newStubCircleState()
		state.profile.Disabled = true
		policy := StorePolicy{Store: state}
		if _, err := policy.Evaluate(t.Context(), PolicyAction{Operation: OperationCatalogRead, Principal: principal, OwnerNow: now}); !errors.Is(err, ErrPolicyDenied) {
			t.Fatalf("got %v, want ErrPolicyDenied", err)
		}
	})

	t.Run("access window error denied", func(t *testing.T) {
		state := newStubCircleState()
		state.windowsErr = errors.New("db error")
		policy := StorePolicy{Store: state}
		if _, err := policy.Evaluate(t.Context(), PolicyAction{Operation: OperationCatalogRead, Principal: principal, OwnerNow: now}); !errors.Is(err, ErrPolicyDenied) {
			t.Fatalf("got %v, want ErrPolicyDenied", err)
		}
	})

	t.Run("playback authorize succeeds", func(t *testing.T) {
		state := newStubCircleState()
		policy := StorePolicy{Store: state}
		decision, err := policy.Evaluate(t.Context(), PolicyAction{Operation: OperationPlaybackAuthorize, Principal: principal, MediaID: "media-1", OwnerNow: now})
		if err != nil || decision.PlaybackDecision != "owner-authorized" {
			t.Fatalf("Evaluate playback = %+v, %v", decision, err)
		}
		if !state.gotFilter.PlaybackGate || !state.gotFilter.Revealed {
			t.Fatalf("unexpected library filter: %+v", state.gotFilter)
		}
	})

	t.Run("playback authorize certification resolver branches", func(t *testing.T) {
		state := newStubCircleState()
		state.profile.CertificationCeilings = []store.ProfileCertificationCeiling{{PluginID: "default", Ceiling: "13"}}

		// Missing resolver fails closed.
		policy := StorePolicy{Store: state}
		if _, err := policy.Evaluate(t.Context(), PolicyAction{Operation: OperationPlaybackAuthorize, Principal: principal, MediaID: "media-1", OwnerNow: now}); !errors.Is(err, ErrPolicyDenied) {
			t.Fatalf("missing cert resolver = %v, want ErrPolicyDenied", err)
		}

		// Resolver error fails closed.
		policy.CertificationResolver = func(context.Context, store.Profile) ([]store.CertificationConstraint, error) {
			return nil, errors.New("resolver failed")
		}
		if _, err := policy.Evaluate(t.Context(), PolicyAction{Operation: OperationPlaybackAuthorize, Principal: principal, MediaID: "media-1", OwnerNow: now}); !errors.Is(err, ErrPolicyDenied) {
			t.Fatalf("cert resolver error = %v, want ErrPolicyDenied", err)
		}

		// Resolver constraints are passed through to Media lookup.
		want := []store.CertificationConstraint{{PluginID: "default", Allowed: []string{"13"}}}
		policy.CertificationResolver = func(context.Context, store.Profile) ([]store.CertificationConstraint, error) {
			return want, nil
		}
		decision, err := policy.Evaluate(t.Context(), PolicyAction{Operation: OperationPlaybackAuthorize, Principal: principal, MediaID: "media-1", OwnerNow: now})
		if err != nil || decision.PlaybackDecision != "owner-authorized" {
			t.Fatalf("Evaluate with cert resolver = %+v, %v", decision, err)
		}
		if len(state.gotFilter.Certification) != 1 || state.gotFilter.Certification[0].PluginID != "default" || len(state.gotFilter.Certification[0].Allowed) != 1 || state.gotFilter.Certification[0].Allowed[0] != "13" {
			t.Fatalf("filter certification = %+v, want %+v", state.gotFilter.Certification, want)
		}
	})

	t.Run("create access request error denied", func(t *testing.T) {
		state := newStubCircleState()
		state.createReqErr = errors.New("insert failed")
		policy := StorePolicy{Store: state}
		if _, err := policy.Evaluate(t.Context(), PolicyAction{Operation: OperationAccessRequestCreate, Principal: principal, MediaID: "media-1", OwnerNow: now}); !errors.Is(err, ErrPolicyDenied) {
			t.Fatalf("got %v, want ErrPolicyDenied", err)
		}
	})

	t.Run("access request status error and foreign profile denied", func(t *testing.T) {
		state := newStubCircleState()
		state.accessReqErr = errors.New("not found")
		policy := StorePolicy{Store: state}
		if _, err := policy.Evaluate(t.Context(), PolicyAction{Operation: OperationAccessRequestStatus, Principal: principal, AccessRequestID: "req-1", OwnerNow: now}); !errors.Is(err, ErrPolicyDenied) {
			t.Fatalf("lookup error = %v, want ErrPolicyDenied", err)
		}

		state.accessReqErr = nil
		state.accessReq.ProfileID = "other-profile"
		if _, err := policy.Evaluate(t.Context(), PolicyAction{Operation: OperationAccessRequestStatus, Principal: principal, AccessRequestID: "req-1", OwnerNow: now}); !errors.Is(err, ErrPolicyDenied) {
			t.Fatalf("foreign profile = %v, want ErrPolicyDenied", err)
		}
	})

	t.Run("unknown operation denied", func(t *testing.T) {
		policy := StorePolicy{Store: newStubCircleState()}
		if _, err := policy.Evaluate(t.Context(), PolicyAction{Operation: Operation("unknown"), Principal: principal, OwnerNow: now}); !errors.Is(err, ErrPolicyDenied) {
			t.Fatalf("got %v, want ErrPolicyDenied", err)
		}
	})
}

func TestLeasePolicyOperationMapping(t *testing.T) {
	cases := []struct {
		op    Operation
		scope CircleLeaseScope
		want  Operation
		err   error
	}{
		{OperationCatalogRead, CircleScopeCatalogRead, OperationCatalogRead, nil},
		{OperationCatalogRead, CircleScopeMediaStream, "", ErrPolicyDenied},
		{OperationPlaybackAuthorize, CircleScopeMediaStream, OperationPlaybackAuthorize, nil},
		{OperationPlaybackAuthorize, CircleScopeCatalogRead, "", ErrPolicyDenied},
		{OperationLeaseRenew, CircleScopeCatalogRead, OperationCatalogRead, nil},
		{OperationLeaseRenew, CircleScopeMediaStream, OperationPlaybackAuthorize, nil},
		{OperationLeaseRenew, CircleLeaseScope("unknown"), "", ErrPolicyDenied},
		{OperationRevokeNotice, CircleScopeCatalogRead, "", ErrPolicyDenied},
	}
	for _, tc := range cases {
		got, err := leasePolicyOperation(tc.op, tc.scope)
		if got != tc.want || !errors.Is(err, tc.err) {
			t.Fatalf("leasePolicyOperation(%q, %q) = (%q, %v); want (%q, %v)", tc.op, tc.scope, got, err, tc.want, tc.err)
		}
	}
}

func TestCircleServiceErrorPaths(t *testing.T) {
	now := time.Date(2026, 8, 18, 12, 0, 0, 0, time.UTC)
	baseReq := AuthorizationRequest{
		CircleID: "circle-1", CircleSessionID: "session-1", RemoteProfileID: "remote-1",
		Operation: OperationCatalogRead, LeaseScope: CircleScopeCatalogRead,
		NegotiatedRevision: CurrentRevision, GuestServerSPKIPin: "spki-1",
	}

	newSvc := func(state *circleServiceStateStub, tokens *Service) *CircleService {
		return NewCircleService(state, tokens, func() time.Time { return now }, nil)
	}
	newTokens := func() *Service {
		tok := NewService([]byte("circle-service-err-key"), func() time.Time { return now })
		tok.SetCircleLeaseResolver(&circleResolverStub{})
		return tok
	}

	t.Run("authorize principal unresolved", func(t *testing.T) {
		state := newStubCircleState()
		state.principalErr = errors.New("missing")
		if _, err := newSvc(state, newTokens()).Authorize(t.Context(), baseReq); !errors.Is(err, ErrPrincipalUnresolved) {
			t.Fatalf("got %v, want ErrPrincipalUnresolved", err)
		}
	})

	t.Run("authorize session lookup error and context mismatches", func(t *testing.T) {
		for _, mutate := range []struct {
			name string
			fn   func(*circleServiceStateStub)
		}{
			{"session error", func(s *circleServiceStateStub) { s.sessionErr = errors.New("missing") }},
			{"principal mismatch", func(s *circleServiceStateStub) { s.session.ShadowPrincipalID = "other" }},
			{"revision mismatch", func(s *circleServiceStateStub) { s.session.NegotiatedRevision++ }},
			{"spki mismatch", func(s *circleServiceStateStub) { s.session.GuestSPKIPin = "other" }},
		} {
			t.Run(mutate.name, func(t *testing.T) {
				state := newStubCircleState()
				mutate.fn(state)
				if _, err := newSvc(state, newTokens()).Authorize(t.Context(), baseReq); err == nil || err.Error() != "circle lease context mismatch" {
					t.Fatalf("got %v, want circle lease context mismatch", err)
				}
			})
		}
	})

	t.Run("authorize invalid operation scope pair", func(t *testing.T) {
		state := newStubCircleState()
		req := baseReq
		req.LeaseScope = CircleScopeMediaStream
		if _, err := newSvc(state, newTokens()).Authorize(t.Context(), req); !errors.Is(err, ErrPolicyDenied) {
			t.Fatalf("got %v, want ErrPolicyDenied", err)
		}
	})

	t.Run("authorize membership lookup error", func(t *testing.T) {
		state := newStubCircleState()
		wantErr := errors.New("circle lookup failed")
		state.membershipErr = wantErr
		if _, err := newSvc(state, newTokens()).Authorize(t.Context(), baseReq); !errors.Is(err, wantErr) {
			t.Fatalf("got %v, want %v", err, wantErr)
		}
	})

	t.Run("authorize issue circle error", func(t *testing.T) {
		state := newStubCircleState()
		tokens := NewService(nil, func() time.Time { return now })
		if _, err := newSvc(state, tokens).Authorize(t.Context(), baseReq); err == nil || err.Error() != "stream token key is required" {
			t.Fatalf("got %v, want stream token key is required", err)
		}
	})

	t.Run("authorize lease renew for media stream succeeds", func(t *testing.T) {
		state := newStubCircleState()
		req := baseReq
		req.Operation = OperationLeaseRenew
		req.LeaseScope = CircleScopeMediaStream
		req.MediaID = "media-1"
		authz, err := newSvc(state, newTokens()).Authorize(t.Context(), req)
		if err != nil || authz.Grant.PlaybackDecision != "owner-authorized" || authz.Token == "" {
			t.Fatalf("Authorize lease renew = %+v, %v", authz, err)
		}
	})

	t.Run("create access request error paths", func(t *testing.T) {
		state := newStubCircleState()
		state.principalErr = errors.New("missing")
		if _, err := newSvc(state, newTokens()).CreateAccessRequest(t.Context(), "circle-1", "remote-1", "media-1"); !errors.Is(err, ErrPrincipalUnresolved) {
			t.Fatalf("principal unresolved = %v", err)
		}
		state = newStubCircleState()
		state.createReqErr = errors.New("denied")
		if _, err := newSvc(state, newTokens()).CreateAccessRequest(t.Context(), "circle-1", "remote-1", "media-1"); !errors.Is(err, ErrPolicyDenied) {
			t.Fatalf("policy denied = %v", err)
		}
	})

	t.Run("access request status error paths", func(t *testing.T) {
		state := newStubCircleState()
		state.principalErr = errors.New("missing")
		if _, err := newSvc(state, newTokens()).AccessRequestStatus(t.Context(), "circle-1", "remote-1", "req-1"); !errors.Is(err, ErrPrincipalUnresolved) {
			t.Fatalf("principal unresolved = %v", err)
		}
		state = newStubCircleState()
		state.accessReqErr = errors.New("denied")
		if _, err := newSvc(state, newTokens()).AccessRequestStatus(t.Context(), "circle-1", "remote-1", "req-1"); !errors.Is(err, ErrPolicyDenied) {
			t.Fatalf("policy denied = %v", err)
		}
	})
}
