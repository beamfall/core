//go:build beamfall_dev_live && !beamfall_appstore

package devlive

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestPrivatePlayout(t *testing.T) {
	for _, url := range []string{"http://fixture/feed/deep", "https://example.org/deep", Provider.origin + "/deep?other=station", Provider.origin + "/other"} {
		if _, ours, err := Open(t.Context(), url); ours || err != nil {
			t.Fatalf("unexpected fixture match: %v", err)
		}
	}
	socket := filepath.Join(t.TempDir(), "s")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/feed/deep" {
			w.Header().Set("Content-Type", "video/mp2t")
			_, _ = io.WriteString(w, "station data")
			return
		}
		http.Redirect(w, r, "/feed/deep", http.StatusFound)
	})}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	defer func() { _ = server.Close(); <-done }()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	stream, _, err := openSocket(ctx, "deep", socket)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(stream.Body)
	_ = stream.Body.Close()
	if err != nil || string(data) != "station data" {
		t.Fatalf("station stream: %v", err)
	}
	if _, _, err := openSocket(ctx, "other", socket); err == nil {
		t.Fatal("playout must not follow redirects")
	}
}

func TestPrivatePlayoutEncoderUnavailable(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if _, err := exec.LookPath("ffmpeg"); err == nil {
		t.Fatal("expected empty encoder search path")
	}
	rec := httptest.NewRecorder()
	Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/feed/deep", nil))
	if rec.Code != http.StatusBadGateway || rec.Header().Get("Content-Type") == "video/mp2t" {
		t.Fatalf("unexpected station response: %d, %s", rec.Code, rec.Body.String())
	}
}

func TestPrivatePlayoutFirstBytes(t *testing.T) {
	rec := httptest.NewRecorder()
	out := streamWriter{w: rec}
	if _, err := out.Write([]byte("first packet")); err != nil {
		t.Fatal(err)
	}
	if !rec.Flushed || rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "video/mp2t" || rec.Body.String() != "first packet" {
		t.Fatal("initial media response was not flushed")
	}
}
