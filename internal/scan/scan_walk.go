package scan

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/beamfall/core/internal/store"
)

var excludedScanDirectoryNames = map[string]struct{}{
	"@eaDir":       {},
	".AppleDouble": {},
	".actors":      {},
	".HomeTheater": {},
}

// IncomingFolderName is the per-Library Incoming Folder (ADR-0020), a dot
// directory the scan must still enter. It mirrors qbittorrent.IncomingFolderName;
// a test in that package pins the two together. It lives here rather than
// being imported to avoid a scan -> qbittorrent dependency edge.
const IncomingFolderName = ".incoming"

func skipExcludedScanDirectory(name string, isDir bool) error {
	if !isDir {
		return nil
	}
	if name == IncomingFolderName {
		return nil
	}
	if strings.HasPrefix(name, ".") {
		return fs.SkipDir
	}
	if _, excluded := excludedScanDirectoryNames[name]; excluded {
		return fs.SkipDir
	}
	return nil
}

func scanFromCheckpoint(ctx context.Context, st *store.Store, prober Prober, grabber FrameGrabber, parsers map[string]FilenameParser, interactiveSidecarExts []string, identifier Identifier, localExtractors map[string][]LocalExtractor, metadataHydrators map[string]MetadataHydrator, gov WorkerGovernor, imageDeriver ImageDeriver, req Request, checkpoint jobCheckpoint, scanStarted time.Time, progress func(jobCheckpoint, store.JobProgress) error) (Result, error) {
	workers := scanWorkers(gov)
	state := scanWalkState{
		ctx:                 ctx,
		st:                  st,
		prober:              prober,
		grabber:             grabber,
		identifier:          identifier,
		imageDeriver:        imageDeriver,
		req:                 req,
		checkpoint:          checkpoint,
		movedDevices:        maps.Clone(checkpoint.MovedDevices),
		scanStarted:         scanStarted,
		progress:            progress,
		workers:             workers,
		workBudget:          make(chan struct{}, workers),
		result:              Result{FilesSeen: checkpoint.FilesSeen, MediaImported: checkpoint.MediaImported, LastPath: checkpoint.LastPath, MissingCredentials: append([]string(nil), checkpoint.MissingCredentials...), FilesAdded: checkpoint.FilesAdded, FilesChanged: checkpoint.FilesChanged, FilesModifiedInPlace: checkpoint.FilesModifiedInPlace, MediaUnmatched: checkpoint.MediaUnmatched, FilesDropped: checkpoint.FilesDropped, seenMedia: mediaSetOf(checkpoint.GroupMedia), totalFiles: checkpoint.TotalFiles, unmatchedRecords: setOf(checkpoint.UnmatchedRecords), versionMedia: mediaSetOf(checkpoint.VersionMedia), countedVersionMedia: mediaSetOf(checkpoint.CountedVersionMedia), groupMedia: mediaSetOf(checkpoint.GroupMedia)},
		directoryContexts:   map[string]ParseContext{},
		directoryPreflights: map[string]*contextualDirectoryPreflight{},
		versionAnchors:      map[string]versionAnchor{},
		versionDirsSeeded:   map[string]bool{},
		splitVersionDirs:    map[string]bool{},
		sidecars:            newSidecarDiscovery(interactiveSidecarExts),
		pendingCompletions:  make([]*completedFile, 0, workers),
		containerArt:        map[store.EntityID]*containerArtChoice{},
		localReleases:       map[localArtSlot]bool{},
		localMatched:        map[localArtSlot]bool{},
		startedAt:           time.Now(),
	}
	minFileBytes, err := st.LibraryMinFileSize(ctx, req.LibraryID)
	if err != nil {
		return Result{}, err
	}
	state.minFileBytes = minFileBytes
	for _, dir := range checkpoint.SplitVersionDirs {
		state.splitVersionDirs[dir] = true
	}
	// Local sidecar artwork (CORE-0359) rides on the artwork service handed in
	// as the ImageDeriver; the container seam rides on the Identifier.
	state.localArtwork, _ = imageDeriver.(LocalArtworkImporter)
	state.containerArtwork, _ = imageDeriver.(ContainerArtworkImporter)
	state.containerResolver, _ = identifier.(ContainerEntityResolver)
	state.ownerResolver, _ = identifier.(FolderOwnerResolver)

	if len(parsers) > 0 || identifier != nil || len(localExtractors) > 0 || len(metadataHydrators) > 0 {
		pluginID, err := st.LibraryPluginID(ctx, req.LibraryID)
		if err != nil {
			return Result{}, err
		}
		state.libraryPluginID = pluginID
		allowsVideo := true
		if resolver, ok := identifier.(PluginMediaClassResolver); ok && pluginID != "" {
			classes := resolver.PluginMediaClasses(pluginID)
			state.mediaClasses = classes
			state.imageRule = ImageRuleFor(classes)
			allowsVideo = slices.Contains(classes, store.MediaClassVideo)
		}
		if resolver, ok := identifier.(PluginTagHintResolver); ok && pluginID != "" {
			state.tagHints = resolver.PluginEmbeddedTagHints(pluginID)
		}
		state.localExtractors = localExtractors[pluginID]
		if len(state.localExtractors) > 0 {
			if err := st.ReconcileStandaloneLibraryMedia(ctx, req.LibraryID); err != nil {
				return Result{}, err
			}
			if prober != nil && allowsVideo {
				localBackfill, err := st.LibraryFilePathsWithoutLocalExtraction(ctx, req.LibraryID, store.MediaClassVideo)
				if err != nil {
					return Result{}, err
				}
				state.localBackfillPaths = localBackfill
			}
		}
		if pluginID != "" {
			familyScope, err := st.LibraryFamilyScope(ctx, req.LibraryID)
			if err != nil {
				return Result{}, err
			}
			state.familyScope = familyScope
			state.parser = parsers[pluginID]
			_, state.folderPosters = state.parser.(folderPosterParser)
			_, state.parserReadsTags = state.parser.(embeddedTagParser)
			if tagged, ok := state.parser.(interface{ TagHydrationMarker() string }); ok {
				state.tagHydrationMarker = tagged.TagHydrationMarker()
			}
			state.metadataHydrator = metadataHydrators[pluginID]
			if state.metadataHydrator != nil {
				state.metadataCapability = state.metadataHydrator.Capability()
			}
		}
	}
	// An interrupted tag refresh leaves its marker unset. Replay must finish
	// hydration even when the ordinary scan now sees an unchanged file.
	if (req.Backfill || state.tagHydrationMarker != "") && state.metadataHydrator != nil && prober != nil {
		stale, err := metadataBackfillStale(ctx, st, req.LibraryID, state.metadataCapability)
		if err != nil {
			return Result{}, err
		}
		state.backfillStale = stale
	}
	if state.parser != nil && prober != nil {
		legacy, err := st.LibraryFilePathsWithLegacyParserFields(ctx, req.LibraryID)
		if err != nil {
			return Result{}, err
		}
		state.legacyParserPaths = legacy
	}
	if prober != nil {
		durationless, err := st.LibraryFilePathsWithoutDuration(ctx, req.LibraryID)
		if err != nil {
			return Result{}, err
		}
		state.durationlessPaths = durationless
	}
	phashless, err := st.LibraryImagePathsWithoutPHash(ctx, req.LibraryID)
	if err != nil {
		return Result{}, err
	}
	state.phashlessPaths = phashless
	extrasRoot, err := extrasRootFor(ctx, st, req.LibraryID, req.Root)
	if err != nil {
		return Result{}, err
	}
	state.extrasRoot = extrasRoot
	state.legacyReservations, err = st.MissingLegacyVersionFingerprints(ctx, req.LibraryID)
	if err != nil {
		return state.stopped(err)
	}
	ignores := newScanIgnores(req.Root)
	if state.result.totalFiles == 0 {
		// Only media-named regular files are stat'ed: on a slow share a stat
		// of every sidecar and folder costs as much as the listing itself.
		err := walkScanTree(req.Root, func(path string, entry fs.DirEntry, err error) error {
			// The count lists the whole tree; a preempted scan must not
			// finish it first (CORE-2430).
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			if err != nil {
				return nil
			}
			if skip, skipErr := ignores.skip(path, entry); skip {
				return skipErr
			}
			if !entry.Type().IsRegular() || !mediaExtensions[strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), ".")] {
				return nil
			}
			info, err := entry.Info()
			if err == nil && state.isSupportedMediaFile(path, info) && now().Sub(info.ModTime()) >= stabilityWindow {
				state.result.totalFiles++
			}
			return nil
		})
		if err != nil {
			return Result{}, err
		}
	}

	state.deriveCtx, state.cancelDerivations = context.WithCancel(ctx)
	defer state.derivativeWG.Wait()
	defer state.cancelDerivations()

	if workers > 1 {
		err = runScanPipeline(ctx, req.Root, workers, state.admitEntry, state.fill, state.consumeTask, state.skipOrPropagate)
	} else {
		err = walkScanTree(req.Root, func(path string, entry fs.DirEntry, walkErr error) error {
			// Entries the walk skips (folders, sidecars, files at or before
			// the resume checkpoint) reach no later context check, and a
			// resumed scan lists the tree up to its checkpoint before any
			// new work (CORE-2430).
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			if walkErr == nil {
				if skip, skipErr := ignores.skip(path, entry); skip {
					return skipErr
				}
			}
			task, admitErr := state.admitEntry(path, entry, walkErr)
			if admitErr != nil {
				return state.skipOrPropagate(path, admitErr)
			}
			if task == nil {
				return nil
			}
			state.fill(ctx, task)
			return state.skipOrPropagate(path, state.consumeTask(task))
		})
	}
	if err != nil {
		return state.stopped(err)
	}
	if err := state.flushPendingParts(); err != nil {
		return state.stopped(err)
	}
	for len(state.pendingCompletions) > 0 {
		if err := state.completeFirst(); err != nil {
			return state.stopped(err)
		}
	}
	if err := state.flushTouchMediaFiles(); err != nil {
		return state.stopped(err)
	}
	// A walk that ended on skipped entries alone has not seen its
	// cancellation yet; stop here rather than run the end-of-scan passes.
	if err := ctx.Err(); err != nil {
		return state.stopped(err)
	}
	state.applyDeferredArtwork()
	// Walk errors are best-effort, but an unavailable root must fail the scan
	// even when the plugin declaration prevents retirement of existing Media.
	if err := checkScanRootReadable(req.Root); err != nil {
		return Result{}, err
	}
	// A declaration controls admission, not ownership of existing Media. A
	// missing class may be a plugin regression; neither trash nor the missing
	// pass may infer that its already catalogued items should disappear.
	canRetire := true
	if state.libraryPluginID != "" {
		undeclared, err := st.LibraryHasUndeclaredMedia(ctx, req.LibraryID, state.mediaClasses)
		if err != nil {
			return Result{}, err
		}
		canRetire = !undeclared
	}
	if canRetire {
		if err := state.retireExcludedImages(); err != nil {
			return Result{}, err
		}
		if err := state.markMissingIfPlausible(scanStarted); err != nil {
			return Result{}, err
		}
	} else {
		slog.Warn("scan: preserving existing media outside plugin declaration", "library", string(req.LibraryID))
	}
	if err := linkExtraRelationsForLibrary(ctx, st, req.LibraryID, state.extrasRoot); err != nil {
		return Result{}, err
	}
	if len(state.localExtractors) == 0 {
		unverified, err := state.mergeVerifiedCopies()
		if err != nil {
			return state.stopped(err)
		}
		// A failed candidate read leaves no safe set for title grouping.
		if unverified != nil {
			err = state.mergeSplitVersions(unverified)
		}
		if err != nil {
			return state.stopped(err)
		}
	}
	state.countUnmatchedVersions()
	// A failed grouping leaves processed and sensor stills standalone, as
	// before it. It runs first so a grouped still can still take its motion
	// Part on its default Version.
	if _, err := st.GroupStillVersions(ctx, req.LibraryID, stillVersionLabels, time.Now().UTC()); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return state.stopped(ctxErr)
		}
		slog.Warn("scan: still Version grouping failed", "library", string(req.LibraryID), "error", err)
	}
	// A failed pairing leaves stills and clips standalone, as before it.
	if _, err := st.PairMotionParts(ctx, req.LibraryID, time.Now().UTC()); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return state.stopped(ctxErr)
		}
		slog.Warn("scan: motion Part pairing failed", "library", string(req.LibraryID), "error", err)
	}
	return state.result, nil
}

