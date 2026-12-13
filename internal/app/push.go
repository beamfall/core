package app

import (
	"context"
	"crypto/elliptic"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"syscall"
	"time"

	"github.com/beamfall/core/internal/push"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
)

// configuredPush builds only the transports with credentials in the protected
// secrets directory. Credentials and provider errors can contain secrets.
func configuredPush(secrets secretFiles, logger *slog.Logger, extra ...PushBackendHook) (*push.Dispatcher, *push.ProtectedWebPush, string) {
	backends := map[push.PushPlatform]push.Backend{}
	transport := &http.Transport{ForceAttemptHTTP2: true}
	//io:ignore — handed to the internal/push backends; egress covered by egress-push-apns and egress-push-fcm.
	client := &http.Client{
		Transport: transport, Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	if raw := readPushCredential(secrets, "push-apns.json", logger); raw != "" {
		var cfg struct {
			PrivateKey string `json:"privateKey"`
			KeyID      string `json:"keyID"`
			TeamID     string `json:"teamID"`
			Topic      string `json:"topic"`
			Production bool   `json:"production"`
		}
		jsonErr := json.Unmarshal([]byte(raw), &cfg)
		key, keyErr := push.ParseAPNsKey([]byte(cfg.PrivateKey))
		if jsonErr == nil && keyErr == nil && key.Curve == elliptic.P256() && cfg.KeyID != "" && cfg.TeamID != "" && cfg.Topic != "" {
			backends[push.PlatformAPNs] = push.NewAPNsBackend(push.APNsConfig{
				SigningKey: key, KeyID: cfg.KeyID, TeamID: cfg.TeamID, Topic: cfg.Topic, Production: cfg.Production,
			}, client)
		} else {
			logger.Warn("invalid APNs credentials")
		}
	}
	if raw := readPushCredential(secrets, "push-fcm.json", logger); raw != "" {
		project, email, key, _, err := push.ParseFCMServiceAccount([]byte(raw))
		if err == nil {
			backends[push.PlatformFCM] = push.NewFCMBackend(push.FCMConfig{ProjectID: project, ClientEmail: email, PrivateKey: key}, client)
		} else {
			logger.Warn("invalid FCM credentials")
		}
	}
	var protected *push.ProtectedWebPush
	var publicKey string
	if raw := readPushCredential(secrets, "push-web.json", logger); raw != "" {
		var cfg struct {
			PrivateKey string `json:"privateKey"`
			Subject    string `json:"subject"`
		}
		jsonErr := json.Unmarshal([]byte(raw), &cfg)
		key, keyErr := push.ParseAPNsKey([]byte(cfg.PrivateKey))
		if jsonErr == nil && keyErr == nil && key.Curve == elliptic.P256() && cfg.Subject != "" {
			point, err := key.PublicKey.Bytes()
			if err == nil {
				publicKey = base64.RawURLEncoding.EncodeToString(point)
				webClient := *client
				webTransport := transport.Clone()
				dialer := &net.Dialer{Timeout: 10 * time.Second, Control: publicPushDial}
				webTransport.DialContext = dialer.DialContext
				webClient.Transport = webTransport
				backend := push.NewWebPushBackend(push.WebPushConfig{PrivateKey: key, PublicKey: publicKey, Subject: cfg.Subject}, &webClient)
				protected, err = push.NewProtectedWebPush(backend, key)
			}
			if err == nil {
				backends[push.PlatformWebPush] = protected
			}
		}
		if protected == nil {
			publicKey = ""
			logger.Warn("invalid Web Push credentials")
		}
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
	return push.NewDispatcher(backends), protected, publicKey
}

func publicPushDial(_ string, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil || !scrape.IsPublicRoutableIP(net.ParseIP(host)) {
		return errors.New("web push requires a public endpoint")
	}
	return nil
}

func readPushCredential(secrets secretFiles, name string, logger *slog.Logger) string {
	value, err := secrets.Secret(name)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		logger.Warn("push credential unavailable", "file", name)
	}
	return value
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
			targets = append(targets, push.Target{Platform: push.PushPlatform(token.Platform), Token: token.Token})
		}
		if err := dispatcher.Fanout(ctx, targets, push.Payload{Type: string(n.Kind), EventID: n.ID}); err != nil {
			// Transport errors can contain device tokens or subscription URLs.
			logger.Warn("subscription notification push delivery incomplete", "event", n.ID)
		}
	}
}

// newPushRegistrar advertises registration only when a delivery backend exists:
// a token with nowhere to send it would otherwise report push as on.
func newPushRegistrar(tokens push.TokenStore, enabled bool, dispatcher *push.Dispatcher) *push.Registrar {
	return push.NewRegistrar(tokens, enabled && dispatcher.Configured())
}
