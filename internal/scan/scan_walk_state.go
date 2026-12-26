package scan

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/store"
)

var errUnstableSample = errors.New("file sample could not be verified")

// errCatalogLookup marks a failed catalog read of what an unchanged file still
// lacks. It ends the scan: it says nothing about the file, so skipping the file
// would hide a failing catalog.
var errCatalogLookup = errors.New("scan catalog lookup failed")

type scanWalkState struct {
	ctx context.Context
	st  *store.Store
	// minFileBytes is the Library's minimum file size; zero keeps every size.
	minFileBytes       int64
	approvedDirs       *approvedScanDirs
	prober             Prober
	grabber            FrameGrabber
	parser             FilenameParser
	identifier         Identifier
	localExtractors    []LocalExtractor
	metadataHydrator   MetadataHydrator
	metadataCapability MetadataHydrationCapability
	imageDeriver       ImageDeriver
	libraryPluginID    string
	// familyScope is the Library's plugin-declared family scope (the
	// library type's scope, e.g. a TV-shows type), forwarded verbatim in
	// every ParseContext so the parser, not a folder name, decides by type
	// (CORE-2433). Opaque to core.
	familyScope string
	// imageRule is what the walk does with still images, from the classes
	// the Library's Plugin declares (CORE-0043, CORE-2361).
	imageRule    ImageRule
	mediaClasses []store.MediaClass
	// tagHints is the Plugin's Bundle.EmbeddedTagHints: embedded tag names
	// that fill a parse's named search hints (CORE-2333).
	tagHints map[string]string
	// hydrationBackfill is whether this scan hydrates the unchanged files of
	// Media that lack the hydrator's marker field.
	hydrationBackfill bool
	// owedHydration holds, by store.MediaID, whether each Media this run has
	// reached lacked that marker when the run first saw one of its files. The
	// answer is kept because the run writes the marker as it hydrates, and the
	// Media's other files must still be treated as owed.
	owedHydration sync.Map
	// legacyParsed holds, by store.MediaID, the Media this run found with legacy
	// parser fields. The parse of one file settles them for the whole Media, and
	// its other files are still owed their own.
	legacyParsed sync.Map
	// durationless does the same for the Media this run found without a
	// duration, which the first Version probed fills for them all.
	durationless sync.Map
	// rereadTextPaths are the files with damaged stored tag text that this
	// scan parsed again from a probe, recorded once imported (CORE-5044).
	rereadTextPaths map[string]struct{}
	// localBackfill is whether unchanged video files are probed once on the
	// fast path so local extractors can run on previously unextracted clips.
	localBackfill bool
	// legacyReservations reads the Library's missing legacy fingerprints when
	// the first new or changed file needs them; an unchanged file never does.
	legacyReservations func() (map[string][]store.StoredFingerprint, error)
	req                Request
	checkpoint         jobCheckpoint
	scanStarted        time.Time
	// completedFingerprints maps the bytes of each file this pass completed
	// to its Media (keepCountedMediaBeforeMove, CORE-2197).
	completedFingerprints map[string]store.MediaID
	// movedFingerprints maps the bytes this walk imported at a path whose
	// own row did not hold them to the last such path that now holds the
	// media_file row, which took the row of any other file with the same
	// bytes (refreshMovedRow, CORE-2210; recountedOnResume, CORE-2200).
	movedFingerprints map[string]string
	// copiedPaths records paths whose import wrote a media_file_copy row
	// rather than taking the media_file row: a resume finds that copy row via
	// the fast path instead of re-importing (recountedOnResume, CORE-2775,
	// CORE-4297).
	copiedPaths         map[string]bool
	progress            func(jobCheckpoint, store.JobProgress) error
	workers             int
	workBudget          chan struct{}
	result              Result
	pendingParts        []parsedPartImport
	directoryContexts   map[string]ParseContext
	directoryPreflights map[string]*contextualDirectoryPreflight
	versionAnchors      map[string]versionAnchor
	versionDirsSeeded   map[string]bool
	splitVersionDirs    map[string]bool
	sidecars            *sidecarDiscovery
	deriveCtx           context.Context
	cancelDerivations   context.CancelFunc
	derivativeWG        sync.WaitGroup
	pendingCompletions  []*completedFile
	// tallies holds what this scan did to each file until the file completes
	// and its counts reach the result (see noteFile).
	tallies map[string]fileTally
	// unreportedParts are the files of the part group being reported that
	// are already in the catalog but not yet counted (see resumeCheckpoint).
	unreportedParts []string
	// committed is the file whose import is in the catalog but not yet queued
	// for completion (see resumeCheckpoint).
	committed string
	// held are the files completed while a part group was pending, which the
	// resume point has not passed yet (see completeFirst).
	held          []heldCompletion
	localArtwork  LocalArtworkImporter
	folderPosters bool
	// parserReadsTags is set when the parser implements embeddedTagParser.
	parserReadsTags    bool
	tagHydrationMarker string
	containerArtwork   ContainerArtworkImporter
	containerResolver  ContainerEntityResolver
	containerArt       map[store.EntityID]*containerArtChoice
	localReleases      map[localArtSlot]bool
	localMatched       map[localArtSlot]bool
	// ownerResolver, ownerCache and ownerArt carry the folder owner sidecars
	// (CORE-4264): the resolver seam, each container's single owner ("" for
	// none) and the per-scan choice for each owner slot.
	ownerResolver FolderOwnerResolver
	ownerCache    map[store.EntityID]store.EntityID
	ownerArt      map[ownerArtSlot]*containerArtChoice
	// extrasRoot is the configured Library root holding req.Root; it bounds
	// the Extras folder conventions even when req.Root is a subfolder.
	extrasRoot string
	// walkMediaFiles counts the media-file candidates this run's walk saw,
	// including ones a resumed checkpoint skips as already done. Zero means
	// the root walked empty, so the post-walk missing pass must not run.
	walkMediaFiles int
	// prunedBeforeCheckpoint is set when a resumed walk skipped a folder
	// that sorts wholly at or before its checkpoint (subtreeBeforeCheckpoint).
	// Earlier runs of this scan walked it, so it counts as walked media for
	// the empty-root guard.
	prunedBeforeCheckpoint bool
	// startedAt is the wall-clock time this walk began, compared with lock
	// marker file times, so it uses the real clock rather than now.
	startedAt time.Time
	// keepPresentFailed is set when a path the walk could not judge could
	// not be kept present either, so the missing pass must not run.
	keepPresentFailed atomic.Bool
	// mounts holds the drives the Library's files are on (scan_mounts.go).
	mounts *scanMounts
	// ignores is the walk's view of the operator's ignore rules.
	ignores scanIgnores
	// pendingTouchPaths batches unchanged fast-path files for a single
	// TouchMediaFilesLastSeen transaction instead of per-file ImportMediaFile.
	pendingTouchPaths []string
	// unparsedDirs holds the folders of catalogued files skipped because
	// their parse failed.
	unparsedDirs map[string]bool
}

