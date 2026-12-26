package app

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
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

	dispatcher, _, _ := configuredPush(secrets, logger, PushBackendHook{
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

func TestNewPushRegistrarNeedsABackend(t *testing.T) {
	if newPushRegistrar(nil, true, push.NewDispatcher(nil)).Enabled() {
		t.Fatal("registrar enabled with config on but no delivery backend")
	}
	configured := push.NewDispatcher(map[push.PushPlatform]push.Backend{push.PlatformAPNs: nil})
	if !newPushRegistrar(nil, true, configured).Enabled() {
		t.Fatal("registrar disabled despite a configured backend")
	}
	if newPushRegistrar(nil, false, configured).Enabled() {
		t.Fatal("registrar enabled with config off")
	}
}

func TestDeviceMessageDelivery(t *testing.T) {
	st := storetest.Open(t)
	ctx := t.Context()
	recorder := make(pushRecorder, 2)
	dispatcher := push.NewDispatcher(map[push.PushPlatform]push.Backend{push.PlatformAPNs: recorder})
	registrar := pushRegistrarAdapter{dispatcher: dispatcher, registrar: newPushRegistrar(pushTokenStore{store: st}, true, dispatcher)}
	if err := registrar.Register(ctx, "device-tv", "profile-default", "fcm", "unsupported"); err == nil {
		t.Fatal("accepted unsupported platform")
	}
	for _, device := range []string{"device-tv", "device-mac"} {
		if err := registrar.Register(ctx, device, "profile-default", "apns", device+"-token"); err != nil {
			t.Fatal(err)
		}
	}
	id, err := st.SendNotification(ctx, store.SendNotificationRequest{
		Source: "device:device-tv", SessionID: "session-default", ProfileID: "profile-default", DeviceID: "device-mac",
		Title: "private", IdempotencyKey: "a",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := deliverNotifications(ctx, st, dispatcher, slog.Default()); err != nil {
		t.Fatal(err)
	}
	if len(recorder) != 1 {
		t.Fatalf("deliveries=%d", len(recorder))
	}
	d := <-recorder
	if d.token != "device-mac-token" || d.payload.Type != "message" || d.payload.EventID != id {
		t.Fatalf("unexpected delivery: %+v", d)
	}
}

func TestDeviceMessageWorkerCancellation(t *testing.T) {
	st := storetest.Open(t)
	for _, d := range []*push.Dispatcher{push.NewDispatcher(nil), push.NewDispatcher(map[push.PushPlatform]push.Backend{push.PlatformAPNs: make(pushRecorder, 1)})} {
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			notificationDeliveryWorker(st, d, slog.Default())(ctx)
		}()
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("notification workers did not stop")
		}
	}
}
