//go:build linux || darwin

package playback

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
)

// socketEncoder is a fake uploaded transcoder: like FFmpeg under
// StartUploadedHLSSegments, it writes init.mp4, segments from startSegment
// and the playlist to the run's Unix output sockets (CORE-4202).
type socketEncoder struct {
	segments int

	mu      sync.Mutex
	outputs []string
	errs    []error
}

func (*socketEncoder) StartHLS(context.Context, string, string, ffmpeg.Rendition) (*ffmpeg.HLSProcess, error) {
	return nil, errors.New("socketEncoder: file output is not exercised")
}

func (*socketEncoder) StartHLSSegments(context.Context, string, string, int, int, ffmpeg.Rendition) (*ffmpeg.HLSProcess, error) {
	return nil, errors.New("socketEncoder: file output is not exercised")
}

func (*socketEncoder) StartUploadedHLS(context.Context, string, ffmpeg.UploadedLiveEndpoint, ffmpeg.Rendition) (*ffmpeg.HLSProcess, error) {
	return nil, errors.New("socketEncoder: linear runs are not exercised")
}

func (*socketEncoder) StartUploadedHLSKeyframeSegments(context.Context, string, ffmpeg.UploadedLiveEndpoint, int, time.Duration, ffmpeg.Rendition) (*ffmpeg.HLSProcess, error) {
	return nil, errors.New("socketEncoder: keyframe runs are not exercised")
}

func (*socketEncoder) StartUploadedComposedHLSSegments(context.Context, string, string, ffmpeg.UploadedLiveEndpoint, ffmpeg.ComposedPicture, int, int, ffmpeg.Rendition) (*ffmpeg.HLSProcess, error) {
	return nil, errors.New("socketEncoder: composed runs are not exercised")
}

func (e *socketEncoder) StartUploadedHLSSegments(ctx context.Context, _ string, ep ffmpeg.UploadedLiveEndpoint, startSegment, _ int, _ ffmpeg.Rendition) (*ffmpeg.HLSProcess, error) {
	dir, ok := strings.CutPrefix(ep.Output, "unix:")
	if !ok {
		return nil, fmt.Errorf("socketEncoder: output %q is not a Unix socket directory", ep.Output)
	}
	e.mu.Lock()
	e.outputs = append(e.outputs, dir)
	e.mu.Unlock()
	go e.write(dir, startSegment)
	return ffmpeg.StartHLSCommand(exec.CommandContext(ctx, "sleep", "60"))
}

func (e *socketEncoder) write(dir string, first int) {
	send := func(name string, body []byte) {
		conn, err := net.Dial("unix", filepath.Join(dir, name))
		if err == nil {
			_, err = conn.Write(body)
			if cerr := conn.Close(); err == nil {
				err = cerr
			}
		}
		if err != nil {
			e.mu.Lock()
			e.errs = append(e.errs, fmt.Errorf("%s: %w", name, err))
			e.mu.Unlock()
		}
	}
	send("init.mp4", testInitSegment())
	var playlist strings.Builder
	playlist.WriteString("#EXTM3U\n#EXT-X-MAP:URI=\"init.mp4\"\n")
	for n := first; n < first+e.segments; n++ {
		send(fmt.Sprintf("seg%05d.m4s", n), validTestFragment())
		fmt.Fprintf(&playlist, "#EXTINF:4.0,\nseg%05d.m4s\n", n)
	}
	send("live.m3u8", []byte(playlist.String()))
}

func (e *socketEncoder) failures() []error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]error(nil), e.errs...)
}

// uploadedStageSessions returns sessions over a socketEncoder with
// stagedOutput set as given.
func uploadedStageSessions(t *testing.T, staged bool) (*Sessions, *socketEncoder) {
	t.Helper()
	encoder := &socketEncoder{segments: 4}
	sessions := newTestSessions(t, encoder, t.TempDir(), nil)
	t.Cleanup(func() { _ = sessions.Close() })
	sessions.stagedOutput = staged
	sessions.stopEncoder = func(p *ffmpeg.HLSProcess) { p.Kill() }
	return sessions, encoder
}

