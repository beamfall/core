package push

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultProxyURL is the Beamfall-operated blind push proxy (ADR-0039 §2.5,
// ADR-0252). Core holds no APNs or FCM credential; it hands the proxy only
// {token, eventId, type} and the proxy forwards a content-free wake.
const DefaultProxyURL = "https://push.beamfall.com"

const (
	proxyKeysPath     = "/v1/keys"
	proxyPushPath     = "/v1/push/"
	proxyMaxBodyBytes = 4096
	// proxyKeyRefresh mints a new key this long before the current one expires,
	// so a request never races the proxy's expiry check.
	proxyKeyRefresh = 10 * time.Minute
	proxyKeyMaxLife = 24*time.Hour + time.Minute
	// proxyIssueBackoff keeps a failed key issuance from being retried on every
	// event, which would spend the proxy's per-address issuance budget.
	proxyIssueBackoff = time.Minute
)

// ErrPushTokenGone reports that the platform no longer knows the device token
// (proxy answer 410). The caller may forget the token; the inbox still holds
// the event.
var ErrPushTokenGone = errors.New("push token no longer valid")

// ErrPushPayloadRefused reports a payload outside the ADR-0252 contract. It is
// refused before anything leaves the server.
var ErrPushPayloadRefused = errors.New("push payload outside the proxy contract")

// ProxyStatusError is a non-success proxy answer. It carries only the status,
// never the token, event ID or body.
type ProxyStatusError struct{ Status int }

func (e ProxyStatusError) Error() string {
	return "push proxy answered " + strconv.Itoa(e.Status)
}

// proxyTypes is the closed ADR-0252 §4 type vocabulary.
var proxyTypes = map[string]bool{
	"access_request":     true,
	"extension_request":  true,
	"subscription-new":   true,
	"watch_party_invite": true,
}

var (
	proxyEventID   = regexp.MustCompile(`^[A-Z2-7]{26,64}$`)
	proxyAPNsToken = regexp.MustCompile(`^[0-9a-f]{64,200}$`)
	proxyFCMToken  = regexp.MustCompile(`^[A-Za-z0-9_:\-]{32,1000}$`)
)

// proxyRequest is the whole Core-to-proxy body (ADR-0039 §2.5: device token,
// opaque event ID, type; nothing else).
type proxyRequest struct {
	Token   string `json:"token"`
	EventID string `json:"eventId"`
	Type    string `json:"type"`
}

// proxyRequestBody validates and encodes one push for route, refusing anything
// the proxy would reject so no out-of-contract bytes leave the server.
func proxyRequestBody(route PushPlatform, token string, payload Payload) ([]byte, error) {
	var tokenOK bool
	switch route {
	case PlatformAPNs:
		tokenOK = proxyAPNsToken.MatchString(token)
	case PlatformFCM:
		tokenOK = proxyFCMToken.MatchString(token)
	}
	if !tokenOK || !proxyTypes[payload.Type] || !proxyEventID.MatchString(payload.EventID) {
		return nil, ErrPushPayloadRefused
	}
	body, err := json.Marshal(proxyRequest{Token: token, EventID: payload.EventID, Type: payload.Type})
	if err != nil || len(body) > proxyMaxBodyBytes {
		return nil, ErrPushPayloadRefused
	}
	return body, nil
}

// signProxyRequest is the ADR-0252 §3 request signature.
func signProxyRequest(secret []byte, method, path, timestamp, nonce string, body []byte) string {
	sum := sha256.Sum256(body)
	mac := hmac.New(sha256.New, secret)
	_, _ = fmt.Fprintf(mac, "beamfall-push-v1\n%s\n%s\n%s\n%s\n%x", method, path, timestamp, nonce, sum)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

type proxyKey struct {
	id      string
	secret  []byte
	expires time.Time
}

// ProxyClient talks to the blind push proxy. It holds one short-lived proxy key
// in memory, mints a new one near expiry or once after a 401, and never retries
// a delivery otherwise: every failure falls back to the in-app inbox.
type ProxyClient struct {
	base   string
	client Doer
	now    func() time.Time

	mu         sync.Mutex
	key        proxyKey
	issueAfter time.Time
}

// NewProxyClient returns a client for the proxy at baseURL (DefaultProxyURL
// when empty). The URL must be https, or http on a loopback host for tests.
func NewProxyClient(baseURL string, client Doer) (*ProxyClient, error) {
	if baseURL == "" {
		baseURL = DefaultProxyURL
	}
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("push proxy URL must be an origin")
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !loopbackHost(u.Hostname())) {
		return nil, errors.New("push proxy URL must use https")
	}
	if client == nil {
		return nil, errors.New("push proxy client is required")
	}
	return &ProxyClient{base: u.Scheme + "://" + u.Host, client: client, now: time.Now}, nil
}

func loopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.IsLoopback()
}

