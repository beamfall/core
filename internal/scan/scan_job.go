package scan

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"time"

	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/sourcehealth"
	"github.com/beamfall/core/internal/store"
)

// JobPriority places library scans above background sweeps (0) and below
// foreground/playback demand (10), so scans get a worker first (CORE-2571).
const JobPriority = 5

// NewJob builds the durable store.Job for req, deriving a dedupe key from its
// Library and root (backfills get a distinct key so they never suppress, or
// are suppressed by, a queued normal scan of the same root).
func NewJob(req JobRequest) (store.Job, error) {
	if req.LibraryID == "" {
		return store.Job{}, errors.New("library ID is required")
	}
	if req.Root == "" {
		return store.Job{}, errors.New("scan root is required")
	}
	root, err := normalizeRoot(req.Root)
	if err != nil {
		return store.Job{}, err
	}
	payload, err := json.Marshal(jobPayload{
		Version:                2,
		LibraryID:              req.LibraryID,
		Root:                   root,
		Backfill:               req.Backfill,
		RetryUnmatched:         req.RetryUnmatched,
		FollowExternalSymlinks: req.FollowExternalSymlinks,
	})
	if err != nil {
		return store.Job{}, err
	}
	// A backfill is distinct work from a normal scan of the same root, so it
	// gets its own dedupe key — a queued backfill never suppresses (or is
	// suppressed by) a queued normal scan, and two backfills still dedupe.
	dedupeKey := string(req.LibraryID) + ":" + root
	if req.Backfill {
		dedupeKey += ":backfill"
	}
	// A retry of the Unmatched backlog is likewise distinct: a queued normal
	// scan would leave the queued items alone.
	if req.RetryUnmatched {
		dedupeKey += ":retry-unmatched"
	}
	return store.Job{
		ID:        req.ID,
		Kind:      JobKind,
		Class:     store.JobClassBackground,
		Priority:  JobPriority,
		DedupeKey: dedupeKey,
		Payload:   payload,
		CreatedAt: req.CreatedAt,
	}, nil
}

// Handler adapts Scan to the job substrate. grabber powers perceptual
// hashing; nil (or a grab failure) just leaves phash empty — the same
// degrade-gracefully posture as a nil Prober. parsers maps a Library's plugin
// ID to its FilenameParser; a nil/empty map, or a Library whose
// plugin ships no parser, scans with the unchanged titleFromPath behaviour.
// interactiveSidecarExts are the lowercase extensions (no dot) scan recognises
// as INTERACTIVE-control sidecar tracks: a sibling file with one
// of these extensions is recorded as a store sidecar of the interactive kind,
// served behind a Stream Token as raw bytes. The set is plugin-declared data
// (plugin.Registry.InteractiveSidecarExts) threaded in like parsers; Core never
// names an extension. Nil/empty recognises only the Core caption sidecars.
func Handler(st *store.Store, prober Prober, grabber FrameGrabber, parsers map[string]FilenameParser, interactiveSidecarExts []string, identifier Identifier) jobs.Handler {
	return HandlerWithLocalExtractors(st, prober, grabber, parsers, interactiveSidecarExts, identifier, nil)
}

// HandlerWithLocalExtractors extends Handler with the LocalExtractor seam:
// localExtractors maps a Library's plugin ID to its local-file extractors;
// a nil/empty map imports unchanged.
func HandlerWithLocalExtractors(st *store.Store, prober Prober, grabber FrameGrabber, parsers map[string]FilenameParser, interactiveSidecarExts []string, identifier Identifier, localExtractors map[string][]LocalExtractor) jobs.Handler {
	return HandlerWithMetadataHydration(st, prober, grabber, parsers, interactiveSidecarExts, identifier, localExtractors, nil)
}

