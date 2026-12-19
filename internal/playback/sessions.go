package playback

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/beamfall/core/internal/encderiv"
	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/governor"
	"github.com/beamfall/core/internal/playback/subtitleingest"
	"github.com/beamfall/core/internal/store"
	"github.com/fsnotify/fsnotify"
)

// Transcoder is playback's slice of the FFmpeg seam (interface at the
// consumer), satisfied by *ffmpeg.Runner. Both starters encode exactly one
// rendition — ADR-0010 §8: a live FFmpeg session produces one rendition.
type Transcoder interface {
	// StartHLS is the legacy linear mode for media with unknown duration:
	// ffmpeg owns the event playlist and segments grow from zero.
	StartHLS(ctx context.Context, src, dir string, rendition ffmpeg.Rendition) (*ffmpeg.HLSProcess, error)
	// StartHLSSegments produces numbered segments from an offset, backing the
	// synthesized VOD playlist (seek-ahead and rendition-switch restarts land
	// here).
	StartHLSSegments(ctx context.Context, src, dir string, startSegment, segmentSeconds int, rendition ffmpeg.Rendition) (*ffmpeg.HLSProcess, error)
}

// multiRungTranscoder emits a rung and its ladder neighbour from one
// uploaded process (CORE-0025). SharesEncode answers, before any endpoint is
// opened, whether two renditions can share that process. *ffmpeg.Runner
// satisfies it.
type multiRungTranscoder interface {
	SharesEncode(ctx context.Context, src string, renditions []ffmpeg.Rendition) bool
	StartUploadedHLSSegmentsMulti(ctx context.Context, src string, outputs []ffmpeg.UploadedRungOutput, startSegment, segmentSeconds int) (*ffmpeg.HLSProcess, error)
}

// styledSubtitleExtractor is a transcoder that can pull a styled (ASS/SSA)
// subtitle stream and its file's font attachments, so a text burn-in renders
// with libass in the script's own fonts. *ffmpeg.Runner satisfies it.
type styledSubtitleExtractor interface {
	ExtractStyledSubtitle(ctx context.Context, path string, index int) ([]byte, error)
	SubtitleFontIndexes(ctx context.Context, path string) ([]int, error)
	ExtractSubtitleFont(ctx context.Context, path string, index int) ([]byte, error)
}

type transcodeCodecSupporter interface {
	SupportsTranscodeCodec(codec string) bool
}

// encodePolicySource is a transcoder that applies the Console encode policy
// (CORE-2452). Each session snapshots it once at creation and decides both its
// ladder and its encoder from that snapshot, so a later Console save changes
// only sessions started after it.
type encodePolicySource interface {
	EncodePolicy() ffmpeg.EncodePolicy
	SupportsTranscodeCodecUnder(policy ffmpeg.EncodePolicy, codec string) bool
	SoftwareH264Under(policy ffmpeg.EncodePolicy) bool
}

// SessionKey identifies one transcode session: the same auth session asking
// for the same Media under the same declared capability reuses the running
// transcode instead of forking another. ProfileCapability is the third axis of
// ADR-0010 §6 identity; a cast/AirPlay receiver profile therefore addresses a
// new session.
type SessionKey struct {
	SessionID         store.SessionID
	MediaID           store.MediaID
	ProfileCapability string
}

const (
	segmentSeconds = 4
	// TranscodeStartLatencyBudget is the server-side SLO from a first HLS
	// segment request until that segment is playable. It is deliberately
	// distinct from ADR-0008's direct-play-only <2s first-frame target.
	TranscodeStartLatencyBudget = 8 * time.Second
	// PostSeekTranscodeLatencyBudget bounds a missing segment request after a
	// session has encoded at least once, including far-seek and rendition-switch
	// restarts. Keeping this separate makes live-encode seek cost measurable.
	PostSeekTranscodeLatencyBudget = 6 * time.Second
	// Copy-mode HLS can only cut at source keyframes. The common long-GOP case
	// this path exists for is 10s, so advertise and seek on that clock instead
	// of pretending copied video can honor the re-encode path's 4s cadence.
	audioCopySegmentSeconds = 10
	// seekLookaheadSegments is how far past the produced frontier a request
	// may always wait for the running transcode instead of forcing a restart.
	// Past it, a run with a measured pace waits only when its ETA fits
	// PostSeekTranscodeLatencyBudget (CORE-0023).
	seekLookaheadSegments = 3
	// paceAlpha weights each new frontier-advance sample in a run's
	// realtime-factor EWMA (CORE-0023).
	paceAlpha = 0.3
	// realtimeHeadroom is the realtime factor a video rung's encoder must hold
	// for a viewer to play it without stalling once the lead is spent; below
	// it the next lower rung is the warranted start level (CORE-0023).
	realtimeHeadroom = 1.1
	// Time-based lookahead for keyframe timelines and short-segment rungs where
	// segments are 1–2s, preventing unnecessary remux/transcode restarts on
	// small forward seeks, startup prefetches, or 10s merged-segment prefetches
	// (CORE-0023).
	encodeSeekLookahead = 16 * time.Second
	copySeekLookahead   = 30 * time.Second
	// Encode-ahead pacing thresholds (CORE-0022): pause the live encoder when
	// it has produced encodeAheadHighWater segments past the client's playhead
	// with no waiting requests, and resume when the playhead approaches within
	// encodeAheadLowWater segments of the produced frontier.
	encodeAheadHighWater          = 16
	encodeAheadLowWater           = 6
	sessionIdleTimeout            = 5 * time.Minute
	speculativeSessionIdleTimeout = 60 * time.Second
	fileWaitTimeout               = 15 * time.Second
	// safetyPollInterval is the coarse re-check cadence in the event-driven
	// waitForFile: long enough that it is not a busy-poll (the old loop spun at
	// 100ms), short enough that a missed/coalesced fsnotify event still resolves
	// within a segment's worth of time so playback never stalls on a dropped
	// notification.
	safetyPollInterval = 1 * time.Second
	// fileEventSettleDelay closes the create-before-write race: some backends
	// report Create before the first bytes are visible and then coalesce the
	// following Write. One delayed, event-triggered stat is enough to observe
	// the settled file without returning to periodic busy-polling.
	fileEventSettleDelay = 25 * time.Millisecond
	// defaultTranscodeCap is the per-server concurrent-transcode cap
	// (ADR-0010 §6 admission control), overridable via SetTranscodeCap.
	defaultTranscodeCap = 4
	// preemptIdleAfter is how long a session must sit without a fetch or a
	// playback progress report before admission control may preempt it for a
	// new session. Keepalive is the segment/playlist fetch stream plus
	// progress reports (a buffered client fetches rarely), so an actively-streaming
	// client is never preempted — it never fails mid-stream — while a reaped
	// paused client resumes transparently at position.
	preemptIdleAfter = 30 * time.Second
	// maxRequestEncoderRestarts bounds how many times one waiting request
	// restarts an encoder that died under it before failing fast.
	maxRequestEncoderRestarts = 2
	// encoderRestartBudget restarts per encoderRestartWindow bound crash
	// recovery across all of a session's requests, so a source that kills
	// FFmpeg every time fails fast instead of respawning on every fetch.
	encoderRestartBudget = 3
	encoderRestartWindow = time.Minute
	// encoderStallTimeout is how long a live encoder's output position may stay
	// still while a request waits on it before the encoder counts as hung and
	// is killed. It exceeds both latency budgets so a slow but working start
	// is never mistaken for a hang.
	encoderStallTimeout = 15 * time.Second
	// encoderMaxFailedRuns is how many encoder runs in a row may crash or
	// stall without writing a segment before the session is marked failed.
	// The sliding restart budget refills every encoderRestartWindow, so on
	// its own it lets a source that always hangs the encoder (a 15 s stall,
	// a restart, another stall) cycle forever while the player retries 503s
	// (CORE-2379). Once failed, the session answers ErrTranscodeFailed.
	encoderMaxFailedRuns = 4
)

// errEncoderExited is waitForArtifact's signal that the encoder producing the
// awaited artifact has exited without producing it.
var errEncoderExited = errors.New("live transcode exited")

// errSessionChanged is waitForArtifact's signal that session state visible to
// waiters changed (publish, start, generation change, tail, or teardown).
var errSessionChanged = errors.New("playback session changed")

// errEncoderFailing is returned once crash recovery is exhausted: the
// encoder keeps dying and the restart budget is spent.
var errEncoderFailing = errors.New("live transcode keeps failing")

// errEncoderEnded is returned when the encoder reached the end of its input
// without producing the awaited artifact and the source is not known to be
// short — an encoder fault rather than a missing segment.
var errEncoderEnded = errors.New("live transcode ended without producing the artifact")

// ErrTranscodeFailed is returned once a session's encoder has crashed or
// stalled encoderMaxFailedRuns times in a row without writing a segment.
// Unlike errEncoderFailing it is terminal for the session: retrying the same
// session cannot succeed, so callers answer a non-retryable status.
var ErrTranscodeFailed = errors.New("live transcode failed")

// encoderExit classifies how a live FFmpeg process ended.
type encoderExit int

const (
	// exitStopped: the server stopped it (rendition switch, far seek,
	// eviction, shutdown). Expected; never restarted on its behalf.
	exitStopped encoderExit = iota
	// exitEndOfInput: FFmpeg exited cleanly after reading its whole input.
	exitEndOfInput
	// exitCrashed: FFmpeg died on its own with a failure status or signal.
	exitCrashed
	// exitStalled: the stall watchdog killed FFmpeg because its output
	// position stopped advancing while a request waited. Recovered like a crash.
	exitStalled
)

// encoderRun is one FFmpeg process generation. exited is closed by the
// process reaper after it has recorded outcome and released the session's
// hold on the process, so a request waiting on an artifact notices the exit
// at once instead of waiting out its latency budget. exited is nil for a
// process that is not running (test transcoders), which never signals.
type encoderRun struct {
	session     *hlsSession
	proc        *ffmpeg.HLSProcess
	ctx         context.Context
	cancel      context.CancelFunc
	reaped      chan struct{}
	exited      chan struct{}
	outcome     encoderExit
	hasReason   bool
	stopIssued  bool
	outputOwner bool
	carry       *encoderStart
	transfer    *encoderStart
	waiting     atomic.Int32
	pauseMu     sync.Mutex
	paused      atomic.Bool
	resumedAt   atomic.Int64 // UnixNano of last Resume(); floors stall check
	live        *encderiv.LiveRun
	pace        encoderPace
	// stage is the run's staged output generation, nil for direct output. It
	// is set before launch; the reaper finishes it once the process exits.
	stage *encoderStage
	// pair is the second rung this run's process emits beside the one it
	// was started for, or "" for a single-rung run (CORE-0025). Set before
	// spawn under the manager lock.
	pair string
	// preexisting is the segment files the rungs this run may write held
	// before it wrote anything; set once before launch and read-only
	// afterwards (CORE-0022).
	preexisting *segmentSnapshot
}

// encoderPace is a run's measured encode speed (CORE-0023): an EWMA of the
// source time its frontier advances per wall second on the Sessions clock, so
// 1 is realtime and 0 means no sample yet. anchorPos is the frontier's
// position at the last advance, anchorAt when it was seen and resumes the
// run's resumedAt then, so an interval that spans a pause is not sampled. The
// first advance only anchors, keeping encoder warm-up out of the factor.
// lowNoted records that the below-realtime decision was logged. Guarded by
// Sessions.mu.
type encoderPace struct {
	factor    float64
	anchorPos time.Duration
	anchorAt  time.Time
	resumes   int64
	lowNoted  bool
}

// noteAdvanceLocked folds a frontier advance to source position pos, seen at
// now, into the run's realtime factor. An interval with no elapsed clock time
// keeps its anchor so its progress still counts; one that spans a pause
// re-anchors unsampled.
func (r *encoderRun) noteAdvanceLocked(pos time.Duration, now time.Time) {
	p := &r.pace
	resumes := r.resumedAt.Load()
	if !p.anchorAt.IsZero() && !r.paused.Load() && resumes == p.resumes {
		elapsed := now.Sub(p.anchorAt).Seconds()
		if elapsed <= 0 {
			return
		}
		sample := (pos - p.anchorPos).Seconds() / elapsed
		if p.factor == 0 {
			p.factor = sample
		} else {
			p.factor += paceAlpha * (sample - p.factor)
		}
	}
	p.anchorPos, p.anchorAt, p.resumes = pos, now, resumes
}

// advanceFrontierLocked caches a scanned frontier for run and, when it moved,
// samples run's realtime factor on the manager clock. It reports whether the
// session accepted the scan as run's.
func (s *Sessions) advanceFrontierLocked(session *hlsSession, run *encoderRun, rungID string, base, scanned int) bool {
	prior := session.frontier
	if !s.transitionLocked(session, advanceFrontier{run: run, rungID: rungID, base: base, scanned: scanned}).accepted {
		return false
	}
	if rung, ok := session.rung(rungID); ok && scanned > prior && scanned >= base {
		run.noteAdvanceLocked(session.segmentStart(rung, scanned), s.now())
	}
	return true
}

// segmentSnapshot records the segment files a run's rung directories held
// when the run started: the rung it was started for and the pair it may also
// emit (CORE-0025). A backward seek restarts the encoder below segments an
// earlier run left behind; counting those as the new run's frontier would
// pause it at once and delay its resume until the playhead starves, so
// scanFrontier skips files the run's snapshot still matches.
type segmentSnapshot struct {
	rungs map[string]map[int]fs.FileInfo
}

func (h *hlsSession) snapshotSegmentsIn(root string, base int, rungs ...string) *segmentSnapshot {
	snap := &segmentSnapshot{rungs: map[string]map[int]fs.FileInfo{}}
	for _, rung := range rungs {
		if rung == "" {
			continue
		}
		files := map[int]fs.FileInfo{}
		snap.rungs[rung] = files
		entries, err := h.readRungIn(root, rung)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			match := segmentName.FindStringSubmatch(entry.Name())
			if match == nil {
				continue
			}
			segment, _ := strconv.Atoi(match[1])
			if segment < base {
				continue
			}
			if info, err := entry.Info(); err == nil {
				files[segment] = info
			}
		}
	}
	return snap
}

// covers reports whether the snapshot was taken for rung, so its absence of
// a file means the run wrote it.
func (p *segmentSnapshot) covers(rung string) bool {
	if p == nil {
		return false
	}
	_, ok := p.rungs[rung]
	return ok
}

// written reports whether info is a segment the run wrote itself: absent from
// the snapshot, replaced (another inode, or another segment-memory entry), or
// rewritten in place. A rung the snapshot does not cover counts every file,
// as before CORE-0022.
func (p *segmentSnapshot) written(rung string, segment int, info fs.FileInfo) bool {
	if !p.covers(rung) {
		return true
	}
	old, ok := p.rungs[rung][segment]
	if !ok {
		return true
	}
	// Segment memory entries carry no inode (Sys is nil); memory never
	// rewrites a held segment, so an unchanged mtime and size is the same one.
	same := os.SameFile(old, info) || (old.Sys() == nil && info.Sys() == nil)
	return !same || !old.ModTime().Equal(info.ModTime()) || old.Size() != info.Size()
}

func (r *encoderRun) prior() *segmentSnapshot {
	if r == nil {
		return nil
	}
	return r.preexisting
}

func (r *encoderRun) pauseIfIdle() {
	if r == nil || r.proc == nil {
		return
	}
	r.pauseMu.Lock()
	defer r.pauseMu.Unlock()
	if r.paused.Load() || r.waiting.Load() > 0 {
		return
	}
	// Hold the live run's idle timeout first: a stopped encoder sends
	// nothing, and an uploaded rung's endpoint would otherwise expire the run
	// and kill the paused encoder after its idle timeout.
	r.holdLive(true)
	if !r.proc.Pause() {
		r.holdLive(false)
		return
	}
	r.paused.Store(true)
	// Recheck waiting under pauseMu after publishing paused=true: paired
	// with waitForEncoder's waiting.Add(1) -> resumeIfPaused() paused.Load(),
	// sequentially consistent atomics guarantee at least one side observes
	// the other and wakes the encoder immediately.
	if r.waiting.Load() > 0 {
		r.resumedAt.Store(time.Now().UnixNano())
		_ = r.proc.Resume()
		r.holdLive(false)
		r.paused.Store(false)
	}
}

// holdLive suspends or continues the live run's idle timeout around a
// pause. run.live is set before the watcher that pauses starts, and never
// changes after.
func (r *encoderRun) holdLive(on bool) {
	switch {
	case r.live == nil:
	case on:
		r.live.Suspend()
	default:
		r.live.Continue()
	}
}

func (r *encoderRun) resumeIfPaused() {
	if r == nil || r.proc == nil {
		return
	}
	if !r.paused.Load() {
		return
	}
	r.pauseMu.Lock()
	defer r.pauseMu.Unlock()
	if !r.paused.Load() {
		return
	}
	// Record the stall-timer floor BEFORE clearing paused so a concurrent
	// watchForStall tick can never observe paused==false with a stale timestamp.
	r.resumedAt.Store(time.Now().UnixNano())
	_ = r.proc.Resume()
	r.holdLive(false)
	r.paused.Store(false)
}

func (s *Sessions) resumeEncoder(run *encoderRun) error {
	if run == nil || !run.paused.Load() {
		return nil
	}
	s.mu.Lock()
	var path *scratchPath
	if run.session != nil {
		path = run.session.scratch
	}
	s.mu.Unlock()
	if err := s.admitScratchResume(path); err != nil {
		return err
	}
	run.resumeIfPaused()
	return nil
}

func (r *encoderRun) lastProgressAt() time.Time {
	progressed := r.proc.ProgressedAt()
	if resumed := r.resumedAt.Load(); resumed > 0 {
		if t := time.Unix(0, resumed); t.After(progressed) {
			return t
		}
	}
	return progressed
}

func (r *encoderRun) exitedChan() <-chan struct{} {
	if r == nil {
		return nil
	}
	return r.exited
}

func (r *encoderRun) hasExited() bool {
	if r == nil || r.exited == nil {
		return false
	}
	select {
	case <-r.exited:
		return true
	default:
		return false
	}
}

// ErrTranscodeCapacity is returned when admission control cannot start
// another transcode: every slot is held by an actively-streaming session.
var ErrTranscodeCapacity = errors.New("transcode capacity reached")

// ErrSessionEvicted is returned when the session a request is serving was torn
// down (device revocation, idle reap, preemption, mode-shaping replacement)
// before the request could act on it. The request fails rather than resurrecting
// a session the server has already decided to stop — ADR-0012 §7's revoked
// device must not keep streaming.
var ErrSessionEvicted = errors.New("playback session evicted")

// Priority ranks a transcode session for admission (ADR-0010 §6: "higher-
// priority preempts lower-priority"). Higher value wins. The default zero
// value is PriorityNormal, so a caller that supplies no priority — including
// the existing CanAdmit/FilePath entry points, which delegate at the default —
// behaves exactly as before: every session is equal-priority and only the idle
// rule preempts.
//
// The rule the two ranks express: a strictly-higher-priority newcomer may
// preempt a lower-priority session *even while it is actively streaming* (the
// lower-priority stream is the one that drops to a lower quality or queues —
// ADR-0010 §6's "drop or queue, never fail the privileged stream"); an equal-
// or-lower-priority newcomer falls back to the idle-only rule and never
// interrupts an active peer of equal-or-higher standing.
type Priority int

