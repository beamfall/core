package playback

import (
	"context"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/encderiv"
	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
)

// memoryTranscoder lays segments the way the production sink does when segment
// memory is on: the init segment on disk, media segments in memory.
type memoryTranscoder struct {
	fakeTranscoder
	mem *encderiv.SegmentMemory
	// layDelay, when set, lays the media segments that long after the
	// encoder starts, as a real encoder would.
	layDelay time.Duration
}

func (f *memoryTranscoder) StartHLSSegments(ctx context.Context, src, dir string, startSegment, _ int, rendition ffmpeg.Rendition) (*ffmpeg.HLSProcess, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts = append(f.starts, src)
	f.segmentStarts = append(f.segmentStarts, startSegment)
	if err := os.WriteFile(filepath.Join(dir, "init.mp4"), []byte("init"), 0o600); err != nil {
		return nil, err
	}
	lay := func() error {
		for i := startSegment; i < startSegment+max(f.segmentsToLay, 1); i++ {
			held, err := f.mem.Put(filepath.Dir(dir), filepath.Join(dir, fmt.Sprintf("seg%05d.m4s", i)), []byte("m4s"))
			if err != nil {
				return err
			}
			if !held { // capped: the sink spills to disk
				if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("seg%05d.m4s", i)), []byte("m4s"), 0o600); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if f.layDelay > 0 {
		time.AfterFunc(f.layDelay, func() { _ = lay() })
	} else if err := lay(); err != nil {
		return nil, err
	}
	return f.child(ctx)
}

func newMemorySessions(t *testing.T, limit, sessionLimit int64, lay int) (*Sessions, *memoryTranscoder, *encderiv.SegmentMemory) {
	t.Helper()
	mem := encderiv.NewSegmentMemory(limit, sessionLimit)
	transcoder := &memoryTranscoder{fakeTranscoder: fakeTranscoder{holdChild: true, segmentsToLay: lay}, mem: mem}
	sessions := newTestSessions(t, transcoder, t.TempDir(), nil)
	sessions.SetSegmentMemory(mem)
	t.Cleanup(func() { _ = sessions.Close() })
	return sessions, transcoder, mem
}

func openSegment(t *testing.T, sessions *Sessions, key SessionKey, segment int) {
	t.Helper()
	name := fmt.Sprintf("720p/seg%05d.m4s", segment)
	artifact, err := sessions.LiveArtifactShaped(context.Background(), key, fakeSourcePath, 120, 1280, 720, false, false, copyEvidenceCaps(), VideoSignal{}, -1, ffmpeg.AudioProfile{}, nil, StreamShape{}, PriorityNormal, name)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	defer artifact.Release()
	file, _, err := artifact.OpenPlain()
	if err != nil {
		t.Fatalf("open %s: %v", name, err)
	}
	_ = file.Close()
}

func TestSegmentMemoryEvictsBehindPlayheadAndKeepsRewindWindow(t *testing.T) {
	t.Parallel()
	sessions, transcoder, mem := newMemorySessions(t, 1<<20, 1<<20, 30)
	key := SessionKey{SessionID: "session-default", MediaID: "media-alpha"}
	for segment := range 20 {
		openSegment(t, sessions, key, segment)
	}
	st := mem.Stats()
	// 30 laid, segments below 19-8=11 released.
	if want := (30 - (19 - memoryRewindSegments)); st.Segments != want || st.Evicted != uint64(19-memoryRewindSegments) {
		t.Fatalf("stats = %+v, want %d held", st, want)
	}
	// A rewind inside the window is served without a restart.
	openSegment(t, sessions, key, 19-memoryRewindSegments)
	if starts := transcoder.segmentStartsSnapshot(); len(starts) != 1 {
		t.Fatalf("rewind inside the window restarted the encoder: %v", starts)
	}
	// Nothing went to the scratch disk but the init segment.
	assertNoMediaOnDisk(t, sessions)
}

func TestSegmentMemorySeekBelowEvictedRestartsEncoder(t *testing.T) {
	t.Parallel()
	sessions, transcoder, _ := newMemorySessions(t, 1<<20, 1<<20, 30)
	key := SessionKey{SessionID: "session-default", MediaID: "media-alpha"}
	for segment := range 20 {
		openSegment(t, sessions, key, segment)
	}
	openSegment(t, sessions, key, 2) // released: must be produced again
	starts := transcoder.segmentStartsSnapshot()
	if len(starts) != 2 || starts[1] != 2 {
		t.Fatalf("segmentStarts = %v, want a restart at 2", starts)
	}
}

func TestSegmentMemoryCapSpillsSessionToDisk(t *testing.T) {
	t.Parallel()
	// Room for four three-byte segments per session.
	sessions, _, mem := newMemorySessions(t, 1<<20, 12, 6)
	key := SessionKey{SessionID: "session-default", MediaID: "media-alpha"}
	for segment := range 6 {
		openSegment(t, sessions, key, segment)
	}
	if st := mem.Stats(); st.Spilled != 2 || st.Peak > 12 {
		t.Fatalf("stats = %+v, want two segments spilled and peak within the cap", st)
	}
}

func TestSegmentMemoryConcurrentSessionsReleaseOnClose(t *testing.T) {
	sessions, _, mem := newMemorySessions(t, 1<<20, 1<<20, 12)
	before := runtime.NumGoroutine()
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			key := SessionKey{SessionID: "session-default", MediaID: store.MediaID(fmt.Sprintf("media-%d", i))}
			for segment := range 12 {
				name := fmt.Sprintf("720p/seg%05d.m4s", segment)
				if _, err := filePath720(sessions, key, name); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Wait()
	if st := mem.Stats(); st.Used == 0 {
		t.Fatalf("no segments held: %+v", st)
	}
	if err := sessions.Close(); err != nil {
		t.Fatal(err)
	}
	if st := mem.Stats(); st.Used != 0 || st.Segments != 0 {
		t.Fatalf("after close stats = %+v, want everything released", st)
	}
	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > before {
		t.Fatalf("goroutines %d after close, %d before the sessions started", n, before)
	}
	if out, _ := exec.Command("pgrep", "-f", "sleep 60").Output(); len(out) > 0 { // #nosec G204 -- fixed test command
		// Other parallel tests hold their own sleep children; only fail on
		// children of this process.
		for _, pid := range strings.Fields(string(out)) {
			ppid, _ := exec.Command("ps", "-o", "ppid=", "-p", pid).Output() // #nosec G204 -- pid from pgrep
			if strings.TrimSpace(string(ppid)) == fmt.Sprint(os.Getpid()) {
				t.Fatalf("encoder child %s still running after close", pid)
			}
		}
	}
}

func assertNoMediaOnDisk(t *testing.T, sessions *Sessions) {
	t.Helper()
	err := filepath.WalkDir(sessions.ScratchDir(), func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(path, ".m4s") {
			t.Errorf("media segment on disk: %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSegmentMemoryLimitResolvesStoreSetting(t *testing.T) {
	const gib = uint64(1 << 30)
	cases := []struct {
		name      string
		mode      string
		maxBytes  uint64
		available uint64
		known     bool
		want      uint64
	}{
		{"disk ignores memory", "disk", 0, 64 * gib, true, 0},
		{"memory default cap", "memory", 0, 0, false, SegmentMemoryDefaultLimit},
		{"memory configured cap", "memory", gib, 0, false, gib},
		{"auto unknown keeps disk", "auto", 0, 0, false, 0},
		{"auto large host caps at default", "auto", 0, 64 * gib, true, SegmentMemoryDefaultLimit},
		{"auto eighth of available", "auto", 0, 4 * gib, true, gib / 2},
		{"auto too little keeps disk", "auto", 0, gib, true, 0},
		{"auto smallest host turns on", "auto", 0, 2 * gib, true, SegmentMemoryAutoMinimum},
		{"auto configured cap", "auto", gib, 64 * gib, true, gib},
		{"auto configured cap limited to a quarter", "auto", 8 * gib, 4 * gib, true, gib},
	}
	for _, tc := range cases {
		got, reason := SegmentMemoryLimit(tc.mode, tc.maxBytes, tc.available, tc.known)
		if got != tc.want || reason == "" {
			t.Errorf("%s: SegmentMemoryLimit = %d (%q), want %d", tc.name, got, reason, tc.want)
		}
	}
}

// Every encoder start registers a shared group, so a session with a profile
// leads a group of one. It must still release behind the playhead, and stop
// once a follower joins.
func TestSegmentMemorySoloSharedLeaderEvicts(t *testing.T) {
	t.Parallel()
	sessions, _, mem := newMemorySessions(t, 1<<20, 1<<20, 40)
	key := SessionKey{SessionID: "session-default", MediaID: "media-alpha"}
	openSegment(t, sessions, key, 0)
	sessions.mu.Lock()
	leader := sessions.sessions[key]
	group := &sharedGroup{leader: leader, leases: map[*hlsSession]struct{}{leader: {}}}
	leader.sharedGroup = group
	sessions.mu.Unlock()
	for segment := 1; segment < 20; segment++ {
		openSegment(t, sessions, key, segment)
	}
	if st := mem.Stats(); st.Evicted != uint64(19-memoryRewindSegments) {
		t.Fatalf("solo leader evicted %d segments, want %d: %+v", st.Evicted, 19-memoryRewindSegments, st)
	}
	sessions.mu.Lock()
	group.leases[&hlsSession{}] = struct{}{}
	sessions.mu.Unlock()
	before := mem.Stats().Evicted
	for segment := 20; segment < 30; segment++ {
		openSegment(t, sessions, key, segment)
	}
	if st := mem.Stats(); st.Evicted != before {
		t.Fatalf("leader with a follower evicted: %d -> %d", before, st.Evicted)
	}
	sessions.mu.Lock()
	leader.sharedGroup = nil
	sessions.mu.Unlock()
}

// A segment published to memory writes no file, so the waiter must wake on the
// store's publish signal rather than the one-second safety poll.
func TestSegmentMemoryPublishWakesWaiter(t *testing.T) {
	t.Parallel()
	sessions, transcoder, _ := newMemorySessions(t, 1<<20, 1<<20, 1)
	transcoder.layDelay = 200 * time.Millisecond
	key := SessionKey{SessionID: "session-default", MediaID: "media-alpha"}
	started := time.Now()
	openSegment(t, sessions, key, 0)
	if elapsed := time.Since(started); elapsed >= safetyPollInterval {
		t.Fatalf("segment published at 200ms was served after %s: woken by the safety poll", elapsed)
	}
}

// A segment resolved from memory and evicted by a request far ahead before it
// is opened must re-resolve and restart the encoder there, not 404 (CORE-4034).
func TestSegmentMemoryEvictedBetweenResolveAndOpenRestarts(t *testing.T) {
	t.Parallel()
	sessions, transcoder, _ := newMemorySessions(t, 1<<20, 1<<20, 30)
	key := SessionKey{SessionID: "session-default", MediaID: "media-alpha"}
	for segment := range 20 {
		openSegment(t, sessions, key, segment)
	}
	const resolved = 12
	name := fmt.Sprintf("720p/seg%05d.m4s", resolved)
	artifact, err := sessions.LiveArtifactShaped(context.Background(), key, fakeSourcePath, 120, 1280, 720, false, false, copyEvidenceCaps(), VideoSignal{}, -1, ffmpeg.AudioProfile{}, nil, StreamShape{}, PriorityNormal, name)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	defer artifact.Release()
	// Serving a segment past the rewind window releases the resolved one.
	openSegment(t, sessions, key, resolved+memoryRewindSegments+1)
	file, _, err := artifact.OpenPlain()
	if err != nil {
		t.Fatalf("open %s after eviction: %v", name, err)
	}
	_ = file.Close()
	starts := transcoder.segmentStartsSnapshot()
	if len(starts) != 2 || starts[1] != resolved {
		t.Fatalf("segmentStarts = %v, want a restart at %d", starts, resolved)
	}
}

// memoryKeyframeTranscoder lays segments in memory as memoryTranscoder does and
// reports a keyframe index, so audio-copy sessions list merged GOP segments.
type memoryKeyframeTranscoder struct {
	*memoryTranscoder
	index ffmpeg.KeyframeIndex
}

func (f memoryKeyframeTranscoder) ProbeKeyframes(context.Context, string) (ffmpeg.KeyframeIndex, error) {
	return f.index, nil
}

func (f memoryKeyframeTranscoder) StartHLSKeyframeSegments(ctx context.Context, src, dir string, startSegment int, _ time.Duration, rendition ffmpeg.Rendition) (*ffmpeg.HLSProcess, error) {
	return f.StartHLSSegments(ctx, src, dir, startSegment, 0, rendition)
}

// A joined segment evicted between resolve and open restarts the encoder at
// its first encoder part, not at its playlist index (CORE-4090).
func TestSegmentMemoryEvictedJoinedSegmentRestartsAtFirstPart(t *testing.T) {
	t.Parallel()
	mem := encderiv.NewSegmentMemory(1<<20, 1<<20)
	// A 5s GOP every 5s over 120s: each 10s playlist segment j joins
	// encoder segments 2j and 2j+1.
	index := ffmpeg.KeyframeIndex{Duration: 120 * time.Second}
	for at := time.Duration(0); at < index.Duration; at += 5 * time.Second {
		index.Keyframes = append(index.Keyframes, at)
	}
	transcoder := &memoryTranscoder{fakeTranscoder: fakeTranscoder{holdChild: true, segmentsToLay: 30}, mem: mem}
	sessions := newTestSessions(t, memoryKeyframeTranscoder{memoryTranscoder: transcoder, index: index}, t.TempDir(), nil)
	sessions.SetSegmentMemory(mem)
	sessions.join = func(dst io.Writer, open func(string) (io.ReadCloser, error), parts []string) error {
		for _, part := range parts {
			f, err := open(part)
			if err != nil {
				return err
			}
			_, err = io.Copy(dst, f)
			_ = f.Close()
			if err != nil {
				return err
			}
		}
		return nil
	}
	t.Cleanup(func() { _ = sessions.Close() })
	key := SessionKey{SessionID: "session-default", MediaID: "media-alpha"}
	resolve := func(segment int) *LiveArtifact {
		t.Helper()
		name := fmt.Sprintf("%s/seg%05d.m4s", audioCopyRungID, segment)
		artifact, err := sessions.LiveArtifactShaped(context.Background(), key, fakeSourcePath, 120, 1280, 720, true, false, copyEvidenceCaps(), VideoSignal{}, -1, ffmpeg.AudioProfile{}, nil, StreamShape{}, PriorityNormal, name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return artifact
	}
	serve := func(segment int) {
		t.Helper()
		artifact := resolve(segment)
		defer artifact.Release()
		file, _, err := artifact.OpenPlain()
		if err != nil {
			t.Fatalf("open segment %d: %v", segment, err)
		}
		_ = file.Close()
	}
	for segment := range 3 {
		serve(segment)
	}
	const resolved = 2
	artifact := resolve(resolved)
	defer artifact.Release()
	if got := filepath.Base(artifact.path); got != fmt.Sprintf("joined%05d.m4s", resolved) {
		t.Fatalf("segment %d resolved to %s, want the joined file", resolved, got)
	}
	// Serving a segment past the rewind window releases the joined one.
	serve(resolved + memoryRewindSegments + 1)
	file, _, err := artifact.OpenPlain()
	if err != nil {
		t.Fatalf("open joined segment %d after eviction: %v", resolved, err)
	}
	_ = file.Close()
	starts := transcoder.segmentStartsSnapshot()
	if len(starts) != 2 || starts[1] != 2*resolved {
		t.Fatalf("segmentStarts = %v, want a restart at encoder segment %d", starts, 2*resolved)
	}
}

// An open that runs after the first resolve's deadline still restarts an
// evicted segment: the restart gets a fresh budget (CORE-4090).
func TestSegmentMemoryEvictedPastResolveDeadlineRestarts(t *testing.T) {
	t.Parallel()
	sessions, transcoder, _ := newMemorySessions(t, 1<<20, 1<<20, 30)
	key := SessionKey{SessionID: "session-default", MediaID: "media-alpha"}
	for segment := range 20 {
		openSegment(t, sessions, key, segment)
	}
	const resolved = 12
	name := fmt.Sprintf("720p/seg%05d.m4s", resolved)
	artifact, err := sessions.LiveArtifactShaped(context.Background(), key, fakeSourcePath, 120, 1280, 720, false, false, copyEvidenceCaps(), VideoSignal{}, -1, ffmpeg.AudioProfile{}, nil, StreamShape{}, PriorityNormal, name)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	defer artifact.Release()
	openSegment(t, sessions, key, resolved+memoryRewindSegments+1)
	artifact.deadline = time.Now().Add(-time.Second)
	file, _, err := artifact.OpenPlain()
	if err != nil {
		t.Fatalf("open %s after eviction past the resolve deadline: %v", name, err)
	}
	_ = file.Close()
	starts := transcoder.segmentStartsSnapshot()
	if len(starts) != 2 || starts[1] != resolved {
		t.Fatalf("segmentStarts = %v, want a restart at %d", starts, resolved)
	}
}

// A full store costs about twice its cap in heap, which auto mode's sizing
// assumes (segmentMemoryHeapFactor, CORE-4036). This churns 1-6 MiB segments,
// grown by append as uploads are, through a full store and bounds the peak
// heap loosely: the measured ratio is logged, and only a store that retains
// evicted segments or a far larger GC overhead fails.
func TestSegmentMemoryHeapStaysNearTwiceTheCap(t *testing.T) {
	defer debug.SetGCPercent(debug.SetGCPercent(100))
	defer debug.SetMemoryLimit(debug.SetMemoryLimit(math.MaxInt64))
	const limit, sessions = 64 << 20, 6
	mem := encderiv.NewSegmentMemory(limit, SegmentMemorySessionLimit)
	root := t.TempDir()
	dirs := make([]string, sessions)
	held := make([][]string, sessions)
	for i := range dirs {
		dirs[i] = filepath.Join(root, fmt.Sprint(i))
		s, err := encderiv.NewPlainLiveSession(dirs[i])
		if err != nil {
			t.Fatal(err)
		}
		if err := s.UseMemory(mem); err != nil {
			t.Fatal(err)
		}
	}
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	base, gcs := ms.HeapInuse, ms.NumGC
	var peak uint64
	rng := rand.New(rand.NewPCG(1, 2)) // #nosec G404 -- deterministic test segment sizes
	chunk := make([]byte, 32<<10)
	for n, written := 0, 0; written < 4*limit; n++ {
		size := 1<<20 + rng.IntN(5<<20)
		var data []byte
		for len(data) < size {
			data = append(data, chunk[:min(len(chunk), size-len(data))]...)
		}
		// Release the oldest segments round-robin, as sessions release
		// behind their playheads, until this one fits.
		for j := 0; mem.Stats().Used+int64(size) > limit; j++ {
			if k := j % sessions; len(held[k]) > 0 {
				mem.Evict(held[k][0])
				held[k] = held[k][1:]
			}
		}
		i := n % sessions
		path := filepath.Join(dirs[i], fmt.Sprintf("seg%05d.m4s", n))
		if ok, err := mem.Put(dirs[i], path, data); err != nil || !ok {
			t.Fatalf("put %s: held %v, %v", path, ok, err)
		}
		held[i] = append(held[i], path)
		written += size
		runtime.ReadMemStats(&ms)
		peak = max(peak, ms.HeapInuse)
	}
	ratio := float64(peak-min(peak, base)) / limit
	t.Logf("peak heap growth %.2fx the %d MiB cap over %d GCs", ratio, limit>>20, ms.NumGC-gcs)
	if ratio > 2*segmentMemoryHeapFactor {
		t.Fatalf("peak heap growth %.2fx the cap, want at most %dx", ratio, 2*segmentMemoryHeapFactor)
	}
}
