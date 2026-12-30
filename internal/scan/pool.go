package scan

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"reflect"
	"sync"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
)

// WorkerGovernor is scan's slice of the resource governor (interface at the
// consumer, ADR-0016): GenerationWorkers sizes the fingerprint/probe worker
// pool exactly like ADR-0013 §2 sizes background generation, so the scan
// pipeline can never out-fan the operator's worker budget on weak hardware.
// *governor.Governor satisfies it; a nil WorkerGovernor
// keeps the historical fully-sequential single-worker walk.
type WorkerGovernor interface {
	GenerationWorkers() int
}

// ImageDeriver completes the required still-image artwork after the ordered
// import has established the canonical Media ID. Implementations must be
// idempotent and return promptly when ctx is canceled: a resumed scan may
// safely call it again for the same fingerprint, while cancellation drains
// every owned derivation goroutine before returning.
type ImageDeriver interface {
	DeriveImage(ctx context.Context, id store.MediaID, path, fingerprint string) error
}

// scanWorkers resolves the pool size from the governor seam, clamped to at
// least 1 so a zero/negative configuration can never wedge the scan.
func scanWorkers(gov WorkerGovernor) int {
	if gov == nil {
		return 1
	}
	if workers := gov.GenerationWorkers(); workers > 1 {
		return workers
	}
	return 1
}

// workerTask carries one admitted file through the bounded worker pool. The
// producer (the WalkDir goroutine) fills path/info; one pool worker fills the
// expensive per-file results (fast-path lookup, content hash, OSHash, probe,
// perceptual hash — everything side-effect-free); the consumer reads tasks
// strictly in walk order, so every store WRITE and all order-sensitive state
// (part grouping, checkpoints, progress) stays exactly as sequential.
//
// Memory ceiling: the pool holds at most workers tasks in flight plus a
// workers-sized ordered buffer plus the one task being consumed — O(workers)
// tasks outstanding, each carrying O(1) metadata (the probe's stream
// inventory, two hash strings). The heavy allocations inside hashing and
// frame-grabbing are per-worker transients, so peak memory is bounded by the
// governor's worker budget, never by library size.
type workerTask struct {
	path         string
	scanRoot     string
	approvedDirs *approvedScanDirs
	info         fileStat
	dropped      bool

	// Filled by the worker; the consumer must not read them before done closes.
	stored        store.StoredFingerprint
	fastPath      bool
	relinkFrom    string // the old path of the row this moved file takes over (CORE-0701)
	relinked      bool   // the consumer moved that row to this path
	fingerprint   string
	oshash        string
	probe         probeOutcome
	phash         string
	deferTagRead  bool // only the ordered consumer knows whether directory preflight will probe this path
	damagedText   bool // the stored tag text holds U+FFFD and was not read again yet (CORE-5044)
	local         []LocalMetadata
	localClean    bool
	localEligible bool
	err           error
	done          chan struct{}
}

// fileStat is the slice of fs.FileInfo the pipeline needs (size, mtime and
// file-system identity), captured at admit time so tasks never hold a live
// DirEntry.
type fileStat struct {
	size     int64
	modTime  time.Time
	identity store.FileIdentity
}

// probeOutcome is one file's probe result as the worker observed it. succeeded
// mirrors the sequential probeSucceeded flag: false means a nil Prober, an
// image (never probed, ADR-0043), or a failed probe — all of which degrade to
// path-derived metadata exactly as before.
type probeOutcome struct {
	succeeded bool
	hasVideo  bool
	hasAudio  bool
	value     ffmpeg.Probe
}

