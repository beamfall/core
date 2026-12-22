package ffmpeg

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"runtime"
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

// newUnixUploadSink is newUploadSink over Unix sockets, the output core gives
// FFmpeg on Linux and macOS (CORE-3940): one socket per file name in a
// private directory, each connection carrying one whole file.
func newUnixUploadSink(t *testing.T) (*uploadSink, UploadedLiveEndpoint) {
	t.Helper()
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("Unix socket output is used on Linux and macOS only")
	}
	// A short directory, so every socket path fits sun_path.
	sockets, err := os.MkdirTemp("", "bfup")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockets) })
	return listenUnixUploadSink(t, sockets), UploadedLiveEndpoint{Output: "unix:" + sockets, Secret: uploadSinkToken}
}

// listenUnixUploadSink listens on one socket per expected file in sockets and
// collects what FFmpeg writes to them.
func listenUnixUploadSink(t *testing.T, sockets string) *uploadSink {
	t.Helper()
	s := &uploadSink{dir: t.TempDir(), got: map[string]bool{}}
	var handlers sync.WaitGroup
	t.Cleanup(handlers.Wait) // runs after the listeners close below
	names := []string{"init.mp4", "index.m3u8", "live.m3u8"}
	for i := range 32 {
		names = append(names, fmt.Sprintf("seg%05d.m4s", i))
	}
	for _, name := range names {
		l, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(sockets, name), Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
		handlers.Go(func() {
			for {
				conn, err := l.Accept()
				if err != nil {
					return
				}
				data, err := io.ReadAll(conn)
				_ = conn.Close()
				if err != nil {
					continue
				}
				tmp := filepath.Join(s.dir, "."+name)
				if os.WriteFile(tmp, data, 0o600) != nil || os.Rename(tmp, filepath.Join(s.dir, name)) != nil {
					continue
				}
				s.mu.Lock()
				s.got[name] = true
				s.mu.Unlock()
			}
		})
	}
	return s
}

// uploadSinks are the outputs the real-encode tests run against.
var uploadSinks = []struct {
	name string
	open func(*testing.T) (*uploadSink, UploadedLiveEndpoint)
}{{"http", newUploadSink}, {"unix", newUnixUploadSink}}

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
	s.awaitUploads(t, names...)
}

