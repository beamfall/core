package playback

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beamfall/core/internal/encderiv"
	"github.com/beamfall/core/internal/ffmpeg"
	"golang.org/x/sys/unix"
)

func newTestSessions(t testing.TB, transcoder Transcoder, dir string, now func() time.Time) *Sessions {
	t.Helper()
	s, err := NewSessions(transcoder, dir, now)
	if s != nil {
		// Unit tests share a deliberately small workspace filesystem. Exercise
		// admission independently of the production 5 GiB default headroom.
		s.SetScratchBudget(0, 1)
	}
	return ownTestSessions(t, s, err)
}

// newTestSessionsInDir waits out a lock that only a forked child still holds:
// parallel tests start subprocesses, and between fork and exec the child has a
// copy of every descriptor, so a directory just closed by an earlier instance
// can stay flocked for a moment (CORE-2739).
func newTestSessionsInDir(t testing.TB, transcoder Transcoder, dir string, now func() time.Time) *Sessions {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	s, err := NewSessionsInDir(transcoder, dir, now)
	for errors.Is(err, unix.EWOULDBLOCK) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		s, err = NewSessionsInDir(transcoder, dir, now)
	}
	if s != nil {
		s.SetScratchBudget(0, 1)
	}
	return ownTestSessions(t, s, err)
}

func ownTestSessions(t testing.TB, s *Sessions, err error) *Sessions {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

// Bare-path helpers support fixtures that control the session lifetime. Use
// LiveArtifactShaped when the test exercises concurrent teardown.
func (s *Sessions) FilePath(ctx context.Context, key SessionKey, src string, durationSeconds, videoWidth, videoHeight int, audioCopy bool, name string) (string, error) {
	return s.FilePathPriority(ctx, key, src, durationSeconds, videoWidth, videoHeight, audioCopy, false, VideoSignal{}, PriorityNormal, name)
}

func (s *Sessions) FilePathPriority(ctx context.Context, key SessionKey, src string, durationSeconds, videoWidth, videoHeight int, audioCopy, degraded bool, sourceVideo VideoSignal, priority Priority, name string) (string, error) {
	return s.FilePathPriorityWithBurnSubtitle(ctx, key, src, durationSeconds, videoWidth, videoHeight, audioCopy, degraded, sourceVideo, -1, priority, name)
}

func (s *Sessions) FilePathPriorityWithBurnSubtitle(ctx context.Context, key SessionKey, src string, durationSeconds, videoWidth, videoHeight int, audioCopy, degraded bool, sourceVideo VideoSignal, burnSubtitleIndex int, priority Priority, name string) (string, error) {
	return s.FilePathPriorityWithBurnSubtitleAudio(ctx, key, src, durationSeconds, videoWidth, videoHeight, audioCopy, degraded, sourceVideo, burnSubtitleIndex, ffmpeg.AudioProfile{}, priority, name)
}

func (s *Sessions) FilePathPriorityWithBurnSubtitleAudio(ctx context.Context, key SessionKey, src string, durationSeconds, videoWidth, videoHeight int, audioCopy, degraded bool, sourceVideo VideoSignal, burnSubtitleIndex int, audioProfile ffmpeg.AudioProfile, priority Priority, name string) (string, error) {
	return s.FilePathPriorityWithBurnSubtitleAudioLadder(ctx, key, src, durationSeconds, videoWidth, videoHeight, audioCopy, degraded, copyEvidenceCaps(), sourceVideo, burnSubtitleIndex, audioProfile, priority, name)
}

func (s *Sessions) FilePathPriorityWithBurnSubtitleAudioLadder(ctx context.Context, key SessionKey, src string, durationSeconds, videoWidth, videoHeight int, audioCopy, degraded bool, caps ladderCaps, sourceVideo VideoSignal, burnSubtitleIndex int, audioProfile ffmpeg.AudioProfile, priority Priority, name string) (string, error) {
	return s.FilePathPriorityWithBurnSubtitleAudioLadderMap(ctx, key, src, durationSeconds, videoWidth, videoHeight, audioCopy, degraded, caps, sourceVideo, burnSubtitleIndex, audioProfile, nil, priority, name)
}

func (s *Sessions) FilePathPriorityWithBurnSubtitleAudioLadderMap(ctx context.Context, key SessionKey, src string, durationSeconds, videoWidth, videoHeight int, audioCopy, degraded bool, caps ladderCaps, sourceVideo VideoSignal, burnSubtitleIndex int, audioProfile ffmpeg.AudioProfile, audioStreamIndex *int, priority Priority, name string) (string, error) {
	return s.FilePathShaped(ctx, key, src, durationSeconds, videoWidth, videoHeight, audioCopy, degraded, caps, sourceVideo, burnSubtitleIndex, audioProfile, audioStreamIndex, StreamShape{}, priority, name)
}

func (s *Sessions) FilePathShaped(ctx context.Context, key SessionKey, src string, durationSeconds, videoWidth, videoHeight int, audioCopy, degraded bool, caps ladderCaps, sourceVideo VideoSignal, burnSubtitleIndex int, audioProfile ffmpeg.AudioProfile, audioStreamIndex *int, shape StreamShape, priority Priority, name string) (string, error) {
	artifact, err := s.LiveArtifactShaped(ctx, key, src, durationSeconds, videoWidth, videoHeight, audioCopy, degraded, caps, sourceVideo, burnSubtitleIndex, audioProfile, audioStreamIndex, shape, priority, name)
	if err != nil {
		return "", err
	}
	defer artifact.Release()
	return artifact.path, artifact.validate(true)
}

func testArtifactForPath(s *Sessions, key SessionKey, path string) (*LiveArtifact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.sessions[key]
	if h == nil {
		return nil, ErrSessionEvicted
	}
	h.scratch.users++
	return &LiveArtifact{manager: s, session: h, scratch: h.scratch, path: path}, nil
}

func requireScratchMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("scratch %s still present: %v", path, err)
	}
}

func (s *Sessions) removeScratchFixture(path string) error {
	return os.RemoveAll(filepath.Join(s.dir, filepath.Base(path)))
}

