package scan

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
)

// A soundtrack does not make a video an audio item. The prober already
// excludes attached pictures from HasVideo. Keep the existing fallback for
// unknown bundles and files without conclusive stream evidence.
func (s *scanWalkState) excludesStreams(video, audio bool) bool {
	if len(s.mediaClasses) == 0 {
		return false
	}
	if video {
		return !slices.Contains(s.mediaClasses, store.MediaClassVideo)
	}
	return audio && !slices.Contains(s.mediaClasses, store.MediaClassAudio)
}

// A rejected replacement retains its primary row. A secondary copy,
// however, can no longer stand in for the missing original (CORE-2775).
func (s *scanWalkState) skipRejectedStream(path string) error {
	stored, err := s.st.MediaFileFingerprintInLibrary(s.ctx, s.req.LibraryID, path)
	if err != nil {
		s.keepPresentFailed.Store(true)
		return err
	}
	if stored.FromCopy {
		if err := s.st.MarkMediaFileMissing(s.ctx, s.req.LibraryID, path); err != nil {
			s.keepPresentFailed.Store(true)
			return err
		}
		return nil
	}
	s.keepPresent(path)
	return s.ctx.Err()
}

// Only genuinely new files can use filename-only metadata. Preserve the
// previous row on a failed probe, including moves and protected paths.
func (s *scanWalkState) deferUnprobedTags(task *workerTask) (bool, error) {
	stored, err := s.st.MediaFileFingerprintInLibrary(s.ctx, s.req.LibraryID, task.path)
	if err != nil {
		s.keepPresentFailed.Store(true)
		return false, err
	}
	// A verified surviving copy can take over during the missing-file
	// sweep. Refresh only its own presence, not the absent primary's.
	if stored.FromCopy && task.fingerprint == stored.ContentFingerprint {
		s.keepPresent(task.path)
		return true, s.ctx.Err()
	}
	previous := task.relinkFrom
	if (!stored.OK || stored.FromCopy) && previous == "" {
		previous, err = s.st.RecoverableFingerprintPath(s.ctx, s.req.LibraryID, task.fingerprint)
		if err != nil {
			s.keepPresentFailed.Store(true)
			return false, err
		}
	}
	if !stored.OK && previous == "" {
		return false, nil
	}
	// A new copy beside a live primary takes the ordinary copy import
	// path, which preserves the primary's tags and records the sibling.
	// A missing or moved primary still needs a verified tag refresh.
	if !stored.OK && task.relinkFrom == "" && previous != task.path {
		live, err := s.st.LiveFingerprintPath(s.ctx, s.req.LibraryID, task.fingerprint)
		if err != nil {
			s.keepPresentFailed.Store(true)
			return false, err
		}
		if live == previous {
			roots, rootErr := libraryRootsWithFallback(s.ctx, s.st, s.req.LibraryID, s.req.Root)
			if rootErr != nil {
				s.keepPresentFailed.Store(true)
				return false, rootErr
			}
			if f, err := openRegularScanFileInRoots(roots, s.approvedDirs, live); err == nil {
				_ = f.Close()
				return false, nil
			}
		}
	}
	slog.Warn("scan: deferring tag refresh until a verified probe succeeds", "path", task.path)
	if previous != "" && previous != task.path {
		s.keepPresent(previous)
	}
	// The probe failed, but the sampled bytes already disprove the old
	// copy association. Do not promote it in the missing-file sweep.
	if stored.FromCopy {
		return true, s.skipRejectedStream(task.path)
	}
	s.keepPresent(task.path)
	return true, s.ctx.Err()
}

func (s *scanWalkState) consumeTask(task *workerTask) error {
	if task.dropped {
		s.result.FilesDropped++
		return nil
	}
	if task.err != nil {
		return task.err
	}
	path := task.path
	if err := s.refreshMovedRow(task); err != nil {
		return err
	}
	// Never commit a changed fingerprint on a failed tag probe. A stale
	// fast-path item also needs the worker's verified probe: retrying here
	// could read replacement bytes after an unstable sample.
	if s.tagHydrationMarker != "" && !task.probe.hasAudio && !task.probe.hasVideo {
		// Duration alone cannot authorize replacing or retracting tags.
		task.probe = probeOutcome{}
	}
	if !task.fastPath && s.tagHydrationMarker != "" && !task.probe.succeeded && !imageClassForPath(path) {
		deferred, err := s.deferUnprobedTags(task)
		if err != nil || deferred {
			return err
		}
	}
	if s.excludesStreams(task.probe.hasVideo, task.probe.hasAudio) {
		return s.skipRejectedStream(path)
	}
	decision, err := s.preflightDirectory(path)
	if err != nil {
		return err
	}
	if decision != nil {
		probe := decision.probes[path]
		if s.excludesStreams(probe.HasVideo, probe.HasAudio) {
			return s.skipRejectedStream(path)
		}
	}
	if decision != nil && decision.refused {
		return s.queueContextRefusal(path, decision.refusal, decision.refusalReason)
	} else if decision.skipsStillImage(path) {
		// A catalogued image this scan now leaves out goes missing here
		// rather than in the guarded end-of-scan pass, which it would
		// otherwise count against (CORE-1833). An image never catalogued
		// matches no row.
		if err := s.st.MarkMediaFileMissing(s.ctx, s.req.LibraryID, path); err != nil {
			return err
		}
		return s.ctx.Err()
	}
	if err := s.relinkMovedFile(task); err != nil {
		return err
	}
	if refreshed, err := s.refreshPinnedPart(task); err != nil || refreshed {
		return err
	}
	consume := s.consumeFullTask
	if task.fastPath {
		consume = s.consumeFastTask
	}
	if err := consume(task); err != nil {
		var failed *parseError
		if !errors.As(err, &failed) {
			return err
		}
		return s.skipUnparsed(task, failed)
	}
	return s.recordFileIdentity(task)
}