// HandlerWithMetadataHydration extends HandlerWithLocalExtractors with the
// plugin-neutral local metadata hook. Hydrators are selected by Library plugin
// ID and declare the Media classes they support; absent contributions import
// unchanged.
func HandlerWithMetadataHydration(st *store.Store, prober Prober, grabber FrameGrabber, parsers map[string]FilenameParser, interactiveSidecarExts []string, identifier Identifier, localExtractors map[string][]LocalExtractor, metadataHydrators map[string]MetadataHydrator) jobs.Handler {
	return HandlerWithWorkerGovernor(st, prober, grabber, parsers, interactiveSidecarExts, identifier, localExtractors, metadataHydrators, nil)
}

// HandlerWithWorkerGovernor extends HandlerWithMetadataHydration with the
// worker-pool governor seam: gov sizes the bounded pool that
// fans the per-file fingerprint/OSHash/probe/perceptual-hash work across
// workers (ADR-0013 §2 worker-pool sizing), while every store write and all
// order-sensitive state stay strictly in walk order, so checkpoints, part
// grouping, and crash-resume semantics are unchanged. A nil gov (the default
// for every earlier constructor) scans with the historical fully-sequential
// single-worker walk.
func HandlerWithWorkerGovernor(st *store.Store, prober Prober, grabber FrameGrabber, parsers map[string]FilenameParser, interactiveSidecarExts []string, identifier Identifier, localExtractors map[string][]LocalExtractor, metadataHydrators map[string]MetadataHydrator, gov WorkerGovernor, imageDerivers ...ImageDeriver) jobs.Handler {
	return func(ctx context.Context, job store.Job) (jobs.Result, error) {
		req, err := requestFromJobPayload(job.Payload)
		if err != nil {
			return jobs.Result{}, err
		}
		return runScanJob(ctx, st, prober, grabber, parsers, interactiveSidecarExts, identifier, localExtractors, metadataHydrators, gov, firstImageDeriver(imageDerivers), job, req)
	}
}

// HandlerWithSourceHealth wraps a scan jobs.Handler with source-reachability
// tracking and exponential retry backoff (CORE-4556). Each scan job's root
// path is used as the source ID in tracker. When tracker is nil, inner is
// returned unchanged.
func HandlerWithSourceHealth(inner jobs.Handler, tracker *sourcehealth.Tracker) jobs.Handler {
	if tracker == nil {
		return inner
	}
	return func(ctx context.Context, job store.Job) (jobs.Result, error) {
		req, err := requestFromJobPayload(job.Payload)
		if err != nil {
			return inner(ctx, job)
		}
		if !tracker.ShouldRetry(req.Root) {
			return jobs.Result{RunAfter: tracker.Status(req.Root).NextRetry}, jobs.ErrYielded
		}
		if err := checkScanRootReadable(req.Root); err != nil {
			tracker.Record(req.Root, false)
			return inner(ctx, job)
		}
		tracker.Record(req.Root, true)
		return inner(ctx, job)
	}
}

// JobLibraryDeleted reports whether a scan job's Library is gone or in the
// trash. The registered handler checks it before playback admission and the
// post-scan follow-ups, so a scan queued before its Library was deleted
// completes without work or side effects (CORE-1279).
func JobLibraryDeleted(ctx context.Context, st *store.Store, job store.Job) (bool, error) {
	req, err := requestFromJobPayload(job.Payload)
	if err != nil {
		return false, err
	}
	live, err := st.LibraryLive(ctx, req.LibraryID)
	return !live, err
}

// JobLibraryID names the Library a scan job walks, read from its payload.
func JobLibraryID(job store.Job) (store.LibraryID, error) {
	req, err := requestFromJobPayload(job.Payload)
	return req.LibraryID, err
}

// Scan walks a Library root and imports regular files by content fingerprint.
func Scan(ctx context.Context, st *store.Store, prober Prober, grabber FrameGrabber, parsers map[string]FilenameParser, interactiveSidecarExts []string, identifier Identifier, req Request) (Result, error) {
	return ScanWithLocalExtractors(ctx, st, prober, grabber, parsers, interactiveSidecarExts, identifier, nil, req)
}