func TestNewSessionsCreatesDefaultAndValidatesExplicitRoot(t *testing.T) {
	data := t.TempDir()
	def := filepath.Join(data, "transcode")
	requireScratchMissing(t, def)
	newTestSessions(t, nil, data, nil)
	if info, err := os.Stat(def); err != nil || !info.IsDir() {
		t.Fatalf("default scratch = %v, %v", info, err)
	}

	missing := filepath.Join(data, "missing")
	if s, err := NewSessionsInDir(nil, missing, nil); err == nil {
		_ = s.Close()
		t.Fatal("constructor accepted a missing explicit root")
	}
	requireScratchMissing(t, missing)
	file := filepath.Join(data, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if s, err := NewSessionsInDir(nil, file, nil); err == nil {
		_ = s.Close()
		t.Fatal("constructor accepted a regular file as the explicit root")
	}
}

func TestNewSessionsCreatesMissingDataDirectory(t *testing.T) {
	data := filepath.Join(t.TempDir(), "missing", "data")
	requireScratchMissing(t, data)
	s := newTestSessions(t, nil, data, nil)
	for _, dir := range []string{data, s.ScratchDir()} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !info.IsDir() || info.Mode().Perm() != 0o700 {
			t.Errorf("%s mode = %v, want a private directory", dir, info.Mode())
		}
	}
}

func TestNewSessionsInDirReleasesRootAfterStartupPanic(t *testing.T) {
	want := errors.New("scratch startup panic")
	for name, option := range map[string]SessionsOption{
		"option": func(*Sessions) { panic(want) },
		"read": WithScratchReadDir(func(fs.FS, string) ([]fs.DirEntry, error) {
			panic(want)
		}),
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			func() {
				defer func() {
					if got := recover(); got != want {
						t.Fatalf("constructor panicked with %v, want %v", got, want)
					}
				}()
				s, err := NewSessionsInDir(nil, root, nil, option)
				if s != nil {
					_ = s.Close()
				}
				t.Errorf("constructor returned without a startup panic: %v", err)
			}()
			newTestSessionsInDir(t, nil, root, nil)
		})
	}
}