// skipUnparsed leaves a file whose parse failed as the catalog has it; the
// next scan tries it again.
func (s *scanWalkState) skipUnparsed(task *workerTask, failed error) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	slog.Warn("scan: skipping file the library plugin could not parse", "path", task.path, "error", failed.Error())
	s.keepPresent(task.path)
	if task.stored.OK || task.relinked {
		s.unparsedDirs[filepath.Dir(task.path)] = true
	}
	return nil
}

// relinkMovedFile moves the row a renamed or moved file left at its old path
// to the file's new path, so its Media keeps its user state and metadata
// rather than the bytes joining new Media (CORE-0701). When another file has
// since taken the path or the row's slot, nothing moves and the verified bytes
// import by fingerprint as any moved file did before.
func (s *scanWalkState) relinkMovedFile(task *workerTask) error {
	from := task.relinkFrom
	if from == "" {
		return nil
	}
	task.relinkFrom = ""
	relinked, err := s.st.RelinkMovedMediaFile(s.ctx, s.req.LibraryID, task.fingerprint, from, task.path, task.info.identity, now(), s.tagHydrationMarker != "")
	if err != nil {
		return err
	}
	task.relinked = relinked
	if relinked {
		slog.Debug("scan: relinked moved file", "library", string(s.req.LibraryID), "from", from, "to", task.path)
	}
	return nil
}

// recordFileIdentity stores the device, inode and ctime the walk saw for a
// file whose bytes this scan verified or imported, so the next scan can key
// its unchanged check and moved-file relink on them (CORE-0701). An unchanged
// identity writes nothing.
func (s *scanWalkState) recordFileIdentity(task *workerTask) error {
	if task.stored.FromCopy {
		return nil
	}
	identity := task.info.identity
	if !identity.Known() {
		return nil
	}
	fingerprint := task.fingerprint
	if task.fastPath {
		if task.stored.Identity == identity {
			return nil
		}
		fingerprint = task.stored.ContentFingerprint
	}
	return s.st.RecordMediaFileIdentity(s.ctx, s.req.LibraryID, task.path, fingerprint, identity)
}

// refreshMovedRow looks task's file row up again when this walk has imported
// the same bytes at another path since the worker's lookup. The catalog keeps
// one file row per content fingerprint, so that import took the row the worker
// may have read, and a worker that read it first would send the file down the
// fast path, or count it as changed, where a sequential walk imports and
// counts it as added. Which of the two a parallel scan reported depended on
// worker timing (CORE-2210).
func (s *scanWalkState) refreshMovedRow(task *workerTask) error {
	if !task.stored.OK || s.movedFingerprints[task.stored.ContentFingerprint] == "" {
		return nil
	}
	fastPath := task.fastPath
	stored, err := s.st.MediaFileFingerprintByPath(s.ctx, task.path)
	if err != nil {
		return err
	}
	task.stored = stored
	if !fastPath || stored.OK {
		return nil
	}
	// The worker skipped the hashes and the probe for a row the file no
	// longer has, so the file is filled again as the new file it now is.
	s.fill(s.ctx, task)
	return task.err
}

// Keep the fast and full paths consistent when the parser can recover a
// publication year but cannot supply a display title.
func (s *scanWalkState) applyParsedMetadata(imported *store.ImportMediaFile, path string, parseProbe ParseProbe, parsed ParsedMedia, parsedOK, authoritative bool) {
	if parsedOK {
		imported.Title = extraDisplayTitle(s.extrasRoot, path, parsedMediaTitle(s.parser, path, parseProbe, parsed.Title))
		imported.Year = parsed.Year
	} else if years, ok := s.parser.(interface {
		YearWithoutTitle(string, map[string]string) int
	}); ok && authoritative {
		imported.Year = years.YearWithoutTitle(path, parseProbe.Tags)
	}
}

