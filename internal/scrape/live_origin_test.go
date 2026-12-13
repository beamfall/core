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

// A redirect target can carry a provider credential in its query (CORE-3995):
// whether the hop is refused, malformed or ends in a bad status, the error
// names none of it.
func TestOpenLiveOriginErrorsNeverCarryTheRedirectTarget(t *testing.T) {
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "gone", http.StatusNotFound)
	}))
	defer failing.Close()
	for name, location := range map[string]string{
		"refused scheme":   "http://cdn.example.invalid/live/9?token=redirect-secret",
		"malformed target": "http://cdn.example.invalid/%zz?token=redirect-secret",
		"bad status":       failing.URL + "/live/9?token=redirect-secret",
	} {
		t.Run(name, func(t *testing.T) {
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", location)
				w.WriteHeader(http.StatusFound)
			}))
			defer origin.Close()
			_, err := New(WithInsecureLoopback()).OpenLiveOrigin(t.Context(), origin.URL+"/ch/7", nil)
			if err == nil {
				t.Fatal("redirect to a refused target succeeded")
			}
			for _, secret := range []string{"redirect-secret", "token=", "/live/9", "%zz"} {
				if strings.Contains(err.Error(), secret) {
					t.Fatalf("error %q leaks %q", err, secret)
				}
			}
		})
	}
}
