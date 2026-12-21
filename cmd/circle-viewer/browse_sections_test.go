package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestDirectoryProjectsOnlyGrantedBrowseSections(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("libraries.json", []byte(`{"peer":"p","libraries":{"a":{"mode":"browse","plugin":"demo"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/manifest" {
			t.Error("unexpected media read")
			return
		}
		_, _ = w.Write([]byte(`{"libraries":[{"id":"a","pluginID":"demo"},{"id":"private","pluginID":"demo"}],
 "navigation":[{"view":"layout","libraryID":"private","layoutID":"private"},{"view":"layout","libraryID":"a","layoutID":"layout-demo"}],
 "layouts":[{"id":"private","sections":[{"id":"private","kind":"grid","source":{"kind":"all-items"}}]},
 {"id":"layout-demo","sections":[{"id":"creators","kind":"shelf","title":{"en":"Creators","fr":"Artistes"},"source":{"kind":"entity-items","entityKind":"creator"},"subtitle":"private"},
 {"id":"private","kind":"grid","source":{"kind":"all-items","fieldFilters":{"name":"private"}}},
 {"id":"private","kind":"grid","source":{"kind":"all-items","entityFilter":{"kind":"tag","name":"private"}}},
 {"id":"latest","kind":"shelf","title":"Latest","source":{"kind":"recently-added"}}]}]}`))
	}))
	defer srv.Close()
	o := owner{client: srv.Client(), endpoint: srv.URL, pin: "p", profile: "viewer"}
	w := httptest.NewRecorder()
	if !o.catalog(w, httptest.NewRequest("GET", "/catalog?library=__directory__", nil)) {
		t.Fatal("directory refused")
	}
	body := w.Body.String()
	if strings.Contains(body, "private") || !strings.Contains(body, "Artistes") || !strings.Contains(body, "Latest") || !strings.Contains(body, `"entityKind":"creator"`) {
		t.Fatal(body)
	}
}
