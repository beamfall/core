package scan

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/store"
)

type completedFile struct {
	path        string
	mediaID     store.MediaID
	fingerprint string
	done        chan struct{}
	err         error
}

func (s *scanWalkState) completeFirst() error {
	// The file stays pending until its derivation succeeds, so a scan stopped
	// while waiting still carries it in the resume checkpoint.
	completed := s.pendingCompletions[0]
	select {
	case <-completed.done:
	case <-s.ctx.Done():
		return s.ctx.Err()
	}
	if completed.err != nil {
		return fmt.Errorf("%w: %w", errImageDerivation, completed.err)
	}
	s.pendingCompletions = s.pendingCompletions[1:]
	if completed.fingerprint != "" {
		if s.completedFingerprints == nil {
			s.completedFingerprints = map[string]store.MediaID{}
		}
		s.completedFingerprints[completed.fingerprint] = completed.mediaID
	}
	s.result.FilesSeen++
	tally := s.applyTally(completed.path)
	delete(s.relinkedCounted, completed.path)
	s.result.Files = append(s.result.Files, ImportedFile{
		Path:               completed.path,
		MediaID:            completed.mediaID,
		ContentFingerprint: completed.fingerprint,
	})
	// A file completed while parts are still pending (an image between
	// numbered parts) must not move the resume checkpoint onto or past the
	// first pending part: a resume from there would re-walk only the later
	// parts and catalogue them as a group of their own (CORE-1837).
	held := len(s.pendingParts) != 0 && compareWalkOrder(s.req.Root, completed.path, s.pendingParts[0].imported.Path) >= 0
	if !held {
		s.result.LastPath = completed.path
	}
	newMedia := !s.result.seenMedia[completed.mediaID]
	if newMedia {
		s.result.seenMedia[completed.mediaID] = true
		s.result.MediaImported++
		if s.result.versionMedia[completed.mediaID] || slices.ContainsFunc(s.pendingCompletions, func(pending *completedFile) bool { return pending.mediaID == completed.mediaID }) {
			s.noteGroupMedia(completed.mediaID)
		}
	}
	if held {
		s.held = append(s.held, heldCompletion{path: completed.path, mediaID: completed.mediaID, fingerprint: completed.fingerprint, tally: tally, newMedia: newMedia})
	}
	// A held completion reports no progress: each report counts toward the
	// job's batch, and a batch that yields with the checkpoint held would
	// resume onto the same files and yield again, forever, once a pending
	// group is followed by a batch's worth of images.
	if s.progress != nil && !held {
		return s.progress(s.resumeCheckpoint(), store.JobProgress{
			Current: int64(s.result.FilesSeen),
			Total:   int64(s.result.totalFiles),
			Unit:    "files",
			Message: "Scanning",
		})
	}
	return nil
}

// keepCountedMediaBeforeMove runs before the walk imports bytes at path that
// its own file row does not hold. The catalog keeps one file row per content
// fingerprint, so the import moves the row of any other file with the same
// bytes to path, and with it the only trace that the other file was walked.
// When this job already counted that file's Media, the Media goes into the
// checkpoint's GroupMedia, and a job that reports progress saves the
// checkpoint before the move: a job that resumes from it, even after a crash,
// then counts the Media once (CORE-2197).
func (s *scanWalkState) keepCountedMediaBeforeMove(path, fingerprint string) error {
	mediaID, ok := s.completedFingerprints[fingerprint]
	if !ok {
		var err error
		if mediaID, err = s.countedInEarlierPass(path, fingerprint); err != nil || mediaID == "" {
			return err
		}
	}
	if s.result.groupMedia[mediaID] {
		return nil
	}
	s.result.seenMedia[mediaID] = true
	s.noteGroupMedia(mediaID)
	if s.progress == nil {
		return nil
	}
	// A Media counted only by a held completion leaves the checkpoint, which
	// re-walks that file. Saving it would change nothing yet count toward the
	// job's yield batch, and a run of such files would yield onto the same
	// checkpoint forever.
	checkpoint := s.resumeCheckpoint()
	if !slices.Contains(checkpoint.GroupMedia, string(mediaID)) {
		return nil
	}
	// A batched write would leave the move unrecorded.
	checkpoint.mustSave = true
	return s.progress(checkpoint, store.JobProgress{
		Current: int64(s.result.FilesSeen),
		Total:   int64(s.result.totalFiles),
		Unit:    "files",
		Message: "Scanning",
	})
}