func metadataBackfillStale(ctx context.Context, st *store.Store, libraryID store.LibraryID, capability MetadataHydrationCapability) (map[store.MediaID]struct{}, error) {
	stale := map[store.MediaID]struct{}{}
	queried := map[store.MediaClass]bool{}
	for _, class := range capability.MediaClasses {
		if class == "" || queried[class] {
			continue
		}
		queried[class] = true
		matching, err := st.MediaLackingFieldInLibrary(ctx, libraryID, class, capability.MarkerField)
		if err != nil {
			return nil, err
		}
		for mediaID := range matching {
			stale[mediaID] = struct{}{}
		}
	}
	return stale, nil
}

// The missing-ratio guard: a completed scan that would flip more than
// missingRatioGuardThreshold of a root's present files to missing at once
// skips the missing pass instead. Losing most of a library in one scan is far
// likelier a partly mounted or unreadable share than a real mass deletion.
// It only applies from missingRatioGuardMinPresent present files, so deleting
// most of a small library still marks those files missing.
const (
	missingRatioGuardThreshold  = 0.5
	missingRatioGuardMinPresent = 20
)

// markMissingIfPlausible runs the post-walk missing pass only when the walk
// result is believable, after the caller has validated root readability.
// A root that walked no media files while it still has present rows, or a
// pass tripping the missing-ratio guard (globally or per-device) or empty-
// transition guard, skips marking with a warning. Paths the walk could not
// verify were kept present as it went (keepPresent).
func (s *scanWalkState) markMissingIfPlausible(scanStarted time.Time) error {
	if s.keepPresentFailed.Load() {
		slog.Warn("scan: not marking files missing", "library", string(s.req.LibraryID), "root", s.req.Root, "reason", "an unverified path could not be kept present")
		return nil
	}
	var rootDev int64
	if info, statErr := os.Stat(s.req.Root); statErr == nil {
		rootDev = fileIdentityOf(info).Device
	}
	present, stale, byDevice, err := s.presentFilesUnderRoot(scanStarted, rootDev)
	if err != nil {
		return err
	}
	markDetachedDevices(rootDev, byDevice)
	walked := s.walkMediaFiles
	if s.prunedBeforeCheckpoint {
		walked++
	}
	if reason := missingPassSkipReasonWithDevices(present, stale, walked, byDevice); reason != "" {
		slog.Warn("scan: not marking files missing", "library", string(s.req.LibraryID), "root", s.req.Root, "reason", reason, "present", present, "unseen", stale)
		return s.restampRenumberedFiles(byDevice)
	}
	if err := s.st.MarkMissingMediaFilesNotSeenSince(s.ctx, s.req.LibraryID, s.req.Root, scanStarted); err != nil {
		return err
	}
	s.result.FilesMissing = stale
	return nil
}

