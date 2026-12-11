package scrape

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/beamfall/core/internal/plugin"
)

// TestSearchSubstitutesLuceneQuery covers CORE-3252: {query.lucene} takes the
// free-text query with every Lucene syntax character backslash-escaped, then
// transport-escaped, so a title with an unbalanced paren, colon or quote stays
// one term (plugin-music's MusicBrainz artist search uses it).
func TestSearchSubstitutesLuceneQuery(t *testing.T) {
	var mu sync.Mutex
	var gotQuery []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotQuery = append(gotQuery, r.URL.Query().Get("query"))
		mu.Unlock()
		fmt.Fprint(w, `{"results": [{"id": 7}]}`)
	}))
	defer server.Close()

	spec := plugin.ScraperSpec{
		ID:              "musicbrainz-artist",
		Kind:            "http-json",
		Endpoint:        server.URL,
		SearchTemplate:  "/artist?query=({query.lucene})&raw={query}&fmt=json",
		CandidatesPath:  "results",
		CandidateIDPath: "id",
		LookupTemplate:  "/artist/{id}",
	}
	engine := New(WithInsecureLoopback())
	if _, err := engine.Search(context.Background(), spec, `AC/DC: "Live" (1992`); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	wantTerm := `AC\/DC\: \"Live\" \(1992`
	if len(gotQuery) != 1 || gotQuery[0] != "("+wantTerm+")" {
		t.Fatalf("query parameter = %q, want %q", gotQuery, "("+wantTerm+")")
	}
}

// TestSearchSubstitutesLuceneQueryInGraphQL checks the GraphQL leg: the
// Lucene-escaped value is GraphQL-string-escaped on top, and a {query} value
// that spells {query.lucene} is not substituted a second time.
func TestSearchSubstitutesLuceneQueryInGraphQL(t *testing.T) {
	var gotQuery string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Query string }
		if err := jsonDecode(r, &body); err != nil {
			t.Fatal(err)
		}
		gotQuery = body.Query
		fmt.Fprint(w, `{"data": {"search": [{"ref": "e-1"}]}}`)
	}))
	defer server.Close()

	engine := New(WithInsecureLoopback())
	_, err := engine.Search(context.Background(), plugin.ScraperSpec{
		ID:              "graphsource",
		Kind:            "http-graphql",
		Endpoint:        server.URL,
		SearchTemplate:  `query { search(q: "{query.lucene}", raw: "{query}") { ref } }`,
		CandidatesPath:  "search",
		CandidateIDPath: "ref",
	}, `a"b {query.lucene}`)
	if err != nil {
		t.Fatal(err)
	}
	want := `query { search(q: "a\\\"b \\{query.lucene\\}", raw: "a\"b {query.lucene}") { ref } }`
	if gotQuery != want {
		t.Errorf("GraphQL query = %q, want %q", gotQuery, want)
	}
}
