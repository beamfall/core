package playback

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
)

// This file wires the staged-output publisher (hls_pacing.go) into encoder
// launch (CORE-0022 split, L3b). Sessions.stagedOutput switches it on; the
// server does so with WithStagedOutput (CORE-2643), and Sessions without it
// write every launch straight into its rung directory. With it on, a VOD
// launch on a platform that can pause the encoder
// writes into its own generation's stage directory, the only directory its
// confinement grants read-write, and a watcher publishes each committed
// fragment, and the initialization segment ahead of the first one, into the
// rung directory. Linear and encrypted runs keep direct output.
//
// Uploaded runs, every production launch since CORE-3940, are staged by
// encderiv's Unix socket output instead (CORE-4202): it receives each file
// into scratch the encoder cannot write, validates it, and publishes
// confirmed segments in order up to the run's publication limit, so FFmpeg
// keeps no read-write grant at all. Sessions sets that limit
// (uploadPublishLimit) under the same stagedOutput switch. Where the
// platform has no Unix output, the loopback HTTP upload route publishes
// directly and is not paced.

// defaultStagePoll is how often a stage watcher looks for committed fragments.
const defaultStagePoll = 50 * time.Millisecond

// Staging limits (CORE-2639). Neither is a kernel-hard bound on disk use: the
// budget is checked once per poll, and the per-file limit bounds each file,
// not their sum.
const (
	// maxStagedBytes is the staging budget: once a poll finds more unpublished
	// bytes than this in a generation's stage and verify directories, the run
	// is killed and both directories removed.
	maxStagedBytes = 512 << 20
	// stagedFileSizeLimit is the RLIMIT_FSIZE a staged encoder runs under.
	stagedFileSizeLimit = 256 << 20
)

// WithStagedOutput routes VOD launches through a stage that publishes each
// run's output only up to its viewers' demand, and paces the encoder to it
// (CORE-2643). Linear runs, encrypted runs and platforms that cannot pause
// an encoder keep direct, unpaced output.
func WithStagedOutput() SessionsOption {
	return func(s *Sessions) { s.stagedOutput = true }
}

// stagedPlaylistName is the playlist FFmpeg writes into the stage with
// temp_file; nothing serves it. maxStagedPlaylistBytes bounds its read.
const (
	stagedPlaylistName     = "live.m3u8"
	maxStagedPlaylistBytes = 4 << 20
)

// errStagedBudget marks a generation killed for exceeding maxStagedBytes.
var errStagedBudget = errors.New("playback: staged encoder output exceeds the staging budget")

// encoderStage is one staged encoder generation: its publisher and the watcher
// goroutine that owns it until finish.
type encoderStage struct {
	root         *os.Root
	pub          *stagePublisher
	dir          string // the stage directory, the encoder's output directory
	poll         time.Duration
	beforeCommit func(n int)
	// base is the segment the generation's encoder started at.
	base int
	// limit is the demand limit Publish runs under: demand's, or a test hook.
	limit func() int
	// demand is the segment demand of the requests this generation serves
	// (CORE-2641), and its limit the publication limit (CORE-2643).
	demand *stageDemand

	proc   atomic.Pointer[ffmpeg.HLSProcess]
	failed atomic.Bool
	// discard tells the watcher to skip its final drain.
	discard atomic.Bool
	// restore asks the watcher to republish the initialization segment
	// from the generation's copy on its next step (restoreInit).
	restore atomic.Bool

	stop       chan struct{}
	done       chan struct{}
	finishOnce sync.Once
	// ticks, when set before the watcher starts, replaces its poll ticker.
	// stepped, when set, runs after each poll. Tests set both.
	ticks   <-chan time.Time
	stepped func()

	// kick asks the watcher for one drain now (drainNow).
	kick chan chan struct{}
	// tail is set by the reaper when a clean exit left playable commits
	// unpublished (CORE-2640). The watcher then closes settled once none is
	// left, or once the generation fails.
	tail       atomic.Bool
	settled    chan struct{}
	settleOnce sync.Once
	// abandoned is closed when a replacement or teardown discards the tail.
	abandoned   chan struct{}
	abandonOnce sync.Once

	// mu guards view, the watcher's summary of the validated-commit set for
	// readers off the watcher goroutine.
	mu   sync.Mutex
	view stageView

	// Owned by the watcher goroutine.
	sawMedia      bool
	initPublished bool
}