// Backend returns the Backend that sends route's pushes through the proxy.
func (c *ProxyClient) Backend(route PushPlatform) Backend {
	return proxyBackend{client: c, route: route}
}

type proxyBackend struct {
	client *ProxyClient
	route  PushPlatform
}

func (b proxyBackend) Send(ctx context.Context, token string, payload Payload) error {
	return b.client.send(ctx, b.route, token, payload)
}

func (c *ProxyClient) send(ctx context.Context, route PushPlatform, token string, payload Payload) error {
	body, err := proxyRequestBody(route, token, payload)
	if err != nil {
		return err
	}
	path := proxyPushPath + string(route)
	for attempt := 0; ; attempt++ {
		key, err := c.currentKey(ctx, attempt > 0)
		if err != nil {
			return err
		}
		status, err := c.post(ctx, path, key, body)
		if err != nil {
			return err
		}
		switch {
		case status == http.StatusAccepted:
			return nil
		case status == http.StatusUnauthorized && attempt == 0:
			continue
		case status == http.StatusGone:
			return ErrPushTokenGone
		default:
			return ProxyStatusError{Status: status}
		}
	}
}

func (c *ProxyClient) post(ctx context.Context, path string, key proxyKey, body []byte) (int, error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return 0, errors.New("push proxy nonce unavailable")
	}
	nonceText := base64.RawURLEncoding.EncodeToString(nonce[:])
	timestamp := strconv.FormatInt(c.now().Unix(), 10)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, bytes.NewReader(body))
	if err != nil {
		return 0, errors.New("push proxy request invalid")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Beamfall-Push-Key", key.id)
	req.Header.Set("Beamfall-Push-Timestamp", timestamp)
	req.Header.Set("Beamfall-Push-Nonce", nonceText)
	req.Header.Set("Beamfall-Push-Signature", signProxyRequest(key.secret, http.MethodPost, path, timestamp, nonceText, body))
	resp, err := c.client.Do(req)
	if err != nil {
		// Transport errors can name the URL; they never carry the body.
		return 0, errors.New("push proxy unreachable")
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, proxyMaxBodyBytes))
	return resp.StatusCode, nil
}

// currentKey returns the cached key, minting a new one when there is none, it
// is near expiry, or force is set after the proxy refused it.
func (c *ProxyClient) currentKey(ctx context.Context, force bool) (proxyKey, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if !force && c.key.id != "" && now.Add(proxyKeyRefresh).Before(c.key.expires) {
		return c.key, nil
	}
	if now.Before(c.issueAfter) {
		return proxyKey{}, errors.New("push proxy key issuance backing off")
	}
	key, err := c.issueKey(ctx, now)
	if err != nil {
		c.key = proxyKey{}
		c.issueAfter = now.Add(proxyIssueBackoff)
		return proxyKey{}, err
	}
	c.key = key
	return key, nil
}

func (c *ProxyClient) issueKey(ctx context.Context, now time.Time) (proxyKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+proxyKeysPath, http.NoBody)
	if err != nil {
		return proxyKey{}, errors.New("push proxy key request invalid")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return proxyKey{}, errors.New("push proxy unreachable")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusCreated {
		return proxyKey{}, ProxyStatusError{Status: resp.StatusCode}
	}
	var issued struct {
		KeyID     string `json:"keyId"`
		Secret    string `json:"secret"`
		ExpiresAt int64  `json:"expiresAt"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, proxyMaxBodyBytes)).Decode(&issued); err != nil {
		return proxyKey{}, errors.New("push proxy key malformed")
	}
	secret, err := base64.RawURLEncoding.DecodeString(issued.Secret)
	expires := time.Unix(issued.ExpiresAt, 0)
	if err != nil || len(secret) != sha256.Size || !strings.HasPrefix(issued.KeyID, "bfpk1.") ||
		!expires.After(now.Add(proxyKeyRefresh)) || expires.After(now.Add(proxyKeyMaxLife)) {
		return proxyKey{}, errors.New("push proxy key malformed")
	}
	return proxyKey{id: issued.KeyID, secret: secret, expires: expires}, nil
}