// countedInEarlierPass returns the Media an earlier pass of this job already
// counted for the bytes a resumed walk is about to import at path, or "". A
// row with those bytes at another path under the root, at or before the
// resume point and seen since the scan started, is a file an earlier pass
// completed and counted. Only a resumed walk asks the store.
func (s *scanWalkState) countedInEarlierPass(path, fingerprint string) (store.MediaID, error) {
	resumeAt := s.checkpoint.LastPath
	if resumeAt == "" {
		return "", nil
	}
	mediaID, ok, err := s.st.MediaFileExistsByFingerprint(s.ctx, fingerprint)
	if err != nil || !ok || s.result.groupMedia[mediaID] {
		return "", err
	}
	files, err := s.st.MediaFilesForMedia(s.ctx, mediaID, store.LibraryFilter{AllLibraries: true})
	if err != nil {
		return "", err
	}
	root := filepath.Clean(s.req.Root)
	prefix := rootPrefix(root)
	cutoff := s.scanStarted.UnixMilli()
	for _, file := range files {
		if file.ContentFingerprint != fingerprint || file.Path == path || !strings.HasPrefix(file.Path, prefix) {
			continue
		}
		if file.LastSeenAt.UnixMilli() >= cutoff && compareWalkOrder(root, file.Path, resumeAt) <= 0 {
			return mediaID, nil
		}
	}
	return "", nil
}

// noteGroupMedia records a Media of several files counted in MediaImported,
// so a resumed scan that walks its other files does not count it again.
func (s *scanWalkState) noteGroupMedia(mediaID store.MediaID) {
	if s.result.groupMedia == nil {
		s.result.groupMedia = map[store.MediaID]bool{}
	}
	s.result.groupMedia[mediaID] = true
}

// completePending completes every queued file, in order.
func (s *scanWalkState) completePending() error {
	for len(s.pendingCompletions) > 0 {
		if err := s.completeFirst(); err != nil {
			return err
		}
	}
	return nil
}

// fileTally is what a scan did to one file, for the scan summary (CORE-2040).
type fileTally struct {
	added, changed, unmatched bool
	// replaced is the Media the path held under other bytes before this scan
	// re-read it; modifiedInPlace records that the import kept it (CORE-0369).
	replaced        store.MediaID
	modifiedInPlace bool
	// fingerprint is the bytes the scan read at the path (recountedOnResume).
	fingerprint string
}

// heldCompletion is a file completed while the resume point was held below a
// pending part group: a resume from there walks it again.
type heldCompletion struct {
	path        string
	mediaID     store.MediaID
	fingerprint string
	tally       fileTally
	newMedia    bool
}

// releaseHeld moves the resume point past the held completions once no part
// group holds it back any more.
func (s *scanWalkState) releaseHeld() {
	for _, held := range s.held {
		if compareWalkOrder(s.req.Root, held.path, s.result.LastPath) > 0 {
			s.result.LastPath = held.path
		}
	}
	s.held = nil
}

// dropTallies forgets the files a scan skipped without cataloguing them.
func (s *scanWalkState) dropTallies(paths ...string) {
	for _, path := range paths {
		delete(s.tallies, path)
	}
}

// dropFailedImport forgets a file whose import failed, unless a cancel stopped
// it after its row was relinked: the resume will not count that file.
func (s *scanWalkState) dropFailedImport(path string, err error) {
	if s.relinked[path] && stoppedByContext(s.ctx, err) {
		return
	}
	s.dropTallies(path)
}

// noteFile records what the scan did to path. The counts reach the result
// only when the file completes (applyTally), so a yielded scan's checkpoint
// counts only the files it will not walk again.
func (s *scanWalkState) noteFile(path string, note func(*fileTally)) {
	if s.tallies == nil {
		s.tallies = map[string]fileTally{}
	}
	tally := s.tallies[path]
	note(&tally)
	s.tallies[path] = tally
}

