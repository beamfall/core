package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestScopedCatalogIndexes(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("libraries.json", []byte(`{"peer":"p","libraries":{"a":{"mode":"browse","plugin":"example"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	var collectionReads int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/manifest" {
			_, _ = w.Write([]byte(`{"navigation":[{"libraryID":"a","layoutID":"home"}],"layouts":[{"id":"home","sections":[{"source":{"kind":"entity-items","entityKind":"person","creditRole":"writer"}}]}],"libraries":[{"id":"a","pluginID":"example"},{"id":"b","pluginID":"example"}]}`))
			return
		}
		var q struct {
			Query     string
			Variables map[string]any
		}
		if r.Header.Get("X-Beamfall-Profile") != "viewer" || json.NewDecoder(r.Body).Decode(&q) != nil {
			t.Error("missing profile or malformed request")
			return
		}
		switch {
		case strings.HasPrefix(q.Query, "query LibraryFolder("):
			if q.Variables["path"] != "" && q.Variables["path"] != "/secret/test" {
				t.Error("unverified path")
			}
			_, _ = w.Write([]byte(`{"data":{"libraryFolder":{"folders":[{"name":"Visible","path":"/secret/test"},{"name":"/secret/root","path":"/secret/root"}],"items":[{"id":"allowed","libraryID":"a"},{"id":"secret","libraryID":"b"}]}}}`))
		case strings.HasPrefix(q.Query, "query LibraryEntities("):
			if q.Variables["query"] == "oasis" && strings.Contains(q.Query, "query:$query") {
				_, _ = w.Write([]byte(`{"data":{"libraryEntities":{"kind":"parent","total":1,"items":[{"id":"one","title":"Oasis"}]}}}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":{"libraryEntities":{"kind":"parent","items":[{"id":"one","title":"Visible"},{"id":"secret","locked":true}]}}}`))
		case strings.HasPrefix(q.Query, "query Entity("):
			if q.Variables["id"] != "one" {
				t.Error("unchecked parent")
			}
			_, _ = w.Write([]byte(`{"data":{"entity":{"id":"one","relatedEntities":[{"direction":"child","archetype":"container","items":[{"id":"part","title":"Child","libraryID":"a"},{"id":"secret","title":"secret","libraryID":"b"},{"id":"secret-missing","title":"secret"}]},{"direction":"parent","archetype":"container","items":[{"id":"secret"}]}]}}}`))
		case strings.HasPrefix(q.Query, "query SourceItems("):
			if q.Variables["creditRole"] == "writer" && q.Variables["entityKind"] == "person" {
				_, _ = w.Write([]byte(`{"data":{"sourceItems":[{"libraryID":"a","id":"one","title":"Visible"},{"libraryID":"b","id":"secret"}]}}`))
				return
			}
			if q.Variables["entityID"] == "part" {
				if q.Variables["offset"] == float64(36) {
					_, _ = w.Write([]byte(`{"data":{"sourceItems":[{"libraryID":"a","id":"track37"},{"libraryID":"b","id":"secret"}]}}`))
					return
				}
				_, _ = w.Write([]byte(`{"data":{"sourceItems":[{"libraryID":"a","id":"allowed"},{"libraryID":"b","id":"secret"}]}}`))
				return
			}
			if q.Variables["libraryID"] != "a" || q.Variables["kind"] != "recently-added" {
				t.Error("wrong shelf")
			}
			_, _ = w.Write([]byte(`{"data":{"sourceItems":[{"id":"allowed","libraryID":"a"},{"id":"secret","libraryID":"b"},{"id":"secret","libraryID":"a","locked":true}]}}`))
		case strings.HasPrefix(q.Query, "query Collections("):
			_, _ = w.Write([]byte(`{"data":{"collections":[{"libraryID":"a","id":"one","name":"Set","private":false,"memberCount":2},{"libraryID":"a","id":"secret","name":"secret","private":true},{"libraryID":"a","id":"unknown","name":"secret"},{"libraryID":"a","id":"trash","name":"secret","private":false,"trashedAt":"today"},{"libraryID":"b","id":"other","name":"secret","private":false}]}}`))
		case strings.HasPrefix(q.Query, "query CollectionItems("):
			collectionReads++
			if q.Variables["value"] != "one" {
				t.Error("unapproved collection")
			}
			_, _ = w.Write([]byte(`{"data":{"sourceItems":[{"libraryID":"a","id":"allowed","title":"entry"},{"libraryID":"a","id":"secret","locked":true},{"libraryID":"b","id":"secret"}]}}`))
		case strings.HasPrefix(q.Query, "query LibraryItems("):
			if q.Variables["offset"] == float64(50000) && q.Variables["sort"] == "title" && strings.Contains(q.Query, "letters{letter offset count}") {
				_, _ = w.Write([]byte(`{"data":{"libraryItems":{"total":50100,"letters":[{"letter":"Z","offset":50000,"count":100}],"items":[{"id":"secret","locked":true,"libraryID":"a"},{"id":"row","libraryID":"a"}]}}}`))
				return
			}
			if q.Variables["sort"] == "field:creator" && q.Variables["libraryID"] == "a" {
				_, _ = w.Write([]byte(`{"data":{"libraryItems":{"total":3,"items":[{"libraryID":"a","id":"row","subtitle":{"en":"Credit"}},{"libraryID":"b","id":"secret"},{"libraryID":"a","id":"secret","locked":true}]}}}`))
				return
			}
			if q.Variables["libraryID"] != "a" {
				t.Error("wrong library")
			}
			if q.Variables["groupFilters"] != nil && q.Variables["groupFilters"].(map[string]any)["genre"] != "Action" {
				t.Error("missing category")
			}
			_, _ = w.Write([]byte(`{"data":{"libraryItems":{"facets":{"groupings":[{"kind":"genre","title":{"en":"Genre"},"values":["Action"]}]},"items":[{"libraryID":"a","id":"allowed","mediaClass":"video"},{"libraryID":"b","id":"secret"}]}}}`))
		default:
			t.Error("unexpected API")
		}
	}))
	defer srv.Close()
	o := owner{client: srv.Client(), endpoint: srv.URL, pin: "p", profile: "viewer"}
	for _, tc := range []struct{ path, want string }{
		{"a&index=browse&value=%7B%22sort%22:%22field:creator%22,%22direction%22:%22asc%22%7D", "Credit"}, {"a&index=browse&offset=50000&value=%7B%22sort%22:%22title%22,%22direction%22:%22asc%22%7D", `"position":50001`}, {"a&index=browse&offset=50000&value=%7B%22sort%22:%22title%22,%22direction%22:%22asc%22%7D", `"letter":"Z"`}, {"a&index=browse&value=bad", ""}, {"b&index=browse", ""}, {"a&index=folders", "root (2)"}, {"a&index=containers&kind=person&role=undeclared", ""}, {"a&index=folders", "Visible"}, {"a&index=folders&value=%5B%22Visible%22%5D", "allowed"}, {"a&index=folders&value=%5B%22..%22%5D", ""}, {"a&index=containers&kind=person&role=writer", "Visible"},
		{"a&index=containers&kind=parent&q=oasis", "Oasis"}, {"a&index=containers&kind=parent", "Visible"}, {"a&index=containers&kind=parent&value=one", "Child"}, {"a&index=containers&kind=parent&value=secret", ""}, {"a&index=containers&kind=parent&value=one&part=secret&start=0", ""}, {"a&index=containers&kind=parent&value=one&part=part&start=0", "allowed"},
		{"a&index=shelf&kind=recently-added", "allowed"}, {"a&index=shelf&kind=collection", ""}, {"b&index=shelf&kind=recently-added", ""},
		{"a&index=containers&kind=parent&value=one&part=part&start=36", "track37"},
		{"a&index=containers&kind=parent&value=one&part=secret&start=36", ""},
		{"a&index=collections", "Set"}, {"a&index=categories", "Action"}, {"a&index=collections&value=one", "allowed"}, {"a&index=categories&kind=genre&value=Action", "hasSpecs"}, {"a&index=collections&value=secret", ""}, {"a&index=collections&value=trash", ""}, {"b&index=categories", ""}, {"a&index=categories&value=Action", ""}, {"a&index=other", ""},
	} {
		w := httptest.NewRecorder()
		ok := o.catalog(w, httptest.NewRequest("GET", "/circles/catalog?library="+tc.path, nil))
		if ok != (tc.want != "") || !strings.Contains(w.Body.String(), tc.want) || strings.Contains(w.Body.String(), "secret") {
			t.Errorf("wrong projection for %s", tc.path)
		}
	}
	if collectionReads != 1 {
		t.Error("incorrect collection authorization")
	}
}