const (
	// PrioritySpeculative ranks a background speculative pre-warm strictly below
	// any real viewer stream. It is always immediately preemptable by
	// PriorityNormal or PriorityForeground (bypassing the idle grace window) and
	// never preempts a real session.
	PrioritySpeculative Priority = -1
	// PriorityNormal is the default rank for an ordinary viewer stream.
	PriorityNormal Priority = 0
	// PriorityForeground ranks a stream the server must protect over an
	// ordinary one — the foreground/interactive playhead the operator chose to
	// privilege. It outranks PriorityNormal, so a foreground start may preempt a
	// normal stream that has no free slot to give it, while a normal start can
	// never preempt a foreground one.
	PriorityForeground Priority = 10
)

type hlsSession struct {
	cutoffCtx             context.Context
	cancelCutoff          context.CancelFunc
	admitted              bool
	device                store.DeviceID
	library               store.LibraryID
	profile               store.ProfileID
	loadProfile           func(context.Context, store.ProfileID) (store.Profile, error)
	binders               int
	probes                map[*probeOwner]struct{}
	keyframeLoads         int
	setup                 *setupOperation
	failedSetup           *setupOperation
	writing               *encoderRun
	artifactVersion       uint64
	inspections           int
	inspectionDone        chan struct{}
	predecessorWait       []<-chan struct{}
	sourceDurationSeconds int
	key                   SessionKey
	state                 sessionState
	teardown              *sessionTeardown
	dir                   string
	scratch               *scratchPath
	joins                 map[string]chan struct{}
	src                   string
	sourceInfo            os.FileInfo
	sourceOwner           *sourceGenerationOwner
	sourceGeneration      string
	durationSeconds       int
	requestedFrontier     int
	rungs                 []Rung
	audioProfile          ffmpeg.AudioProfile
	audioStreamIndex      *int
	sourceVideo           VideoSignal
	burnSubtitleIndex     int
	// burnSubtitleFile and burnFontsDir are the extracted styled subtitle
	// script and its embedded fonts when the burned stream is ASS/SSA text;
	// empty for a bitmap burn-in, which overlays the stream directly.
	burnSubtitleFile string
	burnFontsDir     string
	// encodePolicy is the Console encode policy this session started under
	// (CORE-2452); nil when the transcoder applies none.
	encodePolicy *ffmpeg.EncodePolicy
	// audioSource marks a source without a picture (no frame size): an encode
	// from its start keeps the source's priming (ffmpeg.Rendition.KeepPriming),
	// so the output carries exactly the encoder delay playbackInfo reports.
	audioSource bool
	// primed, when set, is the exact uniform-grid layout of a primed AAC
	// encode of an audio-only source (CORE-1863): the encoder's priming and
	// end padding run past the source's whole seconds, so its last segment
	// can lie beyond the grid the integer duration implies.
	primed primedGrid
	// composed, when set, is the composed picture the session's single rung
	// draws over the source's audio (see StreamShape.ComposedPicture), and
	// picture is its encoder input as laid out in the session directory.
	composed *ComposedPicture
	picture  *ffmpeg.ComposedPicture
	// adjust is the pitch shift and tempo change every encode applies (see
	// StreamShape.Adjust). durationSeconds, segments and the source end are
	// then on the adjusted output timeline.
	adjust ffmpeg.AudioAdjust
	// timeline lays out the audio-copy rung's segments at the source's own
	// keyframes (CORE-0021); nil keeps the uniform grid.
	timeline *keyframeTimeline
	// currentRung is the rendition the live FFmpeg process was started for;
	// "" until the first segment request starts one. pairRung is the ladder
	// neighbour the same process also emits, or "" (one process per live
	// session, at most two renditions, ADR-0010 §8 — a switch to a rung the
	// process does not emit replaces it). See emitsRungLocked.
	currentRung string
	pairRung    string
	// pairOff disables pairing after a failed pair upload.
	pairOff  bool
	onDemand bool
	// deliveredRung is the rendition whose media the viewer was last served,
	// from a running encoder or from segments already on disk. Unlike
	// currentRung it outlives the encoder: a finished encode is still what the
	// viewer is being served until the session ends.
	deliveredRung string
	// deliveredAt is when deliveredRung was last served, at the validated
	// artifact open. lastAccess also moves on setup reuse and failed requests.
	deliveredAt time.Time
	proc        *ffmpeg.HLSProcess
	// start is held while ensureRung stops a replaced process and spawns
	// the next one with mu released. The session keeps its transcode slot and
	// lease meanwhile.
	start *encoderStart
	// lastStart records the most recent failed encoderStart on this session
	// until the next start begins or a run launches, so a waiter waking after
	// a replacement launch failure still observes its error. Guarded by
	// Sessions.mu.
	lastStart *encoderStart
	// changed is closed and replaced whenever session state visible to waiters
	// changes (publish, start, generation change, run exit, tail, teardown).
	// Guarded by Sessions.mu.
	changed     chan struct{}
	baseSegment int
	// frontier caches the highest produced segment for the current
	// (proc, baseSegment) generation so the common seek-lookahead check needs no
	// syscall under the lock. It only ever advances forward within a generation
	// (ffmpeg writes segments monotonically from baseSegment) and is reset to
	// baseSegment-1 whenever a new process starts. A cache miss (a request beyond
	// the cached frontier) refreshes it off-lock via refreshFrontier, never under
	// s.mu, so a directory ReadDir never blocks the session lock.
	frontier   int
	lastAccess time.Time
	// priority is this session's admission rank. It is set the
	// first time the session is admitted and raised, never lowered, if a later
	// request asks for a higher rank — a session that has earned foreground
	// standing keeps it for the rest of its life so a normal sibling cannot
	// later evict an actively-streaming privileged stream.
	priority Priority
	// degraded marks a capacity-degraded Watch-Party session (ADR-0010 §6 "drop
	// to this quality"; PANEL-16): its rung set is capped to the single lowest
	// rung and its admission is allowed to exceed the concurrent-transcode cap
	// when no slot can be freed, so the member keeps a (lowest-quality) stream
	// rather than being refused and fractured out of the party.
	degraded bool
	// started records that this session has successfully started an encoder at
	// least once. It remains true after process exit/reap so later misses use the
	// post-seek budget rather than being misclassified as first start.
	started bool
	// transcodeLease is the governor realtime-transcode lease this session holds
	// while it has a live FFmpeg process. It is acquired before the
	// process launches (so generation is preempted the moment the session commits
	// to spawning), carried across in-place process replacements, and released
	// exactly once on launch-failure rollback, process reap, or teardown. nil
	// means the session holds no live process (or the governor is unwired).
	transcodeLease *governor.TranscodeLease
	charged        bool
	watcherMu      sync.Mutex
	watcher        *sessionWatcher
	sharedGroup    *sharedGroup
	sharedDir      string
	// segMem is the segment memory this plaintext session's media segments
	// are held in, or nil; set at creation and never changed. evictedBelow is, per rung, the segment below which
	// they were released behind the playhead; guarded by the manager lock.
	segMem       *encderiv.SegmentMemory
	evictedBelow map[string]int
	// run is the generation of the current or most recent process (proc).
	run *encoderRun
	// tail is a staged run whose encoder exited cleanly with playable
	// commits still unpublished (CORE-2640). Its slot and lease are released,
	// but its generation keeps publishing; requests it covers wait on it
	// instead of starting an encoder. Guarded by the manager lock.
	tail *stageTail
	// lastCrashed records that the most recent process exit was a crash, so
	// the next start is a crash restart and draws on crashRestarts.
	lastCrashed bool
	// crashRestarts holds the start times of recent crash restarts, bounding
	// them to encoderRestartBudget per encoderRestartWindow.
	crashRestarts []time.Time
	// failedRuns counts encoder runs in a row that crashed or stalled
	// without writing a segment; transcodeFailed latches once it reaches
	// encoderMaxFailedRuns.
	failedRuns      int
	transcodeFailed bool
	// forceSoftware latches pure software fallback for the rest of the
	// session once a hardware-accelerated live transcode fails unexpectedly.
	forceSoftware atomic.Bool
	// sourceEnd is an upper bound on where the source's media ends, known
	// once an encoder hit end of input early or produced a segment with no
	// media (a truncated file whose probed duration overstates it). It only
	// ever lowers. Segments starting at or after it are refused as
	// ErrSourceEnded instead of being encoded as empty segments.
	sourceEnd      time.Duration
	sourceEndKnown bool
	// resumeSeconds is where playback info resumed the viewer, as a source
	// position. The session's first encoder starts at the segment containing
	// it, so a resume spawns FFmpeg once instead of starting at 0 for init.mp4
	// and restarting at the first media request. Cleared once an encoder
	// starts.
	resumeSeconds int
	// secure is the source of a session on an Encrypted Library and live its
	// encrypted file store (ADR-0236); both nil otherwise. revokeDone ends
	// the session's revocation watcher; detachment closes it.
	secure     *EncryptedSource
	live       *encderiv.LiveSession
	upload     *encderiv.LiveSession
	revokeDone chan struct{}
	dirMu      sync.RWMutex
}

// beyondSourceEndLocked reports whether a segment starts at or past the known
// source end.
func (h *hlsSession) beyondSourceEndLocked(rung Rung, segment int) bool {
	return h.sourceEndKnown && h.segmentStart(rung, segment) >= h.sourceEnd
}

// changedChanLocked returns the session's current change-notification channel.
// Callers hold Sessions.mu.
func (h *hlsSession) changedChanLocked() <-chan struct{} {
	if h.changed == nil {
		h.changed = make(chan struct{})
	}
	return h.changed
}

// notifyChangedLocked rotates h.changed, waking every session waiter.
// Callers hold Sessions.mu.
func (h *hlsSession) notifyChangedLocked() {
	if h.changed != nil {
		close(h.changed)
		h.changed = nil
	}
}

func (s *Sessions) notifySessionChanged(session *hlsSession) {
	if session == nil {
		return
	}
	s.mu.Lock()
	session.notifyChangedLocked()
	s.mu.Unlock()
}

// keyframeTimeline returns the session's keyframe layout for rung, or nil
// when rung uses the uniform segment grid.
func (h *hlsSession) keyframeTimeline(rung Rung) *keyframeTimeline {
	if rung.CopyVideo {
		return h.timeline
	}
	return nil
}

// segmentCount is how many segments rung's playlist lists.
func (h *hlsSession) segmentCount(rung Rung) int {
	if t := h.keyframeTimeline(rung); t != nil {
		return t.segmentCount()
	}
	if h.primed.segments > 0 {
		return h.primed.segments
	}
	return segmentCount(h.durationSeconds, rungSegmentSeconds(rung))
}

// playlistSegmentCount is how many segments rung's playlist lists: one per
// encoder segment on the uniform grid, one per merged run of GOPs on a
// keyframe timeline.
func (h *hlsSession) playlistSegmentCount(rung Rung) int {
	if t := h.keyframeTimeline(rung); t != nil {
		return t.playlistSegmentCount()
	}
	return h.segmentCount(rung)
}

// encoderSegments is the range [first, end) of encoder segments that rung's
// playlist segment is made of.
func (h *hlsSession) encoderSegments(rung Rung, segment int) (first, end int) {
	if t := h.keyframeTimeline(rung); t != nil {
		return t.encoderSegments(segment)
	}
	return segment, segment + 1
}

// segmentStart is where rung's segment begins on the source timeline.
func (h *hlsSession) segmentStart(rung Rung, segment int) time.Duration {
	if t := h.keyframeTimeline(rung); t != nil {
		return t.segmentStart(segment)
	}
	return time.Duration(segment*rungSegmentSeconds(rung)) * time.Second
}

func (h *hlsSession) rung(id string) (Rung, bool) {
	for _, rung := range h.rungs {
		if rung.ID == id {
			return rung, true
		}
	}
	return Rung{}, false
}

// IsAudioCopyArtifact reports whether name addresses the audio-copy rung
// — the master URL is shared with the standard transcode, so the
// requested rung path is the byte layer's signal that the playback decision
// selected audio-only transcode (video copied, only audio transcoded).
func IsAudioCopyArtifact(name string) bool {
	return name == audioCopyRungID || strings.HasPrefix(name, audioCopyRungID+"/")
}

func (h *hlsSession) rendition(rung Rung) ffmpeg.Rendition {
	primedSampleRate := 0
	if h.primed.segments > 0 {
		primedSampleRate = h.primed.sampleRate
	}
	rendition := ffmpeg.Rendition{
		PreferThroughput: h.onDemand,
		Height:           rung.Height,
		VideoCodec:       rung.Codec,
		VideoKbps:        rung.VideoKbps,
		CopyVideo:        rung.CopyVideo,
		AudioCodec:       h.audioProfile.Codec,
		AudioChannels:    h.audioProfile.Channels,
		AudioGainDB:      h.audioProfile.GainDB,
		AudioStreamIndex: h.audioStreamIndex,
		AudioOnly:        rung.AudioOnly,
		KeepPriming:      h.audioSource,
		PrimedSampleRate: primedSampleRate,
		ColorTransfer:    h.sourceVideo.ColorTransfer,
		ColorPrimaries:   h.sourceVideo.ColorPrimaries,
		DoViProfile:      h.sourceVideo.DoViProfile,
		DoViBLCompatID:   h.sourceVideo.DoViBLCompatID,

		SampleAspectRatio:   h.sourceVideo.SampleAspectRatio,
		FieldOrder:          h.sourceVideo.FieldOrder,
		SourceVideoCodec:    h.sourceVideo.Codec,
		SourceVideoBitDepth: h.sourceVideo.BitDepth,
		SourceVideoProfile:  h.sourceVideo.Profile,
	}
	if h.burnSubtitleFile != "" {
		rendition = rendition.WithBurnTextSubtitle(h.burnSubtitleIndex, h.burnSubtitleFile, h.burnFontsDir)
	} else if h.burnSubtitleIndex >= 0 {
		rendition = rendition.WithBurnSubtitle(h.burnSubtitleIndex)
	}
	if h.picture != nil {
		rendition = rendition.WithComposedPicture(*h.picture)
	}
	if h.encodePolicy != nil {
		policy := *h.encodePolicy
		if h.forceSoftware.Load() {
			policy.SoftwareOnly = true
		}
		rendition = rendition.WithEncodePolicy(policy)
	}
	if h.forceSoftware.Load() {
		rendition = rendition.ForceSoftware()
	}
	return rendition.WithAudioAdjust(h.adjust)
}

// Sessions owns the lifecycle of HLS transcode sessions:
// lazily started on first segment request, restarted on far seeks and
// rendition switches, capped server-wide with idle preemption, reaped after
// idleness, all stopped on shutdown.
type Sessions struct {
	transcoder           Transcoder
	dir                  string
	now                  func() time.Time
	rootLock             *os.File
	rootInfo             fs.FileInfo
	preparing            int
	probing              int
	allocations          map[*scratchAllocation]struct{}
	paths                map[string]*scratchPath
	removing             int
	sweeping             bool
	closeOnce            sync.Once
	closeErr             error
	closeSweepErr        error
	readScratch          func(fs.FS, string) ([]fs.DirEntry, error)
	mkdirDir             func(string, fs.FileMode) error
	statSource           func(string) (os.FileInfo, error)
	lstatScratch         func(string) (fs.FileInfo, error)
	join                 func(io.Writer, func(string) (io.ReadCloser, error), []string) error
	segmentMemory        *encderiv.SegmentMemory // SetSegmentMemory
	scratchSpaceProbe    scratchSpaceProbe
	scratchMaxBytes      uint64
	scratchHeadroomBytes uint64
	scratchReservedBytes uint64
	scratchRefusals      uint64
	scratchPreemptions   uint64
	scratchReporter      func(ScratchStats, string)
	scratchObservedBytes uint64
	// scratchInflightBytes sums each path's latest admitted write, which a
	// concurrent capacity probe may not yet see on the filesystem.
	scratchInflightBytes uint64

	// Admission and operations share the session transition lock.
	admissionClock DrainFence
	admission      map[store.LibraryID]*libraryAdmission
	libraryOps     map[*libraryOperation]struct{}
	libraryChanged chan struct{}

	writeSetupPlaylist func(*hlsSession, string, []byte) error
	// beforeSetupCommit lets tests pause after writing the unpublished playlists.
	beforeSetupCommit func()
	// rungReady, when set, replaces ensureRung's artifact readiness check.
	// Tests set it to park that filesystem read.
	rungReady func(*hlsSession, string) bool
	// durationProbes caches on-demand runtime probes by source path and generation.
	durationProbes    map[string]durationProbeEntry
	durationRetained  map[durationKey]*retainedDuration
	durationFlights   map[string]*durationFlight
	matchDurationFile func(context.Context, string, string, string) (bool, error)
	recordDuration    func(context.Context, store.LibraryID, store.MediaID, string, string, int) (bool, error)
	// legacyVerifying counts running full-hash verifications of legacy
	// sha256 fingerprints, bounded by legacyDurationVerifyLimit.
	legacyVerifying   int
	incompleteSources incompleteSourceCache
	sourceOwners      map[sourceOwnerKey]*sourceGenerationOwner
	sourceClaimOrder  uint64
	sourceStore       sourceEndObserver
	// bootNonce tags every session directory this instance mints (see
	// newBootNonce): nextID resets to zero each process lifetime, so without it
	// a fresh instance's first session would mint the exact directory name a
	// prior instance already used.
	bootNonce string

	mu          sync.Mutex
	sessions    map[SessionKey]*hlsSession
	nextID      int
	cap         int
	hlsOnDemand bool
	// processCap and egressBudgetBPS bound every charged session (zero =
	// unbounded); see capacity_limits.go.
	processCap      int
	egressBudgetBPS int64
	// storageReadBudgetBPS bounds source reads; direct holds in-flight
	// direct-play reservations by playback key.
	storageReadBudgetBPS int64
	direct               map[string]*directReservation
	governor             *governor.Governor
	// externalTranscodes counts encodes the server runs outside these
	// sessions that share the transcode cap: live tune sessions (ADR-0244
	// D4). Nil counts none. Called with mu held, so it must not call back.
	externalTranscodes func() int
	// composer resolves the picture of a composed-picture session (see
	// SetPictureComposer); nil refuses such sessions.
	composer GenerationComposer
	// waitWindow, when positive, replaces the latency budgets as the length of
	// one artifact wait window. Tests set it so a slow-encoder scenario runs in
	// milliseconds instead of whole budgets.
	waitWindow time.Duration
	// windowExpired, when set, runs each time a wait window on a segment
	// expires, before the request checks the encoder's progress. Tests set it
	// to write a segment inside the window instead of racing a timer.
	windowExpired func()
	// stallTimeout, when positive, replaces encoderStallTimeout. Tests set it.
	stallTimeout time.Duration
	// resumeHints holds resume positions noted for sessions that do not exist
	// yet; session creation consumes them. Entries expire with the idle timeout.
	resumeHints map[SessionKey]resumeHint
	// stopEncoder, when set, replaces (*ffmpeg.HLSProcess).Stop. Tests set it
	// to a slow Stop.
	stopEncoder func(*ffmpeg.HLSProcess)
	// removeDir, when set, replaces scratch removal. Tests set it
	// to a slow removal.
	removeDir func(string) error
	// revocationPoll, when positive, replaces liveRevocationPoll. Tests set it.
	revocationPoll time.Duration
	// stagedOutput routes VOD launches through per-generation stage
	// directories (CORE-0022 split, hls_stage.go). It is off in production.
	stagedOutput bool
	// uploadUnixOutput, when set, replaces encderiv.UnixOutputSupported as
	// the platform check for staging uploaded runs. Tests set it.
	uploadUnixOutput func() bool
	// uploadLimit, when set, replaces noDemandLimit as a staged uploaded
	// run's publication limit. Tests set it.
	uploadLimit func() int
	// stageSupported, when set, replaces ffmpeg.SupportsHLSPause as the
	// platform check for staged output. Tests set it.
	stageSupported func() bool
	// stagePoll, when positive, replaces defaultStagePoll. Tests set it.
	stagePoll time.Duration
	// stageBeforeCommit, when set, runs before the stage watcher commits each
	// fragment. Tests set it to hold a commit.
	stageBeforeCommit func(n int)
	// stageLimit, when set, replaces noDemandLimit as the limit staged
	// fragments publish under. Tests set it to latch publication.
	stageLimit func() int
	// stageGen numbers staged encoder generations.
	stageGen atomic.Int64
	// charges includes all capacity owners through reap, even detached ones,
	// mapped to their weighted transcode slot cost.
	charges       map[*hlsSession]int
	sharedGroups  map[sharedEncoderKey]*sharedGroup
	roster        PartyRoster
	revocations   map[*hlsSession]*sessionTeardown
	continuations map[*hlsSession]struct{}
	// starting counts ensureRung starts running with mu released.
	starting int
	// detached counts sessionTeardowns handed out under mu that runTeardowns
	// has not finished, including ones that only remove a directory. Close
	// waits for starting and detached to reach zero so no encoder,
	// lease or directory outlives it.
	detached int
	// offLockIdle is closed when all admitted off-lock work finishes.
	offLockIdle chan struct{}
	// closed is set by Close; once set no session is created.
	closed bool

	// keyframes holds audio-copy keyframe timelines under mu.
	keyframes keyframeCache
}