// TestUploadedRunSelectsUnixSocketStage: with staged output on, an uploaded
// run's Unix socket output is its stage. Confirmed segments past the
// publication limit stay out of the rung directory, and no stage directory
// is made for the encoder.
func TestUploadedRunSelectsUnixSocketStage(t *testing.T) {
	t.Parallel()
	sessions, encoder := uploadedStageSessions(t, true)
	sessions.uploadLimit = func() int { return 0 }
	key := SessionKey{SessionID: "session-default", MediaID: "media-alpha"}

	path, err := filePath720(sessions, key, "720p/seg00000.m4s")
	if err != nil {
		t.Fatalf("seg0: %v", err)
	}
	rungDir := filepath.Dir(path)
	assertFileBytes(t, path, validTestFragment())
	// init.mp4 publishes with or after the first segment: the seg00001
	// arrival that confirms both can be handled before init.mp4's upload is
	// read, so fetch it as a player does, which waits for it.
	initPath, err := filePath720(sessions, key, "720p/"+initSegmentName)
	if err != nil {
		t.Fatalf("init.mp4: %v", err)
	}
	if initPath != filepath.Join(rungDir, initSegmentName) {
		t.Fatalf("init.mp4 resolved to %s, want it in %s", initPath, rungDir)
	}
	assertFileBytes(t, initPath, testInitSegment())
	// The encoder has written and the playlist confirmed seg00001..3 by now;
	// give the output time to act on them, then check none was published.
	waitUntil(t, "the encoder to finish writing", func() bool {
		_, err := os.Stat(filepath.Join(rungDir, "seg00003.m4s.part"))
		return err == nil
	})
	time.Sleep(50 * time.Millisecond)
	for n := 1; n < encoder.segments; n++ {
		assertNoEntry(t, filepath.Join(rungDir, fmt.Sprintf("seg%05d.m4s", n)))
	}
	if left := generationDirs(t, rungDir); len(left) != 0 {
		t.Fatalf("an uploaded run made generation directories: %v", left)
	}
	if errs := encoder.failures(); len(errs) != 0 {
		t.Fatalf("encoder writes failed: %v", errs)
	}
}

// TestUploadedRunFallsBackToUnpacedOutput: without the stage (staged output
// off, or no Unix output on the platform) an uploaded run has no
// publication limit and publishes every segment as it is confirmed.
func TestUploadedRunFallsBackToUnpacedOutput(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]func(*Sessions){
		"staged output off": func(s *Sessions) { s.stagedOutput = false },
		"no unix output":    func(s *Sessions) { s.uploadUnixOutput = func() bool { return false } },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sessions, encoder := uploadedStageSessions(t, true)
			sessions.uploadLimit = func() int { return 0 }
			edit(sessions)
			key := SessionKey{SessionID: "session-default", MediaID: "media-alpha"}
			path, err := filePath720(sessions, key, "720p/seg00000.m4s")
			if err != nil {
				t.Fatalf("seg0: %v", err)
			}
			rungDir := filepath.Dir(path)
			for n := 1; n < encoder.segments; n++ {
				seg := filepath.Join(rungDir, fmt.Sprintf("seg%05d.m4s", n))
				waitUntil(t, seg+" published", func() bool {
					_, err := os.Stat(seg)
					return err == nil
				})
			}
			if errs := encoder.failures(); len(errs) != 0 {
				t.Fatalf("encoder writes failed: %v", errs)
			}
		})
	}
}

func TestUploadPublishLimitSelection(t *testing.T) {
	t.Parallel()
	vod := &hlsSession{durationSeconds: 120}
	linear := &hlsSession{}
	limit := func() int { return 3 }
	for _, tc := range []struct {
		name     string
		staged   bool
		unix     bool
		session  *hlsSession
		hook     func() int
		want     int
		limitNil bool
	}{
		{name: "staged vod", staged: true, unix: true, session: vod, want: 5 + leadSegments},
		{name: "staged vod, test limit", staged: true, unix: true, session: vod, hook: limit, want: 3},
		{name: "staging off", unix: true, session: vod, hook: limit, limitNil: true},
		{name: "no unix output", staged: true, session: vod, hook: limit, limitNil: true},
		{name: "linear", staged: true, unix: true, session: linear, hook: limit, limitNil: true},
	} {
		s := &Sessions{stagedOutput: tc.staged, uploadLimit: tc.hook}
		unix := tc.unix
		s.uploadUnixOutput = func() bool { return unix }
		run := &encoderRun{}
		got := s.uploadPublishLimit(run, tc.session, 5)
		if tc.limitNil {
			if got != nil || run.demand != nil {
				t.Fatalf("%s: limit set %t, demand %v, want none", tc.name, got != nil, run.demand)
			}
			continue
		}
		if got == nil || got() != tc.want {
			t.Fatalf("%s: limit missing or not %d", tc.name, tc.want)
		}
		if run.demand == nil || run.demand.limit() != 5+leadSegments {
			t.Fatalf("%s: run demand %v, want one from segment 5", tc.name, run.demand)
		}
	}
}