func (s *scanWalkState) consumeFastTask(task *workerTask) error {
	path := task.path
	stored := task.stored
	imported := store.ImportMediaFile{
		LibraryID:          s.req.LibraryID,
		Path:               path,
		Title:              extraDisplayTitle(s.extrasRoot, path, titleFromPath(path)),
		Container:          containerFromPath(path),
		Codec:              "h264",
		ContentFingerprint: stored.ContentFingerprint,
		PHash:              task.phash,
		SizeBytes:          stored.SizeBytes,
		ModTime:            stored.ModTime,
		Extra:              isExtraPath(s.extrasRoot, path),
		ExtraFromPath:      true,
		Sidecars:           s.sidecars.discover(path),
	}
	if imageClassForPath(path) {
		imported.Class = store.MediaClassImage
		imported.Codec = ""
	}
	// Without a probe the import carries only path-derived placeholders, so
	// the Media keeps its recorded probe facts. A file probed here (legacy
	// parser fields, or a Media without a duration) refreshes them.
	if task.probe.succeeded {
		applyProbeFacts(&imported, task.probe.value)
		if s.owesHydration(stored.MediaID) {
			imported.TagHydrationMarker = s.tagHydrationMarker
		}
	} else {
		imported.KeepProbeFacts = true
	}
	var parsed ParsedMedia
	var parsedFields []store.MediaField
	parsedOK := false
	var refresh store.ParserFieldRefresh
	// The fast path skipped the probe, so the parse sees the directory
	// preflight's probe or, for a file with legacy parser fields, the one-off
	// probe fill took (CORE-2554). Only a parse that saw a real probe, or one
	// no probe could change, settles probe-dependent fields; a scan without a
	// prober never does, so it cannot undo an earlier probed parse.
	parseProbe := ParseProbe{}
	authoritative := imported.Class == store.MediaClassImage
	if decision := s.directoryPreflights[filepath.Dir(path)]; decision != nil {
		parseProbe = decision.probes[path]
		authoritative = authoritative || !parseProbeEmpty(parseProbe)
		if !task.probe.succeeded && parseProbe.DurationSeconds > 0 {
			imported.DurationSecondsHint = parseProbe.DurationSeconds
		}
	} else if task.probe.succeeded {
		parseProbe = ParseProbe{
			HasVideo:        task.probe.hasVideo,
			HasAudio:        task.probe.hasAudio,
			DurationSeconds: task.probe.value.DurationSeconds,
			Tags:            task.probe.value.Tags,
		}
		authoritative = true
	} else if !authoritative {
		cached, err := s.cachedStreamProbe(stored.MediaID)
		if err != nil {
			return err
		}
		parseProbe = cached
	}
	if task.damagedText && authoritative {
		if s.rereadTextPaths == nil {
			s.rereadTextPaths = map[string]struct{}{}
		}
		s.rereadTextPaths[path] = struct{}{}
	}
	if s.parser != nil {
		var refused bool
		var parseErr error
		parsed, parsedOK, refused, parsedFields, parseErr = s.parseImport(path, parseProbe)
		if parseErr != nil {
			return parseErr
		}
		if refused {
			return s.queueContextRefusal(path, parsed, contextRefusalReason(s.parser, path, parseProbe, s.directoryContext(path)))
		}
		s.applyParsedMetadata(&imported, path, parseProbe, parsed, parsedOK, authoritative)
		refresh = s.parserFieldRefresh(path, parseProbe, parsed, parsedOK, parsedFields, authoritative)
	}
	// Filename hints on an unchanged, unprobed file must not replace a
	// title or year previously obtained from embedded tags.
	if s.parserReadsTags && !authoritative {
		imported.KeepParsedTitle = true
		imported.Year = 0
	}
	// Files in a local-extractor Library and still images always import on their
	// own: fast and full paths must agree regardless of transient probe or
	// extractor outcomes (CORE-3029).
	standalone := s.importsStandalone(imported)
	if !standalone && s.isParsedPart(parsed, parsedOK) {
		unchanged, err := s.unchangedSnapshot(task, imported)
		if err != nil {
			return err
		}
		unchangedOf := stored.MediaID
		if stored.FromCopy {
			unchangedOf = ""
		}
		if err := s.queueParsedPart(imported, parsed, refresh, partMarkerTitle(s.parser, path, parseProbe), task.probe.value, task.probe.succeeded, false, unchangedOf); err != nil {
			return err
		}
		s.pendingParts[len(s.pendingParts)-1].unchanged = unchanged
		return s.ctx.Err()
	}
	if err := s.flushPendingPartsUnlessInGroup(path, standalone); err != nil {
		return err
	}
	versionKey := ""
	if !standalone {
		versionKey = s.versionGroupKey(imported, parsed, parsedOK)
	}
	if mediaID, attached, err := s.attachVersion(versionKey, imported, parsed, task.stored); err != nil || attached {
		if err != nil {
			return err
		}
		if task.damagedText && authoritative && mediaID == stored.MediaID {
			// An attach writes no title, yet this file may be the first
			// Version, whose title the Media shows. The import writes it
			// only then (CORE-5044). The anchor settled the hydration marker,
			// which this import must not reopen.
			imported.TagHydrationMarker = ""
			if _, _, err := s.st.ImportMediaFile(s.ctx, imported); err != nil {
				return skipManagedAdmissionInFlight(err, path)
			}
		}
		if err := s.refreshAttachedSidecars(mediaID, path, stored.ContentFingerprint); err != nil {
			return err
		}
		if err := s.queueCompletion(path, mediaID, stored.ContentFingerprint, false); err != nil {
			return err
		}
		return s.ctx.Err()
	}
	if s.checkpoint.LastPath != "" && !s.result.seenMedia[stored.MediaID] {
		if err := s.keepCountedMediaBeforeMove(path, stored.ContentFingerprint); err != nil {
			return err
		}
	}
	var media store.Media
	var file store.MediaFile
	touched := false
	snap, err := s.unchangedSnapshot(task, imported)
	if err != nil {
		return err
	}
	if snap != nil && (stored.FromCopy || mediaRowUnchanged(*snap, imported)) {
		if err := s.touchMediaFile(path); err != nil {
			return err
		}
		media = snap.Media
		file = store.MediaFile{
			MediaID:            snap.Media.ID,
			Path:               path,
			ContentFingerprint: stored.ContentFingerprint,
			VersionLabel:       snap.VersionLabel,
		}
		touched = true
	}
	if !touched {
		var err error
		media, file, err = s.st.ImportMediaFile(s.ctx, imported)
		if err != nil {
			return skipManagedAdmissionInFlight(err, path)
		}
	}
	s.rememberVersionAnchor(versionKey, media.ID, stored.ContentFingerprint, parsed)
	if stored.FromCopy && s.tagHydrationMarker != "" {
		return s.queueCompletion(path, media.ID, stored.ContentFingerprint, false)
	}
	// The unchanged import refreshed caption files. A failed tag probe
	// must not replace metadata with filename hints or trigger a retry
	// against potentially different bytes during this scan.
	if s.owesHydration(stored.MediaID) && s.parserReadsTags && s.tagHydrationMarker != "" && !task.probe.succeeded {
		if err := s.refreshAttachedSidecars(media.ID, path, stored.ContentFingerprint); err != nil {
			return err
		}
		return s.queueCompletion(path, media.ID, stored.ContentFingerprint, false)
	}
	if groupedStillVersion(imported, file) {
		return s.completeGroupedStill(media.ID, path, stored.ContentFingerprint)
	}
	if err := s.refreshParserFields(media.ID, refresh); err != nil {
		return err
	}
	if task.probe.succeeded && len(task.probe.value.Chapters) > 0 {
		if err := s.st.ReplaceDetectedMarkers(s.ctx, media.ID, "chapter-import", markersFromProbeChapters(task.probe.value.Chapters), store.LibraryFilter{AllLibraries: true, Revealed: true}, now()); err != nil {
			return err
		}
	}
	if err := s.applyLocalExtraction(media.ID, stored.ContentFingerprint, task); err != nil {
		return err
	}
	s.applyMediaLocalArtwork(path, media.ID)
	if err := s.retryAutoIdentify(task, media.ID, stored.ContentFingerprint, parsed); err != nil {
		return err
	}
	s.noteVersion(versionKey, path, media.ID)
	if err := s.hydrateUnchanged(media, path, stored.ContentFingerprint, task.probe, s.owesHydration(stored.MediaID, media.ID)); err != nil {
		return err
	}
	if err := s.queueCompletion(path, media.ID, stored.ContentFingerprint, imported.Class == store.MediaClassImage); err != nil {
		return err
	}
	return s.ctx.Err()
}