func (s *scanWalkState) acquireBudget(ctx context.Context) error {
	select {
	case s.workBudget <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *scanWalkState) releaseBudget() {
	<-s.workBudget
}

func (s *scanWalkState) isSupportedMediaFile(path string, info fs.FileInfo) bool {
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), ".")
	return info.Mode().IsRegular() && titleFromPath(path) != "" && mediaExtensions[ext] && !s.imageRule.skips(path) && s.dropReason(path, info.Size()) == ""
}

func (s *scanWalkState) directoryContext(path string) ParseContext {
	dir := filepath.Dir(path)
	if cached, ok := s.directoryContexts[dir]; ok {
		return cached
	}
	parseContext := ParseContext{FamilyScope: s.familyScope}
	entries, err := os.ReadDir(dir)
	if err == nil {
		count := 0
		for _, entry := range entries {
			info, infoErr := entry.Info()
			if infoErr != nil {
				count = 0
				break
			}
			if s.isSupportedMediaFile(filepath.Join(dir, entry.Name()), info) {
				count++
				if count > 1 {
					break
				}
			}
		}
		switch count {
		case 1:
			parseContext.DirectoryMediaFileCount = DirectoryMediaFileCountSingle
		case 2:
			parseContext.DirectoryMediaFileCount = DirectoryMediaFileCountMultiple
		}
	}
	s.directoryContexts[dir] = parseContext
	return parseContext
}

// walkEntryVisited sees every entry either walker offers admitEntry,
// including those it skips before reading the clock. Tests use it to count
// how far a cancelled walk got.
var walkEntryVisited = func(string) {}

