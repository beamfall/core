package scrape

import (
	"context"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/beamfall/core/internal/plugin"
)

// missingAsNotExist reports an absent secret the way the server's secret
// files do, so the engine reads it as not configured.
type missingAsNotExist map[string]string

func (m missingAsNotExist) Secret(ref string) (string, error) {
	if secret, ok := m[ref]; ok {
		return secret, nil
	}
	return "", fmt.Errorf("secret %q: %w", ref, fs.ErrNotExist)
}

// TestLookupSendsProjectAndClientKeys (CORE-4265): a scraper's project key
// and the owner's optional personal key travel together, each in its declared
// place, and an unset personal key is omitted rather than failing the lookup.
func TestLookupSendsProjectAndClientKeys(t *testing.T) {
	var queries []url.Values
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.Query())
		fmt.Fprint(w, `{"name": "Artist"}`)
	}))
	defer server.Close()
	spec := plugin.ScraperSpec{
		ID:             "images",
		Kind:           "http-json",
		Endpoint:       server.URL,
		AuthRef:        "images-project",
		AuthStyle:      "query:api_key",
		ClientAuth:     &plugin.ClientAuthSpec{AuthRef: "images-client", AuthStyle: "query:client_key"},
		LookupTemplate: "/v3/music/{id}",
		FieldMap:       map[string]string{"title": "name"},
	}

	both := New(WithInsecureLoopback(), WithCredentials(missingAsNotExist{"images-project": "project-key", "images-client": "personal-key"}))
	if _, err := both.Lookup(context.Background(), spec, "mbid-1"); err != nil {
		t.Fatalf("Lookup with both keys: %v", err)
	}
	projectOnly := New(WithInsecureLoopback(), WithCredentials(missingAsNotExist{"images-project": "project-key"}))
	if _, err := projectOnly.Lookup(context.Background(), spec, "mbid-1"); err != nil {
		t.Fatalf("Lookup without a client key: %v", err)
	}
	if len(queries) != 2 {
		t.Fatalf("requests = %d, want 2", len(queries))
	}
	if got := queries[0].Get("api_key"); got != "project-key" {
		t.Errorf("api_key = %q, want the project key", got)
	}
	if got := queries[0].Get("client_key"); got != "personal-key" {
		t.Errorf("client_key = %q, want the personal key", got)
	}
	if got := queries[1].Get("api_key"); got != "project-key" {
		t.Errorf("api_key without a client key = %q, want the project key", got)
	}
	if queries[1].Has("client_key") {
		t.Errorf("client_key sent with no personal key configured: %v", queries[1])
	}

	header := spec
	header.ClientAuth = &plugin.ClientAuthSpec{AuthRef: "images-client", AuthStyle: "header:X-Client-Key"}
	var got string
	headerServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("X-Client-Key")
		fmt.Fprint(w, `{}`)
	}))
	defer headerServer.Close()
	header.Endpoint = headerServer.URL
	if _, err := both.Lookup(context.Background(), header, "mbid-1"); err != nil {
		t.Fatal(err)
	}
	if got != "personal-key" {
		t.Errorf("X-Client-Key = %q, want the personal key", got)
	}
}