// unchangedSnapshot returns the catalog state of a fast-path file whose own
// row an import would leave as it is, or nil when the file must be imported.
func (s *scanWalkState) unchangedSnapshot(task *workerTask, imported store.ImportMediaFile) (*store.FastPathSnapshot, error) {
	stored := task.stored
	if task.relinked || task.probe.succeeded || task.phash != "" || s.owesHydration(stored.MediaID) {
		return nil, nil
	}
	snap, err := s.st.FastPathMediaSnapshot(s.ctx, s.req.LibraryID, stored.MediaID, task.path, stored.ContentFingerprint, stored.FromCopy)
	if err != nil {
		return nil, err
	}
	if !snap.OK || !sidecarsEqual(snap.Sidecars, imported.Sidecars) {
		return nil, nil
	}
	// Importing the copy of a file that is gone moves the row to it. The missing
	// pass does not reach a file outside the scanned folder.
	if stored.FromCopy && store.FileGone(snap.CopyOf) {
		return nil, nil
	}
	return &snap, nil
}

// mediaRowUnchanged reports whether importing imported would leave its Media
// row as snap holds it.
func mediaRowUnchanged(snap store.FastPathSnapshot, imported store.ImportMediaFile) bool {
	return (imported.KeepParsedTitle || snap.TitleIdentified || snap.Media.Title == imported.Title) &&
		(snap.YearIdentified || imported.Year == 0 || snap.Media.Year == imported.Year) &&
		(!imported.ExtraFromPath || snap.Extra == imported.Extra) &&
		(imported.DurationSecondsHint <= 0 || snap.Media.DurationSeconds > 0)
}

// unchangedParts returns the catalog state of a group the catalog already
// holds exactly as parts would import it.
func unchangedParts(parts []parsedPartImport) (store.Media, []store.MediaFile, bool) {
	first := parts[0].unchanged
	if first == nil || !mediaRowUnchanged(*first, parts[0].imported) || first.PartCount != len(parts) {
		return store.Media{}, nil, false
	}
	files := make([]store.MediaFile, len(parts))
	total, allKnown := 0, true
	for i, part := range parts {
		snap := part.unchanged
		if snap == nil || snap.Media.ID != first.Media.ID || snap.VersionLabel != "" || snap.PartOrdinal != i {
			return store.Media{}, nil, false
		}
		total += part.imported.DurationSecondsHint
		allKnown = allKnown && part.imported.DurationSecondsHint > 0
		files[i] = store.MediaFile{
			MediaID:            first.Media.ID,
			Path:               part.imported.Path,
			ContentFingerprint: part.imported.ContentFingerprint,
			PartOrdinal:        i,
		}
	}
	// An import takes the duration from the stored timeline, else from the
	// parts' own, so a Media that disagrees still needs it.
	if millis := first.Media.MultiPartDurationMillis; millis > 0 {
		total, allKnown = int((millis+500)/1000), true
	}
	if allKnown && first.Media.DurationSeconds != total {
		return store.Media{}, nil, false
	}
	return first.Media, files, true
}