// stageView summarizes a generation's validated-commit set.
type stageView struct {
	// frontier is the generation's own frontier: the highest segment n with
	// every segment base..n committed by this generation, base-1 before the
	// first. Segments earlier runs left in the rung directory never count.
	frontier int
	// last is the highest committed segment, base-1 before the first.
	last int
	// lastMedia is the highest committed segment with media, base-1 if none.
	lastMedia int
	// pending counts playable commits not yet public.
	pending int
	// published is the highest segment n with every segment base..n
	// committed with media and made public, base-1 before the first. A
	// public segment missing from the rung directory was deleted behind the
	// run, which never writes it again.
	published int
}

// stagesOutput reports whether session's next VOD launch writes through a
// file stage. An uploaded transcoder never does: unixOutput is the
// production stage for uploaded runs (see uploadPublishLimit).
func (s *Sessions) stagesOutput(session *hlsSession) bool {
	supported := ffmpeg.SupportsHLSPause
	if s.stageSupported != nil {
		supported = s.stageSupported()
	}
	if !s.stagedOutput || !supported || session.secure != nil || session.durationSeconds <= 0 {
		return false
	}
	_, uploaded := s.transcoder.(uploadedTranscoder)
	return !uploaded
}

// openEncoderStage creates a new generation under rungDir and starts its
// watcher. A composed timed-text picture is copied into the stage, since the
// encoder reads it from its output directory. The caller must finish the
// stage.
func (s *Sessions) openEncoderStage(rungDir string, base int, rendition ffmpeg.Rendition) (*encoderStage, ffmpeg.Rendition, error) {
	root, err := os.OpenRoot(rungDir)
	if err != nil {
		return nil, rendition, err
	}
	// The previous run of this rung finished its stage before it exited, so
	// anything left is a crashed generation's.
	if err := purgeStagedOutput(root); err != nil {
		return nil, rendition, errors.Join(err, root.Close())
	}
	pub, err := newStagePublisher(root, int(s.stageGen.Add(1)))
	if err != nil {
		return nil, rendition, errors.Join(err, root.Close())
	}
	st := &encoderStage{
		root:         root,
		pub:          pub,
		dir:          filepath.Join(rungDir, pub.stage),
		poll:         defaultStagePoll,
		beforeCommit: s.stageBeforeCommit,
		base:         base,
		demand:       newStageDemand(base),
		stop:         make(chan struct{}),
		done:         make(chan struct{}),
		kick:         make(chan chan struct{}),
		settled:      make(chan struct{}),
		abandoned:    make(chan struct{}),
		view:         stageView{frontier: base - 1, last: base - 1, lastMedia: base - 1},
	}
	st.limit = st.demand.limit
	if s.stageLimit != nil {
		st.limit = s.stageLimit
	}
	if s.stagePoll > 0 {
		st.poll = s.stagePoll
	}
	rendition = rendition.WithFileSizeLimit(stagedFileSizeLimit)
	if picture, ok := rendition.Picture(); ok && picture.TimedTextPath != "" {
		text, err := os.ReadFile(picture.TimedTextPath)
		if err == nil {
			staged := filepath.Join(pub.stage, filepath.Base(picture.TimedTextPath))
			err = root.WriteFile(staged, text, 0o600)
			picture.TimedTextPath = filepath.Join(rungDir, staged)
			rendition = rendition.WithComposedPicture(picture)
		}
		if err != nil {
			return nil, rendition, errors.Join(err, pub.Close(), root.Close())
		}
	}
	go st.watch()
	return st, rendition, nil
}

// launched settles a stage after its encoder's launch returned. A failed
// launch discards the generation. A process that is not running (one that
// exited during launch, or a test double) wrote all it will write, so its
// output is drained and the generation removed now; a running one is
// finished by its reaper.
func (st *encoderStage) launched(proc *ffmpeg.HLSProcess, err error) (*ffmpeg.HLSProcess, error) {
	if st == nil {
		return proc, err
	}
	if err != nil {
		st.discard.Store(true)
		return proc, errors.Join(err, st.finish())
	}
	if !proc.Running() {
		if err := st.finish(); err != nil {
			slog.Warn("could not remove a staged encoder generation", "dir", st.dir, "err", err)
		}
	}
	return proc, nil
}

// attach records the encoder process a refused fragment must stop.
func (st *encoderStage) attach(proc *ffmpeg.HLSProcess) {
	if st == nil {
		return
	}
	st.proc.Store(proc)
	if st.failed.Load() {
		proc.Kill()
	}
}

// fail stops the encoder whose output the publisher refused.
func (st *encoderStage) fail(err error) {
	slog.Warn("refused staged encoder output; stopping the encoder", "dir", st.dir, "err", err)
	st.failed.Store(true)
	if proc := st.proc.Load(); proc != nil {
		proc.Kill()
	}
}