func (s *scanWalkState) admitEntry(path string, entry fs.DirEntry, err error) (*workerTask, error) {
	walkEntryVisited(path)
	if err != nil {
		return nil, err
	}
	path = filepath.Clean(path)
	if entry.IsDir() {
		if s.checkpoint.LastPath != "" && subtreeBeforeCheckpoint(s.req.Root, path, s.checkpoint.LastPath) {
			s.prunedBeforeCheckpoint = true
			return nil, fs.SkipDir
		}
		if mount, _ := s.mounts.at(path); mount == path {
			s.keepAbsentMount(path)
		}
		return nil, nil
	}
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), ".")
	if !entry.Type().IsRegular() || titleFromPath(path) == "" || !mediaExtensions[ext] {
		return nil, nil
	}
	s.walkMediaFiles++
	if s.checkpoint.LastPath != "" && compareWalkOrder(s.req.Root, path, s.checkpoint.LastPath) <= 0 {
		return nil, nil
	}
	info, err := entry.Info()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil
	}
	if reason := s.dropReason(path, info.Size()); reason != "" {
		slog.Info("scan: dropped file", "library", string(s.req.LibraryID), "path", path, "reason", reason, "bytes", info.Size())
		return &workerTask{path: path, dropped: true, done: make(chan struct{})}, nil
	}
	if s.imageRule.skips(path) {
		return nil, nil
	}
	identity := walkedIdentity(path, info)
	if err := s.noteMount(path, identity.Device); err != nil {
		return nil, err
	}
	s.mounts.noteWalked(path)
	currentNow := now()
	if info.ModTime().After(currentNow) {
		slog.Warn("scan: file has future modification time (clock skew); checking stability",
			"library", string(s.req.LibraryID), "path", path, "mtime", info.ModTime(), "now", currentNow)
	}
	if !settledFile(s.ctx, path, info, currentNow) {
		// Still being written: a catalogued file stays present until a
		// later scan sees it settle.
		s.keepPresent(path)
		return nil, nil
	}
	// Match the catalog writer's millisecond rounding, including pre-epoch mtimes.
	mtime := time.UnixMilli(info.ModTime().UnixNano() / int64(time.Millisecond))
	return &workerTask{
		path:         path,
		scanRoot:     s.req.Root,
		approvedDirs: s.approvedDirs,
		info:         fileStat{size: info.Size(), modTime: mtime, identity: identity},
		done:         make(chan struct{}),
	}, nil
}

// clockAheadLimit is how far ahead of the clock a ctime may be and still come
// from a share whose own clock runs fast. Beyond it the clock is simply wrong,
// and waiting for it would keep a file out for days or years.
const clockAheadLimit = 24 * time.Hour

// lastWritten returns the time to tell a file's age by. An mtime ahead of the
// clock tells nothing: a camera can have set it. The ctime then says when the
// file last changed. A ctime that is ahead too comes from a share whose clock
// runs fast, so the file can still be growing and has to wait until the clock
// has passed it. ok is false when neither time tells, as on a system or file
// system without a ctime.
func lastWritten(path string, info fs.FileInfo, current time.Time) (written time.Time, ok bool) {
	if !info.ModTime().After(current) {
		return info.ModTime(), true
	}
	ctime := walkedIdentity(path, info).CtimeNS
	written = time.Unix(0, ctime)
	return written, ctime > 0 && written.Sub(current) <= clockAheadLimit
}

// futureMtimeStabilityWait is how long settledFile watches a file whose times
// tell nothing.
var futureMtimeStabilityWait = 100 * time.Millisecond

// settledFile reports whether a file is no longer being written. The scan and
// its preview both ask it, so they agree on the files they take.
func settledFile(ctx context.Context, path string, initial fs.FileInfo, current time.Time) bool {
	if written, ok := lastWritten(path, initial, current); ok {
		return current.Sub(written) >= stabilityWindow
	}
	timer := time.NewTimer(futureMtimeStabilityWait)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
		return false
	}
	second, err := os.Lstat(path)
	if err != nil || !second.Mode().IsRegular() {
		return false
	}
	return second.Size() == initial.Size() && second.ModTime().Equal(initial.ModTime())
}