const touchBatchSize = 100

func (s *scanWalkState) touchMediaFile(path string) error {
	s.pendingTouchPaths = append(s.pendingTouchPaths, path)
	if len(s.pendingTouchPaths) >= touchBatchSize {
		return s.flushTouchMediaFiles()
	}
	return nil
}

func (s *scanWalkState) flushTouchMediaFiles() error {
	if len(s.pendingTouchPaths) == 0 {
		return nil
	}
	seenAt := time.Now().UTC()
	if seenAt.Before(s.scanStarted) {
		seenAt = s.scanStarted
	}
	if err := s.st.TouchMediaFilesLastSeen(context.WithoutCancel(s.ctx), s.req.LibraryID, s.pendingTouchPaths, seenAt); err != nil {
		return err
	}
	s.pendingTouchPaths = s.pendingTouchPaths[:0]
	return nil
}

func sidecarsEqual(a, b []store.MediaFileSidecarCaption) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].RelPath != b[i].RelPath ||
			a[i].Kind != b[i].Kind ||
			a[i].Format != b[i].Format ||
			a[i].Language != b[i].Language ||
			a[i].Forced != b[i].Forced ||
			a[i].SDH != b[i].SDH {
			return false
		}
	}
	return true
}

// retryAutoIdentify gives an unchanged file another auto-identify pass when it
// was never identified: no identification or manual field writes and no row in
// the Unmatched queue. That is the state a failed attempt leaves (a missing
// provider credential, a network error), and without this a rescan's fast path
// would never revisit it. Pinned matches are left alone inside AutoIdentify.
// A queued item waits for review, unless the scan was asked to retry the
// Unmatched backlog: then it is scored again, so an item queued by an older
// scorer or a provider miss can match now (CORE-3866).
func (s *scanWalkState) retryAutoIdentify(task *workerTask, mediaID store.MediaID, fingerprint string, parsed ParsedMedia) error {
	if s.identifier == nil || s.libraryPluginID == "" {
		return nil
	}
	curated, err := s.st.MediaHasCuratedFields(s.ctx, mediaID)
	if err != nil || curated {
		return err
	}
	queued, err := s.st.IsUnmatched(s.ctx, mediaID)
	if err != nil {
		return err
	}
	if queued && !s.req.RetryUnmatched {
		s.noteFile(task.path, func(t *fileTally) { t.unmatched = true })
		return nil
	}
	// A fast-path retry can run after a restart, when only the file still
	// holds the embedded tags. Probe only Media eligible for a retry, and only
	// when the tags feed the search: the bundle declares embedded tag hints,
	// or the parser reads the tag title and year itself, so a filename that
	// contradicts the tags is not what gets searched (CORE-3026).
	if (len(s.tagHints) > 0 || s.parserReadsTags) && s.parser != nil && s.prober != nil && !task.probe.succeeded &&
		s.directoryPreflights[filepath.Dir(task.path)] == nil && !imageClassForPath(task.path) {
		if err := s.acquireBudget(s.ctx); err != nil {
			return err
		}
		task.probeFile(s.ctx, s.prober)
		s.releaseBudget()
		if task.probe.succeeded {
			probe := ParseProbe{
				HasVideo:        task.probe.hasVideo,
				HasAudio:        task.probe.hasAudio,
				DurationSeconds: task.probe.value.DurationSeconds,
				Tags:            task.probe.value.Tags,
			}
			// Score what the first import scored: the probed parse, with
			// its tag title and hints, not the filename-only one.
			if reparsed, ok, _ := s.parseFilename(task.path, probe); ok {
				parsed = reparsed
			}
		}
	}
	s.autoIdentify(task.path, mediaID, fingerprint, parsed, "scan: auto-identify retry failed")
	return nil
}

// A changed timestamp alone cannot replace a legacy identity. Compare the
// digest whenever the cheap path missed and the bytes could still match.
func (task *workerTask) legacyComparison(ctx context.Context, stored store.StoredFingerprint, reservations []store.StoredFingerprint) store.SampleFingerprintCheck {
	eligible := func(fp store.StoredFingerprint) bool {
		return (fp.SizeBytes == 0 || fp.SizeBytes == task.info.size) && strings.HasPrefix(fp.ContentFingerprint, "sha256:")
	}
	if !eligible(stored) && !slices.ContainsFunc(reservations, eligible) {
		return nil
	}
	return func(file io.Reader, sample string) (string, error) {
		full, err := store.HashMediaFileContentReader(ctx, file)
		if err != nil || (eligible(stored) && full == stored.ContentFingerprint) || slices.ContainsFunc(reservations, func(fp store.StoredFingerprint) bool {
			return eligible(fp) && full == fp.ContentFingerprint
		}) {
			return full, err
		}
		return sample, nil
	}
}

