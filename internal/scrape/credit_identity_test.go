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
	result, _, err := New(WithInsecureLoopback()).resolveEntityMaps(t.Context(), spec, root, Variables{CreditIdentity: rule}, nil, nil)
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

func TestItemCreditsUseMatchedEpisode(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/record/42":
			fmt.Fprint(w, `{"name":"Series","credits":{"cast":[{"id":99,"name":"Series regular"}]}}`)
		case "/record/42/1/1/credits":
			fmt.Fprint(w, `{"cast":[{"id":1,"name":"Episode regular"}],"guest_stars":[{"id":2,"name":"Episode guest"}],"crew":[]}`)
		case "/record/42/1/2/credits":
			fmt.Fprint(w, `{"cast":[],"guest_stars":[],"crew":[]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	spec := plugin.ScraperSpec{ID: "scoped", Kind: "http-json", Endpoint: server.URL, LookupTemplate: "/record/{id}", EntityMaps: []plugin.EntityMap{
		{Kind: "person", Relation: "credited-in", Path: "credits.cast", NamePath: "name"},
		{Kind: "show", Container: true, TitlePath: "name", ContainerRelations: map[string]string{"credit": "credited-in"}},
	}}
	rule := CreditIdentity{
		Namespace: "source:person", Kind: "person", Paths: []string{"credits.cast"}, IDPath: "id",
		ItemLookupTemplate: "/record/{id}/{sequence}/{index}/credits",
		ItemPaths:          map[string][]string{"credits.cast": {"cast", "guest_stars"}},
	}
	for _, tc := range []struct {
		name    string
		index   int
		want    []string
		skipped []int
		fail    bool
	}{
		{name: "regular and guest", index: 1, want: []string{"source:person:1", "source:person:2"}},
		{name: "no episode credit", index: 2},
		{name: "unknown ordinal", skipped: []int{0}},
		{name: "failed lookup", index: 3, fail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := New(WithInsecureLoopback()).Lookup(t.Context(), spec, "42", Variables{
				Sequence: "01", Index: tc.index, CreditIdentity: rule,
			})
			if tc.fail {
				if err == nil {
					t.Fatal("missing lookup error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var ids []string
			for _, entity := range result.Entities {
				if entity.Container {
					if len(entity.LinkRelations) != 0 || len(entity.Links) != 0 {
						t.Fatal("item lookup must leave show credits alone")
					}
					continue
				}
				ids = append(ids, entity.CreditSourceID)
			}
			if !reflect.DeepEqual(ids, tc.want) || !reflect.DeepEqual(result.SkippedEntityMaps, tc.skipped) {
				t.Fatalf("credits %v, skipped %v; want credits %v, skipped %v", ids, result.SkippedEntityMaps, tc.want, tc.skipped)
			}
		})
	}
}
