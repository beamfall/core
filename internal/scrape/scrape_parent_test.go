package scrape

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/beamfall/core/internal/plugin"
)

func TestLookupSubstitutesParent(t *testing.T) {
	var mu sync.Mutex
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.URL.RequestURI())
		mu.Unlock()
		switch r.URL.Path {
		case "/recording/t9":
			_ = json.NewEncoder(w).Encode(map[string]string{"title": "Track on " + r.URL.Query().Get("release")})
		default:
			fmt.Fprint(w, `{"title":"Song","cover":"/artist.jpg","releases":[{"id":"r1","cover":"/r1.jpg","genres":[{"name":"Rock"}]}]}`)
		}
	}))
	defer server.Close()
	spec := plugin.ScraperSpec{
		ID: "music", Kind: "http-json", Endpoint: server.URL, LookupTemplate: "/recording-record/{id}",
		ArtworkBaseURL:     "https://img.example.test",
		FieldMap:           map[string]string{"title": "title"},
		ArtworkMap:         map[string]string{"poster": "releases[id={parent}].cover || cover"},
		ItemLookupTemplate: "/recording/{id}?release={parent}",
		ItemFieldMap:       map[string]string{"title": "title"},
		EntityMaps:         []plugin.EntityMap{{Kind: "genre", Relation: "genres", Path: "releases[id={parent}].genres", NamePath: "name"}},
	}
	lookup := func(parent string) Result {
		t.Helper()
		mu.Lock()
		requests = nil
		mu.Unlock()
		result, err := New(WithInsecureLoopback()).Lookup(t.Context(), spec, "t9", Variables{Parent: parent})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}

	result := lookup("r1")
	if result.Fields["title"] != "Track on r1" || result.Artwork["poster"] != "https://img.example.test/r1.jpg" {
		t.Fatalf("with parent r1: fields %v artwork %v, want the release's track and cover", result.Fields, result.Artwork)
	}
	if len(result.Entities) != 1 || result.Entities[0].Name != "Rock" {
		t.Fatalf("with parent r1: entities %+v, want the release genre", result.Entities)
	}

	for _, parent := range []string{"", "r1].x"} {
		result = lookup(parent)
		if result.Artwork["poster"] != "https://img.example.test/artist.jpg" || len(result.Entities) != 0 || len(result.SkippedEntityMaps) != 1 {
			t.Fatalf("parent %q: artwork %v entities %+v skipped %v, want the fallback cover and the map skipped",
				parent, result.Artwork, result.Entities, result.SkippedEntityMaps)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 2 || requests[1] != "/recording/t9?release=r1%5D.x" {
		t.Fatalf("requests = %q, want the item lookup to escape the parent key", requests)
	}
}
