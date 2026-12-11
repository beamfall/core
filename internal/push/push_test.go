package push

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// --- Registrar (acceptance a + d): persistence and the disabled gate ---------

// fakeTokenStore is an in-memory TokenStore so a test can assert the registrar
// persisted the token without a real DB.
type fakeTokenStore struct {
	mu   sync.Mutex
	last *TokenRecord
}

func (f *fakeTokenStore) UpsertDevicePushToken(_ context.Context, t TokenRecord) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.last = &t
	return nil
}

func TestRegistrarPersistsToken(t *testing.T) {
	store := &fakeTokenStore{}
	r := NewRegistrar(store, true)
	if !r.Enabled() {
		t.Fatal("registrar should report enabled")
	}
	err := r.Register(context.Background(), Registration{
		ProfileID: "profile-1", DeviceID: "device-1", Platform: PlatformAPNs, Token: "tok-abc",
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	if store.last == nil {
		t.Fatal("token was not persisted")
	}
	if store.last.DeviceID != "device-1" || store.last.ProfileID != "profile-1" ||
		store.last.Platform != "apns" || store.last.Token != "tok-abc" {
		t.Fatalf("persisted record mismatch: %+v", store.last)
	}
}

func TestRegistrarDisabledRefuses(t *testing.T) {
	store := &fakeTokenStore{}
	r := NewRegistrar(store, false)
	err := r.Register(context.Background(), Registration{
		ProfileID: "p", DeviceID: "d", Platform: PlatformFCM, Token: "t",
	})
	if !errors.As(err, &ErrPushDisabled{}) {
		t.Fatalf("disabled registrar should return ErrPushDisabled, got %v", err)
	}
	if store.last != nil {
		t.Fatal("disabled registrar must not persist")
	}
}

func TestRegistrarRejectsUnknownPlatform(t *testing.T) {
	store := &fakeTokenStore{}
	r := NewRegistrar(store, true)
	err := r.Register(context.Background(), Registration{
		ProfileID: "p", DeviceID: "d", Platform: PushPlatform("sms"), Token: "t",
	})
	if !errors.As(err, &ErrInvalidPlatform{}) {
		t.Fatalf("expected ErrInvalidPlatform, got %v", err)
	}
	if store.last != nil {
		t.Fatal("invalid platform must not persist")
	}
}

// --- Dispatcher dormancy (acceptance d) --------------------------------------

func TestDispatcherDormantWhenUnconfigured(t *testing.T) {
	d := NewDispatcher(nil)
	if d.Configured() {
		t.Fatal("dispatcher with no backends must report unconfigured")
	}
	err := d.SendTo(context.Background(), PlatformAPNs, "tok", Payload{Type: "x", EventID: "e"})
	if !errors.As(err, &ErrPushNotConfigured{}) {
		t.Fatalf("dormant dispatch should refuse with ErrPushNotConfigured, got %v", err)
	}
}

func TestDispatcherRoutesByPlatform(t *testing.T) {
	apns := &recordingBackend{}
	fcm := &recordingBackend{}
	d := NewDispatcher(map[PushPlatform]Backend{PlatformAPNs: apns, PlatformFCM: fcm})
	if !d.Configured() {
		t.Fatal("dispatcher with backends must report configured")
	}
	if err := d.SendTo(t.Context(), PlatformFCM, "tok-fcm", Payload{Type: "t", EventID: rand.Text()}); err != nil {
		t.Fatal(err)
	}
	if apns.calls != 0 || fcm.calls != 1 {
		t.Fatalf("expected FCM-only routing, got apns=%d fcm=%d", apns.calls, fcm.calls)
	}
	// A platform with no configured backend is honestly refused.
	err := d.SendTo(context.Background(), PlatformWebPush, "tok", Payload{Type: "t", EventID: "e"})
	if !errors.As(err, &ErrPushNotConfigured{}) {
		t.Fatalf("unconfigured platform should refuse, got %v", err)
	}
}

func TestDispatcherRejectsLegacyStructuredEventID(t *testing.T) {
	backend := &recordingBackend{}
	d := NewDispatcher(map[PushPlatform]Backend{PlatformFCM: backend})
	err := d.Fanout(t.Context(), []Target{{Platform: PlatformFCM, Token: "token"}},
		Payload{Type: "access_request", EventID: "acreq-profile-default-private-request-id"})
	if err == nil || backend.calls != 0 {
		t.Fatalf("unsafe ID: err=%v, backend calls=%d, want rejection before delivery", err, backend.calls)
	}
}

func TestDispatcherRoutesCustomRegisteredPlatform(t *testing.T) {
	customBackend := &recordingBackend{}
	const customPlatform PushPlatform = "unifiedpush"
	d := NewDispatcher(map[PushPlatform]Backend{customPlatform: customBackend})

	payload := Payload{Type: "subscription_new", EventID: rand.Text()}
	if err := d.SendTo(t.Context(), customPlatform, "up-token", payload); err != nil {
		t.Fatalf("SendTo(custom): %v", err)
	}
	if customBackend.calls != 1 {
		t.Fatalf("customBackend.calls = %d, want 1", customBackend.calls)
	}

	var invalidErr ErrInvalidPlatform
	if err := d.SendTo(t.Context(), PushPlatform("sms"), "sms-token", payload); !errors.As(err, &invalidErr) {
		t.Fatalf("SendTo(unregistered unknown) err = %v, want ErrInvalidPlatform", err)
	}

	var notConfiguredErr ErrPushNotConfigured
	if err := d.SendTo(t.Context(), PlatformAPNs, "apns-token", payload); !errors.As(err, &notConfiguredErr) || notConfiguredErr.Platform != PlatformAPNs {
		t.Fatalf("SendTo(unconfigured built-in) err = %v, want ErrPushNotConfigured{Platform: apns}", err)
	}
}

type recordingBackend struct{ calls int }

func (b *recordingBackend) Send(context.Context, string, Payload) error { b.calls++; return nil }

func TestPayloadCarriesOnlyTypeAndEventID(t *testing.T) {
	body, _ := json.Marshal(Payload{Type: "extension_request", EventID: "evt-1"})
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	if len(m) != 2 {
		t.Fatalf("payload has %d keys, want exactly 2 (type, eventId): %s", len(m), body)
	}
	if _, ok := m["type"]; !ok {
		t.Fatal("payload missing type")
	}
	if _, ok := m["eventId"]; !ok {
		t.Fatal("payload missing eventId")
	}
}

type goneBackend struct{}

func (goneBackend) Send(context.Context, string, Payload) error { return ErrPushTokenGone }

func TestFanoutRunsOnGoneForGoneTokenOnly(t *testing.T) {
	d := NewDispatcher(map[PushPlatform]Backend{PlatformAPNs: goneBackend{}, PlatformFCM: &recordingBackend{}})
	var gone atomic.Int32
	onGone := func(context.Context) { gone.Add(1) }
	_ = d.Fanout(t.Context(), []Target{
		{Platform: PlatformAPNs, Token: "a", OnGone: onGone},
		{Platform: PlatformFCM, Token: "b", OnGone: onGone},
	}, Payload{Type: "x", EventID: strings.Repeat("A", 26)})
	if gone.Load() != 1 {
		t.Fatalf("OnGone ran %d times, want 1", gone.Load())
	}
}