// movedDevice counts the files a scan found at their recorded path, unchanged,
// on a device number other than the recorded one, and names the new number.
// Reboots and remounts renumber devices, so the rows left on the old number
// are files deleted since the last scan, not an unmounted drive.
type movedDevice struct {
	Files int   `json:"files"`
	To    int64 `json:"to"`
}

// deviceMissingCounts describes the rows recorded with one device number.
type deviceMissingCounts struct {
	present int
	stale   int
	moved   movedDevice
	// stalePaths lists the stale files of a device other than the root's.
	stalePaths []string
	// detached is set when the device looks unmounted; see markDetachedDevices.
	detached bool
}

// markDetachedDevices flags each device other than the root's on which this
// scan saw nothing, unless the drive is still mounted with content. What is
// left at the mount point does not matter: unmounting can remove the folder,
// leave a dangling symlink, or uncover files written while the drive was away.
func markDetachedDevices(rootDev int64, byDevice map[int64]deviceMissingCounts) {
	for dev, counts := range byDevice {
		if rootDev == 0 || dev == rootDev || counts.moved.Files > 0 || counts.stale == 0 || counts.stale < counts.present {
			continue
		}
		counts.detached = !deviceHoldsContent(dev, counts.stalePaths)
		byDevice[dev] = counts
	}
}