// ScanWithLocalExtractors is Scan plus the LocalExtractor seam; see
// HandlerWithLocalExtractors.
func ScanWithLocalExtractors(ctx context.Context, st *store.Store, prober Prober, grabber FrameGrabber, parsers map[string]FilenameParser, interactiveSidecarExts []string, identifier Identifier, localExtractors map[string][]LocalExtractor, req Request) (Result, error) {
	return ScanWithMetadataHydration(ctx, st, prober, grabber, parsers, interactiveSidecarExts, identifier, localExtractors, nil, req)
}

// ScanWithMetadataHydration is ScanWithLocalExtractors plus the plugin-neutral
// local metadata hook; see HandlerWithMetadataHydration.
func ScanWithMetadataHydration(ctx context.Context, st *store.Store, prober Prober, grabber FrameGrabber, parsers map[string]FilenameParser, interactiveSidecarExts []string, identifier Identifier, localExtractors map[string][]LocalExtractor, metadataHydrators map[string]MetadataHydrator, req Request) (Result, error) {
	return ScanWithWorkerGovernor(ctx, st, prober, grabber, parsers, interactiveSidecarExts, identifier, localExtractors, metadataHydrators, nil, req)
}

// ScanWithWorkerGovernor is ScanWithMetadataHydration plus the worker-pool
// governor seam; see HandlerWithWorkerGovernor.
func ScanWithWorkerGovernor(ctx context.Context, st *store.Store, prober Prober, grabber FrameGrabber, parsers map[string]FilenameParser, interactiveSidecarExts []string, identifier Identifier, localExtractors map[string][]LocalExtractor, metadataHydrators map[string]MetadataHydrator, gov WorkerGovernor, req Request, imageDerivers ...ImageDeriver) (Result, error) {
	if st == nil {
		return Result{}, errors.New("store is required")
	}
	if req.LibraryID == "" {
		return Result{}, errors.New("library ID is required")
	}
	if req.Root == "" {
		return Result{}, errors.New("scan root is required")
	}

	tally := newIdentifyTally(nil)
	result, err := scanFromCheckpoint(withIdentifyTally(ctx, tally), st, prober, grabber, parsers, interactiveSidecarExts, identifier, localExtractors, metadataHydrators, gov, firstImageDeriver(imageDerivers), req, jobCheckpoint{}, time.Now().UTC(), nil)
	if err != nil {
		return result, err
	}
	result.Unidentified = tally.snapshot()
	logIdentifyOutcomes(ctx, req.LibraryID, result.Unidentified)
	return result, nil
}

func firstImageDeriver(derivers []ImageDeriver) ImageDeriver {
	if len(derivers) == 0 {
		return nil
	}
	return derivers[0]
}

