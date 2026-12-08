package ffmpeg

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// uploadSink is a loopback HTTP PUT sink standing in for core's
// pre-publication upload boundary: it stores every file FFmpeg uploads under
// the run's token in dir, so the real-encode tests below can probe the result
// exactly as core would publish it.
type uploadSink struct {
	dir string
	mu  sync.Mutex
	got map[string]bool
}

const uploadSinkToken = "uploadsinktoken0123456789abcdef"

func newUploadSink(t *testing.T) (*uploadSink, UploadedLiveEndpoint) {
	t.Helper()
	s := &uploadSink{dir: t.TempDir(), got: map[string]bool{}}
	prefix := "/" + uploadSinkToken + "/out/r/"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name, ok := strings.CutPrefix(r.URL.Path, prefix)
		if r.Method != http.MethodPut || !ok || name == "" || name == "." || name == ".." || path.Base(name) != name {
			http.Error(w, "refused", http.StatusForbidden)
			return
		}
		data, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := os.WriteFile(filepath.Join(s.dir, name), data, 0o600); err != nil { // #nosec G703 -- name is one path element checked above, written under the test-owned dir.
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		s.mu.Lock()
		s.got[name] = true
		s.mu.Unlock()
	}))
	t.Cleanup(srv.Close)
	return s, UploadedLiveEndpoint{Output: srv.URL + "/" + uploadSinkToken + "/out/r", Secret: uploadSinkToken}
}

// uploaded reports whether FFmpeg has PUT the named file.
func (s *uploadSink) uploaded(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.got[name]
}

// waitUploaded waits for every named file to be uploaded, then stops proc.
func (s *uploadSink) waitUploaded(t *testing.T, proc *HLSProcess, names ...string) {
	t.Helper()
	defer proc.Stop()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		done := true
		for _, name := range names {
			done = done && s.uploaded(name)
		}
		if done {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("FFmpeg did not upload %v within the deadline", names)
}

// uploadedSource synthesizes a short H.264/AAC source for the uploaded
// starters.
func uploadedSource(t *testing.T) string {
	t.Helper()
	requireSegmentFFmpeg(t)
	src := filepath.Join(t.TempDir(), "source.mkv")
	synthesizeSegmentSource(t, src,
		"-f", "lavfi", "-i", "testsrc=size=64x64:rate=25:duration=6",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=6",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-g", "25",
		"-c:a", "aac")
	return src
}

func requireUploadedStreams(t *testing.T, playlist string) {
	t.Helper()
	probe := probeSegmentStreams(t, playlist, "stream=codec_type")
	for _, want := range []string{"codec_type=video", "codec_type=audio"} {
		if !strings.Contains(probe, want) {
			t.Fatalf("uploaded rendition is missing %s:\n%s", want, probe)
		}
	}
}

// TestStartUploadedHLSRealEncode transcodes a real source with every output
// file uploaded over loopback PUT, then probes the uploaded playlist.
//
// io:ffmpeg-start-uploaded-hls
func TestStartUploadedHLSRealEncode(t *testing.T) {
	src := uploadedSource(t)
	sink, ep := newUploadSink(t)
	proc, err := New().StartUploadedHLS(context.Background(), src, ep, Rendition{Height: 64, VideoKbps: 200})
	if err != nil {
		t.Fatal(err)
	}
	if err := proc.Wait(); err != nil {
		t.Fatalf("encode: %v", err)
	}
	for _, name := range []string{"index.m3u8", "init.mp4", "seg00000.m4s"} {
		if !sink.uploaded(name) {
			t.Fatalf("FFmpeg did not upload %s", name)
		}
	}
	requireUploadedStreams(t, filepath.Join(sink.dir, "index.m3u8"))
}

// TestStartUploadedHLSSegmentsRealEncode restarts the absolute-offset
// segmenter at segment 1 with its output uploaded over loopback PUT.
//
// io:ffmpeg-start-uploaded-hls-segments
func TestStartUploadedHLSSegmentsRealEncode(t *testing.T) {
	src := uploadedSource(t)
	sink, ep := newUploadSink(t)
	proc, err := New().StartUploadedHLSSegments(context.Background(), src, ep, 1, 2, Rendition{Height: 64, VideoKbps: 200})
	if err != nil {
		t.Fatal(err)
	}
	sink.waitUploaded(t, proc, "live.m3u8", "seg00001.m4s")
	if sink.uploaded("seg00000.m4s") {
		t.Fatal("restart at segment 1 uploaded segment 0")
	}
	requireUploadedStreams(t, filepath.Join(sink.dir, "live.m3u8"))
}

// TestStartUploadedHLSKeyframeSegmentsRealEncode runs the keyframe-cut
// stream-copy segmenter with its output uploaded over loopback PUT.
//
// io:ffmpeg-start-uploaded-hls-keyframe-segments
func TestStartUploadedHLSKeyframeSegmentsRealEncode(t *testing.T) {
	src := uploadedSource(t)
	sink, ep := newUploadSink(t)
	proc, err := New().StartUploadedHLSKeyframeSegments(context.Background(), src, ep, 0, 0, Rendition{CopyVideo: true})
	if err != nil {
		t.Fatal(err)
	}
	sink.waitUploaded(t, proc, "live.m3u8", "seg00000.m4s")
	requireUploadedStreams(t, filepath.Join(sink.dir, "live.m3u8"))
}

// TestStartUploadedComposedHLSSegmentsRealEncode composes a graphics picture
// over real audio with the segments uploaded over loopback PUT.
//
// io:ffmpeg-start-uploaded-composed-hls-segments
func TestStartUploadedComposedHLSSegmentsRealEncode(t *testing.T) {
	requireComposeCapableFFmpeg(t)
	root := t.TempDir()
	audio := filepath.Join(root, "song.mp3")
	synthesizeAudio(t, audio)
	graphics := filepath.Join(root, "song.cdg")
	if err := os.WriteFile(graphics, graphicsTrack(6), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "precompute")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	sink, ep := newUploadSink(t)
	proc, err := New().StartUploadedComposedHLSSegments(context.Background(), audio, dir, ep, ComposedPicture{GraphicsPath: graphics}, 0, 2,
		Rendition{Height: 720, VideoKbps: 1500, AudioCodec: "aac", AudioChannels: 2})
	if err != nil {
		t.Fatal(err)
	}
	sink.waitUploaded(t, proc, "live.m3u8", "seg00000.m4s")
	requireUploadedStreams(t, filepath.Join(sink.dir, "live.m3u8"))
}