// sessionTeardown is the slow half of removing a session: stopping its FFmpeg
// process (which waits for the exit) and deleting its working directory. A
// caller collects it under s.mu and runs it after releasing the lock, so one
// slow teardown never stalls requests for every other session. Whoever builds
// one under mu adds it to s.detached; runTeardowns takes it back out.
type sessionTeardown struct {
	libraryDrain     bool
	session          *hlsSession
	run              *encoderRun
	preparing        *encoderRun
	liveRun          *encderiv.LiveRun
	preparingLive    *encderiv.LiveRun
	live             *encderiv.LiveSession
	cleanupOnRelease bool
	cutoff           sync.Once
	cutoffDone       chan struct{}
	probeReaps       []<-chan struct{}
	spawnDone        <-chan struct{}
	lateChildReap    <-chan struct{} // Published and read under Sessions.mu.
	stopChild        bool
}

func (s *Sessions) runTeardowns(teardowns []*sessionTeardown) {
	s.signalTeardowns(teardowns)
	s.joinTeardowns(teardowns)
}

func (s *Sessions) joinTeardowns(teardowns []*sessionTeardown) {
	// A detached session must finish independently of other libraries in
	// the batch, even when this caller waits for the whole batch.
	var pending sync.WaitGroup
	for _, t := range teardowns {
		pending.Go(func() { s.joinTeardown(t) })
	}
	pending.Wait()
}

func (s *Sessions) signalTeardowns(teardowns []*sessionTeardown) {
	for _, t := range teardowns {
		t.cutoff.Do(func() {
			if t.session.cancelCutoff != nil {
				t.session.cancelCutoff()
			}
			if t.liveRun != nil {
				t.liveRun.Abort()
			}
			if t.preparingLive != nil {
				t.preparingLive.Abort()
			}
			if t.preparing != nil {
				t.preparing.cancel()
			}
			if t.stopChild && s.stopEncoder == nil {
				t.run.proc.RequestStop()
			}
			close(t.cutoffDone)
		})
	}
}