// deviceHoldsContent reports whether the nearest existing directory above any
// of paths is on dev and lists a visible entry. An empty directory proves
// nothing: a failing network mount can list as empty.
func deviceHoldsContent(dev int64, paths []string) bool {
	checked := map[string]bool{}
	for _, path := range paths {
		for dir := filepath.Dir(path); !checked[dir]; dir = filepath.Dir(dir) {
			checked[dir] = true
			info, err := os.Stat(dir)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil || fileIdentityOf(info).Device != dev {
				break
			}
			entries, err := os.ReadDir(dir)
			if err == nil && slices.ContainsFunc(entries, func(entry fs.DirEntry) bool {
				return !strings.HasPrefix(entry.Name(), ".")
			}) {
				return true
			}
			break
		}
	}
	return false
}

// restampRenumberedFiles moves the unseen rows of a renumbered device to its
// new number when the missing pass is skipped. The walk has already restamped
// the files it saw, so a later scan could not tell the old number from an
// unmounted drive and would skip the pass forever.
func (s *scanWalkState) restampRenumberedFiles(byDevice map[int64]deviceMissingCounts) error {
	for dev, counts := range byDevice {
		if counts.moved.Files == 0 || counts.mostlyUnseen() {
			continue
		}
		for _, path := range counts.stalePaths {
			stored, err := s.st.MediaFileFingerprintInLibrary(s.ctx, s.req.LibraryID, path)
			if err != nil {
				return err
			}
			if !stored.OK || stored.FromCopy || stored.Identity.Device != dev {
				continue
			}
			stored.Identity.Device = counts.moved.To
			if err := s.st.RecordMediaFileIdentity(s.ctx, s.req.LibraryID, path, stored.ContentFingerprint, stored.Identity); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkScanRootReadable(root string) error {
	info, err := os.Stat(root)
	if err != nil {
		return fmt.Errorf("scan root %q is unavailable: %w", root, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("scan root %q is not a directory", root)
	}
	if _, err := os.ReadDir(root); err != nil {
		return fmt.Errorf("scan root %q cannot be read: %w", root, err)
	}
	return nil
}

// presentFilesUnderRoot counts the library's present files under the scan
// root and how many of them this scan has not refreshed (the rows the missing
// pass would flip), using the same millisecond cut as the store. Unrefreshed
// rows that are artwork companions, catalogued before CORE-1708, are left
// out of both counts: the walk skips them on purpose, so they say nothing about
// the root's health, and counting them would let a library with more artwork
// than media trip the guard on every rescan and never drop them.
func (s *scanWalkState) presentFilesUnderRoot(scanStarted time.Time, rootDev int64) (present, stale int, byDevice map[int64]deviceMissingCounts, err error) {
	root := filepath.Clean(s.req.Root)
	prefix := rootPrefix(root)
	cutoff := scanStarted.UnixMilli()
	byDevice = map[int64]deviceMissingCounts{}
	for dev, moved := range s.movedDevices {
		byDevice[dev] = deviceMissingCounts{moved: moved}
	}
	// The store holds a read lock and an open query while it yields, so this
	// only collects paths; the file system is read afterwards.
	err = s.st.ForEachMediaFileForLibrary(s.ctx, s.req.LibraryID, func(file store.MediaFile) error {
		if file.Path != root && !strings.HasPrefix(file.Path, prefix) {
			return nil
		}
		unseen := file.LastSeenAt.IsZero() || file.LastSeenAt.UnixMilli() < cutoff
		if unseen && s.imageRule.skips(file.Path) {
			return nil
		}
		present++
		if unseen {
			stale++
		}
		if file.Device != 0 {
			counts := byDevice[file.Device]
			counts.present++
			if unseen {
				counts.stale++
				if file.Device != rootDev {
					counts.stalePaths = append(counts.stalePaths, file.Path)
				}
			}
			byDevice[file.Device] = counts
		}
		return nil
	})
	return present, stale, byDevice, err
}

func missingPassSkipReasonWithDevices(present, stale, walkedMediaFiles int, byDevice map[int64]deviceMissingCounts) string {
	if reason := missingPassSkipReason(present, stale, walkedMediaFiles); reason != "" {
		return reason
	}
	if present >= 2 && stale == present {
		return fmt.Sprintf("empty-transition guard: all %d present files would be marked missing", present)
	}
	for dev, counts := range byDevice {
		if dev == 0 || counts.stale == 0 {
			continue
		}
		if counts.detached {
			return fmt.Sprintf("per-device guard: all %d present files on device %d would be marked missing", counts.present, dev)
		}
		if counts.mostlyUnseen() {
			total := counts.present + counts.moved.Files
			return fmt.Sprintf("per-device missing-ratio guard: %d of %d present files on device %d would be marked missing (threshold %.0f%%)", counts.stale, total, dev, missingRatioGuardThreshold*100)
		}
	}
	return ""
}

// mostlyUnseen applies the missing-ratio guard to one device, counting files
// that moved to a new number with the ones still recorded on the old one. A
// device with nothing seen has either been judged detached or lost its last
// files, so its ratio says nothing about a partial listing.
func (c deviceMissingCounts) mostlyUnseen() bool {
	total := c.present + c.moved.Files
	return c.stale < total && total >= missingRatioGuardMinPresent && float64(c.stale) > missingRatioGuardThreshold*float64(total)
}

func missingPassSkipReason(present, stale, walkedMediaFiles int) string {
	if present == 0 || stale == 0 {
		return ""
	}
	if walkedMediaFiles == 0 {
		return "scan root walked no media files while the library still has present files"
	}
	if present >= missingRatioGuardMinPresent && float64(stale) > missingRatioGuardThreshold*float64(present) {
		return fmt.Sprintf("missing-ratio guard: %d of %d present files would be marked missing (threshold %.0f%%)", stale, present, missingRatioGuardThreshold*100)
	}
	return ""
}
