package offlinepack

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// customVerifier accepts an attestation that is the challenge itself.
type customVerifier struct {
	skipRedeem bool
	revoked    bool
}

func (*customVerifier) VerifyDeviceKey(context.Context, string, []byte, []byte) error {
	return errors.New("not a registration")
}

func (v *customVerifier) VerifyRegistration(_ context.Context, _ string, _, attestation []byte, redeem ChallengeRedeemer) ([]byte, error) {
	if v.skipRedeem {
		return []byte("evidence"), nil
	}
	return []byte("evidence"), redeem(func(nonce []byte) bool { return bytes.Equal(nonce, attestation) })
}

func (v *customVerifier) CheckRegistration(_ context.Context, _ string, _, evidence []byte) error {
	if v.revoked || string(evidence) != "evidence" {
		return errors.New("revoked")
	}
	return nil
}

func TestCustomVerifierRegistersAndBuilds(t *testing.T) {
	svc, authService, _, _ := newFixture(t)
	scope := scopeFor(t, authService, "session-default")
	path := filepath.Join(t.TempDir(), "keys.json")
	key := []byte("0123456789abcdef")
	registry, err := NewVerifiedDeviceKeyRegistry(path, key)
	if err != nil {
		t.Fatal(err)
	}
	challenges := NewAttestationChallenges(nil)
	custom := &customVerifier{}
	svc.SetDeviceKeyAttestationVerifier(NewRegisteringAttestationVerifier(custom, registry, challenges))
	handler := NewHTTPHandlers(svc, authService)
	handler.SetAttestationChallenges(challenges)
	handler.SetVerifiedDeviceKeyRegistry(registry)

	device, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	public := device.PublicKey().Bytes()
	post := func(serve http.HandlerFunc, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		authenticateOfflineRequest(r)
		w := httptest.NewRecorder()
		serve(w, r)
		return w
	}
	body := func() string {
		challenge, _, err := challenges.Issue(string(scope.DeviceID), string(scope.SessionID))
		if err != nil {
			t.Fatal(err)
		}
		nonce, err := decodeBase64Flexible(challenge)
		if err != nil {
			t.Fatal(err)
		}
		return `{"publicKey":"` + base64.RawURLEncoding.EncodeToString(public) +
			`","attestation":"` + base64.RawURLEncoding.EncodeToString(nonce) + `"}`
	}
	custom.skipRedeem = true
	if w := post(handler.RegisterDeviceKey, body()); w.Code != http.StatusForbidden {
		t.Fatalf("registration without spending a challenge: %d", w.Code)
	}
	if _, ok := registry.Lookup(string(scope.DeviceID)); ok {
		t.Fatal("unverified evidence was stored")
	}
	custom.skipRedeem = false
	request := body()
	if w := post(handler.RegisterDeviceKey, request); w.Code != http.StatusOK {
		t.Fatalf("registration: %d %s", w.Code, w.Body)
	}
	if w := post(handler.RegisterDeviceKey, request); w.Code != http.StatusForbidden {
		t.Fatalf("replayed registration: %d", w.Code)
	}

	// The key is honored after a restart, subject to the verifier's re-check.
	registry, err = NewVerifiedDeviceKeyRegistry(path, key)
	if err != nil {
		t.Fatal(err)
	}
	svc.SetDeviceKeyAttestationVerifier(NewRegisteringAttestationVerifier(custom, registry, challenges))
	build := BuildPackRequest{
		TargetKind: TargetKindMedia, TargetRef: "media-alpha",
		DevicePublicKey: public, DeviceAttestation: RegisteredDeviceKeyAttestation,
	}
	custom.revoked = true
	if _, err := svc.BuildPack(t.Context(), scope, build); !errors.Is(err, ErrDeviceAttestation) {
		t.Fatalf("revoked registration: %v", err)
	}
	custom.revoked = false
	if _, err := svc.BuildPack(t.Context(), scope, build); err != nil {
		t.Fatal(err)
	}
}