func (s *Sessions) joinTeardown(t *sessionTeardown) {
	for _, probe := range t.probeReaps {
		<-probe
	}
	if t.run != nil {
		if t.stopChild && s.stopEncoder != nil {
			s.stop(t.run.proc)
		}
		<-t.run.reaped
	}
	p := t.session.scratch
	if t.cleanupOnRelease && p != nil {
		s.mu.Lock()
		if p.users > 0 {
			p.cleanup = t
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
	}
	s.finishTeardown(t)
}

func (s *Sessions) finishTeardown(t *sessionTeardown) {
	t.session.closeWatcher()
	p := t.session.scratch
	if p != nil {
		<-p.drained
	}
	if t.live != nil {
		t.live.Close()
	}
	if p != nil {
		s.mu.Lock()
		s.claimScratchRemovalLocked(p)
		s.mu.Unlock()
		if err := s.removeScratch(p); err != nil {
			slog.Warn("live transcode directory cleanup failed", "error", err)
		}
	}
	s.mu.Lock()
	s.transitionLocked(t.session, t)
	s.mu.Unlock()
}

// wakeCloseLocked wakes Close once admitted off-lock work is complete.
// Callers hold mu.
func (s *Sessions) wakeCloseLocked() {
	if s.libraryChanged != nil {
		close(s.libraryChanged)
		s.libraryChanged = nil
	}
	if s.offLockIdle != nil && s.offLockIdleLocked() {
		close(s.offLockIdle)
		s.offLockIdle = nil
	}
}

// offLockIdleLocked reports whether the manager has joined its owned work. Callers hold mu.
func (s *Sessions) offLockIdleLocked() bool {
	if len(s.libraryOps) != 0 || len(s.keyframes.inflight) != 0 || s.preparing != 0 || s.probing != 0 || s.starting != 0 || s.detached != 0 || s.removing != 0 || s.sweeping {
		return false
	}
	// An allocation is an owner from reservation through setup, even before
	// its instance can appear among the heads Close just detached.
	for _, p := range s.paths {
		if p.state != scratchDebt {
			return false
		}
	}
	return true
}

// stop stops proc and waits for it to exit. Call it without s.mu held.
func (s *Sessions) stop(proc *ffmpeg.HLSProcess) {
	if proc == nil {
		return
	}
	if s.stopEncoder != nil {
		s.stopEncoder(proc)
		return
	}
	proc.Stop()
}

// holdsTranscodeLocked reports whether session occupies a transcode slot: it
// has a live process, or ensureRung is starting one. Callers hold mu.
func (session *hlsSession) holdsTranscodeLocked() bool {
	return session.charged
}

// resumeHint is a resume position noted by playback info.
type resumeHint struct {
	seconds int
	at      time.Time
}

// initRequest is the segment ensureRung is given for an init.mp4 request: any
// encoder already running for the rendition writes the init segment, and with
// none running the session starts one at its resume segment.
const initRequest = -1

// SetGovernor wires transcode-activity reporting (ADR-0013: transcode
// preempts generation). Optional; nil means no reporting.
func (s *Sessions) SetGovernor(g *governor.Governor) {
	s.governor = g
}

// WithHLSOnDemand keeps the adaptive ladder but encodes only the requested
// rendition. Switching to an uncached quality may replace the encoder.
func WithHLSOnDemand(enabled bool) SessionsOption {
	return func(s *Sessions) { s.hlsOnDemand = enabled }
}

// SetTranscodeCap sets the per-server concurrent-transcode cap (ADR-0010 §6
// admission control). Values below 1 are clamped to 1.
func (s *Sessions) SetTranscodeCap(limit int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cap = max(1, limit)
}

// sessionEncodePolicy is the encode policy a session for existing's key
// runs under, and whether that policy lets it encode HEVC: existing's pinned
// snapshot when it has one, else the transcoder's current policy. A
// transcoder without an encode policy pins nothing.
func (s *Sessions) sessionEncodePolicy(existing *hlsSession) (*ffmpeg.EncodePolicy, bool) {
	source, ok := s.transcoder.(encodePolicySource)
	if !ok {
		return nil, s.SupportsTranscodeCodec("hevc")
	}
	var policy ffmpeg.EncodePolicy
	if existing != nil && existing.encodePolicy != nil {
		policy = *existing.encodePolicy
	} else {
		policy = source.EncodePolicy()
	}
	return &policy, source.SupportsTranscodeCodecUnder(policy, "hevc")
}

func (s *Sessions) SupportsTranscodeCodec(codec string) bool {
	supporter, ok := s.transcoder.(transcodeCodecSupporter)
	return ok && supporter.SupportsTranscodeCodec(codec)
}

// beginTranscode acquires one realtime-transcode lease from the governor before
// an FFmpeg process launches, so background generation is preempted the moment
// the session commits to spawning. A nil governor (tests) yields a
// nil lease and no reporting.
func (s *Sessions) beginTranscode() *governor.TranscodeLease {
	if s.governor == nil {
		return nil
	}
	return s.governor.BeginTranscode()
}

// segmentName matches a media segment as FFmpeg and the playlists spell it
// (seg%05d.m4s): five digits, or more past seg99999 without a leading zero.
// Capping the digits keeps the number within int, and rejecting padded aliases
// keeps one file name per segment.
var segmentName = regexp.MustCompile(`^seg(\d{5}|[1-9]\d{5,8})\.m4s$`)

// rungFileName matches the per-rendition artifacts under a rung directory.
var rungFileName = regexp.MustCompile(`^(index\.m3u8|init\.mp4|seg(?:\d{5}|[1-9]\d{5,8})\.m4s)$`)

// initSegmentName is the fMP4 initialization segment every #EXT-X-MAP line
// points at; ffmpeg writes it once per (re)start with identical parameters.
const initSegmentName = "init.mp4"

// masterPlaylistName is the multi-rendition entry point clients fetch first.
const masterPlaylistName = "master.m3u8"

// CanAdmit reports whether a transcode for key could start now at the default
// PriorityNormal rank. It is the unchanged entry point the byte/decision layer
// calls (it has no priority signal); CanAdmitPriority carries an explicit rank.
func (s *Sessions) CanAdmit(key SessionKey) bool {
	return s.CanAdmitPriority(key, PriorityNormal)
}

// CanAdmitSession reports whether a normal-priority transcode for
// (sessionID, mediaID) could start right now. It is the join-time
// capacity probe the Watch-Party accept path consults to tell a joining member
// whether a transcode-needing client will be degraded to the lowest rung under
// current load. Defined on store-typed args so the graph consumer
// needs no playback.SessionKey import. The verdict is advisory and conservative
// (PriorityNormal): a member that later declares foreground may still be
// admitted at full quality by preempting a normal stream — the authoritative
// decision is the playbackInfo + byte path, never this hint.
func (s *Sessions) CanAdmitSession(sessionID store.SessionID, mediaID store.MediaID) bool {
	return s.CanAdmit(SessionKey{SessionID: sessionID, MediaID: mediaID})
}

// CanAdmitPriority reports whether a transcode for key at rank priority could
// start now (ADR-0010 §6: admission control is checked at start, so
// playbackInfo never advertises a transcode the server would refuse). True when
// key already holds a live transcode, a slot is free, or a session could be
// preempted for it — an idle session of any rank, or, for a higher-priority
// newcomer, a strictly-lower-priority session even while it streams.
func (s *Sessions) CanAdmitPriority(key SessionKey, priority Priority) bool {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if session, ok := s.sessions[key]; ok && session.holdsTranscodeLocked() {
		return true
	}
	if s.admittedCount() < s.cap && s.processFreeLocked() {
		return true
	}
	return s.admittedCount() <= s.cap && s.preemptableLocked(key, priority, now) != nil
}

// SetExternalTranscodes counts encodes outside these sessions against the
// transcode cap (ADR-0244 D4: live tune sessions). count runs under the
// sessions lock and must not call back into Sessions.
func (s *Sessions) SetExternalTranscodes(count func() int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.externalTranscodes = count
}

// TranscodeLoad reports the weighted transcode slots these sessions hold,
// excluding external encodes, and the cap they share with them.
func (s *Sessions) TranscodeLoad() (used, limit int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.liveCount(), s.cap
}

// admittedCount is liveCount plus the external encodes that share the cap.
// Callers hold mu.
func (s *Sessions) admittedCount() int {
	if s.externalTranscodes == nil {
		return s.liveCount()
	}
	return s.liveCount() + s.externalTranscodes()
}

// liveCount returns the total weighted transcode slot cost across sessions
// holding a live FFmpeg process, plus removed sessions whose encoder has not
// stopped yet. Callers hold mu.
func (s *Sessions) liveCount() int {
	total := 0
	for _, cost := range s.charges {
		total += cost
	}
	return total
}

// preemptableLocked picks the session a newcomer at rank priority may evict to
// claim a slot, or nil when none may be. Two kinds of session are
// eligible; the most-idle eligible one is chosen so an actively-streaming peer
// is sacrificed last:
//
//   - any other session idle longer than preemptIdleAfter, regardless of rank —
//     a paused client resumes transparently at position, so reaping it never
//     fails a stream (the established idle rule); and
//   - for a strictly-higher-priority newcomer only, an actively-streaming
//     session of strictly-lower priority — the privileged start wins the slot
//     and the lower-priority stream is the one that drops/queues.
//
// An active session of equal-or-higher rank is never a victim, so oversubscrip-
// tion never fails an equal-or-better stream mid-play. Callers hold mu.
func (s *Sessions) preemptableLocked(key SessionKey, priority Priority, now time.Time) *hlsSession {
	cutoff := now.Add(-preemptIdleAfter)
	var victim *hlsSession
	var oldest time.Time
	for other, session := range s.sessions {
		if other == key || session.proc == nil || !session.charged {
			continue
		}
		if session.start != nil {
			// Its encoder start runs with mu released and may still be stopping
			// the process it replaces, which a teardown could not wait for, so
			// the newcomer would launch while that process still held the slot.
			continue
		}
		isSpec := session.priority == PrioritySpeculative
		if priority == PrioritySpeculative && !isSpec {
			continue // speculative pre-warm never evicts a real viewer session
		}
		idle := session.lastAccess.Before(cutoff)
		outranked := session.priority < priority
		// Any speculative session is immediately preemptable by PriorityNormal or
		// PriorityForeground without waiting for preemptIdleAfter.
		if !idle && !outranked && (!isSpec || priority <= PrioritySpeculative) {
			continue // active and of equal-or-higher rank: protected
		}
		victimSpec := victim != nil && victim.priority == PrioritySpeculative
		if victim == nil || (isSpec && !victimSpec) || (isSpec == victimSpec && session.lastAccess.Before(oldest)) {
			oldest = session.lastAccess
			victim = session
		}
	}
	return victim
}

// TerminateSession aborts every in-flight transcode owned by one auth Session
// and returns how many it stopped (ADR-0012 §7: a revoked device's in-flight
// transcodes die, not just its future requests).
func (s *Sessions) TerminateSession(sessionID store.SessionID) int {
	return s.terminate(func(key SessionKey) bool { return key.SessionID == sessionID })
}

// TerminateDevice aborts every in-flight transcode owned by deviceID,
// including encoders started under sessions that were later replaced by renewal.
func (s *Sessions) TerminateDevice(deviceID store.DeviceID) int {
	if deviceID == "" {
		return 0
	}
	stopped, wait := s.RevokeDeviceTranscodes(deviceID, nil)
	wait()
	return stopped
}

// RevokeDeviceTranscodes cuts off every transcode matching the device or a
// resolved auth session, and returns the count and a wait for teardown.
func (s *Sessions) RevokeDeviceTranscodes(deviceID store.DeviceID, sessionIDs []store.SessionID) (int, func()) {
	matches := func(device store.DeviceID, session store.SessionID) bool {
		return (deviceID != "" && device == deviceID) || slices.Contains(sessionIDs, session)
	}
	stopped, signal, wait := s.detachBy(
		func(a *scratchAllocation) bool { return matches(a.device, a.key.SessionID) },
		func(h *hlsSession) bool { return matches(h.device, h.key.SessionID) },
		true,
	)
	signal()
	return stopped, wait
}

// TerminatePlayback aborts the in-flight transcodes one auth Session holds for
// one Media and returns how many it stopped (CORE-2345). A player that closes
// calls endPlayback, and without this its FFmpeg process kept running until
// idle reap. It stops every profile-capability variant of that (SessionID,
// MediaID) pair through the same detachment and teardown path as
// TerminateSession, and leaves the Session's other Media alone. Ending a
// playback with no live transcode (direct play) is a zero-stop no-op.
func (s *Sessions) TerminatePlayback(sessionID store.SessionID, mediaID store.MediaID) int {
	stopped, wait := s.DetachPlayback(sessionID, mediaID)
	wait()
	return stopped
}

// DetachPlayback is TerminatePlayback split at its blocking point: it detaches
// the matching transcodes, so no later request reaches them, and returns how
// many it stopped with a wait that signals and joins their teardown. A caller
// holding a lock that other requests need detaches under it and waits after
// releasing it (CORE-2923).
func (s *Sessions) DetachPlayback(sessionID store.SessionID, mediaID store.MediaID) (int, func()) {
	return s.detach(func(key SessionKey) bool { return key.SessionID == sessionID && key.MediaID == mediaID })
}

func (s *Sessions) terminate(matches func(SessionKey) bool) int {
	stopped, wait := s.detach(matches)
	wait()
	return stopped
}

func (s *Sessions) detach(matches func(SessionKey) bool) (int, func()) {
	stopped, signal, wait := s.detachBy(
		func(a *scratchAllocation) bool { return matches(a.key) },
		func(h *hlsSession) bool { return matches(h.key) },
		false,
	)
	return stopped, func() {
		signal()
		wait()
	}
}

func (s *Sessions) detachBy(matchAlloc func(*scratchAllocation) bool, matchSession func(*hlsSession) bool, revokeDevice bool) (int, func(), func()) {
	s.mu.Lock()
	revoked := 0
	for allocation := range s.allocations {
		if matchAlloc(allocation) {
			allocation.revoked = true
			if allocation.cancel != nil {
				allocation.cancel()
			}
		}
	}
	var joins []<-chan struct{}
	var pendingRevocations []*sessionTeardown
	for h, t := range s.revocations {
		if !matchSession(h) {
			continue
		}
		if revokeDevice {
			pendingRevocations = append(pendingRevocations, t)
		}
		joins = append(joins, t.cutoffDone)
		joins = append(joins, t.probeReaps...)
		if t.run != nil {
			joins = append(joins, t.run.reaped)
		}
		if t.lateChildReap != nil {
			joins = append(joins, t.lateChildReap)
		}
	}
	var teardowns []*sessionTeardown
	for _, session := range s.sessions {
		if matchSession(session) && session.state < sessionRevoking {
			if session.admitted || session.state == sessionRunning {
				revoked++
			}
			s.detachFromSharedGroupLocked(session)
			teardowns = append(teardowns, s.transitionLocked(session, detachSession{cleanupOnRelease: true}).teardown)
		}
	}
	for session := range s.continuations {
		if matchSession(session) {
			if session.admitted {
				revoked++
			}
			s.detachFromSharedGroupLocked(session)
			teardowns = append(teardowns, s.transitionLocked(session, detachSession{cleanupOnRelease: true}).teardown)
		}
	}
	s.mu.Unlock()
	cutoffs := teardowns
	if revokeDevice {
		// Device revocation cuts off matches whose cleanup another caller
		// already owns. A permitted start can still hand off a late child,
		// so join the handoff too: it stops and reaps that child before done.
		cutoffs = append(pendingRevocations, teardowns...)
		for _, t := range cutoffs {
			if t.spawnDone != nil {
				joins = append(joins, t.spawnDone)
			}
		}
	}
	return revoked, func() { s.signalTeardowns(cutoffs) }, func() {
		s.joinTeardowns(teardowns)
		for _, done := range joins {
			<-done
		}
	}
}

// newBootNonce mints an 8-byte crypto-random hex tag, ignoring the
// (practically unreachable, per crypto/rand's contract) read error the same
// way this package's other ephemeral-id generators do: it is not a durable
// key, only a per-process disambiguator, so a crypto-random hex string is
// sufficient and collision-free in practice.
func newBootNonce() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// LiveArtifactShaped selects and holds one live artifact. Its caller releases
// it after closing any reader opened from it.
func (s *Sessions) LiveArtifactShaped(ctx context.Context, key SessionKey, src string, durationSeconds, videoWidth, videoHeight int, audioCopy, degraded bool, caps ladderCaps, sourceVideo VideoSignal, burnSubtitleIndex int, audioProfile ffmpeg.AudioProfile, audioStreamIndex *int, shape StreamShape, priority Priority, name string) (*LiveArtifact, error) {
	binding, err := s.BindLive(key)
	if err != nil {
		return nil, err
	}
	defer binding.Release()
	library := shape.LibraryID
	if shape.Encrypted != nil {
		library = store.LibraryID(shape.Encrypted.LibraryID)
	}
	if err := binding.Attach(library, "", nil); err != nil {
		return nil, err
	}
	return binding.ArtifactShaped(ctx, src, durationSeconds, videoWidth, videoHeight, audioCopy, degraded, caps, sourceVideo, burnSubtitleIndex, audioProfile, audioStreamIndex, shape, priority, name)
}

// ArtifactShaped resolves an artifact using this exact verified binding.
func (b *LiveBinding) ArtifactShaped(ctx context.Context, src string, durationSeconds, videoWidth, videoHeight int, audioCopy, degraded bool, caps ladderCaps, sourceVideo VideoSignal, burnSubtitleIndex int, audioProfile ffmpeg.AudioProfile, audioStreamIndex *int, shape StreamShape, priority Priority, name string) (*LiveArtifact, error) {
	s := b.manager
	session, scratch, err := b.prepare(ctx, src, durationSeconds, videoWidth, videoHeight, audioCopy, degraded, caps, sourceVideo, burnSubtitleIndex, audioProfile, audioStreamIndex, shape, priority)
	if err != nil {
		return nil, err
	}
	rung, file, _ := strings.Cut(name, "/")
	artifact := &LiveArtifact{
		manager: s, session: session, scratch: scratch, ctx: ctx, name: name,
		trackRun: file != "" && (file != "index.m3u8" || session.durationSeconds == 0),
	}
	if artifact.trackRun {
		artifact.budget = s.transcodeLatencyBudget(session, filepath.Join(session.dir, name))
		artifact.deadline = time.Now().Add(artifact.budget)
		if file != "index.m3u8" {
			artifact.delivery = rung
		}
	}
	resolved, err := artifact.resolve(false)
	if err != nil {
		artifact.Release()
		return nil, err
	}
	artifact.path, artifact.version = resolved.path, resolved.version
	return artifact, nil
}

func (b *LiveBinding) prepare(ctx context.Context, src string, durationSeconds, videoWidth, videoHeight int, audioCopy, degraded bool, caps ladderCaps, sourceVideo VideoSignal, burnSubtitleIndex int, audioProfile ffmpeg.AudioProfile, audioStreamIndex *int, shape StreamShape, priority Priority) (prepared *hlsSession, preparedScratch *scratchPath, result error) {
	s := b.manager
	release, err := b.HoldSource(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer release()
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if priority >= PriorityNormal {
		now := s.now()
		s.mu.Lock()
		if b.session != nil && b.session.state < sessionRevoking {
			if b.session.priority < priority {
				b.session.priority = priority
			}
			b.session.lastAccess = now
		}
		s.mu.Unlock()
	}
	if shape.Encrypted != nil && shape.Encrypted.Fingerprint == "" {
		return nil, nil, ErrEncryptedLiveUnavailable
	}
	source := s.claimSource(src, shape.Encrypted)
	defer s.releaseSource(source)
	inputs := setupInputs{
		videoWidth: videoWidth, videoHeight: videoHeight,
		duration: durationSeconds, burnSubtitle: burnSubtitleIndex,
		audioCopy: audioCopy, degraded: degraded, composed: shape.ComposedPicture, audioOnly: shape.AudioOnly,
		caps: caps, video: sourceVideo, audio: audioProfile, stream: audioStreamIndex, adjust: shape.Adjust,
	}
	claim, err := b.claimSetup(ctx, source, inputs)
	if err != nil {
		return nil, nil, err
	}
	owner := b.session
	defer func() { b.finishSetup(owner, claim, result) }()
	workCtx, cancel := b.Context(context.WithoutCancel(ctx))
	defer cancel()
	defer func() {
		if err := b.Check(); err != nil {
			if preparedScratch != nil {
				s.releaseScratch(preparedScratch)
				prepared = nil
				preparedScratch = nil
			}
			result = err
		}
	}()
	if shape.Encrypted != nil && shape.ComposedPicture {
		return nil, nil, ErrEncryptedLiveUnavailable
	}
	if b.duration != nil && !source.matches(b.duration.source) {
		return nil, nil, errSetupUnavailable
	}
	if shape.Encrypted == nil && (source.generation == "" || !source.info.Mode().IsRegular()) {
		return nil, nil, errSetupUnavailable
	}
	picture, err := s.livePicture(workCtx, b.session, source, shape)
	if err != nil {
		return nil, nil, err
	}
	if err := b.publishSetupPicture(claim, picture); err != nil {
		return nil, nil, err
	}
	if shape.AudioOnly {
		audioCopy = false
	}
	for {
		s.mu.Lock()
		if b.duration != nil && b.duration.seconds > 0 {
			durationSeconds = b.duration.seconds
		} else if owner.state == sessionRunning && durationSeconds <= 0 && source.matches(owner.sourceCapture()) {
			durationSeconds = owner.sourceDurationSeconds
		}
		s.mu.Unlock()
		var timeline *keyframeTimeline
		if audioCopy && durationSeconds > 0 && picture == nil && shape.Adjust.IsZero() && shape.Encrypted == nil {
			timeline, err = s.boundVideoTimeline(workCtx, b, source)
			if err != nil {
				return nil, nil, err
			}
		}
		if !source.matches(captureSource(src, shape.Encrypted, s.statSource)) {
			return nil, nil, errSetupUnavailable
		}
		audioOnlyPeak := audioOnlyBandwidth(audioProfile, shape.AudioSource, !shape.Adjust.IsZero())
		prepared, preparedScratch, err = s.session(ctx, b, source, durationSeconds, timeline, videoWidth, videoHeight, audioCopy, degraded, caps, sourceVideo, burnSubtitleIndex, shape.BurnSubtitleText, audioProfile, audioStreamIndex, claim.picture, shape.Adjust, shape.AudioOnly, shape.AudioSource, audioOnlyPeak, shape.Encrypted, b.library, priority)
		if !errors.Is(err, errDurationChanged) {
			return prepared, preparedScratch, err
		}
	}
}

func (s *Sessions) sessionMediaDir(h *hlsSession) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return h.mediaDir()
}

func (s *Sessions) resolveArtifactPath(ctx context.Context, key SessionKey, session *hlsSession, name string, budget time.Duration) (artifactObservation, error) {
	var err error
	if name == masterPlaylistName {
		return artifactObservation{path: filepath.Join(s.sessionMediaDir(session), masterPlaylistName)}, nil
	}
	rungID, file, ok := strings.Cut(name, "/")
	if !ok || !rungFileName.MatchString(file) {
		return artifactObservation{}, ErrUnknownStreamFile
	}
	rung, ok := session.rung(rungID)
	if !ok {
		return artifactObservation{}, ErrUnknownStreamFile
	}
	segment := 0
	if match := segmentName.FindStringSubmatch(file); match != nil {
		segment, _ = strconv.Atoi(match[1])
	} else if file == initSegmentName {
		segment = initRequest
	}
	s.mu.Lock()
	leader := s.attachSharedGroupLocked(session, rung, segment)
	mediaDir := session.mediaDir()
	s.mu.Unlock()
	path := filepath.Join(mediaDir, rungID, file)

	var run *encoderRun
	switch file {
	case "index.m3u8":
		if session.durationSeconds > 0 {
			return artifactObservation{path: path}, nil // synthesized at session creation
		}
		// Linear mode: ffmpeg owns the variant playlist, so it must run.
		if leader != nil && leader != session {
			s.mu.Lock()
			run = leader.run
			s.mu.Unlock()
		} else if run, err = s.ensureRung(ctx, key, session, rung, 0, path, false); err != nil {
			return artifactObservation{}, err
		}
	case initSegmentName:
		if leader != nil && leader != session {
			s.mu.Lock()
			run = leader.run
			s.mu.Unlock()
		} else if run, err = s.ensureRung(ctx, key, session, rung, segment, path, false); err != nil {
			return artifactObservation{}, err
		}
	default:
		if session.durationSeconds > 0 && segment >= session.playlistSegmentCount(rung) {
			return artifactObservation{}, ErrUnknownStreamFile
		}
		return s.playlistSegment(ctx, key, session, rung, segment, budget)
	}
	return s.waitWhileEncoderProgresses(ctx, key, session, rung, segment, false, path, run, budget, nil)
}

// playlistSegment resolves the media segment rung's playlist lists at index
// segment. On the uniform grid that is the encoder's own file. On a keyframe
// timeline a segment that merges several GOPs (CORE-1843) is joined from their
// files once and kept beside them; when a truncated source ends inside it, the
// segment carries the media before the end.
func (s *Sessions) playlistSegment(ctx context.Context, key SessionKey, session *hlsSession, rung Rung, segment int, budget time.Duration) (artifactObservation, error) {
	first, end := session.encoderSegments(rung, segment)
	// One identity for the whole request, carrying the full range of a merged
	// keyframe segment.
	demand := newSegmentDemand(first, end-1)
	defer demand.release()
	if end-first == 1 {
		artifact, err := s.encoderSegment(ctx, key, session, rung, first, budget, demand)
		if err == nil {
			s.evictBehind(session, rung, segment)
		}
		return artifact, err
	}
	joined := filepath.Join(session.dir, rung.ID, fmt.Sprintf("joined%05d.m4s", segment))
	if artifact, ready := s.readyArtifact(session, joined); ready {
		return artifact, nil
	}
	parts := make([]string, 0, end-first)
	var firstArtifact artifactObservation
	for part := first; part < end; part++ {
		artifact, err := s.encoderSegment(ctx, key, session, rung, part, budget, demand)
		if errors.Is(err, ErrSourceEnded) && len(parts) > 0 {
			break
		}
		if err != nil {
			return artifactObservation{}, err
		}
		if len(parts) == 0 {
			firstArtifact = artifact
		} else if artifact.version != firstArtifact.version {
			return artifactObservation{}, ErrArtifactChanged
		}
		parts = append(parts, artifact.path)
	}
	if len(parts) == 1 {
		s.evictBehind(session, rung, segment)
		return firstArtifact, nil
	}
	if err := s.joinArtifact(ctx, session, joined, parts, firstArtifact.version); err != nil {
		return artifactObservation{}, err
	}
	s.evictBehind(session, rung, segment)
	firstArtifact.path = joined
	return firstArtifact, nil
}

// encoderSegment waits for encoder segment file segment of rung, starting or
// moving the encoder when the running one will not reach it.
func (s *Sessions) encoderSegment(ctx context.Context, key SessionKey, session *hlsSession, rung Rung, segment int, budget time.Duration, demand *segmentDemand) (artifactObservation, error) {
	if s.beyondSourceEnd(session, rung, segment) {
		return artifactObservation{}, ErrSourceEnded
	}
	s.mu.Lock()
	leader := s.attachSharedGroupLocked(session, rung, segment)
	path := filepath.Join(session.mediaDir(), rung.ID, fmt.Sprintf("seg%05d.m4s", segment))
	var run *encoderRun
	if leader != nil && leader != session {
		run = leader.run
	}
	s.mu.Unlock()
	if leader == nil || leader == session {
		var err error
		run, err = s.ensureRung(ctx, key, session, rung, segment, path, false)
		if err != nil {
			return artifactObservation{}, err
		}
	}
	s.noteDemand(demand, session, rung, run)
	artifact, err := s.waitWhileEncoderProgresses(ctx, key, session, rung, segment, true, path, run, budget, demand)
	if err != nil {
		return artifactObservation{}, err
	}
	if artifact.run != nil && artifact.run.stage != nil {
		// A staged run publishes only fragments with media; its source end
		// is finalizeStaged's to record.
		return artifact, nil
	}
	observeCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	_, observed, err := s.observeIncompleteSource(observeCtx, key, session, artifact, false, func() (time.Duration, bool) {
		empty, _ := session.inspectSegmentIn(s.sessionMediaDir(session), path)
		return session.segmentStart(rung, segment), empty
	})
	if err != nil {
		return artifactObservation{}, err
	}
	if observed {
		if err := s.noteSourceEnd(key, session, artifact, rung, segment, ""); err != nil {
			return artifactObservation{}, err
		}
		return artifactObservation{}, ErrSourceEnded
	}
	return artifact, nil
}

// startErrorForWaiter reports whether a completed encoderStart's error should
// be delivered to a waiter for (rung, segment). Another request's context
// cancellation or a source-end bound past this segment does not fail this
// waiter.
func (s *Sessions) startErrorForWaiter(session *hlsSession, rung Rung, segment int, start *encoderStart) error {
	if start == nil || start.err == nil {
		return nil
	}
	if errors.Is(start.err, context.Canceled) || errors.Is(start.err, context.DeadlineExceeded) {
		return nil
	}
	if errors.Is(start.err, ErrSourceEnded) && segment >= 0 && !s.beyondSourceEnd(session, rung, segment) {
		return nil
	}
	return start.err
}

// waitForEncoder waits for path while watching the session and the encoder run
// that should produce it. Waiters are session-owned: each wait watches path
// plus session.changed (which rotates on publish, start, generation change,
// exit, tail, and teardown). A replacement launch failure is passed through
// session.start / session.lastStart; an encoder that crashes under the wait is
// restarted at the requested segment inside this request (at most
// maxRequestEncoderRestarts times, and within the session's crash-restart
// budget); an encoder that hit end of input fails the request at once instead
// of letting it wait out its budget; an encoder the server stopped (switch,
// seek, teardown) hands the request to whatever the session runs next (see
// followRung). It returns the run it was watching when returning so
// waitWhileEncoderProgresses follows the current run across replacements.
func (s *Sessions) waitForEncoder(ctx context.Context, key SessionKey, session *hlsSession, rung Rung, segment int, isSegment bool, path string, run *encoderRun, demand *segmentDemand) (artifactObservation, *encoderRun, error) {
	restarts := 0
	writes := true // run is expected to write path
	var seenStart *encoderStart
	for {
		if artifact, ready := s.readyArtifact(session, path); ready {
			return artifact, run, nil
		}
		s.mu.Lock()
		if session.state != sessionRunning {
			s.mu.Unlock()
			return artifactObservation{}, run, ErrSessionEvicted
		}
		if pending := session.start; pending != nil {
			s.mu.Unlock()
			if err := waitEncoderOwner(ctx, session, pending.done); err != nil {
				return artifactObservation{}, run, err
			}
			seenStart = pending
			if err := s.startErrorForWaiter(session, rung, segment, pending); err != nil {
				return artifactObservation{}, run, err
			}
			var err error
			if run, writes, err = s.followRung(ctx, key, session, rung, segment, path, &seenStart); err != nil {
				return artifactObservation{}, run, err
			}
			if writes {
				s.noteDemand(demand, session, rung, run)
			} else {
				demand.attach(nil)
			}
			continue
		}
		if failed := session.lastStart; failed != nil && failed != seenStart && session.proc == nil {
			seenStart = failed
			s.mu.Unlock()
			if err := s.startErrorForWaiter(session, rung, segment, failed); err != nil {
				return artifactObservation{}, run, err
			}
			var err error
			if run, writes, err = s.followRung(ctx, key, session, rung, segment, path, &seenStart); err != nil {
				return artifactObservation{}, run, err
			}
			if writes {
				s.noteDemand(demand, session, rung, run)
			} else {
				demand.attach(nil)
			}
			continue
		}
		if run != nil && run.hasExited() {
			stale := session.run != run || session.writing != nil && session.writing != run
			s.mu.Unlock()
			if !writes || run.outcome == exitStopped {
				// A run that was never going to write path, or that the server
				// stopped, says nothing about path: follow the session's next run.
				var err error
				if run, writes, err = s.followRung(ctx, key, session, rung, segment, path, &seenStart); err != nil {
					return artifactObservation{}, run, err
				}
				if writes {
					s.noteDemand(demand, session, rung, run)
				} else {
					// A run that will not write path serves nobody's request.
					demand.attach(nil)
				}
				continue
			}
			if stale {
				return artifactObservation{}, run, ErrArtifactChanged
			}
			switch run.outcome {
			case exitEndOfInput:
				if isSegment && s.beyondSourceEnd(session, rung, segment) {
					return artifactObservation{}, run, ErrSourceEnded
				}
				return artifactObservation{}, run, errEncoderEnded
			default:
				if restarts >= maxRequestEncoderRestarts {
					return artifactObservation{}, run, errEncoderFailing
				}
				restarts++
				var err error
				if run, err = s.ensureRung(ctx, key, session, rung, segment, path, false); err != nil {
					return artifactObservation{}, run, err
				}
				writes = true
				s.noteDemand(demand, session, rung, run)
				slog.Warn("restarted live transcode at the requested segment",
					"media", key.MediaID, "rung", rung.ID, "segment", segment, "attempt", restarts)
				continue
			}
		}
		if session.proc != nil && session.run != nil && session.run != run && (run == nil || !writes) {
			run = session.run
			writes = session.emitsRungLocked(rung.ID) && session.baseSegment <= max(segment, 0)
			s.mu.Unlock()
			if writes {
				s.noteDemand(demand, session, rung, run)
			} else {
				demand.attach(nil)
			}
			continue
		}
		changed := session.changedChanLocked()
		s.mu.Unlock()

		if run != nil {
			run.waiting.Add(1)
			if err := s.resumeEncoder(run); err != nil {
				run.waiting.Add(-1)
				return artifactObservation{}, run, err
			}
		}
		var artifact artifactObservation
		readyFn := func(path string) bool {
			var ready bool
			artifact, ready = s.readyArtifact(session, path)
			return ready
		}
		var err error
		if session.live != nil {
			err = waitForLiveSession(ctx, session.live, path, run.exitedChan(), changed, session.scratch.cutoff, readyFn)
		} else {
			var commits func() <-chan struct{}
			if session.segMem != nil {
				commits = session.segMem.WaitChan
			}
			err = s.watcherForSession(session).wait(ctx, path, run.exitedChan(), changed, session.scratch.cutoff, readyFn, commits)
		}
		if run != nil {
			run.waiting.Add(-1)
		}
		if errors.Is(err, errSessionChanged) || errors.Is(err, errEncoderExited) {
			continue
		}
		return artifact, run, err
	}
}

// errFollowLive tells followRung that an encoder went live before it could
// start one.
var errFollowLive = errors.New("playback: encoder went live while following")

// followRung picks the run a request waits on once the run it watched stopped
// (CORE-1256). A live run of rung that started at or before segment writes
// path, so the request follows it; init.mp4 counts as segment 0, since a run
// that started later can end before writing it. A live run that will not
// write path (it encodes another rung, or a seek started it past segment) is
// only watched: a request never stops an encoder another request started, so a stale request
// cannot take the encoder from a newer seek and two requests cannot trade it
// back and forth. Once no encoder is live, the request starts one at segment
// instead of waiting out its budget for a file nobody will write. writes
// reports whether the returned run is expected to write path; a nil run with
// writes set means path is already ready.
func (s *Sessions) followRung(ctx context.Context, key SessionKey, session *hlsSession, rung Rung, segment int, path string, seenStart **encoderStart) (run *encoderRun, writes bool, err error) {
	for {
		if s.rungArtifactReady(session, path) {
			return nil, true, nil
		}
		s.mu.Lock()
		if session.state != sessionRunning {
			s.mu.Unlock()
			return nil, false, ErrSessionEvicted
		}
		if pending := session.start; pending != nil {
			s.mu.Unlock()
			if err := waitEncoderOwner(ctx, session, pending.done); err != nil {
				return nil, false, err
			}
			if seenStart != nil {
				*seenStart = pending
			}
			if err := s.startErrorForWaiter(session, rung, segment, pending); err != nil {
				return nil, false, err
			}
			continue
		}
		if failed := session.lastStart; failed != nil && (seenStart == nil || failed != *seenStart) && session.proc == nil {
			if seenStart != nil {
				*seenStart = failed
			}
			s.mu.Unlock()
			if err := s.startErrorForWaiter(session, rung, segment, failed); err != nil {
				return nil, false, err
			}
			continue
		}
		if tail := session.tailCoversLocked(rung.ID, segment); tail != nil {
			s.mu.Unlock()
			return tail, true, nil
		}
		if session.proc != nil {
			run = session.run
			writes = session.emitsRungLocked(rung.ID) && session.baseSegment <= max(segment, 0)
			s.mu.Unlock()
			return run, writes, nil
		}
		s.mu.Unlock()
		// ensureRung starts an encoder only if none is live once it holds the
		// lock; one another request started in the gap is followed instead.
		run, err = s.ensureRung(ctx, key, session, rung, segment, path, true)
		if errors.Is(err, errFollowLive) {
			continue
		}
		return run, err == nil, err
	}
}

// waitWhileEncoderProgresses runs waitForEncoder in budget-long windows. When
// a window expires on a segment and the session is healthy but behind the
// playhead, the request keeps waiting for the bytes instead of failing into a
// retryable 503 (CORE-0044). Healthy means the session's current encoder for
// rung is the run the waiter is following, that run started at or before the
// requested segment, and it wrote a segment during the window. Anything else,
// such as a stalled run or a run started past the segment, fails as before.
// A run writes its segments in order from its base, and the request is at most
// seekLookaheadSegments past the frontier, or as far as the run's measured
// pace covers within PostSeekTranscodeLatencyBudget, when the wait starts, so
// the number of extra windows is bounded.
func (s *Sessions) waitWhileEncoderProgresses(ctx context.Context, key SessionKey, session *hlsSession, rung Rung, segment int, isSegment bool, path string, run *encoderRun, budget time.Duration, demand *segmentDemand) (artifactObservation, error) {
	for {
		windowStart := time.Now()
		waitCtx, cancel := context.WithTimeout(ctx, budget)
		artifact, next, err := s.waitForEncoder(waitCtx, key, session, rung, segment, isSegment, path, run, demand)
		cancel()
		if err == nil || !isSegment || ctx.Err() != nil || !errors.Is(err, context.DeadlineExceeded) {
			return artifact, err
		}
		if s.windowExpired != nil {
			s.windowExpired()
		}
		after, base, stillTracked := s.rungEncoder(session, rung)
		if !stillTracked || next == nil || after != next || base > segment ||
			!session.segmentWrittenSinceIn(s.sessionMediaDir(session), rung.ID, base, windowStart) {
			return artifactObservation{}, err
		}
		run = next
	}
}

// rungEncoder returns the session's running encoder for rung and the segment it
// started at. tracked is false when the session is gone or is not encoding rung.
func (s *Sessions) rungEncoder(session *hlsSession, rung Rung) (run *encoderRun, base int, tracked bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if session.state != sessionRunning || session.proc == nil || !session.emitsRungLocked(rung.ID) {
		return nil, 0, false
	}
	return session.run, session.baseSegment, true
}

// segmentWrittenSince reports whether rungDir holds a segment at or past base
// modified at or after since. Segments cached by earlier runs keep their older
// times, so only this run's writes count.
func (h *hlsSession) segmentWrittenSince(rung string, base int, since time.Time) bool {
	return h.segmentWrittenSinceIn(h.mediaDir(), rung, base, since)
}

func (h *hlsSession) segmentWrittenSinceIn(root, rung string, base int, since time.Time) bool {
	entries, err := h.readRungIn(root, rung)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		match := segmentName.FindStringSubmatch(entry.Name())
		if match == nil {
			continue
		}
		if segment, _ := strconv.Atoi(match[1]); segment < base {
			continue
		}
		f, info, err := h.openArtifactIn(root, filepath.Join(root, rung, entry.Name()))
		if err != nil {
			continue
		}
		_ = f.Close()
		if !info.ModTime().Before(since) {
			return true
		}
	}
	return false
}