func runScanJob(ctx context.Context, st *store.Store, prober Prober, grabber FrameGrabber, parsers map[string]FilenameParser, interactiveSidecarExts []string, identifier Identifier, localExtractors map[string][]LocalExtractor, metadataHydrators map[string]MetadataHydrator, gov WorkerGovernor, imageDeriver ImageDeriver, job store.Job, req Request) (jobs.Result, error) {
	checkpoint, err := checkpointFromJob(job.Checkpoint)
	if err != nil {
		return jobs.Result{}, err
	}
	// A scan queued before its Library was deleted, or resumed after, has
	// nothing to import into: it completes without work rather than walking
	// a folder no live Library owns (CORE-1279).
	live, err := st.LibraryLive(ctx, req.LibraryID)
	if err != nil {
		return jobs.Result{}, err
	}
	if !live {
		return jobs.Result{}, nil
	}
	// A Library folder that is gone or unreadable fails the job before any
	// work, every time it is claimed: the walk would only skip it file by file
	// and the job would keep coming back. The job records why, so the Console
	// can name the folder that needs attention (CORE-2309).
	if rootErr := checkScanRootReadable(req.Root); rootErr != nil {
		if eventErr := appendScanRootUnavailable(ctx, st, job.ID, req, rootErr); eventErr != nil {
			return jobs.Result{}, errors.Join(rootErr, eventErr)
		}
		return jobs.Result{}, rootErr
	}
	scanStarted := job.StartedAt
	if scanStarted.IsZero() {
		scanStarted = time.Now().UTC()
	}
	var latest []byte
	filesThisRun := 0
	var lastCheckpointWrite time.Time
	writtenCounts := checkpoint.counts()
	const checkpointWriteEvery = 25
	const checkpointWriteInterval = 2 * time.Second
	// The budget counts from the run's first checkpoint, not from the claim:
	// a resumed run walks the whole tree up to its checkpoint again before it
	// reaches new work, and on a large slow share that walk alone outlasted
	// the budget, so every run yielded at its first checkpoint and a scan
	// advanced by a few files per attempt (CORE-2353).
	// Always re-read the live Library policy on each job claim so disabling
	// FollowExternalSymlinks revokes access even for a scan queued or resumed
	// while it was enabled (CORE-5153).
	liveFollow, err := st.LibraryFollowExternalSymlinks(ctx, req.LibraryID)
	if err != nil {
		return jobs.Result{}, err
	}
	req.FollowExternalSymlinks = liveFollow
	var workStarted time.Time
	tally := newIdentifyTally(checkpoint.Unidentified)
	result, err := scanFromCheckpoint(withIdentifyTally(ctx, tally), st, prober, grabber, parsers, interactiveSidecarExts, identifier, localExtractors, metadataHydrators, gov, imageDeriver, req, checkpoint, scanStarted, func(checkpoint jobCheckpoint, progress store.JobProgress) error {
		checkpoint.Unidentified = tally.snapshotExcluding(checkpoint.rewalked)
		data, err := marshalScanCheckpoint(checkpoint)
		if err != nil {
			return err
		}
		latest = data
		filesThisRun++
		now := scanJobClock()
		if workStarted.IsZero() {
			workStarted = now
		}
		yielding := filesThisRun >= scanJobFileBatchSize || now.Sub(workStarted) >= scanJobRunBudget
		// A file that moved a summary count is saved at once: after a crash it
		// replays as unchanged and would never be counted again.
		counts := checkpoint.counts()
		if checkpoint.mustSave || counts != writtenCounts || filesThisRun == 1 || yielding || filesThisRun%checkpointWriteEvery == 0 || now.Sub(lastCheckpointWrite) >= checkpointWriteInterval {
			if err := st.UpdateJobCheckpoint(ctx, job.ID, job.LeaseOwner, data, progress, time.Now().UTC()); err != nil {
				return err
			}
			lastCheckpointWrite = now
			writtenCounts = counts
		}
		if yielding {
			return jobs.ErrYielded
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, jobs.ErrYielded) {
			return jobs.Result{Checkpoint: latest}, jobs.ErrYielded
		}
		if stoppedByContext(ctx, err) {
			if result.interrupted != nil {
				interrupted := *result.interrupted
				interrupted.Unidentified = tally.snapshotExcluding(interrupted.rewalked)
				latest, _ = marshalScanCheckpoint(interrupted)
			} else if len(latest) == 0 {
				latest, _ = marshalScanCheckpoint(checkpoint)
			}
			return jobs.Result{Checkpoint: latest, RunAfter: time.Now().UTC()}, jobs.ErrYielded
		}
		return jobs.Result{}, err
	}
	result.Unidentified = tally.snapshot()
	return finishScanJob(ctx, st, job, req.LibraryID, result, identifier)
}

type scanCompletionStore interface {
	AppendJobEvent(context.Context, store.JobID, string, []byte, time.Time) error
	UpdateJobCheckpoint(context.Context, store.JobID, string, []byte, store.JobProgress, time.Time) error
}

func finishScanJob(ctx context.Context, st scanCompletionStore, job store.Job, libraryID store.LibraryID, result Result, identifier Identifier) (jobs.Result, error) {
	complete := result.checkpoint("complete")
	complete.Unidentified = result.Unidentified
	data, err := marshalScanCheckpoint(complete)
	if err != nil {
		return jobs.Result{}, err
	}
	if err := appendScanSummary(ctx, st, job.ID, result); err != nil {
		return scanCompletionError(ctx, data, err)
	}
	logIdentifyOutcomes(ctx, libraryID, result.Unidentified)
	err = st.UpdateJobCheckpoint(ctx, job.ID, job.LeaseOwner, data, store.JobProgress{
		Current: int64(result.FilesSeen),
		Total:   int64(result.totalFiles),
		Unit:    "files",
		Message: missingCredentialsMessage(result.MissingCredentials, identifier) + unidentifiableMessage(result.Unidentified),
	}, time.Now().UTC())
	if err != nil {
		return scanCompletionError(ctx, data, err)
	}
	return jobs.Result{}, nil
}

// A canceled SQLite write may return SQLITE_INTERRUPT instead of ctx.Err().
// Yield the completed walk for either final write, without masking lease loss
// or unrelated errors that happened to coincide with cancellation.
func scanCompletionError(ctx context.Context, data []byte, err error) (jobs.Result, error) {
	const sqliteInterrupt = 9
	var driver interface{ Code() int }
	if ctx.Err() != nil && !errors.Is(err, jobs.ErrLeaseLost) &&
		(errors.Is(err, ctx.Err()) || (errors.As(err, &driver) && driver.Code() == sqliteInterrupt)) {
		return jobs.Result{Checkpoint: data}, jobs.ErrYielded
	}
	return jobs.Result{Checkpoint: data}, err
}

// ScanRootUnavailableEvent is the job event type a scan job records when its
// Library folder cannot be scanned (CORE-2309). Its payload is a
// ScanRootUnavailable.
const ScanRootUnavailableEvent = "scan-root-unavailable"

// ScanRootUnavailable names the Library folder a scan could not use and why:
// Reason is "missing" when the folder does not exist or is not a folder, and
// "unreadable" when it exists but cannot be listed.
type ScanRootUnavailable struct {
	LibraryID string `json:"libraryID"`
	Root      string `json:"root"`
	Reason    string `json:"reason"`
}

func appendScanRootUnavailable(ctx context.Context, st *store.Store, id store.JobID, req Request, rootErr error) error {
	reason := "unreadable"
	if errors.Is(rootErr, fs.ErrNotExist) {
		reason = "missing"
	} else if info, err := os.Stat(req.Root); err == nil && !info.IsDir() {
		reason = "missing"
	}
	payload, err := json.Marshal(ScanRootUnavailable{LibraryID: string(req.LibraryID), Root: req.Root, Reason: reason})
	if err != nil {
		return err
	}
	return st.AppendJobEvent(ctx, id, ScanRootUnavailableEvent, payload, time.Now().UTC())
}

// ScanSummaryEvent is the job event type a completed scan job records with
// its ScanSummary payload (CORE-2040).
const ScanSummaryEvent = "scan-summary"

// ScanSummary is what a completed scan did: files checked, catalogued for the
// first time, re-read because they changed on disk and marked missing, and
// items left in the Unmatched queue. ModifiedInPlace counts the changed files
// whose new bytes kept their path's Media (a re-tag or remux, CORE-0369); each
// is also in Changed.
type ScanSummary struct {
	FilesChecked    int `json:"filesChecked"`
	Added           int `json:"added"`
	Changed         int `json:"changed"`
	ModifiedInPlace int `json:"modifiedInPlace"`
	Missing         int `json:"missing"`
	Unmatched       int `json:"unmatched"`
	// Dropped counts sample and undersized video files left out (CORE-0364).
	Dropped int `json:"dropped,omitempty"`
}

func appendScanSummary(ctx context.Context, st scanCompletionStore, id store.JobID, result Result) error {
	payload, err := json.Marshal(ScanSummary{
		FilesChecked:    result.FilesSeen,
		Added:           result.FilesAdded,
		Changed:         result.FilesChanged,
		ModifiedInPlace: result.FilesModifiedInPlace,
		Missing:         result.FilesMissing,
		Unmatched:       result.MediaUnmatched,
		Dropped:         result.FilesDropped,
	})
	if err != nil {
		return err
	}
	return st.AppendJobEvent(ctx, id, ScanSummaryEvent, payload, time.Now().UTC())
}