func TestNewSessionsUsesLexicalDataDirForDefaultScratch(t *testing.T) {
	dataDir := t.TempDir()
	otherDir := t.TempDir()
	child := filepath.Join(otherDir, "child")
	if err := os.Mkdir(child, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(dataDir, "alias")
	if err := os.Symlink(child, alias); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(otherDir, "transcode", "session-42", "marker")
	seedScratchFile(t, marker)

	// The default follows Store's lexical data path before resolving scratch.
	configured := alias + "/.."
	s := newTestSessions(t, nil, configured, nil)
	want, err := filepath.EvalSymlinks(filepath.Join(dataDir, "transcode"))
	if err != nil {
		t.Fatal(err)
	}
	if s.ScratchDir() != want {
		t.Fatalf("locked root = %q, want %q", s.ScratchDir(), want)
	}
	if resolved, err := ResolveDefaultScratchDir(configured); err != nil || resolved != want {
		t.Fatalf("reported default root = %q, %v, want %q", resolved, err, want)
	}
	if got := string(mustRead(t, marker)); got != "stale" {
		t.Fatalf("unrelated scratch marker changed: %q", got)
	}
}

func TestNewSessionsRejectsEmptyExplicitRootBeforeSweeping(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	marker := filepath.Join(dir, "session-42", "marker")
	seedScratchFile(t, marker)
	if s, err := NewSessionsInDir(nil, "", nil); err == nil {
		_ = s.Close()
		t.Error("constructor accepted an empty explicit root")
	}
	if got := string(mustRead(t, marker)); got != "stale" {
		t.Fatalf("working-directory marker changed: %q", got)
	}
}

func requireScratchLocked(t *testing.T, root string) {
	t.Helper()
	s, err := NewSessionsInDir(nil, root, nil)
	if s != nil {
		_ = s.Close()
	}
	if !errors.Is(err, unix.EWOULDBLOCK) {
		t.Fatalf("constructor for %s returned %v, want a lock conflict", root, err)
	}
}

func TestNewSessionsRejectsLiveRootAndAliasBeforeSweep(t *testing.T) {
	s := newTestSessions(t, &fakeTranscoder{}, t.TempDir(), nil)
	path, err := filePath720(s, SessionKey{SessionID: "owner"}, masterPlaylistName)
	if err != nil {
		t.Fatal(err)
	}
	want := mustRead(t, path)
	orphan := filepath.Join(s.dir, "session-42", "marker")
	seedScratchFile(t, orphan)
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(s.dir, alias); err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{s.dir, alias} {
		requireScratchLocked(t, root)
		if got := mustRead(t, path); string(got) != string(want) {
			t.Fatalf("owner's playlist changed via %s", root)
		}
		if got := mustRead(t, orphan); string(got) != "stale" {
			t.Fatalf("root was swept via %s", root)
		}
	}
}

func TestNewSessionsResolvesSymlinkBeforeParentTraversal(t *testing.T) {
	media := t.TempDir()
	child := filepath.Join(media, "child")
	if err := os.Mkdir(child, 0o700); err != nil {
		t.Fatal(err)
	}
	newTestSessionsInDir(t, nil, media, nil)
	scratch := t.TempDir()
	alias := filepath.Join(scratch, "alias")
	if err := os.Symlink(child, alias); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(scratch, "session-42", "marker")
	seedScratchFile(t, marker)
	// Join would erase the parent traversal before the constructor sees it.
	s, err := NewSessionsInDir(nil, alias+"/..", nil)
	if s != nil {
		_ = s.Close()
	}
	if !errors.Is(err, unix.EWOULDBLOCK) {
		t.Errorf("constructor returned %v, want a lock conflict on %s", err, media)
	}
	if got := string(mustRead(t, marker)); got != "stale" {
		t.Fatalf("unrelated scratch marker changed: %q", got)
	}
}

type scratchProbeTranscoder struct {
	keyframeFakeTranscoder
	started chan struct{}
}

func (f *scratchProbeTranscoder) ProbeKeyframes(ctx context.Context, _ string) (ffmpeg.KeyframeIndex, error) {
	if f.probes.Add(1) != 1 {
		return ffmpeg.KeyframeIndex{}, errors.New("unexpected additional keyframe probe")
	}
	close(f.started)
	<-ctx.Done()
	return ffmpeg.KeyframeIndex{}, ctx.Err()
}

func TestCloseWaitsForOpenArtifactReader(t *testing.T) {
	transcoder := &scratchProbeTranscoder{started: make(chan struct{})}
	s := newTestSessions(t, transcoder, t.TempDir(), nil)
	s.keyframes.firstPlayWait = 10 * time.Second
	a, err := s.LiveArtifactShaped(t.Context(), SessionKey{SessionID: "reader"}, fakeSourcePath, 120, 1280, 720, false, false,
		copyEvidenceCaps(), VideoSignal{}, -1, ffmpeg.AudioProfile{}, nil, StreamShape{}, PriorityNormal, masterPlaylistName)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Release()
	f, _, err := a.OpenPlain()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sourceDir := t.TempDir()
	src, freshSrc := filepath.Join(sourceDir, "first"), filepath.Join(sourceDir, "fresh")
	seedScratchFile(t, src)
	seedScratchFile(t, freshSrc)
	probed := make(chan error, 1)
	go func() {
		_, err := s.FilePath(t.Context(), SessionKey{SessionID: "probing"}, src, 120, 1280, 720, true, masterPlaylistName)
		probed <- err
	}()
	waitScratchSignal(t, transcoder.started)

	closed := make(chan error, 1)
	go func() { closed <- s.Close() }()
	waitScratchSignal(t, a.session.scratch.cutoff)
	if _, err := s.FilePath(t.Context(), SessionKey{SessionID: "fresh"}, freshSrc, 120, 1280, 720, true, masterPlaylistName); !errors.Is(err, ErrSessionEvicted) {
		t.Fatalf("fresh audio-copy request during Close: %v", err)
	}
	if err := waitScratchResult(t, probed); !errors.Is(err, ErrSessionEvicted) {
		t.Fatalf("keyframe probe did not observe cutoff during Close: %v", err)
	}
	if got := transcoder.probes.Load(); got != 1 {
		t.Fatalf("Close admitted a fresh keyframe probe: %d calls", got)
	}
	requireScratchLocked(t, s.dir)
	select {
	case err := <-closed:
		t.Fatalf("Close returned with an open reader: %v", err)
	default:
	}
	if _, err := f.Read(make([]byte, 1)); err != nil {
		t.Fatalf("read held descriptor: %v", err)
	}
	if len(mustRead(t, a.path)) == 0 {
		t.Fatal("held artifact path is empty during Close")
	}
	_ = f.Close()
	a.Release()
	if err := waitScratchResult(t, closed); err != nil {
		t.Fatal(err)
	}
	requireScratchMissing(t, a.path)
	newTestSessionsInDir(t, nil, s.dir, nil)
}

func TestTerminateCutsOffEncryptedReaderBeforeWaitingForRelease(t *testing.T) {
	s := newTestSessions(t, &fakeEncryptedTranscoder{}, t.TempDir(), nil)
	key := SessionKey{SessionID: "encrypted-reader"}
	a, err := s.LiveArtifactShaped(t.Context(), key, "", 120, 1280, 720, false, false, copyEvidenceCaps(), VideoSignal{}, -1,
		ffmpeg.AudioProfile{Codec: "aac", Channels: 2}, nil, StreamShape{Encrypted: testEncryptedSource(nil)}, PriorityNormal, masterPlaylistName)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Release()
	f, err := a.OpenEncrypted()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	buf := make([]byte, 1)
	if _, err := f.Read(buf); err != nil {
		t.Fatal(err)
	}

	terminated := make(chan int, 1)
	go func() { terminated <- s.TerminateSession(key.SessionID) }()
	waitScratchSignal(t, a.session.scratch.cutoff)
	if _, err := f.Read(buf); !errors.Is(err, encderiv.ErrLiveSessionClosed) {
		t.Fatalf("next read after cutoff: %v", err)
	}
	if _, err := os.Stat(a.session.dir); err != nil {
		t.Fatalf("directory removed with reader still held: %v", err)
	}
	select {
	case n := <-terminated:
		if n != 1 {
			t.Fatalf("terminated %d sessions", n)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("termination kept waiting after reader release")
	}
	_ = f.Close()
	a.Release()

	requireScratchMissing(t, a.session.dir)
}

func TestCloseWaitsForFragmentJoin(t *testing.T) {
	transcoder := &keyframeFakeTranscoder{index: ffmpeg.KeyframeIndex{
		Keyframes: []time.Duration{0, time.Second}, Duration: 2 * time.Second,
	}}
	s := newTestSessions(t, transcoder, t.TempDir(), nil)
	key := SessionKey{SessionID: "join"}
	src := filepath.Join(t.TempDir(), "source")
	seedScratchFile(t, src)
	path, err := s.FilePath(t.Context(), key, src, 2, 1280, 720, true, masterPlaylistName)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	h := s.sessions[key]
	s.mu.Unlock()
	dir := filepath.Join(filepath.Dir(path), audioCopyRungID)
	for _, part := range []string{"seg00000.m4s", "seg00001.m4s"} {
		if err := os.WriteFile(filepath.Join(dir, part), mediaSegment(), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	entered, release := scratchLatch(t)
	s.join = func(dst io.Writer, open func(string) (io.ReadCloser, error), parts []string) error {
		if err := joinFragments(dst, open, parts); err != nil {
			return err
		}
		close(entered)
		<-release.ch
		return nil
	}
	joined := make(chan error, 1)
	go func() {
		_, err := s.FilePath(t.Context(), key, src, 2, 1280, 720, true, audioCopyRungID+"/seg00000.m4s")
		joined <- err
	}()
	waitScratchSignal(t, entered)
	closed := make(chan error, 1)
	go func() { closed <- s.Close() }()
	waitScratchSignal(t, h.scratch.cutoff)
	requireScratchLocked(t, s.dir)
	requireScratchMissing(t, filepath.Join(dir, "joined00000.m4s"))
	release.open()
	if err := waitScratchResult(t, joined); !errors.Is(err, ErrSessionEvicted) {
		t.Fatalf("join after cutoff: %v", err)
	}
	if err := waitScratchResult(t, closed); err != nil {
		t.Fatal(err)
	}
	requireScratchMissing(t, h.dir)
	newTestSessionsInDir(t, nil, s.dir, nil)
}

func TestCloseWaitsForAdmittedScratchSweepAndSharesItsError(t *testing.T) {
	s, err := NewSessions(nil, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	entered, release := scratchLatch(t)
	readErr := &os.PathError{Op: "readdir", Path: s.dir, Err: os.ErrPermission}
	s.readScratch = func(fs.FS, string) ([]fs.DirEntry, error) {
		close(entered)
		<-release.ch
		return nil, readErr
	}
	swept := make(chan error, 1)
	go func() { swept <- s.PurgeOrphanedTranscodeDirs() }()
	waitScratchSignal(t, entered)
	if err := s.PurgeOrphanedTranscodeDirs(); !errors.Is(err, errIncompleteScratchSweep) {
		t.Fatalf("concurrent sweep: %v", err)
	}

	closed := make(chan error, 2)
	go func() { closed <- s.Close() }()
	go func() { closed <- s.Close() }()
	waitScratchCloseBlocked(t, s)
	requireScratchLocked(t, s.dir)
	select {
	case err := <-closed:
		t.Fatalf("Close returned during ReadDir: %v", err)
	default:
	}
	release.open()
	if err := waitScratchResult(t, swept); !errors.Is(err, readErr) {
		t.Fatalf("sweep returned %v", err)
	}
	first := waitScratchResult(t, closed)
	second := waitScratchResult(t, closed)
	if !errors.Is(first, readErr) || second != first {
		t.Fatalf("Close callers returned %v and %v", first, second)
	}
	newTestSessionsInDir(t, nil, s.dir, nil)
}

func TestScratchAllocationSkipsCollisionWithoutServingStaleSegment(t *testing.T) {
	s := newTestSessions(t, &fakeTranscoder{}, t.TempDir(), nil)
	const segment = "720p/seg00000.m4s"
	stalePath := filepath.Join(s.dir, fmt.Sprintf("session-%s-1", s.bootNonce), segment)
	seedScratchFile(t, stalePath)
	a, err := s.LiveArtifactShaped(t.Context(), SessionKey{SessionID: "first"}, fakeSourcePath, 120, 1280, 720,
		false, false, copyEvidenceCaps(), VideoSignal{}, -1, ffmpeg.AudioProfile{}, nil, StreamShape{}, PriorityNormal, segment)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Release()
	f, _, err := a.OpenPlain()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	got, err := io.ReadAll(f)
	if err != nil || string(got) != "m4s" {
		t.Fatalf("returned segment = %q, %v, want fresh segment", got, err)
	}
	if got := string(mustRead(t, stalePath)); got != "stale" {
		t.Fatalf("collision segment = %q, want original stale bytes", got)
	}
}

func TestScratchFileCollisionSurvivesReaperAndClose(t *testing.T) {
	for _, tc := range []struct {
		name string
		reap bool
	}{
		{name: "reaper", reap: true},
		{name: "close"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestSessions(t, nil, t.TempDir(), nil)
			collision := filepath.Join(s.dir, fmt.Sprintf("session-%s-1", s.bootNonce))
			seedScratchFile(t, collision)

			playlist, err := filePath720(s, SessionKey{SessionID: "file-collision"}, masterPlaylistName)
			if err != nil {
				t.Fatal(err)
			}
			wantDir := filepath.Join(s.dir, fmt.Sprintf("session-%s-2", s.bootNonce))
			if got := filepath.Dir(playlist); got != wantDir {
				t.Fatalf("allocated %q, want %q", got, wantDir)
			}
			if tc.reap {
				s.reap()
				if got := string(mustRead(t, collision)); got != "stale" {
					t.Fatalf("collision after reaper = %q, want original bytes", got)
				}
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			if got := string(mustRead(t, collision)); got != "stale" {
				t.Fatalf("collision after Close = %q, want original bytes", got)
			}
		})
	}
}

func TestScratchCollisionInspectionDebt(t *testing.T) {
	for _, cleanup := range []string{"sweep", "reaper", "close"} {
		for _, directory := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/directory=%t", cleanup, directory), func(t *testing.T) {
				now := time.Unix(0, 0)
				s := newTestSessions(t, nil, t.TempDir(), func() time.Time { return now })
				name := fmt.Sprintf("session-%s-1", s.bootNonce)
				collision := filepath.Join(s.dir, name)
				marker := collision
				if directory {
					marker = filepath.Join(collision, "marker")
				}
				seedScratchFile(t, marker)
				inspectErr := &fs.PathError{Op: "lstat", Path: collision, Err: unix.EIO}
				inspections := 0
				s.lstatScratch = func(path string) (fs.FileInfo, error) {
					if path != collision {
						return nil, fmt.Errorf("unexpected collision inspection: %s", path)
					}
					inspections++
					if inspections <= 2 {
						return nil, inspectErr
					}
					return os.Lstat(collision)
				}

				a, err := s.LiveArtifactShaped(t.Context(), SessionKey{SessionID: "collision"}, fakeSourcePath,
					120, 1280, 720, false, false, copyEvidenceCaps(), VideoSignal{}, -1, ffmpeg.AudioProfile{},
					nil, StreamShape{LibraryID: "library"}, PriorityNormal, masterPlaylistName)
				if err != nil {
					t.Fatal(err)
				}
				a.Release()
				wantDir := filepath.Join(s.dir, fmt.Sprintf("session-%s-2", s.bootNonce))
				if got := filepath.Dir(a.path); got != wantDir || inspections != 1 {
					t.Fatalf("allocated %q, want %q, after %d collision inspections", got, wantDir, inspections)
				}
				if err := s.PurgeOrphanedTranscodeDirs(); !errors.Is(err, inspectErr) {
					t.Fatalf("sweep returned %v, want collision inspection error", err)
				}
				if got := string(mustRead(t, marker)); got != "stale" {
					t.Fatalf("collision marker after failed inspection = %q", got)
				}
				if debt := s.paths[name]; debt == nil || debt.state != scratchDebt || debt.library != "" || debt.retryAt.IsZero() {
					t.Fatalf("collision debt = %+v, want a scheduled root-only retry", debt)
				}

				switch cleanup {
				case "sweep":
					err = s.PurgeOrphanedTranscodeDirs()
				case "reaper":
					s.reap()
					if inspections != 2 {
						t.Fatalf("reaper retried before backoff: %d inspections", inspections)
					}
					now = now.Add(time.Second)
					s.reap()
				case "close":
					err = s.Close()
				}
				if err != nil || inspections != 3 || s.paths[name] != nil {
					t.Fatalf("retry error = %v, inspections = %d, remaining debt = %+v", err, inspections, s.paths[name])
				}
				if directory {
					requireScratchMissing(t, collision)
				} else if got := string(mustRead(t, marker)); got != "stale" {
					t.Fatalf("regular collision after retry = %q", got)
				}
			})
		}
	}
}

func TestScratchRootUnlocksWhileAnotherDescriptorIsOpen(t *testing.T) {
	s := newTestSessions(t, nil, t.TempDir(), nil)
	alias, err := unix.FcntlInt(s.rootLock.Fd(), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(alias)
	requireScratchLocked(t, s.dir)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	newTestSessionsInDir(t, nil, s.dir, nil)
}

func TestScratchSweepAcrossAllocationLifetime(t *testing.T) {
	s := newTestSessions(t, nil, t.TempDir(), nil)
	collision := filepath.Join(s.dir, fmt.Sprintf("session-%s-1", s.bootNonce))
	dir := filepath.Join(s.dir, fmt.Sprintf("session-%s-2", s.bootNonce))
	future := filepath.Join(s.dir, fmt.Sprintf("session-%s-900000", s.bootNonce))
	seedScratchFile(t, filepath.Join(collision, "720p", "seg00000.m4s"))
	seedScratchFile(t, filepath.Join(future, "marker"))

	reserved, create := scratchLatch(t)
	created, report := scratchLatch(t)
	prepared, commit := scratchLatch(t)
	removing, remove := scratchLatch(t)
	s.mkdirDir = func(path string, mode fs.FileMode) error {
		if path != dir {
			return os.Mkdir(path, mode)
		}
		close(reserved)
		<-create.ch
		err := os.Mkdir(path, mode)
		close(created)
		<-report.ch
		return err
	}
	s.beforeSetupCommit = func() {
		close(prepared)
		<-commit.ch
	}
	s.removeDir = func(path string) error {
		if path == dir {
			close(removing)
			<-remove.ch
		}
		return s.removeScratchFixture(path)
	}
	key := SessionKey{SessionID: "viewer", MediaID: "item"}
	request := make(chan error, 1)
	go func() {
		_, err := filePath720(s, key, masterPlaylistName)
		request <- err
	}()
	waitScratchSignal(t, reserved)

	checkSweep := func(t *testing.T, want error) {
		t.Helper()
		if err := s.PurgeOrphanedTranscodeDirs(); !errors.Is(err, want) {
			t.Fatalf("sweep = %v, want %v", err, want)
		}
	}
	t.Run("allocation in flight", func(t *testing.T) {
		// Even before a directory exists, the reservation makes the sweep incomplete.
		checkSweep(t, errIncompleteScratchSweep)
		requireScratchMissing(t, collision)
		requireScratchMissing(t, future)

		listed, reconcile := scratchLatch(t)
		s.readScratch = func(root fs.FS, name string) ([]fs.DirEntry, error) {
			entries, err := fs.ReadDir(root, name)
			close(listed)
			<-reconcile.ch
			return entries, err
		}
		sweep := make(chan error, 1)
		go func() { sweep <- s.PurgeOrphanedTranscodeDirs() }()
		waitScratchSignal(t, listed)
		if other := s.TerminatePlayback(key.SessionID, "other"); other != 0 {
			t.Errorf("unrelated playback revoked %d allocations", other)
		}
		if first, repeat := s.TerminatePlayback(key.SessionID, key.MediaID), s.TerminateSession(key.SessionID); first != 1 || repeat != 0 {
			t.Errorf("revocations = %d, %d, want 1, 0", first, repeat)
		}
		create.open()
		waitScratchSignal(t, created)
		reconcile.open()
		if err := waitScratchResult(t, sweep); !errors.Is(err, errIncompleteScratchSweep) {
			t.Fatalf("sweep with late mkdir absent from listing = %v", err)
		}
		s.readScratch = nil

		report.open()
		waitScratchSignal(t, prepared)
		checkSweep(t, errIncompleteScratchSweep)
		mustRead(t, filepath.Join(dir, masterPlaylistName))
		commit.open()
		waitScratchSignal(t, removing)
		checkSweep(t, errIncompleteScratchSweep)
	})
	if t.Failed() {
		return
	}
	t.Run("finished removal", func(t *testing.T) {
		remove.open()
		if err := waitScratchResult(t, request); !errors.Is(err, ErrSessionEvicted) {
			t.Fatalf("revoked creator returned %v", err)
		}
		requireScratchMissing(t, dir)
		checkSweep(t, nil)
	})
	t.Run("published", func(t *testing.T) {
		s.beforeSetupCommit = nil
		path, err := filePath720(s, key, masterPlaylistName)
		if err != nil {
			t.Fatal(err)
		}
		checkSweep(t, nil)
		mustRead(t, path)
	})
}

func TestScratchSweepRecordsCollisionFailureAsRootDebt(t *testing.T) {
	s := newTestSessions(t, &fakeTranscoder{}, t.TempDir(), nil)
	name := fmt.Sprintf("session-%s-1", s.bootNonce)
	collision := filepath.Join(s.dir, name)
	seedScratchFile(t, filepath.Join(collision, "marker"))
	fail := errors.New("injected remove failure")
	s.removeDir = func(path string) error {
		if path == collision {
			return fail
		}
		return s.removeScratchFixture(path)
	}
	key := SessionKey{SessionID: "collision"}
	a, err := s.LiveArtifactShaped(t.Context(), key, fakeSourcePath, 120, 1280, 720, false, false,
		copyEvidenceCaps(), VideoSignal{}, -1, ffmpeg.AudioProfile{}, nil, StreamShape{LibraryID: "library"}, PriorityNormal, masterPlaylistName)
	if err != nil {
		t.Fatal(err)
	}
	a.Release()
	if err := s.PurgeOrphanedTranscodeDirs(); !errors.Is(err, fail) {
		t.Fatalf("sweep returned %v", err)
	}
	s.mu.Lock()
	debt := s.paths[name]
	if debt == nil || debt.state != scratchDebt || debt.library != "" || debt.retryAt.IsZero() {
		t.Errorf("collision debt = %+v, want root-only debt with retry scheduled", debt)
	}
	s.mu.Unlock()
	s.removeDir = nil
	if err := s.PurgeOrphanedTranscodeDirs(); err != nil {
		t.Fatal(err)
	}
	requireScratchMissing(t, collision)
}

func TestScratchReaperRetriesDetachedDebtWithSuccessorOrVacantHead(t *testing.T) {
	for _, successor := range []bool{true, false} {
		t.Run(fmt.Sprintf("successor=%t", successor), func(t *testing.T) {
			var millis atomic.Int64
			s := newTestSessions(t, &fakeTranscoder{}, t.TempDir(), func() time.Time { return time.UnixMilli(millis.Load()) })
			key := SessionKey{SessionID: "same-key"}
			a, err := s.LiveArtifactShaped(t.Context(), key, fakeSourcePath, 120, 1280, 720, false, false, copyEvidenceCaps(),
				VideoSignal{}, -1, ffmpeg.AudioProfile{}, nil, StreamShape{LibraryID: "library"}, PriorityNormal, masterPlaylistName)
			if err != nil {
				t.Fatal(err)
			}
			old := a.session.dir
			a.Release()

			entered, release := scratchLatch(t)
			var tries atomic.Int64
			s.removeDir = func(path string) error {
				if path == old && tries.Add(1) == 1 {
					close(entered)
					<-release.ch
					return os.ErrPermission
				}
				return s.removeScratchFixture(path)
			}
			terminated := make(chan struct{})
			go func() {
				s.TerminateSession(key.SessionID)
				close(terminated)
			}()
			waitScratchSignal(t, entered)
			// The path registry must report pending cleanup even if an entry is
			// absent from the sweep listing.
			s.readScratch = func(fs.FS, string) ([]fs.DirEntry, error) { return nil, nil }
			if err := s.PurgeOrphanedTranscodeDirs(); !errors.Is(err, errIncompleteScratchSweep) {
				t.Fatalf("sweep during initial removal: %v", err)
			}
			release.open()
			waitScratchSignal(t, terminated)
			s.mu.Lock()
			debt := s.paths[filepath.Base(old)]
			if debt == nil || debt.state != scratchDebt || debt.library != "library" {
				t.Errorf("detached debt = %+v", debt)
			}
			s.mu.Unlock()
			var fresh string
			if successor {
				fresh, err = filePath720(s, key, masterPlaylistName)
				if err != nil {
					t.Fatal(err)
				}
			}
			s.reap()
			if tries.Load() != 1 {
				t.Fatal("reaper ignored removal backoff")
			}
			millis.Add(1000)
			s.reap()
			if tries.Load() != 2 {
				t.Fatalf("reaper tried old directory %d times", tries.Load())
			}
			requireScratchMissing(t, old)
			if successor {
				if after, err := filePath720(s, key, masterPlaylistName); err != nil || after != fresh {
					t.Fatalf("successor changed after retry: %s, %v", after, err)
				}
			}
		})
	}
}

func TestScratchOwnershipStaysBoundedDuringLatchedSweep(t *testing.T) {
	s := newTestSessions(t, &fakeTranscoder{}, t.TempDir(), nil)
	orphan := filepath.Join(s.dir, "session-9999")
	seedScratchFile(t, filepath.Join(orphan, "marker"))
	entered, release := scratchLatch(t)
	s.readScratch = func(root fs.FS, name string) ([]fs.DirEntry, error) {
		entries, err := fs.ReadDir(root, name)
		close(entered)
		<-release.ch
		return entries, err
	}
	result := make(chan error, 1)
	go func() { result <- s.PurgeOrphanedTranscodeDirs() }()
	waitScratchSignal(t, entered)
	key := SessionKey{SessionID: "churn"}
	for range 40 {
		if _, err := filePath720(s, key, masterPlaylistName); err != nil {
			t.Fatal(err)
		}
		s.TerminateSession(key.SessionID)
	}
	live, err := filePath720(s, key, masterPlaylistName)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	paths := len(s.paths)
	s.mu.Unlock()
	if paths != 1 {
		t.Fatalf("churn retained %d paths with one live session", paths)
	}
	release.open()
	if err := waitScratchResult(t, result); err != nil {
		t.Fatal(err)
	}
	requireScratchMissing(t, orphan)
	if _, err := os.Stat(live); err != nil {
		t.Fatalf("sweep removed current session: %v", err)
	}
}

func TestLiveArtifactOpenReportsMissingFile(t *testing.T) {
	for _, encrypted := range []bool{false, true} {
		t.Run(fmt.Sprintf("encrypted %v", encrypted), func(t *testing.T) {
			s := newTestSessions(t, &fakeEncryptedTranscoder{}, t.TempDir(), nil)
			shape := StreamShape{}
			if encrypted {
				shape.Encrypted = testEncryptedSource(nil)
			}
			artifact, err := s.LiveArtifactShaped(t.Context(), SessionKey{SessionID: "missing-artifact"}, fakeSourcePath,
				120, 1280, 720, false, false, copyEvidenceCaps(), VideoSignal{}, -1, ffmpeg.AudioProfile{}, nil,
				shape, PriorityNormal, masterPlaylistName)
			if err != nil {
				t.Fatal(err)
			}
			defer artifact.Release()
			if err := os.Remove(artifact.path); err != nil {
				t.Fatal(err)
			}
			var file io.Closer
			if encrypted {
				file, err = artifact.OpenEncrypted()
			} else {
				file, _, err = artifact.OpenPlain()
			}
			if err == nil {
				_ = file.Close()
			}
			if !errors.Is(err, ErrNotFound) || !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("missing artifact open = %v, want ErrNotFound wrapping ENOENT", err)
			}
		})
	}
}

func TestScratchArtifactOpensRefuseSymlinksAndFIFO(t *testing.T) {
	s := newTestSessions(t, &fakeTranscoder{}, t.TempDir(), nil)
	key := SessionKey{SessionID: "unsafe"}
	path, err := filePath720(s, key, masterPlaylistName)
	if err != nil {
		t.Fatal(err)
	}
	a, err := testArtifactForPath(s, key, path)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Release()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside")
	seedScratchFile(t, outside)
	inRoot := filepath.Join(a.session.dir, "target.m3u8")
	seedScratchFile(t, inRoot)
	for _, target := range []string{outside, filepath.Base(inRoot)} {
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
		if f, _, err := a.OpenPlain(); err == nil {
			_ = f.Close()
			t.Fatalf("opened top-level symlink to %q", target)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	seedScratchFile(t, filepath.Join(a.session.dir, "720p", "seg00000.m4s"))
	if err := os.Symlink("720p", filepath.Join(a.session.dir, "rung-alias")); err != nil {
		t.Fatal(err)
	}
	if f, _, err := a.session.openArtifact(filepath.Join(a.session.dir, "rung-alias", "seg00000.m4s")); err == nil {
		_ = f.Close()
		t.Fatal("opened artifact through an in-root rung symlink")
	}
	if entries, err := a.session.readRung("rung-alias"); err == nil {
		t.Fatalf("listed a symlinked rung: %v", entries)
	}
	if err := unix.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		f, _, err := a.OpenPlain()
		if f != nil {
			_ = f.Close()
		}
		result <- err
	}()
	if err := waitScratchResult(t, result); err == nil {
		t.Fatal("opened a writerless FIFO")
	}
	if err := s.joinArtifact(context.Background(), a.session, filepath.Join(a.session.dir, "720p", "joined00000.m4s"), []string{path}, 0); err == nil {
		t.Fatal("join read a writerless FIFO")
	}
}

func seedScratchFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
}

type scratchRelease struct {
	ch   chan struct{}
	once sync.Once
}

func (r *scratchRelease) open() {
	r.once.Do(func() { close(r.ch) })
}

func scratchLatch(t *testing.T) (chan struct{}, *scratchRelease) {
	t.Helper()
	r := &scratchRelease{ch: make(chan struct{})}
	t.Cleanup(r.open)
	return make(chan struct{}), r
}

func waitScratchSignal(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for scratch owner")
	}
}

func waitScratchResult(t *testing.T, ch <-chan error) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for scratch result")
		return nil
	}
}

