package streamtoken

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

func TestIssueAndVerify(t *testing.T) {
	now := time.Unix(100, 0).UTC()
	service := NewService([]byte("test-key"), func() time.Time { return now })
	scope := auth.Scope{DeviceID: "device-tv", SessionID: "session-default", ProfileID: "profile-default"}

	token, err := service.Issue(context.Background(), Grant{
		Target:    TargetMediaDirect,
		MediaID:   "media-alpha",
		DeviceID:  scope.DeviceID,
		SessionID: scope.SessionID,
		ProfileID: scope.ProfileID,
		ExpiresAt: now.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("Issue returned error: %v", err)
	}

	grant, err := service.Verify(token, TargetMediaDirect, scope)
	if err != nil {
		t.Fatalf("Verify returned error: %v", err)
	}
	if grant.MediaID != "media-alpha" {
		t.Fatalf("MediaID = %q, want media-alpha", grant.MediaID)
	}
}

func TestAuthenticatedGrantValidatesMACOnceAndFailsClosed(t *testing.T) {
	now := time.Unix(100, 0).UTC()
	service := NewService([]byte("test-key"), func() time.Time { return now })
	scope := auth.Scope{DeviceID: "device-tv", SessionID: "session-default", ProfileID: "profile-default"}
	token, err := service.Issue(context.Background(), Grant{
		Target: TargetMediaDirect, MediaID: "media-alpha", DeviceID: scope.DeviceID,
		SessionID: scope.SessionID, ProfileID: scope.ProfileID, ExpiresAt: now.Add(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}

	validations := 0
	service.validateMAC = func(payload, signature []byte) bool {
		validations++
		return hmac.Equal(signature, service.sign(payload))
	}
	authenticated, err := service.Authenticate(token, TargetMediaDirect)
	if err != nil {
		t.Fatalf("Authenticate returned error: %v", err)
	}
	if _, err := service.VerifyAuthenticated(t.Context(), authenticated, scope); err != nil {
		t.Fatalf("VerifyAuthenticated returned error: %v", err)
	}
	if validations != 1 {
		t.Fatalf("MAC validations = %d, want exactly 1", validations)
	}

	if _, err := service.VerifyAuthenticated(t.Context(), AuthenticatedGrant{}, scope); err == nil {
		t.Fatal("VerifyAuthenticated accepted a zero/fabricated grant")
	}
	other := NewService([]byte("test-key"), func() time.Time { return now })
	if _, err := other.VerifyAuthenticated(t.Context(), authenticated, scope); err == nil {
		t.Fatal("VerifyAuthenticated accepted a cross-service grant")
	}
}

func TestIssueClampsRequestedTTL(t *testing.T) {
	now := time.Unix(100, 0).UTC()
	service := NewService([]byte("test-key"), func() time.Time { return now })
	grant := Grant{
		Target:    TargetMediaDirect,
		MediaID:   "media-alpha",
		DeviceID:  "device-tv",
		SessionID: "session-default",
		ProfileID: "profile-default",
		ExpiresAt: now.Add(100 * 365 * 24 * time.Hour),
	}

	token, err := service.Issue(context.Background(), grant)
	if err != nil {
		t.Fatalf("Issue enormous requested TTL returned error: %v", err)
	}
	signed, err := service.UnverifiedGrant(token, TargetMediaDirect)
	if err != nil {
		t.Fatalf("UnverifiedGrant: %v", err)
	}
	if want := now.Add(MaxStreamTokenTTL); !signed.ExpiresAt.Equal(want) {
		t.Fatalf("signed expiry = %s, want capped expiry %s", signed.ExpiresAt, want)
	}
}

func TestVerifyRejectsEmptySigningKey(t *testing.T) {
	now := time.Unix(100, 0).UTC()
	service := NewService(nil, func() time.Time { return now })
	payload, err := json.Marshal(Grant{
		Target:    TargetMediaDirect,
		MediaID:   "media-alpha",
		DeviceID:  "device-tv",
		SessionID: "session-default",
		ProfileID: "profile-default",
		ExpiresAt: now.Add(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	token := encode(payload) + "." + encode(service.sign(payload))
	if _, err := service.UnverifiedGrant(token, TargetMediaDirect); err == nil {
		t.Fatal("verification accepted a token signed with an empty key")
	}
}

func TestVerifyRejectsScopeMismatch(t *testing.T) {
	now := time.Unix(100, 0).UTC()
	service := NewService([]byte("test-key"), func() time.Time { return now })

	token, err := service.Issue(context.Background(), Grant{
		Target:    TargetMediaDirect,
		MediaID:   "media-alpha",
		DeviceID:  "device-tv",
		SessionID: "session-revealed",
		ProfileID: "profile-default",
		ExpiresAt: now.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("Issue returned error: %v", err)
	}

	_, err = service.Verify(token, TargetMediaDirect, auth.Scope{
		DeviceID:  "device-tv",
		SessionID: "session-default",
		ProfileID: "profile-default",
	})
	if err == nil {
		t.Fatal("Verify accepted mismatched scope")
	}
}

func TestVerifyRejectsExpiredToken(t *testing.T) {
	now := time.Unix(100, 0).UTC()
	service := NewService([]byte("test-key"), func() time.Time { return now })
	scope := auth.Scope{DeviceID: "device-tv", SessionID: "session-default", ProfileID: "profile-default"}

	token, err := service.Issue(context.Background(), Grant{
		Target:    TargetMediaDirect,
		MediaID:   "media-alpha",
		DeviceID:  scope.DeviceID,
		SessionID: scope.SessionID,
		ProfileID: scope.ProfileID,
		ExpiresAt: now.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("Issue returned error: %v", err)
	}

	later := NewService([]byte("test-key"), func() time.Time { return now.Add(2 * time.Minute) })
	if _, err := later.Verify(token, TargetMediaDirect, scope); err == nil {
		t.Fatal("Verify accepted expired token")
	}
}

func TestVerifyUnrestrictedTokenSurvivesRelock(t *testing.T) {
	now := time.Unix(100, 0).UTC()
	service := NewService([]byte("test-key"), func() time.Time { return now })

	// Issued while the session happened to be revealed; the target media is
	// NOT in a restricted Library, so a later relock must not kill it.
	token, err := service.Issue(context.Background(), Grant{
		Target:     TargetMediaDirect,
		MediaID:    "media-alpha",
		DeviceID:   "device-tv",
		SessionID:  "session-default",
		ProfileID:  "profile-default",
		Restricted: false,
		ExpiresAt:  now.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("Issue returned error: %v", err)
	}

	relocked := auth.Scope{
		DeviceID:  "device-tv",
		SessionID: "session-default",
		ProfileID: "profile-default",
		Revealed:  false,
	}
	if _, err := service.Verify(token, TargetMediaDirect, relocked); err != nil {
		t.Fatalf("Verify rejected unrestricted token after relock: %v", err)
	}
}

func TestVerifyRestrictedTokenDiesOnRelock(t *testing.T) {
	// feature:relock
	now := time.Unix(100, 0).UTC()
	service := NewService([]byte("test-key"), func() time.Time { return now })

	token, err := service.Issue(context.Background(), Grant{
		Target:     TargetMediaDirect,
		MediaID:    "media-archive",
		DeviceID:   "device-tv",
		SessionID:  "session-default",
		ProfileID:  "profile-default",
		Restricted: true,
		ExpiresAt:  now.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("Issue returned error: %v", err)
	}

	revealed := auth.Scope{
		DeviceID:  "device-tv",
		SessionID: "session-default",
		ProfileID: "profile-default",
		Revealed:  true,
	}
	if _, err := service.Verify(token, TargetMediaDirect, revealed); err != nil {
		t.Fatalf("Verify rejected restricted token for revealed session: %v", err)
	}

	relocked := revealed
	relocked.Revealed = false
	if _, err := service.Verify(token, TargetMediaDirect, relocked); err == nil {
		t.Fatal("Verify accepted restricted token after relock")
	}
}

func TestVerifyRejectsTamperedToken(t *testing.T) {
	now := time.Unix(100, 0).UTC()
	service := NewService([]byte("test-key"), func() time.Time { return now })
	scope := auth.Scope{DeviceID: "device-tv", SessionID: "session-default", ProfileID: "profile-default"}

	token, err := service.Issue(context.Background(), Grant{
		Target:    TargetMediaDirect,
		MediaID:   "media-alpha",
		DeviceID:  scope.DeviceID,
		SessionID: scope.SessionID,
		ProfileID: scope.ProfileID,
		ExpiresAt: now.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("Issue returned error: %v", err)
	}

	if _, err := service.Verify(token+"x", TargetMediaDirect, scope); err == nil {
		t.Fatal("Verify accepted tampered token")
	}
}

// TestVerifyRejectsProfileMismatch verifies that a Stream Token issued for
// one Profile is rejected when presented by a different Profile's session.
// This is the profile-mismatch case: the same device and
// session credentials are used, but the ProfileID in the token's Grant does
// not match the ProfileID in the verifying scope.
//
// Without this check, a token issued for profile-default could be replayed
// by any session that happens to share the same device, bypassing the
// per-Profile scope constraint that Verify enforces (streamtoken.go line
// "grant.ProfileID != scope.ProfileID" within the scope-mismatch guard).
// The test fails if the ProfileID binding in Verify is removed or relaxed.
func TestVerifyRejectsProfileMismatch(t *testing.T) {
	now := time.Unix(100, 0).UTC()
	service := NewService([]byte("test-key"), func() time.Time { return now })

	// Issue a token for profile-default on a known device+session.
	token, err := service.Issue(context.Background(), Grant{
		Target:    TargetMediaDirect,
		MediaID:   "media-alpha",
		DeviceID:  "device-tv",
		SessionID: "session-default",
		ProfileID: "profile-default",
		ExpiresAt: now.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}

	// Verify as a DIFFERENT Profile on the SAME device — a profile switch
	// scenario where the session is not refreshed. The grant carries
	// profile-default; the verifying scope carries profile-managed. This
	// must be rejected: a token is strictly scoped to the Profile it was
	// issued for.
	mismatchedScope := auth.Scope{
		DeviceID:  "device-tv",
		SessionID: "session-default",
		ProfileID: "profile-managed", // different profile
	}
	if _, err := service.Verify(token, TargetMediaDirect, mismatchedScope); err == nil {
		t.Fatal("Verify accepted token for a different Profile (profile mismatch must be rejected)")
	}
}

// TestVerifyAcceptsMatchingProfileScope verifies the positive path for
// ProfileID binding: a token verified against the exact scope it was issued
// for (same device, session, and profile) succeeds without error.
// This confirms TestVerifyRejectsProfileMismatch is not vacuously failing.
func TestVerifyAcceptsMatchingProfileScope(t *testing.T) {
	now := time.Unix(100, 0).UTC()
	service := NewService([]byte("test-key"), func() time.Time { return now })
	scope := auth.Scope{
		DeviceID:  "device-tv",
		SessionID: "session-default",
		ProfileID: "profile-default",
	}

	token, err := service.Issue(context.Background(), Grant{
		Target:    TargetMediaDirect,
		MediaID:   "media-alpha",
		DeviceID:  scope.DeviceID,
		SessionID: scope.SessionID,
		ProfileID: scope.ProfileID,
		ExpiresAt: now.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}

	if _, err := service.Verify(token, TargetMediaDirect, scope); err != nil {
		t.Fatalf("Verify rejected a correctly scoped token: %v", err)
	}
}

type recordingLedger struct {
	calls    int
	mediaID  store.MediaID
	returned error
}

func (r *recordingLedger) RecordStreamToken(_ context.Context, _ store.SessionID, _ store.ProfileID, _ store.DeviceID, _ string, mediaID store.MediaID, _ bool, _ time.Time) error {
	r.calls++
	r.mediaID = mediaID
	return r.returned
}

func TestIssueRecordsGrantInTransparencyLedger(t *testing.T) {
	now := time.Unix(100, 0).UTC()
	service := NewService([]byte("test-key"), func() time.Time { return now })
	ledger := &recordingLedger{returned: errors.New("ledger down")}
	service.SetRecorder(ledger)

	token, err := service.Issue(context.Background(), Grant{
		Target:    TargetMediaDirect,
		MediaID:   "media-alpha",
		DeviceID:  "device-tv",
		SessionID: "session-default",
		ProfileID: "profile-default",
		ExpiresAt: now.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("Issue must not fail on a ledger error (best-effort record): %v", err)
	}
	if token == "" {
		t.Fatal("Issue returned an empty token")
	}
	if ledger.calls != 1 {
		t.Fatalf("recorder calls = %d, want 1", ledger.calls)
	}
	if ledger.mediaID != "media-alpha" {
		t.Fatalf("recorded mediaID = %q, want media-alpha", ledger.mediaID)
	}
}

// HasResolvedProfileCapability is the byte layer's only check that a
// receiver-bound grant carries a real capability fingerprint, so every
// rejection branch is asserted here: a receiver-bound grant that slipped
// through with a malformed identity would be treated as verified.
func TestHasResolvedProfileCapability(t *testing.T) {
	for _, tc := range []struct {
		name       string
		capability string
		want       bool
	}{
		{"well-formed fingerprint", "a45a2c8967c816a5", true},
		{"absent", "", false},
		{"too short", "a45a2c8967c816a", false},
		{"too long", "a45a2c8967c816a55", false},
		{"uppercase hex", "A45A2C8967C816A5", false},
		{"non-hex characters", "zzzzzzzzzzzzzzzz", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			grant := Grant{ProfileCapability: tc.capability}
			if got := grant.HasResolvedProfileCapability(); got != tc.want {
				t.Fatalf("HasResolvedProfileCapability(%q) = %v, want %v", tc.capability, got, tc.want)
			}
		})
	}
}

type fakeGenerations struct {
	generation []byte
	err        error
}

func (f *fakeGenerations) StreamTokenGeneration(context.Context, store.SessionID, store.ProfileID, store.DeviceID, bool) ([]byte, error) {
	return f.generation, f.err
}

type fakePlaybackGrants struct {
	active bool
	err    error
	got    store.PlaybackGrant
}

func (f *fakePlaybackGrants) PlayerPlaybackGrantActive(_ context.Context, grant store.PlaybackGrant, _ time.Time) (bool, error) {
	f.got = grant
	return f.active, f.err
}

func generationTestGrant(now time.Time, restricted bool) Grant {
	return Grant{
		Target:     TargetMediaDirect,
		MediaID:    "media-alpha",
		DeviceID:   "device-tv",
		SessionID:  "session-default",
		ProfileID:  "profile-default",
		Restricted: restricted,
		ExpiresAt:  now.Add(time.Minute),
	}
}

func TestGenerationBoundTokenEndsWhenGenerationChanges(t *testing.T) {
	now := time.Unix(100, 0).UTC()
	service := NewService([]byte("test-key"), func() time.Time { return now })
	generations := &fakeGenerations{generation: []byte("0123456789abcdef")}
	service.SetStreamGenerationResolver(generations)
	scope := auth.Scope{DeviceID: "device-tv", SessionID: "session-default", ProfileID: "profile-default", Revealed: true}

	token, err := service.Issue(context.Background(), generationTestGrant(now, true))
	if err != nil {
		t.Fatalf("Issue returned error: %v", err)
	}
	if _, err := service.Verify(token, TargetMediaDirect, scope); err != nil {
		t.Fatalf("Verify rejected bound token: %v", err)
	}

	generations.generation = []byte("fedcba9876543210")
	if _, err := service.Verify(token, TargetMediaDirect, scope); err == nil {
		t.Fatal("Verify accepted token after its generation changed")
	}
	generations.generation, generations.err = []byte("0123456789abcdef"), errors.New("store down")
	if _, err := service.Verify(token, TargetMediaDirect, scope); err == nil {
		t.Fatal("Verify accepted token when the generation lookup failed")
	}

	// A service without a resolver refuses a bound token.
	unbound := NewService([]byte("test-key"), func() time.Time { return now })
	if _, err := unbound.Verify(token, TargetMediaDirect, scope); err == nil {
		t.Fatal("unbound service accepted a generation-bound token")
	}
}

func TestGenerationBoundTokenRejectsTamperedGeneration(t *testing.T) {
	now := time.Unix(100, 0).UTC()
	service := NewService([]byte("test-key"), func() time.Time { return now })
	service.SetStreamGenerationResolver(&fakeGenerations{generation: []byte("0123456789abcdef")})

	token, err := service.Issue(context.Background(), generationTestGrant(now, false))
	if err != nil {
		t.Fatalf("Issue returned error: %v", err)
	}
	parts := strings.Split(token, ".")
	signature, err := decode(parts[1])
	if err != nil {
		t.Fatalf("decode signature: %v", err)
	}
	if len(signature) != sha256.Size+streamGenerationSize {
		t.Fatalf("signature length = %d, want MAC plus generation", len(signature))
	}
	signature[len(signature)-1] ^= 0xff
	if _, err := service.Authenticate(parts[0]+"."+encode(signature), TargetMediaDirect); err == nil {
		t.Fatal("Authenticate accepted a token with a tampered generation")
	}
}

func TestIssueRefusesInvalidGeneration(t *testing.T) {
	now := time.Unix(100, 0).UTC()
	for name, generations := range map[string]*fakeGenerations{
		"lookup error":            {err: errors.New("store down")},
		"restricted no binding":   {},
		"wrong generation length": {generation: []byte("short")},
	} {
		t.Run(name, func(t *testing.T) {
			service := NewService([]byte("test-key"), func() time.Time { return now })
			service.SetStreamGenerationResolver(generations)
			if _, err := service.Issue(context.Background(), generationTestGrant(now, true)); err == nil {
				t.Fatal("Issue accepted an invalid session binding")
			}
		})
	}

	// Unrestricted grants without a generation still sign unbound.
	service := NewService([]byte("test-key"), func() time.Time { return now })
	service.SetStreamGenerationResolver(&fakeGenerations{})
	token, err := service.Issue(context.Background(), generationTestGrant(now, false))
	if err != nil {
		t.Fatalf("Issue returned error: %v", err)
	}
	scope := auth.Scope{DeviceID: "device-tv", SessionID: "session-default", ProfileID: "profile-default"}
	if _, err := service.Verify(token, TargetMediaDirect, scope); err != nil {
		t.Fatalf("Verify rejected unbound token: %v", err)
	}
}

func TestVerifyChecksPlaybackGrantLedger(t *testing.T) {
	now := time.Unix(100, 0).UTC()
	scope := auth.Scope{DeviceID: "device-tv", SessionID: "session-default", ProfileID: "profile-default", PlayerBindingGeneration: 7}
	grant := generationTestGrant(now, false)
	grant.GrantID = "grant-1"

	service := NewService([]byte("test-key"), func() time.Time { return now })
	token, err := service.Issue(context.Background(), grant)
	if err != nil {
		t.Fatalf("Issue returned error: %v", err)
	}
	if _, err := service.Verify(token, TargetMediaDirect, scope); err == nil {
		t.Fatal("Verify accepted a player grant without a ledger")
	}

	ledger := &fakePlaybackGrants{active: true}
	service.SetPlaybackGrantResolver(ledger)
	if _, err := service.Verify(token, TargetMediaDirect, scope); err != nil {
		t.Fatalf("Verify rejected an active player grant: %v", err)
	}
	if ledger.got.GrantID != "grant-1" || ledger.got.MediaID != "media-alpha" || ledger.got.PlayerBindingGeneration != 7 {
		t.Fatalf("ledger lookup = %+v", ledger.got)
	}

	ledger.active = false
	if _, err := service.Verify(token, TargetMediaDirect, scope); err == nil {
		t.Fatal("Verify accepted an inactive player grant")
	}
	ledger.active, ledger.err = true, errors.New("store down")
	if _, err := service.Verify(token, TargetMediaDirect, scope); err == nil {
		t.Fatal("Verify accepted a player grant when the ledger lookup failed")
	}
}

func TestVerifyAuthenticatedRejectsForeignProof(t *testing.T) {
	now := time.Unix(100, 0).UTC()
	issuer := NewService([]byte("test-key"), func() time.Time { return now })
	token, err := issuer.Issue(context.Background(), generationTestGrant(now, false))
	if err != nil {
		t.Fatalf("Issue returned error: %v", err)
	}
	authenticated, err := issuer.Authenticate(token, TargetMediaDirect)
	if err != nil {
		t.Fatalf("Authenticate returned error: %v", err)
	}
	other := NewService([]byte("test-key"), func() time.Time { return now })
	scope := auth.Scope{DeviceID: "device-tv", SessionID: "session-default", ProfileID: "profile-default"}
	if _, err := other.VerifyAuthenticated(context.Background(), authenticated, scope); err == nil {
		t.Fatal("VerifyAuthenticated accepted a proof from another service")
	}
	if _, err := issuer.VerifyAuthenticated(context.Background(), AuthenticatedGrant{}, scope); err == nil {
		t.Fatal("VerifyAuthenticated accepted a zero proof")
	}
}

func TestLiveRenditionReadsOnlyLiveGrants(t *testing.T) {
	live := Grant{Target: TargetMediaLive}.WithLiveRendition("h264")
	if got := live.LiveRendition(); got != "h264" {
		t.Fatalf("live rendition = %q", got)
	}
	hls := Grant{Target: TargetMediaHLS, FileFingerprint: "h264"}
	if got := hls.LiveRendition(); got != "" {
		t.Fatalf("non-live grant rendition = %q, want empty", got)
	}
}

func TestNewServiceDefaultsClock(t *testing.T) {
	service := NewService([]byte("test-key"), nil)
	if service.now == nil {
		t.Fatal("NewService with nil clock left now nil")
	}
	token, err := service.Issue(t.Context(), Grant{
		Target:    TargetMediaDirect,
		MediaID:   "media-alpha",
		DeviceID:  "device-tv",
		SessionID: "session-default",
		ProfileID: "profile-default",
		ExpiresAt: time.Now().Add(time.Minute),
	})
	if err != nil || token == "" {
		t.Fatalf("Issue with default clock = %q, %v", token, err)
	}
}

func TestPrepareIssueRejectsInvalidGrantsAndBounds(t *testing.T) {
	now := time.Unix(100, 0).UTC()
	base := Grant{
		Target:    TargetMediaDirect,
		MediaID:   "media-alpha",
		DeviceID:  "device-tv",
		SessionID: "session-default",
		ProfileID: "profile-default",
		ExpiresAt: now.Add(time.Minute),
	}

	noKey := NewService(nil, func() time.Time { return now })
	if _, _, err := noKey.PrepareIssue(t.Context(), base); err == nil || err.Error() != "stream token key is required" {
		t.Fatalf("empty key error = %v", err)
	}

	service := NewService([]byte("test-key"), func() time.Time { return now })
	for _, tc := range []struct {
		name string
		edit func(*Grant)
		want string
	}{
		{"unknown target", func(g *Grant) { g.Target = Target("unknown") }, "stream token grant is incomplete"},
		{"empty media", func(g *Grant) { g.MediaID = "" }, "stream token grant is incomplete"},
		{"empty device", func(g *Grant) { g.DeviceID = "" }, "stream token grant is incomplete"},
		{"empty session", func(g *Grant) { g.SessionID = "" }, "stream token grant is incomplete"},
		{"empty profile", func(g *Grant) { g.ProfileID = "" }, "stream token grant is incomplete"},
		{"expiry at now", func(g *Grant) { g.ExpiresAt = now }, "stream token expiry must be in the future"},
		{"expiry in past", func(g *Grant) { g.ExpiresAt = now.Add(-time.Nanosecond) }, "stream token expiry must be in the future"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := base
			tc.edit(&g)
			if _, _, err := service.PrepareIssue(t.Context(), g); err == nil || err.Error() != tc.want {
				t.Fatalf("PrepareIssue() error = %v, want %q", err, tc.want)
			}
		})
	}

	t.Run("non-finite tempo fails marshal", func(t *testing.T) {
		g := base
		g.Tempo = math.NaN()
		if _, _, err := service.PrepareIssue(t.Context(), g); err == nil {
			t.Fatal("PrepareIssue accepted NaN tempo")
		}
	})

	t.Run("exact MaxStreamTokenTTL preserved", func(t *testing.T) {
		g := base
		g.ExpiresAt = now.Add(MaxStreamTokenTTL)
		token, err := service.Issue(t.Context(), g)
		if err != nil {
			t.Fatal(err)
		}
		signed, err := service.UnverifiedGrant(token, TargetMediaDirect)
		if err != nil {
			t.Fatal(err)
		}
		if !signed.ExpiresAt.Equal(g.ExpiresAt) {
			t.Fatalf("expiry = %s, want %s", signed.ExpiresAt, g.ExpiresAt)
		}
	})
}

func TestAuthenticateRejectsMalformedPayloadTargetAndExpiry(t *testing.T) {
	now := time.Unix(100, 0).UTC()
	service := NewService([]byte("test-key"), func() time.Time { return now })
	signPayload := func(payload []byte) string {
		return encode(payload) + "." + encode(service.sign(payload))
	}

	invalidJSON := signPayload([]byte(`{not-json`))
	wrongTarget, err := json.Marshal(generationTestGrant(now, false))
	if err != nil {
		t.Fatal(err)
	}
	unknownTarget, err := json.Marshal(Grant{
		Target:    Target("unknown"),
		MediaID:   "media-alpha",
		DeviceID:  "device-tv",
		SessionID: "session-default",
		ProfileID: "profile-default",
		ExpiresAt: now.Add(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	emptyMedia, err := json.Marshal(Grant{
		Target:    TargetMediaDirect,
		DeviceID:  "device-tv",
		SessionID: "session-default",
		ProfileID: "profile-default",
		ExpiresAt: now.Add(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	expiringNow, err := json.Marshal(Grant{
		Target:    TargetMediaDirect,
		MediaID:   "media-alpha",
		DeviceID:  "device-tv",
		SessionID: "session-default",
		ProfileID: "profile-default",
		ExpiresAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name   string
		token  string
		target Target
		want   string
	}{
		{"no separator", "not-a-token", TargetMediaDirect, "invalid stream token"},
		{"too many segments", "a.b.c", TargetMediaDirect, "invalid stream token"},
		{"invalid payload base64", "%.AA", TargetMediaDirect, "invalid stream token payload"},
		{"invalid signature base64", "AA.%", TargetMediaDirect, "invalid stream token signature"},
		{"invalid json payload", invalidJSON, TargetMediaDirect, "invalid stream token payload"},
		{"target mismatch", signPayload(wrongTarget), TargetMediaHLS, "stream token target mismatch"},
		{"unknown target", signPayload(unknownTarget), Target("unknown"), "stream token target/subject mismatch"},
		{"empty mediaID", signPayload(emptyMedia), TargetMediaDirect, "stream token target/subject mismatch"},
		{"expires exactly at now", signPayload(expiringNow), TargetMediaDirect, "stream token expired"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := service.Authenticate(tc.token, tc.target); err == nil || err.Error() != tc.want {
				t.Fatalf("Authenticate() error = %v, want %q", err, tc.want)
			}
		})
	}
}