// finish stops the watcher after a final drain and removes the generation's
// directories. It is idempotent.
func (st *encoderStage) finish() error {
	if st == nil {
		return nil
	}
	var err error
	st.finishOnce.Do(func() {
		close(st.stop)
		<-st.done
		err = errors.Join(st.pub.Close(), st.root.Close())
	})
	return err
}

// refused reports whether the generation's output was refused or exceeded
// the staging budget, so its exit is an output error, never an end of input.
func (st *encoderStage) refused() bool {
	return st != nil && st.failed.Load()
}

func (st *encoderStage) watch() {
	defer close(st.done)
	ticks := st.ticks
	if ticks == nil {
		ticker := time.NewTicker(st.poll)
		defer ticker.Stop()
		ticks = ticker.C
	}
	for {
		select {
		case <-st.stop:
			if !st.discard.Load() {
				st.step()
			}
			return
		case reply := <-st.kick:
			st.step()
			close(reply)
		case <-ticks:
			st.step()
			if st.stepped != nil {
				st.stepped()
			}
		}
	}
}

// drainNow runs one drain on the watcher and waits for it. The reaper calls
// it once the encoder has exited, so every fragment the encoder committed is
// in the validated-commit set before it decides on a tail.
func (st *encoderStage) drainNow() {
	reply := make(chan struct{})
	select {
	case st.kick <- reply:
		<-reply
	case <-st.done:
	}
}

// step drains the stage once. It first checks the staging budget, so a poll
// that finds the budget exceeded publishes nothing. A refused fragment or
// initialization segment fails the generation; any other error is retried on
// the next poll.
func (st *encoderStage) step() {
	if st.restore.Swap(false) && st.initPublished {
		if err := st.pub.RestoreInit(); err != nil {
			slog.Debug("could not restore a staged initialization segment", "dir", st.dir, "err", err)
		}
	}
	st.stepOnce()
	view := st.summarize()
	if st.tail.Load() && (view.pending == 0 || st.failed.Load()) {
		st.settleOnce.Do(func() { close(st.settled) })
	}
}

func (st *encoderStage) stepOnce() {
	if st.failed.Load() {
		return
	}
	if staged, err := st.pub.unpublishedBytes(); err != nil {
		slog.Debug("could not measure staged encoder output", "dir", st.dir, "err", err)
	} else if staged > maxStagedBytes {
		st.fail(fmt.Errorf("%w: %d bytes unpublished", errStagedBudget, staged))
		if err := st.pub.removeUnpublished(); err != nil {
			slog.Warn("could not remove staged encoder output over budget", "dir", st.dir, "err", err)
		}
		return
	}
	err := st.drain()
	switch {
	case err == nil:
	case errors.Is(err, errStagedOutput), errors.Is(err, errInitOversized):
		st.fail(err)
	default:
		slog.Debug("staged encoder output not drained yet", "dir", st.dir, "err", err)
	}
}

// drain commits every fragment the encoder has committed to the stage, makes
// the initialization segment public with the first one that carries media,
// and publishes the validated fragments.
func (st *encoderStage) drain() error {
	segments, err := st.committedSegments()
	if err != nil {
		return err
	}
	for _, n := range segments {
		if _, ok := st.pub.commit(n); ok {
			continue
		}
		if st.beforeCommit != nil {
			st.beforeCommit(n)
		}
		empty, err := st.pub.Commit(n)
		if err != nil {
			return err
		}
		st.sawMedia = st.sawMedia || !empty
	}
	if !st.sawMedia {
		return nil
	}
	if !st.initPublished {
		if err := st.pub.CopyInit(); err != nil {
			return err
		}
		st.initPublished = true
	}
	return st.pub.Publish(st.limit)
}

// summarize refreshes view from the validated-commit set. Only the watcher
// calls it while it runs.
func (st *encoderStage) summarize() stageView {
	view := stageView{frontier: st.base - 1, last: st.base - 1, lastMedia: st.base - 1, published: st.base - 1}
	for n, c := range st.pub.commits {
		view.last = max(view.last, n)
		if !c.empty {
			view.lastMedia = max(view.lastMedia, n)
			if !c.public {
				view.pending++
			}
		}
	}
	for {
		c, ok := st.pub.commits[view.frontier+1]
		if !ok {
			break
		}
		view.frontier++
		if c.public && view.published == view.frontier-1 {
			view.published = view.frontier
		}
	}
	st.mu.Lock()
	st.view = view
	st.mu.Unlock()
	return view
}

// snapshot returns the latest view.
func (st *encoderStage) snapshot() stageView {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.view
}

// covers reports whether segment is one the generation committed and so will
// publish, or consume as empty, without its encoder.
func (st *encoderStage) covers(segment int) bool {
	view := st.snapshot()
	return segment >= st.base && segment <= view.last
}

