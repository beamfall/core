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

type listingBroker struct {
	WASMExtensionBroker
	rows []WASMExtensionBinding
}

func (b listingBroker) ListExtensions(context.Context, string) ([]WASMExtensionBinding, error) {
	return b.rows, nil
}

func TestExtensionListPointFilter(t *testing.T) {
	broker := listingBroker{rows: []WASMExtensionBinding{{ExtensionPointID: "a"}, {ExtensionPointID: "b"}}}
	inv := &invocationContext{host: &Host{opts: HostOptions{Extensions: broker}}, caps: map[string]bool{"extension": true}}
	for _, tc := range []struct {
		payload string
		want    int
	}{
		{`{"extensionPointID":"b"}`, 1}, {`{}`, 2}, {`{"extensionPointID":"absent"}`, 0},
	} {
		got, err := handleHostExtensionList(t.Context(), inv, []byte(tc.payload))
		if err != nil {
			t.Fatal(err)
		}
		rows := got.(extensionListResult).Extensions
		if len(rows) != tc.want || (tc.want == 1 && rows[0].ExtensionPointID != "b") || broker.rows[0].ExtensionPointID != "a" {
			t.Fatalf("list %s: %+v", tc.payload, rows)
		}
	}
}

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
	calls      int
	checkCalls int
	checkErr   error
}

func (p *recordingOutboundProxy) CheckOutbound(_ context.Context, _ string, _ string) error {
	p.checkCalls++
	return p.checkErr
}

func (p *recordingOutboundProxy) RequestOutbound(_ context.Context, _ string, _ WASMOutboundRequest) (WASMOutboundResponse, error) {
	p.calls++
	return WASMOutboundResponse{StatusCode: http.StatusOK}, nil
}

type outboundProxyNoChecker struct {
	calls int
}

func (p *outboundProxyNoChecker) RequestOutbound(_ context.Context, _ string, _ WASMOutboundRequest) (WASMOutboundResponse, error) {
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

func TestHandleHostHTTPRequestRequiresOutboundCheckerPreSecret(t *testing.T) {
	proxy := &outboundProxyNoChecker{}
	secrets := &denyingSecretStore{}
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
	inv := &invocationContext{
		host:     host,
		pluginID: "test-plugin",
		caps:     map[string]bool{"outbound": true, "plugin-secret": true},
	}
	if _, err := handleHostHTTPRequest(t.Context(), inv, payload); err == nil {
		t.Fatal("expected error when OutboundHTTP lacks WASMOutboundChecker")
	}
	if secrets.lookups != 0 || proxy.calls != 0 {
		t.Fatalf("secrets/proxy invoked without checker: lookups=%d calls=%d", secrets.lookups, proxy.calls)
	}
}

type noopCatalogBridge struct{}

func (noopCatalogBridge) SearchMedia(context.Context, sdk.ID, string, string, int) ([]CatalogMediaItem, error) {
	return nil, nil
}
func (noopCatalogBridge) GetMedia(context.Context, sdk.ID, string, string) (CatalogMediaItem, bool, error) {
	return CatalogMediaItem{}, false, nil
}
func (noopCatalogBridge) WriteMetadata(context.Context, sdk.ID, string, []string, []CatalogMetadataField) (string, error) {
	return "batch-1", nil
}
func (noopCatalogBridge) CreateCollection(context.Context, sdk.ID, string, string, string) (CatalogCollection, error) {
	return CatalogCollection{}, nil
}
func (noopCatalogBridge) AddCollectionMedia(context.Context, sdk.ID, string, string, []string) (CatalogCollection, error) {
	return CatalogCollection{}, nil
}
func (noopCatalogBridge) SetArtwork(context.Context, sdk.ID, string, string, string, []byte) error {
	return nil
}
func (noopCatalogBridge) WriteMarkers(context.Context, sdk.ID, string, string, string, []CatalogMarker) error {
	return nil
}

type noopPlaybackBridge struct{}

func (noopPlaybackBridge) ReadPlaybackState(context.Context, sdk.ID, string, string) (PlaybackState, error) {
	return PlaybackState{}, nil
}
func (noopPlaybackBridge) SetWatched(context.Context, sdk.ID, string, string, bool) error {
	return nil
}

func TestHostcallsRequireProfileScopeArtworkSlotAndURLScheme(t *testing.T) {
	host := &Host{
		opts: HostOptions{
			Catalog:  noopCatalogBridge{},
			Playback: noopPlaybackBridge{},
		},
	}
	allCaps := map[string]bool{
		"read-catalog":        true,
		"write-metadata":      true,
		"write-collections":   true,
		"write-artwork":       true,
		"write-markers":       true,
		"read-playback-state": true,
		"write-watch-state":   true,
	}

	// Reveal-scoped catalog and playback hostcalls must reject empty profileID.
	invNoProfile := &invocationContext{host: host, pluginID: "test-plugin", caps: allCaps}
	if _, err := handleHostCatalogSearch(t.Context(), invNoProfile, []byte(`{"query":"alpha"}`)); err == nil {
		t.Fatal("catalog.search succeeded without profileID")
	}
	if _, err := handleHostPlaybackReadState(t.Context(), invNoProfile, []byte(`{"mediaID":"m1"}`)); err == nil {
		t.Fatal("playback.read_state succeeded without profileID")
	}

	// Artwork slot rejects ".." and unknown slots, accepts "poster".
	inv := &invocationContext{host: host, pluginID: "test-plugin", profileID: "prof-1", caps: allCaps}
	for _, badSlot := range []string{"..", "foo..bar", "unknown-slot"} {
		payload, _ := json.Marshal(map[string]any{"mediaID": "m1", "slot": badSlot, "imageBase64": "AQID"})
		if _, err := handleHostCatalogSetArtwork(t.Context(), inv, payload); err == nil {
			t.Fatalf("catalog.set_artwork(%q) succeeded, want error", badSlot)
		}
	}
	goodArt, _ := json.Marshal(map[string]any{"mediaID": "m1", "slot": "poster", "imageBase64": "AQID"})
	if _, err := handleHostCatalogSetArtwork(t.Context(), inv, goodArt); err != nil {
		t.Fatalf("catalog.set_artwork(poster) = %v", err)
	}

	// Metadata url field rejects non-http/https schemes, accepts https.
	for _, badURL := range []string{"", "javascript:alert(1)", "file:///etc/passwd", "ftp://example.com/a"} {
		payload, _ := json.Marshal(map[string]any{
			"mediaID": "m1",
			"fields":  []map[string]any{{"name": "homepage", "type": "url", "text": badURL}},
		})
		if _, err := handleHostCatalogWriteMetadata(t.Context(), inv, payload); err == nil {
			t.Fatalf("catalog.write_metadata(url=%q) succeeded, want error", badURL)
		}
	}
	goodMeta, _ := json.Marshal(map[string]any{
		"mediaID": "m1",
		"fields":  []map[string]any{{"name": "homepage", "type": "url", "text": "https://example.com/item"}},
	})
	if _, err := handleHostCatalogWriteMetadata(t.Context(), inv, goodMeta); err != nil {
		t.Fatalf("catalog.write_metadata(https) = %v", err)
	}
}