// beyondSourceEnd reports whether segment starts past the session's known
// source end.
func (s *Sessions) beyondSourceEnd(session *hlsSession, rung Rung, segment int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return session.beyondSourceEndLocked(rung, segment)
}

// noteSourceEnd records that the source has no media from rung's segment on
// and logs it once per new (lower) bound.
func (s *Sessions) noteSourceEnd(key SessionKey, session *hlsSession, artifact artifactObservation, rung Rung, segment int, stderr string) error {
	s.mu.Lock()
	if session.state != sessionRunning {
		s.mu.Unlock()
		return ErrSessionEvicted
	}
	if session.run != artifact.run || session.artifactVersion != artifact.version {
		s.mu.Unlock()
		return ErrArtifactChanged
	}
	if !session.currentSourceLocked() {
		s.mu.Unlock()
		return errSetupUnavailable
	}
	result := s.transitionLocked(session, recordSourceEnd{rung: rung, segment: segment})
	s.mu.Unlock()
	if result.lowered {
		logSourceEnd(key, session, rung, segment, stderr)
	}
	return nil
}

func logSourceEnd(key SessionKey, session *hlsSession, rung Rung, segment int, stderr string) {
	slog.Warn("media source ends before its probed duration; refusing segments past the end",
		"media", key.MediaID,
		"session_dir", filepath.Base(session.dir),
		"rung", rung.ID,
		"source_end_seconds", session.segmentStart(rung, segment).Seconds(),
		"source_end_segment", segment,
		"probed_duration_seconds", session.durationSeconds,
		"stderr", stderr)
}

// transcodeLatencyBudget classifies a missing artifact before ensureRung
// starts or replaces FFmpeg. Cached artifacts are returned before waiting, so
// only first-start and post-start encode paths consume these numeric SLOs.
func (s *Sessions) transcodeLatencyBudget(session *hlsSession, path string) time.Duration {
	if session.artifactReady(path) {
		return fileWaitTimeout
	}
	if s.waitWindow > 0 {
		return s.waitWindow
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if session.started {
		return PostSeekTranscodeLatencyBudget
	}
	return TranscodeStartLatencyBudget
}

// session returns the (created-on-demand) session state for key. Creation
// writes the master playlist and the synthesized per-rung VOD playlists; no
// FFmpeg process starts until a rung artifact is requested, so admission
// control runs at real encode start. audioCopy seeds the single audio-copy
// rung in place of the resolution ladder, so the master and
// served rendition copy the source video and transcode only the audio. A
// non-zero adjust stretches durationSeconds (a source duration) onto the
// adjusted output timeline and, without a picture, offers the single
// audio-only rung. audioOnly (an audio-class Media) offers that rung too.
func (s *Sessions) session(ctx context.Context, binding *LiveBinding, source sourceCapture, durationSeconds int, timeline *keyframeTimeline, videoWidth, videoHeight int, audioCopy, degraded bool, caps ladderCaps, sourceVideo VideoSignal, burnSubtitleIndex int, burnText bool, audioProfile ffmpeg.AudioProfile, audioStreamIndex *int, picture *ComposedPicture, adjust ffmpeg.AudioAdjust, audioOnly bool, audioSourceStream store.MediaFileStream, audioOnlyPeak int, secure *EncryptedSource, library store.LibraryID, priority Priority) (*hlsSession, *scratchPath, error) {
	key, src := binding.session.key, source.path
	sourceInfo, sourceGeneration := source.info, source.generation
	var discard, predecessor *sessionTeardown
	var specTeardowns []*sessionTeardown
	s.mu.Lock()
	defer func() {
		s.mu.Unlock()
		if discard != nil {
			s.runTeardowns([]*sessionTeardown{discard})
		}
		if predecessor != nil {
			s.signalTeardowns([]*sessionTeardown{predecessor})
			go s.joinTeardown(predecessor)
		}
		if len(specTeardowns) > 0 {
			s.signalTeardowns(specTeardowns)
			go s.joinTeardowns(specTeardowns)
		}
	}()
	if !binding.validLocked() {
		return nil, nil, ErrSessionEvicted
	}
	// One encode policy decides both the ladder and the encoder (CORE-2452):
	// an existing session's pinned snapshot, which a reshaped replacement
	// inherits, so a Console save in either direction never changes the rungs
	// of a session already playing; otherwise the current policy, read once.
	existing := binding.session
	if existing.state != sessionRunning {
		existing = nil
	}

	s.mu.Unlock()
	policy, hevcAllowed := s.sessionEncodePolicy(existing)
	if secure != nil {
		caps.softwareOnly()
	}
	for _, slot := range []*string{&caps.HD1080Codec, &caps.HD720Codec} {
		switch *slot {
		case "hevc":
			if !hevcAllowed {
				*slot = ""
			}
		case "av1":
			var allowed bool
			if policy != nil {
				allowed = s.transcoder.(encodePolicySource).SupportsTranscodeCodecUnder(*policy, "av1")
			} else {
				allowed = s.SupportsTranscodeCodec("av1")
			}
			if !allowed {
				*slot = ""
			}
		default:
			*slot = ""
		}
	}
	now := s.now()
	s.mu.Lock()
	if !binding.validLocked() {
		return nil, nil, ErrSessionEvicted
	}
	if binding.duration != nil && binding.duration.seconds > 0 && binding.duration.seconds != durationSeconds {
		return nil, nil, errDurationChanged
	}
	if source.supersededLocked() {
		return nil, nil, errSetupUnavailable
	}
	if caps.HEVC && !hevcAllowed {
		caps.HEVC = false
		caps.HEVCMaxHeight = 0
	}
	requestedRungs := rungsForSession(sourceVideo.squareWidth(videoWidth), videoHeight, audioCopy, degraded, caps, audioProfile, adjust)
	if picture != nil {
		rung, err := composedLiveRungForAudio(caps, audioProfile, !adjust.IsZero())
		if err != nil {
			return nil, nil, err
		}
		requestedRungs = []Rung{rung}
	} else if audioOnly || (!adjust.IsZero() && videoWidth == 0 && videoHeight == 0) {
		requestedRungs = []Rung{audioOnlyRung(audioOnlyPeak)}
	} else if !adjust.IsZero() {
		// Video-class karaoke adjustment re-encodes video so tempo/pitch stay in sync.
		requestedRungs = rungsForSession(sourceVideo.squareWidth(videoWidth), videoHeight, false, degraded, caps, audioProfile, adjust)
	}
	if len(requestedRungs) == 0 {
		return nil, nil, errNoLegalVideoRung
	}
	sourceDuration := durationSeconds
	durationSeconds = adjust.OutputSeconds(sourceDuration)
	audioSource := videoWidth <= 0 && videoHeight <= 0 && picture == nil
	var primed primedGrid
	if audioOnly && audioSource && adjust.IsZero() && durationSeconds > 0 {
		primed = primedAACGrid(audioSourceStream, audioProfile, segmentSeconds)
	}
	if secure != nil {
		if err := encryptedSessionRefusal(secure, durationSeconds, burnSubtitleIndex, picture); err != nil {
			return nil, nil, err
		}
	}
	if secure != nil {
		library = store.LibraryID(secure.LibraryID)
		if secure.sealed() {
			return nil, nil, ErrSessionEvicted
		}
	}
	if existing != nil && existing.scratch.library == library &&
		existing.sourceGeneration == sourceGeneration && (existing.sourceInfo == nil || sameSourceFile(existing.sourceInfo, sourceInfo)) &&
		existing.src == src && existing.durationSeconds == durationSeconds && existing.primed == primed &&
		existing.timeline == timeline && existing.degraded == degraded && rungsEqual(existing.rungs, requestedRungs) &&
		existing.sourceVideo == sourceVideo && existing.burnSubtitleIndex == burnSubtitleIndex && (existing.burnSubtitleFile != "") == (burnText && burnSubtitleIndex >= 0) &&
		audioProfilesEqual(existing.audioProfile, audioProfile) && equalOptionalInt(existing.audioStreamIndex, audioStreamIndex) &&
		(existing.composed == nil) == (picture == nil) && existing.adjust == adjust && (existing.secure == nil) == (secure == nil) &&
		(secure == nil || existing.secure.Revocation == secure.Revocation) {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		// A resume hint noted while this encoder ran applies only to a replacement.
		s.transitionLocked(existing, reuseSession{priority: priority, at: now})
		source.publishLocked()
		existing.scratch.users++
		return existing, existing.scratch, nil
	}
	setupCtx, cancelSetup := context.WithCancel(ctx)
	defer cancelSetup()
	allocation := &scratchAllocation{key: key, device: binding.device, library: library, profile: binding.profile, priority: priority, cancel: cancelSetup}
	if s.allocations == nil {
		s.allocations = make(map[*scratchAllocation]struct{})
	}
	s.allocations[allocation] = struct{}{}
	var revokeDone chan struct{}
	if secure != nil && (secure.Revocation != nil || secure.Revoked != nil) {
		revokeDone = make(chan struct{})
		go s.watchLiveRevocation(binding.session.cutoffCtx, allocation, revokeDone, func() bool {
			return secure.sealed() || secure.Revoked != nil && secure.Revoked()
		}, s.liveRevocationInterval())
	}
	defer func() {
		delete(s.allocations, allocation)
		if revokeDone != nil && allocation.published == nil {
			close(revokeDone)
		}
	}()
	scratch, err := s.allocateScratchLocked(allocation, library)
	if err != nil {
		return nil, nil, err
	}
	s.mu.Unlock()
	dir := filepath.Join(s.dir, scratch.name)
	session := &hlsSession{
		key:                   key,
		device:                binding.device,
		dir:                   dir,
		scratch:               scratch,
		src:                   src,
		sourceInfo:            sourceInfo,
		sourceGeneration:      sourceGeneration,
		sourceDurationSeconds: sourceDuration,
		durationSeconds:       durationSeconds,
		timeline:              timeline,
		rungs:                 requestedRungs,
		audioProfile:          audioProfile,
		audioStreamIndex:      audioStreamIndex,
		sourceVideo:           sourceVideo,
		burnSubtitleIndex:     burnSubtitleIndex,
		audioSource:           audioSource,
		primed:                primed,
		priority:              priority,
		degraded:              degraded,
		adjust:                adjust,
		secure:                secure,
		encodePolicy:          policy,
	}
	if secure != nil {
		session.live, err = encderiv.NewLiveSession(dir, secure.LibraryID, secure.Revocation)
		session.upload = session.live
	} else {
		session.upload, err = encderiv.NewPlainLiveSession(dir)
		if err == nil && s.segmentMemory != nil {
			if err = session.upload.UseMemory(s.segmentMemory); err == nil {
				session.segMem = s.segmentMemory
			}
		}
	}
	if err == nil {
		write := session.writePlaylist
		if s.writeSetupPlaylist != nil {
			write = func(rel string, data []byte) error { return s.writeSetupPlaylist(session, rel, data) }
		}
		advertise := s.masterCodecsFor(policy, audioProfile, sourceVideo)
		err = writeSessionPlaylists(dir, requestedRungs, advertise, durationSeconds, timeline, primed, write)
	}
	if err == nil && burnText && burnSubtitleIndex >= 0 {
		session.burnSubtitleFile, session.burnFontsDir, err = s.extractBurnSubtitle(setupCtx, src, dir, burnSubtitleIndex)
	}
	var preparedPicture *ffmpeg.ComposedPicture
	if err == nil && picture != nil {
		preparedPicture, err = writeLivePicture(dir, *picture)
	}
	if s.beforeSetupCommit != nil {
		s.beforeSetupCommit()
	}
	current := captureSource(src, secure, s.statSource)
	now = s.now()
	// The fallback predicate may take a Library lease. The token is checked under mu.
	sealed := secure != nil && secure.Revoked != nil && secure.Revoked()
	s.mu.Lock()
	// The setup claim excludes other publishers for this instance. Termination can still revoke this claim
	// while its directory is being prepared.
	if !binding.validLocked() || allocation.revoked || sealed || secure.sealed() {
		err = ErrSessionEvicted
	} else if canceled := ctx.Err(); canceled != nil {
		err = canceled
	} else if !source.matches(current) || source.supersededLocked() {
		err = errSetupUnavailable
	} else if binding.duration != nil && binding.duration.seconds > 0 && binding.duration.seconds != sourceDuration {
		err = errDurationChanged
	}
	if err != nil {
		scratch.users--
		discard = s.transitionLocked(session, detachSession{}).teardown
		if !errors.Is(err, errDurationChanged) &&
			!errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			binding.recordSetupLocked(binding.session, binding.session.setup, err)
		}
		return nil, nil, err
	}
	previous := binding.session
	if existing != nil {
		t := s.transitionLocked(existing, detachSession{cleanupOnRelease: true}).teardown
		predecessor = t
		for _, done := range existing.predecessorWait {
			select {
			case <-done:
			default:
				session.predecessorWait = append(session.predecessorWait, done)
			}
		}
		if t.run != nil {
			session.predecessorWait = append(session.predecessorWait, t.run.reaped)
		}
		if t.spawnDone != nil {
			session.predecessorWait = append(session.predecessorWait, t.spawnDone)
		}
	}
	// Promotion transfers only the publishing binder. Waiters on an initial
	// reservation share that same instance, including its cutoff.
	if existing == nil {
		session = promoteReservation(previous, session)
	} else {
		previous.binders--
		session.binders = 1
		binding.session = session
		session.cutoffCtx, session.cancelCutoff = context.WithCancel(context.Background())
	}
	// Set this on the published instance after promotion of a new reservation.
	session.onDemand = s.hlsOnDemand
	session.admitted, session.profile, session.library = true, binding.profile, library
	session.loadProfile = binding.loadProfile
	if sourceGeneration != "" {
		source.owner.users++
		session.sourceOwner = source.owner
		source.publishLocked()
	}
	session.lastAccess = now
	if hint, ok := s.resumeHints[key]; ok {
		delete(s.resumeHints, key)
		if session.lastAccess.Sub(hint.at) < sessionIdleTimeout {
			session.resumeSeconds = hint.seconds
		}
	}
	if revokeDone != nil {
		allocation.published, session.revokeDone = session, revokeDone
	}
	s.transitionLocked(session, publishSession{composed: picture, picture: preparedPicture})
	if priority == PrioritySpeculative {
		for otherKey, other := range s.sessions {
			if other != session && otherKey != key && other.profile == binding.profile && other.priority == PrioritySpeculative && other.state < sessionRevoking {
				specTeardowns = append(specTeardowns, s.transitionLocked(other, detachSession{cleanupOnRelease: true}).teardown)
			}
		}
	}
	scratch.allocating = false
	return session, scratch, nil
}