// fill computes the expensive, side-effect-free per-file work: the fast-path
// fingerprint lookup (ADR-0009 identity preserved — an unchanged triple still
// performs ZERO hashes and ZERO probes), then for changed/new files the
// sampled fingerprint, the OSHash, the bounded probe, and the perceptual
// hash. Store access here is read-only; the store serializes it internally
// (one write connection, ADR-0011 §1), so concurrent fills are safe alongside
// the consumer's ordered writes.
func (t *workerTask) fill(ctx context.Context, libraryID store.LibraryID, st *store.Store, prober Prober, grabber FrameGrabber, legacyReservations func() (map[string][]store.StoredFingerprint, error), refreshTags bool) {
	stored, err := st.MediaFileFingerprintByPath(ctx, t.path)
	if err != nil {
		t.err = err
		return
	}
	t.stored = stored
	t.relinkFrom = ""
	// The stored mtime is millisecond-resolution (the store truncates on
	// write), so compare at the same granularity — a file mtime carries
	// sub-millisecond precision that would otherwise never match.
	modTimeMS := t.info.modTime.UTC().Truncate(time.Millisecond)
	libStored := stored
	if !stored.OK {
		var err error
		libStored, err = st.MediaFileFingerprintInLibrary(ctx, libraryID, t.path)
		if err != nil {
			t.err = err
			return
		}
	}
	statMatches := storedStatMatches(libStored, t.info.size, modTimeMS)
	// The copy's own stat can be unchanged while the primary disappears.
	// Verify and probe the new primary before committing its path-derived tags.
	if statMatches && libStored.FromCopy && refreshTags {
		primary, err := st.LiveFingerprintPath(ctx, libraryID, libStored.ContentFingerprint)
		if err != nil {
			t.err = err
			return
		}
		roots, rootErr := libraryRootsWithFallback(ctx, st, libraryID, t.scanRoot)
		if rootErr != nil {
			t.err = rootErr
			return
		}
		f, openErr := openRegularScanFileInRoots(roots, t.approvedDirs, primary)
		if openErr == nil {
			_ = f.Close()
			statMatches = true
		} else {
			statMatches = false
		}
	}
	// Size and mtime alone are reused only while the recorded device, inode
	// and ctime still match: a replacement written with the same size and
	// mtime has another inode or ctime (CORE-0701). Without a recorded or
	// observable identity the triple decides as before.
	t.fastPath = stored.OK && statMatches && stored.Identity.Unchanged(t.info.identity)
	if t.fastPath {
		return
	}
	moved, err := t.movedFile(ctx, libraryID, st, libStored, modTimeMS)
	if err != nil {
		t.err = err
		return
	}
	reservations, err := legacyReservations()
	if err != nil {
		t.err = errors.Join(errCatalogLookup, err)
		return
	}
	fingerprint, err := hashScanFileInRoot(ctx, t.scanRoot, t.approvedDirs, t.path, t.legacyComparison(ctx, libStored, reservations[t.path]))
	if err != nil {
		t.err = err
		return
	}
	t.fingerprint = fingerprint
	switch {
	case statMatches && fingerprint == stored.ContentFingerprint:
		// Only the identity changed (a chmod, a hard link, or a remount that
		// renumbered an unstable inode) and the bytes still match, so the row
		// stays and the scan records the new identity.
		t.fastPath = true
		return
	case !t.stored.OK && fingerprint == libStored.ContentFingerprint && statMatches:
		// Encrypted media_file rows are intentionally omitted from the global
		// plain path lookup so rename-over detection still re-verifies bytes;
		// once the file's fingerprint is confirmed unchanged, promote it to the
		// fast path before probing or frame grabbing so we don't re-extract
		// metadata.
		t.stored = libStored
		t.fastPath = true
		return
	case moved.Stored.OK && fingerprint == moved.Stored.ContentFingerprint:
		// The renamed or moved file keeps its row, Media and metadata: the
		// consumer relinks the row to this path before importing, instead of
		// adding new Media. The file is still probed and imported in full, as
		// any file at a new path is, so path-tracking metadata sees the move.
		t.relinkFrom = moved.Path
	}
	oshash, err := osHashInRoot(t.scanRoot, t.approvedDirs, t.path)
	if err != nil {
		t.err = err
		return
	}
	t.oshash = oshash
	t.probeFile(ctx, prober)
	if imageClassForPath(t.path) {
		t.hashImage(ctx)
	} else if grabber != nil && t.probe.hasVideo {
		// Best-effort, like the probe fallback: a failed grab (no FFmpeg,
		// corrupt frame) leaves phash empty for a later scan — the store never
		// overwrites a stored phash with "".
		if phash, phashErr := pHashInRoot(ctx, t.scanRoot, t.approvedDirs, grabber, t.path, t.probe.value.DurationSeconds); phashErr == nil {
			t.phash = phash
		} else {
			slog.Debug("scan: perceptual hash failed", "path", t.path, "error", phashErr.Error())
		}
	}
}

// storedStatMatches reports whether stored was recorded for a file with this
// size and millisecond mtime.
func storedStatMatches(stored store.StoredFingerprint, size int64, modTimeMS time.Time) bool {
	return stored.OK &&
		stored.ContentFingerprint != "" &&
		stored.SizeBytes == size &&
		!stored.ModTime.IsZero() &&
		stored.ModTime.Equal(modTimeMS)
}

