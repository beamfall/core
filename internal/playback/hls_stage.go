package playback

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
)

// This file wires the staged-output publisher (hls_pacing.go) into encoder
// launch (CORE-0022 split, L3b). It is inactive: Sessions.stagedOutput is off
// in production, so every launch still writes straight into its rung
// directory. With it on, a VOD launch on a platform that can pause the encoder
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

// errStagedBudget marks a generation killed for exceeding maxStagedBytes.
var errStagedBudget = errors.New("playback: staged encoder output exceeds the staging budget")

func noDemandLimit() int { return math.MaxInt }

// encoderStage is one staged encoder generation: its publisher and the watcher
// goroutine that owns it until finish.
type encoderStage struct {
	root         *os.Root
	pub          *stagePublisher
	dir          string // the stage directory, the encoder's output directory
	poll         time.Duration
	beforeCommit func(n int)

	proc   atomic.Pointer[ffmpeg.HLSProcess]
	failed atomic.Bool
	// discard tells the watcher to skip its final drain.
	discard atomic.Bool

	stop       chan struct{}
	done       chan struct{}
	finishOnce sync.Once
	// ticks, when set before the watcher starts, replaces its poll ticker.
	// stepped, when set, runs after each poll. Tests set both.
	ticks   <-chan time.Time
	stepped func()

	// Owned by the watcher goroutine.
	sawMedia      bool
	initPublished bool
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
func (s *Sessions) openEncoderStage(rungDir string, rendition ffmpeg.Rendition) (*encoderStage, ffmpeg.Rendition, error) {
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
		stop:         make(chan struct{}),
		done:         make(chan struct{}),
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
		case <-ticks:
			st.step()
			if st.stepped != nil {
				st.stepped()
			}
		}
	}
}

// step drains the stage once. It first checks the staging budget, so a poll
// that finds the budget exceeded publishes nothing. A refused fragment or
// initialization segment fails the generation; any other error is retried on
// the next poll.
func (st *encoderStage) step() {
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
	return st.pub.Publish(noDemandLimit)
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
