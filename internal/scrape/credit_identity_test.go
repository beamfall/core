package scrape

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/plugin"
)

func TestCreditIdentityUsesOriginalIDsAcrossLookupCap(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/person/11" {
			t.Errorf("unexpected lookup %s", r.URL.Path)
		}
		fmt.Fprint(w, `{"name":"Alex Example"}`)
	}))
	defer server.Close()

	var root any
	decoder := json.NewDecoder(strings.NewReader(`{"credits":{"cast":[{"id":11,"name":"Alex Example"},{"id":12,"name":"Alex Example"}],"crew":[{"id":11,"name":"Alex Example"},{"name":"Unverified"}]}}`))
	decoder.UseNumber()
	if err := decoder.Decode(&root); err != nil {
		t.Fatal(err)
	}
	spec := plugin.ScraperSpec{ID: "test-credit", Kind: "http-json", Endpoint: server.URL, EntityMaps: []plugin.EntityMap{
		{Kind: "person", Relation: "credit", Path: "credits.cast", NamePath: "name", LookupTemplate: "/person/{id}", LookupIDPath: "id", MaxLookups: 1},
		{Kind: "person", Relation: "credit", Path: "credits.crew", NamePath: "name"},
	}}
	rule := CreditIdentity{Namespace: "tmdb:person", Kind: "person", Paths: []string{"credits.cast", "credits.crew"}, IDPath: "id"}
	result, _, err := New(WithInsecureLoopback()).resolveEntityMaps(t.Context(), spec, root, Variables{CreditIdentity: rule}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, credit := range result {
		ids = append(ids, credit.CreditSourceID)
	}
	if want := []string{"tmdb:person:11", "tmdb:person:12", "tmdb:person:11", ""}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("identities = %v, want %v", ids, want)
	}
}