// movedFile finds the row a renamed or moved file left behind: a file at a
// path without a row of its own whose device and inode match exactly one row
// recorded with the same size and mtime, and whose old path is gone. A file
// still at the old path is a hard link or a replacement, not a move. The
// caller relinks only once the bytes hash to that row's fingerprint
// (CORE-0701).
func (t *workerTask) movedFile(ctx context.Context, libraryID store.LibraryID, st *store.Store, libStored store.StoredFingerprint, modTimeMS time.Time) (store.MovedMediaFile, error) {
	if libStored.OK || !t.info.identity.Known() {
		return store.MovedMediaFile{}, nil
	}
	moved, err := st.MovedMediaFileByIdentity(ctx, libraryID, t.path, t.info.identity)
	if err != nil || !moved.Stored.OK || !storedStatMatches(moved.Stored, t.info.size, modTimeMS) {
		return store.MovedMediaFile{}, err
	}
	if _, err := os.Lstat(moved.Path); !errors.Is(err, fs.ErrNotExist) {
		return store.MovedMediaFile{}, nil
	}
	return moved, nil
}

// hashImage fills phash from a still image's own pixels in pure Go, no FFmpeg
// needed (CORE-0308); an undecodable container leaves it empty.
func (t *workerTask) hashImage(ctx context.Context) {
	if phash, err := imagePHashInRoot(ctx, t.scanRoot, t.approvedDirs, t.path); err == nil {
		t.phash = phash
	} else {
		slog.Debug("scan: image perceptual hash failed", "path", t.path, "error", err.Error())
	}
}

// Fingerprint reads share a slot across all scan runs, including the legacy
// comparison. Keep it until the reader closes and leave probes outside it.
var scanHashSlot = make(chan struct{}, 1)

// onScanHashWait lets a test observe a worker finding the hash slot occupied.
var onScanHashWait func(path string)

func hashScanFile(ctx context.Context, path string, check store.SampleFingerprintCheck) (string, error) {
	return hashScanFileInRoot(ctx, "", nil, path, check)
}

func hashScanFileInRoot(ctx context.Context, rootDir string, approved *approvedScanDirs, path string, check store.SampleFingerprintCheck) (string, error) {
	if rootDir == "" {
		return hashScanFileWithOpener(ctx, path, check, nil)
	}
	return hashScanFileWithOpener(ctx, path, check, func() (store.SampleFile, error) {
		return openRegularScanFileInRoot(rootDir, approved, path)
	})
}

func hashScanFileInRoots(ctx context.Context, roots []string, approved *approvedScanDirs, path string, check store.SampleFingerprintCheck) (string, error) {
	return hashScanFileWithOpener(ctx, path, check, func() (store.SampleFile, error) {
		return openRegularScanFileInRoots(roots, approved, path)
	})
}

func hashScanFileWithOpener(ctx context.Context, path string, check store.SampleFingerprintCheck, open func() (store.SampleFile, error)) (string, error) {
	done := ctx.Done()
	select {
	case scanHashSlot <- struct{}{}:
	case <-done:
		return "", ctx.Err()
	default:
		if onScanHashWait != nil {
			onScanHashWait(path)
		}
		select {
		case scanHashSlot <- struct{}{}:
		case <-done:
			return "", ctx.Err()
		}
	}
	defer func() { <-scanHashSlot }()
	var (
		fingerprint string
		err         error
	)
	if open != nil && reflect.ValueOf(sampleScanFile).Pointer() == reflect.ValueOf(store.SampleMediaFileContentChecked).Pointer() {
		fingerprint, err = store.SampleMediaFileContentFrom(ctx, path, open, check)
	} else {
		fingerprint, err = sampleScanFile(ctx, path, check)
	}
	if err != nil && ctx.Err() == nil {
		slog.Warn("scan: file sample could not be verified", "path", path, "error", err.Error())
		return "", errUnstableSample
	}
	return fingerprint, err
}

