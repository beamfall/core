package push

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
)

const sealedSubscriptionPrefix = "sealed-webpush-v1:"

var errInvalidSubscription = errors.New("invalid browser push subscription")

// ProtectedWebPush seals the browser endpoint and encryption keys before
// storage. Rotating the VAPID key invalidates subscriptions to the old key.
type ProtectedWebPush struct {
	backend Backend
	cipher  cipher.AEAD
}

func NewProtectedWebPush(backend Backend, privateKey *ecdsa.PrivateKey) (*ProtectedWebPush, error) {
	scalar, err := privateKey.Bytes()
	if err != nil {
		return nil, err
	}
	key, err := hkdf.Key(sha256.New, scalar, nil, "beamfall web push subscription storage v1", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	return &ProtectedWebPush{backend: backend, cipher: aead}, nil
}

func (p *ProtectedWebPush) SealSubscription(token string) (string, error) {
	var sub webPushSubscription
	if len(token) > 8192 || json.Unmarshal([]byte(token), &sub) != nil {
		return "", errInvalidSubscription
	}
	endpoint, err := url.Parse(sub.Endpoint)
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.User != nil ||
		endpoint.Fragment != "" || (endpoint.Port() != "" && endpoint.Port() != "443") {
		return "", errInvalidSubscription
	}
	publicKey, publicErr := b64url.DecodeString(sub.P256dh)
	authKey, authErr := b64url.DecodeString(sub.Auth)
	_, pointErr := ecdh.P256().NewPublicKey(publicKey)
	if publicErr != nil || authErr != nil || pointErr != nil || len(authKey) != 16 {
		return "", errInvalidSubscription
	}
	// #nosec G407 -- NewGCMWithRandomNonce generates and prepends the nonce.
	return sealedSubscriptionPrefix + b64url.EncodeToString(p.cipher.Seal(nil, nil, []byte(token), nil)), nil
}

func (p *ProtectedWebPush) Send(ctx context.Context, token string, payload Payload) error {
	sealed, ok := strings.CutPrefix(token, sealedSubscriptionPrefix)
	if !ok {
		return errInvalidSubscription
	}
	raw, err := b64url.DecodeString(sealed)
	if err != nil {
		return errInvalidSubscription
	}
	plaintext, err := p.cipher.Open(nil, nil, raw, nil)
	if err != nil {
		return errInvalidSubscription
	}
	if err := p.backend.Send(ctx, string(plaintext), payload); err != nil {
		// HTTP errors can contain a private subscription URL.
		return errors.New("browser push transport failed")
	}
	return nil
}