// resumeCheckpoint is the resume point for the scan so far. A file imported
// but not yet queued (committed), a completion still pending, and each part of
// a group already imported but not yet reported (unreportedParts) are already
// in the catalog, so a resume takes them through the fast path and never
// tallies them again: their added or changed counts ride in the checkpoint
// now, while the result counts them only once they complete. Their unmatched
// counts do not, because the fast path counts a queued item again
// (retryAutoIdentify).
func (s *scanWalkState) resumeCheckpoint() jobCheckpoint {
	checkpoint := s.result.checkpoint("scanning")
	checkpoint.SplitVersionDirs = pendingIDs(s.splitVersionDirs)
	recounted := s.recountedOnResume(checkpoint.LastPath)
	carried := map[string]bool{}
	carry := func(path string) {
		if recounted[path] || carried[path] {
			return
		}
		carried[path] = true
		tally := s.tallies[path]
		if tally.added {
			checkpoint.FilesAdded++
		}
		if tally.changed {
			checkpoint.FilesChanged++
		}
		if tally.modifiedInPlace {
			checkpoint.FilesModifiedInPlace++
		}
	}
	if s.committed != "" {
		carry(s.committed)
	}
	for _, pending := range s.pendingCompletions {
		carry(pending.path)
	}
	// A held completion past the resume point is walked again on resume, so
	// the checkpoint keeps only its added or changed count, as for a pending
	// completion, and not even that when the resume counts it again.
	for _, held := range s.held {
		if compareWalkOrder(s.req.Root, held.path, checkpoint.LastPath) <= 0 {
			continue
		}
		checkpoint.rewalked = append(checkpoint.rewalked, held.path)
		if recounted[held.path] {
			if held.tally.added {
				checkpoint.FilesAdded--
			}
			if held.tally.changed {
				checkpoint.FilesChanged--
			}
			if held.tally.modifiedInPlace {
				checkpoint.FilesModifiedInPlace--
			}
		}
		checkpoint.FilesSeen--
		if held.newMedia {
			checkpoint.MediaImported--
		}
		if held.tally.unmatched {
			checkpoint.MediaUnmatched--
		}
		if held.newMedia {
			checkpoint.GroupMedia = slices.DeleteFunc(checkpoint.GroupMedia, func(id string) bool { return id == string(held.mediaID) })
		}
	}
	for _, path := range s.unreportedParts {
		carry(path)
		// A part ordered before the resume point is never walked again, so
		// the checkpoint counts it as seen too.
		if compareWalkOrder(s.req.Root, path, checkpoint.LastPath) < 0 {
			checkpoint.FilesSeen++
		}
	}
	for path := range s.relinked {
		carry(path)
		if s.tagHydrationMarker != "" && s.tallies[path].added && !recounted[path] {
			checkpoint.RelinkedPaths = append(checkpoint.RelinkedPaths, path)
		}
	}
	for path := range s.relinkedCounted {
		if compareWalkOrder(s.req.Root, path, checkpoint.LastPath) > 0 && !slices.Contains(checkpoint.RelinkedPaths, path) {
			checkpoint.RelinkedPaths = append(checkpoint.RelinkedPaths, path)
		}
	}
	slices.Sort(checkpoint.RelinkedPaths)
	return checkpoint
}

// recountedOnResume returns the files a resume from lastPath walks again and
// counts again. Importing bytes into a media_file row at another path takes
// the row of any earlier file with the same bytes (movedFingerprints): a resume
// that walks that earlier file finds no row at its path and imports and counts
// it again, so the checkpoint must not count it too. A path recorded in
// media_file_copy (copiedPaths) keeps its own copy row and hits the fast path on
// resume, so it is not recounted (CORE-2200, CORE-2775, CORE-4297).
func (s *scanWalkState) recountedOnResume(lastPath string) map[string]bool {
	walkedAgain := map[string][]string{}
	note := func(path, fingerprint string) {
		if fingerprint != "" {
			walkedAgain[fingerprint] = append(walkedAgain[fingerprint], path)
		}
	}
	if s.committed != "" {
		note(s.committed, s.tallies[s.committed].fingerprint)
	}
	for _, pending := range s.pendingCompletions {
		note(pending.path, pending.fingerprint)
	}
	for _, held := range s.held {
		if compareWalkOrder(s.req.Root, held.path, lastPath) > 0 {
			note(held.path, held.fingerprint)
		}
	}
	for _, path := range s.unreportedParts {
		note(path, s.tallies[path].fingerprint)
	}
	recounted := map[string]bool{}
	for fingerprint, paths := range walkedAgain {
		owner := s.movedFingerprints[fingerprint]
		for _, path := range paths {
			if !s.copiedPaths[path] && owner != "" && path != owner {
				recounted[path] = true
			}
		}
	}
	return recounted
}

