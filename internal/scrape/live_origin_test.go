package scrape

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOpenLiveOriginSendsHeadersAndStreamsBody(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Tuner-Key") != "s3cret" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		_, _ = io.WriteString(w, "live-bytes")
	}))
	defer origin.Close()
	body, err := New(WithInsecureLoopback()).OpenLiveOrigin(t.Context(), origin.URL+"/ch/7?token=abc", []LiveOriginHeader{{Name: "X-Tuner-Key", Value: "s3cret"}})
	if err != nil {
		t.Fatalf("OpenLiveOrigin: %v", err)
	}
	defer body.Close()
	got, _ := io.ReadAll(body)
	if string(got) != "live-bytes" {
		t.Fatalf("body = %q", got)
	}
}

func TestOpenLiveOriginPinsHeaderedRedirectsToTheOrigin(t *testing.T) {
	var leaked bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked = r.Header.Get("X-Tuner-Key") != ""
		_, _ = io.WriteString(w, "elsewhere")
	}))
	defer other.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/stream", http.StatusFound)
	}))
	defer origin.Close()
	engine := New(WithInsecureLoopback())
	rawURL := origin.URL + "/ch/7?token=abc"
	_, err := engine.OpenLiveOrigin(t.Context(), rawURL, []LiveOriginHeader{{Name: "X-Tuner-Key", Value: "s3cret"}})
	if err == nil {
		t.Fatal("headered live origin followed a cross-origin redirect")
	}
	if leaked {
		t.Fatal("origin header reached another origin")
	}
	for _, secret := range []string{rawURL, "token=abc", "s3cret", "/ch/7"} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error %q leaks %q", err, secret)
		}
	}
	// Without headers, an anonymous origin may bounce through a CDN as other
	// media payloads do.
	body, err := engine.OpenLiveOrigin(t.Context(), rawURL, nil)
	if err != nil {
		t.Fatalf("anonymous redirect: %v", err)
	}
	_ = body.Close()
}

func TestOpenLiveOriginRefusesWithoutLeakingTheURL(t *testing.T) {
	engine := New()
	rawURL := "http://tuner.example.invalid/ch/7?token=abc"
	if _, err := engine.OpenLiveOrigin(t.Context(), rawURL, nil); err == nil || strings.Contains(err.Error(), "token=abc") || strings.Contains(err.Error(), "/ch/7") {
		t.Fatalf("plain-http origin: err = %v", err)
	}
}
