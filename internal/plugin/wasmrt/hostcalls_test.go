package wasmrt

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"net/url"
	"strings"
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

type binarySecretProxy struct {
	body []byte
}

func (p *binarySecretProxy) CheckOutbound(context.Context, string, string) error { return nil }

func (p *binarySecretProxy) RequestOutbound(_ context.Context, _ string, _ WASMOutboundRequest) (WASMOutboundResponse, error) {
	return WASMOutboundResponse{
		StatusCode: http.StatusOK,
		Body:       p.body,
	}, nil
}

func TestHandleHostHTTPRequestScrubsNonUTF8Secrets(t *testing.T) {
	const secretVal = "super-secret/token+1"
	rawBody := []byte{0xff, 0xfe}
	rawBody = append(rawBody, []byte(" raw="+secretVal+" url="+url.QueryEscape(secretVal)+" path="+url.PathEscape(secretVal))...)

	host := &Host{
		opts: HostOptions{
			OutboundHTTP: &binarySecretProxy{body: rawBody},
			Secrets:      &denyingSecretStore{}, // returns "should-not-be-read", let's use a custom store
		},
	}
	host.opts.Secrets = staticSecretStore{val: secretVal}
	payload, err := json.Marshal(map[string]any{
		"method":        "GET",
		"url":           "https://api.example.com/data",
		"secretHeaders": map[string]string{"Authorization": "api-key"},
	})
	if err != nil {
		t.Fatal(err)
	}
	inv := &invocationContext{
		host:     host,
		pluginID: "test-plugin",
		caps:     map[string]bool{"outbound": true, "plugin-secret": true},
	}
	res, err := handleHostHTTPRequest(t.Context(), inv, payload)
	if err != nil {
		t.Fatalf("handleHostHTTPRequest: %v", err)
	}
	encoded, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Body       string `json:"body"`
		BodyBase64 string `json:"bodyBase64"`
	}
	if err := json.Unmarshal(encoded, &out); err != nil {
		t.Fatal(err)
	}
	if out.Body != "" || out.BodyBase64 == "" {
		t.Fatalf("expected non-UTF-8 response in BodyBase64, got body=%q b64=%q", out.Body, out.BodyBase64)
	}
	decoded, err := base64.StdEncoding.DecodeString(out.BodyBase64)
	if err != nil {
		t.Fatal(err)
	}
	for _, needle := range [][]byte{
		[]byte(secretVal),
		[]byte(url.QueryEscape(secretVal)),
		[]byte(url.PathEscape(secretVal)),
	} {
		if bytes.Contains(decoded, needle) {
			t.Fatalf("non-UTF-8 BodyBase64 leaked secret %q: %q", needle, decoded)
		}
	}
}

type staticSecretStore struct {
	val string
}

func (s staticSecretStore) ResolveSecret(_ context.Context, _ sdk.ID, _ string) (string, error) {
	return s.val, nil
}

func TestHandleHostHTTPRequestScrubsEncodedSecretVariants(t *testing.T) {
	const secretVal = "tok/en+'\"?1" //nolint:gosec // G101: synthetic test fixture for secret scrubbing
	q := url.QueryEscape(secretVal)
	p := url.PathEscape(secretVal)
	htmlEsc := html.EscapeString(secretVal)
	raw := []byte(secretVal)
	hexLower := hex.EncodeToString(raw)

	needles := []string{
		secretVal,
		q,
		p,
		lowerPercentEncoding(q),
		lowerPercentEncoding(p),
		url.QueryEscape(q),
		url.PathEscape(p),
		lowerPercentEncoding(url.QueryEscape(q)),
		lowerPercentEncoding(url.PathEscape(p)),
		base64.StdEncoding.EncodeToString(raw),
		base64.RawStdEncoding.EncodeToString(raw),
		base64.URLEncoding.EncodeToString(raw),
		base64.RawURLEncoding.EncodeToString(raw),
		hexLower,
		strings.ToUpper(hexLower),
		htmlEsc,
		strings.ReplaceAll(htmlEsc, "&#39;", "&#x27;"),
		strings.NewReplacer(`'`, "&#x27;", `"`, "&#34;").Replace(secretVal),
		strings.ReplaceAll(htmlEsc, "&#34;", "&quot;"),
	}

	var buf bytes.Buffer
	for i, n := range needles {
		buf.WriteString("k")
		buf.WriteString(strings.Repeat("0", 1))
		buf.WriteString(n)
		if i+1 < len(needles) {
			buf.WriteByte(' ')
		}
	}

	payload, err := json.Marshal(map[string]any{
		"method":        "GET",
		"url":           "https://api.example.com/data",
		"secretHeaders": map[string]string{"Authorization": "api-key"},
	})
	if err != nil {
		t.Fatal(err)
	}

	run := func(body []byte) ([]byte, bool) {
		t.Helper()
		host := &Host{
			opts: HostOptions{
				OutboundHTTP: &binarySecretProxy{body: body},
				Secrets:      staticSecretStore{val: secretVal},
			},
		}
		inv := &invocationContext{
			host:     host,
			pluginID: "test-plugin",
			caps:     map[string]bool{"outbound": true, "plugin-secret": true},
		}
		res, err := handleHostHTTPRequest(t.Context(), inv, payload)
		if err != nil {
			t.Fatalf("handleHostHTTPRequest: %v", err)
		}
		encoded, err := json.Marshal(res)
		if err != nil {
			t.Fatal(err)
		}
		var out struct {
			Body       string `json:"body"`
			BodyBase64 string `json:"bodyBase64"`
		}
		if err := json.Unmarshal(encoded, &out); err != nil {
			t.Fatal(err)
		}
		if out.BodyBase64 != "" {
			decoded, err := base64.StdEncoding.DecodeString(out.BodyBase64)
			if err != nil {
				t.Fatal(err)
			}
			return decoded, true
		}
		return []byte(out.Body), false
	}

	utf8Out, wasB64 := run(buf.Bytes())
	if wasB64 {
		t.Fatal("expected UTF-8 response in Body")
	}
	for _, n := range needles {
		if bytes.Contains(utf8Out, []byte(n)) {
			t.Errorf("UTF-8 response leaked variant %q in %q", n, utf8Out)
		}
	}
	if bytes.Contains(utf8Out, []byte("==")) || bytes.Contains(utf8Out, []byte("%25")) {
		t.Errorf("UTF-8 response left partial encoding artifact: %q", utf8Out)
	}

	binInput := append([]byte{0xff, 0xfe, ' '}, buf.Bytes()...)
	binOut, wasB64 := run(binInput)
	if !wasB64 {
		t.Fatal("expected non-UTF-8 response in BodyBase64")
	}
	for _, n := range needles {
		if bytes.Contains(binOut, []byte(n)) {
			t.Errorf("BodyBase64 response leaked variant %q in %q", n, binOut)
		}
	}
	if bytes.Contains(binOut, []byte("==")) || bytes.Contains(binOut, []byte("%25")) {
		t.Errorf("BodyBase64 response left partial encoding artifact: %q", binOut)
	}

	// Short secrets (< 4 bytes) must not trigger base64/hex/double-URL scrubbing.
	shortData := []byte("hex=6162 b64=YWI= raw_b64=YWI double=a%252Fb")
	scrubbed := scrubSecretBytes(shortData, []string{"ab"})
	if !bytes.Contains(scrubbed, []byte("6162")) || !bytes.Contains(scrubbed, []byte("YWI=")) {
		t.Fatalf("short secret erroneously scrubbed encoded data: %q", scrubbed)
	}
}