func (s *scanWalkState) consumeFullTask(task *workerTask) error {
	path := task.path
	fingerprint := task.fingerprint
	imported := store.ImportMediaFile{
		LibraryID:          s.req.LibraryID,
		Path:               path,
		Title:              extraDisplayTitle(s.extrasRoot, path, titleFromPath(path)),
		Container:          containerFromPath(path),
		Codec:              "h264",
		ContentFingerprint: fingerprint,
		OSHash:             task.oshash,
		SizeBytes:          task.info.size,
		ModTime:            task.info.modTime.UTC(),
		Extra:              isExtraPath(s.extrasRoot, path),
		ExtraFromPath:      true,
		Sidecars:           s.sidecars.discover(path),
	}
	isImage := imageClassForPath(path)
	if isImage {
		imported.Class = store.MediaClassImage
		imported.Codec = ""
	}
	hasVideo := task.probe.hasVideo
	hasAudio := task.probe.hasAudio
	probeSucceeded := task.probe.succeeded
	imported.KeepProbeFacts = !probeSucceeded && !isImage
	if !hasVideo && !hasAudio && !isImage && len(s.mediaClasses) == 1 && s.mediaClasses[0] == store.MediaClassAudio {
		// Without stream evidence, use an audio-only declaration rather
		// than defaulting to video and splitting alternate encodings.
		imported.Class, imported.Codec = s.mediaClasses[0], "unknown"
	}
	var probeTags map[string]string
	var probeChapters []ffmpeg.ProbeChapter
	if probeSucceeded {
		probe := task.probe.value
		applyProbeFacts(&imported, probe)
		imported.TagHydrationMarker = s.tagHydrationMarker
		probeTags = probe.Tags
		probeChapters = probe.Chapters
	}
	if task.phash != "" {
		imported.PHash = task.phash
	}
	var parsed ParsedMedia
	var parsedFields []store.MediaField
	var refresh store.ParserFieldRefresh
	parsedOK := false
	parseProbe := ParseProbe{
		HasVideo:        hasVideo,
		HasAudio:        hasAudio,
		DurationSeconds: imported.DurationSecondsHint,
		Tags:            probeTags,
	}
	authoritative := probeSucceeded || isImage
	// A folder preflight parsed the file with its own probe, so the parse and
	// its field ownership follow that probe, not the worker's (CORE-2554).
	if decision := s.directoryPreflights[filepath.Dir(path)]; decision != nil {
		parseProbe = decision.probes[path]
		authoritative = isImage || !parseProbeEmpty(parseProbe)
	}
	if s.parser != nil {
		var refused bool
		var parseErr error
		parsed, parsedOK, refused, parsedFields, parseErr = s.parseImport(path, parseProbe)
		if parseErr != nil {
			return parseErr
		}
		if refused {
			return s.queueContextRefusal(path, parsed, contextRefusalReason(s.parser, path, parseProbe, s.directoryContext(path)))
		}
		s.applyParsedMetadata(&imported, path, parseProbe, parsed, parsedOK, authoritative)
		refresh = s.parserFieldRefresh(path, parseProbe, parsed, parsedOK, parsedFields, authoritative)
	}
	// The fast path took every file whose size and mtime are unchanged, so a
	// file here is new to the catalog or changed on disk (CORE-2040).
	s.noteFile(path, func(t *fileTally) {
		t.fingerprint = fingerprint
		if task.stored.OK {
			t.changed = true
			if task.stored.ContentFingerprint != fingerprint && fingerprintScheme(task.stored.ContentFingerprint) == fingerprintScheme(fingerprint) {
				t.replaced = task.stored.MediaID
			}
		} else {
			t.added = true
		}
	})
	// Files in a local-extractor Library and still images always import on their
	// own: fast and full paths must agree regardless of transient probe or
	// extractor outcomes (CORE-3029).
	standalone := s.importsStandalone(imported)
	if !standalone && s.isParsedPart(parsed, parsedOK) {
		if err := s.queueParsedPart(imported, parsed, refresh, partMarkerTitle(s.parser, path, parseProbe), task.probe.value, probeSucceeded, probeSucceeded, ""); err != nil {
			return err
		}
		return s.ctx.Err()
	}
	if err := s.flushPendingPartsUnlessInGroup(path, standalone); err != nil {
		return err
	}
	versionKey := ""
	if !standalone {
		versionKey = s.versionGroupKey(imported, parsed, parsedOK)
	}
	if mediaID, attached, err := s.attachVersion(versionKey, imported, parsed, task.stored); err != nil || attached {
		if err != nil {
			return err
		}
		if err := s.refreshAttachedSidecars(mediaID, path, fingerprint); err != nil {
			return err
		}
		if err := s.queueCompletion(path, mediaID, fingerprint, false); err != nil {
			return err
		}
		return s.ctx.Err()
	}
	// A file whose own row already holds these bytes takes no row from
	// another file, so only other bytes can move a counted file's row.
	if !task.stored.OK || task.stored.ContentFingerprint != fingerprint {
		if err := s.keepCountedMediaBeforeMove(path, fingerprint); err != nil {
			s.dropTallies(path)
			return err
		}
	}
	pathChanged := false
	if s.metadataCapability.TrackFilePath {
		// Look in this Library's plane before import makes the new path known.
		prior, err := s.st.MediaFileFingerprintInLibrary(s.ctx, s.req.LibraryID, path)
		if err != nil {
			return err
		}
		pathChanged = task.relinked || !prior.OK || prior.ModTime.IsZero() || prior.ContentFingerprint != fingerprint
	}
	media, file, err := s.st.ImportMediaFile(s.ctx, imported)
	if err != nil {
		s.dropTallies(path)
		return skipManagedAdmissionInFlight(err, path)
	}
	s.noteImported(path, media.ID)
	s.committed = path
	if !task.stored.OK || task.stored.FromCopy || task.stored.ContentFingerprint != fingerprint {
		after, err := s.st.MediaFileFingerprintByPath(s.ctx, path)
		if err != nil {
			return err
		}
		if !after.OK {
			after, err = s.st.MediaFileFingerprintInLibrary(s.ctx, s.req.LibraryID, path)
			if err != nil {
				return err
			}
		}
		if after.OK && !after.FromCopy {
			if s.movedFingerprints == nil {
				s.movedFingerprints = map[string]string{}
			}
			s.movedFingerprints[fingerprint] = path
		} else if after.FromCopy {
			if s.copiedPaths == nil {
				s.copiedPaths = map[string]bool{}
			}
			s.copiedPaths[path] = true
		}
	}
	// A second copy shares the canonical Media. Its filename and folders
	// must not contribute their own fallback metadata.
	if s.copiedPaths[path] && s.tagHydrationMarker != "" {
		return s.queueCompletion(path, media.ID, fingerprint, false)
	}
	s.rememberVersionAnchor(versionKey, media.ID, fingerprint, parsed)
	if groupedStillVersion(imported, file) {
		return s.completeGroupedStill(media.ID, path, fingerprint)
	}
	if err := s.applyLocalExtraction(media.ID, fingerprint, task); err != nil {
		return err
	}
	if err := s.hydrateMetadata(media, path, fingerprint, probeTags, probeSucceeded, pathChanged); err != nil {
		return err
	}
	if err := s.refreshParserFields(media.ID, refresh); err != nil {
		return err
	}
	if len(probeChapters) > 0 {
		if err := s.st.ReplaceDetectedMarkers(s.ctx, media.ID, "chapter-import", markersFromProbeChapters(probeChapters), store.LibraryFilter{AllLibraries: true, Revealed: true}, now()); err != nil {
			return err
		}
	}
	s.applyMediaLocalArtwork(path, media.ID)
	if s.identifier != nil && s.libraryPluginID != "" {
		s.autoIdentify(path, media.ID, fingerprint, parsed, "scan: auto-identify failed")
	}
	s.noteVersion(versionKey, path, media.ID)
	if err := s.queueCompletion(path, media.ID, fingerprint, isImage); err != nil {
		return err
	}
	return s.ctx.Err()
}

