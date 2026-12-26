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

type binarySecretProxy struct {
	body []byte
}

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