// stopped ends a scan that failed or yielded. A cancelled scan returns its
// resume point, so the next run still counts the files this one already put
// in the catalog (CORE-2040).
func (s *scanWalkState) stopped(err error) (Result, error) {
	err = s.flushDeferredArtworkOnYield(err)
	if stoppedByContext(s.ctx, err) {
		// The resumed run skips the Media this one finished, so their
		// artwork decisions are written now or lost (CORE-2430).
		s.applyDeferredArtwork()
		checkpoint := s.resumeCheckpoint()
		return Result{interrupted: &checkpoint}, err
	}
	return Result{}, err
}

// stoppedByContext reports whether a scan stopped with err because ctx ended.
// A statement or transaction cut off by a cancel can fail with the database's
// own error instead of the context's, so once ctx has ended any error but the
// job's own yield counts as the cancel: the scan resumes, and an error that
// was real comes back then (CORE-5164).
func stoppedByContext(ctx context.Context, err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	return err != nil && ctx.Err() != nil && !errors.Is(err, jobs.ErrYielded) && !errors.Is(err, jobs.ErrLeaseLost)
}

func (s *scanWalkState) applyTally(path string) fileTally {
	tally, ok := s.tallies[path]
	if !ok {
		return fileTally{}
	}
	delete(s.tallies, path)
	if tally.added {
		s.result.FilesAdded++
	}
	if tally.changed {
		s.result.FilesChanged++
	}
	if tally.modifiedInPlace {
		s.result.FilesModifiedInPlace++
	}
	if tally.unmatched {
		s.result.MediaUnmatched++
	}
	return tally
}

// noteImported records the Media path's import resolved to: a changed file
// that kept the Media its path held under other bytes was modified in place
// (CORE-0369).
func (s *scanWalkState) noteImported(path string, mediaID store.MediaID) {
	if tally, ok := s.tallies[path]; ok && tally.replaced != "" {
		tally.modifiedInPlace = tally.replaced == mediaID
		s.tallies[path] = tally
	}
}

func (s *scanWalkState) queueCompletion(path string, mediaID store.MediaID, fingerprint string, derive bool) error {
	s.noteImported(path, mediaID)
	s.applyLocalArtwork(path, mediaID)
	s.committed = ""
	// Content deduplication can resolve a second file to a Media an earlier
	// file already counted. The checkpoint keeps such a Media, so a resume
	// that walks the second file again does not count it twice (CORE-2197).
	if s.result.seenMedia[mediaID] {
		s.noteGroupMedia(mediaID)
	}
	completed := &completedFile{path: path, mediaID: mediaID, fingerprint: fingerprint, done: make(chan struct{})}
	s.pendingCompletions = append(s.pendingCompletions, completed)
	if derive && s.imageDeriver != nil {
		s.derivativeWG.Add(1)
		go func() {
			defer s.derivativeWG.Done()
			defer close(completed.done)
			if err := s.acquireBudget(s.deriveCtx); err != nil {
				completed.err = err
				return
			}
			defer s.releaseBudget()
			completed.err = s.imageDeriver.DeriveImage(store.WithArtworkOwner(s.deriveCtx, s.req.LibraryID), mediaID, path, fingerprint)
		}()
	} else {
		close(completed.done)
	}
	if len(s.pendingCompletions) >= s.workers {
		return s.completeFirst()
	}
	return nil
}
