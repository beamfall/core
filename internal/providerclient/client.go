// Package providerclient adapts Core's opaque structured-fetch capability to
// the provider-neutral client method shape consumed by compiled plugins.
package providerclient

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/beamfall/core/internal/providerfetch"
)

const (
	originCommitmentBytes    = 16
	maxReceiptDurationMillis = 30_000
)

// ErrRequestFailed is the only adapter failure exposed to a provider. It is
// deliberately fixed and carries no upstream, capability or receipt detail.
var ErrRequestFailed = errors.New("provider client: request failed")

// Client is the provider-neutral structural seam proposed for plugin-sdk.
// Keeping the exact method shape here lets Core remain independently buildable
// until that additive SDK contract is reviewed, tagged and pinned.
type Client interface {
	FetchProviderDocument(ctx context.Context, purpose string, parameters map[string]string) ([]byte, error)
}

type capabilityClient interface {
	Fetch(context.Context, providerfetch.Purpose, map[string]string) ([]byte, providerfetch.Receipt, error)
}

type client struct {
	capability capabilityClient
}

// New returns a secret-blind client for capability. The concrete capability,
// its binding and every receipt remain inside Core.
func New(capability providerfetch.Client) Client {
	return newClient(capability)
}

func newClient(capability capabilityClient) Client {
	return client{capability: capability}
}

func (client) String() string               { return "providerclient.Client{[redacted]}" }
func (c client) GoString() string           { return c.String() }
func (c client) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, c.String()) }
func (client) MarshalJSON() ([]byte, error) { return json.Marshal("provider-fetch-client") }

func (c client) FetchProviderDocument(ctx context.Context, purpose string, parameters map[string]string) ([]byte, error) {
	if c.capability == nil {
		return nil, ErrRequestFailed
	}
	data, receipt, err := c.capability.Fetch(ctx, providerfetch.Purpose(purpose), parameters)
	if err != nil || !validReceipt(receipt, providerfetch.Purpose(purpose), len(data)) {
		return nil, ErrRequestFailed
	}
	return data, nil
}

func validReceipt(receipt providerfetch.Receipt, purpose providerfetch.Purpose, byteCount int) bool {
	if receipt.Purpose != purpose || receipt.Decision != "allowed" || receipt.ByteCount != int64(byteCount) ||
		receipt.DurationMillis < 0 || receipt.DurationMillis > maxReceiptDurationMillis ||
		len(receipt.OriginCommitment) != 2*originCommitmentBytes || receipt.OriginCommitment != strings.ToLower(receipt.OriginCommitment) {
		return false
	}
	commitment, err := hex.DecodeString(receipt.OriginCommitment)
	return err == nil && len(commitment) == originCommitmentBytes
}