// published reports whether the generation already made segment public.
func (st *encoderStage) published(segment int) bool {
	return segment >= st.base && segment <= st.snapshot().published
}

// restoreInit asks the watcher to republish the generation's initialization
// segment and waits for it.
func (st *encoderStage) restoreInit() {
	st.restore.Store(true)
	st.drainNow()
}

// abandon discards a tail: a replacement or teardown no longer wants its
// remaining output. The reaper then removes the generation.
func (st *encoderStage) abandon() {
	st.abandonOnce.Do(func() { close(st.abandoned) })
}

// endedListing reads the playlist the encoder left in the stage and returns
// the last segment it lists when it is well formed, lists segments base..last
// contiguously and ends with ENDLIST. The reaper reads it after the exit and
// before the stage is removed.
func (st *encoderStage) endedListing() (int, bool) {
	f, err := st.pub.openChecked(st.pub.stage, stagedPlaylistName)
	if err != nil {
		return 0, false
	}
	data, err := io.ReadAll(io.LimitReader(f, maxStagedPlaylistBytes+1))
	if err = errors.Join(err, f.Close()); err != nil || len(data) > maxStagedPlaylistBytes {
		return 0, false
	}
	return parseStagedPlaylist(string(data), st.base)
}

// parseStagedPlaylist checks an FFmpeg media playlist: #EXTM3U first, segment
// URIs contiguous from base, and #EXT-X-ENDLIST after the last one.
func parseStagedPlaylist(data string, base int) (int, bool) {
	lines := strings.Split(data, "\n")
	if strings.TrimRight(lines[0], "\r") != "#EXTM3U" {
		return 0, false
	}
	last, ended := base-1, false
	for _, line := range lines[1:] {
		line = strings.TrimRight(line, "\r")
		switch {
		case line == "":
		case line == "#EXT-X-ENDLIST":
			ended = true
		case line[0] == '#':
		default:
			match := segmentName.FindStringSubmatch(line)
			if ended || match == nil {
				return 0, false
			}
			n, err := strconv.Atoi(match[1])
			if err != nil || n != last+1 {
				return 0, false
			}
			last = n
		}
	}
	return last, ended && last >= base
}

// finalized reports whether a generation that exited cleanly accounted for
// the whole run (finalizeStaged's commit half): the playlist ended listing
// base..listed, listed is the generation's last commit, every segment from
// base through it was committed by this generation, and each one is public or
// was consumed as empty. A file an earlier generation left at a listed name
// does not count. Call it only after finish, once the commit set is final.
func (st *encoderStage) finalized(listed int, listedOK bool) bool {
	if !listedOK || st.failed.Load() {
		return false
	}
	for n := st.base; n <= listed; n++ {
		c, ok := st.pub.commit(n)
		if !ok || !c.empty && !c.public {
			return false
		}
	}
	view := st.snapshot()
	return view.last == listed && view.frontier == listed
}

// committedSegments lists the segment numbers the encoder has renamed into
// place in the stage, lowest first. Temp files do not match segmentName.
func (st *encoderStage) committedSegments() ([]int, error) {
	dir, err := st.root.Open(st.pub.stage)
	if err != nil {
		return nil, err
	}
	names, err := dir.Readdirnames(-1)
	if err = errors.Join(err, dir.Close()); err != nil {
		return nil, err
	}
	var segments []int
	for _, name := range names {
		match := segmentName.FindStringSubmatch(name)
		if match == nil {
			continue
		}
		n, err := strconv.Atoi(match[1])
		if err != nil {
			return nil, fmt.Errorf("playback: staged segment %q: %w", name, err)
		}
		segments = append(segments, n)
	}
	slices.Sort(segments)
	return segments, nil
}

// stageTail is a session's tail generation (CORE-2640): a staged run whose
// encoder exited cleanly before all its commits were public, and its rung.
type stageTail struct {
	run  *encoderRun
	rung string
}

// tailCoversLocked returns the session's tail run when it covers rung's
// segment, so a request waits on it instead of starting an encoder. Callers
// hold the manager lock.
func (h *hlsSession) tailCoversLocked(rung string, segment int) *encoderRun {
	if t := h.tail; t != nil && t.rung == rung && t.run.stage.covers(segment) {
		return t.run
	}
	return nil
}

// abandonTailLocked discards the session's tail for a replacement or a
// teardown. Its waiters see a stopped run and follow the session's next one.
// Callers hold the manager lock.
func (h *hlsSession) abandonTailLocked() {
	t := h.tail
	if t == nil {
		return
	}
	h.tail = nil
	t.run.acceptReasonLocked(exitStopped)
	t.run.stage.abandon()
}
