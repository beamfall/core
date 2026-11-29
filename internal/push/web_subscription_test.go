package push

import (
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"strings"
	"testing"
)

type captureSubscription struct {
	token string
}

func (b *captureSubscription) Send(_ context.Context, token string, _ Payload) error {
	b.token = token
	return nil
}

func TestProtectedWebPushSubscriptionSurvivesRestart(t *testing.T) {
	vapid, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	clientKey, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	backend := &captureSubscription{}
	makeBackend := func() *ProtectedWebPush {
		t.Helper()
		protected, err := NewProtectedWebPush(backend, vapid)
		if err != nil {
			t.Fatal(err)
		}
		return protected
	}
	sub := webPushSubscription{
		Endpoint: "https://push.example.test/subscription-private",
		P256dh:   b64url.EncodeToString(clientKey.PublicKey().Bytes()),
		Auth:     b64url.EncodeToString([]byte("fake-secret-auth")),
	}
	raw, err := json.Marshal(sub)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := makeBackend().SealSubscription(string(raw))
	if err != nil || sealed == "" || strings.Contains(sealed, sub.Endpoint) || strings.Contains(sealed, sub.Auth) {
		t.Fatalf("browser subscription protection failed: %v", err)
	}
	if err := makeBackend().Send(t.Context(), sealed, Payload{Type: "subscription-new", EventID: "opaque"}); err != nil || backend.token != string(raw) {
		t.Fatalf("stored subscription did not survive restart: %v", err)
	}
	if err := makeBackend().Send(t.Context(), string(raw), Payload{}); err == nil {
		t.Fatal("accepted unsealed subscription")
	}
	insecure := strings.Replace(string(raw), "https:", "http:", 1)
	if _, err := makeBackend().SealSubscription(insecure); err == nil {
		t.Fatal("accepted an insecure subscription endpoint")
	}
}