func (s *scanWalkState) fill(ctx context.Context, task *workerTask) {
	if task.dropped {
		return
	}
	if err := s.acquireBudget(ctx); err != nil {
		task.err = err
		return
	}
	defer s.releaseBudget()
	// Confine downstream file reads (hash/probe/phash/oshash) to the approved
	// library root or verified external folders so a post-listing folder swap
	// to an external symlink cannot be read when FollowExternalSymlinks is off.
	if f, err := openRegularScanFileInRoot(s.req.Root, s.approvedDirs, task.path); err != nil {
		task.err = err
		return
	} else {
		_ = f.Close()
	}
	task.fill(ctx, s.req.LibraryID, s.st, s.prober, s.grabber, s.legacyReservations, s.tagHydrationMarker != "")
	verified := task.err == nil
	if task.err == errUnstableSample {
		// The worker's normal fast-path lookup only sees the public catalog.
		// Resolve unstable paths in this scan's library before reusing a row.
		stored, err := s.st.MediaFileFingerprintInLibrary(ctx, s.req.LibraryID, task.path)
		if err != nil {
			task.err = errors.Join(errUnstableSample, err)
		} else if stale, err := s.resolveOwedHydration(ctx, stored.MediaID); err != nil {
			task.err = err
		} else if stale && s.parserReadsTags && s.tagHydrationMarker != "" {
			// Leave errUnstableSample for keepPresent. A stale tag backfill
			// may refresh sidecars only on a verified unchanged file.
			return
		} else if stored.OK {
			task.stored = stored
			task.err, task.fastPath = nil, true
		}
		// The bytes behind this stat were never verified, so its identity
		// must not vouch for them on a later scan (CORE-0701).
		task.info.identity = store.FileIdentity{}
	}
	// Asked before this file is imported, which may write the marker.
	stale := false
	if task.err == nil {
		var err error
		if stale, err = s.resolveOwedHydration(ctx, task.stored.MediaID); err != nil {
			task.err = err
			return
		}
	}
	var lacks store.MediaFileBackfill
	if task.err == nil && task.fastPath && verified {
		var err error
		if lacks, err = s.st.MediaFileBackfill(ctx, s.req.LibraryID, task.path, store.MediaClassVideo); err != nil {
			task.err = errors.Join(errCatalogLookup, err)
			return
		}
		// An unchanged file whose Media still holds legacy parser fields is
		// probed once, so its parse can settle them (CORE-2554). One whose
		// Media holds no duration is probed so the import fills it. Neither
		// is probed when its sample could not be verified against the stored
		// bytes, since the file may have been replaced (CORE-2781).
		// Tag-aware parsers need the backfill probe before the title is written.
		// A byte-identical copy shares its original's facts and is owed no
		// probe of its own, or its path's parse would replace the original's.
		legacy := s.parser != nil && !task.stored.FromCopy && foundThisRun(&s.legacyParsed, task.stored.MediaID, lacks.LegacyParserFields)
		durationless := lacks.FillsDuration && foundThisRun(&s.durationless, task.stored.MediaID, lacks.Duration)
		if s.parser != nil && s.prober != nil && !task.stored.FromCopy && !imageClassForPath(task.path) {
			damaged, err := s.st.MediaHasDamagedText(ctx, s.req.LibraryID, task.stored.MediaID, task.stored.ContentFingerprint)
			if err != nil {
				task.err = errors.Join(errCatalogLookup, err)
				return
			}
			task.damagedText = damaged
		}
		if s.prober != nil && (legacy || durationless || task.damagedText || lacks.Streams || (s.localBackfill && lacks.LocalExtraction) || (stale && s.parserReadsTags)) {
			task.probeFile(ctx, s.prober)
		}
		if lacks.PHash && imageClassForPath(task.path) {
			task.hashImage(ctx)
		}
	}
	if class := localMetadataClass(task.path, task.probe); task.err == nil && class != "" {
		if !task.fastPath || imageClassForPath(task.path) || (s.localBackfill && lacks.LocalExtraction) {
			task.localEligible = true
			if f, err := openRegularScanFileInRoot(s.req.Root, s.approvedDirs, task.path); err != nil {
				slog.Debug("scan: skipping local metadata extraction for unverified file", "path", task.path, "error", err.Error())
				task.localClean = false
			} else {
				_ = f.Close()
				task.local, task.localClean = extractLocalMetadataChecked(ctx, class, s.req.Root, task.path, s.localExtractors)
			}
		}
	}
}

// foundThisRun reports whether a fact the Media's files share holds now, or did
// when this run reached another of them. The caller reads the catalog first: a
// file whose import settles the fact is recorded here before that import.
func foundThisRun(found *sync.Map, id store.MediaID, now bool) bool {
	if now {
		found.Store(id, struct{}{})
		return true
	}
	_, ok := found.Load(id)
	return ok
}

// resolveOwedHydration reports whether a Media is owed hydration by this
// backfill scan, reading the catalog the first time the run reaches the Media.
func (s *scanWalkState) resolveOwedHydration(ctx context.Context, id store.MediaID) (bool, error) {
	if !s.hydrationBackfill || id == "" {
		return false, nil
	}
	if owed, ok := s.owedHydration.Load(id); ok {
		return owed.(bool), nil
	}
	owed, err := s.st.MediaLacksField(ctx, s.req.LibraryID, id, s.metadataCapability.MediaClasses, s.metadataCapability.MarkerField)
	if err != nil {
		return false, errors.Join(errCatalogLookup, err)
	}
	first, _ := s.owedHydration.LoadOrStore(id, owed)
	return first.(bool), nil
}

