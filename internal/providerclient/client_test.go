package providerclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/providerfetch"
)

type fakeCapabilityClient struct {
	data    []byte
	receipt providerfetch.Receipt
	err     error
}

func (f fakeCapabilityClient) Fetch(context.Context, providerfetch.Purpose, map[string]string) ([]byte, providerfetch.Receipt, error) {
	return f.data, f.receipt, f.err
}

func validFakeReceipt() providerfetch.Receipt {
	return providerfetch.Receipt{
		OriginCommitment: strings.Repeat("a", 2*originCommitmentBytes),
		Purpose:          "xtream.account.read",
		Decision:         "allowed",
		ByteCount:        2,
		DurationMillis:   1,
	}
}

func TestClientValidatesReceipt(t *testing.T) {
	t.Parallel()
	receipt := validFakeReceipt()
	for name, mutate := range map[string]func(*providerfetch.Receipt){
		"purpose":    func(r *providerfetch.Receipt) { r.Purpose = "xtream.catalog.read" },
		"decision":   func(r *providerfetch.Receipt) { r.Decision = "denied" },
		"byte count": func(r *providerfetch.Receipt) { r.ByteCount++ },
		"duration":   func(r *providerfetch.Receipt) { r.DurationMillis = maxReceiptDurationMillis + 1 },
		"negative":   func(r *providerfetch.Receipt) { r.DurationMillis = -1 },
		"commitment": func(r *providerfetch.Receipt) { r.OriginCommitment = strings.Repeat("z", 2*originCommitmentBytes) },
		"uppercase":  func(r *providerfetch.Receipt) { r.OriginCommitment = strings.Repeat("A", 2*originCommitmentBytes) },
	} {
		t.Run(name, func(t *testing.T) {
			bad := receipt
			mutate(&bad)
			data, err := newClient(fakeCapabilityClient{data: []byte("{}"), receipt: bad}).FetchProviderDocument(t.Context(), "xtream.account.read", nil)
			if data != nil || !errors.Is(err, ErrRequestFailed) {
				t.Fatalf("FetchProviderDocument = %q, %v", data, err)
			}
		})
	}

	data, err := newClient(fakeCapabilityClient{data: []byte("{}"), receipt: receipt}).FetchProviderDocument(t.Context(), "xtream.account.read", nil)
	if err != nil || string(data) != "{}" {
		t.Fatalf("FetchProviderDocument = %q, %v", data, err)
	}
}

func TestClientMapsCapabilityFailureAndRedactsFormatting(t *testing.T) {
	t.Parallel()
	secret := "must-not-leak"
	client := newClient(fakeCapabilityClient{err: errors.New(secret)})
	data, err := client.FetchProviderDocument(t.Context(), "xtream.account.read", nil)
	if data != nil || !errors.Is(err, ErrRequestFailed) || strings.Contains(fmt.Sprint(err), secret) {
		t.Fatalf("FetchProviderDocument = %q, %v", data, err)
	}
	for _, formatted := range []string{fmt.Sprint(client), fmt.Sprintf("%+v", client), fmt.Sprintf("%#v", client)} {
		if strings.Contains(formatted, secret) || !strings.Contains(formatted, "[redacted]") {
			t.Fatalf("unsafe formatting %q", formatted)
		}
	}
	encoded, marshalErr := json.Marshal(client)
	if marshalErr != nil || string(encoded) != `"provider-fetch-client"` {
		t.Fatalf("Marshal = %s, %v", encoded, marshalErr)
	}
}

func TestNilClientFailsClosed(t *testing.T) {
	t.Parallel()
	data, err := newClient(nil).FetchProviderDocument(context.Background(), "xtream.account.read", nil)
	if data != nil || !errors.Is(err, ErrRequestFailed) {
		t.Fatalf("FetchProviderDocument = %q, %v", data, err)
	}
}