// applyProbeFacts copies a successful probe's container, codec, class,
// duration, frame size and stream inventory onto imported.
func applyProbeFacts(imported *store.ImportMediaFile, probe ffmpeg.Probe) {
	if probe.Container != "" {
		imported.Container = probe.Container
	}
	if probe.VideoCodec != "" {
		imported.Codec = probe.VideoCodec
	}
	if !probe.HasVideo && probe.AudioCodec != "" {
		imported.Class = store.MediaClassAudio
		imported.Codec = probe.AudioCodec
	}
	imported.DurationSecondsHint = probe.DurationSeconds
	imported.VideoWidthHint = probe.VideoWidth
	imported.VideoHeightHint = probe.VideoHeight
	imported.Streams = streamsFromProbe(probe.Streams)
	imported.FontAttachments = fontsFromProbe(probe.FontAttachments)
}

// hydrateUnchanged hydrates an unchanged file again when a backfill scan owes
// it hydration, and otherwise, or when its probe fails, refreshes its sidecar
// alone, which needs no probe.
func (s *scanWalkState) hydrateUnchanged(media store.Media, path, fingerprint string, cached probeOutcome, owed bool) error {
	if owed && s.metadataHydrator != nil && s.prober != nil {
		if media.Class == store.MediaClassImage {
			return s.hydrateMetadata(media, path, fingerprint, nil, false, false)
		}
		if cached.succeeded {
			return s.hydrateMetadata(media, path, fingerprint, cached.value.Tags, true, false)
		}
		f, openErr := openRegularScanFileInRoot(s.req.Root, s.approvedDirs, path)
		if openErr != nil {
			slog.Warn("scan: metadata backfill file could not be verified, skipping hydration", "path", path, "error", openErr.Error())
			return s.refreshSidecars(media.ID, media.Class, path, fingerprint)
		}
		_ = f.Close()
		probeCtx, probeCancel := context.WithTimeout(s.ctx, probeTimeout)
		probe, probeErr := s.prober.Probe(probeCtx, path)
		probeCancel()
		if probeErr == nil {
			media.Class = mediaClassFromProbe(probe)
			return s.hydrateMetadata(media, path, fingerprint, probe.Tags, true, false)
		}
		slog.Warn("scan: metadata backfill probe failed, skipping hydration", "path", path, "error", probeErr.Error())
	}
	return s.refreshSidecars(media.ID, media.Class, path, fingerprint)
}