// owesHydration reports whether fill found any of the Media owed hydration. It
// never reads the catalog, where this run may have written the marker since.
func (s *scanWalkState) owesHydration(ids ...store.MediaID) bool {
	return slices.ContainsFunc(ids, func(id store.MediaID) bool {
		owed, ok := s.owedHydration.Load(id)
		return ok && owed.(bool)
	})
}

func (s *scanWalkState) skipOrPropagate(path string, err error) error {
	if err == nil {
		return nil
	}
	if err == errUnstableSample {
		s.keepPresent(path)
		return nil
	}
	// A rejected checkpoint can fence this worker before the lease guard
	// cancels its context. Even keepPresent would write as the stale owner.
	if errors.Is(err, jobs.ErrLeaseLost) || errors.Is(err, jobs.ErrYielded) {
		return err
	}
	if errors.Is(err, errUnstableSample) || errors.Is(err, errCatalogLookup) || errors.Is(err, fs.SkipDir) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errImageDerivation) {
		return err
	}
	slog.Warn("scan: skipping unreadable or invalid file", "path", path, "error", err.Error())
	// The path (a file, or a directory whose listing failed) is still on
	// disk but unjudged: keep its catalogued files present rather than let
	// the missing pass take them. A path that is gone is left to that pass,
	// unless its whole drive went.
	if errors.Is(err, fs.ErrNotExist) {
		s.keepAbsentMount(path)
	} else {
		s.keepPresent(path)
	}
	return nil
}

// keepPresent refreshes last_seen for the catalogued files at or under path,
// which this walk could not verify, so the missing pass leaves them alone
// (CORE-0701). If that write fails the missing pass is skipped instead.
func (s *scanWalkState) keepPresent(path string) {
	if err := s.st.KeepMediaFilesPresentUnder(s.ctx, s.req.LibraryID, path, s.seenAt()); err != nil {
		slog.Warn("scan: could not keep unverified path present", "path", path, "error", err.Error())
		s.keepPresentFailed.Store(true)
	}
}

// seenAt is the last-seen time for files this scan keeps, never before the
// scan's start.
func (s *scanWalkState) seenAt() time.Time {
	seenAt := time.Now().UTC()
	if seenAt.Before(s.scanStarted) {
		return s.scanStarted
	}
	return seenAt
}

// compareWalkOrder orders two paths under root the way filepath.WalkDir visits
// them: component by component relative to root, each directory's entries in
// lexical order and a directory before everything inside it. A plain byte
// compare of full paths disagrees whenever a sibling name sorts below the
// separator: "a-c/x" < "a/b/y" bytewise ('-' < '/'), yet WalkDir finishes a/
// before it reaches a-c/. Paths outside root fall back to the byte compare.
func compareWalkOrder(root, a, b string) int {
	relA, errA := filepath.Rel(root, a)
	relB, errB := filepath.Rel(root, b)
	if errA != nil || errB != nil || !filepath.IsLocal(relA) || !filepath.IsLocal(relB) {
		return strings.Compare(a, b)
	}
	partsA := strings.Split(relA, string(filepath.Separator))
	partsB := strings.Split(relB, string(filepath.Separator))
	for i := 0; i < len(partsA) && i < len(partsB); i++ {
		if c := strings.Compare(partsA[i], partsB[i]); c != 0 {
			return c
		}
	}
	return len(partsA) - len(partsB)
}

// subtreeBeforeCheckpoint reports whether every path inside dir sorts at or
// before last in walk order (compareWalkOrder), so a walk resuming after last
// can skip dir without listing it. That holds when dir and last first differ
// at a component inside dir's own path and dir's component sorts lower. A dir
// on last's ancestor chain, last itself, or a path outside root is walked.
func subtreeBeforeCheckpoint(root, dir, last string) bool {
	relDir, errDir := filepath.Rel(root, dir)
	relLast, errLast := filepath.Rel(root, last)
	if errDir != nil || errLast != nil || relDir == "." || !filepath.IsLocal(relDir) || !filepath.IsLocal(relLast) {
		return false
	}
	partsDir := strings.Split(relDir, string(filepath.Separator))
	partsLast := strings.Split(relLast, string(filepath.Separator))
	for i, part := range partsDir {
		if i >= len(partsLast) {
			return false
		}
		if c := strings.Compare(part, partsLast[i]); c != 0 {
			return c < 0
		}
	}
	return false
}
