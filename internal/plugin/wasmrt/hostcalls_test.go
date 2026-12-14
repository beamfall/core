package wasmrt

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/beamfall/core/internal/pluginsurface"
	sdk "github.com/beamfall/plugin-sdk"
)

type denyingSecretStore struct {
	authErr error
	lookups int
}

func (s *denyingSecretStore) AuthorizeSecret(_ context.Context, _ sdk.ID) error {
	return s.authErr
}

func (s *denyingSecretStore) ResolveSecret(_ context.Context, _ sdk.ID, _ string) (string, error) {
	s.lookups++
	return "should-not-be-read", nil
}

type recordingOutboundProxy struct {
	calls int
}

func (p *recordingOutboundProxy) RequestOutbound(_ context.Context, _ string, _ WASMOutboundRequest) (WASMOutboundResponse, error) {
	p.calls++
	return WASMOutboundResponse{StatusCode: http.StatusOK}, nil
}

type recordingExternalLookup struct {
	gotPluginID  sdk.ID
	gotProfileID string
}

func (l *recordingExternalLookup) LookupExternalIDs(_ context.Context, pluginID sdk.ID, profileID string, queries []pluginsurface.ExternalIDQuery) (map[string]string, error) {
	l.gotPluginID = pluginID
	l.gotProfileID = profileID
	out := make(map[string]string, len(queries))
	for _, q := range queries {
		out[q.Scheme+":"+q.Value] = "media-1"
	}
	return out, nil
}

func TestHandleHostHTTPRequestRequiresPluginSecretCapAndGrant(t *testing.T) {
	proxy := &recordingOutboundProxy{}
	secrets := &denyingSecretStore{authErr: errors.New("grant not approved")}
	host := &Host{
		opts: HostOptions{
			OutboundHTTP: proxy,
			Secrets:      secrets,
		},
	}

	payload, err := json.Marshal(map[string]any{
		"method":        "GET",
		"url":           "https://api.example.com/items",
		"secretHeaders": map[string]string{"Authorization": "api_key"},
	})
	if err != nil {
		t.Fatal(err)
	}

	invNoCap := &invocationContext{
		host:     host,
		pluginID: "test-plugin",
		caps:     map[string]bool{"outbound": true},
	}
	if _, err := handleHostHTTPRequest(t.Context(), invNoCap, payload); !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("missing plugin-secret cap = %v, want ErrCapabilityDenied", err)
	}
	if secrets.lookups != 0 || proxy.calls != 0 {
		t.Fatalf("secrets/proxy invoked on missing cap: lookups=%d calls=%d", secrets.lookups, proxy.calls)
	}

	invDeniedGrant := &invocationContext{
		host:     host,
		pluginID: "test-plugin",
		caps:     map[string]bool{"outbound": true, "plugin-secret": true},
	}
	if _, err := handleHostHTTPRequest(t.Context(), invDeniedGrant, payload); err == nil || err.Error() != "grant not approved" {
		t.Fatalf("denied secret grant = %v, want grant not approved", err)
	}
	if secrets.lookups != 0 || proxy.calls != 0 {
		t.Fatalf("secrets/proxy invoked on denied grant: lookups=%d calls=%d", secrets.lookups, proxy.calls)
	}

	secrets.authErr = nil
	if _, err := handleHostHTTPRequest(t.Context(), invDeniedGrant, payload); err != nil {
		t.Fatalf("approved secret request failed: %v", err)
	}
	if secrets.lookups != 1 || proxy.calls != 1 {
		t.Fatalf("approved secret request lookups=%d calls=%d, want 1, 1", secrets.lookups, proxy.calls)
	}
}

func TestHandleHostCatalogLookupExternalIDsPassesPluginAndRequiresProfile(t *testing.T) {
	lookup := &recordingExternalLookup{}
	host := &Host{
		opts: HostOptions{
			ExternalIDLookup: lookup,
		},
	}
	payload, err := json.Marshal(map[string]any{
		"queries": []map[string]string{{"scheme": "imdb", "value": "tt0000001"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	invEmptyProfile := &invocationContext{
		host:     host,
		pluginID: "test-plugin",
		caps:     map[string]bool{"read-catalog": true},
	}
	if _, err := handleHostCatalogLookupExternalIDs(t.Context(), invEmptyProfile, payload); err == nil {
		t.Fatal("empty profileID succeeded; want error")
	}

	invScoped := &invocationContext{
		host:      host,
		pluginID:  "test-plugin",
		profileID: "profile-1",
		caps:      map[string]bool{"read-catalog": true},
	}
	if _, err := handleHostCatalogLookupExternalIDs(t.Context(), invScoped, payload); err != nil {
		t.Fatalf("scoped lookup failed: %v", err)
	}
	if lookup.gotPluginID != "test-plugin" || lookup.gotProfileID != "profile-1" {
		t.Fatalf("lookup received plugin=%q profile=%q, want test-plugin, profile-1", lookup.gotPluginID, lookup.gotProfileID)
	}
}
