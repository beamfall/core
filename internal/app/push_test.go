package app

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/beamfall/core/internal/conductor"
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	pool := newNotificationPool(nil)
	if err := pool.dispatch(ctx, st, dispatcher, slog.Default()); err != nil {
		t.Fatal(err)
	}
	pool.workers.Wait()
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
			notificationDeliveryWorker(st, d, nil, slog.Default())(ctx)
		}()
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("notification workers did not stop")
		}
	}
}

type blockingDelivery struct {
	started  chan string
	finished chan string
}

func (b blockingDelivery) Send(ctx context.Context, _ string, p push.Payload) error {
	b.started <- p.EventID
	<-ctx.Done()
	b.finished <- p.EventID
	return ctx.Err()
}

func TestDeviceMessageBoundedParallelDelivery(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	st := storetest.Open(t)
	const total = notificationConcurrency + 2
	b := blockingDelivery{make(chan string, total), make(chan string, total)}
	dispatcher := push.NewDispatcher(map[push.PushPlatform]push.Backend{push.PlatformAPNs: b})
	for _, device := range []store.DeviceID{"device-tv", "device-mac"} {
		if err := st.UpsertDevicePushToken(ctx, store.DevicePushToken{DeviceID: device, ProfileID: "profile-default", Platform: "apns", Token: string(device)}); err != nil {
			t.Fatal(err)
		}
	}
	pool := newNotificationPool(nil)
	defer func() { cancel(); pool.workers.Wait() }()
	enqueue := func(i int) {
		t.Helper()
		_, err := st.SendNotification(ctx, store.SendNotificationRequest{Source: "device:device-tv", SessionID: "session-default", ProfileID: "profile-default", DeviceID: []store.DeviceID{"device-tv", "device-mac"}[i%2], Title: "test", IdempotencyKey: rand.Text()})
		if err != nil {
			t.Fatal(err)
		}
	}
	dispatch := func() {
		t.Helper()
		if err := pool.dispatch(ctx, st, dispatcher, slog.Default()); err != nil {
			t.Fatal(err)
		}
	}
	seen := map[string]bool{}
	waitForDelivery := func() {
		t.Helper()
		select {
		case id := <-b.started:
			if seen[id] {
				t.Fatal("duplicate lease")
			}
			seen[id] = true
		case <-time.After(3 * time.Second):
			t.Fatal("slow provider blocked unrelated deliveries")
		}
	}
	enqueue(0)
	dispatch()
	waitForDelivery()
	// Another tick sees new work while the original provider is still blocked.
	for i := 1; i < total; i++ {
		enqueue(i)
	}
	dispatch()
	for i := 1; i < notificationConcurrency; i++ {
		waitForDelivery()
	}
	dispatch()
	cancel()
	done := make(chan struct{})
	go func() { pool.workers.Wait(); close(done) }()
	select {
	case <-done:
		if len(b.started) != 0 || len(b.finished) != notificationConcurrency {
			t.Fatalf("extra=%d completed=%d", len(b.started), len(b.finished))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("workers did not stop")
	}
}

func TestPartyNotificationRetryChecksLiveRecipient(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"invited", "ended", "accepted", "restarted", "wrong-invitee", "pending", "decided", "replaced", "wrong-host"} {
		t.Run(change, func(t *testing.T) {
			ctx := t.Context()
			st := storetest.Open(t)
			parties := conductor.NewRegistry()
			const recipient = "profile-default"
			const host = "host-session"
			const member = "member-session"
			hostProfile := store.ProfileID(recipient)
			if change == "wrong-host" {
				hostProfile = "another"
			}
			party := parties.FormParty(hostProfile, host, "media", false)
			ref, kind := party.ID, store.NotificationWatchPartyInvite
			invitee := store.ProfileID(recipient)
			if change == "wrong-invitee" {
				invitee = "other"
			}
			if err := parties.Invite(ref, host, invitee); err != nil {
				t.Fatal(err)
			}
			accept := func() {
				if err := parties.Accept(party.ID, invitee, conductor.Member{SessionID: member}); err != nil {
					t.Fatal(err)
				}
			}
			add := func(id string) {
				if _, err := parties.AddRequest(party.ID, conductor.PartyRequest{ID: id, From: member}); err != nil {
					t.Fatal(err)
				}
			}
			switch change {
			case "pending", "decided", "replaced", "wrong-host":
				accept()
				add("first")
				kind = store.NotificationWatchPartyRequest
				ref += ":first"

			}
			if err := st.UpsertDevicePushToken(ctx, store.DevicePushToken{ProfileID: recipient, DeviceID: "device-mac", Platform: "apns", Token: "mac"}); err != nil {
				t.Fatal(err)
			}
			n := store.Notification{ID: rand.Text(), RecipientProfileID: recipient, Kind: kind, Ref: ref, Title: "Party"}
			if err := st.CreateNotification(ctx, n); err != nil {
				t.Fatal(err)
			}
			d, ok, err := st.NextNotificationDelivery(ctx, time.Now())
			if err != nil || !ok || d.ID != n.ID {
				t.Fatalf("missing initial lease: %v %v", ok, err)
			}
			if err := st.FinishNotificationDelivery(ctx, d, false, time.Now().Add(-time.Minute)); err != nil {
				t.Fatal(err)
			}
			switch change {
			case "ended":
				if _, err := parties.EndParty(party.ID, host); err != nil {
					t.Fatal(err)
				}
			case "accepted":
				accept()
			case "restarted":
				parties = conductor.NewRegistry()
			case "decided":
				if _, err := parties.TakeRequest(party.ID, host, "first"); err != nil {
					t.Fatal(err)
				}
			case "replaced":
				add("second")
			}
			recorder := make(pushRecorder, 1)
			dispatcher := push.NewDispatcher(map[push.PushPlatform]push.Backend{push.PlatformAPNs: recorder})
			pool := newNotificationPool(parties)
			if err := pool.dispatch(ctx, st, dispatcher, slog.Default()); err != nil {
				t.Fatal(err)
			}
			pool.workers.Wait()
			want := change == "invited" || change == "pending"
			if (len(recorder) == 1) != want {
				t.Fatalf("deliveries=%d want push=%t", len(recorder), want)
			}
			if _, ok, err := st.NextNotificationDelivery(ctx, time.Now().Add(time.Hour)); err != nil || ok {
				t.Fatal("retained party work", err)
			}
		})
	}
}
