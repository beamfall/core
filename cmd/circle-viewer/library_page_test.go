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
		_, _ = w.Write([]byte(`{"data":{"libraryItems":{"total":24,"items":[{"id":"secret","libraryID":"b"},{"id":"ok","libraryID":"a","mediaClass":"audio","playsAlone":true,"engagement":{"positionSeconds":31}},{"id":"secret","libraryID":"a","locked":true}],"letters":[{"letter":"M","offset":12,"count":3}],"facets":{"decades":[2000]}}}}`))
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
	if !ok || strings.Contains(body, "engagement") || strings.Contains(body, "secret") || !strings.Contains(body, `"pageOffset":1`) || !strings.Contains(body, `"span":3`) || !strings.Contains(body, `"playsAlone":true`) || !strings.Contains(body, `"more":true`) || !strings.Contains(body, `"letter":"M"`) {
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
				_, _ = w.Write([]byte(`{"data":{"media":{"id":"different","libraryID":"b"}}}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":{"media":{"id":"seed","libraryID":"a","mediaClass":"audio"}}}`))
		case strings.HasPrefix(q.Query, "query RadioGenerate("):
			if q.Variables["rulesJSON"] != `{"libraryID":"a"}` {
				t.Error("missing library scope")
			}
			if q.Variables["seedID"] != "seed" && (q.Variables["seedKind"] != "preset" || q.Variables["seedID"] != "time-of-day" || q.Variables["tuningJSON"] != `{"hourOfDay":0}`) {
				t.Error("wrong seed")
			}
			_, _ = w.Write([]byte(`{"data":{"stationGenerate":{"candidates":[{"mediaID":"ok","libraryID":"a"},{"mediaID":"secret","libraryID":"b"}]}}}`))
		case strings.HasPrefix(q.Query, "query RelatedMedia("):
			if q.Variables["mediaID"] != "seed" {
				t.Error("wrong seed")
			}
			_, _ = w.Write([]byte(`{"data":{"relatedMedia":[{"id":"ok","libraryID":"a"},{"id":"secret","libraryID":"a","locked":true},{"id":"secret","libraryID":"b"}]}}`))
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

func TestOwnerKeepsProfileActivityPrivate(t *testing.T) {
	if strings.Contains(catalogFields, "engagement") {
		t.Fatal("activity requested by catalog")
	}
	o := owner{}
	for _, opts := range []string{
		`{"limit":1,"sort":"plays","direction":"asc"}`,
		`{"limit":1,"sort":"last-watched","direction":"asc"}`,
		`{"limit":1,"sort":"rating","direction":"desc"}`,
		`{"limit":1,"sort":"title","direction":"asc","watch":"watched"}`,
		`{"limit":1,"sort":"title","direction":"asc","minRating":4}`,
	} {
		req := httptest.NewRequest("GET", "/catalog?library=a&index=library&value="+url.QueryEscape(opts), nil)
		if o.catalogIndex(httptest.NewRecorder(), req, library{ID: "a", Mode: "browse"}, 0) {
			t.Error(opts)
		}
	}
	for _, kind := range []string{"recently-played", "next-up", "most-played", "continue-watching"} {
		req := httptest.NewRequest("GET", "/catalog?library=a&index=shelf&kind="+kind, nil)
		if o.catalogIndex(httptest.NewRecorder(), req, library{ID: "a", Mode: "browse"}, 0) {
			t.Error(kind)
		}
	}
}

func TestCoreOriginRequiredBeforeEnrollment(t *testing.T) {
	for _, raw := range []string{"http://127.0.0.1:8080", "http://[::1]", "https://core.example"} {
		if !validCoreOrigin(raw) {
			t.Error(raw)
		}
	}
	for _, raw := range []string{"", "http://core.example", "http://127.0.0.1.example", "https://user@core.example", "https://core.example/path", "https://core.example?token=secret", "file:///test"} {
		if validCoreOrigin(raw) {
			t.Error(raw)
		}
	}
}
