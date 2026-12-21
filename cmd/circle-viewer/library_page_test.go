package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestLibraryPageChecksOwnerAndPlaybackPolicy(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Variables map[string]any }
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			t.Error(err)
			return
		}
		v := q.Variables
		if v["libraryID"] != "a" || v["query"] != "match" || v["offset"] != float64(12) || v["quality"] != "HD" || r.Header.Get("X-Beamfall-Profile") != "viewer" {
			t.Errorf("wrong scope %v", v)
		}
		w.Write([]byte(`{"data":{"libraryItems":{"total":24,"items":[{"id":"ok","libraryID":"a","mediaClass":"audio","playsAlone":true},{"id":"secret","libraryID":"b"},{"id":"secret","libraryID":"a","locked":true}],"letters":[{"letter":"M","offset":12,"count":3}],"facets":{"decades":[2000]}}}}`))
	}))
	defer srv.Close()
	o := owner{client: srv.Client(), endpoint: srv.URL, pin: "p", profile: "viewer"}
	read := func(opts string) (bool, string) {
		req := httptest.NewRequest("GET", "/catalog?library=a&index=library&q=match&value="+url.QueryEscape(opts), nil)
		w := httptest.NewRecorder()
		ok := o.catalogIndex(w, req, library{ID: "a", Plugin: "example"}, 12)
		return ok, w.Body.String()
	}
	ok, body := read(`{"libraryID":"b","limit":4,"sort":"title","direction":"asc","quality":"HD"}`)
	if !ok || strings.Contains(body, "secret") || !strings.Contains(body, `"playsAlone":true`) || !strings.Contains(body, `"more":true`) || !strings.Contains(body, `"letter":"M"`) {
		t.Fatal(body)
	}
	for _, opts := range []string{`{"limit":101,"sort":"title","direction":"asc"}`, `{"limit":1,"sort":"random","direction":"asc"}`, `{"limit":1,"sort":"unknown","direction":"asc"}`} {
		if ok, _ := read(opts); ok {
			t.Fatal(opts)
		}
	}
}

func TestDiscoveryChecksSeedAndLibrary(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Query     string
			Variables map[string]any
		}
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			t.Error(err)
			return
		}
		switch {
		case strings.HasPrefix(q.Query, "query Media("):
			if q.Variables["id"] == "different" {
				w.Write([]byte(`{"data":{"media":{"id":"different","libraryID":"b"}}}`))
				return
			}
			w.Write([]byte(`{"data":{"media":{"id":"seed","libraryID":"a","mediaClass":"audio"}}}`))
		case strings.HasPrefix(q.Query, "query RadioGenerate("):
			if q.Variables["rulesJSON"] != `{"libraryID":"a"}` {
				t.Error("missing library scope")
			}
			if q.Variables["seedID"] != "seed" && (q.Variables["seedKind"] != "preset" || q.Variables["seedID"] != "time-of-day" || q.Variables["tuningJSON"] != `{"hourOfDay":0}`) {
				t.Error("wrong seed")
			}
			w.Write([]byte(`{"data":{"stationGenerate":{"candidates":[{"mediaID":"ok","libraryID":"a"},{"mediaID":"secret","libraryID":"b"}]}}}`))
		case strings.HasPrefix(q.Query, "query RelatedMedia("):
			if q.Variables["mediaID"] != "seed" {
				t.Error("wrong seed")
			}
			w.Write([]byte(`{"data":{"relatedMedia":[{"id":"ok","libraryID":"a"},{"id":"secret","libraryID":"a","locked":true},{"id":"secret","libraryID":"b"}]}}`))
		default:
			t.Error("unexpected operation")
		}
	}))
	defer srv.Close()
	o := owner{client: srv.Client(), endpoint: srv.URL, pin: "p", profile: "viewer"}
	for _, mode := range []string{"browse", "direct"} {
		req := httptest.NewRequest("GET", "/catalog?library=a&index=preset&value=time-of-day&hour=0", nil)
		w := httptest.NewRecorder()
		ok := o.catalogIndex(w, req, library{ID: "a", Plugin: "example", Mode: mode}, 0)
		if ok != (mode == "direct") || strings.Contains(w.Body.String(), "secret") || ok && !strings.Contains(w.Body.String(), `"id":"ok"`) {
			t.Fatal(mode, w.Body.String())
		}
	}
	for _, index := range []string{"related", "station"} {
		for _, id := range []string{"seed", "different"} {
			req := httptest.NewRequest("GET", "/catalog?library=a&index="+index+"&value="+id, nil)
			w := httptest.NewRecorder()
			ok := o.catalogIndex(w, req, library{ID: "a", Plugin: "example", Mode: "direct"}, 0)
			if ok != (id == "seed") || strings.Contains(w.Body.String(), "secret") || ok && !strings.Contains(w.Body.String(), `"id":"ok"`) {
				t.Fatalf("%s %s %s", index, id, w.Body.String())
			}
		}
	}
}
