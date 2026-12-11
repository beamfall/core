package app

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/beamfall/core/internal/push"
	"github.com/beamfall/core/internal/store"
)

// configuredPush builds the dispatcher: APNs and FCM go through the blind push
// proxy (ADR-0039 §2.5, ADR-0252), so Core holds no platform credential. Web
// Push has no proxy route and stays unconfigured; browsers use the inbox.
// Plugin backends may add other platforms.
func configuredPush(proxyURL string, secrets secretFiles, logger *slog.Logger, extra ...PushBackendHook) *push.Dispatcher {
	backends := map[push.PushPlatform]push.Backend{}
	//io:ignore — handed to push.ProxyClient; egress covered by egress-push-apns and egress-push-fcm.
	client := &http.Client{
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	if proxy, err := push.NewProxyClient(proxyURL, client); err == nil {
		backends[push.PlatformAPNs] = proxy.Backend(push.PlatformAPNs)
		backends[push.PlatformFCM] = proxy.Backend(push.PlatformFCM)
	} else {
		logger.Warn("push proxy unavailable", "error", err)
	}
	for _, hook := range extra {
		if hook.Platform == "" || hook.New == nil {
			continue
		}
		if _, exists := backends[hook.Platform]; exists {
			continue
		}
		backend, err := hook.New(secrets, logger)
		if err != nil {
			if logger != nil {
				logger.Warn("custom push backend unavailable", "platform", string(hook.Platform))
			}
			continue
		}
		if backend != nil {
			backends[hook.Platform] = backend
		}
	}
	return push.NewDispatcher(backends)
}

func sendSubscriptionNotifications(ctx context.Context, st *store.Store, dispatcher *push.Dispatcher, logger *slog.Logger, notifications []store.Notification) {
	if !dispatcher.Configured() {
		return
	}
	for _, n := range notifications {
		tokens, err := st.DevicePushTokensForProfile(ctx, n.RecipientProfileID)
		if err != nil {
			logger.Warn("subscription notification device lookup failed")
			continue
		}
		targets := make([]push.Target, 0, len(tokens))
		for _, token := range tokens {
			targets = append(targets, push.Target{
				Platform: push.PushPlatform(token.Platform),
				Token:    token.Token,
				OnGone: func(ctx context.Context) {
					if _, err := st.DeleteDevicePushToken(ctx, token.DeviceID, token.ProfileID, token.Token); err != nil {
						logger.Warn("gone push token removal failed", "event", n.ID)
					}
				},
			})
		}
		if err := dispatcher.Fanout(ctx, targets, push.Payload{Type: string(n.Kind), EventID: n.ID}); err != nil {
			// Delivery errors stay out of the log; the event ID identifies the miss.
			logger.Warn("subscription notification push delivery incomplete", "event", n.ID)
		}
	}
}
