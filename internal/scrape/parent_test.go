package scrape

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	sdk "github.com/beamfall/plugin-sdk"

	"github.com/beamfall/core/internal/plugin"
)

// releaseServer serves one recording and the release an operator chose for
// it (CORE-3814), recording the paths it was asked for.
func releaseServer(t *testing.T) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/recording/rec-1":
			fmt.Fprint(w, `{"title":"Song","releases":[{"id":"rel-first","title":"Compilation"}]}`)
		case "/release/rel-2":
			fmt.Fprint(w, `{"id":"rel-2","title":"Album","date":"1999-05",
				"media":[{"position":1,"tracks":[{"position":1,"title":"Intro"}]},
				         {"position":2,"tracks":[{"position":3,"title":"Song (album version)","length":201000}]}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), paths...)
	}
}

func releaseSpec(endpoint string) plugin.ScraperSpec {
	return plugin.ScraperSpec{
		ID:                 "release-track",
		Kind:               "http-json",
		Endpoint:           endpoint,
		LookupTemplate:     "/recording/{id}",
		FieldMap:           map[string]string{"title": "title"},
		ArtworkMap:         map[string]string{"poster": "releases.0.id"},
		ItemLookupTemplate: "/release/{parent}",
		ItemFieldMap: map[string]string{
			"title": "media[position={sequence}].tracks[position={index}].title",
		},
		ItemArtworkMap: map[string]string{"poster": "id"},
	}
}

func TestLookupSubstitutesParentIntoItemLookupAndMapPredicates(t *testing.T) {
	server, paths := releaseServer(t)
	engine := New(WithInsecureLoopback())
	result, err := engine.Lookup(context.Background(), releaseSpec(server.URL), "rec-1", Variables{Parent: "rel-2", Sequence: "2", Index: 3})
	if err != nil {
		t.Fatal(err)
	}
	if got := paths(); len(got) != 2 || got[1] != "/release/rel-2" {
		t.Fatalf("paths = %v, want the record then the chosen release", got)
	}
	if result.Fields["title"] != "Song (album version)" {
		t.Fatalf("title = %v, want the track the ordinal predicates select", result.Fields["title"])
	}
	if result.Artwork["poster"] != "rel-2" {
		t.Fatalf("poster = %q, want the chosen release's cover, not the first release's", result.Artwork["poster"])
	}
}

func TestLookupNamingParentRefusesWithoutOne(t *testing.T) {
	server, paths := releaseServer(t)
	engine := New(WithInsecureLoopback())
	for _, parent := range []string{"", "a/b", ".."} {
		_, err := engine.Lookup(context.Background(), releaseSpec(server.URL), "rec-1", Variables{Parent: parent, Sequence: "2", Index: 3})
		if !errors.Is(err, ErrLookupParentRequired) {
			t.Fatalf("parent %q: err = %v, want ErrLookupParentRequired", parent, err)
		}
	}
	if got := paths(); len(got) != 0 {
		t.Fatalf("paths = %v, want no fetch before the refusal", got)
	}
}

func TestNamesParentLooksForTheLiteralPlaceholder(t *testing.T) {
	if NamesParent(plugin.ScraperSpec{LookupTemplate: "/recording/{id}"}) {
		t.Fatal("a template without {parent} names no parent")
	}
	if !NamesParent(plugin.ScraperSpec{LookupTemplate: "/recording/{id}", ItemLookupTemplate: "/release/{parent}"}) {
		t.Fatal("an item lookup naming {parent} names a parent")
	}
	if !NamesParent(plugin.ScraperSpec{LookupTemplate: "/release/{parent}/track/{id}"}) {
		t.Fatal("a lookup naming {parent} names a parent")
	}
}

func TestMapPathsSkipUnknownOrShapeChangingValues(t *testing.T) {
	doc := map[string]any{
		"media": []any{map[string]any{"position": float64(1), "title": "Disc"}},
		"a":     map[string]any{"b": "nested"},
	}
	spec := plugin.ScraperSpec{ID: "s"}
	maps := map[string]string{"title": "media[position={sequence}].title"}
	if got := mapJSON(spec, maps, nil, doc, Variables{Sequence: "01"}, nil); got.Fields["title"] != "Disc" {
		t.Fatalf("title = %v, want the zero-stripped sequence to select position 1", got.Fields["title"])
	}
	if got := mapJSON(spec, maps, nil, doc, Variables{}, nil); len(got.Fields) != 0 {
		t.Fatalf("fields = %v, want an unknown sequence to leave the path unresolved", got.Fields)
	}
	if _, ok := (Variables{Sequence: "1].a"}).substitutePath("media[position={sequence}].title"); ok {
		t.Fatal("a sequence carrying path metacharacters must not change the path's shape")
	}
	if _, ok := (Variables{Parent: "a.b"}).substitutePath("{parent}"); ok {
		t.Fatal("a parent carrying a dot must not become a nested path")
	}
	if got, ok := (Variables{Parent: "rel-2"}).substitutePath("releases[id={parent}].title"); !ok || got != "releases[id=rel-2].title" {
		t.Fatalf("substitutePath = %q, %v", got, ok)
	}
}

func TestEntityMapDollarPathTakesTheRootArrayAsOneElement(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"name":"One"},{"name":"Two"}]`)
	}))
	t.Cleanup(server.Close)
	spec := plugin.ScraperSpec{
		ID: "root", Kind: "http-json", Endpoint: server.URL, LookupTemplate: "/x/{id}",
		EntityMaps: []plugin.EntityMap{
			{Kind: "whole", Relation: "r", Path: "$", NamePath: "0.name"},
			{Kind: "each", Relation: "r", Path: "", NamePath: "name"},
		},
	}
	result, err := New(WithInsecureLoopback()).Lookup(context.Background(), spec, "1", Variables{})
	if err != nil {
		t.Fatal(err)
	}
	var whole, each int
	for _, entity := range result.Entities {
		switch entity.Kind {
		case "whole":
			whole++
			if entity.Name != "One" {
				t.Fatalf("whole name = %q, want the root array resolved as one element", entity.Name)
			}
		case "each":
			each++
		}
	}
	if whole != 1 || each != 2 {
		t.Fatalf("whole = %d, each = %d; want 1 and 2", whole, each)
	}
}

func TestChildRowsReadPartialDateYears(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"id":"a","name":"Full","date":"1999-05-01"},{"id":"b","name":"Month","date":"2001-07"},
			{"id":"c","name":"Year","date":"2004"},{"id":"d","name":"Bad","date":"20x1-07"}]`)
	}))
	t.Cleanup(server.Close)
	spec := plugin.ScraperSpec{
		ID: "releases", Kind: "http-json", Endpoint: server.URL,
		Children: []sdk.ChildListing{{Level: "release", ListTemplate: "/r/{id}", ItemsPath: "$", Key: "id", Label: "name", Year: "date"}},
	}
	rows, err := New(WithInsecureLoopback()).ListChildren(t.Context(), spec, 1, "x", nil, Variables{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"a": 1999, "b": 2001, "c": 2004}
	for _, row := range rows {
		year, ok := want[row.Key]
		switch {
		case ok && (row.Year == nil || *row.Year != year):
			t.Fatalf("row %s year = %v, want %d", row.Key, row.Year, year)
		case !ok && row.Year != nil:
			t.Fatalf("row %s year = %d, want none for a malformed date", row.Key, *row.Year)
		}
	}
}