// groupedStillVersion reports whether a rescan found a still image that a
// still Version grouping (CORE-4204) put in a non-default Version. Its Media's
// title, facts, fields and derivatives describe the default Version, so the
// file is completed like an attached version, not hydrated as the Media.
func groupedStillVersion(imported store.ImportMediaFile, file store.MediaFile) bool {
	return imported.Class == store.MediaClassImage && file.VersionLabel != ""
}

// completeGroupedStill completes a grouped still the way an attached version
// completes: its Media's sidecar is refreshed and nothing is derived from it.
func (s *scanWalkState) completeGroupedStill(mediaID store.MediaID, path, fingerprint string) error {
	if err := s.refreshAttachedSidecars(mediaID, path, fingerprint); err != nil {
		return err
	}
	if err := s.queueCompletion(path, mediaID, fingerprint, false); err != nil {
		return err
	}
	return s.ctx.Err()
}

// refreshAttachedSidecars refreshes the sidecar of the Media a version was
// just attached to, which keeps the class it already has.
func (s *scanWalkState) refreshAttachedSidecars(mediaID store.MediaID, path, fingerprint string) error {
	if _, ok := s.metadataHydrator.(MetadataSidecarHydrator); !ok {
		return nil
	}
	class, err := s.st.MediaClass(s.ctx, mediaID)
	if err != nil {
		return err
	}
	return s.refreshSidecars(mediaID, class, path, fingerprint)
}

// refreshSidecars applies a Media's sidecar when it changed since it was last
// applied: an unchanged file, or a version attached to an existing Media,
// still picks up an edited, added or removed sidecar. A failed check leaves
// the sidecar for the next scan.
func (s *scanWalkState) refreshSidecars(mediaID store.MediaID, class store.MediaClass, path, fingerprint string) error {
	sidecars, ok := s.metadataHydrator.(MetadataSidecarHydrator)
	if !ok || !s.metadataCapability.Supports(class) {
		return nil
	}
	changed, err := sidecars.SidecarsChanged(s.ctx, mediaID, path)
	if err != nil {
		slog.Warn("scan: sidecar check failed, leaving it for the next scan", "path", path, "error", err.Error())
		return nil
	}
	if !changed {
		return nil
	}
	return sidecars.HydrateSidecars(s.ctx, MetadataHydrationInput{
		MediaID:            mediaID,
		LibraryID:          s.req.LibraryID,
		Class:              class,
		Path:               path,
		ContentFingerprint: fingerprint,
	})
}

func (s *scanWalkState) hydrateMetadata(media store.Media, path, fingerprint string, metadata map[string]string, probed, pathChanged bool) error {
	if s.metadataHydrator == nil {
		return nil
	}
	if !s.metadataCapability.Supports(media.Class) {
		return nil
	}
	return s.metadataHydrator.HydrateMetadata(s.ctx, MetadataHydrationInput{
		MediaID:            media.ID,
		LibraryID:          s.req.LibraryID,
		Class:              media.Class,
		Path:               path,
		Metadata:           metadata,
		MetadataProbed:     probed,
		ContentFingerprint: fingerprint,
		FilePathChanged:    pathChanged,
	})
}

func mediaClassFromProbe(probe ffmpeg.Probe) store.MediaClass {
	if !probe.HasVideo && probe.AudioCodec != "" {
		return store.MediaClassAudio
	}
	return store.MediaClassVideo
}

// skipManagedAdmissionInFlight turns the store's refusal of a path that a
// managed import is still admitting into a skip: that admission catalogs the
// file itself (CORE-1089). Any other error is returned unchanged.
func skipManagedAdmissionInFlight(err error, path string) error {
	if errors.Is(err, store.ErrManagedAdmissionInFlight) {
		slog.Info("scan: skipping a file a managed import is admitting", "path", path)
		return nil
	}
	return err
}

// refreshPinnedPart keeps a file an operator Part edit pinned (combine,
// split or reorder, CORE-3137) where the operator put it: the scan refreshes
// the file's path and on-disk facts and reports it, but neither groups it
// with its folder's Parts nor rewrites its Media's title, runtime or Markers.
// It reports false for any other file, which imports as usual.
func (s *scanWalkState) refreshPinnedPart(task *workerTask) (bool, error) {
	fingerprint := task.fingerprint
	if task.fastPath {
		fingerprint = task.stored.ContentFingerprint
	}
	mediaID, err := s.st.PinnedPartMedia(s.ctx, s.req.LibraryID, fingerprint)
	if err != nil || mediaID == "" {
		return false, err
	}
	imported := store.ImportMediaFile{
		LibraryID:          s.req.LibraryID,
		Path:               task.path,
		ContentFingerprint: fingerprint,
		OSHash:             task.oshash,
		PHash:              task.phash,
		SizeBytes:          task.info.size,
		ModTime:            task.info.modTime.UTC(),
	}
	refreshed, err := s.st.RefreshPinnedPart(s.ctx, imported, now())
	if err != nil || !refreshed {
		return false, err
	}
	if err := s.queueCompletion(task.path, mediaID, fingerprint, false); err != nil {
		return true, err
	}
	return true, s.ctx.Err()
}

// fingerprintScheme is a content fingerprint's scheme prefix ("sha256",
// "sample1"). The same bytes under two schemes are not an in-place edit.
func fingerprintScheme(fingerprint string) string {
	scheme, _, _ := strings.Cut(fingerprint, ":")
	return scheme
}