func waitScratchCloseBlocked(t *testing.T, s *Sessions) <-chan struct{} {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		// TryLock so a Close that wrongly waits while holding Sessions.mu
		// fails at the deadline instead of hanging until the package timeout.
		if s.mu.TryLock() {
			idle := s.offLockIdle
			s.mu.Unlock()
			if idle != nil {
				return idle
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("Close did not wait for scratch ownership without holding Sessions.mu")
	return nil
}

func TestCanceledShapeReplacementPreservesEncoderAndResumeHint(t *testing.T) {
	for _, at := range []string{"before setup claim", "during mkdir", "after successful mkdir"} {
		t.Run(at, func(t *testing.T) {
			transcoder := resumeTranscoder(t)
			s := newTestSessions(t, transcoder, t.TempDir(), nil)
			key := SessionKey{SessionID: "viewer", MediaID: "item", ProfileCapability: "receiver"}
			const src = fakeSourcePath
			if _, err := filePath720(s, key, "720p/init.mp4"); err != nil {
				t.Fatal(err)
			}
			path, err := filePath720(s, key, masterPlaylistName)
			if err != nil {
				t.Fatal(err)
			}
			playlist, err := testArtifactForPath(s, key, path)
			if err != nil {
				t.Fatal(err)
			}
			defer playlist.Release()
			original := mustRead(t, path)
			s.mu.Lock()
			proc := playlist.session.proc
			s.mu.Unlock()
			if proc == nil {
				t.Fatal("original encoder did not start")
			}
			s.NoteResumePosition(key, 41)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if at == "before setup claim" {
				cancel()
			}
			entered, release := scratchLatch(t)
			switch at {
			case "during mkdir":
				s.mkdirDir = func(path string, mode fs.FileMode) error {
					close(entered)
					<-release.ch
					return os.Mkdir(path, mode)
				}
			case "after successful mkdir":
				s.beforeSetupCommit = func() {
					close(entered)
					<-release.ch
				}
			}
			preparedDir := filepath.Join(s.dir, fmt.Sprintf("session-%s-2", s.bootNonce))
			canceled := make(chan error, 1)
			go func() {
				_, err := s.FilePath(ctx, key, src, 90, 1280, 720, false, masterPlaylistName)
				canceled <- err
			}()
			if at != "before setup claim" {
				waitScratchSignal(t, entered)
				if at == "after successful mkdir" {
					mustRead(t, filepath.Join(preparedDir, masterPlaylistName))
				}
				cancel()
				release.open()
			}
			if err := waitScratchResult(t, canceled); !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled replacement returned %v", err)
			}
			s.mkdirDir = nil
			s.beforeSetupCommit = nil
			requireScratchMissing(t, preparedDir)
			s.mu.Lock()
			head, running, hint, paths := s.sessions[key], playlist.session.proc, s.resumeHints[key], len(s.paths)
			s.mu.Unlock()
			if head != playlist.session || running != proc || paths != 1 || hint.seconds != 41 {
				t.Errorf("cancellation preserved head=%v encoder=%v paths=%d resume=%d",
					head == playlist.session, running == proc, paths, hint.seconds)
			}
			if proc.StopRequested() {
				t.Error("cancellation stopped the original encoder")
			}
			f, _, err := playlist.OpenPlain()
			if err != nil {
				t.Errorf("original playlist after cancellation: %v", err)
			} else {
				got, err := io.ReadAll(f)
				_ = f.Close()
				if err != nil || string(got) != string(original) {
					t.Errorf("original playlist changed: %s, %v", got, err)
				}
			}
			if _, err := s.FilePath(t.Context(), key, src, 90, 1280, 720, false, "720p/init.mp4"); err != nil {
				t.Fatal(err)
			}
			requireStarts(t, transcoder, 0, 10)
		})
	}
}

func TestCloseWaitsForRemovalAfterLateScratchMkdir(t *testing.T) {
	s := newTestSessions(t, &fakeTranscoder{}, t.TempDir(), nil)
	mkdirEntered, mkdirRelease := scratchLatch(t)
	removeEntered, removeRelease := scratchLatch(t)
	s.mkdirDir = func(path string, mode fs.FileMode) error {
		close(mkdirEntered)
		<-mkdirRelease.ch
		return os.Mkdir(path, mode)
	}
	s.removeDir = func(path string) error {
		close(removeEntered)
		<-removeRelease.ch
		return s.removeScratchFixture(path)
	}
	created := make(chan error, 1)
	go func() {
		_, err := filePath720(s, SessionKey{SessionID: "late-mkdir"}, masterPlaylistName)
		created <- err
	}()
	waitScratchSignal(t, mkdirEntered)
	closed := make(chan error, 1)
	go func() { closed <- s.Close() }()
	idle := waitScratchCloseBlocked(t, s)
	requireScratchLocked(t, s.dir)
	mkdirRelease.open()
	waitScratchSignal(t, removeEntered)
	select {
	case <-idle:
		t.Fatal("late mkdir signaled idle before its removal completed")
	default:
	}
	requireScratchLocked(t, s.dir)
	select {
	case err := <-closed:
		t.Fatalf("Close returned during late directory removal: %v", err)
	default:
	}
	removeRelease.open()
	if err := waitScratchResult(t, created); !errors.Is(err, ErrSessionEvicted) {
		t.Fatalf("late creator returned %v", err)
	}
	if err := waitScratchResult(t, closed); err != nil {
		t.Fatal(err)
	}
	requireScratchMissing(t, filepath.Join(s.dir, fmt.Sprintf("session-%s-1", s.bootNonce)))
	newTestSessionsInDir(t, nil, s.dir, nil)
}

func TestShapeReplacementServesBeforePredecessorReaderReleases(t *testing.T) {
	transcoder := &fakeTranscoder{holdChild: true}
	s := newTestSessions(t, transcoder, t.TempDir(), nil)
	s.SetTranscodeCap(1)
	firstDir := filepath.Join(s.dir, fmt.Sprintf("session-%s-1", s.bootNonce))
	removed := make(chan error, 1)
	s.removeDir = func(path string) error {
		err := s.removeScratchFixture(path)
		if path == firstDir {
			removed <- err
		}
		return err
	}
	slow := newSlowStop(s)
	defer slow.unblock()
	key := SessionKey{SessionID: "replace-with-open-reader"}
	held, err := s.LiveArtifactShaped(t.Context(), key, fakeSourcePath, 120, 1280, 720, false, false,
		copyEvidenceCaps(), VideoSignal{}, -1, ffmpeg.AudioProfile{}, nil, StreamShape{}, PriorityNormal, "720p/seg00000.m4s")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()
	reader, _, err := held.OpenPlain()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()

	slow.armed.Store(true)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	playlist := make(chan error, 1)
	go func() {
		_, err := s.FilePath(ctx, key, fakeSourcePath, 60, 1280, 720, false, masterPlaylistName)
		playlist <- err
	}()
	slow.waitEntered(t)
	if err := waitScratchResult(t, playlist); err != nil {
		t.Fatal(err)
	}
	segment := make(chan error, 1)
	go func() {
		_, err := s.FilePath(ctx, key, fakeSourcePath, 60, 1280, 720, false, "720p/seg00000.m4s")
		segment <- err
	}()
	select {
	case err := <-segment:
		t.Fatalf("uncached segment completed before predecessor reap: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	s.mu.Lock()
	predecessorCharged, charges := held.session.charged, len(s.charges)
	s.mu.Unlock()
	if !predecessorCharged || charges != 1 || len(transcoder.segmentStartsSnapshot()) != 1 {
		t.Fatal("successor used encoder capacity before predecessor reap")
	}
	slow.unblock()
	if err := waitScratchResult(t, segment); err != nil {
		t.Fatalf("successor could not use the freed encoder slot: %v", err)
	}
	if got := string(mustRead(t, held.path)); got != "m4s" {
		t.Fatalf("predecessor artifact while retained = %q", got)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	held.Release()
	if err := waitScratchResult(t, removed); err != nil {
		t.Fatal(err)
	}
	requireScratchMissing(t, held.session.dir)
}

func TestPreemptionServesBeforeVictimReaderReleases(t *testing.T) {
	s := newTestSessions(t, &fakeTranscoder{holdChild: true}, t.TempDir(), nil)
	s.SetTranscodeCap(1)
	slow := newSlowStop(s)
	defer slow.unblock()
	const segment = "720p/seg00000.m4s"
	victim, err := s.LiveArtifactShaped(t.Context(), SessionKey{SessionID: "victim"}, fakeSourcePath, 120, 1280, 720, false, false,
		copyEvidenceCaps(), VideoSignal{}, -1, ffmpeg.AudioProfile{}, nil, StreamShape{}, PriorityNormal, segment)
	if err != nil {
		t.Fatal(err)
	}
	defer victim.Release()
	reader, _, err := victim.OpenPlain()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()

	slow.armed.Store(true)
	started := make(chan error, 1)
	go func() {
		next, err := s.LiveArtifactShaped(t.Context(), SessionKey{SessionID: "preemptor"}, fakeSourcePath, 120, 1280, 720, false, false,
			copyEvidenceCaps(), VideoSignal{}, -1, ffmpeg.AudioProfile{}, nil, StreamShape{}, PriorityForeground, segment)
		if err == nil {
			next.Release()
		}
		started <- err
	}()
	slow.waitEntered(t)
	select {
	case err := <-started:
		t.Fatalf("preemptor served before the victim stopped: %v", err)
	default:
	}
	slow.unblock()
	if err := waitScratchResult(t, started); err != nil {
		t.Fatal(err)
	}
	if got := string(mustRead(t, victim.path)); got != "m4s" {
		t.Fatalf("victim's retained segment = %q", got)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	victim.Release()
	requireScratchMissing(t, victim.session.dir)
}

func TestScratchReaperRetriesDebtWhileIdleReaderIsHeld(t *testing.T) {
	var millis atomic.Int64
	s := newTestSessions(t, &fakeTranscoder{}, t.TempDir(), func() time.Time { return time.UnixMilli(millis.Load()) })
	debtKey := SessionKey{SessionID: "debt"}
	path, err := filePath720(s, debtKey, masterPlaylistName)
	if err != nil {
		t.Fatal(err)
	}
	debtDir := filepath.Dir(path)
	var attempts atomic.Int64
	s.removeDir = func(path string) error {
		if path == debtDir && attempts.Add(1) == 1 {
			return os.ErrPermission
		}
		return s.removeScratchFixture(path)
	}
	s.TerminateSession(debtKey.SessionID)
	if attempts.Load() != 1 {
		t.Fatal("failed to seed removal debt")
	}
	key := SessionKey{SessionID: "idle"}
	path, err = filePath720(s, key, masterPlaylistName)
	if err != nil {
		t.Fatal(err)
	}
	a, err := testArtifactForPath(s, key, path)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Release()
	f, _, err := a.OpenPlain()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	millis.Store((sessionIdleTimeout + time.Second).Milliseconds())
	reaped := make(chan struct{})
	go func() {
		s.reap()
		close(reaped)
	}()
	waitScratchSignal(t, a.session.scratch.cutoff)
	waitScratchSignal(t, reaped)
	if attempts.Load() != 2 {
		t.Fatalf("unrelated debt received %d removal attempts, want 2", attempts.Load())
	}
	requireScratchMissing(t, debtDir)
	if _, err := f.Read(make([]byte, 1)); err != nil {
		t.Fatalf("read from the held artifact: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("idle directory removed before reader release: %v", err)
	}
	successor, err := filePath720(s, key, masterPlaylistName)
	if err != nil || successor == path {
		t.Fatalf("fresh admission during idle teardown = %q, %v", successor, err)
	}
	_ = f.Close()
	a.Release()
	requireScratchMissing(t, filepath.Dir(path))
}