func equalOptionalInt(a, b *int) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func audioProfilesEqual(a, b ffmpeg.AudioProfile) bool {
	if a.Codec != b.Codec || a.Channels != b.Channels {
		return false
	}
	switch {
	case a.GainDB == nil && b.GainDB == nil:
		return true
	case a.GainDB == nil || b.GainDB == nil:
		return false
	default:
		return *a.GainDB == *b.GainDB
	}
}

func rungsForSession(videoWidth, videoHeight int, audioCopy, degraded bool, caps ladderCaps, audio ffmpeg.AudioProfile, adjust ffmpeg.AudioAdjust) []Rung {
	rungs := rungsForLadderAudio(videoWidth, videoHeight, caps, audio, !adjust.IsZero())
	if audioCopy {
		// No usable evidence leaves no rung: setup refuses rather than copy
		// video under a guessed bandwidth.
		rung, ok := audioCopyRungFor(audio, !adjust.IsZero(), caps)
		if !ok {
			return nil
		}
		rungs = []Rung{rung}
	}
	// Capacity-degrade: cap to the single lowest rung so
	// the session advertises one rendition (also honors §8: one rendition per
	// live session). For audio-copy this is already one rung, so the cap is a no-op.
	if degraded {
		if len(rungs) == 0 {
			return nil
		}
		rungs = []Rung{lowestRung(rungs)}
	}
	return rungs
}

func rungsEqual(left, right []Rung) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

// writeSessionPlaylists lays out the session directory: the master playlist,
// one subdirectory per rung, and (for known durations) the synthesized VOD
// playlist each variant serves before a single segment exists. The audio-copy
// rung's playlist follows timeline when there is one. write stores one
// playlist under its slash-separated name relative to dir.
func writeSessionPlaylists(dir string, rungs []Rung, codecs masterCodecs, durationSeconds int, timeline *keyframeTimeline, primed primedGrid, write func(rel string, data []byte) error) error {
	if err := write(masterPlaylistName, []byte(masterPlaylist(rungs, codecs))); err != nil {
		return err
	}
	for _, rung := range rungs {
		if err := os.Mkdir(filepath.Join(dir, rung.ID), 0o700); err != nil {
			return err
		}
		if durationSeconds > 0 {
			playlist := vodPlaylist(durationSeconds, rungSegmentSeconds(rung), primed)
			if rung.CopyVideo && timeline != nil {
				playlist = timeline.playlist()
			}
			if err := write(rung.ID+"/index.m3u8", []byte(playlist)); err != nil {
				return err
			}
		}
	}
	return nil
}

// ensureRung makes the live FFmpeg process cover (rung, segment): it starts
// the first process (through admission control), replaces it on a rendition
// switch (same session, new rendition stream — ADR-0010 §8's restart-at-a-
// new-bitrate, reusing the seek-restart machinery), and restarts it when a
// seek lands outside the produced window. It returns the encoder run that will
// produce path, or nil when path already exists.
func (s *Sessions) ensureRung(ctx context.Context, key SessionKey, session *hlsSession, rung Rung, requested int, path string, follow bool) (*encoderRun, error) {
	for {
		select {
		case <-session.scratch.cutoff:
			return nil, ErrSessionEvicted
		default:
		}
		// The sample is bound to the start and version around it: a start
		// that runs between it and the lock below can publish path, or have
		// been writing it when the sample read it (CORE-3155).
		s.mu.Lock()
		sampledStart, sampledVersion := session.start, session.artifactVersion
		s.mu.Unlock()
		ready := s.rungArtifactReady(session, path)
		s.mu.Lock()
		if session.state != sessionRunning {
			s.mu.Unlock()
			return nil, ErrSessionEvicted
		}
		if ready {
			var resumeRun *encoderRun
			if session.emitsRungLocked(rung.ID) && requested >= 0 {
				if requested > session.requestedFrontier {
					session.requestedFrontier = requested
				}
				if session.run != nil && session.run.paused.Load() && requested+encodeAheadLowWater >= session.frontier {
					resumeRun = session.run
				}
			}
			s.mu.Unlock()
			if resumeRun != nil {
				if err := s.resumeEncoder(resumeRun); err != nil {
					return nil, err
				}
			}
			return nil, nil
		}
		if err := ctx.Err(); err != nil {
			s.mu.Unlock()
			return nil, err
		}
		if pending := session.start; pending != nil {
			s.mu.Unlock()
			if err := waitEncoderOwner(ctx, session, pending.done); err != nil {
				return nil, err
			}
			s.mu.Lock()
			live := session.state == sessionRunning
			s.mu.Unlock()
			if !live {
				return nil, ErrSessionEvicted
			}
			if errors.Is(pending.err, ErrSourceEnded) && requested >= 0 && !s.beyondSourceEnd(session, rung, requested) {
				// The starter's source end is for its own segment: this request is
				// earlier than the bound, so it proceeds on its own (CORE-2722).
				continue
			}
			if pending.err != nil && !errors.Is(pending.err, context.Canceled) && !errors.Is(pending.err, context.DeadlineExceeded) {
				return nil, pending.err
			}
			continue
		}
		if sampledStart != nil || session.artifactVersion != sampledVersion {
			// A start ran since the sample: sample again rather than replace
			// the run that may have just published path.
			s.mu.Unlock()
			continue
		}
		if tail := session.tailCoversLocked(rung.ID, requested); tail != nil {
			// The tail publishes or consumes this segment without an encoder.
			s.mu.Unlock()
			return tail, nil
		}
		if follow && session.proc != nil {
			// A follower never replaces a live encoder (followRung).
			s.mu.Unlock()
			return nil, errFollowLive
		}
		segment := requested
		if requested == initRequest {
			segment = session.resumeSegmentLocked(rung)
		}
		old := session.run
		if session.proc != nil && session.emitsRungLocked(rung.ID) {
			if requested >= 0 && requested > session.requestedFrontier {
				session.requestedFrontier = requested
			}
			if requested == initRequest || session.durationSeconds == 0 ||
				session.withinSeekLookaheadLocked(rung, session.baseSegment, segment) {
				shouldResume := old != nil && old.paused.Load() &&
					(requested == initRequest || requested+encodeAheadLowWater >= session.frontier)
				s.mu.Unlock()
				if shouldResume {
					if err := s.resumeEncoder(old); err != nil {
						return nil, err
					}
				}
				return old, nil
			}
			base := session.baseSegment
			s.mu.Unlock()
			frontier, scanned := session.runFrontier(old, rung.ID, base, old.prior())
			ready = s.rungArtifactReady(session, path)
			s.mu.Lock()
			if session.state != sessionRunning {
				s.mu.Unlock()
				return nil, ErrSessionEvicted
			}
			if ready {
				s.mu.Unlock()
				return nil, nil
			}
			if session.start != nil || session.run != old {
				s.mu.Unlock()
				continue
			}
			if scanned && s.advanceFrontierLocked(session, old, rung.ID, base, frontier) &&
				session.withinSeekLookaheadLocked(rung, base, segment) {
				shouldResume := old != nil && old.paused.Load() &&
					(requested == initRequest || requested+encodeAheadLowWater >= session.frontier)
				s.mu.Unlock()
				if shouldResume {
					if err := s.resumeEncoder(old); err != nil {
						return nil, err
					}
				}
				return old, nil
			}
		}
		if requested >= 0 {
			session.requestedFrontier = requested
		} else {
			session.requestedFrontier = segment
		}
		for _, id := range []string{rung.ID, session.pairForLocked(rung).ID} {
			if mark, ok := session.evictedBelow[id]; ok && segment < mark {
				// The new run produces the released segments again from here.
				session.evictedBelow[id] = segment
			}
		}
		// A replacement discards the tail; startEncoder waits for its reap.
		session.abandonTailLocked()
		runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		run := &encoderRun{session: session, ctx: runCtx, cancel: cancel, reaped: make(chan struct{}), exited: make(chan struct{})}
		start := &encoderStart{ctx: ctx, session: session, run: run, done: make(chan struct{})}
		session.start = start
		session.lastStart = nil
		s.starting++
		stopOld := session.proc != nil
		if stopOld {
			s.acceptEndpointFailureLocked(old)
			old.acceptReasonLocked(exitStopped)
			old.carry = start
			old.stopIssued = true
		}
		session.notifyChangedLocked()
		s.mu.Unlock()
		launched, err := s.startEncoder(ctx, key, start, old, stopOld, rung, segment, requested != initRequest)
		s.finishEncoderStart(start, err)
		return launched, err
	}
}

// rungArtifactReady is ensureRung's readiness check; it runs with mu released.
func (s *Sessions) rungArtifactReady(session *hlsSession, path string) bool {
	if s.rungReady != nil {
		return s.rungReady(session, path)
	}
	return session.artifactReady(path)
}

func (s *Sessions) launchEncoder(ctx context.Context, start *encoderStart, rung Rung, segment int) (*ffmpeg.HLSProcess, error) {
	s.mu.Lock()
	session := start.session
	rungDir := filepath.Join(session.dir, rung.ID)
	s.mu.Unlock()
	// A hardware failure can latch software for this session. libx264
	// cannot resume an existing HEVC or AV1 bitstream under its old init.
	if (rung.Codec == "hevc" || rung.Codec == "av1") && session.forceSoftware.Load() {
		return nil, errNoLegalVideoRung
	}
	if session.secure != nil {
		return s.startEncryptedRung(ctx, start, rung, segment)
	}
	if _, ok := s.transcoder.(uploadedTranscoder); ok {
		return s.startUploadedRung(ctx, start, rung, segment)
	}
	if session.durationSeconds <= 0 {
		return s.transcoder.StartHLS(ctx, session.src, rungDir, session.rendition(rung))
	}
	outDir, rendition := rungDir, session.rendition(rung)
	var stage *encoderStage
	if s.stagesOutput(session) {
		var err error
		if stage, rendition, err = s.openEncoderStage(rungDir, segment, rendition, func() { s.notifySessionChanged(session) }); err != nil {
			return nil, err
		}
		outDir = stage.dir
		s.mu.Lock()
		start.run.stage = stage
		s.mu.Unlock()
	}
	var proc *ffmpeg.HLSProcess
	var err error
	if timeline := session.keyframeTimeline(rung); timeline != nil {
		proc, err = s.transcoder.(keyframeTranscoder).StartHLSKeyframeSegments(ctx, session.src, outDir, segment, timeline.segmentStart(segment), rendition)
	} else {
		proc, err = s.transcoder.StartHLSSegments(ctx, session.src, outDir, segment, rungSegmentSeconds(rung), rendition)
	}
	return stage.launched(proc, err)
}

// emitsRungLocked reports whether the session's live process writes id.
func (session *hlsSession) emitsRungLocked(id string) bool {
	return id != "" && (session.currentRung == id || session.pairRung == id)
}

// pairForLocked is the ladder neighbour a process started for rung also
// emits: the next lower rung, or the next higher when rung is the lowest. It
// is the zero Rung when the session cannot pair: a copied or audio-only rung,
// a keyframe timeline, a composed picture, an audio adjustment, an encrypted
// session, a segment length that differs, a one-rung ladder, or a session
// with pairing disabled by policy or an earlier upload failure (pairOff).
func (session *hlsSession) pairForLocked(rung Rung) Rung {
	if session.onDemand || session.pairOff || session.secure != nil || session.composed != nil || session.timeline != nil || !session.adjust.IsZero() || !pairableRung(rung) {
		return Rung{}
	}
	i := slices.IndexFunc(session.rungs, func(r Rung) bool { return r.ID == rung.ID })
	if i < 0 {
		return Rung{}
	}
	var pair Rung
	switch {
	case i+1 < len(session.rungs):
		pair = session.rungs[i+1]
	case i > 0:
		pair = session.rungs[i-1]
	default:
		return Rung{}
	}
	if !pairableRung(pair) || pair.Codec != rung.Codec || rungSegmentSeconds(pair) != rungSegmentSeconds(rung) {
		return Rung{}
	}
	return pair
}

func pairableRung(rung Rung) bool {
	return rung.ID != "" && !rung.CopyVideo && !rung.AudioOnly
}

// resumeSegmentLocked is the segment an encoder started for an init.mp4
// request begins at: the one containing the resume position, or 0 when there
// is none or it lies past the known end of the source.
func (session *hlsSession) resumeSegmentLocked(rung Rung) int {
	if session.resumeSeconds <= 0 || session.durationSeconds <= 0 {
		return 0
	}
	segment := session.adjust.OutputPosition(session.resumeSeconds) / rungSegmentSeconds(rung)
	if t := session.keyframeTimeline(rung); t != nil {
		segment = t.segmentAt(time.Duration(session.resumeSeconds) * time.Second)
	}
	if segment >= session.segmentCount(rung) || session.beyondSourceEndLocked(rung, segment) {
		return 0
	}
	return segment
}

// NoteResumePosition records where playback info resumed the viewer of key's
// HLS session, so the session's first encoder starts there. A position of 0
// clears it. A session that already started an encoder ignores it.
func (s *Sessions) NoteResumePosition(key SessionKey, seconds int) {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, hint := range s.resumeHints {
		if now.Sub(hint.at) >= sessionIdleTimeout {
			delete(s.resumeHints, k)
		}
	}
	if session, ok := s.sessions[key]; ok {
		delete(s.resumeHints, key)
		if s.transitionLocked(session, setSessionResume{seconds: seconds}).accepted {
			return
		}
		// A running session keeps its encoder, but a request that reshapes
		// it (a new pitch shift or tempo, say) replaces it: that replacement
		// starts at this position. The next request that reuses the session
		// unchanged drops it.
		if seconds > 0 {
			s.resumeHints[key] = resumeHint{seconds: seconds, at: now}
		}
		return
	}
	if seconds <= 0 {
		delete(s.resumeHints, key)
		return
	}
	s.resumeHints[key] = resumeHint{seconds: seconds, at: now}
}

// NotePlaybackActivity records that the viewer of one Session's playback of a
// Media is still playing (a progress report arrived), so a client holding a
// long buffer and fetching no segments is not idle to admission control. It
// touches every running profile-capability variant of that pair.
func (s *Sessions) NotePlaybackActivity(sessionID store.SessionID, mediaID store.MediaID) {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, session := range s.sessions {
		if key.SessionID == sessionID && key.MediaID == mediaID {
			s.transitionLocked(session, touchSession{at: now})
		}
	}
}

func (s *Sessions) encoderStallTimeout() time.Duration {
	if s.stallTimeout > 0 {
		return s.stallTimeout
	}
	return encoderStallTimeout
}

// watchForStall kills run's process when its output position has not advanced
// for stall while at least one request is waiting on it, and returns once the
// process has exited. An encoder nobody waits on is left alone: it may simply
// be ahead of a paused viewer. The reaper classifies the kill as exitStalled.
func (s *Sessions) watchForStall(run *encoderRun, stall time.Duration) {
	ticker := time.NewTicker(max(stall/4, time.Millisecond))
	defer ticker.Stop()
	for {
		select {
		case <-run.reaped:
			return
		case <-ticker.C:
			if run.waiting.Load() > 0 {
				if err := s.resumeEncoder(run); err != nil {
					run.proc.Kill()
					return
				}
				if time.Since(run.lastProgressAt()) >= stall {
					s.mu.Lock()
					active := run.session.proc == run.proc && run.session.run == run
					if active {
						run.acceptReasonLocked(exitStalled)
					}
					s.mu.Unlock()
					if active {
						run.proc.Kill()
					}
					return
				}
				continue
			}
			s.maybePauseAhead(run)
		}
	}
}

// maybePauseAhead pauses a live encoder that has raced encodeAheadHighWater
// segments past the viewer's highest requested segment while no request is
// waiting on it (CORE-0022). Each call also caches the run's frontier, which
// samples its realtime factor (CORE-0023).
func (s *Sessions) maybePauseAhead(run *encoderRun) {
	if run == nil || run.proc == nil || run.paused.Load() {
		return
	}
	s.mu.Lock()
	session := run.session
	active := session != nil && session.secure == nil && session.proc == run.proc && session.run == run && session.state == sessionRunning
	if !active {
		s.mu.Unlock()
		return
	}
	rungID := session.currentRung
	base := session.baseSegment
	s.mu.Unlock()

	frontier, scanned := session.runFrontier(run, rungID, base, run.preexisting)
	if !scanned {
		return
	}
	s.mu.Lock()
	session = run.session
	stillActive := session != nil && session.proc == run.proc && session.run == run && session.state == sessionRunning
	var low paceDecision
	if stillActive {
		// Every tick caches the frontier, so the run's realtime factor is
		// sampled even while it is well behind the high-water mark (CORE-0023).
		s.advanceFrontierLocked(session, run, rungID, base, frontier)
		stillActive = frontier-session.requestedFrontier >= encodeAheadHighWater
		low = session.notePaceLocked(rungID)
	}
	s.mu.Unlock()
	if low.lower {
		slog.Info("live transcode is below realtime; a lower start rung is warranted",
			"session_id", session.key.SessionID, "rung", low.rung, "realtime_factor", low.factor, "hint_rung", low.hintRung)
	}
	if !stillActive || run.waiting.Load() > 0 {
		return
	}
	run.pauseIfIdle()
}

