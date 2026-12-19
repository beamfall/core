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

	"github.com/beamfall/core/internal/capabilities"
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

func TestPrivatePlayoutReleaseStamp(t *testing.T) {
	version, commit := capabilities.ReleaseVersion, capabilities.ReleaseCommit
	t.Cleanup(func() { capabilities.ReleaseVersion, capabilities.ReleaseCommit = version, commit })
	for _, stamp := range [][2]string{{"v1.4.0", ""}, {"development", "abc123"}, {"developmentx", ""}} {
		capabilities.ReleaseVersion, capabilities.ReleaseCommit = stamp[0], stamp[1]
		if _, ours, err := Open(t.Context(), Provider.origin+"/deep"); ours || err != nil {
			t.Fatalf("stamped build %v opened a fixture: %v", stamp, err)
		}
	}
	for _, v := range []string{"development", "development+src.8d6e6781b631"} {
		capabilities.ReleaseVersion, capabilities.ReleaseCommit = v, ""
		if !Unstamped() {
			t.Fatalf("development build %q refused", v)
		}
	}
}

// A viewer that stops reading must not hold a playout slot.
func TestPrivatePlayoutStalledClient(t *testing.T) {
	stall := writeStall
	writeStall = 200 * time.Millisecond
	t.Cleanup(func() { writeStall = stall })
	result := make(chan error, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		out := &streamWriter{w: w}
		chunk := make([]byte, 64<<10)
		for {
			if _, err := out.Write(chunk); err != nil {
				result <- err
				return
			}
		}
	}))
	defer server.Close()
	conn, err := net.Dial("tcp", server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := io.WriteString(conn, "GET /feed/deep HTTP/1.1\r\nHost: fixture\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("stalled write reported no error")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("stalled viewer still holds the stream")
	}
}