// probeFile probes a non-image file, leaving t.probe unset when there is no
// prober or the probe fails.
func (t *workerTask) probeFile(ctx context.Context, prober Prober) {
	if prober == nil || imageClassForPath(t.path) {
		return
	}
	// Re-verify root confinement immediately before ffprobe execve; a small
	// check-to-execve residual window remains because cross-platform ffprobe
	// accepts a filesystem path rather than a Go file descriptor.
	if t.scanRoot != "" {
		f, err := openRegularScanFileInRoot(t.scanRoot, t.approvedDirs, t.path)
		if err != nil {
			slog.Warn("scan: probe refused outside approved root", "path", t.path, "error", err.Error())
			return
		}
		_ = f.Close()
	}
	probeCtx, probeCancel := context.WithTimeout(ctx, probeTimeout)
	probe, probeErr := prober.Probe(probeCtx, t.path)
	probeCancel()
	if probeErr == nil {
		t.probe = probeOutcome{
			succeeded: true,
			hasVideo:  probe.HasVideo,
			hasAudio:  probe.AudioCodec != "",
			value:     probe,
		}
	}
}

// runScanPipeline walks root and fans admitted files across a bounded worker
// pool: the walk goroutine admits files in order and feeds
// both an unbuffered work channel (workers pull and fill) and a workers-sized
// ordered channel; the calling goroutine consumes the ordered channel, waiting
// on each task's done gate, so consume runs strictly in walk order no matter
// how workers interleave. Control errors from consume (context cancellation,
// the checkpoint-batch yield) stop the pipeline: the shared pipeline context
// is cancelled, the walk unwinds, the remaining ordered tasks are drained
// (their fills are side-effect-free, so discarding them is safe — resume
// re-does them from the checkpoint), and all workers are joined before the
// control error is returned.
// Per-file errors are handled by skipOrPropagate exactly like the sequential
// walk: logged and skipped.
func runScanPipeline(
	ctx context.Context,
	root string,
	ignores *scanIgnores,
	workers int,
	admit func(string, fs.DirEntry, error) (*workerTask, error),
	fill func(context.Context, *workerTask),
	consume func(*workerTask) error,
	skipOrPropagate func(string, error) error,
) error {
	return runScanPipelineWithSymlinks(ctx, root, false, ignores, workers, admit, fill, consume, skipOrPropagate)
}

func runScanPipelineWithSymlinks(
	ctx context.Context,
	root string,
	followExternalSymlinks bool,
	ignores *scanIgnores,
	workers int,
	admit func(string, fs.DirEntry, error) (*workerTask, error),
	fill func(context.Context, *workerTask),
	consume func(*workerTask) error,
	skipOrPropagate func(string, error) error,
) error {
	pipeCtx, stop := context.WithCancel(ctx)
	defer stop()

	work := make(chan *workerTask)
	// The ordered buffer is the pool's memory ceiling (O(workers) outstanding
	// tasks; see workerTask): sized to the worker count so the walk can keep
	// every worker fed without unbounded read-ahead of a huge library.
	ordered := make(chan *workerTask, workers)

	var workerWG sync.WaitGroup
	workerWG.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer workerWG.Done()
			for t := range work {
				fill(pipeCtx, t)
				close(t.done)
			}
		}()
	}

	walkDone := make(chan error, 1)
	if ignores == nil {
		localIgnores := newScanIgnores(root)
		ignores = &localIgnores
	}
	go func() {
		defer close(ordered)
		defer close(work)
		walkDone <- walkScanTreeWithIgnores(root, followExternalSymlinks, ignores, func(path string, entry fs.DirEntry, walkErr error) error {
			if err := pipeCtx.Err(); err != nil {
				return err
			}
			if walkErr == nil {
				if skip, skipErr := ignores.skip(path, entry); skip {
					return skipErr
				}
			}
			t, admitErr := admit(path, entry, walkErr)
			if admitErr != nil {
				return skipOrPropagate(path, admitErr)
			}
			if t == nil {
				return pipeCtx.Err()
			}
			// work first, then ordered: every task the consumer waits on is
			// guaranteed to reach a worker, so its done gate always closes.
			select {
			case work <- t:
			case <-pipeCtx.Done():
				return pipeCtx.Err()
			}
			select {
			case ordered <- t:
			case <-pipeCtx.Done():
				return pipeCtx.Err()
			}
			return pipeCtx.Err()
		})
	}()

	var consumeErr error
	for t := range ordered {
		<-t.done
		if consumeErr != nil {
			continue // draining: the pipeline is already stopping
		}
		if err := skipOrPropagate(t.path, consume(t)); err != nil {
			consumeErr = err
			stop()
		}
	}
	workerWG.Wait()
	walkErr := <-walkDone
	if consumeErr != nil {
		return consumeErr
	}
	return walkErr
}