func (s *hlsSession) withinSeekLookaheadLocked(rung Rung, base, segment int) bool {
	if segment < base || segment < s.evictedBelow[rung.ID] {
		return false
	}
	if segment <= s.frontier+seekLookaheadSegments {
		return true
	}
	if eta, ok := s.seekETALocked(rung, base, segment); ok {
		// Wait when the running encoder reaches segment sooner than a restart
		// is budgeted to; otherwise a restart at segment is the faster path.
		return eta < PostSeekTranscodeLatencyBudget
	}
	if (s.timeline == nil && rungSegmentSeconds(rung) >= segmentSeconds) || rung.AudioOnly {
		return false
	}
	maxAhead := encodeSeekLookahead
	if rung.CopyVideo {
		maxAhead = copySeekLookahead
	}
	frontierPos := s.segmentStart(rung, max(s.frontier, base))
	targetPos := s.segmentStart(rung, segment)
	return targetPos >= frontierPos && targetPos-frontierPos <= maxAhead
}

// seekETALocked is how long the running encoder needs to advance from the
// cached frontier to rung's segment at its measured realtime factor, and false
// before the run has a sample (CORE-0023).
func (s *hlsSession) seekETALocked(rung Rung, base, segment int) (time.Duration, bool) {
	if s.run == nil || s.run.pace.factor <= 0 {
		return 0, false
	}
	ahead := s.segmentStart(rung, segment) - s.segmentStart(rung, max(s.frontier, base))
	return time.Duration(float64(ahead) / s.run.pace.factor), true
}

// paceDecision is CORE-0023's rung decision for a running encoder: whether
// its measured realtime factor on rung is below realtimeHeadroom, and the
// next lower video rung a client should start on instead. The decision stays
// server-side until playbackInfo carries a start-rung hint.
type paceDecision struct {
	rung     string
	factor   float64
	lower    bool
	hintRung string
}

// paceDecisionLocked decides whether the current run's pace on rungID warrants
// a lower start rung. A copy or audio-only rung has no cheaper video rung to
// fall to, and a run with no sample decides nothing.
func (s *hlsSession) paceDecisionLocked(rungID string) paceDecision {
	d := paceDecision{rung: rungID}
	if s.run == nil {
		return d
	}
	d.factor = s.run.pace.factor
	if d.factor <= 0 || d.factor >= realtimeHeadroom {
		return d
	}
	for i, rung := range s.rungs {
		if rung.ID != rungID {
			continue
		}
		if rung.CopyVideo || rung.AudioOnly {
			return d
		}
		for _, lower := range s.rungs[i+1:] {
			if !lower.CopyVideo && !lower.AudioOnly {
				d.lower, d.hintRung = true, lower.ID
				return d
			}
		}
	}
	return d
}

// notePaceLocked returns the current run's pace decision the first time it
// warrants a lower rung, so the caller logs it once per run off-lock.
func (s *hlsSession) notePaceLocked(rungID string) paceDecision {
	d := s.paceDecisionLocked(rungID)
	if !d.lower || s.run.pace.lowNoted {
		return paceDecision{}
	}
	s.run.pace.lowNoted = true
	return d
}

// reapProcess waits for run's process to exit, classifies the exit, releases
// the session's hold on it (when it is still the session's process), records
// where a truncated source ended, logs the exit once, and then closes
// run.exited so waiting requests react immediately. Server-initiated stops and
// clean end-of-input exits log at debug; a crash logs at error with its exit
// status and stderr tail.
func (s *Sessions) reapProcess(key SessionKey, session *hlsSession, run *encoderRun, rung Rung, base int, scratch *scratchPath) {
	started := time.Now() // before the goroutine, so no segment of this run predates it
	go func() {
		defer s.releaseScratch(scratch)
		defer run.cancel()
		waitErr := run.proc.Wait()
		st := run.stage
		listed, listedOK, tail := s.settleStagedExit(session, run, rung, waitErr)
		if !tail {
			// The generation is published and removed before the reap is
			// visible, so a replacement or teardown waiting on it never sees
			// its directories.
			if err := st.finish(); err != nil {
				slog.Warn("could not remove a staged encoder generation", "media", key.MediaID, "err", err)
			}
		}
		s.mu.Lock()
		s.acceptEndpointFailureLocked(run)
		s.notePairFailureLocked(run)
		s.childReapedLocked(run)
		s.mu.Unlock()
		if run.live != nil {
			run.live.Finish()
		}
		if tail {
			s.awaitTail(key, run)
		}
		s.mu.Lock()
		s.acceptEndpointFailureLocked(run)
		s.notePairFailureLocked(run)
		outcome := exitCrashed
		switch {
		case run.hasReason:
			outcome = run.outcome
		case run.proc.StopRequested():
			outcome = exitStopped
		case run.stage.refused():
			// The stage refused the output or killed the run over budget: an
			// output error, whatever the exit status, so no source end is
			// recorded.
		case waitErr == nil:
			outcome = exitEndOfInput
		}
		run.acceptReasonLocked(outcome)
		owner := session
		if run.session != nil {
			owner = run.session
		}
		ownerDir := owner.dir
		ownerKey := owner.key
		s.mu.Unlock()
		// Filesystem reads stay off-lock, as with ensureRung's frontier scan.
		rungDir := filepath.Join(ownerDir, rung.ID)
		var frontier int
		var scanned, wroteSegment bool
		sourceEnd := -1 // the first segment with no media, when the source ends early
		if st != nil {
			// A staged run counts only its own generation's commits, never
			// segments an earlier run left in the rung directory.
			view := st.snapshot()
			frontier, scanned, wroteSegment = view.frontier, true, view.last >= base
			if outcome == exitEndOfInput && owner.durationSeconds > 0 && st.finalized(listed, listedOK) {
				sourceEnd = s.finalizeStaged(run, ownerKey, owner, rung, view.lastMedia+1)
			}
		} else {
			frontier, scanned = owner.scanFrontierIn(ownerDir, rung.ID, base, nil)
			wroteSegment = owner.segmentWrittenSinceIn(ownerDir, rung.ID, base, started)
		}
		if st == nil && outcome == exitEndOfInput && scanned && owner.durationSeconds > 0 {
			observeCtx, cancel := context.WithTimeout(run.ctx, 5*time.Second)
			_, observed, _ := s.observeIncompleteSource(observeCtx, ownerKey, owner, artifactObservation{run: run}, true, func() (time.Duration, bool) {
				last := frontier
				for last >= base {
					empty, readable := owner.inspectSegmentIn(ownerDir, filepath.Join(rungDir, fmt.Sprintf("seg%05d.m4s", last)))
					if !readable {
						return 0, false
					}
					if !empty {
						break
					}
					last--
				}
				if end := last + 1; end < owner.segmentCount(rung) {
					sourceEnd = end
					return owner.segmentStart(rung, end), true
				}
				return 0, false
			})
			cancel()
			if !observed {
				sourceEnd = -1
			}
		}

		s.mu.Lock()
		if run.session != nil {
			owner = run.session
			ownerDir = owner.dir
			ownerKey = owner.key
		}
		result := s.transitionLocked(owner, reapEncoder{
			run: run, outcome: outcome, wroteSegment: wroteSegment, sourceEnd: sourceEnd, rung: rung,
		})
		if owner.writing == run {
			owner.writing = nil
		}
		owner.notifyChangedLocked()
		close(run.exited)
		s.mu.Unlock()

		stderr := run.proc.StderrTail()
		attrs := []any{
			"media", ownerKey.MediaID,
			"session_dir", filepath.Base(ownerDir),
			"rung", rung.ID,
			"base_segment", base,
			"frontier_segment", frontier,
		}
		switch outcome {
		case exitStopped:
			slog.Debug("live transcode stopped", attrs...)
		case exitEndOfInput:
			slog.Debug("live transcode reached end of input", attrs...)
		case exitStalled:
			slog.Error("live transcode stalled; killed it", append(attrs, "progressed_at", run.proc.ProgressedAt(), "stderr", stderr)...)
		default:
			status := "unknown"
			if waitErr != nil {
				status = waitErr.Error()
			}
			slog.Error("live transcode exited unexpectedly", append(attrs, "status", status, "stderr", stderr)...)
		}
		if result.lowered {
			logSourceEnd(ownerKey, owner, rung, sourceEnd, stderr)
		}
		if result.failedNow {
			slog.Error("live transcode keeps crashing or stalling without output; failing the session",
				append(attrs, "failed_runs", encoderMaxFailedRuns)...)
		}
		if result.softwareFallback {
			slog.Warn("hardware live transcode failed; falling back to software encode", attrs...)
		}
	}()
}

// rungUsesHardwareLocked reports whether a live transcode run for rung on
// session uses hardware acceleration under the session's policy and transcoder.
// Callers hold s.mu.
func (s *Sessions) rungUsesHardwareLocked(session *hlsSession, rung Rung) bool {
	if session == nil || session.forceSoftware.Load() || session.secure != nil || session.picture != nil {
		return false
	}
	if rung.CopyVideo || rung.AudioOnly {
		return false
	}
	source, ok := s.transcoder.(encodePolicySource)
	if !ok {
		return false
	}
	var policy ffmpeg.EncodePolicy
	if session.encodePolicy != nil {
		policy = *session.encodePolicy
	} else {
		policy = source.EncodePolicy()
	}
	if policy.SoftwareOnly {
		return false
	}
	switch rung.Codec {
	case "hevc", "av1":
		return source.SupportsTranscodeCodecUnder(policy, rung.Codec)
	default:
		return !source.SoftwareH264Under(policy)
	}
}

// settleStagedExit runs a staged run's final drain once its encoder exited,
// reads the playlist the encoder left before the stage can be removed, and
// decides whether the generation becomes the session's tail: a clean exit
// (no stop, stall, refusal or budget kill) of the session's current run that
// left playable commits unpublished. It reports the playlist's ended listing
// and whether a tail began. Direct output never tails.
func (s *Sessions) settleStagedExit(session *hlsSession, run *encoderRun, rung Rung, waitErr error) (listed int, listedOK, tail bool) {
	st := run.stage
	if st == nil {
		return 0, false, false
	}
	st.drainNow()
	listed, listedOK = st.endedListing()
	s.mu.Lock()
	defer s.mu.Unlock()
	owner := session
	if run.session != nil {
		owner = run.session
	}
	clean := waitErr == nil && !run.hasReason && !run.proc.StopRequested() && !st.refused()
	if !clean || owner.state != sessionRunning || owner.run != run || st.snapshot().pending == 0 {
		return listed, listedOK, false
	}
	owner.tail = &stageTail{run: run, rung: rung.ID}
	st.tail.Store(true)
	owner.notifyChangedLocked()
	return listed, listedOK, true
}

// awaitTail holds a tail run's reap open, after its slot and lease were
// released, until every playable commit is public (or the generation failed),
// or a replacement or teardown abandons it, and then removes the generation.
// Waiters keep waiting on run.exited meanwhile.
func (s *Sessions) awaitTail(key SessionKey, run *encoderRun) {
	st := run.stage
	select {
	case <-st.settled:
	case <-st.abandoned:
		st.discard.Store(true)
	}
	s.mu.Lock()
	if owner := run.session; owner != nil && owner.tail != nil && owner.tail.run == run {
		owner.tail = nil
		owner.notifyChangedLocked()
	}
	s.mu.Unlock()
	if err := st.finish(); err != nil {
		slog.Warn("could not remove a staged encoder generation", "media", key.MediaID, "err", err)
	}
}

// finalizeStaged is the staged end-of-input writer (CORE-2640). The reaper
// calls it, after any tail settled, only for a clean exit whose generation
// passed encoderStage.finalized; observeIncompleteSource then requires the
// run to be the session's current one. end is the first segment after the
// generation's last media commit. It returns end when the source ends there,
// else -1. Staged output never publishes an empty fragment, so the request
// path leaves staged source ends to this writer: a request for a consumed
// empty segment waits on the run's exit and reads the recorded end.
func (s *Sessions) finalizeStaged(run *encoderRun, key SessionKey, owner *hlsSession, rung Rung, end int) int {
	if end >= owner.segmentCount(rung) {
		return -1
	}
	ctx, cancel := context.WithTimeout(run.ctx, 5*time.Second)
	defer cancel()
	_, observed, _ := s.observeIncompleteSource(ctx, key, owner, artifactObservation{run: run}, true, func() (time.Duration, bool) {
		return owner.segmentStart(rung, end), true
	})
	if !observed {
		return -1
	}
	return end
}

// scanFrontier reads the held rung directory. Callers fold the result back
// into the session's cached frontier under the manager lock. A non-nil prior
// limits the answer to segments the run wrote itself (see segmentSnapshot);
// the common case costs one lstat, of the highest segment.
func (h *hlsSession) scanFrontierIn(root, rung string, base int, prior *segmentSnapshot) (int, bool) {
	entries, err := h.readRungIn(root, rung)
	if err != nil {
		return base - 1, false
	}
	type candidate struct {
		segment int
		entry   os.DirEntry
	}
	var candidates []candidate
	for _, entry := range entries {
		match := segmentName.FindStringSubmatch(entry.Name())
		if match == nil {
			continue
		}
		if !entry.Type().IsRegular() {
			return base - 1, false
		}
		if segment, _ := strconv.Atoi(match[1]); segment >= base {
			candidates = append(candidates, candidate{segment, entry})
		}
	}
	slices.SortFunc(candidates, func(a, b candidate) int { return b.segment - a.segment })
	for _, c := range candidates {
		if !prior.covers(rung) {
			return c.segment, true
		}
		info, err := c.entry.Info()
		if err != nil {
			continue // removed since the read; a lower segment may still count
		}
		if prior.written(rung, c.segment, info) {
			return c.segment, true
		}
	}
	return base - 1, true
}

func (h *hlsSession) scanFrontier(rung string, base int, prior *segmentSnapshot) (int, bool) {
	return h.scanFrontierIn(h.dir, rung, base, prior)
}

// runFrontier is run's frontier on rung from base. A staged run's is its own
// generation's (encoderStage.view), so segments an earlier run cached in the
// rung directory never move it across a gap; direct output scans the
// directory against prior.
func (h *hlsSession) runFrontier(run *encoderRun, rung string, base int, prior *segmentSnapshot) (int, bool) {
	if run != nil && run.stage != nil {
		return run.stage.snapshot().frontier, true
	}
	return h.scanFrontier(rung, base, prior)
}

const composedSegmentSeconds = 2

func rungSegmentSeconds(rung Rung) int {
	if rung.CopyVideo {
		return audioCopySegmentSeconds
	}
	if rung.ID == "composed" {
		return composedSegmentSeconds
	}
	return segmentSeconds
}

func segmentCount(durationSeconds, segmentSeconds int) int {
	return (durationSeconds + segmentSeconds - 1) / segmentSeconds
}

// primedGrid is the uniform-grid layout of a primed AAC encode: its segment
// count and the length of its last segment. The zero value means the layout
// follows the integer duration.
type primedGrid struct {
	segments       int
	tailSeconds    float64
	decodedSamples int64
	gridSamples    int64
	sampleRate     int
}

// restartSegment returns the segment a primed encode asked to start at
// segment must start from so it still writes the advertised tail. An encode
// started past segment zero seeks back to a whole AAC frame (CORE-1856),
// primes afresh and counts its frames from its own output offset; a start at
// or past the last decoded sample writes no frames at all, so starting it
// earlier writes the tail, and segments past the playlist are never requested.
func (g primedGrid) restartSegment(segment int) int {
	if g.segments <= 0 || g.gridSamples <= 0 || segment <= 0 || segment >= g.segments {
		return segment
	}
	for j := segment; j > 0; j-- {
		start := int64(j) * g.gridSamples
		// An encode seeked to or past the last decoded sample has no input
		// and writes no frames at all.
		if start >= g.decodedSamples {
			continue
		}
		seek := start / aacFrameSamples * aacFrameSamples
		frames := (aacEncoderDelaySamples + g.decodedSamples - seek + aacFrameSamples - 1) / aacFrameSamples
		if int((start+(frames-1)*aacFrameSamples)/g.gridSamples)+1 >= g.segments {
			return j
		}
	}
	return 0
}

// primedAACGrid lays out the live encode of an audio-only source that keeps
// its priming (ffmpeg.Rendition.KeepPriming) on a grid of segmentSeconds
// (CORE-1863). The AAC encoder emits whole frames covering its priming and
// the source's decoded samples, each frame stamped from zero at the source's
// rate, and the segmenter starts a segment at the first frame at or past each
// grid line. The layout needs the same facts as the gapless trim
// (stampGapless); without them it is the zero value.
func primedAACGrid(source store.MediaFileStream, audioProfile ffmpeg.AudioProfile, segmentSeconds int) primedGrid {
	codec := normalizedAudioCodec(audioProfile.Codec)
	if source.Type != "audio" || source.DecodedSamples <= 0 || !aacSampleRates[source.SampleRate] || (codec != "aac" && codec != "") || segmentSeconds <= 0 {
		return primedGrid{}
	}
	rate := int64(source.SampleRate)
	frames := (aacEncoderDelaySamples + source.DecodedSamples + aacFrameSamples - 1) / aacFrameSamples
	gridSamples := int64(segmentSeconds) * rate
	segments := (frames-1)*aacFrameSamples/gridSamples + 1
	tailFirstFrame := ((segments-1)*gridSamples + aacFrameSamples - 1) / aacFrameSamples
	return primedGrid{
		segments:       int(segments),
		tailSeconds:    float64((frames-tailFirstFrame)*aacFrameSamples) / float64(rate),
		decodedSamples: source.DecodedSamples,
		gridSamples:    gridSamples,
		sampleRate:     source.SampleRate,
	}
}

