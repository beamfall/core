//go:build unix

package playback

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
)

// stagedTranscoder writes what FFmpeg writes into the output directory it is
// given: init.mp4, then each fragment through a temp file and a rename, the
// -hls_flags temp_file commit the stage watcher waits for.
type stagedTranscoder struct {
	holdChild bool
	// progressChild, with holdChild, holds a child that reports progress
	// (hungEncoder), so the stall watch and pacing run on it.
	progressChild bool
	// failLaunch writes init.mp4 and then fails the launch.
	failLaunch bool
	// fragment, when set, replaces validTestFragment.
	fragment      func(n int) []byte
	segmentsToLay int
	// lastFirst lays the segments highest first, so a stage poll that sees
	// a segment also sees every later one.
	lastFirst bool
	// exitChild starts a child that exits 0: at once, or when exitGate
	// exists. holdChild takes precedence.
	exitChild bool
	exitGate  string
	// playlist writes the encoder's live.m3u8 listing the laid segments and
	// ending with ENDLIST; omitLastURI leaves the final segment out.
	playlist    bool
	omitLastURI bool

	mu         sync.Mutex
	dirs       []string
	renditions []ffmpeg.Rendition
	starts     []int
	pids       []int
}

func validTestFragment() []byte {
	return append(mp4Box("moof", make([]byte, 8)), mp4Box("mdat", []byte("media"))...)
}

func writeCommitted(dir, name string, data []byte) error {
	tmp := filepath.Join(dir, name+".tmp")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, name))
}

func (f *stagedTranscoder) StartHLS(context.Context, string, string, ffmpeg.Rendition) (*ffmpeg.HLSProcess, error) {
	return nil, errors.New("stagedTranscoder: linear runs are not exercised")
}

func (f *stagedTranscoder) StartHLSSegments(ctx context.Context, _, dir string, startSegment, _ int, rendition ffmpeg.Rendition) (*ffmpeg.HLSProcess, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dirs = append(f.dirs, dir)
	f.renditions = append(f.renditions, rendition)
	f.starts = append(f.starts, startSegment)
	if err := writeCommitted(dir, initSegmentName, testInitSegment()); err != nil {
		return nil, err
	}
	if f.failLaunch {
		return nil, errors.New("stagedTranscoder: launch failed")
	}
	count := max(f.segmentsToLay, 1)
	for i := range count {
		n := startSegment + i
		if f.lastFirst {
			n = startSegment + count - 1 - i
		}
		data := validTestFragment()
		if f.fragment != nil {
			data = f.fragment(n)
		}
		if err := writeCommitted(dir, fmt.Sprintf("seg%05d.m4s", n), data); err != nil {
			return nil, err
		}
	}
	if f.playlist {
		last := startSegment + count - 1
		if f.omitLastURI {
			last--
		}
		if err := writeCommitted(dir, stagedPlaylistName, testStagedPlaylist(startSegment, last)); err != nil {
			return nil, err
		}
	}
	var cmd *exec.Cmd
	switch {
	case f.holdChild && f.progressChild:
		argv := hungEncoder()
		cmd = exec.CommandContext(ctx, argv[0], argv[1:]...) // #nosec G204 -- a fixed test script
	case f.holdChild:
		cmd = exec.CommandContext(ctx, "sleep", "60")
	case f.exitChild && f.exitGate != "":
		cmd = exec.CommandContext(ctx, "sh", "-c", `while [ ! -e "$0" ]; do sleep 0.01; done`, f.exitGate) // #nosec G204 -- a fixed test script; the gate is a test temp path
	case f.exitChild:
		cmd = exec.CommandContext(ctx, "true")
	default:
		return &ffmpeg.HLSProcess{}, nil
	}
	proc, err := ffmpeg.StartHLSCommand(cmd)
	if err == nil {
		f.pids = append(f.pids, cmd.Process.Pid)
	}
	return proc, err
}

// testStagedPlaylist is an ended FFmpeg event playlist listing first..last.
func testStagedPlaylist(first, last int) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-TARGETDURATION:4\n#EXT-X-MEDIA-SEQUENCE:%d\n#EXT-X-MAP:URI=\"init.mp4\"\n", first)
	for n := first; n <= last; n++ {
		fmt.Fprintf(&b, "#EXTINF:4.000000,\nseg%05d.m4s\n", n)
	}
	b.WriteString("#EXT-X-ENDLIST\n")
	return []byte(b.String())
}

func (f *stagedTranscoder) launchStarts() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int(nil), f.starts...)
}

func (f *stagedTranscoder) childPids() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int(nil), f.pids...)
}

func (f *stagedTranscoder) launchDirs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.dirs...)
}