// awaitUploads waits for every named file to be recorded. FFmpeg does not
// wait for the response to its last PUT before exiting, so the sink can still
// be handling that upload after the encode has returned.
func (s *uploadSink) awaitUploads(t *testing.T, names ...string) {
	t.Helper()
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

// uploadedSource synthesizes a short H.264/AAC source with embedded text for the uploaded
// starters.
func uploadedSource(t *testing.T) string {
	t.Helper()
	requireSegmentFFmpeg(t)
	src := filepath.Join(t.TempDir(), "source.mkv")
	// The upload sink has no WebVTT sockets. Automatic subtitle selection
	// must not make an otherwise valid video upload fail (CORE-4986).
	sub := filepath.Join(t.TempDir(), "track.srt")
	if err := os.WriteFile(sub, []byte("1\n00:00:01,000 --> 00:00:05,000\nExample\n\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	synthesizeSegmentSource(t, src,
		"-f", "lavfi", "-i", "testsrc=size=64x64:rate=25:duration=6",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=6",
		"-i", sub, "-map", "0:v", "-map", "1:a", "-map", "2:s", "-c:s", "srt",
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
// file uploaded over loopback PUT, and again over Unix sockets, then probes
// the uploaded playlist.
//
// io:ffmpeg-start-uploaded-hls
func TestStartUploadedHLSRealEncode(t *testing.T) {
	src := uploadedSource(t)
	for _, sinkKind := range uploadSinks {
		t.Run(sinkKind.name, func(t *testing.T) {
			sink, ep := sinkKind.open(t)
			proc, err := New().StartUploadedHLS(context.Background(), src, ep, Rendition{Height: 64, VideoKbps: 200})
			if err != nil {
				t.Fatal(err)
			}
			if err := proc.Wait(); err != nil {
				t.Fatalf("encode: %v", err)
			}
			sink.awaitUploads(t, "index.m3u8", "init.mp4", "seg00000.m4s")
			requireUploadedStreams(t, filepath.Join(sink.dir, "index.m3u8"))
		})
	}
}

// TestStartUploadedHLSSegmentsRealEncode restarts the absolute-offset
// segmenter at segment 1 with its output uploaded over loopback PUT and over
// Unix sockets.
//
// io:ffmpeg-start-uploaded-hls-segments
func TestStartUploadedHLSSegmentsRealEncode(t *testing.T) {
	src := uploadedSource(t)
	for _, sinkKind := range uploadSinks {
		t.Run(sinkKind.name, func(t *testing.T) {
			sink, ep := sinkKind.open(t)
			proc, err := New().StartUploadedHLSSegments(context.Background(), src, ep, 1, 2, Rendition{Height: 64, VideoKbps: 200})
			if err != nil {
				t.Fatal(err)
			}
			sink.waitUploaded(t, proc, "live.m3u8", "seg00001.m4s")
			if sink.uploaded("seg00000.m4s") {
				t.Fatal("restart at segment 1 uploaded segment 0")
			}
			requireUploadedStreams(t, filepath.Join(sink.dir, "live.m3u8"))
		})
	}
}

// TestStartUploadedHLSKeyframeSegmentsRealEncode runs the keyframe-cut
// stream-copy segmenter with its output uploaded over loopback PUT and over
// Unix sockets.
//
// io:ffmpeg-start-uploaded-hls-keyframe-segments
func TestStartUploadedHLSKeyframeSegmentsRealEncode(t *testing.T) {
	src := uploadedSource(t)
	for _, sinkKind := range uploadSinks {
		t.Run(sinkKind.name, func(t *testing.T) {
			sink, ep := sinkKind.open(t)
			proc, err := New().StartUploadedHLSKeyframeSegments(context.Background(), src, ep, 0, 0, Rendition{CopyVideo: true})
			if err != nil {
				t.Fatal(err)
			}
			sink.waitUploaded(t, proc, "live.m3u8", "seg00000.m4s")
			requireUploadedStreams(t, filepath.Join(sink.dir, "live.m3u8"))
		})
	}
}

// TestStartUploadedComposedHLSSegmentsRealEncode composes a graphics picture
// over real audio with the segments uploaded over loopback PUT and over Unix
// sockets.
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
	for _, sinkKind := range uploadSinks {
		t.Run(sinkKind.name, func(t *testing.T) {
			sink, ep := sinkKind.open(t)
			proc, err := New().StartUploadedComposedHLSSegments(context.Background(), audio, dir, ep, ComposedPicture{GraphicsPath: graphics}, 0, 2,
				Rendition{Height: 720, VideoKbps: 1500, AudioCodec: "aac", AudioChannels: 2})
			if err != nil {
				t.Fatal(err)
			}
			sink.waitUploaded(t, proc, "live.m3u8", "seg00000.m4s")
			requireUploadedStreams(t, filepath.Join(sink.dir, "live.m3u8"))
		})
	}
}

func TestOnDemandMotionSearch(t *testing.T) {
	r := Rendition{Height: 720, VideoKbps: 4000, SourceVideoCodec: "h264", SourceVideoBitDepth: 8}
	check := func(want bool) {
		t.Helper()
		io := uploadedSegmentIO(segmentIO{outputArgs: []string{"sink"}}, r, "darwin", "arm64")
		expected := "sink"
		if want {
			expected = "-x264-params subme=1:me=dia sink"
		}
		if got := strings.Join(io.outputArgs, " "); got != expected {
			t.Fatalf("got %q, want %q", got, expected)
		}
	}
	check(false)
	r.PreferThroughput = true
	check(true)
	r.quality = QualityHigh
	check(false)
	r.quality = QualityLow
	check(false)
	r.quality = QualityBalanced
	check(true)
	r.VideoKbps = 1800
	check(false)
	r.VideoKbps = 4000
	r.hwAccel = HWAccelVideoToolbox
	check(false)
}

func TestSingleScaleArgs(t *testing.T) {
	base := Rendition{Height: 720, SourceVideoCodec: "h264", SourceVideoBitDepth: 8}
	for _, codec := range []string{"", "h264"} {
		r := base
		r.VideoCodec = codec
		if got := singleScaleArgs(r, "darwin", "arm64"); len(got) != 2 || got[0] != "-filter_threads" || got[1] != "2" {
			t.Fatalf("codec %q arguments = %q", codec, got)
		}
	}
	if singleScaleArgs(base, "linux", "arm64") != nil || singleScaleArgs(base, "darwin", "amd64") != nil {
		t.Fatal("unexpected filter override outside Apple silicon")
	}
	for name, change := range map[string]func(*Rendition){
		"hardware":      func(r *Rendition) { r.hwAccel = HWAccelVideoToolbox },
		"copy":          func(r *Rendition) { r.CopyVideo = true },
		"audio":         func(r *Rendition) { r.AudioOnly = true },
		"other size":    func(r *Rendition) { r.Height = 1080 },
		"other input":   func(r *Rendition) { r.SourceVideoCodec = "hevc" },
		"other output":  func(r *Rendition) { r.VideoCodec = "hevc" },
		"unknown depth": func(r *Rendition) { r.SourceVideoBitDepth = 0 },
		"tone map":      func(r *Rendition) { r.ColorTransfer = "smpte2084" },
		"interlaced":    func(r *Rendition) { r.FieldOrder = "tt" },
		"anamorphic":    func(r *Rendition) { r.SampleAspectRatio = "4:3" },
		"subtitle":      func(r *Rendition) { *r = r.WithBurnSubtitle(1) },
	} {
		r := base
		change(&r)
		if got := singleScaleArgs(r, "darwin", "arm64"); got != nil {
			t.Errorf("%s got %q", name, got)
		}
	}
}
