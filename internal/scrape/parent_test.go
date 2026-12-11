package scrape

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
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
		"media": []any{map[string]any{"position": json.Number("1"), "title": "Disc"}},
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

// A release's tracks list as one level: rows flatten disc by disc, take the
// disc position as their sequence, carry detail strings and stop at MaxItems
// across discs (CORE-3814).
func TestChildRowsFlattenGroupsWithGroupSequenceAndDetail(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/release/rel-2":
			fmt.Fprint(w, `{"media":[
				{"position":1,"format":"CD","tracks":[
					{"id":"t1","title":"One","position":1,"country":"GB","length":200},
					{"id":"t2","title":"Two","position":2,"country":" ","flag":true}]},
				{"position":2,"format":"CD"},
				{"position":"2b","tracks":[{"id":"t3","title":"Three","position":1}]},
				{"position":3,"tracks":[{"id":"t4","title":"Four","position":1}]}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	listing := sdk.ChildListing{
		Level: "track", ListTemplate: "/release/{id}", GroupsPath: "media", GroupSequence: "position",
		ItemsPath: "tracks", Key: "id", Label: "title", Index: "position",
		Detail: []string{"country", "missing", "length", "flag"}, MaxItems: 3,
	}
	spec := plugin.ScraperSpec{ID: "releases", Kind: "http-json", Endpoint: server.URL, Children: []sdk.ChildListing{listing}}
	rows, err := New(WithInsecureLoopback()).ListChildren(t.Context(), spec, 1, "rel-2", nil, Variables{})
	if err != nil {
		t.Fatal(err)
	}
	want := []ChildRow{
		{Key: "t1", Label: "One", Sequence: new("1"), Index: new(1), Detail: []string{"GB", "200"}},
		{Key: "t2", Label: "Two", Sequence: new("1"), Index: new(2), Detail: []string{"true"}},
		{Key: "t3", Label: "Three", Sequence: new("2b"), Index: new(1)},
	}
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("rows = %s, want %s", childRowsString(rows), childRowsString(want))
	}

	listing.GroupsPath = "nowhere"
	spec.Children = []sdk.ChildListing{listing}
	if _, err := New(WithInsecureLoopback()).ListChildren(t.Context(), spec, 1, "rel-2", nil, Variables{}); err == nil {
		t.Fatal("a groups path that does not resolve listed rows")
	}
}

func childRowsString(rows []ChildRow) string {
	var out []string
	for _, row := range rows {
		seq, index := "<nil>", "<nil>"
		if row.Sequence != nil {
			seq = *row.Sequence
		}
		if row.Index != nil {
			index = fmt.Sprint(*row.Index)
		}
		out = append(out, fmt.Sprintf("{%s %s seq=%s index=%s detail=%q}", row.Key, row.Label, seq, index, row.Detail))
	}
	return fmt.Sprint(out)
}

// A non-container map's KindRelations resolve into links to the Entities a
// sibling map hydrated in the same lookup (CORE-3814).
func TestKindRelationsResolveSiblingLinks(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"title":"Album B","artist-credit":[{"name":"One"},{"name":"Two"}],"label":[{"name":"Label"}]}`)
	}))
	t.Cleanup(server.Close)
	spec := plugin.ScraperSpec{
		ID: "release", Kind: "http-json", Endpoint: server.URL, LookupTemplate: "/release/{id}",
		EntityMaps: []plugin.EntityMap{
			{Kind: "album", Relation: "album-track", Path: "$", NamePath: "title", KindRelations: map[string]string{"album-artist": "credited"}},
			{Kind: "artist", Relation: "credited", Path: "artist-credit", NamePath: "name"},
			{Kind: "label", Relation: "released-by", Path: "label", NamePath: "name"},
		},
	}
	result, err := New(WithInsecureLoopback()).Lookup(t.Context(), spec, "rel-2")
	if err != nil {
		t.Fatal(err)
	}
	var album *EntityResult
	for i := range result.Entities {
		if result.Entities[i].Kind == "album" {
			album = &result.Entities[i]
		} else if len(result.Entities[i].Links) != 0 {
			t.Fatalf("%s links = %+v, want none", result.Entities[i].Kind, result.Entities[i].Links)
		}
	}
	if album == nil {
		t.Fatalf("entities = %+v, want an album", result.Entities)
	}
	want := []EntityLink{{Relation: "album-artist", Kind: "artist", Name: "One", SortOrder: new(0)}, {Relation: "album-artist", Kind: "artist", Name: "Two", SortOrder: new(1)}}
	if !reflect.DeepEqual(album.Links, want) || !reflect.DeepEqual(album.LinkRelations, []string{"album-artist"}) {
		t.Fatalf("album links = %+v (%v), want %+v", album.Links, album.LinkRelations, want)
	}
}
