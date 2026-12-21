package scrape

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFeedResponseBudget(t *testing.T) {
	data := "<rss><channel><!--" + strings.Repeat("a", 8<<20) + "--><item><guid>1</guid><title>One</title></item></channel></rss>"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/large" {
			w.Write([]byte(strings.Repeat("x", (10<<20)+1)))
			return
		}
		w.Write([]byte(data))
	}))
	defer srv.Close()
	engine := New(WithInsecureLoopback())
	result, err := engine.FetchFeed(t.Context(), srv.URL, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if doc, err := ParseFeed(result.Data); err != nil || len(doc.Entries) != 1 {
		t.Fatalf("entries=%d err=%v", len(doc.Entries), err)
	}
	if _, err := engine.FetchFeed(t.Context(), srv.URL+"/large", "", "", ""); !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("oversize feed: %v", err)
	}
	if _, err := engine.FetchConditional(t.Context(), srv.URL, "", ""); !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("general document: %v", err)
	}
	custom := New(WithInsecureLoopback(), WithMaxResponseBytes(5<<20))
	if _, err := custom.FetchFeed(t.Context(), srv.URL, "", "", ""); !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("explicit cap: %v", err)
	}
}