// newStagedTestSessions returns sessions with staged output switched on and a
// fast stage poll.
func newStagedTestSessions(t *testing.T, transcoder Transcoder) *Sessions {
	t.Helper()
	sessions := newTestSessions(t, transcoder, t.TempDir(), nil)
	sessions.stagedOutput = true
	sessions.stagePoll = 2 * time.Millisecond
	sessions.stopEncoder = func(p *ffmpeg.HLSProcess) { p.Kill() }
	return sessions
}

// rung720Dir is the 720p rung directory of key's session.
func rung720Dir(t *testing.T, sessions *Sessions, key SessionKey) string {
	t.Helper()
	master, err := filePath720(sessions, key, masterPlaylistName)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(filepath.Dir(master), "720p")
}

// generationDirs lists the generation entries (stage, verify, init and init
// temp) under rungDir. A missing rungDir has none.
func generationDirs(t *testing.T, rungDir string) []string {
	t.Helper()
	entries, err := os.ReadDir(rungDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		for _, prefix := range []string{stageDirPrefix, verifyDirPrefix, initDirPrefix, initTempPrefix} {
			if strings.HasPrefix(e.Name(), prefix) {
				out = append(out, e.Name())
			}
		}
	}
	return out
}

func waitNoGenerationDirs(t *testing.T, rungDir string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		left := generationDirs(t, rungDir)
		if len(left) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("generation directories left in %s: %v", rungDir, left)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func generationSuffix(t *testing.T, stageDir string) string {
	t.Helper()
	suffix, ok := strings.CutPrefix(filepath.Base(stageDir), stageDirPrefix)
	if !ok {
		t.Fatalf("launch dir %s is not a stage directory", stageDir)
	}
	return suffix
}

func TestGenerationDirsRemovedOnReplacementVerifyFailureAndLaunchFailure(t *testing.T) {
	t.Parallel()
	t.Run("replacement", func(t *testing.T) {
		t.Parallel()
		transcoder := &stagedTranscoder{holdChild: true, segmentsToLay: 2}
		sessions := newStagedTestSessions(t, transcoder)
		key := SessionKey{SessionID: "session-default", MediaID: "media-alpha"}
		rungDir := rung720Dir(t, sessions, key)

		path, err := filePath720(sessions, key, "720p/seg00000.m4s")
		if err != nil {
			t.Fatalf("seg0: %v", err)
		}
		assertFileBytes(t, path, validTestFragment())
		assertFileBytes(t, filepath.Join(rungDir, initSegmentName), testInitSegment())
		first := transcoder.launchDirs()
		if len(first) != 1 || filepath.Dir(first[0]) != rungDir {
			t.Fatalf("launch dirs = %v, want one stage under %s", first, rungDir)
		}
		gen1 := generationSuffix(t, first[0])

		if _, err := filePath720(sessions, key, "720p/seg00020.m4s"); err != nil {
			t.Fatalf("seg20: %v", err)
		}
		dirs := transcoder.launchDirs()
		if len(dirs) != 2 {
			t.Fatalf("launch dirs = %v, want a replacement launch", dirs)
		}
		gen2 := generationSuffix(t, dirs[1])
		if gen1 == gen2 {
			t.Fatalf("replacement reused generation %s", gen1)
		}
		for _, prefix := range []string{stageDirPrefix, verifyDirPrefix, initDirPrefix} {
			assertNoEntry(t, filepath.Join(rungDir, prefix+gen1))
			if _, err := os.Stat(filepath.Join(rungDir, prefix+gen2)); err != nil {
				t.Fatalf("running generation %s: %v", gen2, err)
			}
		}
		if err := sessions.Close(); err != nil {
			t.Fatal(err)
		}
		waitNoGenerationDirs(t, rungDir)
	})
	t.Run("verify failure", func(t *testing.T) {
		t.Parallel()
		transcoder := &stagedTranscoder{holdChild: true, fragment: func(int) []byte { return []byte("m4s") }}
		sessions := newStagedTestSessions(t, transcoder)
		key := SessionKey{SessionID: "session-default", MediaID: "media-alpha"}
		rungDir := rung720Dir(t, sessions, key)

		if _, err := filePath720(sessions, key, "720p/seg00000.m4s"); err == nil {
			t.Fatal("served a segment whose staged fragment failed verification")
		}
		if len(transcoder.launchDirs()) == 0 {
			t.Fatal("no launch")
		}
		waitNoGenerationDirs(t, rungDir)
		assertNoEntry(t, filepath.Join(rungDir, "seg00000.m4s"))
		assertNoEntry(t, filepath.Join(rungDir, initSegmentName))
	})
	t.Run("launch failure", func(t *testing.T) {
		t.Parallel()
		transcoder := &stagedTranscoder{failLaunch: true}
		sessions := newStagedTestSessions(t, transcoder)
		key := SessionKey{SessionID: "session-default", MediaID: "media-alpha"}
		rungDir := rung720Dir(t, sessions, key)

		if _, err := filePath720(sessions, key, "720p/seg00000.m4s"); err == nil {
			t.Fatal("a failed launch served a segment")
		}
		if len(transcoder.launchDirs()) == 0 {
			t.Fatal("no launch")
		}
		if left := generationDirs(t, rungDir); len(left) != 0 {
			t.Fatalf("failed launch left generation directories: %v", left)
		}
		assertNoEntry(t, filepath.Join(rungDir, initSegmentName))
	})
}

func TestUnsupportedPlatformFetchUsesDirectOutput(t *testing.T) {
	t.Parallel()
	transcoder := &stagedTranscoder{}
	sessions := newStagedTestSessions(t, transcoder)
	sessions.stageSupported = func() bool { return false }
	key := SessionKey{SessionID: "session-default", MediaID: "media-alpha"}
	rungDir := rung720Dir(t, sessions, key)

	path, err := filePath720(sessions, key, "720p/seg00000.m4s")
	if err != nil {
		t.Fatalf("seg0: %v", err)
	}
	if dirs := transcoder.launchDirs(); len(dirs) != 1 || dirs[0] != rungDir {
		t.Fatalf("launch dirs = %v, want the rung directory %s", dirs, rungDir)
	}
	assertFileBytes(t, path, validTestFragment())
	if left := generationDirs(t, rungDir); len(left) != 0 {
		t.Fatalf("unsupported platform created generation directories: %v", left)
	}
}

// TestStagedOutputInactiveByDefault pins L3b's production default: launches
// write straight into the rung directory.
func TestStagedOutputInactiveByDefault(t *testing.T) {
	t.Parallel()
	transcoder := &stagedTranscoder{}
	sessions := newTestSessions(t, transcoder, t.TempDir(), nil)
	key := SessionKey{SessionID: "session-default", MediaID: "media-alpha"}
	rungDir := rung720Dir(t, sessions, key)

	if _, err := filePath720(sessions, key, "720p/seg00000.m4s"); err != nil {
		t.Fatalf("seg0: %v", err)
	}
	if dirs := transcoder.launchDirs(); len(dirs) != 1 || dirs[0] != rungDir {
		t.Fatalf("launch dirs = %v, want the rung directory %s", dirs, rungDir)
	}
	if left := generationDirs(t, rungDir); len(left) != 0 {
		t.Fatalf("default sessions created generation directories: %v", left)
	}
}

func TestInitFirstColdLaunchServesValidatedInit(t *testing.T) {
	t.Parallel()
	transcoder := &stagedTranscoder{holdChild: true}
	sessions := newStagedTestSessions(t, transcoder)
	held := make(chan struct{})
	release := make(chan struct{})
	var holdOnce sync.Once
	sessions.stageBeforeCommit = func(int) {
		holdOnce.Do(func() {
			close(held)
			<-release
		})
	}
	key := SessionKey{SessionID: "session-default", MediaID: "media-alpha"}
	rungDir := rung720Dir(t, sessions, key)

	type fetch struct {
		path string
		err  error
	}
	fetched := make(chan fetch, 1)
	go func() {
		path, err := filePath720(sessions, key, "720p/"+initSegmentName)
		fetched <- fetch{path, err}
	}()
	select {
	case <-held:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("the cold init fetch never reached the first fragment commit")
	}
	dirs := transcoder.launchDirs()
	if len(dirs) != 1 {
		close(release)
		t.Fatalf("launch dirs = %v, want one cold launch", dirs)
	}
	// The encoder has written init.mp4 into its stage, but nothing is public
	// until the first fragment commits, so the fetch is still waiting.
	assertFileBytes(t, filepath.Join(dirs[0], initSegmentName), testInitSegment())
	assertNoEntry(t, filepath.Join(rungDir, initSegmentName))
	select {
	case got := <-fetched:
		close(release)
		t.Fatalf("init fetch returned before the first commit: %+v", got)
	case <-time.After(20 * time.Millisecond):
	}
	close(release)

	select {
	case got := <-fetched:
		if got.err != nil {
			t.Fatalf("init fetch: %v", got.err)
		}
		if got.path != filepath.Join(rungDir, initSegmentName) {
			t.Fatalf("init fetch path = %s, want the public rung init", got.path)
		}
		assertFileBytes(t, got.path, testInitSegment())
	case <-time.After(5 * time.Second):
		t.Fatal("init fetch did not return after the first commit")
	}
	gen := generationSuffix(t, dirs[0])
	assertFileBytes(t, filepath.Join(rungDir, initDirPrefix+gen, initSegmentName), testInitSegment())
}
