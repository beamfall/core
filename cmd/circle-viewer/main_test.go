package main

import (
	"context"
	"encoding/json"
	st "github.com/beamfall/core/internal/streamtoken"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestOwnerPolicy(t *testing.T) {
	t.Chdir(t.TempDir())
	enabled := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/manifest":
			_, _ = w.Write([]byte(`{"libraries":[{"id":"a","pluginID":"demo"},{"id":"b","pluginID":"other"}]}`))
		case "/api/graphql":
			var q struct{ Query string }
			if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
				t.Error(err)
				return
			}
			if !enabled {
				w.WriteHeader(403)
				return
			}
			_, _ = w.Write([]byte(`{"data":{"currentSession":{"profileID":"owner","deviceRole":"viewer"},"media":{"id":"media-1","libraryID":"a"}}}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	o := owner{client: srv.Client(), endpoint: srv.URL, pin: "pinned", profile: "owner", guest: "visitor", session: "one"}
	o.tokens = st.NewService([]byte(random()), time.Now)
	o.tokens.SetCircleLeaseResolver(&o)
	ctx := context.Background()
	policy := func(mode string) {
		b, e := json.Marshal(map[string]any{"peer": "pinned", "libraries": map[string]share{"a": {Plugin: "demo", Mode: mode}, "b": {Plugin: "demo", Mode: "direct"}}})
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile("libraries.json", b, 0600); e != nil {
			t.Fatal(e)
		}
	}
	policy("direct")
	token, e := o.issue(ctx, "one", "media-1")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = o.tokens.VerifyCircle(ctx, token, o.binding("one", "media-1")); e != nil {
		t.Fatal(e)
	}
	if _, e = o.tokens.VerifyCircle(ctx, token, o.binding("one", "other")); e == nil {
		t.Fatal("accepted different media")
	}
	if _, e = o.tokens.VerifyCircle(ctx, token, o.binding("one", "")); e == nil {
		t.Fatal("accepted stream lease as catalog")
	}
	o.session = "two"
	if _, e = o.tokens.VerifyCircle(ctx, token, o.binding("one", "media-1")); e == nil {
		t.Fatal("old session accepted")
	}
	for _, mode := range []string{"private", "unknown", "browse", "direct", "fallback"} {
		policy(mode)
		libs, e := o.libraries(ctx)
		if e != nil {
			t.Fatal(e)
		}
		if _, ok := libs["b"]; ok {
			t.Fatal("plugin changed")
		}
		if _, ok := libs["a"]; ok != (mode == "direct" || mode == "fallback" || mode == "browse") {
			t.Fatal(mode)
		}
		_, e = o.issue(ctx, "two", "media-1")
		if (e == nil) != (mode == "direct" || mode == "fallback") {
			t.Fatal(mode, e)
		}
	}
	enabled = false
	if _, e = o.issue(ctx, "two", ""); e == nil {
		t.Fatal("refused Viewer still active")
	}
}

func TestRejectUntrustedMediaTargets(t *testing.T) {
	o := owner{endpoint: "https://owner.invalid"}
	for _, path := range []string{"//other.invalid/steal", "http://owner.invalid/api/media/direct/x", "../outside", "%2e%2e/outside", "/admin"} {
		if _, err := o.call(t.Context(), path, nil, ""); err != errDenied {
			t.Errorf("accepted %q", path)
		}
	}
}

func TestHLSStreamChildren(t *testing.T) {
	for _, child := range []string{"master.m3u8", "source/index.m3u8", "720p/init.mp4", "audio/en/segment-0001.m4s"} {
		if !segment.MatchString(child) {
			t.Errorf("refused safe child %q", child)
		}
	}
	for _, child := range []string{"../other", "source/../file", "source//index.m3u8", "/absolute", "%2e%2e/file", "file?token=x", "a\\b", "source/."} {
		if segment.MatchString(child) {
			t.Errorf("accepted invalid child %q", child)
		}
	}
}

func TestPairingRequiresPendingRequest(t *testing.T) {
	for _, approved := range []bool{false, true} {
		t.Run(map[bool]string{false: "pending", true: "auto-approved"}[approved], func(t *testing.T) {
			var paths []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.URL.Path)
				switch r.URL.Path {
				case "/api/pairing-requests":
					_, _ = w.Write([]byte(`{"code":"first","requestSecret":"old"}`))
				case "/api/pairing-requests/regenerate":
					if approved {
						w.WriteHeader(http.StatusForbidden)
						return
					}
					_, _ = w.Write([]byte(`{"code":"fresh","requestSecret":"new"}`))
				case "/api/pairing-requests/cancel":
					w.WriteHeader(http.StatusNoContent)
				default:
					t.Errorf("unexpected call %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()
			o := owner{client: srv.Client(), endpoint: srv.URL}
			next, err := o.pendingViewer(t.Context())
			if len(paths) < 2 || paths[1] != "/api/pairing-requests/regenerate" {
				t.Fatal(paths)
			}
			if approved {
				if err == nil || next.RequestSecret != "" || len(paths) != 3 || paths[2] != "/api/pairing-requests/cancel" {
					t.Fatalf("auto-join accepted or not canceled: %v", paths)
				}
			} else if err != nil || next.Code != "fresh" || next.RequestSecret != "new" {
				t.Fatalf("pending request not renewed: %v", err)
			}
		})
	}
}

func TestStopOnlyReleasesLastMatchingPlayback(t *testing.T) {
	calls := make(chan string, 3)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Query     string
			Variables map[string]string
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || r.URL.Path != "/api/graphql" || r.Header.Get("X-Beamfall-Profile") != "viewer" || body.Query != "mutation EndPlayback($mediaId: ID!) { endPlayback(mediaId: $mediaId) }" {
			t.Error("unexpected stop request")
			w.WriteHeader(400)
			return
		}
		calls <- body.Variables["mediaId"]
		_, _ = w.Write([]byte(`{"data":{"endPlayback":true}}`))
	}))
	defer srv.Close()
	s := stream{ID: "media", Session: "one", Until: time.Now().Add(time.Hour)}
	o := owner{profile: "viewer", endpoint: srv.URL, client: srv.Client(), streams: map[string]stream{"direct": s, "fallback": s}}
	ctx := context.Background()
	if o.stop(ctx, "two", "media", "direct") || o.stop(ctx, "one", "other", "direct") || o.stop(ctx, "one", "media", "unknown") {
		t.Fatal("unbound stop accepted")
	}
	if !o.stop(ctx, "one", "media", "direct") || len(calls) != 0 {
		t.Fatal("stopped active second player")
	}
	if !o.stop(ctx, "one", "media", "fallback") || len(calls) != 1 || <-calls != "media" {
		t.Fatal("last stop did not end playback")
	}
	if o.stop(ctx, "one", "media", "fallback") || len(calls) != 0 {
		t.Fatal("stop replay")
	}
}
func TestProgressRequiresCurrentMatchingHandleAndPlayPolicy(t *testing.T) {
	t.Chdir(t.TempDir())
	writes := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/manifest" {
			_, _ = w.Write([]byte(`{"libraries":[{"id":"a","pluginID":"demo"}]}`))
			return
		}
		if r.Header.Get("X-Beamfall-Profile") != "viewer" {
			t.Error("lost profile binding")
		}
		var q struct{ Variables map[string]any }
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			t.Error(err)
			return
		}
		if q.Variables["mediaID"] != nil {
			if q.Variables["mediaID"] != "sample" || q.Variables["durationSeconds"] != float64(300) || q.Variables["positionSeconds"] != float64(123) {
				t.Error("incorrect progress")
			}
			writes++
			_, _ = w.Write([]byte(`{"data":{"reportPlayback":{"mediaID":"sample"}}}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":{"media":{"id":"sample","libraryID":"a"}}}`))
	}))
	defer srv.Close()
	o := owner{client: srv.Client(), endpoint: srv.URL, profile: "viewer", pin: "peer", session: "active", streams: map[string]stream{"handle": {ID: "sample", Session: "active", Until: time.Now().Add(time.Hour), Duration: 300}}}
	ctx := context.Background()
	event := checkpoint{Key: "handle", PositionSeconds: 123, Paused: true, EventTimeMS: time.Now().UnixMilli()}
	for _, mode := range []string{"direct", "fallback", "browse", "private"} {
		if err := os.WriteFile("libraries.json", []byte(`{"peer":"peer","libraries":{"a":{"plugin":"demo","mode":"`+mode+`"}}}`), 0600); err != nil {
			t.Fatal(err)
		}
		if o.progress(ctx, "other", "sample", event) || o.progress(ctx, "active", "wrong", event) {
			t.Fatal("wrong binding")
		}
		bad := event
		bad.PositionSeconds = 301
		if o.progress(ctx, "active", "sample", bad) {
			t.Fatal("invalid position")
		}
		if o.progress(ctx, "active", "sample", event) != (mode == "direct" || mode == "fallback") {
			t.Fatal(mode)
		}
	}
	if writes != 2 {
		t.Fatalf("got %d writes", writes)
	}
}
func TestOwnerSpecsReadOnlyProjection(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("libraries.json", []byte(`{"peer":"peer","libraries":{"a":{"plugin":"demo","mode":"browse"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/manifest":
			_, _ = w.Write([]byte(`{"libraries":[{"id":"a","pluginID":"demo"}]}`))
		case "/api/graphql":
			var q struct{ Variables map[string]string }
			if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
				t.Error(err)
				return
			}
			if q.Variables["mediaID"] == "sample" {
				_, _ = w.Write([]byte(`{"data":{"mediaTracks":{"versions":[{"id":"private","label":"private","resolution":"4K","hdr":"hdr10","videoCodec":"hevc","audioTracks":[{"codec":"eac3","channels":6,"default":true,"language":"private"}]}]}}}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":{"media":{"id":"sample","libraryID":"a"}}}`))
		default:
			t.Error("unexpected negotiation")
		}
	}))
	defer srv.Close()
	o := owner{client: srv.Client(), endpoint: srv.URL, profile: "viewer", pin: "peer"}
	r := httptest.NewRequest("GET", "/circles/specs/sample", nil)
	w := httptest.NewRecorder()
	if !o.specs(w, r, "sample") || w.Body.String() != `{"id":"sample","versions":[{"resolution":"4K","videoCodec":"hevc","hdr":"hdr10","audioTracks":[{"codec":"eac3","channels":6,"default":true}]}]}`+"\n" {
		t.Fatalf("wrong projection %s", w.Body.String())
	}
	if o.specs(httptest.NewRecorder(), r, "other") {
		t.Error("wrong subject accepted")
	}
	if err := os.WriteFile("libraries.json", []byte(`{"peer":"peer","libraries":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if o.specs(httptest.NewRecorder(), r, "sample") {
		t.Error("withdrawn library accepted")
	}
}

func TestPeerBookBindsPartsToStream(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("libraries.json", []byte(`{"peer":"peer","libraries":{"a":{"plugin":"demo","mode":"fallback"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	var hls atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/manifest":
			_, _ = w.Write([]byte(`{"libraries":[{"id":"a","pluginID":"demo"}]}`))
		case "/api/graphql":
			_, _ = w.Write([]byte(`{"data":{"media":{"id":"sample","libraryID":"a"}}}`))
		case "/api/playback-info":
			if hls.Load() {
				_, _ = w.Write([]byte(`{"mediaClass":"audio","streams":[{"kind":"hls","url":"/api/media/hls/token/index.m3u8"}],"parts":[{"ordinal":0},{"ordinal":1}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"mediaClass":"audio","timeline":{"durationSeconds":80,"resumableAudio":true},"streams":[{"kind":"direct-play","url":"/api/media/direct/token"}],"parts":[{"ordinal":0,"selector":"a.first","startSeconds":0,"durationSeconds":80},{"ordinal":1,"selector":"b.second","startSeconds":80,"durationSeconds":20}]}`))
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer srv.Close()
	o := owner{client: srv.Client(), endpoint: srv.URL, profile: "viewer", pin: "peer", session: "s", streams: map[string]stream{}}
	r := httptest.NewRequest("POST", "/", strings.NewReader("{}"))
	r.Header.Set("X-Circle-Session", "s")
	w := httptest.NewRecorder()
	if !o.play(w, r, "sample") {
		t.Fatal("play rejected")
	}
	var got struct {
		Parts           []audioPart
		StopKey         string
		DurationSeconds int
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	grant := o.streams[got.StopKey]
	if len(got.Parts) != 2 || got.DurationSeconds != 100 || grant.Duration != 100 || !grant.Parts["b.second"] || grant.Parts["other"] {
		t.Fatal("incomplete timeline or incorrect part grant")
	}
	hls.Store(true)
	w = httptest.NewRecorder()
	r = httptest.NewRequest("POST", "/", strings.NewReader("{}"))
	var fallback struct {
		Kind        string
		PrimaryOnly bool
		Parts       []audioPart
	}
	if !o.play(w, r, "sample") || json.Unmarshal(w.Body.Bytes(), &fallback) != nil || fallback.Kind != "hls" || !fallback.PrimaryOnly || len(fallback.Parts) != 0 {
		t.Fatal("expected primary HLS fallback", w.Body.String())
	}
}