// masterPlaylist renders the multi-rendition entry point. Only rungs the
// source can back appear (rungsFor already enforced the never-upscale rule),
// and BANDWIDTH is the encoder's enforced ceiling — the advertisement is
// honest by construction. RESOLUTION is declared only when the source
// dimensions are known. CODECS is declared only when the rung's codec string is
// exact (masterCodecs.rungTag, CORE-216, CORE-1350).
//
// CLOSED-CAPTIONS=NONE tells the player a variant carries no in-band
// CEA-608/708 captions, so AVPlayer does not list a phantom CC option beside
// the client's own subtitle overlay (CORE-1959). Every rung the server encodes
// or that has no video qualifies: Beamfall subtitles are served out of band and
// re-encodes drop A53 captions where the encoder allows it. A copied video
// stream keeps the source's SEI untouched, so a CopyVideo rung makes no claim
// and the player decides from the bitstream.
func masterPlaylist(rungs []Rung, codecs masterCodecs) string {
	var b strings.Builder
	b.WriteString("#EXTM3U\n")
	b.WriteString("#EXT-X-VERSION:7\n")
	for _, rung := range rungs {
		fmt.Fprintf(&b, "#EXT-X-STREAM-INF:BANDWIDTH=%d", rung.Bandwidth)
		if rung.Width > 0 && rung.Height > 0 {
			fmt.Fprintf(&b, ",RESOLUTION=%dx%d", rung.Width, rung.Height)
		}
		if tag := codecs.rungTag(rung); tag != "" {
			fmt.Fprintf(&b, ",CODECS=%q", tag)
		}
		if !rung.CopyVideo {
			b.WriteString(",CLOSED-CAPTIONS=NONE")
		}
		b.WriteString("\n")
		b.WriteString(rung.ID + "/index.m3u8\n")
	}
	return b.String()
}

// masterCodecs is what a master playlist may claim about its rungs' streams.
// A zero value declares no CODECS. audio is the RFC 6381 token of the audio
// every rung carries; without it no rung declares CODECS. softwareH264 says
// the H.264 rungs are encoded by libx264 (hardware encoders pick their own
// profile and level). source is the probed source video, which a copied rung
// passes through unchanged.
type masterCodecs struct {
	audio        string
	softwareH264 bool
	source       VideoSignal
}

// masterCodecsFor resolves what a session's master may declare. HEVC rungs
// are 8-bit Main profile hardware encodes and copied rungs come from the
// probe, so neither depends on the H.264 encoder.
func (s *Sessions) masterCodecsFor(policy *ffmpeg.EncodePolicy, audio ffmpeg.AudioProfile, source VideoSignal) masterCodecs {
	if audio.Codec != "" && audio.Codec != "aac" {
		return masterCodecs{}
	}
	h264, ok := s.transcoder.(encodePolicySource)
	return masterCodecs{
		audio:        "mp4a.40.2",
		softwareH264: ok && policy != nil && h264.SoftwareH264Under(*policy),
		source:       source,
	}
}

// rungTag is the RFC 6381 CODECS value of a rung, or "" when no exact value
// is known: no audio token, audio-only, an unknown size, or a copied stream
// whose profile or level the probe did not report.
func (c masterCodecs) rungTag(rung Rung) string {
	if c.audio == "" || rung.AudioOnly {
		return ""
	}
	var video string
	switch {
	case rung.CopyVideo:
		video = copiedVideoCodecs(c.source)
	case rung.Codec == "hevc":
		video = encodedHEVCCodecs(rung.Height)
	case rung.Codec == "" || rung.Codec == "h264":
		if c.softwareH264 && rung.Height > 0 && rung.Height <= ffmpeg.SoftwareH264MaxHeight {
			video = ffmpeg.SoftwareH264CodecsTag
		}
	}
	if video == "" {
		return ""
	}
	return video + "," + c.audio
}

// encodedHEVCCodecs is the CODECS video token of a hardware HEVC rung: the
// encode path outputs 8-bit 4:2:0 (nv12), so Main profile, Main tier, and the
// lowest level whose luma picture size and 4Kp30-class rate cover the rung
// (H.265 Table A.8). The hardware encoder may emit a lower level, which a
// player accepts as a ceiling.
func encodedHEVCCodecs(height int) string {
	switch {
	case height <= 0:
		return ""
	case height <= 1080:
		return hevcCodecsTag(1, "6", 123)
	case height <= 1440:
		return hevcCodecsTag(1, "6", 150)
	case height <= 2160:
		return hevcCodecsTag(1, "6", 153)
	default:
		return ""
	}
}

func hevcCodecsTag(profileIDC int, compat string, level int) string {
	return fmt.Sprintf("hvc1.%d.%s.L%d.B0", profileIDC, compat, level)
}

// copiedVideoCodecs derives the CODECS video token of a stream-copy rung from
// the probed source stream, or "" when its codec, profile or level is unknown.
// ffprobe reports H.264 level as level*10 and HEVC as level*30, and does not
// report the HEVC tier, so Main tier is assumed.
func copiedVideoCodecs(v VideoSignal) string {
	if v.Level <= 0 {
		return ""
	}
	profile := strings.ToLower(strings.TrimSpace(v.Profile))
	switch strings.ToLower(v.Codec) {
	case "h264":
		var idc, constraints int
		switch profile {
		case "baseline":
			idc = 0x42
		case "constrained baseline":
			idc, constraints = 0x42, 0x40
		case "main":
			idc = 0x4D
		case "high":
			idc = 0x64
		case "high 10":
			idc = 0x6E
		case "high 4:2:2":
			idc = 0x7A
		default:
			return ""
		}
		if v.Level > 0xFF {
			return ""
		}
		return fmt.Sprintf("avc1.%02X%02X%02X", idc, constraints, v.Level)
	case "hevc":
		switch profile {
		case "main":
			return hevcCodecsTag(1, "6", v.Level)
		case "main 10":
			return hevcCodecsTag(2, "4", v.Level)
		}
	}
	return ""
}

// vodPlaylist synthesizes the full VOD playlist for a known duration so the
// player has the complete seek range before a single segment exists. Version 7
// with an #EXT-X-MAP line: segments are fMP4 (CMAF), initialized by init.mp4.
func vodPlaylist(durationSeconds, segmentSeconds int, primed primedGrid) string {
	var b strings.Builder
	b.WriteString("#EXTM3U\n")
	b.WriteString("#EXT-X-VERSION:7\n")
	fmt.Fprintf(&b, "#EXT-X-TARGETDURATION:%d\n", segmentSeconds)
	b.WriteString("#EXT-X-MEDIA-SEQUENCE:0\n")
	b.WriteString("#EXT-X-PLAYLIST-TYPE:VOD\n")
	fmt.Fprintf(&b, "#EXT-X-MAP:URI=%q\n", initSegmentName)
	count := segmentCount(durationSeconds, segmentSeconds)
	if primed.segments > 0 {
		count = primed.segments
	}
	for i := 0; i < count; i++ {
		length := float64(segmentSeconds)
		if i == count-1 {
			if primed.segments > 0 {
				length = primed.tailSeconds
			} else if remainder := durationSeconds - segmentSeconds*(count-1); remainder > 0 {
				length = float64(remainder)
			}
		}
		fmt.Fprintf(&b, "#EXTINF:%.3f,\n", length)
		fmt.Fprintf(&b, "seg%05d.m4s\n", i)
	}
	b.WriteString("#EXT-X-ENDLIST\n")
	return b.String()
}

// Run reaps idle sessions until ctx is done, then stops every transcode.
func (s *Sessions) Run(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			_ = s.Close()
			return
		case <-ticker.C:
			s.reap()
		}
	}
}

func (s *Sessions) reap() {
	now := s.now()
	cutoff := now.Add(-sessionIdleTimeout)
	specCutoff := now.Add(-speculativeSessionIdleTimeout)
	s.mu.Lock()
	var teardowns []*sessionTeardown
	for _, session := range s.sessions {
		limit := cutoff
		if session.priority == PrioritySpeculative {
			limit = specCutoff
		}
		if session.state == sessionRunning && session.lastAccess.Before(limit) {
			teardowns = append(teardowns, s.transitionLocked(session, detachSession{cleanupOnRelease: true}).teardown)
		}
	}
	s.mu.Unlock()
	s.runTeardowns(teardowns)
	if err := s.retryScratch(false); err != nil {
		slog.Warn("live transcode directory retry failed", "error", err)
	}
}

// Close waits for admitted users and reconciliation before releasing the
// root. Concurrent callers join the same cleanup attempt and result.
func (s *Sessions) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		cancels := s.libraryCancelsLocked(func(store.LibraryID) bool { return true })
		s.wakeCloseLocked()
		var teardowns []*sessionTeardown
		for _, session := range s.sessions {
			teardowns = append(teardowns, s.transitionLocked(session, detachSession{}).teardown)
		}
		for session := range s.continuations {
			teardowns = append(teardowns, s.transitionLocked(session, detachSession{}).teardown)
		}
		s.mu.Unlock()
		for _, cancel := range cancels {
			cancel()
		}
		s.runTeardowns(teardowns)

		s.mu.Lock()
		for !s.offLockIdleLocked() {
			s.offLockIdle = make(chan struct{})
			idle := s.offLockIdle
			s.mu.Unlock()
			<-idle
			s.mu.Lock()
		}
		s.mu.Unlock()
		if s.rootLock != nil {
			s.closeErr = errors.Join(s.closeSweepErr, s.retryScratch(true), unlockScratchRoot(s.rootLock))
		}
	})
	return s.closeErr
}

// fileReady reports whether path exists with a non-empty body — the readiness
// condition both wait paths share (a zero-byte file is ffmpeg mid-write, not
// ready). It is the single predicate so the event-driven and fallback waits
// agree exactly.
func fileReady(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Size() > 0
}

// waitForFile blocks until path appears with a non-empty body, the deadline
// passes ("stream not ready"), or ctx is cancelled. It is event-driven: a
// per-call fsnotify watch on the parent directory wakes it the moment ffmpeg
// creates or grows the file, so it neither busy-polls nor pins a goroutine in a
// 100ms spin per pending segment. A coarse safety re-check (safetyInterval)
// backstops the rare missed/coalesced event — fsnotify does not guarantee every
// event — so liveness never depends on a single event arriving. If the watch
// cannot be armed (the directory is gone, or the OS refuses a handle), it falls
// back to the slow polling loop so a watcher failure degrades, never errors.
func waitForFile(ctx context.Context, path string) error {
	return waitForArtifact(ctx, path, nil, nil, fileReady)
}

// waitForArtifact is waitForFile that also watches the producing encoder:
// when exited closes before path is ready it returns errEncoderExited, so a
// dead encoder is noticed in milliseconds rather than at the deadline. A nil
// exited never fires.
func waitForArtifact(ctx context.Context, path string, exited, cutoff <-chan struct{}, ready func(string) bool) error {
	if ready(path) {
		return nil // fast path: already produced, no watch needed
	}
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return pollForArtifact(ctx, path, exited, nil, cutoff, ready)
	}
	defer watcher.Close()
	// Arm the watch on the parent dir BEFORE the post-arm stat: a file that
	// appears between arming and the stat is caught by the stat; one that appears
	// after is caught by the event. Arming after the stat would leave a window
	// where an event is missed and the file already exists — the classic
	// inotify setup race.
	if err := watcher.Add(filepath.Dir(path)); err != nil {
		return pollForArtifact(ctx, path, exited, nil, cutoff, ready)
	}
	if ready(path) {
		return nil // appeared during arm
	}
	deadline := time.NewTimer(fileWaitTimeout)
	defer deadline.Stop()
	safety := time.NewTicker(safetyPollInterval)
	defer safety.Stop()
	settle := time.NewTimer(fileEventSettleDelay)
	if !settle.Stop() {
		<-settle.C
	}
	defer settle.Stop()
	var settleC <-chan time.Time
	cleanPath := filepath.Clean(path)
	for {
		select {
		case <-cutoff:
			return ErrSessionEvicted
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return errors.New("stream not ready")
		case <-exited:
			if ready(path) {
				return nil // the encoder's last write landed just before it exited
			}
			return errEncoderExited
		case event := <-watcher.Events:
			if filepath.Clean(event.Name) != cleanPath {
				continue
			}
			if ready(path) {
				return nil
			}
			// A Create notification can precede the first write, and that Write
			// may be coalesced. Schedule exactly one post-event readiness check.
			if settleC == nil {
				settle.Reset(fileEventSettleDelay)
				settleC = settle.C
			}
		case <-watcher.Errors:
			return pollForArtifact(ctx, path, exited, nil, cutoff, ready) // watch broke; degrade to polling
		case <-settleC:
			settleC = nil
			if ready(path) {
				return nil
			}
		case <-safety.C:
			if ready(path) {
				return nil // backstop a missed/coalesced event
			}
		}
	}
}

// pollForFile is the watcher-unavailable fallback: the original slow stat poll,
// preserving waitForFile's exact contract (ready → nil, deadline → "stream not
// ready", cancel → ctx.Err()) when an fsnotify watch cannot be established.
func pollForFile(ctx context.Context, path string) error {
	return pollForArtifact(ctx, path, nil, nil, nil, fileReady)
}

// pollForArtifact is pollForFile that also returns errEncoderExited once
// exited closes with path still not ready, or errSessionChanged when changed
// closes.
func pollForArtifact(ctx context.Context, path string, exited, changed, cutoff <-chan struct{}, ready func(string) bool) error {
	deadline := time.Now().Add(fileWaitTimeout)
	for {
		if ready(path) {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("stream not ready")
		}
		select {
		case <-cutoff:
			return ErrSessionEvicted
		case <-ctx.Done():
			return ctx.Err()
		case <-exited:
			if ready(path) {
				return nil
			}
			return errEncoderExited
		case <-changed:
			if ready(path) {
				return nil
			}
			return errSessionChanged
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// inspectMediaBoxes reports whether a complete ISO-BMFF segment has media.
// It reads box headers and distinguishes malformed or unreadable data.
func inspectMediaBoxes(r io.ReaderAt, size int64) (empty, readable bool) {
	if size == 0 {
		return false, false
	}
	var header [16]byte
	for off := int64(0); off < size; {
		if size-off < 8 {
			return false, false // trailing bytes that are not a box
		}
		if _, err := r.ReadAt(header[:8], off); err != nil {
			return false, false
		}
		boxSize := int64(binary.BigEndian.Uint32(header[:4]))
		headerSize := int64(8)
		switch boxSize {
		case 0: // box extends to end of file
			boxSize = size - off
		case 1: // 64-bit largesize follows the type
			if size-off < 16 {
				return false, false
			}
			if _, err := r.ReadAt(header[8:16], off+8); err != nil {
				return false, false
			}
			large := binary.BigEndian.Uint64(header[8:16])
			// #nosec G115 -- size-off is positive (loop guard), so it fits in uint64.
			if large > uint64(size-off) {
				return false, false
			}
			boxSize = int64(large) // #nosec G115 -- large <= size-off, an int64, so it fits.
			headerSize = 16
		}
		if boxSize < headerSize || boxSize > size-off {
			return false, false
		}
		if string(header[4:8]) == "mdat" && boxSize > headerSize {
			return false, true
		}
		off += boxSize
	}
	return true, true
}

// extractBurnSubtitle writes the styled subtitle stream index of src and the
// font attachments of src into dir, for a libass burn-in. A font that cannot
// be read is skipped: libass falls back to a system font for it, as mpv does.
func (s *Sessions) extractBurnSubtitle(ctx context.Context, src, dir string, index int) (file, fontsDir string, err error) {
	extractor, ok := s.transcoder.(styledSubtitleExtractor)
	if !ok {
		return "", "", errors.New("playback: styled subtitle burn-in needs a subtitle extractor")
	}
	script, err := extractor.ExtractStyledSubtitle(ctx, src, index)
	if err != nil {
		return "", "", fmt.Errorf("playback: extract styled subtitle %d: %w", index, err)
	}
	// The same input limits as the styled sidecar route: libass parses this
	// script in the server's encoder.
	if err := subtitleingest.Guard("ass", script); err != nil {
		return "", "", fmt.Errorf("playback: styled subtitle %d: %w", index, err)
	}
	base := filepath.Join(dir, "burn-subtitle")
	fontsDir = filepath.Join(base, "fonts")
	if err := os.MkdirAll(fontsDir, 0o700); err != nil {
		return "", "", err
	}
	file = filepath.Join(base, "subtitle.ass")
	if err := os.WriteFile(file, script, 0o600); err != nil {
		return "", "", err
	}
	fonts, err := extractor.SubtitleFontIndexes(ctx, src)
	if err != nil {
		slog.Warn("playback: list subtitle fonts", "err", err)
		return file, fontsDir, nil
	}
	for _, font := range fonts {
		data, err := extractor.ExtractSubtitleFont(ctx, src, font)
		if err != nil {
			slog.Warn("playback: extract subtitle font", "stream", font, "err", err)
			continue
		}
		if err := os.WriteFile(filepath.Join(fontsDir, "font-"+strconv.Itoa(font)+".ttf"), data, 0o600); err != nil {
			return "", "", err
		}
	}
	return file, fontsDir, nil
}

// memoryRewindSegments is how many playlist segments behind the newest one
// requested stay in segment memory, so a short rewind is served without
// restarting the encoder (CORE-4030).
const memoryRewindSegments = 8

var joinedSegmentName = regexp.MustCompile(`^joined(\d{5}|[1-9]\d{5,8})\.m4s$`)

// evictBehind releases rung's memory-held segments more than the rewind window
// behind playlist segment segment, which was just served. A session sharing
// its encoder keeps them: its followers may be behind. A later request below
// the mark restarts the encoder (withinSeekLookaheadLocked).
func (s *Sessions) evictBehind(h *hlsSession, rung Rung, segment int) {
	if h.segMem == nil {
		return
	}
	keep := segment - memoryRewindSegments
	if keep <= 0 {
		return
	}
	first, _ := h.encoderSegments(rung, keep)
	s.mu.Lock()
	defer s.mu.Unlock()
	// A shared leader keeps its segments while a follower may still need
	// them; every encoder start registers a group, so a leader alone in its
	// group evicts as a solo session does.
	if g := h.sharedGroup; g != nil && (g.leader != h || len(g.leases) > 1) {
		return
	}
	if h.state != sessionRunning {
		return
	}
	ids := []string{rung.ID}
	if h.emitsRungLocked(rung.ID) && h.pairRung != "" {
		// The process also uploads its pair rung on the same grid (CORE-0025);
		// unserved, those segments would stay in memory for the whole run.
		ids = []string{h.currentRung, h.pairRung}
	}
	for _, id := range ids {
		if first <= h.evictedBelow[id] {
			continue
		}
		if h.evictedBelow == nil {
			h.evictedBelow = make(map[string]int)
		}
		h.evictedBelow[id] = first
		h.segMem.EvictIf(filepath.Join(h.mediaDir(), id), func(name string) bool {
			if match := segmentName.FindStringSubmatch(name); match != nil {
				n, _ := strconv.Atoi(match[1])
				return n < first
			}
			if match := joinedSegmentName.FindStringSubmatch(name); match != nil {
				n, _ := strconv.Atoi(match[1])
				return n < keep
			}
			return false
		})
	}
}

// SetSegmentMemory makes new plaintext live sessions hold their media segments
// in m instead of the scratch directory. nil keeps them on disk. Call it before
// serving.
func (s *Sessions) SetSegmentMemory(m *encderiv.SegmentMemory) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.segmentMemory = m
}

// SegmentMemoryStats reports segment memory use; zero when it is off.
func (s *Sessions) SegmentMemoryStats() encderiv.SegmentMemoryStats {
	s.mu.Lock()
	m := s.segmentMemory
	s.mu.Unlock()
	return m.Stats()
}
