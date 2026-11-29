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
