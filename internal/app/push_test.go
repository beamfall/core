package app

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"testing"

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

func TestPushRegistrationOperationalNeedsABackend(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	none, _, _ := configuredPush(secretFiles{dir: t.TempDir()}, logger)
	if pushRegistrationOperational(true, none) {
		t.Fatal("push enabled with no backend must not advertise registration")
	}
	withBackend, _, _ := configuredPush(secretFiles{dir: t.TempDir()}, logger, PushBackendHook{
		Platform: push.PushPlatform("unifiedpush"),
		New:      func(SecretSource, *slog.Logger) (push.Backend, error) { return make(pushRecorder, 1), nil },
	})
	if !pushRegistrationOperational(true, withBackend) {
		t.Fatal("push enabled with a backend must advertise registration")
	}
	if pushRegistrationOperational(false, withBackend) {
		t.Fatal("push disabled in config must not advertise registration")
	}
	if pushRegistrationOperational(true, nil) {
		t.Fatal("nil dispatcher must not advertise registration")
	}
}
