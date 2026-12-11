package app

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/push"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

type pushDelivery struct {
	token   string
	payload push.Payload
}

type pushRecorder chan pushDelivery

func (r pushRecorder) Send(_ context.Context, token string, payload push.Payload) error {
	r <- pushDelivery{token: token, payload: payload}
	return nil
}

func TestSubscriptionNotificationsFanOutOnlyOpaqueEvent(t *testing.T) {
	st := storetest.Open(t)
	ctx := t.Context()
	for _, token := range []store.DevicePushToken{
		{DeviceID: "device-tv", ProfileID: "profile-default", Platform: "apns", Token: "a"},
		{DeviceID: "device-mac", ProfileID: "profile-default", Platform: "fcm", Token: "b"},
	} {
		if err := st.UpsertDevicePushToken(ctx, token); err != nil {
			t.Fatal(err)
		}
	}
	recorder := make(pushRecorder, 4)
	dispatcher := push.NewDispatcher(map[push.PushPlatform]push.Backend{push.PlatformAPNs: recorder, push.PlatformFCM: recorder})
	eventID := rand.Text()
	sendSubscriptionNotifications(ctx, st, dispatcher, slog.New(slog.NewTextHandler(io.Discard, nil)), []store.Notification{{
		ID: eventID, RecipientProfileID: "profile-default", Kind: store.NotificationSubscriptionNew,
		Title: "private title", Ref: "private media ID", MediaCount: 7,
	}})
	close(recorder)
	tokens := map[string]int{}
	for delivery := range recorder {
		tokens[delivery.token]++
		body, err := json.Marshal(delivery.payload)
		if err != nil || string(body) != `{"type":"subscription-new","eventId":"`+eventID+`"}` {
			t.Fatalf("push body=%s, err=%v", body, err)
		}
	}
	if len(tokens) != 2 || tokens["a"] != 1 || tokens["b"] != 1 {
		t.Fatalf("deliveries per device=%v", tokens)
	}
}

func TestConfiguredPushRegistersCustomBackendHook(t *testing.T) {
	recorder := make(pushRecorder, 2)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	secrets := secretFiles{dir: t.TempDir()}

	dispatcher := configuredPush("", secrets, logger, PushBackendHook{
		Platform: push.PushPlatform("unifiedpush"),
		New: func(SecretSource, *slog.Logger) (push.Backend, error) {
			return recorder, nil
		},
	})
	if !dispatcher.Configured() {
		t.Fatal("expected dispatcher with custom push backend to be configured")
	}
	eventID := rand.Text()
	payload := push.Payload{Type: string(store.NotificationSubscriptionNew), EventID: eventID}
	if err := dispatcher.Fanout(t.Context(), []push.Target{{
		Platform: push.PushPlatform("unifiedpush"),
		Token:    "up-token-1",
	}}, payload); err != nil {
		t.Fatalf("Fanout(unifiedpush): %v", err)
	}
	close(recorder)
	var delivered []pushDelivery
	for item := range recorder {
		delivered = append(delivered, item)
	}
	if len(delivered) != 1 || delivered[0].token != "up-token-1" || delivered[0].payload.EventID != eventID {
		t.Fatalf("delivered = %+v, want unifiedpush target", delivered)
	}
}

// TestConfiguredPushRoutesBuiltInPlatformsThroughProxy (CORE-4226): APNs and
// FCM go to the blind push proxy, a plugin cannot replace them, Web Push stays
// unconfigured, and a proxy URL outside policy leaves the built-ins dormant.
func TestConfiguredPushRoutesBuiltInPlatformsThroughProxy(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		if r.URL.Path == "/v1/keys" {
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"keyId": "bfpk1.1.k", "secret": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
				"expiresAt": time.Now().Add(24 * time.Hour).Unix(),
			})
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer proxy.Close()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	hijack := make(pushRecorder, 1)
	dispatcher := configuredPush(proxy.URL, secretFiles{dir: t.TempDir()}, logger, PushBackendHook{
		Platform: push.PlatformAPNs,
		New:      func(SecretSource, *slog.Logger) (push.Backend, error) { return hijack, nil },
	})
	payload := push.Payload{Type: "access_request", EventID: rand.Text()}
	apnsToken := "a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90"
	if err := dispatcher.SendTo(t.Context(), push.PlatformAPNs, apnsToken, payload); err != nil {
		t.Fatalf("SendTo(apns): %v", err)
	}
	if len(hijack) != 0 {
		t.Fatal("a plugin hook replaced the built-in APNs proxy backend")
	}
	mu.Lock()
	got := append([]string(nil), paths...)
	mu.Unlock()
	if len(got) != 2 || got[0] != "/v1/keys" || got[1] != "/v1/push/apns" {
		t.Fatalf("proxy paths = %v, want key issuance then /v1/push/apns", got)
	}
	var notConfigured push.ErrPushNotConfigured
	if err := dispatcher.SendTo(t.Context(), push.PlatformWebPush, "endpoint", payload); !errors.As(err, &notConfigured) {
		t.Fatalf("SendTo(webpush) err = %v, want ErrPushNotConfigured", err)
	}
	if configuredPush("http://push.example.test", secretFiles{dir: t.TempDir()}, logger).Configured() {
		t.Fatal("a plain-http non-loopback proxy URL configured push")
	}
}

func TestPushRegistrarAdapterRefusesWebPush(t *testing.T) {
	adapter := pushRegistrarAdapter{registrar: push.NewRegistrar(nil, true)}
	var notConfigured push.ErrPushNotConfigured
	if err := adapter.Register(t.Context(), "device", "profile", "webpush", "https://push.example.test/sub"); !errors.As(err, &notConfigured) {
		t.Fatalf("Register(webpush) err = %v, want ErrPushNotConfigured", err)
	}
}
